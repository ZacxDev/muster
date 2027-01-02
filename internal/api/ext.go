package api

import (
	"context"
	"github.com/ZacxDev/muster/internal/users"
	"io"
	"net/http"
	"time"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/askattempt"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/branding"
	"github.com/ZacxDev/muster/internal/ccfailover"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/clientaddr"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/errlog"
	"github.com/ZacxDev/muster/internal/fleet"
	"github.com/ZacxDev/muster/internal/flows"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/github"
	"github.com/ZacxDev/muster/internal/githubapp"
	"github.com/ZacxDev/muster/internal/jobs"
	"github.com/ZacxDev/muster/internal/managed"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/notifypref"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/pins"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/recents"
	"github.com/ZacxDev/muster/internal/safedial"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sessionshare"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/sessiontags"
	"github.com/ZacxDev/muster/internal/sessionwake"
	"github.com/ZacxDev/muster/internal/signinreq"
	"github.com/ZacxDev/muster/internal/suggest"
	"github.com/ZacxDev/muster/internal/uploads"
	"github.com/ZacxDev/muster/internal/waitdone"
)

// Extensions are the server's optional dependencies. A Server built without
// them still boots, serves the shell, answers /health and /readyz, and refuses
// every data route with a reason — which is the behaviour a first run against
// no database should have.
//
// 🔴 THIS STRUCT IS THE muster HALF OF A STRUCT THAT USED TO HOLD EIGHTEEN
// FIELDS, AND THE NINE THAT ARE MISSING ARE MISSING ON PURPOSE. Upstream it
// also carried Suggest, Attention, Tmux, Transcripts, TranscriptArchive,
// TermWrite, Layout, AutoApprove and GenSuggestions — every one of which backs
// a surface on the permission router's side of the route partition. Carrying
// them across would give this service nine dependencies it has no route for,
// and would make the extraction's central claim — that the two halves are
// separable — false in the type system while looking true in the diff.
//
// 🔴 `Suggest` IS THE ONE WHOSE ABSENCE IS LOAD-BEARING RATHER THAN TIDY, AND
// IT MUST NOT COME BACK. It is the store that owns the session table, and the
// whole of the upstream work that preceded this carve existed to remove that
// table from the domain layer so the domain layer could move without it. The
// bit it used to supply — SessionLink.DetailAvailable — is now composed from a
// SEAM instead; see UseExtensions and session_liveness.go. A reviewer who sees
// a `Suggest` field reappear here should read that as the extraction being
// undone, not as a convenience.
type Extensions struct {
	// LegacyProvenanceHeaderPrefix is MUSTER_LEGACY_PROVENANCE_HEADER_PREFIX:
	// when set, the task-provenance headers are also read as
	// `<prefix>-Source`, `<prefix>-Session-Id` and `<prefix>-Host`, for
	// installed clients that predate the X-Muster-* spelling
	// (provenance_headers.go). Empty: only X-Muster-* is read.
	LegacyProvenanceHeaderPrefix string

	Notes  notes.Store
	Agents agents.Store
	// Users answers a user's role for the request Principal (principal.go's
	// roleOf). Nil: user 1 is admin and everyone else a member.
	Users users.Store
	// APITokens is the personal API token store (accounts PR 6;
	// api_tokens.go). Nil: no personal token is admitted anywhere (503).
	APITokens apitokens.Store
	// Devices is the paired-device store (the Android app; devices.go). Nil:
	// no device is paired or admitted anywhere (503).
	Devices devices.Store
	// SignInRequests is the "Sign in with the muster app" store (migration
	// 0174; signin_app.go). Nil: the option is not offered and its routes
	// answer 404.
	SignInRequests signinreq.Store
	// AllowPINKeys is MUSTER_ANDROID_ALLOW_PIN_KEYS: a phone with no strong
	// biometric may pair with a biometric-or-PIN step-up key. False (the
	// default): such a phone pairs read-only.
	AllowPINKeys bool
	// AssetLinks is the body of /.well-known/assetlinks.json (BuildAssetLinks,
	// from MUSTER_ANDROID_PACKAGE and MUSTER_ANDROID_CERT_SHA256): the
	// Android app's claim on this site's passkeys. Nil: the route answers 404.
	AssetLinks []byte
	// AndroidPackage is MUSTER_ANDROID_PACKAGE, set only when AssetLinks is
	// (so validated, and paired with the certificates): the app the QR
	// sign-in's phone page hands off to on Android (appSignInPhoneJS). Empty:
	// no hand-off is offered.
	AndroidPackage string
	// SSOOrigins is MUSTER_ANDROID_SSO_ORIGINS as ParseSSOOrigins returned it:
	// the sign-in origins the Android app may load in its WebView, served open
	// at GET /api/device/web (device_web.go). Nil or empty: `[]`.
	SSOOrigins []string

	// AgentNamespacePrefix is the prefix [Extensions.AgentNamespace] builds a new
	// agent's stored namespace from. It is the DEPLOYMENT's prefix — the same
	// MUSTER_AGENT_NAMESPACE_PREFIX the provisioning driver is configured with —
	// and NOT a default this package chooses.
	//
	// 🔴 IT IS HERE BECAUSE A HARDCODED CONSTANT WAS SHIPPED IN ITS PLACE AND
	// DISAGREED WITH THE DRIVER, SILENTLY. The row-writing handler used
	// agents.NamespaceFor(name) over agents.NamespacePrefix ("devpod-") while the
	// driver created `muster-agent-<name>`. Nothing fails when those differ: the
	// value is recorded, served on GET /api/agents and labelled onto the
	// instance's objects, and NOTHING places anything with it — so a card names a
	// namespace that holds nothing and reads as "never provisioned" while the
	// instance runs one namespace over. Measured live.
	//
	// 🔴 EMPTY IS NOT A SUPPORTED PRODUCTION STATE WHEN AGENTS CAN BE CREATED, and
	// defects() says so rather than this comment: an unset prefix beside a wired
	// Agents store and Provisioner means the wiring was FORGOTTEN, and the
	// consequence is the defect above rather than a missing feature. It resolves
	// to agents.NamespacePrefix so a test fixture need not set it, which is
	// exactly why the omission has to be caught somewhere that is not a reader's
	// attention.
	AgentNamespacePrefix string

	// SessionLiveness answers "does a transcript record for this session still
	// exist" — the one bit SessionLink.DetailAvailable is made of.
	//
	// 🔴 IT IS A PORT, NOT A STORE, BECAUSE THE DATA IS NOT THIS SERVICE'S. The
	// session table stays with the permission router. Nil is TOLERATED and is not
	// a supported production state: the wrapper still applies, but every link
	// resolves to false and the three-state transcript row collapses to two. See
	// withSessionLiveness for why that is tolerated rather than fatal, and
	// TestExtensionsWiringPairsNotesWithALivenessProbe for what stops it shipping.
	SessionLiveness SessionLivenessProbe

	// TagAutoDispatch arms the `auto:dispatch` routing tag
	// (MUSTER_TAG_AUTODISPATCH). It ships FALSE and implements PLUMBING ONLY
	// (recognition + eligibility + a log line + the metric) — no hands-off
	// dispatch behaviour. Rationale: the MANUAL dispatch loop has never closed
	// end-to-end, and automating a path that has never once worked by hand
	// converts an unproven feature into an unattended one. While false,
	// `auto:dispatch` behaves as a descriptive tag.
	TagAutoDispatch bool
	// PluginAutostart is the DEPLOYMENT's switch for plugin auto-start
	// (MUSTER_PLUGIN_AUTOSTART, plugin_autostart.go). False — the default — no
	// plugin starts anything, whatever its owner set on /plugins, and the card
	// offers no Turn on; the admin stops every auto-start without touching
	// chief dispatch. It is read at the card and at every start.
	PluginAutostart bool

	// Provisioner drives agent instance LIFECYCLE (provision/start/stop/delete,
	// state, logs). Nil disables the seven lifecycle routes even if Agents is set,
	// through requireLifecycleProvisioner.
	Provisioner Provisioner

	// ComposeChief is set when the provisioner runs the chief, and only the
	// chief, in the docker compose install's `chief` container
	// (MUSTER_CHIEF_RUNTIME=compose; compose_chief.go). Lifecycle stays wired
	// for the chief; every surface that DISPATCHES an agent reads it as off
	// (dispatchServed).
	ComposeChief *ComposeChief

	// Gateway drives agent CHAT. Nil disables the two chat routes even if
	// Provisioner is set, through requireGatewayProvisioner.
	//
	// 🔴 IT IS A SEPARATE FIELD FROM Provisioner ON PURPOSE — see [Gateway]. The
	// two nils are independent, so a deployment that can provision but not chat
	// renders truthfully instead of having to choose which lie to tell.
	Gateway Gateway

	// Kinds answers which agent kinds a dispatch may ask for and, for the
	// claude-code kind, which Claude account it runs on. Nil means the gateway
	// kind alone — every deployment before kinds existed — and the dispatch form
	// shows no picker.
	Kinds AgentKinds

	// ModelCatalog is the model catalogue every door that sets an agent's model
	// checks it against (model_validate.go): OpenRouterCatalog() in a deployment.
	// nil reads as an UNREACHABLE catalogue — an id-shaped model passes unchecked
	// and anything else is refused — never as "everything goes".
	ModelCatalog ModelCatalog

	// Outcomes writes a started agent's outcome (internal/agentoutcome,
	// migration 0088): agent_outcome.go and the watchdog. nil (no database):
	// nothing is tracked, a failed turn changes no status, and the watchdog
	// does nothing.
	Outcomes agentoutcome.Store

	// AgentWatchdog is the outcome watchdog's thresholds
	// (MUSTER_AGENT_STUCK_NO_REPLY, MUSTER_AGENT_STUCK_SILENT); the zero value is
	// agentoutcome.DefaultThresholds.
	AgentWatchdog agentoutcome.Thresholds

	// AgentSleep is how long an agent is idle before it sleeps
	// (MUSTER_AGENT_SLEEP_AFTER, agent_sleep.go); the zero value is off.
	AgentSleep AgentSleepAfter

	// PublicURL is MUSTER_PUBLIC_URL, the externally reachable origin. Its host
	// is one of the origins requireSameOrigin and the WebSockets accept
	// (wsAllowedOrigins), for proxy setups that rewrite Host. "" accepts only
	// the request's own Host.
	PublicURL string
	// DatabaseSource names the login the server reached Postgres with at boot
	// (internal/cmd/server connectDatabase): "DATABASE_URL", or
	// "DATABASE_URL_FILE (fallback)" when Postgres refused DATABASE_URL's own
	// login. GET /api/doctor reports it. "" with no database.
	DatabaseSource string
	// PagesPublicURL is MUSTER_PAGES_PUBLIC_URL: the base of every share
	// link's address (pageLinkURL) when the public pages listener is on
	// (PagesPublicSurface). "" (the default): links are under PublicURL.
	// Nothing else is: the owner's own view, sign-in and every other link
	// stay under PublicURL.
	PagesPublicURL string
	// NotifyLinkHosts is MUSTER_NOTIFY_LINK_HOSTS, parsed (lower-case, exact
	// host names): the only external hosts a notify_owner link may open
	// (notify_owner.go, notifyLinkFor). Empty (the default): muster paths only.
	NotifyLinkHosts []string
	// PluginOrigins is MUSTER_PLUGIN_ORIGINS, parsed: the origins a viewer
	// plugin may be given (docs/design/previews.md). A request whose Host is
	// under one is refused 421 before anything else runs
	// (refusePluginOriginHosts). nil (unset): no host is refused.
	PluginOrigins []plugins.OriginPattern
	// ClientAddr is MUSTER_TRUSTED_PROXIES with MUSTER_CLIENT_IP_HEADER,
	// parsed: whose forwarding header, if anyone's, names a request's client
	// (internal/clientaddr). Handler resolves it once per request, on every
	// listener; with a browser listener it believes the header only on the
	// public listeners (config.clientAddrPolicy, clientaddr.PublicListener).
	// nil is the strict default (the TCP peer, every header ignored).
	ClientAddr *clientaddr.Policy
	// GitHubApp, when set, is muster's GitHub identity (internal/githubapp):
	// every connected-repository check lists the App's installation
	// repositories (github_source.go). The same App backs the `github`
	// connector (wired into Connectors by connectors.WithVirtual, so the two
	// cannot disagree about whether it is configured). nil: muster has no
	// GitHub identity, and every repository check answers errNoGitHub.
	GitHubApp GitHubApp
	// GitHubAppTeams is MUSTER_TEAMS_ON_GITHUB_APP (team sharing phase 4,
	// slice 4.8): the teams whose agents may use GitHubApp, as an admin's do —
	// githubapp.Admits, the rule Connectors' virtual `github` was built with
	// from the same set. Every id was checked at boot to be a team. nil: the
	// App is the admins' alone.
	GitHubAppTeams map[int64]bool

	// PoolEgressLocked reports whether an agent's pod is egress-locked by its
	// worker pool (agentprovision.Adapter.PoolEgressLocked): no DNS, no public
	// 443. nil: no pool is locked. Read by the toolchain note's audience
	// (mcpToolchainNote), which points at a public binary cache.
	PoolEgressLocked func(agents.Agent) bool

	// Push is muster's own Web Push (internal/push; push_routes.go). nil: no
	// VAPID keys are configured — no Enable button is drawn, the key route
	// answers 503, and nothing is ever sent.
	Push PushService
	// PushLog records every push sendPush hands to Push (push_log.go;
	// internal/push ledger.go, migration 0255). nil: nothing is recorded,
	// and no push URL carries the tap marker.
	PushLog push.LogStore

	// Transcriber turns a recording into text for the message box's microphone
	// (transcribe.go; internal/stt). nil: no speech-to-text service is
	// configured (MUSTER_STT_TOKEN unset) — no microphone is drawn on any
	// message box and POST /transcribe answers 404.
	Transcriber Transcriber

	// Uploads is the composer's file attachments (internal/uploads, migration
	// 0024; uploads.go). nil: not configured (the MUSTER_S3_* / signing key /
	// public URL set is incomplete, or there is no database) — no composer
	// draws an attach button and every upload route, the signed link
	// included, answers 404.
	Uploads *uploads.Service

	// Pages is shareable pages (internal/pages, migration 0116; MUSTER_PAGES=1;
	// pages.go, page_tools.go, page_share.go). nil (the default, or no
	// database): no page tool is offered, the Pages screen answers the typed
	// feature_disabled 404, and every share link answers 404.
	Pages pages.Store
	// SessionShares is a mirrored session's share links (internal/sessionshare,
	// migration 0211; session_share.go). nil (no database): the Share control
	// is not drawn and every link answers 404. Served only beside Mirror.
	SessionShares sessionshare.Store
	// PagesUploadBytes is MUSTER_PAGES_UPLOAD_BYTES: the bytes one page's
	// files may hold in all; 0 is pages.DefaultUploadBytesPerPage.
	PagesUploadBytes int64

	// Credentials is the per-owner model-provider credential store behind
	// Account → Credentials (internal/credentials). nil: none configured — the
	// page says so, and every member then has no credential (never the
	// admin's). See credentials.go.
	Credentials CredentialStore

	// CCUsage is each Claude account's latest utilization and the attribution
	// reads (internal/ccusage), behind GET /api/cc-accounts/usage and the
	// usage section of Account → Credentials (cc_usage.go). nil: no database —
	// the route answers 503 and the section is not drawn.
	CCUsage CCUsageStore
	// CCUsageInterval is the usage poller's interval; 0 when the poller is off
	// (MUSTER_CC_USAGE_POLL unset): the readings then stay as they are.
	CCUsageInterval time.Duration

	// Connectors is the secure connector store. nil means the feature is off
	// (no MUSTER_CONNECTOR_ENCRYPTION_KEY): every connector route answers 503 and
	// the tab is not drawn. See internal/connectors and connectors.go.
	Connectors connectors.Store
	// ConnectorPolicy is the proxy's upstream network policy. The zero value is
	// production's strict one; see connectors.Policy.
	ConnectorPolicy connectors.Policy
	// DialGuard, when set (MUSTER_DIAL_DENY_PRIVATE=1), is how the postgres
	// connector dials its database: a host that is, or resolves to, a
	// non-public address is refused at connect time. nil dials any host.
	DialGuard *safedial.Guard

	// Mirror is the optional MIRRORED-sessions plugin (internal/mirror). nil
	// means the plugin is off (MUSTER_MIRROR unset), which is the default: GET
	// /mirror/connect and the mirror terminal routes answer 404 and the sidebar
	// lists no mirrored entry. See mirror.go.
	Mirror Mirror

	// Flows is the browser-flow queue and its runner tokens (internal/flows,
	// migration 0012). nil (no database): every flow route answers 503 and
	// /flows says so.
	Flows flows.Store

	// Plugins is the plugin interface's store (internal/plugins, migration
	// 0015). nil means plugins are OFF (MUSTER_PLUGINS unset), which is the
	// default: every /plugin/* route and /plugins answer 404. See plugins.go.
	Plugins plugins.Store
	// PluginGateway resolves the owner's chief before a plugin message is handed
	// to it (agentgateway.Gateway satisfies it); the turn itself is chatTurn's,
	// over Gateway, so the chief has its tools on it. nil (or a nil Gateway) with
	// Plugins set: messages are stored and stay queued — nothing is delivered.
	PluginGateway plugins.Gateway

	// Pins is the per-user pins the session switcher sets and shows (internal/pins,
	// migration 0017). nil (no database): nothing is pinned, the switcher's Pins
	// view is empty, and the pin routes answer 404.
	Pins pins.Store

	// SessionTags is the per-user session tags (internal/sessiontags): the
	// session switcher's ⋯ → Tags…, the session headers' chips, and words the
	// palette and the dock's filter match. nil (no database): no session has
	// tags, and the tag routes answer 404.
	SessionTags sessiontags.Store

	// Recents is the per-user "recently viewed" entries (internal/recents,
	// migration 0018): the session switcher's Recent view, and where home goes
	// with no chief. nil (no database): no visit is recorded and Recent is empty.
	Recents recents.Store

	// WaitDone is each user's waiting windows marked Done on the Asks page
	// (internal/waitdone, migration 0243), kept across a restart until the
	// window waits again. nil (no database): a waiting card draws no Done.
	WaitDone waitdone.Store

	// SendQueue is the server-side send queue (internal/sendqueue, migration
	// 0019). nil (no database): no composer draws Queue, the queue routes answer
	// 404, and RunSendQueue does nothing.
	SendQueue SendQueue
	// SendQueueIdle is how long a target must have been idle before a queued
	// message is sent to it (MUSTER_SEND_QUEUE_IDLE); 0 is
	// sendqueue.DefaultIdleFor.
	SendQueueIdle time.Duration

	// AgentsIdleAfter is the Idle section's threshold (MUSTER_AGENTS_IDLE_AFTER,
	// ui.DefaultIdleSectionAfter when unset): an entry with no activity for longer
	// is drawn in the sidebar's collapsed "Idle (N)" group
	// (internal/ui/idle_section.go). 0 — the zero value, so every test
	// fixture that does not set it — draws no section.
	AgentsIdleAfter time.Duration

	// Focus is session focus (internal/focus, migration 0020): what each of a
	// user's sessions is working on. nil (no database): no entry has a focus
	// and the focus tools are not offered.
	Focus focus.Store
	// FocusSummarizer computes a focus from a transcript tail (the ScaleDown
	// summarizer through OpenRouter) — focus's only writer. nil: no focus is
	// ever written, and RunFocusRefresh does nothing.
	FocusSummarizer focus.Summarizer
	// CharterSummarizer writes an officer type's charter summary
	// (charter_summary.go: the focus summarizer's client, its own prompt).
	// nil: no summary is written, and an officer page's head shows none.
	CharterSummarizer CharterSummarizer
	// FocusRetention is how long a mirrored session's focus outlives the last
	// time a pass saw it (MUSTER_FOCUS_RETENTION); 0 keeps it forever.
	FocusRetention time.Duration

	// Suggest is SUGGESTED REPLIES (internal/suggest, suggest.go): the engine
	// a rendered view's turn end asks for a set, and the composer's routes
	// read. nil: no set is ever generated and the routes answer 404. Its Off
	// (MUSTER_SUGGEST=off) keeps the routes and generates nothing.
	Suggest *suggest.Engine
	// AskHeadlines is AN ASK'S HEADLINE SUMMARY (suggest.Headliner;
	// ask_headline.go): the one-line summary muster makes of a question whose
	// asker gave no headline, on the owner's OpenRouter key and only for an
	// owner who turned suggested replies on. nil: none is ever made, and an
	// ask with no headline shows its question's first sentence. Its Off
	// (MUSTER_ASK_HEADLINES=off) is the kill switch.
	AskHeadlines *suggest.Headliner

	// ChiefPrefs is each user's chief on/off toggle (internal/chiefpref,
	// migration 0060; chief_toggle.go). nil (no database): no user has a
	// stored choice, so the chief is on exactly when the user has a chief
	// agent (chiefOn), and the Account page cannot change it.
	ChiefPrefs chiefpref.Store

	// ChiefHost is THE CHIEF ON A HOST (MUSTER_CHIEF_RUNTIME=host;
	// chief_host.go, migration 0207): the machine each user chose for their
	// chief and the record of the spawn that started it there. nil (the
	// default): the host chief is offered nowhere — no Runs on picker, no
	// designation, and no chief tool on any mirror door. 🔴 THIS FIELD IS
	// THE OPT-IN (hostChiefOn reads it alone).
	ChiefHost chiefpref.HostStore

	// NotifyPrefs is each user's notification preferences (internal/notifypref,
	// migration 0094; notify_prefs.go): today "Show tmux session in
	// notifications". nil (no database): off for everyone, and the Account
	// page draws no switch.
	NotifyPrefs notifypref.Store

	// Branding is the instance's logo and display name (internal/branding,
	// migration 0105; branding.go, docs/branding.md). nil (no database): no
	// branding — every page draws the built-in mark, GET /api/instance
	// answers nothing set, /brand/* 404 and the writes answer 503.
	Branding branding.Store

	// ChiefNudge is the chief's STALL NUDGES' configuration (MUSTER_CHIEF_NUDGES,
	// chief_nudge.go; docs/chief-nudges.md) and ChiefNudges its decisions
	// (internal/chiefnudge, migration 0064). Either nil: the feature is off —
	// no sweep, no tab, and any queued nudge is refused at its paste.
	ChiefNudge  *ChiefNudges
	ChiefNudges chiefnudge.Store

	// ChiefPrimaryRolloverTokens is the automatic primary rollover's threshold
	// (MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS, chief_primary_rollover.go;
	// docs/chief.md#automatic-primary-rollover): a chief whose primary chat's
	// latest context fill is above it is given a fresh primary when idle. 0
	// (the zero value; the server's default is
	// DefaultChiefPrimaryRolloverTokens): the sweep does not run.
	ChiefPrimaryRolloverTokens int64

	// Episodes is session state's store (internal/sessionstate, migration
	// 0073; session_state.go): one row per stop of one of an owner's
	// sessions. nil (no database): no state pass runs. It does NOT depend on
	// ChiefNudge — the state, and the episodes, are code-only.
	Episodes sessionstate.Store

	// FleetDigest turns on the fleet digest (MUSTER_FLEET_DIGEST=1;
	// fleet_digest.go): the chief panel's digest card, its routes, and
	// fleet_list's fleet fields (state, episode, prs and the owner facts).
	// False, the default, is exactly the build before it: no card slot, the
	// routes answer 404, fleet_list's rows are as they were.
	FleetDigest bool
	// FleetCairn offers the chief session_arc and session_cairn_search
	// (session_cairn_search.go) and adds a session's arc to
	// session_context (MUSTER_FLEET_CAIRN=1; session_arc.go). The read runs on
	// the session's own host (its muster-mirror's Cairn client): the server
	// holds no Cairn credential. False, the default, is the build before it:
	// the tool is not listed and session_context adds nothing. On, fleet_list,
	// sessions_overview and the fleet report also carry an arc line per
	// session from each host's PUSHED, cached copy (fleet_arc.go), never read
	// live.
	FleetCairn bool
	// Fleet is the digest's marks (internal/fleet, migration 0147). nil (no
	// database): the digest keeps no "since you last looked" baseline and no
	// Fleet chat.
	Fleet fleet.Store
	// Managed is managed sessions (MUSTER_MANAGED_SESSIONS=1;
	// managed_sessions.go): their store, and ManagedZone the zone a day is
	// counted in for an owner whose browser named none. nil (the default, or no
	// database): no route answers, nothing is swept, and every session behaves as
	// it did before.
	Managed     managed.Store
	ManagedZone string
	// MorningReport is the morning report (MUSTER_MORNING_REPORT=1;
	// morning_report.go): its store and the server's report time. nil (the
	// default, or no database): no job runs and /morning answers 404.
	MorningReport *MorningReport
	// FleetPRStates is the GitHub App's pull-request read the fleet reader
	// asks for each session's pull requests' state (fleet_read.go), behind its
	// own two-minute cache — only for an owner the App admits
	// (githubAppForOwner). nil — no GitHub App — reads every state as unknown.
	// 🔴 THE PULL REQUESTS THEMSELVES ARE PRSessions' (session_prs), wired only
	// with session routing and PR mail (MUSTER_SESSION_ROUTING,
	// MUSTER_PR_MAIL_SENDERS): without that a session has no pull requests, and
	// the digest's Waiting on CI and Done groups stay empty whatever the App.
	FleetPRStates PRStateReader
	// SessionWakes is the lines owed to mirrored sessions for their owner's
	// decisions (internal/sessionwake, migration 0177; session_wake.go). nil
	// (no database): a mirrored session's answers stay pull-only, as before,
	// and drafts and pages notify nothing back. Wakes also need SendQueue
	// and Mirror.
	SessionWakes sessionwake.Store

	// Routes is session routing's store (internal/plugins/routes.go, migration
	// 0021) and Routing its configuration. Routing nil — MUSTER_SESSION_ROUTING
	// unset — is OFF: the chief's route_to_session tool is not offered,
	// POST /api/routes/{id}/reply answers 404, and the chief's plugin turns do
	// not mention routing.
	Routes  plugins.RouteStore
	Routing *Routing

	// TaskRouting is task routing's configuration (task_routing.go,
	// MUSTER_TASK_ROUTING). nil is OFF, the default: POST /plugin/v1/tasks
	// ignores route_to_chief and the chief's task_route_attention / task_forward
	// / agent_dispatch tools are not offered. ChiefDispatch is the ledger
	// agent_dispatch counts its caps from (the plugin store).
	TaskRouting   *TaskRouting
	ChiefDispatch plugins.DispatchStore

	// PRMail is pull-request → session routing's configuration
	// (MUSTER_PR_MAIL_SENDERS, pr_routes.go) and PRSessions its store
	// (migration 0055), which the host's hook fills through POST
	// /api/pr-sessions. PRMail nil — the variable unset — is OFF: that route
	// answers 404 and every message is handed on as before.
	PRMail     *PRMail
	PRSessions plugins.PRSessionStore
	// ClosedPRs settles a review of a pull request already merged or closed
	// instead of routing it, handing it back or asking about it (pr_closed.go).
	// nil — no GitHub App, or PR routing off — is OFF: every review is
	// handled as before.
	ClosedPRs *ClosedPRs

	// ChiefUsage is the chief's token telemetry (internal/chiefusage, migration
	// 0107; usage.go): one row per chief turn with its tokens, and who handled
	// each plugin message. nil (no database) records nothing and the usage
	// page answers 404. The routing rules (routing_rules.go) are the plugin
	// store's (ruleStore), present with plugins and session routing.
	ChiefUsage chiefusage.Store

	// AskAttempts is the answer-attempt log (internal/askattempt, migration
	// 0113; ask_attempts.go): one row per Submit or Dismiss of a question
	// card, and the Answers page (answers_page.go). nil (no database) records
	// nothing and the page answers 404.
	AskAttempts askattempt.Store

	// ErrorLog is where the chokepoints hand an error in (internal/errlog,
	// migration 0258; errors.go): its queue, written by its own goroutine.
	// nil hands them to errlog.Default (none: recorded nowhere). ErrorStore
	// is the same log read back — the Errors page, GET /api/errors, the
	// retention sweep; nil (no database) and the page says so.
	ErrorLog   *errlog.Recorder
	ErrorStore errlog.Store
	// ErrorReporter is this server's opt-in reporter (MUSTER_ERROR_REPORT_URL;
	// error_reports.go): nil — the default — sends nothing, and `muster
	// doctor` says reporting is off. ErrorIntake is this server acting as an
	// intake for other installs' reports (POST /api/error-reports): with a
	// database, always; nil answers 404.
	ErrorReporter *errlog.Reporter
	ErrorIntake   errlog.IntakeStore

	// FleetReport is the fleet-report request's configuration
	// (MUSTER_FLEET_REPORT_SENDERS, MUSTER_FLEET_REPORT_PATHS;
	// fleet_report.go). nil — the senders unset — is OFF: such a mail is handed
	// on as any other. The chief's fleet_report tool needs only Focus, and
	// lists pull requests only with PRSessions.
	FleetReport *FleetReport

	// MailResume is the mail resume's configuration (MUSTER_MAIL_RESUME_ALLOW,
	// MUSTER_MAIL_RESUME_OFF; mail_resume.go) and MailResumes its durable
	// record (migration 0056). nil — the allowlist unset — is OFF: mail for a
	// session no window shows goes to the chief, as before.
	MailResume  *MailResume
	MailResumes plugins.MailResumeStore

	// Attention is the attention queue's explicit asks (internal/attention,
	// migration 0025). nil (no database): the attention tools are not offered,
	// /asks answers 404, and no link is drawn.
	Attention attention.Store
	// AskLog is the ask log (internal/asklog, migration 0089; MUSTER_ASK_LOG):
	// every question an agent puts to its owner, with its answer, recorded
	// (ask_log.go). nil (the default, or no database): nothing is recorded,
	// and every capture point is a no-op.
	AskLog *AskLog
	// MirrorTokens authenticates a mirror host's token for the mirrored
	// sessions' MCP door (mirror_mcp.go) — *mirror.PGStore, the same table
	// /mirror/connect reads. nil: POST /mirror/mcp answers 404.
	MirrorTokens MirrorTokenAuth

	// SessionRuntimes is MUSTER_CHIEF_SESSION_RUNTIMES: the runtimes a chief
	// chat session may be started on besides its own kind (session_runtime.go).
	// Empty, the default: no picker is drawn and POST /agents/{id}/sessions
	// refuses a runtime.
	//
	// ⚠ IT GATES THE PICKER, NOT THE ROUTING. Plugin deliveries and `chief ask`
	// go to the chief's DEFAULT session (primarySession) whether or not this is
	// set, on any store with the 0030 half — so on such a deployment a plugin no
	// longer gets a session of its own even with this empty. That is the
	// operator's "one pinned default session" decision, not a leak of the flag.
	SessionRuntimes []string

	// Jobs is the machine job API's store (internal/jobs, migration 0037). nil
	// (no database): POST /api/jobs and GET /api/jobs/{id} answer 503.
	Jobs jobs.Store
	// JobWorkspace runs a job's in-instance steps: the worktree a sha job runs
	// in (created before its turn, removed after it), and the result_path read
	// and delete. nil (no provisioner): a job naming sha or result_path is
	// refused 501 when it is submitted, never accepted and then failed.
	JobWorkspace JobWorkspace
	// AccountFailover is the claude-code account failover
	// (internal/ccfailover.Service). nil (no claude-code kind, or no
	// provisioner): a job whose account hit its limit fails as before, and the
	// agent page shows no failovers.
	AccountFailover AccountFailover
	// LimitParks is the limit-park board (internal/limitpark.Board): which
	// agents' panes are parked on a STALE usage-limit menu. The officer
	// runtime reads it into each instance's state (InstanceState.LimitParked,
	// which the wake loop restarts) and forgets an instance's park when it
	// stops or starts one. nil (no usage poller): nothing is ever stale.
	LimitParks LimitParks
}

// LimitParks is the part of internal/limitpark.Board this package uses.
type LimitParks interface {
	Stuck(agentID int64) (why string, stuck, held bool)
	Stopped(agentID int64)
}

// AccountFailover is the part of internal/ccfailover.Service this package uses:
// the job runner's re-queue (AccountFailed + AwaitRebound), the pool
// submission's failover of a worker (AccountFailedForPool), a job's wait for
// its worker's replacement pod (Rebinding + AwaitRebound), the agent page's
// history (Events) and the officer runtime's hooks (UseHooks).
type AccountFailover interface {
	AccountFailed(ctx context.Context, agentID int64, account, failure, detail string) ccfailover.Result
	AccountFailedForPool(ctx context.Context, agentID int64, account, failure, detail string) ccfailover.Result
	AwaitRebound(ctx context.Context, r ccfailover.Result) error
	Rebinding(agentID int64) (ccfailover.Result, bool)
	Events(ctx context.Context, agentID int64, limit int) ([]ccfailover.Event, error)
	UseHooks(policy ccfailover.Policy, prepare ccfailover.Prepare)
	Allowed(a agents.Agent) (bool, string)
}

// JobWorkspace is the part of the agent lifecycle adapter the job runner uses
// (*agentprovision.Adapter implements it). Every method execs inside the
// agent's live instance.
type JobWorkspace interface {
	// PrepareJobWorktree creates job jobID's own git worktree of the agent's
	// repository at sha — which must be pull request pr's head of repo, or an
	// ancestor of it, fetched anonymously, or through the pod's deploy-key
	// holder when the agent's worker pool has a key — outside the agent's
	// checkout, with the agent configuration overlaid from the default branch
	// (from commit configRef of it when non-empty, refused unless the default
	// branch reaches it), or with none of it when StripsRepoConfig, and — with
	// baseSHA — that commit fetched the same way into
	// refs/muster-jobs/<jobID>-base, and returns its path. The agent's
	// checkout is not moved.
	PrepareJobWorktree(ctx context.Context, a agents.Agent, jobID int64, repo string, pr int, sha, configRef, baseSHA string) (string, error)
	// StripsRepoConfig reports whether a job on agent a gets NONE of the
	// repository's agent configuration, whatever it asks — decided by a's
	// worker pool (one with a deploy key), not by the job. For a pool job
	// before its worker is chosen, a carries only the pool's name.
	StripsRepoConfig(a agents.Agent) bool
	// PoolRepoRefusal is why agent a — of which only its WorkerPool, Repo and
	// Name are read — would be refused at spec build for working on a
	// repository other than its pool's deploy key's (agentspec.PoolRepoRefusal,
	// the very rule the build applies), or nil. A held dispatch asks it before
	// it is filed and before it is spent.
	PoolRepoRefusal(a agents.Agent) error
	// RemoveJobWorktree removes that worktree; one that is not there is not an
	// error.
	RemoveJobWorktree(ctx context.Context, a agents.Agent, jobID int64) error
	// ReadWorkspaceFile returns rel byte for byte, refusing a file over max
	// bytes: relative to job jobID's worktree for a positive jobID, to the
	// agent's working directory for zero.
	ReadWorkspaceFile(ctx context.Context, a agents.Agent, jobID int64, rel string, max int) ([]byte, error)
	// RemoveUntrackedWorkspaceFile deletes rel, relative to the agent's
	// working directory, unless the repository there tracks it; a file that
	// is not there is not an error. removed is false (with a nil error) for a
	// tracked file, which is left in place.
	RemoveUntrackedWorkspaceFile(ctx context.Context, a agents.Agent, rel string) (removed bool, err error)
}

// JobWorktreeSweeper is the optional part of a JobWorkspace that removes the
// job worktrees and refs earlier jobs left behind (*agentprovision.Adapter
// implements it). A JobWorkspace without it gets no sweep.
type JobWorktreeSweeper interface {
	// SweepJobWorktrees removes every job worktree of a's checkout and every
	// refs/muster-jobs/* ref, returning what it removed. The runner calls it
	// only while a's current job still reads running, so none is in use.
	SweepJobWorktrees(ctx context.Context, a agents.Agent) ([]string, error)
}

// MirrorTokenAuth resolves a presented mirror token to its row (ErrBadToken
// for none, a revoked one included). It runs under the system scope.
type MirrorTokenAuth interface {
	Authenticate(ctx context.Context, token string) (mirror.Token, error)
}

// SendQueue is the send queue's store as this package consumes it:
// *sendqueue.PGStore. The first eleven run under the request's principal;
// CancelUser and the embedded DispatchStore are the system scope's.
type SendQueue interface {
	Enqueue(ctx context.Context, it sendqueue.Item) (sendqueue.Item, error)
	List(ctx context.Context, t sendqueue.Target) ([]sendqueue.Item, error)
	Get(ctx context.Context, id int64) (sendqueue.Item, error)
	Cancel(ctx context.Context, id int64, now time.Time) (sendqueue.Item, error)
	HeadOf(ctx context.Context, t sendqueue.Target) (sendqueue.Head, bool, error)
	NotePaste(ctx context.Context, t sendqueue.Target, since int64) error
	Retry(ctx context.Context, id int64, stepUpAt time.Time, afterSince int64) (sendqueue.Item, error)
	Delete(ctx context.Context, id int64) error
	// Hold, SaveEdit and ReleaseEdit are a queued message's Edit
	// (send_queue_edit.go): the hold, its Save, its Cancel.
	Hold(ctx context.Context, id int64) (sendqueue.Item, error)
	SaveEdit(ctx context.Context, id int64, token, body string, stepUpAt time.Time) (sendqueue.Item, error)
	ReleaseEdit(ctx context.Context, id int64, token string) (sendqueue.Item, bool, error)
	// CancelUser is the system scope's: a disable or a sign-out everywhere
	// cancels everything the user still has queued — their own and what they
	// queued into their teams' windows (sendqueue.PGStore.CancelUser).
	CancelUser(ctx context.Context, user int64, now time.Time, detail string) (int, error)
	sendqueue.DispatchStore
}

// Routing is session routing's configuration (MUSTER_SESSION_ROUTING=1).
type Routing struct {
	// Allow is the per-owner sender allowlist whose routed answers are relayed
	// WITHOUT the owner's approval (MUSTER_ROUTE_RELAY_ALLOW); everyone else's
	// fall back to a pending draft.
	Allow plugins.RelayAllowlist
}

// Mirror is the mirror plugin as this package consumes it. *mirror.Service
// implements it. Hosts and Attach act for the principal on ctx: another user's
// hosts are not in Hosts and not attachable.
type Mirror interface {
	// ServeConnect is GET /mirror/connect: a host's muster-mirror dialling in.
	ServeConnect(w http.ResponseWriter, r *http.Request)
	// Hosts is the viewing principal's OWN hosts and their sessions: never a
	// team's (team sharing 2b.3 keeps it own-only for its ~50 callers that
	// pick an entry by host name alone).
	Hosts(ctx context.Context) []mirror.HostView
	// VisibleHosts is Hosts plus the principal's teams' hosts (viewer and
	// up, on a door that carries teams), each carrying its Owner. Its callers
	// are a ledger (visibleHostsCallers).
	VisibleHosts(ctx context.Context) []mirror.HostView
	// 🔴 EACH OF THE THREE BELOW TAKES A WINDOW: the tmux window id of the entry
	// (mirror.Window.ID), or "" for the session's ACTIVE window — the only
	// address a per-session host has, and what a URL with no `window` means.
	// The plugin resolves "" to an explicit window on a per-window host.

	// AttachWindow attaches a terminal to one window of one of the viewing
	// principal's host sessions, with Provisioner.AttachTerminal's shape so one
	// terminal bridge serves both.
	AttachWindow(ctx context.Context, host, session, window string, readOnly bool, stdin io.Reader, stdout io.Writer, resize <-chan provision.TermSize) error
	// WatchWindow streams the transcript of the Claude Code session in that
	// window's pane (the rendered view), resuming at (gen, offset) when it can,
	// until ctx ends.
	WatchWindow(ctx context.Context, host, session, window, gen string, offset int64, out func(mirror.Msg) error) error
	// PasteWindow types a message into that window's pane and presses Enter:
	// its Claude pane only, or its active pane whatever runs there (target).
	// The caller has already required the step-up; the plugin requires it
	// again. opts: mirror.ExpectTurn (a queued message: refused as
	// superseded if the window's turn moved) and mirror.ReportWindow (the
	// window id "" resolved to).
	PasteWindow(ctx context.Context, host, session, window, text string, target mirror.PasteTarget, opts ...mirror.PasteOption) error
	// AgentState is whether the Claude Code session in that window is busy,
	// idle or waiting, and since when — or why it is unknown (an older
	// muster-mirror reports none). What the send queue waits on.
	AgentState(ctx context.Context, host, session, window string) mirror.AgentState
	// ScrollWindow scrolls that window's active pane through its history in
	// tmux copy-mode by lines (positive is back). No step-up: see
	// mirror.Hub.ScrollWindow.
	ScrollWindow(ctx context.Context, host, session, window string, lines int) error
	// HostRanks is the viewing principal's hosts' registration ranks
	// (mirror.RanksByRegistration): what picks each host's icon
	// (ui.HostIconFor).
	HostRanks(ctx context.Context) map[string]int
	// LiveTokenHosts is the viewing principal's hosts holding an unrevoked
	// mirror token, sorted: the hosts expected to connect (GET /api/doctor).
	LiveTokenHosts(ctx context.Context) ([]string, error)
	// HostToken is the id of the token the viewing principal's host is
	// connected with now (GET /mirror/host tells a machine whether THE
	// connection under its name is its own).
	HostToken(ctx context.Context, host string) (int64, bool)
}

// GitHubApp is what the API reads from a configured GitHub App
// (*githubapp.App). An interface so a test can stand one in without a key.
type GitHubApp interface {
	Repos(ctx context.Context) ([]github.Repo, error)
	DefaultBranch(ctx context.Context, repo string) (string, error)
	ListPullRequests(ctx context.Context, agentID int64, repo, state string) ([]github.PullRequest, error)
	// Problem is the operator-facing reason the App cannot serve agentID now ("" if none).
	Problem(agentID int64) string
	// Access is the permission mode every agent token is minted with
	// (MUSTER_GITHUB_APP_ACCESS); each description of the connector's scope
	// reads it (githubAppScope), never a constant.
	Access() githubapp.Access
}

// UseExtensions attaches the dependencies. Call before Handler.
//
// 🔴 IT WRAPS Notes, AND THAT WRAP IS THE WHOLE REASON THIS FUNCTION EXISTS
// RATHER THAN A PLAIN FIELD ASSIGNMENT. internal/notes does not join the
// session table — it cannot, the table is another service's — so every
// SessionLink it returns has DetailAvailable=false until something composes it.
// This is the ONE place that happens. Doing it in handlers instead would be
// twenty-odd places to forget, and forgetting is SILENT: false renders the
// words "no transcript recorded" over a live transcript, with nothing logged
// and nothing 404ing. Upstream that exact conflation disguised a months-long
// outage as ordinary retention.
//
// ⚠ It is applied here rather than in the binary's wiring on purpose: this is
// the only door into s.ext, so a fixture and the binary get the same store.
func (s *Server) UseExtensions(ext Extensions) {
	s.extDefects = ext.defects()
	ext.Notes = withSessionLiveness(ext.Notes, ext.SessionLiveness)
	// The chief's own pool of open asks (attention.New.ChiefAskers): the store
	// asks, for every ask it files, which of the owner's agents are chiefs
	// (chiefAskerIDs, the one rule of whose asks are a chief's). Given to the
	// store itself, never a wrapper: a wrapper would hide the store's optional
	// interfaces (FollowedAsks, the team page card doors) from their callers.
	if st, ok := ext.Attention.(interface {
		UseChiefAskers(func(context.Context) []int64)
	}); ok {
		st.UseChiefAskers(s.chiefAskerIDs)
	}
	// The ask log (ask_log.go): its capture of attention asks is the store,
	// wrapped, so every path that creates or settles one is seen.
	s.askLog = nil
	if ext.AskLog != nil && ext.AskLog.Store != nil {
		s.askLog = newAskLogger(*ext.AskLog, s)
		if ext.Attention != nil {
			ext.Attention = askLoggingAttention{Store: ext.Attention, s: s}
		}
	}
	s.ext = ext
	if ext.AccountFailover != nil {
		ext.AccountFailover.UseHooks(s.failoverPolicy, s.failoverPrepare)
	}
	if ext.Mirror != nil {
		s.wireAsks(ext.Mirror)
	}
	s.pluginDeliverer = nil
	viaGateway := ext.PluginGateway != nil && ext.Gateway != nil
	if ext.Plugins != nil && ext.Agents != nil && (viaGateway || ext.ChiefHost != nil) {
		// 🔴 Turn IS chatTurn: the delivered message runs as an ordinary chat turn
		// WITH the chief's tools, never as a toolless send (plugins.TurnFunc).
		var gw plugins.Gateway = noPluginGateway{}
		if viaGateway {
			gw = ext.PluginGateway
		}
		// The chief on a host (MUSTER_CHIEF_RUNTIME=host, chief_host_turns.go):
		// its turn is a paste into its window. Nil without the opt-in, so a
		// host chief's row is never delivered to, as before.
		var hostTurn func(context.Context, agents.Agent, string) error
		if ext.ChiefHost != nil {
			hostTurn = s.hostChiefTurn
		}
		d, err := plugins.NewDeliverer(plugins.DelivererConfig{Store: ext.Plugins, Agents: ext.Agents, HostTurn: hostTurn, HostTurnLimit: mirror.MaxPaste,
			Gateway: gw, Turn: s.chatTurn, Logger: s.logger, Routing: messageRoutingOn(ext),
			// The session hint (sessions_overview.go): which live sessions may
			// already be on the message, computed here and appended to the turn.
			Hints: s.pluginHints(ext),
			// The chief's restricted tool set (the Compose chief's): the turn
			// names only tools it holds.
			Tools: s.ChiefTurnTools,
			// The chief's PRIMARY chat: the one place a delivery's session is picked.
			Primary: s.primarySession,
			// The gap between two delivered turns, under the claim: a primary
			// past the rollover's hard limit is rolled here
			// (chief_primary_rollover.go), and the turn runs in the new one.
			BeforeTurn: s.rollPrimaryBeforeDelivery})
		if err != nil {
			s.logger.Printf("plugins: no deliverer: %v", err)
		}
		s.pluginDeliverer = d
	}
	// 🔴 THE FORWARD'S TURN EXISTS ONLY WITH A GATEWAY, BY CONSTRUCTION — the
	// pluginDeliverer's shape. task_forward is reachable from POST /mcp, which
	// is not (and cannot be) wrapped in requireGatewayProvisioner, so the turn
	// is a field set here rather than a call the tool makes: on a gateway-less
	// deployment it is nil and the forward is stored without a turn
	// (TestATaskForwardWithoutAGatewayStoresTheMessageAndStartsNoTurn).
	s.taskForwardTurn = nil
	if ext.Gateway != nil && ext.Agents != nil {
		// notTyped: a forward is the chief's note or an upstream notice, never
		// a line the owner typed (chief_owner_release.go trusts that column).
		s.taskForwardTurn = func(ctx context.Context, a agents.Agent, session agents.ChatSession, text string) {
			s.startAgentTurn(ctx, a, session, text, notTyped, nil)
		}
	}
	// The answer delivery's turn (attention_delivery.go), set here for the same
	// reason: on a gateway-less deployment it is nil, and an answer stays
	// queued saying so — the answer route itself never reaches the gateway.
	s.answerTurn = nil
	if ext.Gateway != nil && ext.Agents != nil {
		s.answerTurn = s.runDeliveredTurn
	}
	s.connectProxy = nil
	if s.pgExec != nil {
		s.pgExec.Close()
	}
	s.pgExec = nil
	if ext.Connectors != nil {
		// Postgres connectors (connectors/postgres.go): the same store; their
		// queries run in this process, never through the HTTP proxy.
		s.pgExec = &connectors.PostgresExecutor{Store: ext.Connectors, Logger: s.logger, Dial: ext.DialGuard}
		s.connectProxy = &connectors.Proxy{
			Store:            ext.Connectors,
			Policy:           ext.ConnectorPolicy,
			Logger:           s.logger,
			OnGrantRequested: s.onConnectorRequested,
			AutoApprove:      s.approveFromStanding,
			OnPendingRefusal: s.onPendingRefusal,
			// The SAME signal EndStreams cancels: a relayed event stream ends with
			// this package's own streams, on whichever listener it arrived.
			StreamsEnd: s.streams.context(),
		}
		// The standing public read is served on the GitHub App's own hosts when
		// one is configured (the same platform its tokens are minted for), and
		// on github.com / api.github.com otherwise (connectors' defaults).
		if h, ok := ext.GitHubApp.(interface{ Hosts() (git, api string) }); ok && ext.GitHubApp != nil {
			s.connectProxy.GitHubGitHost, s.connectProxy.GitHubAPIHost = h.Hosts()
		}
	}
}

// defects lists wiring mistakes that must not be SERVED with, as opposed to
// dependencies that are merely absent.
//
// 🔴 THE DISTINCTION IS "DEGRADES VISIBLY" VERSUS "LIES SILENTLY", AND IT IS
// THE ONLY test applied here. A nil connector store is not a defect: the
// Connectors tab is simply not drawn, which is TRUE — this server has no
// connector store. A notes store with no liveness probe IS a defect: every transcript
// row renders "no transcript recorded" over transcripts that may be perfectly
// alive, and there is no request that fails, nothing logged, and nothing for an
// operator to notice. The first is a configuration; the second is a page that
// states a falsehood.
//
// 🔴 THE CONSEQUENCE IS /readyz, NOT A PANIC, AND THAT IS DELIBERATE. A panic
// in a wiring call is a crash loop that takes the whole service down over a
// feature; a readiness failure keeps the process up, keeps /health green for
// liveness, and keeps the pod OUT OF SERVICE until someone reads the reason —
// which handleReady prints. It is the loudest signal that is not also an
// outage.
//
// ⚠ IT IS A METHOD ON Extensions, NOT ON Server, SO IT CAN BE TESTED WITHOUT
// ONE — and so a future second caller (a config validator, a boot log) reaches
// the same list rather than writing a second one.
func (e Extensions) defects() []string {
	var out []string
	if e.Notes != nil && e.SessionLiveness == nil {
		out = append(out, "Notes is wired but SessionLiveness is not: every task's transcript "+
			"links would render \"no transcript recorded\" whether or not a transcript exists, "+
			"silently and on every surface. Wire a liveness probe (internal/router satisfies it) "+
			"or leave Notes unset.")
	}
	// ⚠ A SECOND ENTRY USED TO SIT HERE: a wired Provisioner beside a wired
	// privilege store with no applier. The privilege subsystem was removed whole
	// (superseded by connectors), so there is no grant to render and nothing for
	// that entry to refuse.

	// 🔴 A FORGOTTEN NAMESPACE PREFIX IS THE "LIES SILENTLY" SHAPE IN
	// ITS PUREST FORM, AND IT IS THE DEFECT THIS ENTRY WAS ADDED FOR. Every agent
	// row this server writes records AgentNamespacePrefix+name. Nothing places
	// anything with that value — it is recorded, served on GET /api/agents and
	// labelled onto the instance's objects — so a prefix that does not match the
	// driver's produces rows naming namespaces that hold nothing, with no failing
	// request, nothing logged, and nothing for an operator to notice. That is
	// exactly what shipped: `devpod-lively-newt` on the row, `muster-agent-lively-newt`
	// in the cluster.
	//
	// 🔴 IT IS A DEFECT RATHER THAN A DEFAULT *BECAUSE* THE DEFAULT EXISTS.
	// AgentNamespace resolves an empty prefix to agents.NamespacePrefix, which is
	// what keeps ~20 struct-literal test fixtures from having to set it — and is
	// therefore precisely what would let a production wiring omit it and look
	// fine. The binary always resolves a non-empty prefix
	// (agents.ResolveNamespacePrefix, from internal/cmd/server's config load), so
	// empty HERE, with agents creatable, can only mean the wiring was dropped.
	//
	// ⚠ IT IS GATED ON Provisioner AS WELL AS Agents ON PURPOSE. With no
	// provisioner there is no driver to disagree with and no route that can create
	// an agent (all three callers of createAndDispatchAgent sit behind
	// requireLifecycleProvisioner), so the value is inert and refusing to serve
	// over it would be the "configuration, not a page that states a falsehood"
	// case this function's header rules out.
	if e.Agents != nil && e.Provisioner != nil && e.AgentNamespacePrefix == "" {
		out = append(out, "Agents and Provisioner are wired but AgentNamespacePrefix is empty: "+
			"every agent row created here would record agents.NamespacePrefix+name while the "+
			"provisioning driver places the instance under the prefix IT was configured with "+
			"(MUSTER_AGENT_NAMESPACE_PREFIX). Nothing fails when those disagree — the value is "+
			"recorded, served on GET /api/agents and labelled onto the instance's objects, and "+
			"nothing places anything with it — so `kubectl -n <what the row says>` returns "+
			"nothing and reads as \"never provisioned\" while the instance runs one namespace "+
			"over. That is a shipped defect, not a hypothetical. Set it from the same config "+
			"value the driver gets: internal/cmd/server passes cfg.AgentNamespacePrefix, which "+
			"agents.ResolveNamespacePrefix has already defaulted.")
	}
	return out
}

// AgentNamespace is the ONE expression that turns an agent's slug name into the
// namespace its row records.
//
// 🔴 IT IS A METHOD ON Extensions, NOT A PACKAGE FUNCTION, SO IT CANNOT BE CALLED
// WITHOUT THE DEPLOYMENT'S PREFIX IN HAND. The defect it replaces was a
// zero-argument call — agents.NamespaceFor(name) — that captured a package
// constant while the driver used the configured prefix; every line of the caller
// looked correct. Reaching this value now requires holding the wiring that
// carries the prefix, and defects() refuses to serve when that wiring is empty
// beside a creatable agent.
//
// ⚠ IT IS EXPORTED FOR THE GUARD AS WELL AS THE HANDLER.
// TestTheStoredNamespacePrefixIsWhatTheDriverIsConfiguredWith calls it from
// internal/cmd/server and compares the result against the namespace the real
// driver is OBSERVED to create — which is only a claim about the production path
// if the guard and the handler evaluate the same expression, rather than two
// copies of it.
func (e Extensions) AgentNamespace(name string) string {
	return agents.NamespaceFor(e.AgentNamespacePrefix, name)
}

// ProvisionerUnwiredField is the JSON key both provisioner wrappers set to `true` on
// its 503 body.
//
// 🔴 IT IS THE FIELD, NOT THE SENTENCE, THAT A CLIENT BRANCHES ON — the same
// shape HookUnarmedField gives the machine tier, and for a sharper reason. Every
// OTHER 503 a caller meets on these routes is a transient outage worth retrying;
// this one is a permanent property of the BUILD, and a client that cannot tell
// them apart retries for ever against a server whose answer can never change.
// A discriminator made of prose is one a reword silently breaks.
const ProvisionerUnwiredField = "provisionerUnwired"

// The provisioner wrappers refuse a route that cannot do its work without
// Extensions.Provisioner, rather than letting the handler reach a nil interface.
//
// 🔴 THIS EXISTS BECAUSE "REGISTERED AND REFUSES" WAS NOT TRUE, AND THE BOOT
// BANNER SAID IT ON EVERY START. Measured against the image this tree builds,
// with Provisioner nil (the only state internal/cmd/server can be in today):
// POST /agents answered 200 and rendered a card while the row sat
// `provisioning` for ever; POST /agents/{id}/start answered 200 with 3,590
// bytes of card HTML; POST /agents/{id}/stop answered 200; DELETE /agents/{id}
// answered 200 and htmx removed the card while the row was still there on the
// next read; and GET /agents/{name}/logs/stream answered 200 with `: connected`
// and then EOF, which a reader sees as "this agent has no logs".
// muster_panics_total{source="goroutine"} stood at 4. Every one of those is a
// surface stating a falsehood with nothing logged where a user is looking.
//
// 🔴 IT IS THE SAME OBSERVABLE doc_seams.go ENTRY 1 ARGUES AGAINST. That entry
// refuses to wire a FAKE provisioner because a fake "would make the agent pages
// LOOK operational: dispatch would report success, no pod would exist, and the
// agent would sit in `provisioning` for ever." Wiring nil produced exactly that,
// byte for byte. The nil was never the honest option on its own — this wrapper
// is what makes it one.
//
// 🔴 WHY A WRAPPER AND NOT A defects() ENTRY, STATED SO THE NEXT READER DOES NOT
// RE-OPEN IT. Adding `Provisioner == nil && Agents != nil` to defects() would
// fail /readyz, which is fail-closed and simpler — and would make this module
// UNDEPLOYABLE until the provisioner adapter lands, taking the task board, notes,
// repos and projects down with a seam that is open on purpose. The
// refusal belongs at the routes that cannot work, not at the whole process. With
// this wrapper a nil Provisioner moves from the "lies silently" side of
// defects()'s own line to the "degrades visibly" side, which is precisely why it
// is NOT listed there.
//
// ⚠ IT IS THE INNER WRAPPER, WITH AUTH OUTSIDE IT, AND THE ORDER IS LOAD-BEARING.
// Registered as requireSession(requireLifecycleProvisioner(h)) the session check runs
// first, so an anonymous caller is refused before this reply can tell them which
// dependencies this deployment has wired. The reverse order turns every one of
// these routes into an unauthenticated probe of the server's build.
//
// ⚠ IT DOES NOT MOVE THE ROUTE GOLDEN, WHICH IS WHY THE ROUTES STAY REGISTERED.
// The golden records patterns only (see routes_golden_test.go's KNOWN LIMIT
// banner), and a wrapper changes the handler, not the pattern. doc_seams.go
// entry 1 says the golden moving for this nil would itself be a defect; it does
// not move.
// 🔴 THERE ARE TWO WRAPPERS NOW, NOT ONE, AND EVERY WORD ABOVE STILL APPLIES TO
// BOTH. The split is described on [Gateway]: one nil used to gate nine routes, so
// wiring the seven lifecycle ones meant also claiming the two chat ones. Each
// wrapper refuses at the same door, in the same vocabulary, naming the dependency
// the route actually needs — which is the reason the split was preferred over an
// adapter whose chat methods returned a rendered refusal from inside a handler.
// One condition, one refusal shape.
func (s *Server) requireLifecycleProvisioner(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.lifecycleServed() {
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error": "this build has no agent provisioner wired, so it cannot " +
					"provision, start, stop, destroy or stream logs from an agent. " +
					"This is a declared seam, not an outage and not your credential: " +
					"see internal/cmd/server/doc_seams.go entry 1.",
				ProvisionerUnwiredField: true,
			})
			return
		}
		next(w, r)
	}
}

// lifecycleServed reports whether this server holds an agent provisioner: the
// predicate behind requireLifecycleProvisioner's 503 (start, stop, delete,
// logs, terminal, the chief's provision and replace).
func (s *Server) lifecycleServed() bool { return s.ext.Provisioner != nil }

// dispatchServed reports whether this server can DISPATCH an agent: a
// provisioner, and not one that runs the chief alone (Extensions.ComposeChief).
// It is the ONE predicate behind requireDispatchServed's 503 (POST
// /api/agents) AND every surface that offers a dispatch: agent_dispatch's
// targets and the task actions' dispatch offer. (It also drew the web UI's
// dispatch "+", sheet and task-card button until docs/design/chief-dispatch.md
// phase 2 deleted them.) A surface that decided "can this server dispatch?"
// from anything else could offer a dispatch over the very 503 this answers —
// which is what a docker compose install (MUSTER_AGENT_PROVISIONER unset, so
// `none`) shipped with, and what the Compose chief's provisioner would bring back.
//
// ⚠ IT IS NOT "A DISPATCH WILL SUCCEED". A wired provisioner whose kickoff is
// undeliverable still answers a dispatch with a 409 naming why
// (Provisioner.KickoffUndeliverableReason) while a stopped create works.
func (s *Server) dispatchServed() bool { return s.lifecycleServed() && s.ext.ComposeChief == nil }

// requireDispatchServed is POST /api/agents' second door, inside
// requireLifecycleProvisioner: a provisioner that runs the chief alone (the
// Compose chief) refuses a dispatch with requireLifecycleProvisioner's 503
// shape (ProvisionerUnwiredField, which the dispatch sheet reads) and a
// sentence saying why.
func (s *Server) requireDispatchServed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.dispatchServed() {
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error":                 ComposeDispatchRefusal,
				ProvisionerUnwiredField: true,
			})
			return
		}
		next(w, r)
	}
}

// requireGatewayProvisioner is the chat half. See requireLifecycleProvisioner.
func (s *Server) requireGatewayProvisioner(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.ext.Gateway == nil {
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error": "this build has no agent gateway wired, so it cannot chat " +
					"with an agent. Provisioning may still work — the two are separate " +
					"dependencies. This is a declared seam, not an outage and not your " +
					"credential: see internal/cmd/server/doc_seams.go entry 1.",
				ProvisionerUnwiredField: true,
			})
			return
		}
		next(w, r)
	}
}

// ProfileReapplier reconciles a running instance to a freshly-rendered spec, which
// rolls it. Optional: the model-change path type-asserts for it, so a nil
// provisioner is unaffected.
//
// ⚠ THE NAME IS HISTORICAL. It was written for the privilege grant path, which
// re-rendered an agent's granted-profile env into its pod; that path is gone and
// the model change is the only caller. It reconciles the WHOLE spec, not
// "profiles".
//
// ⚠ ITS PREVIOUS WORDING WAS "re-applies an agent's granted-profile env/kubeconfig to
// its running POD (a HELM UPGRADE; the pod rolls)" — the same helm-and-pod vocabulary
// removed from Destroy and StreamLogs below, and missed in the same sweep
// that removed them. It is false of the only implementation (which calls the driver's
// Update), false for a driver with no pods, and it names a mechanism the provisioner
// contract deliberately does not have.
type ProfileReapplier interface {
	ReapplyProfiles(ctx context.Context, agentID int64) error
}

// Provisioner is the agent-instance LIFECYCLE driver the agent handlers depend
// on: bring one into existence, scale it, destroy it, read its state and its
// logs. It is defined here (consumer side) so this package does not import the
// heavy cluster dependencies unless the binary wires a real provisioner in.
//
// ⚠ CHAT IS NOT HERE ANY MORE — see [Gateway] for why the two are separate.
type Provisioner interface {
	// Dispatch provisions an instance for the agent when kickoff is true, and
	// creates NOTHING when it is false — see the note below on both halves.
	//
	// 🔴 THIS DOC USED TO DESCRIBE BEHAVIOUR NO IMPLEMENTATION HAS. It read
	// "provisions a pod for the agent and, when kickoff is true, sends the note as
	// the first message once the gateway is reachable", which is wrong twice over
	// for internal/agentprovision — the only implementation in this module:
	//
	//   - it does NOT send the note. Delivery needs an api.Gateway and there is no
	//     implementation of one here, so the non-delivery is recorded on the row
	//     instead (agentprovision.UndeliveredKickoffReason). An interface doc
	//     promising a delivery is how a future implementer comes to call
	//     SetKickedOff, which is the one thing that package must never do.
	//   - kickoff=false creates NOTHING rather than provisioning-then-storing-
	//     stopped. The caller's OTHER action is a stopped create (POST /api/agents
	//     start: false, which replaced the UI's "Save for later"), whose gate check
	//     (agent_create_api.go, the `gate:<reason>` refusal) allows it on the
	//     stated grounds that it "provisions nothing". createAndDispatchAgent no
	//     longer calls Dispatch for that create at all (it inserts the row
	//     `stopped`); kickoff=false is still part of this contract.
	//
	// An implementer that provisions on kickoff=false, or that reports a delivery
	// it did not make, is wrong against this interface — not merely different.
	//
	// 🔴 REFUSING A KICKOFF IT CANNOT DELIVER IS ALSO LEGAL, AND IS WHAT
	// internal/agentprovision NOW DOES when nothing in its process could deliver
	// one: it creates nothing and returns an error
	// (agentprovision.ErrKickoffUndeliverable). The paragraph above describes the
	// CREATE-THEN-RECORD path. Both are honest; what this interface forbids is the
	// third option, doing the expensive half and reporting success.
	//
	// ⚠ THIS USED TO SAY CREATE-THEN-RECORD WAS "the gateway-configured one only",
	// WHICH MADE A CONFIGURED GATEWAY SOUND SUFFICIENT. It was not while nothing
	// CALLED the gateway. internal/agentkickoff now does, and the first bullet
	// above is superseded for a deployment that names a gateway: the adapter
	// still never sends the note itself, but it records no non-delivery either —
	// it creates the instance and leaves the owed row to that deliverer, which is
	// the one place SetKickedOff is called. See agentprovision.KickoffDeliveryWired.
	//
	// ✅ AND THE REFUSAL NOW REACHES THE CALLER, through
	// KickoffUndeliverableReason below rather than through this method. This
	// paragraph read "THE CALLER OF THIS METHOD IN THIS PACKAGE CANNOT SURFACE THAT
	// REFUSAL … A refusal an operator can see needs a synchronous check in the
	// create handler, before the row", and that check exists: handleAPIAgentCreate
	// answers 409 with the reason before Agents.Create. The asynchronous half is
	// unchanged and still true of THIS method — createAndDispatchAgent calls it
	// inside safeGo, after the row exists — which is why the pre-flight is a
	// separate question rather than a different return value here.
	//
	// 🔴 ctx CARRIES THE CALLER'S PRINCIPAL, NOT ITS DEADLINE (all four lifecycle
	// methods). The work outlives the request (these run inside safeGo), so an
	// implementation must detach from ctx's cancellation — context.WithoutCancel —
	// but keep its values: under row-level security every store read and write
	// the operation makes acts as ctx's principal, and a context.Background()
	// budget would see no rows (accounts PR 3a).
	Dispatch(ctx context.Context, agentID int64, kickoff bool) error
	// Start brings a stopped or never-provisioned agent up, creating its instance
	// when the driver reports the backend does not have one.
	//
	// ⚠ IT DOES NOT KICK OFF, AND THIS DOC SAID IT DID. It read "(kicking off if
	// pending)" — the same retracted claim Dispatch's doc above corrects, left
	// behind in the sibling method for one round. The only implementation records
	// the non-delivery instead; see agentprovision.UndeliveredKickoffReason.
	Start(ctx context.Context, agentID int64) error
	// Stop scales a running agent down to zero replicas, keeping its declaration.
	// An instance the backend does not have is already stopped, not an error.
	Stop(ctx context.Context, agentID int64) error
	// Destroy removes the instance and everything the driver created for it, then
	// deletes the stored row.
	//
	// ⚠ IT DELETES THE ROW ONLY WHEN THE BACKEND HOLDS NOTHING, and this doc did
	// not say so — which is the contract the lifecycle adapter added. A terminal
	// ownership refusal or an unreachable backend KEEPS the row, because the row is
	// then the only record of a live instance.
	//
	// ⚠ ITS PREVIOUS WORDING WAS "uninstalls the release and deletes the
	// namespace" — helm and Kubernetes vocabulary in an interface whose Instances
	// doc makes a 🔴 point of having removed exactly that, and false for any driver
	// without namespaces.
	Destroy(ctx context.Context, agentID int64) error
	// Instances returns the live state of every agent workload, for status
	// reconciliation.
	//
	// 🔴 IT IS provision.Instance, NOT A POD, AND THE RENAME IS THE CARVE. The
	// method this replaces was `Pods` returning a Kubernetes-shaped struct, which
	// made every status consumer in this package a Kubernetes consumer by
	// transitivity. The provisioner contract's own vocabulary is what lets
	// agents.ComputeStatus answer for an agent running under any driver.
	Instances(ctx context.Context) ([]provision.Instance, error)
	// StreamLogs follows the agent's instance output, invoking emit per line.
	StreamLogs(ctx context.Context, a agents.Agent, emit func(string)) error
	// AttachTerminal attaches a terminal to the agent's live session until ctx
	// ends or the session's client exits: what is written to stdin is typed,
	// what the terminal shows arrives on stdout, and each size on resize is
	// applied. readOnly attaches a client that cannot type.
	//
	// It refuses — agents.ErrNoTerminal for a kind with no session,
	// provision.ErrUnsupported for a driver that cannot exec — rather than
	// returning without having attached anything.
	//
	// ⚠ ON THE INTERFACE RATHER THAN TYPE-ASSERTED, for the reason
	// KickoffUndeliverableReason below gives: an optional interface an adapter
	// forgets yields ok=false with no trace, and the terminal route would then
	// refuse every agent while every capability reported it could exec.
	//
	// lane is the CLI in the agent's pod: agents.SessionTerminalLane of the
	// chat session the Terminal view shows (TerminalPrimary for a worker).
	AttachTerminal(ctx context.Context, a agents.Agent, lane agents.TerminalLane, readOnly bool, stdin io.Reader, stdout io.Writer, resize <-chan provision.TermSize) error
	// KickoffUndeliverableReason answers why this process cannot deliver an
	// agent's FIRST TURN, and "" when it can. It must not create, write or
	// provision anything: it is the question Dispatch answers by refusing, asked
	// before anything exists to refuse over.
	//
	// 🔴 IT IS ON THIS INTERFACE RATHER THAN BEING A TYPE ASSERTION, AND THE
	// POLARITY OF THE FAILURE IS WHY. An optional interface that an
	// implementation does not satisfy yields ok=false and leaves NO TRACE —
	// doc_seams.go entry 3 is about exactly that — and here the no-trace branch
	// is the permissive one: no pre-flight, so a dispatch the deployment cannot
	// satisfy answers 200 again and the operator is back to reading a `running`
	// card over an agent nobody told what to do. A method on the interface makes
	// omitting it a compile error instead.
	//
	// 🔴 A CALLER MUST NOT RE-DERIVE THIS FROM ITS OWN CONFIGURATION. The answer
	// has to be the SAME fact the implementation's own Dispatch branches on, or
	// the pre-flight and the dispatch disagree — which is worse than no
	// pre-flight, because it refuses requests that would have worked or admits
	// ones that will not. internal/agentprovision returns the field Dispatch
	// reads; see its own doc on why.
	//
	// ⚠ "" IS DELIVERABLE, so the zero return is the permissive one. The
	// fail-closed argument lives on agentprovision.Config.KickoffDeliverable,
	// where a wiring can FORGET a struct field; a method cannot be forgotten.
	KickoffUndeliverableReason() string
}

// Gateway is the agent CHAT surface: talking to a running instance's model
// gateway.
//
// 🔴 IT IS A SEPARATE INTERFACE FROM Provisioner, AND THE SPLIT IS THE WHOLE
// POINT. Both used to be one, behind one nil and one wrapper, so the seven
// LIFECYCLE methods could not be wired without also claiming the two CHAT ones.
// That is not a packaging preference: provision.Provisioner — the driver contract
// a lifecycle adapter is built on — has no notion of a chat turn at all, so an
// adapter over it can implement the seven honestly and the two not at all. Behind
// one interface the only ways to express that were to wire a stub (which
// doc_seams.go entry 1 rejects, because dispatch reporting success over a pod that
// does not exist is the defect the wrapper was built to remove) or to leave
// lifecycle unwired for as long as chat is. Two interfaces make "lifecycle works,
// chat honestly refuses" sayable.
//
// ⚠ A DEPLOYMENT MAY WIRE EITHER, BOTH, OR NEITHER, and each combination has a
// truthful rendering. Chat without lifecycle is unusual but not incoherent — an
// installation whose instances are provisioned by something else entirely.
type Gateway interface {
	// Chat sends a user message to the agent gateway under the given chat-session
	// key (each session = an independent gateway context), streaming assistant
	// deltas to emit, and returns the full assistant reply. It carries no tools.
	//
	// ⚠ IT DOES NOT RETURN agents.ErrResponsesUnsupported, AND THE ASYMMETRY WITH
	// ChatWithTools BELOW IS THE POINT. An implementation picks the transport
	// itself — the one documented on agentgateway.Gateway.Chat runs over the
	// responses endpoint and drops to chat-completions on a 404 — because no caller
	// has information about which wire format an agent's image speaks. There is
	// nothing for a caller to branch on here, so a caller that received that
	// sentinel from ChatWithTools has exactly one move: call this.
	Chat(ctx context.Context, a agents.Agent, sessionKey, message string, emit func(string)) (string, error)
	// ChatWithTools runs a tool-enabled turn via the gateway's responses API
	// under the given chat-session key: the model gets the native function tools
	// and dispatch executes each call in-process. emit (nil-safe) streams live
	// text/thinking deltas plus tool_call/tool_result events as the loop runs.
	// Returns agents.ErrResponsesUnsupported when the agent's gateway lacks the
	// responses API, so the caller can fall back to Chat.
	ChatWithTools(ctx context.Context, a agents.Agent, sessionKey, instructions, message string, tools []agents.ToolDef, dispatch agents.ToolDispatch, emit agents.StreamEmit) (string, error)
}

// AgentKinds is the dispatch side of agent kinds (internal/cmd/server implements it
// over internal/ccpool and internal/credentials).
//
// 🔴 EVERY ACCOUNT QUESTION IS ASKED FOR AN OWNER. Members bring their own
// credentials (accounts plan, operator decisions): the names a member's form
// lists, the account a member's dispatch selects and whether a kind is usable
// at all are answers about THAT member — never the deployment's pool, which is
// the admin's.
type AgentKinds interface {
	// Enabled is the kinds a dispatch may name, in picker order. It always
	// includes agents.KindGateway.
	Enabled() []string
	// ClaudeAccounts is owner's Claude account NAMES (never tokens), for the
	// pin picker.
	ClaudeAccounts(ctx context.Context, owner int64) ([]string, error)
	// SelectClaudeAccount picks the account owner's new claude-code agent runs
	// on, from owner's accounts only, or returns the pin when it names one of
	// them. An error is a dispatch refusal.
	SelectClaudeAccount(ctx context.Context, owner int64, pin string) (string, error)
	// Unavailable maps each enabled kind owner has NO credential for to the
	// sentence telling them what to add. Absent = usable.
	Unavailable(ctx context.Context, owner int64) map[string]string
	// ClaudeAccountStates is what the account pool knows about each of
	// owner's Claude accounts (auth-failed under its current token, last
	// rate-limited), for the job API's worker-pool selection (createPoolJob).
	ClaudeAccountStates(ctx context.Context, owner int64) (map[string]ccpool.AccountState, error)
}

// ClaudeAccountHealth is an optional extension of [AgentKinds]: whether one of
// owner's Claude accounts can authenticate. "" means usable; a sentence says why
// not. The chief replacement asks it before deleting anything
// (chief_replace.go); dispatch does not, because a pin there is an override.
// internal/cmd/server's kindSet implements it (asserted there).
type ClaudeAccountHealth interface {
	ClaudeAccountAuthFailure(ctx context.Context, owner int64, account string) (string, error)
}

// enabledKinds is Extensions.Kinds.Enabled with the nil case resolved.
func (e Extensions) enabledKinds() []string {
	if e.Kinds == nil {
		return []string{agents.KindGateway}
	}
	return e.Kinds.Enabled()
}

// kindEnabled reports whether a dispatch may ask for kind.
func (e Extensions) kindEnabled(kind string) bool {
	for _, k := range e.enabledKinds() {
		if k == agents.ResolveKind(kind) {
			return true
		}
	}
	return false
}
