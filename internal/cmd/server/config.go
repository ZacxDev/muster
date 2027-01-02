package server

import (
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/pages"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/agentspec"
	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/clientaddr"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/githubapp"
	"github.com/ZacxDev/muster/internal/jobs"
	"github.com/ZacxDev/muster/internal/loopback"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/morning"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/safedial"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/suggest"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/usageping"
)

// defaultPort is the port this service listens on when MUSTER_PORT is unset.
//
// ⚠ IT IS NOT 8104. That is the permission router's port, and the two services
// are expected to run side by side on the same host during the extraction — a
// shared default would make "which process is answering" a question rather than
// a fact.
const defaultPort = 8105

// Environment variable names.
//
// 🔴 EVERY NAME IS SPELLED EXACTLY ONCE, HERE, AND THAT IS NOT TIDINESS. The
// finding this file answers is that internal/api and internal/ui document a
// dozen MUSTER_* variables in their comments and NOTHING READ ANY OF THEM —
// there was no binary to read them. A second spelling in a wiring call is how
// that state comes back one variable at a time: the comment says one name, the
// code reads another, and the operator sets the one the comment names.
//
// 🔴 THE CITATION THAT USED TO CLOSE THIS PARAGRAPH NAMED A GUARD THAT WAS
// NEVER WRITTEN. It read "envNamesAreDocumented asserts these constants against
// the documentation"; enumerated over the module, that identifier had exactly
// one occurrence — the sentence itself. It slipped
// TestEveryCitedTestExistsOrIsLedgered because that gate resolves `Test[A-Z]…`
// names only, and a lower-case one is invisible to it. Cite a guard by its
// `Test*` name, which is the spelling the gate can check; see the KNOWN LIMIT
// banner in internal/modulegate/citations_test.go.
//
// What actually holds this paragraph up is
// TestEveryServerEnvNameIsSpelledOnceAndRead (config_env_names_test.go): every
// environment-variable literal in this binary's sources is one of the constants
// below, and every constant below is read somewhere outside this block.
const (
	envPort     = "MUSTER_PORT"
	envDatabase = "DATABASE_URL"
	// The /metrics listener's port (api.MetricsHandler): unset means /metrics
	// is not served at all. Never the main, browser or connect port.
	envMetricsPort = "MUSTER_METRICS_PORT"

	envUIPassword    = "MUSTER_UI_PASSWORD"
	envHookToken     = "MUSTER_HOOK_TOKEN"
	envServiceToken  = "MUSTER_SERVICE_TOKEN"
	envSecureCookies = "MUSTER_SECURE_COOKIES"

	// Accounts PR 4: the human tier's mode and muster's GoTrue. See
	// internal/api/accounts.go and validateAuthMode.
	envAuthMode     = "MUSTER_AUTH_MODE"
	envGoTrueURL    = "MUSTER_GOTRUE_URL"
	envGoTrueSecret = "MUSTER_GOTRUE_JWT_SECRET"
	envBrowserPort  = "MUSTER_BROWSER_PORT"

	envPublicURL = "MUSTER_PUBLIC_URL"

	// Single sign-on through one OpenID Connect provider (internal/oidc,
	// internal/api oidc_signin.go; validateOIDC). Off unless the issuer is set;
	// gotrue mode only.
	envOIDCIssuer           = "MUSTER_OIDC_ISSUER"
	envOIDCClientID         = "MUSTER_OIDC_CLIENT_ID"
	envOIDCClientSecret     = "MUSTER_OIDC_CLIENT_SECRET"
	envOIDCClientSecretFile = "MUSTER_OIDC_CLIENT_SECRET_FILE"
	envOIDCRequiredRole     = "MUSTER_OIDC_REQUIRED_ROLE"
	envOIDCRolesClaim       = "MUSTER_OIDC_ROLES_CLAIM"
	envOIDCLabel            = "MUSTER_OIDC_LABEL"

	// Whose forwarding header names a request's client (internal/clientaddr):
	// both or neither. Unset, the TCP peer on every listener.
	envTrustedProxies = "MUSTER_TRUSTED_PROXIES"
	envClientIPHeader = "MUSTER_CLIENT_IP_HEADER"
	// envDirectClients declares the other topology: clients connect straight to
	// muster, with no proxy in front. In gotrue mode one of the two is required
	// (validateClientTopology).
	envDirectClients = "MUSTER_DIRECT_CLIENTS"

	// The GitHub App (internal/githubapp): muster's GitHub identity (for
	// admins), and the only one. The ID and the key are a pair, and the account allowlist is REQUIRED with
	// them: the App is public, so anyone can install it.
	envGitHubAppID       = "MUSTER_GITHUB_APP_ID"
	envGitHubAppKey      = "MUSTER_GITHUB_APP_PRIVATE_KEY"
	envGitHubAppAccounts = "MUSTER_GITHUB_APP_ACCOUNTS"
	// What every agent token the App mints may do (githubapp.Access): `write`
	// (the default: contents + pull_requests write) or `read` (all four
	// permissions read). Anything else refuses to boot.
	envGitHubAppAccess = "MUSTER_GITHUB_APP_ACCESS"

	// How long a claude-code agent's first turn waits for its repository checkout
	// (agents.CheckoutWaitTimeout) before the agent is marked error.
	envCheckoutWaitTimeout = "MUSTER_CHECKOUT_WAIT_TIMEOUT"

	// The secure connector store (internal/connectors). The KEY turns it on; the
	// connect PORT is a second listener serving ONLY the agent-facing connector
	// surface (api.ConnectSurfacePrefixes), so the network allowance an isolated
	// agent is given reaches nothing else; the agent URL is what agents are told
	// (as MUSTER_CONNECT_URL) to reach that listener by.
	envConnectorEncKey = "MUSTER_CONNECTOR_ENCRYPTION_KEY"
	envConnectPort     = "MUSTER_CONNECT_PORT"
	envAgentConnectURL = "MUSTER_AGENT_CONNECT_URL"

	envFaroURL     = "MUSTER_FARO_URL"
	envFaroKey     = "MUSTER_FARO_API_KEY"
	envFaroTracing = "MUSTER_FARO_TRACING"
	// The Faro receiver muster RELAYS the browser's telemetry to
	// (api.FaroRelayPath): the page posts same-origin and never learns it.
	envFaroUpstream = "MUSTER_FARO_UPSTREAM"

	// The operator's own hosts (ui.HostPreferences): a host's icon by its name.
	envHostIcons = "MUSTER_HOST_ICONS"

	envTagAutoDispatch = "MUSTER_TAG_AUTODISPATCH"
	// The deployment's switch for plugin auto-start (docs/plugins.md#auto-start).
	envPluginAutostart = "MUSTER_PLUGIN_AUTOSTART"
	envTaskReapAfter   = "MUSTER_TASK_REAP_AFTER"
	// The stopped-agent reaper (internal/api agent_reap.go): how long an agent
	// may stay stopped before it is destroyed. A Go duration, 336h when unset,
	// "0"/"off" turns the reaper off, refused below 1h otherwise.
	envAgentReapStoppedAfter = "MUSTER_AGENT_REAP_STOPPED_AFTER"
	// envAgentSleepAfter is how long an agent is idle before muster puts it to
	// sleep (internal/api agent_sleep.go): done=15m,failed=1h,idle=2h; 0 or off.
	envAgentSleepAfter = "MUSTER_AGENT_SLEEP_AFTER"
	// The officer runtime (internal/officers, docs/officers.md): MUSTER_OFFICERS
	// is a JSON array of declared officers, each officer's HQ token is read from
	// MUSTER_OFFICER_TOKEN_<NAME> (officers.TokenEnvPrefix, read inside
	// officers.Parse). Officers are woken by polling HQ; there is no webhook.
	envOfficers = "MUSTER_OFFICERS"
	// The registry credential an officer pool's OWN runner image (`image`,
	// docs/officers.md "A private runner image") is pulled with: the NAME of a
	// kubernetes.io/dockerconfigjson Secret in muster's own namespace
	// (MUSTER_AGENT_NETPOL_FROM_NAMESPACE), copied into each such instance's
	// namespace and listed in its pod's imagePullSecrets. Unset: none.
	envOfficerImagePullSecret = "MUSTER_OFFICER_IMAGE_PULL_SECRET"
	// The wake loop's bounded restart of an officer instance in error
	// (officers.AutoRestart, internal/officers autorestart.go): its first
	// restart of the UTC day after AFTER in error (a Go duration from 1m to
	// 24h; 0 or off turns it off; unset 5m), each later one that day after
	// twice the last, at most MAX_PER_DAY per officer (0 to 100; 0 turns it
	// off; unset 4). Parsed by parseOfficerAutoRestart.
	envOfficerAutoRestartAfter     = "MUSTER_OFFICER_AUTO_RESTART_AFTER"
	envOfficerAutoRestartMaxPerDay = "MUSTER_OFFICER_AUTO_RESTART_MAX_PER_DAY"
	// The send queue (internal/sendqueue): how long a target must have been idle
	// before a queued message is sent to it. A Go duration, 30s when unset,
	// refused outside 1s–1h.
	envSendQueueIdle = "MUSTER_SEND_QUEUE_IDLE"
	// Session focus (internal/focus): how often the server recomputes each
	// session's focus. A Go duration, 15m when unset, "0" turns the periodic
	// pass off (and so every refresh), refused outside 1m–24h otherwise.
	envFocusInterval = "MUSTER_FOCUS_INTERVAL"
	// How long a mirrored session's focus is kept after a pass last saw the
	// session on any host. A Go duration, 168h when unset, refused outside
	// 1h–2160h (90 days).
	envFocusRetention = "MUSTER_FOCUS_RETENTION"
	// The OpenRouter model focus is computed with (focus.DefaultModel when
	// unset), spelled as OpenRouter's model list names it.
	envFocusModel = "MUSTER_FOCUS_MODEL"
	// Suggested replies (internal/suggest): "off" is the kill switch — no set
	// is generated or served. Anything else, or unset, is ON (operator
	// decision); each user can still turn them off for themselves.
	envSuggest = "MUSTER_SUGGEST"
	// envCharterSummary is the officer charter summaries' off switch
	// (internal/api charter_summary.go): off stops the loop; unset or on runs
	// it wherever there is a database.
	envCharterSummary = "MUSTER_CHARTER_SUMMARY"
	// The anonymous usage ping (internal/usageping; docs/usage-ping.md): ON by
	// default; off turns it off, and so does DO_NOT_TRACK, always, whatever
	// this says (usageping.Decide). The URL overrides the collector (a self-hosted one,
	// a test stub). The deploy mode is what deploy/docker-compose.yml sets
	// (compose), so the heartbeat can say which kind of install it is.
	envUsagePing       = "MUSTER_USAGE_PING"
	envUsagePingURL    = "MUSTER_USAGE_PING_URL"
	envUsagePingDeploy = "MUSTER_DEPLOY_MODE"
	// The update check (internal/updatecheck; docs/upgrading.md): ON by
	// default; off turns it off, and so does DO_NOT_TRACK, always, with the
	// usage ping's own rule (usageping.Decide). The URL overrides GitHub's
	// latest-release address (a test stub, a mirror of GitHub).
	envUpdateCheck    = "MUSTER_UPDATE_CHECK"
	envUpdateCheckURL = "MUSTER_UPDATE_CHECK_URL"
	// Opt-in error reports (internal/errlog report.go; docs/errors.md): OFF
	// unless the URL is set — the intake, another muster server's POST
	// /api/error-reports — and then the token, that intake's error-report
	// access key, is required too.
	envErrorReportURL   = "MUSTER_ERROR_REPORT_URL"
	envErrorReportToken = "MUSTER_ERROR_REPORT_TOKEN"
	// The OpenRouter model suggestions are generated with (suggest.DefaultModel
	// when unset), spelled as OpenRouter's model list names it.
	envSuggestModel = "MUSTER_SUGGEST_MODEL"
	// An ask's headline summary (internal/suggest headline.go, internal/api
	// ask_headline.go): "off" is the kill switch — no summary is asked for,
	// and an ask with no headline shows its question's first sentence. The
	// model is MUSTER_ASK_HEADLINE_MODEL (suggest.DefaultHeadlineModel when
	// unset), spelled as OpenRouter's model list names it.
	envAskHeadlines     = "MUSTER_ASK_HEADLINES"
	envAskHeadlineModel = "MUSTER_ASK_HEADLINE_MODEL"
	// The Idle section (internal/ui/idle_section.go): how long an entry must
	// have had no activity to be drawn in the sidebar's collapsed "Idle" group. Days ("14d") or a Go duration, 14d when unset, "0"/"off" turns it
	// off, refused outside 1h–365d otherwise.
	envAgentsIdleAfter = "MUSTER_AGENTS_IDLE_AFTER"
	// The outcome watchdog (internal/agentoutcome, internal/api
	// agent_watchdog.go): a started agent with no first reply and no activity
	// for NO_REPLY after its kickoff, or no activity for SILENT once it has
	// replied, is called stuck (one push, a note to the chief that started it).
	// Go durations, at least 1s; 5m, 30m and 1m when unset.
	envAgentStuckNoReply     = "MUSTER_AGENT_STUCK_NO_REPLY"
	envAgentStuckSilent      = "MUSTER_AGENT_STUCK_SILENT"
	envAgentWatchdogInterval = "MUSTER_AGENT_WATCHDOG_INTERVAL"

	// The optional MIRRORED-sessions plugin (internal/mirror): "1" turns it on.
	// Off, GET /mirror/connect answers 404 and nothing mirrored is listed.
	envMirror = "MUSTER_MIRROR"
	// The optional PLUGIN interface (internal/plugins): "1" turns it on, with a
	// database. Off, every /plugin/* route and /plugins answer 404.
	envPlugins = "MUSTER_PLUGINS"
	// envPluginTaskNamespaces lists the tag namespaces POST /plugin/v1/tasks
	// accepts keys in (internal/api/plugin_tasks.go), comma-separated.
	envPluginTaskNamespaces = "MUSTER_PLUGIN_TASK_NAMESPACES"
	// envPluginOrigins lists the https origin patterns a viewer plugin may be
	// given (plugins.ParseOrigins); a request whose Host is under one is refused
	// 421 on every listener. Unset: nothing is refused.
	envPluginOrigins = "MUSTER_PLUGIN_ORIGINS"
	// SESSION ROUTING (internal/plugins/routes.go): "1" lets the chief hand a
	// plugin message to one of its owner's sessions (route_to_session) and relay
	// the session's answer. Needs the plugin interface on. Off, the routing
	// tools are not offered and POST /api/routes/{id}/reply answers 404.
	envSessionRouting = "MUSTER_SESSION_ROUTING"
	// The per-owner sender allowlist whose routed answers are relayed WITHOUT
	// the owner's approval: "<user id>:<plugin>:<address, *@domain, owner/handle
	// or owner/*>,…", each matched only on mail that plugin marked sender_verified. Unset: every
	// routed answer becomes a pending draft the owner approves.
	envRouteRelayAllow = "MUSTER_ROUTE_RELAY_ALLOW"
	// PULL-REQUEST → SESSION ROUTING (internal/api/pr_routes.go): the
	// senders ("<owner>/<handle>,…") whose mail, VERIFIED by a plugin with the
	// trusted_senders capability, is read as a review of
	// a pull request and routed to the mirrored session that authored it (as
	// its host's hook reported to POST /api/pr-sessions). Needs session routing
	// on. Unset (the default): off — the route answers 404 and every message is
	// handed on as before.
	envPRMailSenders = "MUSTER_PR_MAIL_SENDERS"
	// A FLEET-REPORT REQUEST (internal/api/fleet_report.go): the senders
	// ("<owner>/<handle>,…", MUSTER_PR_MAIL_SENDERS's grammar and its
	// trusted_senders rule) whose VERIFIED mail, when its body is a fleet_report_request, muster answers
	// itself with a report of the owner's sessions over the requested window,
	// filed as an already-approved reply. Needs the plugin interface and
	// MUSTER_FLEET_REPORT_PATHS. Unset (the default): off — such mail goes to
	// the chief, as before.
	envFleetReportSenders = "MUSTER_FLEET_REPORT_SENDERS"
	// The working-directory prefixes ("/abs/path,…") whose sessions a fleet
	// report REPLY may describe; every other session never leaves muster.
	// Required with the senders (fail closed: refuse to boot).
	envFleetReportPaths = "MUSTER_FLEET_REPORT_PATHS"
	// RESUMING AN ENDED SESSION FOR ITS MAIL (internal/api/mail_resume.go): the
	// senders, per owner and plugin, VERIFIED only, in MUSTER_ROUTE_RELAY_ALLOW's
	// grammar, whose mail for a session muster would route itself (by thread,
	// by pull request) but that no window shows may have muster ask the
	// session's host to resume it in a new tmux window. Needs session routing
	// on. Unset (the default): off — such mail goes to the chief, as before.
	envMailResumeAllow = "MUSTER_MAIL_RESUME_ALLOW"
	// The mail resume's kill switch: "1" turns it off whatever the allowlist
	// says.
	envMailResumeOff = "MUSTER_MAIL_RESUME_OFF"
	// TASK ROUTING (internal/api/task_routing.go): "1" lets a plugin hand a task
	// it files (POST /plugin/v1/tasks, route_to_chief) to the owner's chief,
	// which routes it with task_route_attention / task_forward. Needs the plugin
	// interface on. Off, route_to_chief is ignored and the tools are not offered.
	envTaskRouting = "MUSTER_TASK_ROUTING"
	// The users (ids, comma-separated) who opted in to their chief starting
	// agents. Non-empty (with task routing on) is what offers the chief
	// agent_dispatch, for the listed owners only; empty, it is not offered.
	envChiefDispatchOwners = "MUSTER_CHIEF_DISPATCH_OWNERS"
	// The OFFICER LANE's caps per owner (internal/api officer_lane.go): how
	// many agents started on officers' tasks may be live at once, and how many
	// such starts in 24 hours. Separate from the chief's own caps; unset means
	// plugins.DefaultOfficerLaneLive / DefaultOfficerLanePerDay.
	envOfficerDispatchLive   = "MUSTER_OFFICER_DISPATCH_LIVE"
	envOfficerDispatchPerDay = "MUSTER_OFFICER_DISPATCH_PER_DAY"
	// envTeamsOnServerPool is the TEAMS (ids, comma-separated) whose Claude Code
	// agents — the team chief first — run on the server's Claude pool
	// (MUSTER_AGENT_CC_ACCOUNTS), as an admin's do (team sharing phase 4,
	// slice 4.5; credentials.Plane.TeamsOnServerPool). Boot is refused when an
	// id is a person or names nobody, so a typo cannot lend a member the pool.
	envTeamsOnServerPool = "MUSTER_TEAMS_ON_SERVER_POOL"
	// envTeamsOnGitHubApp is the TEAMS (ids, comma-separated) whose agents may
	// use the deployment's GitHub App, as an admin's do (team sharing phase 4,
	// slice 4.8; githubapp.Admits): its repositories for a dispatch, and the
	// `github` connector a manager approves once per repository for the team.
	// Boot is refused when an id is a person or names nobody, as for
	// MUSTER_TEAMS_ON_SERVER_POOL, and when no GitHub App is configured.
	envTeamsOnGitHubApp = "MUSTER_TEAMS_ON_GITHUB_APP"
	// envChiefDispatchModels is the OpenRouter models a mirrored opencode
	// dispatch's model card offers (docs/design/chief-dispatch.md 2.8,
	// decision 15): comma-separated <vendor>/<model> ids, or "none".
	envChiefDispatchModels = "MUSTER_CHIEF_DISPATCH_MODELS"
	// THE CHIEF'S STALL NUDGES (internal/api/chief_nudge.go,
	// docs/chief-nudges.md): the sweep's switch (off by default; on, every
	// owner is in SHADOW mode — decisions recorded, nothing sent), how long a
	// session must be idle, the global hourly cap, and the owners whose nudges
	// are sent (live).
	envChiefNudges  = "MUSTER_CHIEF_NUDGES"
	envSessionState = "MUSTER_SESSION_STATE"
	// envManagedSessions turns on managed sessions (docs/managed-sessions.md).
	envManagedSessions = "MUSTER_MANAGED_SESSIONS"
	envFleetDigest     = "MUSTER_FLEET_DIGEST"
	// envFleetCairn: the chief's session_arc and session_cairn_search tools
	// and the session view's arc line (internal/api session_arc.go,
	// session_cairn_search.go). Off by default.
	envFleetCairn = "MUSTER_FLEET_CAIRN"
	// (MUSTER_FLEET_ORCHESTRATION, fleet proposals, was removed: it is no
	// longer read and, like any unknown MUSTER_* name, is ignored.)
	// envChiefPrimaryRolloverTokens: the chief's automatic primary rollover
	// threshold (internal/api chief_primary_rollover.go); 0 turns it off.
	envChiefPrimaryRolloverTokens = "MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS"

	envChiefNudgeIdle       = "MUSTER_CHIEF_NUDGE_IDLE"
	envChiefNudgeHourlyCap  = "MUSTER_CHIEF_NUDGE_HOURLY_CAP"
	envChiefNudgeLiveOwners = "MUSTER_CHIEF_NUDGE_LIVE_OWNERS"
	// envChiefNudgeNeedsYouLiveOwners: the owners whose NEEDS-YOU nudges are
	// sent too — live only for an owner ALSO in envChiefNudgeLiveOwners
	// (operator decision 2026-11-04, "Separate shadow gate").
	envChiefNudgeNeedsYouLiveOwners = "MUSTER_CHIEF_NUDGE_NEEDS_YOU_LIVE_OWNERS"
	// envChiefNudgeChiefChatQuotesLiveOwners: the owners whose nudges QUOTING
	// THEIR CHIEF CHAT are sent too — live only for an owner also on every list
	// the nudge is otherwise under (session-state step 3b-1, "Chief chat
	// first"). Unset: every Chief-chat quote is shadow.
	envChiefNudgeChiefChatQuotesLiveOwners = "MUSTER_CHIEF_NUDGE_CHIEF_CHAT_QUOTES_LIVE_OWNERS"
	// The stall classifier's ask-score line: at or over it a stall defaults
	// to an ask (internal/chiefnudge jev.go).
	envChiefNudgeAskThreshold = "MUSTER_CHIEF_NUDGE_ASK_THRESHOLD"
	// CHIEF SESSION RUNTIMES (internal/api/session_runtime.go): the runtimes a
	// chief chat session may be started on, comma-separated. claude-code (a CLI
	// of its own in ccd, with a chosen Claude model; needs a claude-code chief on
	// a ccd that runs one CLI per session) is the only one. Unset is OFF: no
	// picker, and a session is the chief's own kind as before.
	//
	// ⚠ `gateway` WAS THE OTHER ENTRY, AND IS IGNORED WITH ONE WARNING (its
	// runtime, run beside a claude-code chief's ccd, was removed), so a
	// deployment still naming it boots on this image unchanged. Any other
	// unknown entry still refuses to boot.
	envChiefSessionRuntimes = "MUSTER_CHIEF_SESSION_RUNTIMES"
	// How long a sign-in stays fresh enough to TYPE into a mirrored session
	// (internal/stepup): a Go duration, 1h when unset, refused outside
	// 1m–24h. It slides: every step-up action that succeeds resets it.
	// Freshness is per browser session, never per user.
	envStepUpWindow = "MUSTER_STEPUP_WINDOW"
	// The hard cap on the sliding step-up window (internal/stepup MaxAge): how
	// long after a sign-in or confirm a step-up action can still be fresh,
	// however busy the session. A Go duration, 12h when unset (or the window,
	// if that is longer), refused outside 1m–168h or below the window.
	envStepUpMaxAge = "MUSTER_STEPUP_MAX_AGE"
	// How often every live socket and event stream a page holds sends a
	// heartbeat (internal/ui/live.go): a Go duration, 15s when unset, refused
	// outside 250ms–5m. A page replaces a stream silent for about two of them.
	envLiveHeartbeat = "MUSTER_LIVE_HEARTBEAT"

	// The morning report (internal/morning; docs/features.md#morning-report):
	// on/off, and the zone its fixed 08:00 is read in — a server setting,
	// since muster stores no time zone per owner yet.
	envMorningReport     = "MUSTER_MORNING_REPORT"
	envMorningReportTZ   = "MUSTER_MORNING_REPORT_TZ"
	envMorningReportPush = "MUSTER_MORNING_REPORT_PUSH"

	// THE ASK LOG (internal/asklog, internal/api/ask_log.go, docs/asks.md;
	// asklog_config.go parses them): its switch (off by default), how long
	// question and answer text is kept, and whether a kept plain-text question
	// is classified at capture.
	envAskLog         = "MUSTER_ASK_LOG"
	envAskLogTextTTL  = "MUSTER_ASK_LOG_TEXT_TTL"
	envAskLogClassify = "MUSTER_ASK_LOG_CLASSIFY"

	// THE LANDER (internal/lander, lander.go, docs/lander.md): what it lands
	// on, its own GitHub App's private key, and its reviewers' key. Off unless
	// the first is set; then all three are required.
	envLander          = "MUSTER_LANDER"
	envLanderAppKey    = "MUSTER_LANDER_APP_KEY"
	envLanderReviewKey = "MUSTER_LANDER_REVIEW_KEY"

	// SHAREABLE PAGES (internal/pages, internal/api/pages.go, docs/pages.md):
	// agents publish pages and ask for share links; off by default, and it
	// needs a database.
	envPages = "MUSTER_PAGES"
	// The bytes one page's files may hold in all (pages.DefaultUploadBytesPerPage
	// when unset), a byte count from 1 MiB to 100 GiB.
	envPagesUploadBytes = "MUSTER_PAGES_UPLOAD_BYTES"
	// A page's author assets (internal/pages asset.go): the bytes one may be
	// (1 MiB to pages.MaxAssetBytesCeiling, 4 GiB), the bytes a page's may be
	// in all (1 MiB to 100 GiB) and how many a page may hold (1 to 10000).
	envPagesAssetMaxBytes  = "MUSTER_PAGES_ASSET_MAX_BYTES"
	envPagesAssetsMaxBytes = "MUSTER_PAGES_ASSETS_MAX_BYTES"
	envPagesAssetsMaxCount = "MUSTER_PAGES_ASSETS_MAX_COUNT"
	// The public pages listener (api.PagesPublicSurface): an address,
	// `[host]:port`, on which ONLY share links are served, and the base URL
	// the links handed on are written under. Both or neither, and only with
	// MUSTER_PAGES=1.
	envPagesPublicListen = "MUSTER_PAGES_PUBLIC_LISTEN"
	envPagesPublicURL    = "MUSTER_PAGES_PUBLIC_URL"

	// THE CLAUDE ACCOUNT USAGE POLLER (internal/ccusage, docs/jobs.md "Claude
	// account usage"; ccusage_config.go parses them): its switch (off by
	// default) and its interval; and its optional pusher, which PUTs each
	// cycle's readings to an external dashboard (off unless the URL is set).
	envCCUsagePoll         = "MUSTER_CC_USAGE_POLL"
	envCCUsagePollInterval = "MUSTER_CC_USAGE_POLL_INTERVAL"
	envCCUsagePushURL      = "MUSTER_CC_USAGE_PUSH_URL"
	envCCUsagePushToken    = "MUSTER_CC_USAGE_PUSH_TOKEN"
	envCCUsagePushInstance = "MUSTER_CC_USAGE_PUSH_INSTANCE"
	// …and the consumer usage push (internal/consumerusage, docs/officers.md
	// "Consumer usage to HQ"): a NON-officer muster's instances' Claude usage
	// per session and hour, labelled with this consumer, to the pool push's
	// HQ (off unless set; needs the pool push).
	envCCConsumerUsage = "MUSTER_CC_CONSUMER_USAGE"

	// Browser flows: the deployment's own infrastructure names (comma-separated)
	// that an AGENT's browser-flow text may not carry (internal/flows
	// AgentTextRefusal). Configuration, not source: this repository is public.
	envFlowAgentDenyWords = "MUSTER_FLOW_AGENT_DENY_WORDS"
	// Dictation (internal/stt; internal/api/transcribe.go): the speech-to-text
	// service the message box's microphone is transcribed by, and the bearer
	// token muster presents to it. The token alone turns dictation on — see
	// config.validateSTT.
	envSTTURL   = "MUSTER_STT_URL"
	envSTTToken = "MUSTER_STT_TOKEN"
	// The `model` form field sent with each recording (stt.Client.WithModel).
	// Unset sends none, which the bundled stt-cohere server wants; OpenAI's
	// API and faster-whisper servers refuse a request without one.
	envSTTModel = "MUSTER_STT_MODEL"
	// File attachments (internal/uploads; internal/api/uploads.go): the
	// S3-compatible store the composer's files are kept in, the key the agent's
	// links are signed with, and the two knobs. All five of endpoint, bucket,
	// both keys and the signing key (plus MUSTER_PUBLIC_URL and a database)
	// turn it on; a partial set leaves it OFF with a MISCONFIGURED banner line —
	// it never refuses to boot. See buildUploads.
	envS3Endpoint       = "MUSTER_S3_ENDPOINT"
	envS3Bucket         = "MUSTER_S3_BUCKET"
	envS3AccessKey      = "MUSTER_S3_ACCESS_KEY"
	envS3SecretKey      = "MUSTER_S3_SECRET_KEY"
	envS3Region         = "MUSTER_S3_REGION"
	envUploadSigningKey = "MUSTER_UPLOAD_SIGNING_KEY"
	envUploadMaxBytes   = "MUSTER_UPLOAD_MAX_BYTES"
	envUploadLinkTTL    = "MUSTER_UPLOAD_LINK_TTL"

	envRouterURL   = "MUSTER_ROUTER_URL"
	envRouterToken = "MUSTER_ROUTER_TOKEN"
	envRouterActor = "MUSTER_ROUTER_ACTOR"
	// The header names the router reads the actor and the token from; empty
	// means router.DefaultActorHeader / router.DefaultTokenHeader.
	envRouterActorHeader = "MUSTER_ROUTER_ACTOR_HEADER"
	envRouterTokenHeader = "MUSTER_ROUTER_TOKEN_HEADER"
	// The header prefix installed clients that predate the X-Muster-* spelling
	// send the task-provenance headers under; unset means none is read.
	envLegacyProvenancePrefix = "MUSTER_LEGACY_PROVENANCE_HEADER_PREFIX"

	envStandalone = "MUSTER_STANDALONE"

	// The approval relay's OWN gate (internal/api/approvals.go): the permission
	// router's /api/gate door, reached for ONE purpose, allowed beside
	// MUSTER_STANDALONE. It turns on no router behaviour. See config.ApprovalGateURL.
	envApprovalGateURL   = "MUSTER_APPROVAL_GATE_URL"
	envApprovalGateToken = "MUSTER_APPROVAL_GATE_TOKEN"

	// muster-native Web Push (internal/push): muster's OWN VAPID identity, a
	// triple that is all-or-nothing (validate). Unset: no push — the Enable
	// button is not drawn and /api/push/vapid-public-key answers 503. Mint one
	// with `muster-server vapid generate`.
	envVAPIDPublicKey  = "MUSTER_VAPID_PUBLIC_KEY"
	envVAPIDPrivateKey = "MUSTER_VAPID_PRIVATE_KEY"
	envVAPIDSubject    = "MUSTER_VAPID_SUBJECT"

	// The _FILE twins (secretfiles.go): the value is the named file's
	// contents, read when the plain variable is empty. The server writes the
	// generated ones into MUSTER_STATE_DIR at boot (bootsecrets.go), so a stack
	// with no .env has its secrets generated once and kept on a volume.
	// DATABASE_URL_FILE is also the FALLBACK when DATABASE_URL is set too and
	// Postgres refuses its login (dbconnect.go, connectDatabase).
	envDatabaseFile        = "DATABASE_URL_FILE"
	envUIPasswordFile      = "MUSTER_UI_PASSWORD_FILE"
	envHookTokenFile       = "MUSTER_HOOK_TOKEN_FILE"
	envVAPIDPublicKeyFile  = "MUSTER_VAPID_PUBLIC_KEY_FILE"
	envVAPIDPrivateKeyFile = "MUSTER_VAPID_PRIVATE_KEY_FILE"
	// The directory the server generates its missing secrets into at boot
	// (bootsecrets.go): the sign-in password, the hook token and the Web Push
	// keys, each once. Unset (the default): nothing is generated. The Compose
	// stack sets it to its secrets volume.
	envStateDir = "MUSTER_STATE_DIR"
	// The Compose stack's database password, from an .env written before
	// generated secrets. Read by compose-init (the old stack's muster-init) and
	// by the server's boot generation, where it only says "this install keeps
	// its own push setting": with it set, no Web Push keys are generated.
	envPostgresPassword = "POSTGRES_PASSWORD"
	// The operator's own push hosts (exact names, https, default port), added to
	// the browser push services an endpoint may be on — a self-hosted ntfy for
	// the Android app (internal/push.Allowlist). Empty: browser hosts only.
	envPushExtraHosts = "MUSTER_PUSH_EXTRA_HOSTS"
	// The external hosts an agent's notify_owner link may open (exact names,
	// https, default port; internal/api notify_owner.go). Empty: muster paths
	// only.
	envNotifyLinkHosts = "MUSTER_NOTIFY_LINK_HOSTS"
	// The opt-in dial guard (internal/safedial): with it on, the postgres
	// connector refuses a database that is, or resolves to, a loopback,
	// private, link-local, CGNAT, unspecified or multicast address, checked at
	// connect time. Off by default: a self-hoster's own LAN database stays
	// reachable. The HTTP connector proxy refuses those ranges always. Web
	// Push sends are not covered (internal/push.Allowlist).
	envDialDenyPrivate = "MUSTER_DIAL_DENY_PRIVATE"
	// The internal_http connectors (internal/connectors internal_http.go): a
	// JSON array of {name, base_url, path_prefix?, max_response_bytes?,
	// timeout_seconds?}, each one fixed service an approved agent may call
	// through internal_http_request with a bearer token read from
	// MUSTER_INTERNAL_HTTP_TOKEN_<NAME> (connectors.InternalHTTPTokenEnvPrefix).
	// The private-address rule does not apply to these destinations: the admin
	// names them, the agent never does.
	envInternalHTTPConnectors = "MUSTER_INTERNAL_HTTP_CONNECTORS"
	// The Android app's PIN-key policy (docs/design/android.md, "The step-up
	// key"): set, a phone with no strong biometric may pair with a
	// biometric-or-PIN step-up key; unset, it pairs read-only.
	envAndroidAllowPINKeys = "MUSTER_ANDROID_ALLOW_PIN_KEYS"
	// The Android app's Digital Asset Links (internal/api/assetlinks.go): its
	// package name and the SHA-256 fingerprints of its signing certificates
	// (comma-separated). Both set, /.well-known/assetlinks.json lets the app's
	// WebView use this site's passkeys; both unset, that path is 404. One
	// without the other refuses boot.
	envAndroidPackage    = "MUSTER_ANDROID_PACKAGE"
	envAndroidCertSHA256 = "MUSTER_ANDROID_CERT_SHA256"
	// The Android shell's sign-in origins (internal/api/device_web.go), for a
	// deployment behind a single sign-on proxy: comma-separated exact https
	// origins the app may load in its WebView, served open at
	// GET /api/device/web. Empty: none. A malformed entry refuses boot.
	envAndroidSSOOrigins = "MUSTER_ANDROID_SSO_ORIGINS"

	// --- the chief on the docker compose install (see composechief.go) ---
	envChiefRuntime     = "MUSTER_CHIEF_RUNTIME"
	envChiefSpecDir     = "MUSTER_CHIEF_SPEC_DIR"
	envChiefClaudeToken = "MUSTER_CHIEF_CLAUDE_TOKEN"
	envChiefLLMModel    = "MUSTER_CHIEF_LLM_MODEL"
	// The Kubernetes chief on the LLM proxy (chiefllm.go): "openrouter" or unset.
	envChiefLLM = "MUSTER_CHIEF_LLM"
	// TEST ONLY (testllm.go): the chief's LLM proxy upstream.
	envTestLLMUpstream = "MUSTER_TEST_LLM_UPSTREAM"
	// The chief's OpenRouter sessions on the LLM proxy (chiefsessions.go):
	// the switch, their own key, and the daily and per-session caps.
	envChiefSessionsOpenRouter = "MUSTER_CHIEF_SESSIONS_OPENROUTER"
	envChiefSessionsKey        = "MUSTER_CHIEF_SESSIONS_OPENROUTER_KEY"
	envChiefSessionsDailyUSD   = "MUSTER_CHIEF_SESSIONS_DAILY_USD"
	envChiefSessionsSessionUSD = "MUSTER_CHIEF_SESSIONS_SESSION_USD"
	// envChiefFallbackModel is the OpenRouter model the chief's "Continue on
	// OpenRouter" starts on (chiefsessions.go, api chief_limit.go).
	envChiefFallbackModel = "MUSTER_CHIEF_FALLBACK_MODEL"
	// Codex in muster's containers (codexcontainers.go): the switch, the OpenAI
	// key it spends on, and the limits on a day and on one chat.
	envCodexContainers = "MUSTER_CODEX_CONTAINERS"
	envCodexOpenAIKey  = "MUSTER_CODEX_OPENAI_API_KEY"
	envCodexDailyUSD   = "MUSTER_CODEX_DAILY_USD"
	envCodexChatUSD    = "MUSTER_CODEX_CHAT_USD"
	// Chat inside a preview (previewchat.go): the OpenRouter management key's
	// file (the switch), the minted key's USD limit, each preview's daily cap
	// and the model.
	envPreviewChatProvisioningKeyFile = "MUSTER_OPENROUTER_PROVISIONING_KEY_FILE"
	envPreviewChatKeyLimitUSD         = "MUSTER_PREVIEW_CHAT_KEY_LIMIT_USD"
	envPreviewChatDailyUSD            = "MUSTER_PREVIEW_CHAT_DAILY_USD"
	envPreviewChatModels              = "MUSTER_PREVIEW_CHAT_MODELS"
	envPreviewChatVisionModel         = "MUSTER_PREVIEW_CHAT_VISION_MODEL"

	// --- agent provisioning (see provisioner.go) ---
	envAgentProvisioner  = "MUSTER_AGENT_PROVISIONER"
	envAgentGateway      = "MUSTER_AGENT_GATEWAY"
	envAgentGatewayModel = "MUSTER_AGENT_GATEWAY_MODEL"
	envAgentGatewayPort  = "MUSTER_AGENT_GATEWAY_PORT"
	// The agent runtime's OWN configuration, operator-supplied. Both are the
	// CONTENT of a key in a ConfigMap the operator creates, projected into this
	// pod with valueFrom.configMapKeyRef — see config.AgentRuntimeConfig.
	envAgentRuntimeConfig  = "MUSTER_AGENT_RUNTIME_CONFIG"
	envAgentRuntimeInstall = "MUSTER_AGENT_RUNTIME_INSTALL"
	envAgentImageRepo      = "MUSTER_AGENT_IMAGE_REPO"
	envAgentImageTag       = "MUSTER_AGENT_IMAGE_TAG"
	envAgentAPIURL         = "MUSTER_AGENT_API_URL"
	envAgentModel          = "MUSTER_AGENT_MODEL"
	envAgentOpenRouterKey  = "MUSTER_AGENT_OPENROUTER_KEY"
	envAgentNamespace      = "MUSTER_AGENT_NAMESPACE"
	envAgentNSPrefix       = "MUSTER_AGENT_NAMESPACE_PREFIX"
	envAgentNSShared       = "MUSTER_AGENT_NAMESPACE_SHARED"
	// The least-privilege RBAC layout: the ClusterRole muster binds its own
	// ServiceAccount to inside each per-instance namespace (k8s rolebinding.go).
	envAgentNSClusterRole = "MUSTER_AGENT_NAMESPACE_CLUSTERROLE"
	envAgentWorkspaceKeep = "MUSTER_AGENT_WORKSPACE_PERSIST"
	envAgentStorageClass  = "MUSTER_AGENT_WORKSPACE_STORAGE_CLASS"
	envAgentEndpointTmpl  = "MUSTER_AGENT_ENDPOINT_TEMPLATE"
	// The kubernetes driver's API client rate limit (requests per second; the
	// burst is twice it). See config.AgentKubeQPS.
	envAgentKubeQPS = "MUSTER_AGENT_KUBE_QPS"

	// The hosted subsystem-store ("cairn") coordinates handed to the SUPERVISOR
	// agent only. Both unset is the state this ships in, and in that state nothing
	// cairn-related reaches any instance — see internal/agentspec/cairn.go.
	//
	// ⚠ THE PREFIX IS MUSTER_AGENT_, NOT MUSTER_. They are parameters of the agent
	// SPEC, like every other name in this block, and a bare MUSTER_CAIRN_* pair
	// would read as a property of this server — which reads nothing from the store
	// and never contacts it.
	envAgentCairnURL   = "MUSTER_AGENT_CAIRN_URL"
	envAgentCairnToken = "MUSTER_AGENT_CAIRN_TOKEN"

	// --- agent KINDS (internal/agents.Kinds) and the claude-code kind's profile ---
	//
	// MUSTER_AGENT_KINDS is a comma list of the kinds a dispatch may ask for; unset
	// means "gateway" alone, which is every deployment before kinds existed. The
	// claude-code kind's Claude accounts are NAMED by MUSTER_AGENT_CC_ACCOUNTS
	// (a comma list of [a-z0-9-] names) and each account's `claude setup-token` is
	// read from MUSTER_AGENT_CC_TOKEN_<NAME> — the name upper-cased with '-' as
	// '_' (ccpool.EnvSuffix): account `work-2` -> MUSTER_AGENT_CC_TOKEN_WORK_2.
	// 🔴 THE LIST IS EXPLICIT ON PURPOSE: a token variable no list names is not an
	// account, so a stray variable cannot silently join the pool, and a listed
	// name with no token is a boot refusal naming the variable.
	envAgentKinds         = "MUSTER_AGENT_KINDS"
	envAgentCCImage       = "MUSTER_AGENT_CC_IMAGE"
	envAgentCCAccounts    = "MUSTER_AGENT_CC_ACCOUNTS"
	envAgentCCTokenPrefix = "MUSTER_AGENT_CC_TOKEN_"
	envAgentCCStorage     = "MUSTER_AGENT_CC_STORAGE_SIZE"
	// envAgentCCEphemeral is a claude-code agent container's ephemeral-storage
	// request and limit (agentspec.ClaudeCodeConfig.EphemeralStorage). Unset
	// is defaultAgentCCEphemeral; "0" sets none.
	envAgentCCEphemeral = "MUSTER_AGENT_CC_EPHEMERAL_STORAGE"

	// The account pool's two limits (internal/ccpool.Limits): how long an
	// account rests after a `rate_limited` whose message states no readable reset
	// time, and how many jobs one account may run at once. Unset cooldown is
	// ccpool.DefaultCooldown; unset cap is NO cap (the cap is opt-in).
	envAgentCCCooldown = "MUSTER_AGENT_CC_RATE_LIMIT_COOLDOWN"
	envAgentCCMaxJobs  = "MUSTER_AGENT_CC_MAX_CONCURRENT_JOBS"
	// envAgentCCFailover switches the per-agent account failover
	// (internal/ccfailover): on (the default) moves a claude-code agent whose
	// account hit its limit to another usable account; off never moves one.
	envAgentCCFailover = "MUSTER_AGENT_CC_FAILOVER"

	// envAgentCCBypassPools is a comma list of worker-pool names whose
	// claude-code agents run their JOB lanes with permissions BYPASSED
	// (agentspec.ClaudeCodeConfig.BypassPools -> CCD_JOB_PERMISSION_MODE in the
	// pod, cmd/ccd/jobmode.go). Unset is none. 🔴 A listed pool's job lanes run
	// any command on the code they are handed, without approval, and can read
	// that worker's own Claude setup-token: for pools reviewing trusted members'
	// PRs only. Names are lower-cased as read (splitList; pool names are
	// lower-case only). Refused at boot without the claude-code kind, and for a
	// name agents.ValidWorkerPool refuses.
	envAgentCCBypassPools = "MUSTER_AGENT_CC_BYPASS_POOLS"

	// envAgentCCBypassTasks=1 starts every ordinary task agent (claude-code,
	// unpooled, not a chief, not an officer instance) with its WHOLE session
	// bypassed and public egress kept (agentspec.ClaudeCodeSession.TaskBypass),
	// the chief's posture. 🔴 Operator decision, the same accepted risk as the
	// chief's: text the agent reads could inject a command that sends its
	// Claude setup-token, MUSTER_HOOK_TOKEN or a connector token to any public
	// HTTPS host; a GitHub grant does NOT exclude an agent. Read by envFlag:
	// only 1/true/yes/on (any case) turns it on; anything else is off.
	// Refused at boot on without the claude-code kind.
	envAgentCCBypassTasks = "MUSTER_AGENT_CC_BYPASS_TASKS"

	// envAgentCCPoolDeployKeys gives worker pools a PRIVATE repository: a comma
	// list of `<pool>=<owner>/<name>:<secret>` (parsePoolDeployKeys). Each
	// listed pool's workers clone, and its jobs fetch, that one repository over
	// SSH with the read-only deploy key in the Secret <secret> (key
	// ssh-privatekey), kept in muster's own namespace and copied into each
	// worker's (k8s secretcopy.go), mounted read-only into each
	// worker (agentspec.ClaudeCodeConfig.PoolDeployKeys). Unset is none: every
	// pool clones and fetches anonymously. A worker of a listed pool on another
	// repository is refused, and so is a job naming another repository. Refused
	// at boot without the claude-code kind, and for a malformed entry.
	envAgentCCPoolDeployKeys = "MUSTER_AGENT_CC_POOL_DEPLOY_KEYS"

	// envAgentCCEgressLockedPools names worker pools to egress-lock, a comma
	// list (splitList, lower-cased), on top of every deploy-key pool, which is
	// locked anyway (agentspec.PoolEgressLocked). A locked worker's
	// NetworkPolicy has no DNS and no public rule, and its pod carries
	// muster.agent/egress=locked: what it may reach is the operator's cluster
	// policy. Refused at boot without the claude-code kind, and for a name
	// agents.ValidWorkerPool refuses.
	envAgentCCEgressLockedPools = "MUSTER_AGENT_CC_EGRESS_LOCKED_POOLS"

	// --- the claude-code kind's NetworkPolicy (kubernetes driver only) ---
	//
	// A claude-code agent's NetworkPolicy admits connections from MUSTER ITSELF
	// and from nothing else, and these two say which pods that is: the namespace
	// this server runs in, and a comma list of `key=value` labels its pods carry.
	//
	// 🔴 THERE IS NO DEFAULT FOR EITHER, AND A WRONG ONE DOES NOT FAIL OPEN. They
	// are facts about how THIS deployment is labelled, which is installation
	// state. A value that matches nothing produces a policy muster's own pod is
	// not admitted by: the agent's pod reports Ready (a kubelet probe is not a
	// pod-to-pod connection) and every turn times out. Read both off the muster
	// Deployment's pod template.
	envAgentNetpolFromNS     = "MUSTER_AGENT_NETPOL_FROM_NAMESPACE"
	envAgentNetpolFromLabels = "MUSTER_AGENT_NETPOL_FROM_POD_LABELS"

	// --- officer egress (kubernetes driver only; #503 slice 9) ---
	//
	// An officer instance is egress-locked (agentspec.claudeCodeNetworkFor): no
	// public rule and no DNS rule, only muster's connect port. On a cluster with
	// FQDN policies the operator admits the Anthropic API cluster-side; on one
	// without them (flannel + the k3s NetworkPolicy controller) these two let
	// muster admit it itself, by address. OFFICERS ONLY — never a locked pool
	// worker, a task agent or the chief.
	//
	// envOfficerEgressCIDRs is a comma list of `<ipv4-cidr>:<port>` blocks an
	// officer instance may open TCP connections to (parseOfficerEgressCIDRs:
	// public, IPv4, canonical, no wider than a /16, no duplicates — refused at
	// boot otherwise). Unset is none, and the spec is byte-identical to before.
	envOfficerEgressCIDRs = "MUSTER_OFFICER_EGRESS_CIDRS"
	// envOfficerEgressDNS=unfiltered gives an officer instance back the
	// cluster-DNS rule (UDP/TCP 53 to the DNS pods, ANY name — a tunnel
	// channel). Any other non-empty value is refused at boot. Unset is off.
	envOfficerEgressDNS = "MUSTER_OFFICER_EGRESS_DNS"

	// --- browser-test fixture (read ONLY by a `-tags e2eterm` build) ---
	//
	// A directory gating the e2e fake driver's readiness: with it set, every
	// running instance reports not-ready until a file named after the instance
	// exists in it. The shipped binary has no reader of it; see e2eterm.go.
	envE2EHoldReadyDir = "MUSTER_E2E_HOLD_READY_DIR"
	// The session window ("CxR") the e2e fake pod reports to muster's
	// window-size query (internal/termsize's no-shrink rule); unset, the query
	// fails as on a pod with no session. Read only by e2eterm.go.
	envE2ETermWindow = "MUSTER_E2E_TERM_WINDOW"
	// A fake GitHub API base and a fake OpenRouter model list, so the dispatch
	// dialog's repo and model pickers can be driven with fixture data. Read only
	// by e2eupstreams.go.
	envE2EGitHubAPI        = "MUSTER_E2E_GITHUB_API"
	envE2EOpenRouterModels = "MUSTER_E2E_OPENROUTER_MODELS"
	// A fake chat-completions URL the suggested replies' model is pointed at
	// (on a fixed invented key), so the chip row's spec never calls a real
	// model. Read only by e2eupstreams.go.
	envE2ESuggestURL = "MUSTER_E2E_SUGGEST_URL"
	// A fake chat-completions URL the officer charter summary's model is
	// pointed at (on a fixed invented key). Read only by e2eupstreams.go.
	envE2ECharterSummaryURL = "MUSTER_E2E_CHARTER_SUMMARY_URL"
	// A fake OpenRouter API base for chat inside previews: its key-management
	// API (<base>/v1/keys) and its messages endpoint (<base>/v1/messages), so
	// the preview chat's spec never calls the real provider. Read only by
	// e2eupstreams.go.
	envE2EOpenRouterAPI = "MUSTER_E2E_OPENROUTER_API"
	// The GoTrue verifier's clock skew (a Go duration) instead of
	// gotrue.DefaultSkew, so the specs that outlive an access token wait
	// seconds rather than 35 s. Read only by e2egotrue.go.
	envE2EGoTrueSkew = "MUSTER_E2E_GOTRUE_SKEW"
	// A loopback base URL every agent's gateway endpoint resolves to, so a
	// browser test can answer an agent's turn with a fake runtime (the answer
	// delivery's spec, attention-delivery.spec.ts). Read only by e2eterm.go.
	envE2EAgentEndpoint = "MUSTER_E2E_AGENT_ENDPOINT"
)

// The values MUSTER_AGENT_PROVISIONER accepts.
//
// 🔴 THE DEFAULT IS none, AND IT HAS TO BE. Every previous revision of this
// binary had NO provisioner at all, so a default that provisioned would change
// what an unchanged deployment does on the next image bump — and the thing it
// would change is "create pods in a cluster". Opting in is a deliberate act.
const (
	provisionerNone = "none"
	provisionerNoop = "noop"
	provisionerK8s  = "kubernetes"
)

// provisionerChoices is every legal value, for the refusal message and for the
// guard that pins the set.
var provisionerChoices = []string{provisionerNone, provisionerNoop, provisionerK8s}

// The values MUSTER_AGENT_GATEWAY accepts: which agent RUNTIME's chat wire this
// deployment talks. See internal/agentgateway.Runtime for what the name selects.
//
// 🔴 THE DEFAULT IS none FOR THE SAME REASON THE PROVISIONER'S IS, AND ONE MORE.
// The provisioner's argument is that an image bump must not start creating pods;
// chat creates nothing, but it does send an agent a message and pay for a model
// turn. More importantly the runtime name is a CLAIM about what is inside the
// image, and a default would make that claim on an operator's behalf — for an
// image they chose, whose gateway may authenticate by a different formula
// entirely.
const (
	gatewayNone = "none"
	// The scheme names are the agentgateway package's own, not copies: a second
	// spelling of a value an operator sets is how configuration stops matching the
	// code that checks it.
	gatewayHooksSHA256 = agentgateway.SchemeHooksSHA256
)

// gatewayChoices is every legal value, for the refusal message and for the guard
// that pins the set.
var gatewayChoices = []string{gatewayNone, gatewayHooksSHA256}

// agentGateway resolves the empty value to gatewayNone, for the reason
// agentProvisioner's doc gives at length: buildApp accepts a config that did not
// come from loadConfig, and every wiring test is one.
func (c config) agentGateway() string {
	if c.AgentGateway == "" {
		return gatewayNone
	}
	return c.AgentGateway
}

// agentProvisioner resolves the empty value to provisionerNone.
//
// 🔴 IT EXISTS BECAUSE buildApp ACCEPTS A config THAT DID NOT COME FROM
// loadConfig, AND EVERY WIRING TEST IS ONE. loadConfig normalises "" to
// provisionerNone; a config value constructed directly does not, and the first
// draft of the wiring compared the raw field against provisionerNone — so a
// zero-value config never reached the "none" branch at all.
//
// FIVE pre-existing boot tests went red on it, on TWO different branches, and
// that is the only reason it was found: TestReadyzRefusesAnUndeclaredMissingRouter
// and TestReadyzAcceptsADeclaredStandaloneDeployment fell through to the
// "unhandled provisioner name" refusal in buildDriver, while
// TestTheServerListensAndServesHealth,
// TestTheServerServesTheDocumentRootThroughTheUILayer and
// TestTheServerServesTheEmbeddedStylesheet hit the nil-agents-store refusal
// instead, because they configure no database. ⚠ THE COUNT IN THIS COMMENT READ
// "THREE" AND WAS MEASURED WRONG — it was five, and naming only one branch would
// have sent the next reader looking for a single cause. Nothing about a zero-value
// struct announces which of its fields were meant to be defaulted elsewhere.
// missingRouterCredential's own doc records the same property of buildApp for the
// router actor.
func (c config) agentProvisioner() string {
	if c.AgentProvisioner == "" {
		return provisionerNone
	}
	return c.AgentProvisioner
}

// agentGatewayPort is the port an instance's gateway will be reached on, with
// the unset case resolved.
//
// ⚠ IT DELEGATES RATHER THAN BRANCHING, and the delegation is the point: the
// number is agentspec's, with a measurement beside it, and this binary must not
// become a second authority on it. The only reason this method exists is that
// the boot banner PRINTS the resolved value — a banner naming the raw field
// would print `0` on every deployment, which is not a port.
func (c config) agentGatewayPort() int {
	return agentspec.ResolveGatewayPort(c.AgentGatewayPort)
}

// routerActorLabel and routerReservedActor are the permission router's rule for
// the actor name a service-tier caller asserts (a DNS-label-like shape, and one
// reserved backfill sentinel). The router refuses anything else with 403, so
// validate checks RouterActor against it when the approval gate is configured.
// A copy of a rule another service owns: if the router widens it, this only
// refuses a value that would have worked; if it narrows it, prompts 403 again.
var routerActorLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

const routerReservedActor = "pre-0035-unattributed"

// defaultRouterActor is the name this service asserts to the permission router
// when MUSTER_ROUTER_ACTOR is unset. The router validates it as an actor label.
const defaultRouterActor = "muster"

// headerName is what MUSTER_ROUTER_ACTOR_HEADER and MUSTER_ROUTER_TOKEN_HEADER
// must look like: an HTTP header field name, restricted to the letters, digits
// and hyphens every real header name uses.
var headerName = regexp.MustCompile(`^[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*$`)

// config is everything this binary reads from the environment, resolved once.
//
// 🔴 IT IS A VALUE, NOT A PILE OF os.Getenv CALLS SCATTERED THROUGH main(), SO
// THE WIRING IS TESTABLE WITHOUT AN ENVIRONMENT. buildApp takes one of these;
// every test below constructs one directly. A wiring bug found by a test that
// had to mutate the process environment is a test that cannot run in parallel
// with any other.
type config struct {
	Port     int
	Database string
	// NoMigrate makes buildApp CHECK the schema (db.CheckCurrent) instead of
	// migrating it. Never read from the environment: only `muster server
	// demo-seed ask` sets it (demoseed_cmd.go), a second process that must not
	// move the schema under the running server.
	NoMigrate bool
	// DatabaseFallback is DATABASE_URL_FILE's URL when DATABASE_URL is set as
	// well (databaseFallback, main): tried with its credentials only when
	// Postgres refuses Database's login (connectDatabase). "" for none.
	DatabaseFallback string
	// MetricsPort, when non-zero, binds the metrics listener: the only one that
	// serves /metrics (api.MetricsHandler), and nothing else.
	MetricsPort int

	UIPassword    string
	HookToken     string
	ServiceToken  string
	SecureCookies bool

	// AuthMode is MUSTER_AUTH_MODE: "password" (the default) or "gotrue".
	AuthMode string
	// GoTrueURL and GoTrueSecret reach muster's GoTrue. Set in either mode:
	// in password mode they arm only the admin claim, so the operator's login
	// can be bound before the mode is flipped.
	GoTrueURL    string
	GoTrueSecret string
	// OIDC is single sign-on's settings (MUSTER_OIDC_*), as read; validateOIDC
	// checks them.
	OIDC oidcConfig
	// BrowserPort, when non-zero, binds the BROWSER listener: the only one on
	// which gotrue mode serves a session (api.BrowserListener). The main port
	// then serves machine tokens only. The reverse holds too: in gotrue mode the
	// browser listener refuses the SHARED hook/service tokens (403) and admits
	// only personal mst_ tokens on the /api/ tier (refuseSharedTokenOnBrowserListener).
	BrowserPort int

	PublicURL string

	// GitHubAppID / GitHubAppKey configure the GitHub App (both or neither;
	// loadConfig refuses half, and a key that does not parse).
	// GitHubAppAccounts is the REQUIRED allowlist of installation accounts.
	GitHubAppID       int64
	GitHubAppKey      *rsa.PrivateKey
	GitHubAppAccounts []githubapp.Account
	// GitHubAppAccess is the agent tokens' permission mode (never "" once
	// loaded with an App; AccessWrite when unset).
	GitHubAppAccess githubapp.Access

	// CheckoutWaitTimeout is agents.CheckoutWaitTimeout for this server: 0 means
	// the default (agents.DefaultCheckoutWaitTimeout).
	CheckoutWaitTimeout time.Duration

	// ConnectorEncKey is the 32-byte AES key connector secrets are sealed with.
	// Empty means the connector store is not built (the feature is off).
	ConnectorEncKey []byte
	// ConnectPort, when non-zero, binds a second listener serving only the
	// agent-facing connector surface.
	ConnectPort int
	// AgentConnectURL is handed to every agent as MUSTER_CONNECT_URL, and is
	// what makes a claude-code agent's network policy allow ConnectPort to muster.
	AgentConnectURL string

	FaroURL     string
	FaroKey     string
	FaroTracing bool
	// FaroUpstream is MUSTER_FARO_UPSTREAM: the Faro receiver the relay
	// forwards to. Set, it takes precedence over FaroURL.
	FaroUpstream string

	// HostPrefs is MUSTER_HOST_ICONS, checked
	// (ui.HostPreferences.Normalized); the zero value names no host.
	HostPrefs ui.HostPreferences

	TagAutoDispatch bool
	// PluginAutostart is MUSTER_PLUGIN_AUTOSTART: plugin auto-start may run at
	// all (api.Extensions.PluginAutostart). Off by default.
	PluginAutostart bool
	TaskReapAfter   time.Duration
	// AgentReapStoppedAfter is MUSTER_AGENT_REAP_STOPPED_AFTER
	// (api.DefaultAgentReapStoppedAfter when unset; 0 = the reaper is off).
	AgentReapStoppedAfter time.Duration
	// AgentSleep is MUSTER_AGENT_SLEEP_AFTER (api.DefaultAgentSleepAfter when
	// unset; the zero value = no agent sleeps).
	AgentSleep api.AgentSleepAfter
	// Officers is MUSTER_OFFICERS parsed, each with its token
	// (officers.Parse). Empty: the officer runtime is off.
	Officers []officers.Officer
	// OfficersSet is MUSTER_OFFICERS being set at all, an empty `[]`
	// included: with a database it turns on the built-in officer store (the
	// admin API and the Attention sweep) whether or not any officer is
	// declared — the "on, empty roster" state.
	OfficersSet bool
	// OfficerImagePullSecret is MUSTER_OFFICER_IMAGE_PULL_SECRET, trimmed;
	// "" is none. OfficerImageRegistries is whether
	// MUSTER_OFFICER_IMAGE_REGISTRIES is set (validateOfficerImagePullSecret).
	OfficerImagePullSecret string
	OfficerImageRegistries bool
	// OfficerAutoRestart is MUSTER_OFFICER_AUTO_RESTART_AFTER and
	// MUSTER_OFFICER_AUTO_RESTART_MAX_PER_DAY (parseOfficerAutoRestart): the
	// defaults when unset, the zero value (off) when either is off.
	OfficerAutoRestart officers.AutoRestart
	// SendQueueIdle is MUSTER_SEND_QUEUE_IDLE (sendqueue.DefaultIdleFor when
	// unset).
	SendQueueIdle time.Duration
	// FocusInterval is MUSTER_FOCUS_INTERVAL (focus.DefaultInterval when
	// unset; 0 = no periodic pass).
	FocusInterval time.Duration
	// FocusRetention is MUSTER_FOCUS_RETENTION (focus.DefaultRetention unset).
	FocusRetention time.Duration
	// FocusModel is MUSTER_FOCUS_MODEL (focus.DefaultModel unset).
	FocusModel string
	// SuggestOff is MUSTER_SUGGEST=off: the suggested-replies kill switch.
	SuggestOff bool
	// SuggestOn is MUSTER_SUGGEST=on (set explicitly): with no database, where
	// nobody can save a choice, it turns suggestions on for everyone
	// (suggest.Engine.On). With a database it changes nothing: each user's own
	// switch, off until they turn it on, governs.
	SuggestOn bool
	// CharterSummaryOff is MUSTER_CHARTER_SUMMARY=off: no officer charter
	// summary is written, and no model call is made for one.
	CharterSummaryOff bool
	// UsagePing is the usage ping's decision (usageping.Decide over
	// MUSTER_USAGE_PING and DO_NOT_TRACK); UsagePingURL its collector ("" is
	// usageping.DefaultEndpoint); UsagePingDeploy the deployment mode it
	// reports (usageping.Deploy).
	UsagePing       usageping.Decision
	UsagePingURL    string
	UsagePingDeploy string
	// UpdateCheck is the update check's decision (usageping.Decide over
	// MUSTER_UPDATE_CHECK and DO_NOT_TRACK); UpdateCheckURL its address (""
	// is updatecheck.LatestURL).
	UpdateCheck    usageping.Decision
	UpdateCheckURL string
	// ErrorReportURL and ErrorReportToken are the opt-in error reports'
	// intake and its key; "" (the default) sends nothing (errorreport.go).
	ErrorReportURL   string
	ErrorReportToken string
	// SuggestModel is MUSTER_SUGGEST_MODEL (suggest.DefaultModel unset).
	SuggestModel string
	// AskHeadlinesOff is MUSTER_ASK_HEADLINES=off: no ask headline summary is
	// made. AskHeadlineModel is MUSTER_ASK_HEADLINE_MODEL
	// (suggest.DefaultHeadlineModel unset).
	AskHeadlinesOff  bool
	AskHeadlineModel string
	// AgentsIdleAfter is MUSTER_AGENTS_IDLE_AFTER (ui.DefaultIdleSectionAfter
	// when unset; 0 = no Idle section). AgentsIdleAfterRaw is the value as
	// set ("" unset), for the banner.
	AgentsIdleAfter    time.Duration
	AgentsIdleAfterRaw string
	// AgentStuck is the outcome watchdog's thresholds (MUSTER_AGENT_STUCK_NO_REPLY,
	// MUSTER_AGENT_STUCK_SILENT) and AgentWatchdogInterval its sweep
	// (MUSTER_AGENT_WATCHDOG_INTERVAL), defaults filled.
	AgentStuck            agentoutcome.Thresholds
	AgentWatchdogInterval time.Duration

	// Mirror turns the mirrored-sessions plugin on (MUSTER_MIRROR=1).
	Mirror bool
	// Plugins turns the plugin interface on (MUSTER_PLUGINS=1).
	Plugins bool
	// PluginTaskNamespaces is MUSTER_PLUGIN_TASK_NAMESPACES, split on commas.
	PluginTaskNamespaces []string
	// PluginOrigins is MUSTER_PLUGIN_ORIGINS, parsed (nil when unset).
	PluginOrigins []plugins.OriginPattern
	// ClientAddr is MUSTER_TRUSTED_PROXIES with MUSTER_CLIENT_IP_HEADER,
	// parsed; never nil after loadConfig (an unset pair is the strict policy).
	ClientAddr *clientaddr.Policy
	// DirectClients is MUSTER_DIRECT_CLIENTS=1: no proxy in front of muster.
	DirectClients bool
	// SessionRouting is MUSTER_SESSION_ROUTING=1; RouteRelayAllow is
	// MUSTER_ROUTE_RELAY_ALLOW, parsed (validate refuses one that does not parse).
	SessionRouting     bool
	RouteRelayAllowRaw string
	RouteRelayAllow    plugins.RelayAllowlist
	// PRMailSenders is MUSTER_PR_MAIL_SENDERS, parsed (loadConfig refuses one
	// that does not parse); empty is pull-request routing off.
	PRMailSendersRaw string
	PRMailSenders    plugins.PRMailSenders
	// FleetReportSenders and FleetReportPaths are MUSTER_FLEET_REPORT_SENDERS
	// and MUSTER_FLEET_REPORT_PATHS, parsed (loadConfig refuses either that
	// does not parse, and senders without paths); empty senders is off.
	FleetReportSenders plugins.SenderList
	FleetReportPaths   plugins.FleetReportPaths
	// MailResumeAllow is MUSTER_MAIL_RESUME_ALLOW, parsed (loadConfig refuses
	// one that does not parse); empty is the mail resume off. MailResumeOff is
	// MUSTER_MAIL_RESUME_OFF=1, its kill switch.
	MailResumeAllowRaw string
	MailResumeAllow    plugins.RelayAllowlist
	MailResumeOff      bool
	// TaskRouting is MUSTER_TASK_ROUTING=1; ChiefDispatchOwners
	// MUSTER_CHIEF_DISPATCH_OWNERS, parsed (loadConfig refuses one that does not
	// parse) — non-empty turns agent_dispatch on.
	TaskRouting            bool
	ChiefDispatchOwnersRaw string
	ChiefDispatchOwners    map[int64]bool
	// OfficerDispatchLive and OfficerDispatchPerDay are
	// MUSTER_OFFICER_DISPATCH_LIVE / _PER_DAY (0: the default).
	OfficerDispatchLive   int
	OfficerDispatchPerDay int
	// TeamsOnServerPool is MUSTER_TEAMS_ON_SERVER_POOL, parsed (loadConfig
	// refuses one that does not parse; boot refuses an id that is not a team,
	// checkTeamsOnServerPool).
	TeamsOnServerPool map[int64]bool
	// TeamsOnGitHubApp is MUSTER_TEAMS_ON_GITHUB_APP, parsed (loadConfig
	// refuses one that does not parse or has no App; boot refuses an id that
	// is not a team, checkTeamsOnGitHubApp).
	TeamsOnGitHubApp map[int64]bool
	// ChiefDispatchModels is MUSTER_CHIEF_DISPATCH_MODELS, parsed
	// (parseDispatchModels): the model card's OpenRouter models.
	ChiefDispatchModels []string
	// ChiefPrimaryRolloverTokens is MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS
	// (default api.DefaultChiefPrimaryRolloverTokens; 0: the rollover is off).
	ChiefPrimaryRolloverTokens int64

	// ChiefNudges is MUSTER_CHIEF_NUDGES=1; ChiefNudgeIdle, ChiefNudgeHourlyCap
	// and ChiefNudgeLiveOwners its settings (loadConfig refuses a value that
	// does not parse).
	ChiefNudges          bool
	ChiefNudgeIdle       time.Duration
	ChiefNudgeHourlyCap  int
	ChiefNudgeLiveOwners map[int64]bool
	// ChiefNudgeNeedsYouLiveOwners is MUSTER_CHIEF_NUDGE_NEEDS_YOU_LIVE_OWNERS:
	// a needs-you nudge is live only for an owner in both lists.
	ChiefNudgeNeedsYouLiveOwners map[int64]bool
	// ChiefNudgeChiefChatQuotesLiveOwners is
	// MUSTER_CHIEF_NUDGE_CHIEF_CHAT_QUOTES_LIVE_OWNERS: a nudge quoting the
	// owner's typed Chief chat is live only for an owner in it too.
	ChiefNudgeChiefChatQuotesLiveOwners map[int64]bool
	// SessionState runs session state's pass (MUSTER_SESSION_STATE=1; off by
	// default): every session's state and its episodes (internal/sessionstate).
	SessionState bool
	// ManagedSessions is MUSTER_MANAGED_SESSIONS=1 (off by default): sessions
	// their owner asks their chief to keep going (docs/managed-sessions.md).
	ManagedSessions bool
	// FleetDigest turns on the chief panel's fleet digest card and
	// fleet_list's fleet fields (MUSTER_FLEET_DIGEST=1; off by default).
	FleetDigest bool
	// FleetCairn offers the chief session_arc and session_cairn_search and
	// adds a session's arc to session_context (MUSTER_FLEET_CAIRN=1; off by
	// default).
	FleetCairn             bool
	ChiefNudgeAskThreshold float64
	// MorningReport runs the morning report (MUSTER_MORNING_REPORT=1; off by
	// default) on the schedule MorningReportAt: 08:00 (morning.ReportHour) in
	// MUSTER_MORNING_REPORT_TZ (an IANA zone; unset, the server's local zone,
	// which Go reads as UTC when the host names none).
	MorningReport   bool
	MorningReportAt morning.Schedule
	// MorningReportPush sends each day's report to its owner's devices
	// (MUSTER_MORNING_REPORT_PUSH=1; off by default: the report is stored
	// and reachable either way).
	MorningReportPush bool

	// DialDenyPrivate is MUSTER_DIAL_DENY_PRIVATE=1 (off by default): the
	// postgres connector dials its database through safedial (dialGuard).
	DialDenyPrivate bool

	// InternalHTTP are the MUSTER_INTERNAL_HTTP_CONNECTORS connectors, each
	// with its token (nil: none).
	InternalHTTP []*connectors.InternalHTTP

	// AskLog is the ask log's configuration (asklog_config.go).
	AskLog askLogConfig

	// Lander is the merge queue (MUSTER_LANDER and its two keys, lander.go);
	// nil while off.
	Lander *api.LanderConfig
	// Pages turns shareable pages on (MUSTER_PAGES=1; off by default).
	Pages bool
	// PagesUploadBytes is MUSTER_PAGES_UPLOAD_BYTES (0: the default).
	PagesUploadBytes int64
	// PagesAssetMaxBytes, PagesAssetsMaxBytes and PagesAssetsMaxCount are
	// MUSTER_PAGES_ASSET_MAX_BYTES, MUSTER_PAGES_ASSETS_MAX_BYTES and
	// MUSTER_PAGES_ASSETS_MAX_COUNT (0: the default).
	PagesAssetMaxBytes  int64
	PagesAssetsMaxBytes int64
	PagesAssetsMaxCount int
	// PagesPublicListen is MUSTER_PAGES_PUBLIC_LISTEN, the public pages
	// listener's address ("" : none), and PagesPublicPort its port.
	PagesPublicListen string
	PagesPublicPort   int
	// PagesPublicURL is MUSTER_PAGES_PUBLIC_URL without a trailing slash: the
	// base of every share link's address while the listener is on.
	PagesPublicURL string

	// CCUsage is the Claude account usage poller's (ccusage_config.go).
	CCUsage ccUsageConfig

	// ChiefSessionRuntimes is MUSTER_CHIEF_SESSION_RUNTIMES, split on commas
	// (validateSessionRuntimes refuses an unknown or repeated entry), without
	// the retired `gateway`; ChiefSessionRuntimeGatewayIgnored is whether it
	// named it (the banner's warning).
	ChiefSessionRuntimes              []string
	ChiefSessionRuntimeGatewayIgnored bool
	// StepUpWindow is internal/stepup's freshness window (MUSTER_STEPUP_WINDOW;
	// stepup.DefaultWindow when unset). loadConfig refuses an out-of-bounds one.
	StepUpWindow time.Duration
	// StepUpMaxAge is the sliding window's hard cap (MUSTER_STEPUP_MAX_AGE; 0
	// when unset: stepup.MaxAge's default). loadConfig refuses one out of
	// bounds or shorter than the window.
	StepUpMaxAge time.Duration
	// LiveHeartbeat is MUSTER_LIVE_HEARTBEAT (0 when unset: ui's default).
	// loadConfig refuses an out-of-bounds one.
	LiveHeartbeat time.Duration

	// FlowAgentDenyWords is MUSTER_FLOW_AGENT_DENY_WORDS, split on commas.
	FlowAgentDenyWords []string
	// STTURL and STTToken are the speech-to-text service behind the message
	// box's microphone. Dictation is on iff STTToken is set; STTURL alone
	// boots, inert (the deployment names the service before its secret
	// exists), but the feature registry reports it MISCONFIGURED, so the
	// doctor fails it (features.go); a token with no URL refuses to boot.
	STTURL   string
	STTToken string
	// STTModel is MUSTER_STT_MODEL: the `model` field each request carries,
	// "" for none.
	STTModel string
	// Uploads: the raw MUSTER_S3_* / MUSTER_UPLOAD_* values. buildUploads
	// parses and validates them; nothing here refuses to boot.
	S3Endpoint       string
	S3Bucket         string
	S3AccessKey      string
	S3SecretKey      string
	S3Region         string
	UploadSigningKey string
	UploadMaxBytes   string
	UploadLinkTTL    string

	RouterURL   string
	RouterToken string
	RouterActor string
	// RouterActorHeader and RouterTokenHeader name the headers the router
	// reads; empty means the router package's defaults.
	RouterActorHeader string
	RouterTokenHeader string

	// LegacyProvenancePrefix is MUSTER_LEGACY_PROVENANCE_HEADER_PREFIX; see
	// api.Extensions.LegacyProvenanceHeaderPrefix.
	LegacyProvenancePrefix string

	// Standalone is the operator's EXPLICIT declaration that this deployment has
	// no permission router behind it, and therefore no session transcripts.
	//
	// 🔴 IT EXISTS BECAUSE "NO ROUTER CONFIGURED" AND "FORGOT TO CONFIGURE THE
	// ROUTER" ARE THE SAME OBSERVABLE, AND THEY MUST NOT GET THE SAME
	// BEHAVIOUR. api.Extensions.defects treats a notes store with no session
	// liveness probe as a READINESS DEFECT precisely because the degraded
	// rendering ("no transcript recorded") is indistinguishable from the truth —
	// it is a page that states a falsehood, silently, on every row. This flag is
	// how an operator says the sentence is TRUE here: there is no session store,
	// so no transcript is recorded, and the page is correct.
	//
	// ⚠ SETTING IT DOES NOT MAKE THE SERVER STANDALONE. It records a claim about
	// the deployment. If a router IS configured, the router's probe wins and this
	// flag changes nothing — see buildSessionLiveness.
	Standalone bool

	// ApprovalGateURL / ApprovalGateToken point the claude-code approval relay at
	// the permission router's gate door (POST/GET/DELETE /api/gate) and NOTHING
	// else. They are a both-or-neither pair (validate refuses half of one).
	//
	// 🔴 THEY DO NOT MAKE THIS A ROUTER DEPLOYMENT. They are legal beside
	// Standalone, they never reach buildSessionLiveness or api.Server.UseRouter, and
	// the client built from them is handed to the server ONLY as the relay's
	// api.GatePort. They are the relay's ONLY gate: when unset the relay answers
	// 503 and every prompt falls back to the agent's terminal, whether or not a
	// permission router is configured. The actor asserted is RouterActor
	// (default "muster"), checked by validate against the router's label rule.
	ApprovalGateURL   string
	ApprovalGateToken string

	// VAPIDPublicKey / VAPIDPrivateKey / VAPIDSubject are muster's own Web Push
	// identity (internal/push). ALL OR NONE: validate refuses one or two of
	// them, and refuses three that are not a working identity (the private key
	// must derive the public one; the subject must be mailto: or https).
	VAPIDPublicKey  string
	VAPIDPrivateKey string
	VAPIDSubject    string
	// PushExtraHosts is MUSTER_PUSH_EXTRA_HOSTS as read; validate parses it
	// (push.ParseExtraHosts) and pushExtraHosts returns the clean list.
	PushExtraHosts string
	// NotifyLinkHosts is MUSTER_NOTIFY_LINK_HOSTS as read; validate parses it
	// (push.ParseExtraHosts: the same exact-host grammar) and notifyLinkHosts
	// returns the clean list.
	NotifyLinkHosts string
	// AndroidAllowPINKeys is MUSTER_ANDROID_ALLOW_PIN_KEYS.
	AndroidAllowPINKeys bool
	// AndroidPackage / AndroidCertSHA256 are MUSTER_ANDROID_PACKAGE and
	// MUSTER_ANDROID_CERT_SHA256 as read; validate builds them
	// (api.BuildAssetLinks) and assetLinks returns the body.
	AndroidPackage    string
	AndroidCertSHA256 string
	// AndroidSSOOrigins is MUSTER_ANDROID_SSO_ORIGINS as read; validate parses
	// it (api.ParseSSOOrigins) and ssoOrigins returns the clean list.
	AndroidSSOOrigins string

	// AgentProvisioner names the provisioning backend: one of
	// provisionerChoices. Default provisionerNone, which leaves
	// api.Extensions.Provisioner nil and every lifecycle route refusing exactly
	// as it did before this knob existed.
	AgentProvisioner string

	// ChiefRuntime is MUSTER_CHIEF_RUNTIME (composechief.go): "compose", which
	// runs the chief in the docker compose install's `chief` container and sets
	// the agent plane above itself; "host", the chief on a machine each user
	// chooses; or "none", the chief only where the agent provisioner runs it.
	// After loadConfig it is never "": an unset value is resolved by
	// chiefRuntimeDefault (host with no agent provisioner, none beside one;
	// three components PR 5c), and ChiefRuntimeDefaulted records that it was.
	// ChiefSpecDir is the shared volume's mount point (MUSTER_CHIEF_SPEC_DIR);
	// ChiefClaudeToken is the chief's Claude subscription token
	// (MUSTER_CHIEF_CLAUDE_TOKEN), "" for the OpenRouter key through the LLM
	// proxy.
	ChiefRuntime          string
	ChiefRuntimeDefaulted bool
	ChiefSpecDir          string
	ChiefClaudeToken      string
	// ChiefLLMModel is MUSTER_CHIEF_LLM_MODEL: the OpenRouter model the
	// chief's requests are pinned to when it runs on the OpenRouter key
	// (api.DefaultChiefLLMModel when unset).
	ChiefLLMModel string
	// ChiefLLM is MUSTER_CHIEF_LLM: "" or "openrouter" (chiefllm.go), which
	// puts the Kubernetes deployment's admin chief on the LLM proxy.
	ChiefLLM string
	// LLMTestUpstream is MUSTER_TEST_LLM_UPSTREAM, accepted only with the
	// Compose chief runtime (testllm.go).
	LLMTestUpstream string
	// ChiefSessions is the chief's OpenRouter sessions' spend door
	// (chiefsessions.go): On when MUSTER_CHIEF_SESSIONS_OPENROUTER=1.
	ChiefSessions chiefSessionsConfig
	// CodexContainers is Codex in muster's containers (codexcontainers.go): On
	// when MUSTER_CODEX_CONTAINERS=1.
	CodexContainers codexContainersConfig
	// PreviewChat is chat inside a preview (previewchat.go): On when
	// MUSTER_OPENROUTER_PROVISIONING_KEY_FILE is set.
	PreviewChat previewChatConfig

	// AgentGateway names the agent runtime whose chat wire this deployment talks:
	// one of gatewayChoices. Default gatewayNone, which leaves
	// api.Extensions.Gateway nil and both chat routes refusing.
	//
	// 🔴 IT IS A SECOND KNOB RATHER THAN A BOOLEAN ON THE FIRST, BECAUSE THE TWO
	// ANSWER DIFFERENT QUESTIONS. AgentProvisioner says where instances live;
	// this says what protocol the process inside one speaks. A deployment can
	// legitimately want lifecycle without chat — and did, for the whole of the
	// step that wired the provisioner.
	AgentGateway string

	// AgentGatewayModel is the agent runtime's passthrough sentinel — the value its
	// gateway requires in the wire's `model` field. Required whenever AgentGateway
	// is not none, and refused at boot rather than at the first turn.
	//
	// 🔴 IT IS CONFIGURATION AND NOT A CONSTANT BECAUSE THE VALUE BELONGS TO THE
	// IMAGE. It is not the model an agent runs — the runtime selects that itself
	// — and there is no value this project could default it to that would be
	// right for an image it has never seen.
	AgentGatewayModel string

	// AgentGatewayPort is the port the agent runtime's gateway listens on. Zero
	// means agentspec.DefaultGatewayPort, and zero is what every deployment runs
	// with.
	//
	// 🔴 IT IS A PARAMETER OF THE SPEC, NOT OF THE CHAT TIER, DESPITE THE NAME.
	// agentspec.Build declares the port UNCONDITIONALLY — see its constant's own
	// note — because the port reaches the cluster at CREATE time, in the Service
	// and the Deployment annotation the driver resolves an address from (see
	// k8s.AnnotationPort). Gating
	// it on AgentGateway would leave every instance provisioned while chat was off
	// permanently addressless, and turning chat on later would silently require
	// re-provisioning each one. It is spelled MUSTER_AGENT_GATEWAY_PORT anyway
	// because the gateway is what the port is FOR and that is the word an operator
	// will search for.
	//
	// ⚠ ZERO IS THE UNSET SENTINEL AND NOT A SECOND DEFAULT. loadConfig refuses a
	// 0 that was WRITTEN, so this binary never has to decide what the number
	// should be — agentspec owns it, with the measurement beside it.
	AgentGatewayPort int

	// AgentRuntimeConfig and AgentRuntimeInstall are the agent runtime's own
	// configuration bundle: the configuration FILE the runtime reads, and the
	// script that installs it. Both are CONTENT, not names, and both are
	// REQUIRED whenever AgentGateway is not none — refused at boot, not at the
	// first dispatch.
	//
	// 🔴 THEY ARE CONFIGURATION AND NOT CONSTANTS FOR THE REASON
	// AgentGatewayModel IS, ONE STEP FURTHER. The sentinel "belongs to the
	// IMAGE"; so does a configuration file's SCHEMA, and so do the executable
	// names an install script has to re-exec. This module is public and the
	// runtime's identifier is a denied token, so carrying either would be a leak
	// as well as a coupling. internal/agentspec/runtimeconfig.go argues the
	// design at length and records the measurements behind it.
	//
	// 🔴 WHY THEY HOLD CONTENT RATHER THAN A ConfigMap NAME, WHICH IS A
	// DELIBERATE DEPARTURE FROM THE SHAPE THIS WAS ASKED FOR. A name would make
	// muster READ the object from the apiserver, and that costs three things the
	// content form does not: a `get configmaps` permission in muster's own
	// namespace — on a deployment whose single biggest out-of-repo blocker is
	// already RBAC (see provisioner.go prerequisite 1) — a resolution of which
	// namespace muster itself runs in, which nothing here knows today; and an
	// asymmetry between the two drivers, because the `noop` driver exists
	// precisely so the tiers above the provisioner can be developed with NO
	// cluster, and it would then either need in-cluster credentials or silently
	// build a different spec from the `kubernetes` one. With the content
	// projected by valueFrom.configMapKeyRef the operator still edits ONE
	// ConfigMap and `kubectl rollout restart` still applies it, the refusal below
	// is a pure function of the environment, every wiring test can construct the
	// configured state directly, and the spec is identical under both drivers.
	//
	// ⚠ WHAT IT COSTS, SO THE TRADE IS ON THE RECORD: the operator edits TWO
	// manifests rather than one — the ConfigMap and this Deployment's env — and a
	// key renamed in the ConfigMap without the env being updated fails the POD
	// rather than this refusal, as a CreateContainerConfigError naming the missing
	// key. That failure is loud and names the key, which is why it was accepted.
	//
	// ⚠ A ConfigMap IS NOT A SECRET STORE AND NEITHER OF THESE IS CONFIDENTIAL.
	// The credential the installed configuration ends up holding is NOT in here:
	// it is derived per agent from the row's token and travels to the instance as
	// agentspec.EnvGatewayBearer, in the spec's Secrets. Putting a credential in
	// this bundle would put it in a ConfigMap and in every instance's non-secret
	// file store.
	AgentRuntimeConfig  string
	AgentRuntimeInstall string

	// AgentImageRepo and AgentAPIURL are agentspec.Config's two required fields.
	// Required whenever AgentProvisioner is not none, and refused at boot rather
	// than at the first dispatch — see validate.
	AgentImageRepo string
	AgentAPIURL    string

	AgentImageTag      string
	AgentModel         string
	AgentOpenRouterKey string

	// AgentCairnURL and AgentCairnToken are the hosted subsystem-store
	// coordinates, reaching agentspec.Config as a BOTH-OR-NEITHER pair.
	//
	// 🔴 THE TOKEN IS A READ+WRITE CREDENTIAL ACROSS EVERY SCOPE OF THAT STORE, and
	// it is handed to ONE agent — the supervisor — by internal/agentprovision, not
	// to the fleet. Unset is the default and in that state no instance gets the
	// client, the credential or the prose that describes them. There is deliberately
	// no default URL: a built-in would collapse the gate to "is the token set".
	AgentCairnURL   string
	AgentCairnToken string

	// AgentNamespaceShared puts every instance in AgentNamespace instead of
	// giving each its own.
	//
	// 🔴 IT IS PHRASED AS THE NON-DEFAULT, WHICH IS THE OPPOSITE OF THE DRIVER'S
	// OWN FLAG, AND THAT IS DELIBERATE. k8s.Config.NamespacePerInstance defaults
	// FALSE, so a driver built from a zero config quietly shares one namespace —
	// while the row this service writes says `devpod-<name>`, a namespace that
	// would then hold nothing. Defaulting the deployment to per-instance keeps
	// the row and the cluster agreeing; an operator who wants the shared layout
	// says so and supplies the namespace.
	AgentNamespaceShared bool
	AgentNamespace       string
	AgentNamespacePrefix string
	// AgentNamespaceClusterRole turns on the least-privilege RBAC layout: muster
	// writes a RoleBinding of its own ServiceAccount to this ClusterRole into
	// each per-instance namespace before anything else there, so its
	// cluster-wide grant shrinks to namespaces and RoleBindings. Empty: no
	// RoleBinding, the namespaced rights must be cluster-wide (as before).
	AgentNamespaceClusterRole string

	// AgentWorkspacePersist asks for a workspace that survives a restart.
	//
	// ⚠ IT IS ALSO WHAT DECIDES WHETHER AgentStorageClass IS SENT AT ALL, because
	// the driver's WorkspaceStorageClass is a *string whose three states are nil
	// (refuse persistence), "" (the cluster's default class) and a name — and an
	// environment variable cannot tell unset from empty. So: persist off -> nil;
	// persist on -> a pointer to whatever the class variable holds, empty
	// included.
	AgentWorkspacePersist bool
	AgentStorageClass     string

	AgentEndpointTemplate string

	// AgentKubeQPS is the kubernetes driver's API client rate limit, in
	// requests per second (MUSTER_AGENT_KUBE_QPS). 0 is unset, which
	// kubeClientRateLimit reads as defaultAgentKubeQPS; set, it is refused
	// with any driver but kubernetes (validateKubeQPS). Its burst is twice it.
	//
	// 🔴 UNSET USED TO MEAN client-go's OWN DEFAULT, 5 PER SECOND WITH A BURST
	// OF 10, which nothing here chose. Reading every agent namespace costs
	// three requests each on the least-privilege layout, so a deployment with
	// a few dozen agents spent most of a minute of that budget on one read,
	// and the reads queued behind it failed with "rate: Wait(n=1) would exceed
	// context deadline".
	AgentKubeQPS int

	// AgentKinds is MUSTER_AGENT_KINDS as written (lower-cased, trimmed, in
	// order). Empty means agents.KindGateway alone — see config.agentKinds.
	AgentKinds []string
	// AgentCCImage is the claude-code kind's FULL image reference (tag or digest
	// required). There is no default: an image reference names a registry, and
	// that is installation state, the argument AgentImageRepo already makes.
	AgentCCImage string
	// AgentCCAccountNames is MUSTER_AGENT_CC_ACCOUNTS as written, in order, and
	// AgentCCTokens maps each name to its MUSTER_AGENT_CC_TOKEN_<NAME> value ("" when
	// that variable is unset — validateKinds refuses it).
	//
	// 🔴 AgentCCTokens HOLDS SUBSCRIPTION CREDENTIALS. Nothing may format this
	// struct with %v, and the banner prints names only.
	AgentCCAccountNames []string
	AgentCCTokens       map[string]string
	// AgentCCStorage is the claude-code kind's /data volume size ("" = 10Gi).
	AgentCCStorage string
	// AgentCCEphemeral is MUSTER_AGENT_CC_EPHEMERAL_STORAGE as read ("" =
	// unset: defaultAgentCCEphemeral; "0" = none). agentCCEphemeral resolves it.
	AgentCCEphemeral string
	// AgentCCCooldown and AgentCCMaxJobs are the account pool's limits
	// (MUSTER_AGENT_CC_RATE_LIMIT_COOLDOWN, MUSTER_AGENT_CC_MAX_CONCURRENT_JOBS);
	// zero is unset: ccpool.DefaultCooldown for the cooldown, and NO cap.
	AgentCCCooldown time.Duration
	AgentCCMaxJobs  int
	// AgentCCFailoverOff is MUSTER_AGENT_CC_FAILOVER=off: no claude-code agent
	// is moved to another Claude account (unset or on: they are).
	AgentCCFailoverOff bool
	// AgentCCBypassPools is MUSTER_AGENT_CC_BYPASS_POOLS read by splitList:
	// trimmed, in order, LOWER-CASED (pool names are lower-case only, so
	// "Pr-Review" names the pool "pr-review"). Empty is none.
	AgentCCBypassPools []string
	// AgentCCBypassTasks is MUSTER_AGENT_CC_BYPASS_TASKS read by envFlag
	// (fail-closed: only an explicit affirmative turns it on).
	AgentCCBypassTasks bool
	// AgentCCPoolDeployKeys is MUSTER_AGENT_CC_POOL_DEPLOY_KEYS parsed
	// (parsePoolDeployKeys): pool -> its repository and deploy-key Secret. nil is
	// none. AgentCCPoolDeployKeysErr is the parse's refusal, reported by
	// validateKinds.
	AgentCCPoolDeployKeys    map[string]agentspec.PoolDeployKey
	AgentCCPoolDeployKeysErr error
	// AgentCCEgressLockedPools is MUSTER_AGENT_CC_EGRESS_LOCKED_POOLS read by
	// splitList. Empty is none (deploy-key pools are locked regardless).
	AgentCCEgressLockedPools []string

	// AgentNetpolFromNS and AgentNetpolFromLabels say which pods a claude-code
	// agent's NetworkPolicy admits: muster's own. AgentNetpolFromLabels is the
	// variable AS WRITTEN; parsePodLabels is its one parser, and validateKinds
	// refuses what that rejects. Both are required exactly when the claude-code
	// kind is enabled on the kubernetes driver, and refused otherwise.
	AgentNetpolFromNS     string
	AgentNetpolFromLabels string

	// OfficerEgressCIDRs is MUSTER_OFFICER_EGRESS_CIDRS parsed
	// (parseOfficerEgressCIDRs): sorted by block then port. nil is none.
	OfficerEgressCIDRs []provision.CIDRPort
	// OfficerEgressDNS is MUSTER_OFFICER_EGRESS_DNS=unfiltered.
	OfficerEgressDNS bool
}

// officerEgressDNSUnfiltered is the one value MUSTER_OFFICER_EGRESS_DNS takes.
const officerEgressDNSUnfiltered = "unfiltered"

// officerEgressSet reports whether either officer egress setting is set.
func (c config) officerEgressSet() bool { return len(c.OfficerEgressCIDRs) > 0 || c.OfficerEgressDNS }

// parseOfficerAutoRestart reads the wake loop's auto-restart policy:
// MUSTER_OFFICER_AUTO_RESTART_AFTER (a Go duration from 1m to 24h, or 0 /
// off; unset officers.DefaultAutoRestartAfter) and
// MUSTER_OFFICER_AUTO_RESTART_MAX_PER_DAY (0 to 100; unset
// officers.DefaultAutoRestartMaxPerDay). Either turned off answers the zero
// value: an instance in error then holds its slot until an operator acts. Any
// other value refuses to boot.
func parseOfficerAutoRestart(getenv func(string) string) (officers.AutoRestart, error) {
	p := officers.AutoRestart{After: officers.DefaultAutoRestartAfter, MaxPerDay: officers.DefaultAutoRestartMaxPerDay}
	switch v := strings.TrimSpace(getenv(envOfficerAutoRestartAfter)); v {
	case "":
	case "0", "off":
		p.After = 0
	default:
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute || d > 24*time.Hour {
			return officers.AutoRestart{}, fmt.Errorf("invalid %s %q: a Go duration from 1m to 24h, or 0 or off to turn it off (unset means %s)",
				envOfficerAutoRestartAfter, v, officers.DefaultAutoRestartAfter)
		}
		p.After = d
	}
	if v := strings.TrimSpace(getenv(envOfficerAutoRestartMaxPerDay)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 100 {
			return officers.AutoRestart{}, fmt.Errorf("invalid %s %q: a whole number from 0 to 100, 0 to turn it off (unset means %d)",
				envOfficerAutoRestartMaxPerDay, v, officers.DefaultAutoRestartMaxPerDay)
		}
		p.MaxPerDay = n
	}
	if !p.On() {
		return officers.AutoRestart{}, nil
	}
	return p, nil
}

// parseOfficerEgressCIDRs parses MUSTER_OFFICER_EGRESS_CIDRS: a comma list of
// `<cidr>:<port>`, each held to provision.CheckEgressCIDR (the one rule, also
// applied by Spec.Validate at dispatch). Blank entries are skipped (a trailing
// comma). It REFUSES rather than skips a malformed entry or a duplicate: an
// allow-list that silently dropped an entry the operator wrote would boot
// with a different allow-list than the one they read. The result is sorted
// by block then port, so the banner and the spec do not depend on order.
func parseOfficerEgressCIDRs(v string) ([]provision.CIDRPort, error) {
	var out []provision.CIDRPort
	seen := map[provision.CIDRPort]bool{}
	for _, raw := range strings.Split(v, ",") {
		e := strings.TrimSpace(raw)
		if e == "" {
			continue
		}
		i := strings.LastIndex(e, ":")
		if i < 0 {
			return nil, fmt.Errorf("invalid %s entry %q: want <ipv4-cidr>:<port>, e.g. 192.0.2.0/24:443",
				envOfficerEgressCIDRs, e)
		}
		port, err := strconv.Atoi(e[i+1:])
		if err != nil {
			return nil, fmt.Errorf("invalid %s entry %q: the port %q is not a number (want <ipv4-cidr>:<port>)",
				envOfficerEgressCIDRs, e, e[i+1:])
		}
		c := provision.CIDRPort{CIDR: e[:i], Port: port}
		if err := provision.CheckEgressCIDR(c); err != nil {
			return nil, fmt.Errorf("invalid %s entry %q: %v", envOfficerEgressCIDRs, e, err)
		}
		if seen[c] {
			return nil, fmt.Errorf("invalid %s: %s is listed twice", envOfficerEgressCIDRs, c)
		}
		seen[c] = true
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b provision.CIDRPort) int {
		if a.CIDR != b.CIDR {
			return strings.Compare(a.CIDR, b.CIDR)
		}
		return a.Port - b.Port
	})
	return out, nil
}

// officerEgressBannerLine is the boot banner's `officer egress:` line, drawn
// under the claude-code network line whenever an agent NetworkPolicy is
// written (validateOfficerEgress refuses either setting otherwise, so there is
// no other state to announce).
func officerEgressBannerLine(c config) string {
	blocks := "no address blocks (" + envOfficerEgressCIDRs + " unset)"
	if len(c.OfficerEgressCIDRs) > 0 {
		s := make([]string, 0, len(c.OfficerEgressCIDRs))
		for _, b := range c.OfficerEgressCIDRs {
			s = append(s, b.String())
		}
		blocks = "TCP to [" + strings.Join(s, ", ") + "] (" + envOfficerEgressCIDRs + ")"
	}
	dns := "no cluster DNS (" + envOfficerEgressDNS + " unset)"
	if c.OfficerEgressDNS {
		dns = "cluster DNS UNFILTERED, any name (" + envOfficerEgressDNS + "=" + officerEgressDNSUnfiltered + ")"
	}
	return fmt.Sprintf("officer egress: an officer instance's lock admits %s and %s, on top of muster's connect port; "+
		"officers only (never a locked pool worker, a task agent or the chief), applied when an officer instance is "+
		"started", blocks, dns)
}

// validateOfficerEgress refuses an officer egress setting this deployment
// writes no NetworkPolicy for: without one there is no lock for it to widen,
// and an operator reading the setting would believe officers are confined to
// it. It runs from validate() directly, not under the provisioner's checks,
// so a deployment with no provisioner at all still hears it.
func (c config) validateOfficerEgress() error {
	if !c.officerEgressSet() || c.agentNetworkPolicy() {
		return nil
	}
	return fmt.Errorf("%s or %s is set but this deployment writes no agent NetworkPolicy (it needs %s=%s and %s "+
		"in %s): there is no officer egress lock for it to widen, so it would be an allow-list that confines "+
		"nothing. Unset it, or run officers on the %s driver",
		envOfficerEgressCIDRs, envOfficerEgressDNS, envAgentProvisioner, provisionerK8s, agents.KindClaudeCode,
		envAgentKinds, provisionerK8s)
}

// agentKinds resolves the unset list to the gateway kind alone, for the reason
// agentProvisioner's doc gives about configs built outside loadConfig.
func (c config) agentKinds() []string {
	if len(c.AgentKinds) == 0 {
		return []string{agents.KindGateway}
	}
	return c.AgentKinds
}

// claudeCodeEnabled reports whether the claude-code kind is in the list.
func (c config) claudeCodeEnabled() bool {
	for _, k := range c.agentKinds() {
		if k == agents.KindClaudeCode {
			return true
		}
	}
	return false
}

// confinedKindsEnabled reports whether a kind whose pod is confined and keeps a
// persistent /data volume is enabled: claude-code, which declares network
// isolation unconditionally (agentspec.ClaudeCodeNetwork) and a persistent
// workspace.
func (c config) confinedKindsEnabled() bool {
	return c.claudeCodeEnabled()
}

// agentNetworkPolicy reports whether this deployment renders a NetworkPolicy
// for its confined agents (claude-code): such a kind is enabled AND the
// driver is the one that has NetworkPolicies.
//
// 🔴 ONE PREDICATE, THREE READERS, AND THEY MUST NOT DISAGREE: validateKinds
// (are the two selector variables required, or refused), k8sDriverConfig (is
// k8s.Config.NetworkPolicy set) and the banner (which arm is printed). The kind
// declares network isolation in its spec unconditionally, so where this is true
// the driver MUST be given the selector: k8sDriverConfig sets the pointer on
// exactly this predicate, and validateKinds requires the two variables on
// exactly this predicate. If those two disagreed, k8sDriverConfig would either
// hand the driver an empty selector (k8s.New refuses it, at boot) or leave the
// pointer nil (the driver then refuses every claude-code spec at CheckSpec, on
// whatever path reached it). A banner that disagreed would print the wrong arm
// — "WRITTEN" over a deployment that writes nothing, or the reverse.
func (c config) agentNetworkPolicy() bool {
	return c.confinedKindsEnabled() && c.agentProvisioner() == provisionerK8s
}

// parsePodLabels parses a comma list of `key=value` pod labels.
//
// 🔴 IT DOES NOT LOWER-CASE, UNLIKE splitList. A label value is case-sensitive
// to the apiserver, so normalising one here would render a selector that matches
// nothing — and a selector that matches nothing is a policy that admits nobody.
//
// It refuses rather than skips: an entry with no `=`, an empty key or value, a
// key written twice, and an empty list. Each of those dropped silently would
// WIDEN or EMPTY the selector the operator wrote.
func parsePodLabels(v string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, value, ok := strings.Cut(part, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || key == "" || value == "" {
			return nil, fmt.Errorf("entry %q is not key=value", part)
		}
		if msgs := validation.IsQualifiedName(key); len(msgs) > 0 {
			return nil, fmt.Errorf("entry %q: label key %q: %s", part, key, strings.Join(msgs, "; "))
		}
		if msgs := validation.IsValidLabelValue(value); len(msgs) > 0 {
			return nil, fmt.Errorf("entry %q: label value %q: %s", part, value, strings.Join(msgs, "; "))
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("label key %q is written twice", key)
		}
		out[key] = value
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("it names no label")
	}
	return out, nil
}

// parseHostIcons parses MUSTER_HOST_ICONS: a comma list of `<host>=<icon>`.
// Which hosts and icons are allowed is ui.HostPreferences.Normalized's; this
// refuses only an entry that is not host=icon. Empty is none.
func parseHostIcons(v string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		host, icon, ok := strings.Cut(part, "=")
		host, icon = strings.TrimSpace(host), strings.TrimSpace(icon)
		if !ok || host == "" || icon == "" {
			return nil, fmt.Errorf("entry %q is not host=icon", part)
		}
		if _, dup := out[strings.ToLower(host)]; dup {
			return nil, fmt.Errorf("host %q is given two icons", host)
		}
		out[strings.ToLower(host)] = icon
	}
	return out, nil
}

// splitList parses a comma list: trimmed, lower-cased, empties dropped.
// parsePoolDeployKeys reads MUSTER_AGENT_CC_POOL_DEPLOY_KEYS: a comma list of
// `<pool>=<owner>/<name>:<secret>`. The pool is lower-cased (as
// MUSTER_AGENT_CC_BYPASS_POOLS') and must be a valid pool name; the repository
// must be owner/name; the Secret a DNS subdomain. A pool listed twice is
// refused: two keys for one pool would leave which one a worker gets to map
// order. "" is nil.
func parsePoolDeployKeys(v string) (map[string]agentspec.PoolDeployKey, error) {
	entries := strings.Split(v, ",")
	out := map[string]agentspec.PoolDeployKey{}
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		pool, rest, ok := strings.Cut(e, "=")
		repo, secret, ok2 := strings.Cut(rest, ":")
		pool, repo, secret = strings.ToLower(strings.TrimSpace(pool)), strings.TrimSpace(repo), strings.TrimSpace(secret)
		switch {
		case !ok || !ok2:
			return nil, fmt.Errorf("invalid %s entry %q: want <pool>=<owner>/<name>:<secret>", envAgentCCPoolDeployKeys, e)
		case !agents.ValidWorkerPool(pool):
			return nil, fmt.Errorf("invalid %s entry %q: a worker pool name is 1-63 of [a-z0-9-], starting with a "+
				"letter or digit", envAgentCCPoolDeployKeys, e)
		case !jobs.ValidRepo(repo):
			return nil, fmt.Errorf("invalid %s entry %q: the repository must be owner/name", envAgentCCPoolDeployKeys, e)
		case len(validation.IsDNS1123Subdomain(secret)) != 0:
			return nil, fmt.Errorf("invalid %s entry %q: the Secret's name must be a DNS subdomain (lower case)",
				envAgentCCPoolDeployKeys, e)
		}
		if _, dup := out[pool]; dup {
			return nil, fmt.Errorf("invalid %s: pool %q is listed twice", envAgentCCPoolDeployKeys, pool)
		}
		out[pool] = agentspec.PoolDeployKey{Repo: repo, Secret: secret}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// egressLockedPools is every egress-locked pool, sorted: the listed ones and
// every deploy-key pool (agentspec.PoolEgressLocked's set).
func (c config) egressLockedPools() []string {
	set := map[string]bool{}
	for _, p := range c.AgentCCEgressLockedPools {
		set[p] = true
	}
	for p := range c.AgentCCPoolDeployKeys {
		set[p] = true
	}
	return slices.Sorted(maps.Keys(set))
}

func splitList(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if p := strings.ToLower(strings.TrimSpace(part)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseOwnerIDs parses a comma list of positive user ids. Empty is no owners.
// maxOfficerLaneCap bounds MUSTER_OFFICER_DISPATCH_LIVE and _PER_DAY: the
// lane is meant to be small.
const maxOfficerLaneCap = 100

// defaultDispatchModels is MUSTER_CHIEF_DISPATCH_MODELS when it is unset: the
// two OpenRouter models the operator chose to be offered (the earlier four
// had aged out of use), each in OpenRouter's public model list when it was
// set. Configuration, not a recommendation: the host still checks each one
// against its own opencode's list at the spawn (bad_model), and the chief's
// model fields list only those still in the catalogue.
var defaultDispatchModels = []string{"deepseek/deepseek-v4.1-flash", "openai/gpt-6-luna"}

// maxDispatchModels bounds the list: the card holds Claude, the list and the
// typed-id option, at most attention.MaxOptions (10) together.
const maxDispatchModels = 8

// parseDispatchModels reads MUSTER_CHIEF_DISPATCH_MODELS: unset or blank is
// the default list; "none" is no listed model (the card then offers Claude and
// a typed id); otherwise comma-separated OpenRouter ids, each in
// mirror.ValidSpawnModel's shape. A malformed or repeated entry, or more than
// maxDispatchModels, refuses to boot, naming it.
func parseDispatchModels(v string) ([]string, error) {
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		return slices.Clone(defaultDispatchModels), nil
	case strings.EqualFold(v, "none"):
		return []string{}, nil
	}
	var out []string
	for _, part := range strings.Split(v, ",") {
		id := strings.TrimSpace(part)
		if !mirror.ValidSpawnModel(id) {
			return nil, fmt.Errorf("invalid %s: %q is not an OpenRouter model id (<vendor>/<model>)", envChiefDispatchModels, id)
		}
		if slices.Contains(out, id) {
			return nil, fmt.Errorf("invalid %s: %q is listed twice", envChiefDispatchModels, id)
		}
		out = append(out, id)
	}
	if len(out) > maxDispatchModels {
		return nil, fmt.Errorf("invalid %s: %d models; at most %d fit on the card", envChiefDispatchModels, len(out), maxDispatchModels)
	}
	return out, nil
}

func parseOwnerIDs(v string) (map[int64]bool, error) {
	out := map[int64]bool{}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("%q is not a user id", part)
		}
		out[id] = true
	}
	return out, nil
}

// envFlag reads a boolean env switch. Anything other than an explicit
// affirmative is FALSE — an unset, empty or misspelled value must never arm
// something, and a permissive parse is how a typo turns into an armed surface.
func envFlag(getenv func(string) string, name string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// loadConfig resolves the whole configuration from getenv.
//
// ⚠ IT DOES NOT VALIDATE. Parsing and refusing are separate so a test can build
// an intentionally incomplete config and assert on the refusal text, and so a
// single malformed value reports its own name rather than the first `Fatalf`
// the wiring happens to reach. See config.validate.
func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		Port:          defaultPort,
		Database:      strings.TrimSpace(getenv(envDatabase)),
		UIPassword:    getenv(envUIPassword),
		HookToken:     getenv(envHookToken),
		ServiceToken:  getenv(envServiceToken),
		SecureCookies: secureCookies(getenv(envSecureCookies), getenv(envPublicURL)),
		AuthMode:      strings.ToLower(strings.TrimSpace(getenv(envAuthMode))),
		GoTrueURL:     strings.TrimRight(strings.TrimSpace(getenv(envGoTrueURL)), "/"),
		GoTrueSecret:  strings.TrimSpace(getenv(envGoTrueSecret)),
		PublicURL:     strings.TrimSpace(getenv(envPublicURL)),
		OIDC: oidcConfig{
			Issuer:       strings.TrimSpace(getenv(envOIDCIssuer)),
			ClientID:     strings.TrimSpace(getenv(envOIDCClientID)),
			ClientSecret: strings.TrimSpace(getenv(envOIDCClientSecret)),
			RequiredRole: strings.TrimSpace(getenv(envOIDCRequiredRole)),
			RolesClaim:   strings.TrimSpace(getenv(envOIDCRolesClaim)),
			Label:        strings.TrimSpace(getenv(envOIDCLabel)),
		},
		FaroURL:              strings.TrimSpace(getenv(envFaroURL)),
		FaroKey:              strings.TrimSpace(getenv(envFaroKey)),
		FaroTracing:          envFlag(getenv, envFaroTracing),
		FaroUpstream:         strings.TrimSpace(getenv(envFaroUpstream)),
		TagAutoDispatch:      envFlag(getenv, envTagAutoDispatch),
		PluginAutostart:      envFlag(getenv, envPluginAutostart),
		Mirror:               envFlag(getenv, envMirror),
		Plugins:              envFlag(getenv, envPlugins),
		PluginTaskNamespaces: splitList(getenv(envPluginTaskNamespaces)),
		SessionRouting:       envFlag(getenv, envSessionRouting),
		RouteRelayAllowRaw:   strings.TrimSpace(getenv(envRouteRelayAllow)),
		FlowAgentDenyWords:   splitList(getenv(envFlowAgentDenyWords)),
		STTURL:               strings.TrimRight(strings.TrimSpace(getenv(envSTTURL)), "/"),
		STTToken:             strings.TrimSpace(getenv(envSTTToken)),
		STTModel:             strings.TrimSpace(getenv(envSTTModel)),
		S3Endpoint:           strings.TrimRight(strings.TrimSpace(getenv(envS3Endpoint)), "/"),
		S3Bucket:             strings.TrimSpace(getenv(envS3Bucket)),
		S3AccessKey:          strings.TrimSpace(getenv(envS3AccessKey)),
		S3SecretKey:          strings.TrimSpace(getenv(envS3SecretKey)),
		S3Region:             strings.TrimSpace(getenv(envS3Region)),
		UploadSigningKey:     strings.TrimSpace(getenv(envUploadSigningKey)),
		UploadMaxBytes:       strings.TrimSpace(getenv(envUploadMaxBytes)),
		UploadLinkTTL:        strings.TrimSpace(getenv(envUploadLinkTTL)),
		RouterURL:            strings.TrimSpace(getenv(envRouterURL)),
		RouterToken:          strings.TrimSpace(getenv(envRouterToken)),
		RouterActor:          strings.TrimSpace(getenv(envRouterActor)),
		RouterActorHeader:    strings.TrimSpace(getenv(envRouterActorHeader)),
		RouterTokenHeader:    strings.TrimSpace(getenv(envRouterTokenHeader)),
		Standalone:           envFlag(getenv, envStandalone),
		ApprovalGateURL:      strings.TrimSpace(getenv(envApprovalGateURL)),
		ApprovalGateToken:    strings.TrimSpace(getenv(envApprovalGateToken)),
		VAPIDPublicKey:       strings.TrimSpace(getenv(envVAPIDPublicKey)),
		VAPIDPrivateKey:      strings.TrimSpace(getenv(envVAPIDPrivateKey)),
		VAPIDSubject:         strings.TrimSpace(getenv(envVAPIDSubject)),
		PushExtraHosts:       strings.TrimSpace(getenv(envPushExtraHosts)),
		NotifyLinkHosts:      strings.TrimSpace(getenv(envNotifyLinkHosts)),
		AndroidAllowPINKeys:  envFlag(getenv, envAndroidAllowPINKeys),
		AndroidPackage:       strings.TrimSpace(getenv(envAndroidPackage)),
		AndroidCertSHA256:    strings.TrimSpace(getenv(envAndroidCertSHA256)),
		AndroidSSOOrigins:    strings.TrimSpace(getenv(envAndroidSSOOrigins)),

		LegacyProvenancePrefix: strings.TrimSpace(getenv(envLegacyProvenancePrefix)),

		AgentProvisioner:  strings.ToLower(strings.TrimSpace(getenv(envAgentProvisioner))),
		AgentGateway:      strings.ToLower(strings.TrimSpace(getenv(envAgentGateway))),
		AgentGatewayModel: strings.TrimSpace(getenv(envAgentGatewayModel)),
		// ⚠ TrimSpace IS SAFE ON BOTH AND IS NOT A PARSE. A YAML block scalar in
		// the operator's ConfigMap carries a trailing newline, and `sh` reads a
		// final line without one; neither a JSON document nor a shell script
		// changes meaning when surrounding whitespace is removed. What it buys is
		// that a key holding only a newline reads as EMPTY and hits the refusal
		// below, rather than reaching an instance as a one-byte script.
		AgentRuntimeConfig:        strings.TrimSpace(getenv(envAgentRuntimeConfig)),
		AgentRuntimeInstall:       strings.TrimSpace(getenv(envAgentRuntimeInstall)),
		AgentImageRepo:            strings.TrimSpace(getenv(envAgentImageRepo)),
		AgentImageTag:             strings.TrimSpace(getenv(envAgentImageTag)),
		AgentAPIURL:               strings.TrimSpace(getenv(envAgentAPIURL)),
		AgentModel:                strings.TrimSpace(getenv(envAgentModel)),
		AgentOpenRouterKey:        strings.TrimSpace(getenv(envAgentOpenRouterKey)),
		AgentNamespaceShared:      envFlag(getenv, envAgentNSShared),
		AgentNamespace:            strings.TrimSpace(getenv(envAgentNamespace)),
		AgentNamespacePrefix:      strings.TrimSpace(getenv(envAgentNSPrefix)),
		AgentNamespaceClusterRole: strings.TrimSpace(getenv(envAgentNSClusterRole)),
		AgentWorkspacePersist:     envFlag(getenv, envAgentWorkspaceKeep),
		AgentStorageClass:         strings.TrimSpace(getenv(envAgentStorageClass)),
		AgentEndpointTemplate:     strings.TrimSpace(getenv(envAgentEndpointTmpl)),
		AgentCairnURL:             strings.TrimSpace(getenv(envAgentCairnURL)),
		AgentCairnToken:           strings.TrimSpace(getenv(envAgentCairnToken)),
		AgentKinds:                splitList(getenv(envAgentKinds)),
		AgentCCImage:              strings.TrimSpace(getenv(envAgentCCImage)),
		AgentCCAccountNames:       splitList(getenv(envAgentCCAccounts)),
		AgentCCStorage:            strings.TrimSpace(getenv(envAgentCCStorage)),
		AgentCCEphemeral:          strings.TrimSpace(getenv(envAgentCCEphemeral)),
		AgentCCBypassPools:        splitList(getenv(envAgentCCBypassPools)),
		AgentNetpolFromNS:         strings.TrimSpace(getenv(envAgentNetpolFromNS)),
		AgentNetpolFromLabels:     strings.TrimSpace(getenv(envAgentNetpolFromLabels)),
	}
	c.AgentCCPoolDeployKeys, c.AgentCCPoolDeployKeysErr = parsePoolDeployKeys(getenv(envAgentCCPoolDeployKeys))
	c.AgentCCBypassTasks = envFlag(getenv, envAgentCCBypassTasks)
	c.AgentCCEgressLockedPools = splitList(getenv(envAgentCCEgressLockedPools))
	if len(c.AgentCCAccountNames) > 0 {
		c.AgentCCTokens = make(map[string]string, len(c.AgentCCAccountNames))
		for _, name := range c.AgentCCAccountNames {
			c.AgentCCTokens[name] = strings.TrimSpace(getenv(envAgentCCTokenPrefix + ccpool.EnvSuffix(name)))
		}
	}
	if c.RouterActor == "" {
		c.RouterActor = defaultRouterActor
	}
	if c.AgentProvisioner == "" {
		c.AgentProvisioner = provisionerNone
	}
	if c.AgentGateway == "" {
		c.AgentGateway = gatewayNone
	}
	// 🔴 RESOLVED ONCE, HERE, AND HANDED TO BOTH SIDES OF THE NAMESPACE PAIR.
	// This field is the ONLY source for two consumers that must not disagree:
	// k8sDriverConfig gives it to the driver as k8s.Config.NamespacePrefix
	// (where the instance goes), and newApp gives it to
	// api.Extensions.AgentNamespacePrefix (what the row records). One field, two
	// readers — so a `config` built anywhere, including every struct-literal test
	// fixture in this package, feeds them the same value and cannot configure one
	// without the other.
	//
	// The defect this closes was measured live on a deployment that sets
	// MUSTER_AGENT_NAMESPACE_PREFIX=muster-agent-: the row-writing path used
	// agents.NamespacePrefix ("devpod-") instead of this field, so a freshly
	// provisioned agent's row said `devpod-<name>` while the driver had created
	// `muster-agent-<name>` — a card pointing at an empty namespace, which reads
	// as "never provisioned".
	//
	// ⚠ agents.ResolveNamespacePrefix IS THE DEFAULTING SITE, NOT AN `== ""`
	// BRANCH HERE. api.Extensions.AgentNamespace defaults too (its fixtures do not
	// set the field), and two defaulting expressions is how one of them comes to
	// hold a different literal.
	c.AgentNamespacePrefix = agents.ResolveNamespacePrefix(c.AgentNamespacePrefix)

	if v := strings.TrimSpace(getenv(envAgentCCCooldown)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute || d > 7*24*time.Hour {
			return config{}, fmt.Errorf("invalid %s %q: want a Go duration between 1m and 168h (unset means %s)",
				envAgentCCCooldown, v, ccpool.DefaultCooldown)
		}
		c.AgentCCCooldown = d
	}
	switch v := strings.ToLower(strings.TrimSpace(getenv(envAgentCCFailover))); v {
	case "", "on", "1", "true":
	case "off", "0", "false":
		c.AgentCCFailoverOff = true
	default:
		return config{}, fmt.Errorf("invalid %s %q: want on (the default) or off", envAgentCCFailover, v)
	}
	cidrs, err := parseOfficerEgressCIDRs(getenv(envOfficerEgressCIDRs))
	if err != nil {
		return config{}, err
	}
	c.OfficerEgressCIDRs = cidrs
	switch v := strings.TrimSpace(getenv(envOfficerEgressDNS)); v {
	case "":
	case officerEgressDNSUnfiltered:
		c.OfficerEgressDNS = true
	default:
		return config{}, fmt.Errorf("invalid %s %q: want %s, or unset (officer instances get no cluster DNS)",
			envOfficerEgressDNS, v, officerEgressDNSUnfiltered)
	}
	if v := strings.TrimSpace(getenv(envAgentKubeQPS)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxAgentKubeQPS {
			return config{}, fmt.Errorf("invalid %s %q: want an integer 1-%d, requests per second to the "+
				"Kubernetes API (unset means %d; the burst is twice it)", envAgentKubeQPS, v, maxAgentKubeQPS, defaultAgentKubeQPS)
		}
		c.AgentKubeQPS = n
	}
	if v := strings.TrimSpace(getenv(envAgentCCMaxJobs)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 64 {
			return config{}, fmt.Errorf("invalid %s %q: want an integer 1-64 (unset means no per-account cap)",
				envAgentCCMaxJobs, v)
		}
		c.AgentCCMaxJobs = n
	}

	if v := strings.TrimSpace(getenv(envPort)); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return config{}, fmt.Errorf("invalid %s %q: must be an integer 1-65535", envPort, v)
		}
		c.Port = p
	}
	if v := strings.TrimSpace(getenv(envMetricsPort)); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return config{}, fmt.Errorf("invalid %s %q: must be an integer 1-65535, or unset to serve no /metrics", envMetricsPort, v)
		}
		c.MetricsPort = p
	}

	// 🔴 PARSED HERE, AND REFUSED HERE, FOR THE REASON EVERY OTHER AGENT-SPEC
	// VARIABLE IS REFUSED AT BOOT: agentspec.Build refuses a bad port too, and it
	// is called from inside a dispatch goroutine whose only output is a log line
	// — by which point internal/api's createAndDispatchAgent has already answered
	// the operator's POST with 200. A typo in this variable has to stop the
	// process, not one dispatch.
	//
	// ⚠ 1-65535 RATHER THAN >=0, so a written `0` is refused instead of silently
	// meaning "the default". Zero is the UNSET sentinel on config.AgentGatewayPort
	// — agentspec resolves it to its own measured constant — and an operator who
	// typed 0 did not mean that.
	//
	// The range is restated rather than shared with MUSTER_PORT's check above
	// because the two answer different questions (a listen port this process binds
	// versus a port inside somebody else's image) and would not move together; the
	// one rule that IS shared is agentspec.buildPorts', which refuses the same
	// range on the field this feeds.
	if v := strings.TrimSpace(getenv(envAgentGatewayPort)); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return config{}, fmt.Errorf("invalid %s %q: must be an integer 1-65535, or unset for "+
				"agentspec.DefaultGatewayPort (the port measured against the agent runtime image)",
				envAgentGatewayPort, v)
		}
		c.AgentGatewayPort = p
	}

	origins, err := plugins.ParseOrigins(getenv(envPluginOrigins))
	if err != nil {
		return config{}, fmt.Errorf("invalid %s %w: want comma-separated https://<host> or https://*.<zone>", envPluginOrigins, err)
	}
	// muster's own public host under a plugin origin would refuse muster itself.
	if u, perr := url.Parse(c.PublicURL); perr == nil && u.Host != "" && plugins.AnyMatchesHost(origins, u.Host) {
		return config{}, fmt.Errorf("invalid %s: it covers %s's host %q, so muster would refuse its own pages (421)",
			envPluginOrigins, envPublicURL, u.Host)
	}
	// 🔴 Unprefixed cookie names beside a same-site plugin origin: that origin
	// can toss cookies onto muster's host. See sameSitePluginOrigin.
	if !c.authConfig().HostPrefixedCookies() {
		if p, ok := sameSitePluginOrigin(origins, c.PublicURL); ok {
			// The remedy differs by mode: gotrue cookies are always Secure, so
			// only the URL matters there.
			needs := "an https " + envPublicURL
			if api.AuthMode(c.AuthMode) != api.AuthModeGoTrue {
				needs += " with " + envSecureCookies + " on or unset"
			}
			return config{}, fmt.Errorf("invalid %s: %s shares %s's registrable domain, and this deployment's cookies "+
				"are not __Host- prefixed, so a page there could set cookies muster would read. Prefixed names "+
				"need %s; or move the plugin to another registrable domain",
				envPluginOrigins, p, envPublicURL, needs)
		}
	}
	c.PluginOrigins = origins

	if c.ClientAddr, err = clientaddr.New(clientaddr.Config{
		TrustedProxies: getenv(envTrustedProxies), Header: getenv(envClientIPHeader),
		TrustedVar: envTrustedProxies, HeaderVar: envClientIPHeader,
	}); err != nil {
		return config{}, fmt.Errorf("invalid client address settings: %w", err)
	}
	switch v := strings.TrimSpace(getenv(envDirectClients)); v {
	case "", "0":
	case "1":
		c.DirectClients = true
	default:
		return config{}, fmt.Errorf("invalid %s %q: want 1 (clients connect straight to muster) or unset", envDirectClients, v)
	}

	w, err := stepup.ParseWindow(getenv(envStepUpWindow))
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %w", envStepUpWindow, err)
	}
	c.StepUpWindow = w
	ma, err := stepup.ParseMaxAge(getenv(envStepUpMaxAge), w)
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %w", envStepUpMaxAge, err)
	}
	c.StepUpMaxAge = ma
	hb, err := ui.ParseLiveHeartbeat(strings.TrimSpace(getenv(envLiveHeartbeat)))
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %w", envLiveHeartbeat, err)
	}
	c.LiveHeartbeat = hb
	if v := strings.TrimSpace(getenv(envTaskReapAfter)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return config{}, fmt.Errorf("invalid %s %q: %w (want a Go duration, e.g. 168h)", envTaskReapAfter, v, err)
		}
		if d <= 0 {
			return config{}, fmt.Errorf("invalid %s %q: must be positive", envTaskReapAfter, v)
		}
		c.TaskReapAfter = d
	}
	d, err := parseAgentReapStoppedAfter(getenv(envAgentReapStoppedAfter))
	if err != nil {
		return config{}, err
	}
	c.AgentReapStoppedAfter = d
	if c.AgentSleep, err = api.ParseAgentSleepAfter(getenv(envAgentSleepAfter)); err != nil {
		return config{}, fmt.Errorf("invalid %s: %w", envAgentSleepAfter, err)
	}
	if c.Officers, err = officers.Parse(getenv(envOfficers), getenv, c.AgentNamespacePrefix); err != nil {
		return config{}, err
	}
	if c.Lander, err = parseLander(getenv); err != nil {
		return config{}, err
	}
	// read_at "release": the tag of the release this binary IS, from its own
	// build version — the one source, never configured by hand.
	c.Officers = officers.StampReleaseTag(c.Officers, api.BuildVersion)
	// Set at all — `[]` included — turns the officer runtime's built-in store
	// on (its admin API and Attention sweep) even with no officer declared.
	c.OfficersSet = strings.TrimSpace(getenv(envOfficers)) != ""
	c.OfficerImagePullSecret = strings.TrimSpace(getenv(envOfficerImagePullSecret))
	c.OfficerImageRegistries = strings.TrimSpace(getenv(officers.ImageRegistriesEnv)) != ""
	if c.OfficerAutoRestart, err = parseOfficerAutoRestart(getenv); err != nil {
		return config{}, err
	}
	c.SendQueueIdle = sendqueue.DefaultIdleFor
	if v := strings.TrimSpace(getenv(envSendQueueIdle)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < sendqueue.MinIdleFor || d > sendqueue.MaxIdleFor {
			return config{}, fmt.Errorf("invalid %s %q: want a Go duration between %s and %s (e.g. 30s)",
				envSendQueueIdle, v, sendqueue.MinIdleFor, sendqueue.MaxIdleFor)
		}
		c.SendQueueIdle = d
	}
	c.FocusInterval = focus.DefaultInterval
	if v := strings.TrimSpace(getenv(envFocusInterval)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || (d != 0 && (d < time.Minute || d > 24*time.Hour)) {
			return config{}, fmt.Errorf("invalid %s %q: want 0 (off) or a Go duration between 1m and 24h (e.g. 15m)", envFocusInterval, v)
		}
		c.FocusInterval = d
	}
	c.AgentsIdleAfterRaw = strings.TrimSpace(getenv(envAgentsIdleAfter))
	idleAfter, err := ui.ParseIdleSectionAfter(c.AgentsIdleAfterRaw)
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %v", envAgentsIdleAfter, err)
	}
	c.AgentsIdleAfter = idleAfter
	def := agentoutcome.DefaultThresholds()
	for _, v := range []struct {
		name string
		dst  *time.Duration
		def  time.Duration
	}{
		{envAgentStuckNoReply, &c.AgentStuck.NoReply, def.NoReply},
		{envAgentStuckSilent, &c.AgentStuck.Silent, def.Silent},
		{envAgentWatchdogInterval, &c.AgentWatchdogInterval, agentoutcome.DefaultInterval},
	} {
		d, err := agentoutcome.ParseThreshold(getenv(v.name), v.def)
		if err != nil {
			return config{}, fmt.Errorf("invalid %s: %v", v.name, err)
		}
		*v.dst = d
	}
	c.FocusRetention = focus.DefaultRetention
	if v := strings.TrimSpace(getenv(envFocusRetention)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Hour || d > 90*24*time.Hour {
			return config{}, fmt.Errorf("invalid %s %q: want a Go duration between 1h and 2160h (e.g. 168h)", envFocusRetention, v)
		}
		c.FocusRetention = d
	}
	switch v := strings.ToLower(strings.TrimSpace(getenv(envSuggest))); v {
	case "":
	case "on", "1", "true":
		c.SuggestOn = true
	case "off", "0", "false":
		c.SuggestOff = true
	default:
		return config{}, fmt.Errorf("invalid %s %q: want off (the kill switch) or on", envSuggest, v)
	}
	switch v := strings.ToLower(strings.TrimSpace(getenv(envAskHeadlines))); v {
	case "", "on", "1", "true":
	case "off", "0", "false":
		c.AskHeadlinesOff = true
	default:
		return config{}, fmt.Errorf("invalid %s %q: want off or on", envAskHeadlines, v)
	}
	switch v := strings.ToLower(strings.TrimSpace(getenv(envCharterSummary))); v {
	case "", "on", "1", "true":
	case "off", "0", "false":
		c.CharterSummaryOff = true
	default:
		return config{}, fmt.Errorf("invalid %s %q: want off or on", envCharterSummary, v)
	}
	usagePing, err := usageping.Decide(envUsagePing, getenv(envUsagePing), getenv(usageping.DoNotTrackEnv))
	if err != nil {
		return config{}, fmt.Errorf("invalid %w: want off or on", err)
	}
	c.UsagePing = usagePing
	c.UsagePingURL = strings.TrimSpace(getenv(envUsagePingURL))
	if c.UsagePingURL != "" {
		if u, perr := url.Parse(c.UsagePingURL); perr != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return config{}, fmt.Errorf("invalid %s: want an http(s) URL", envUsagePingURL)
		}
	}
	c.UsagePingDeploy = usageping.Deploy(getenv, getenv(envUsagePingDeploy) == usageping.DeployCompose)
	updateCheck, err := usageping.Decide(envUpdateCheck, getenv(envUpdateCheck), getenv(usageping.DoNotTrackEnv))
	if err != nil {
		return config{}, fmt.Errorf("invalid %w: want off or on", err)
	}
	c.UpdateCheck = updateCheck
	c.UpdateCheckURL = strings.TrimSpace(getenv(envUpdateCheckURL))
	if c.UpdateCheckURL != "" {
		if u, perr := url.Parse(c.UpdateCheckURL); perr != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return config{}, fmt.Errorf("invalid %s: want an http(s) URL", envUpdateCheckURL)
		}
	}
	if c.ErrorReportURL, c.ErrorReportToken, err = errorReportConfig(getenv); err != nil {
		return config{}, err
	}
	c.FocusModel = strings.TrimSpace(getenv(envFocusModel))
	if c.FocusModel == "" {
		c.FocusModel = focus.DefaultModel
	}
	c.SuggestModel = strings.TrimSpace(getenv(envSuggestModel))
	if c.SuggestModel == "" {
		c.SuggestModel = suggest.DefaultModel
	}
	c.AskHeadlineModel = strings.TrimSpace(getenv(envAskHeadlineModel))
	if c.AskHeadlineModel == "" {
		c.AskHeadlineModel = suggest.DefaultHeadlineModel
	}
	// 🔴 A ROUTE MUST OUTLAST ITS OWN PASTE. A routed message is pasted only
	// once the window has been idle for MUSTER_SEND_QUEUE_IDLE, so a deadline
	// no longer than that wait times the route out before its message can
	// reach the session — every route would go back to the chief unread.
	// Checked only with routing on: with it off neither value is about routes,
	// and a long idle wait alone is a valid setting. Against RouteTimeout, the
	// shortest deadline (api.PRRouteTimeout and api.ConversationRouteTimeout
	// are longer; TestRouteTimeoutIsTheShortestDeadline pins that).
	if c.SessionRouting && api.RouteTimeout <= c.SendQueueIdle {
		return config{}, fmt.Errorf("invalid %s %s: with %s=1 it must be shorter than a route's deadline (%s), or every route would time out before its message is even pasted",
			envSendQueueIdle, c.SendQueueIdle, envSessionRouting, api.RouteTimeout)
	}
	c.PRMailSendersRaw = strings.TrimSpace(getenv(envPRMailSenders))
	prSenders, err := plugins.ParsePRMailSenders(c.PRMailSendersRaw)
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %v (want <owner>/<handle>, comma-separated)", envPRMailSenders, err)
	}
	c.PRMailSenders = prSenders
	frSenders, err := plugins.ParseSenderList(strings.TrimSpace(getenv(envFleetReportSenders)))
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %v (want <owner>/<handle>, comma-separated)", envFleetReportSenders, err)
	}
	frPaths, err := plugins.ParseFleetReportPaths(strings.TrimSpace(getenv(envFleetReportPaths)))
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %v (want absolute directory prefixes, comma-separated)", envFleetReportPaths, err)
	}
	// 🔴 FAIL CLOSED: requests on with no prefix would describe nothing — or,
	// to a later reader "fixing" that, everything. Refuse instead.
	if len(frSenders) > 0 && len(frPaths) == 0 {
		return config{}, fmt.Errorf("invalid %s: it is set but %s is not, so muster does not know which sessions a reply may "+
			"describe", envFleetReportSenders, envFleetReportPaths)
	}
	c.FleetReportSenders, c.FleetReportPaths = frSenders, frPaths
	if c.RouteRelayAllowRaw != "" {
		l, err := plugins.ParseRelayAllowlist(c.RouteRelayAllowRaw)
		if err != nil {
			return config{}, fmt.Errorf("invalid %s: %v (want <user id>:<plugin>:<ASCII address, *@domain, owner/handle or owner/*>, comma-separated)", envRouteRelayAllow, err)
		}
		c.RouteRelayAllow = l
	}
	c.MailResumeOff = envFlag(getenv, envMailResumeOff)
	c.MailResumeAllowRaw = strings.TrimSpace(getenv(envMailResumeAllow))
	if c.MailResumeAllowRaw != "" {
		l, err := plugins.ParseRelayAllowlist(c.MailResumeAllowRaw)
		if err != nil {
			return config{}, fmt.Errorf("invalid %s: %v (want <user id>:<plugin>:<ASCII address, *@domain, owner/handle or owner/*>, comma-separated)", envMailResumeAllow, err)
		}
		c.MailResumeAllow = l
	}
	c.TaskRouting = envFlag(getenv, envTaskRouting)
	c.ChiefDispatchOwnersRaw = strings.TrimSpace(getenv(envChiefDispatchOwners))
	owners, err := parseOwnerIDs(c.ChiefDispatchOwnersRaw)
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %v (want user ids, comma-separated)", envChiefDispatchOwners, err)
	}
	c.ChiefDispatchOwners = owners
	for _, lc := range []struct {
		env string
		to  *int
		def int
	}{{envOfficerDispatchLive, &c.OfficerDispatchLive, plugins.DefaultOfficerLaneLive},
		{envOfficerDispatchPerDay, &c.OfficerDispatchPerDay, plugins.DefaultOfficerLanePerDay}} {
		if v := strings.TrimSpace(getenv(lc.env)); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > maxOfficerLaneCap {
				return config{}, fmt.Errorf("invalid %s %q: want an integer 1-%d (unset means %d)", lc.env, v, maxOfficerLaneCap, lc.def)
			}
			*lc.to = n
		}
	}
	if c.TeamsOnServerPool, err = parseOwnerIDs(strings.TrimSpace(getenv(envTeamsOnServerPool))); err != nil {
		return config{}, fmt.Errorf("invalid %s: %v (want team ids, comma-separated)", envTeamsOnServerPool, err)
	}
	if c.TeamsOnGitHubApp, err = parseOwnerIDs(strings.TrimSpace(getenv(envTeamsOnGitHubApp))); err != nil {
		return config{}, fmt.Errorf("invalid %s: %v (want team ids, comma-separated)", envTeamsOnGitHubApp, err)
	}
	if c.ChiefDispatchModels, err = parseDispatchModels(getenv(envChiefDispatchModels)); err != nil {
		return config{}, err
	}
	c.ChiefNudges = envFlag(getenv, envChiefNudges)
	c.SessionState = envFlag(getenv, envSessionState)
	c.ManagedSessions = envFlag(getenv, envManagedSessions)
	c.FleetDigest = envFlag(getenv, envFleetDigest)
	c.FleetCairn = envFlag(getenv, envFleetCairn)
	c.MorningReport = envFlag(getenv, envMorningReport)
	c.MorningReportPush = envFlag(getenv, envMorningReportPush)
	if c.MorningReportAt, err = parseMorningReportTZ(getenv(envMorningReportTZ)); err != nil {
		return config{}, err
	}
	c.DialDenyPrivate = envFlag(getenv, envDialDenyPrivate)
	if c.InternalHTTP, err = connectors.ParseInternalHTTP(getenv(envInternalHTTPConnectors), getenv); err != nil {
		return config{}, fmt.Errorf("invalid %s: %v", envInternalHTTPConnectors, err)
	}
	c.Pages = envFlag(getenv, envPages)
	if v := strings.TrimSpace(getenv(envPagesUploadBytes)); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1<<20 || n > 100<<30 {
			return config{}, fmt.Errorf("invalid %s %q: want a byte count from %d (1 MiB) to %d (100 GiB)", envPagesUploadBytes, v, 1<<20, int64(100<<30))
		}
		c.PagesUploadBytes = n
	}
	for _, b := range []struct {
		env      string
		dst      *int64
		min, max int64
		what     string
	}{
		{envPagesAssetMaxBytes, &c.PagesAssetMaxBytes, 1 << 20, pages.MaxAssetBytesCeiling, "1 MiB to 4 GiB"},
		{envPagesAssetsMaxBytes, &c.PagesAssetsMaxBytes, 1 << 20, 100 << 30, "1 MiB to 100 GiB"},
	} {
		if v := strings.TrimSpace(getenv(b.env)); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < b.min || n > b.max {
				return config{}, fmt.Errorf("invalid %s %q: want a byte count from %d to %d (%s)", b.env, v, b.min, b.max, b.what)
			}
			*b.dst = n
		}
	}
	if v := strings.TrimSpace(getenv(envPagesAssetsMaxCount)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 10000 {
			return config{}, fmt.Errorf("invalid %s %q: want a whole number from 1 to 10000", envPagesAssetsMaxCount, v)
		}
		c.PagesAssetsMaxCount = n
	}
	if v := strings.TrimSpace(getenv(envPagesPublicListen)); v != "" {
		_, port, err := net.SplitHostPort(v)
		p, perr := strconv.Atoi(port)
		if err != nil || perr != nil || p < 1 || p > 65535 {
			return config{}, fmt.Errorf("invalid %s %q: want [host]:port with a numeric port 1-65535, e.g. :8108", envPagesPublicListen, v)
		}
		c.PagesPublicListen, c.PagesPublicPort = v, p
	}
	c.PagesPublicURL = strings.TrimRight(strings.TrimSpace(getenv(envPagesPublicURL)), "/")
	if c.AskLog, err = parseAskLog(getenv); err != nil {
		return config{}, err
	}
	if c.CCUsage, err = parseCCUsage(getenv); err != nil {
		return config{}, err
	}
	if c.ChiefPrimaryRolloverTokens, err = parseChiefPrimaryRollover(getenv); err != nil {
		return config{}, err
	}
	c.ChiefNudgeIdle = chiefnudge.DefaultIdle
	if v := strings.TrimSpace(getenv(envChiefNudgeIdle)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < chiefnudge.MinIdle || d > chiefnudge.MaxIdle {
			return config{}, fmt.Errorf("invalid %s %q: want a duration from %s to %s", envChiefNudgeIdle, v, chiefnudge.MinIdle, chiefnudge.MaxIdle)
		}
		c.ChiefNudgeIdle = d
	}
	c.ChiefNudgeHourlyCap = chiefnudge.DefaultHourlyCap
	if v := strings.TrimSpace(getenv(envChiefNudgeHourlyCap)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			return config{}, fmt.Errorf("invalid %s %q: want a whole number from 1 to 1000", envChiefNudgeHourlyCap, v)
		}
		c.ChiefNudgeHourlyCap = n
	}
	liveOwners, err := parseOwnerIDs(strings.TrimSpace(getenv(envChiefNudgeLiveOwners)))
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %v (want user ids, comma-separated)", envChiefNudgeLiveOwners, err)
	}
	c.ChiefNudgeLiveOwners = liveOwners
	needsYouOwners, err := parseOwnerIDs(strings.TrimSpace(getenv(envChiefNudgeNeedsYouLiveOwners)))
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %v (want user ids, comma-separated)", envChiefNudgeNeedsYouLiveOwners, err)
	}
	c.ChiefNudgeNeedsYouLiveOwners = needsYouOwners
	chiefChatOwners, err := parseOwnerIDs(strings.TrimSpace(getenv(envChiefNudgeChiefChatQuotesLiveOwners)))
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %v (want user ids, comma-separated)", envChiefNudgeChiefChatQuotesLiveOwners, err)
	}
	c.ChiefNudgeChiefChatQuotesLiveOwners = chiefChatOwners
	c.ChiefNudgeAskThreshold = chiefnudge.DefaultAskThreshold
	if v := strings.TrimSpace(getenv(envChiefNudgeAskThreshold)); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f <= 0 || f > 2 {
			return config{}, fmt.Errorf("invalid %s %q: want a number above 0 and at most 2 (the sum of two probabilities)", envChiefNudgeAskThreshold, v)
		}
		c.ChiefNudgeAskThreshold = f
	}
	c.ChiefSessionRuntimes, c.ChiefSessionRuntimeGatewayIgnored = withoutRetiredSessionRuntime(splitList(getenv(envChiefSessionRuntimes)))

	icons, err := parseHostIcons(getenv(envHostIcons))
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %v (want <host>=<icon>, comma-separated)", envHostIcons, err)
	}
	if c.HostPrefs, err = (ui.HostPreferences{Icons: icons}).Normalized(); err != nil {
		return config{}, fmt.Errorf("invalid %s: %v", envHostIcons, err)
	}

	if err := c.loadGitHubApp(getenv); err != nil {
		return config{}, err
	}
	// 🔴 A TEAM LIST WITH NO APP REFUSES TO BOOT: it would promise the listed
	// teams' managers repositories nothing could serve.
	if len(c.TeamsOnGitHubApp) > 0 && c.GitHubAppID == 0 {
		return config{}, fmt.Errorf("%s is set but %s is not: the list lends the deployment's GitHub App to "+
			"each team, and there is no App. Configure the App, or unset %s", envTeamsOnGitHubApp, envGitHubAppID, envTeamsOnGitHubApp)
	}
	if v := strings.TrimSpace(getenv(envCheckoutWaitTimeout)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Hour || d > 30*24*time.Hour {
			return config{}, fmt.Errorf("invalid %s %q: a Go duration from 1h to 720h (unset means %s)",
				envCheckoutWaitTimeout, v, agents.DefaultCheckoutWaitTimeout)
		}
		c.CheckoutWaitTimeout = d
	}

	if v := strings.TrimSpace(getenv(envConnectorEncKey)); v != "" {
		key, err := decodeEncryptionKey(v)
		if err != nil {
			return config{}, fmt.Errorf("invalid %s: %w", envConnectorEncKey, err)
		}
		c.ConnectorEncKey = key
	}
	if v := strings.TrimSpace(getenv(envConnectPort)); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return config{}, fmt.Errorf("invalid %s %q: must be an integer 1-65535", envConnectPort, v)
		}
		c.ConnectPort = p
	}
	c.AgentConnectURL = strings.TrimRight(strings.TrimSpace(getenv(envAgentConnectURL)), "/")
	if v := strings.TrimSpace(getenv(envBrowserPort)); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return config{}, fmt.Errorf("invalid %s %q: must be an integer 1-65535", envBrowserPort, v)
		}
		c.BrowserPort = p
	}
	if c.AuthMode == "" {
		c.AuthMode = string(api.AuthModePassword)
	}
	if err := c.applyTestLLMUpstream(getenv); err != nil {
		return config{}, err
	}
	if err := c.applyChiefLLM(getenv); err != nil {
		return config{}, err
	}
	if err := c.applyChiefSessions(getenv); err != nil {
		return config{}, err
	}
	if err := c.applyCodexContainers(getenv); err != nil {
		return config{}, err
	}
	if err := c.applyPreviewChat(getenv); err != nil {
		return config{}, err
	}
	// Last: it refuses agent-plane variables set beside it, so every one of
	// them must already be read.
	if err := c.applyComposeChief(getenv); err != nil {
		return config{}, err
	}
	// Push's contact address, when the keypair is set and the subject is not
	// (defaultVAPIDSubject).
	if c.VAPIDSubject == "" && c.VAPIDPublicKey != "" && c.VAPIDPrivateKey != "" {
		c.VAPIDSubject = defaultVAPIDSubject(c.PublicURL)
	}

	return c, nil
}

// fallbackVAPIDSubject is the push contact of a server with no https URL.
const fallbackVAPIDSubject = "mailto:muster@localhost"

// defaultVAPIDSubject is MUSTER_VAPID_SUBJECT when the keypair is set and it
// is not: MUSTER_PUBLIC_URL's origin when that is https, else
// fallbackVAPIDSubject.
//
// 🔴 NEVER AN http:// URL. A push service refuses a subject that is not
// mailto: or https (push.validSubject refuses it at boot), and copying an
// http MUSTER_PUBLIC_URL into the subject is exactly how a local install
// restart-looped (an earlier INSTALL.md did it). The subject is only a contact
// for the push service's operator; a mailto: with no real mailbox behind it
// sends push the same.
func defaultVAPIDSubject(publicURL string) string {
	u, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fallbackVAPIDSubject
	}
	return "https://" + u.Host
}

// gotrueIssuer and gotrueAudience are what muster's GoTrue stamps on its
// tokens (GOTRUE_JWT_ISSUER / GOTRUE_JWT_AUD in its deployment). Verify
// refuses any other value.
const (
	gotrueIssuer   = "muster-auth"
	gotrueAudience = "authenticated"
)

// minGoTrueSecretLen is the shortest shared secret muster will verify tokens
// with. GoTrue's own guidance is at least 32 characters; a shorter value is a
// placeholder, and a guessable HS256 secret is a forgeable session for anyone.
const minGoTrueSecretLen = 32

// goTrueConfigured reports whether muster's GoTrue is wired at all.
// pluginsEnabled is THE predicate for "the plugin interface is on": the flag AND
// a database (its tokens and messages are rows; buildApp connects one exactly
// when Database is set, or refuses to boot). It decides two things that must
// agree — whether the plugin store (and with it task_create_gated) is wired, and
// whether the chief's prose describes plugins (agentSpecConfig) — so both read it
// here rather than spelling it twice.
func (c config) pluginsEnabled() bool { return c.Plugins && c.Database != "" }

// sessionRoutingEnabled is session routing's ONE predicate (MUSTER_SESSION_ROUTING=1
// with a database), with or without plugins: buildApp wires the routes store
// on it, and the chief's spec carries the request-routing section on it.
func (c config) sessionRoutingEnabled() bool { return c.SessionRouting && c.Database != "" }

// clientAddrPolicy is the client-address policy every listener's Handler
// resolves with: MUSTER_TRUSTED_PROXIES + MUSTER_CLIENT_IP_HEADER, believed —
// when this server has a browser listener — only on the listeners that mark
// themselves clientaddr.PublicListener (the browser listener and the public
// pages one). A trusted range is often a proxy's whole pod CIDR, and every other
// pod in it can reach the main and connect ports: there the TCP peer is the
// client, header or not. With no browser listener the one listener believes
// it, as before. The ONE place the rule is decided; nothing reads
// c.ClientAddr for a request but through this.
func (c config) clientAddrPolicy() *clientaddr.Policy {
	if c.BrowserPort != 0 {
		return c.ClientAddr.OnlyOnPublicListeners()
	}
	return c.ClientAddr
}

func (c config) goTrueConfigured() bool { return c.GoTrueURL != "" && c.GoTrueSecret != "" }

// validateAuthMode refuses an auth configuration that would boot unsafe.
//
// 🔴 gotrue MODE REFUSES TO BOOT UNLESS EVERY ONE OF THESE HOLDS, and each is
// a real failure rather than tidiness:
//
//   - MUSTER_GOTRUE_URL and MUSTER_GOTRUE_JWT_SECRET (≥32 characters): without
//     them no session can be minted or verified.
//   - (MUSTER_HOOK_TOKEN is required too, as in every mode: validateListeners.)
//   - MUSTER_BROWSER_PORT, distinct from the main and connect ports: the only
//     listener a browser session is served on.
//
// The GoTrue pair is validated in password mode too whenever either half is
// set, because there it arms the admin claim.
func (c config) validateAuthMode() error {
	switch api.AuthMode(c.AuthMode) {
	// "" is a config built without loadConfig (every struct-literal fixture):
	// the default, password.
	case "", api.AuthModePassword, api.AuthModeGoTrue:
	default:
		return fmt.Errorf("%s=%q is not a mode this server has: use %q (the default) or %q",
			envAuthMode, c.AuthMode, api.AuthModePassword, api.AuthModeGoTrue)
	}
	if (c.GoTrueURL == "") != (c.GoTrueSecret == "") {
		return fmt.Errorf("%s and %s are a pair and only one is set (%s=%s, %s=%s). Set both or neither",
			envGoTrueURL, envGoTrueSecret, envGoTrueURL, presence(c.GoTrueURL), envGoTrueSecret, presence(c.GoTrueSecret))
	}
	if c.GoTrueURL != "" {
		u, err := url.Parse(c.GoTrueURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%s=%q is not an http(s) URL", envGoTrueURL, c.GoTrueURL)
		}
		if len(c.GoTrueSecret) < minGoTrueSecretLen {
			return fmt.Errorf("%s is shorter than %d characters: it signs every session, so a short "+
				"value is a forgeable login. Use GoTrue's GOTRUE_JWT_SECRET", envGoTrueSecret, minGoTrueSecretLen)
		}
	}
	if c.BrowserPort != 0 && (c.BrowserPort == c.Port || c.BrowserPort == c.ConnectPort) {
		return fmt.Errorf("%s=%d collides with another listener's port", envBrowserPort, c.BrowserPort)
	}
	if api.AuthMode(c.AuthMode) != api.AuthModeGoTrue {
		return c.validateClientTopology()
	}
	if !c.goTrueConfigured() {
		return fmt.Errorf("%s=gotrue needs %s and %s: without them no session can be minted or verified",
			envAuthMode, envGoTrueURL, envGoTrueSecret)
	}
	if c.BrowserPort == 0 {
		return fmt.Errorf("%s=gotrue needs %s: browser sessions are served only on that listener, and the "+
			"main port serves machine tokens only. Route the public edge to it", envAuthMode, envBrowserPort)
	}
	return c.validateClientTopology()
}

// directClientsWarning is the boot warning for MUSTER_DIRECT_CLIENTS=1 with
// an https MUSTER_PUBLIC_URL on a network host, or "" for any other shape.
//
// 🔴 A DECLARATION THAT CAN BE WRONG IN A WAY NOTHING ELSE SHOWS. muster serves
// no TLS, so an https public address means something in front of it terminates
// TLS. If that is a proxy (a TLS-terminating TCP proxy, `tailscale serve`, a
// load balancer that does not keep the source address), every client has its
// address and every per-address limit, muster's and GoTrue's, is one bucket
// any client can empty for everyone, while the declaration says there is no
// proxy. Warned, not refused: a terminator that keeps the client's address is
// legitimate. Decided from the configuration alone, so it is the same on
// every boot.
func (c config) directClientsWarning() string {
	if !c.DirectClients || c.ClientAddr.Header() != "" || !httpsPublicHost(c.PublicURL) {
		return ""
	}
	return fmt.Sprintf("WARNING — client address: %s=1 is set but %s is https, and muster serves no TLS itself, so "+
		"something in front of it terminates TLS. If that is a proxy, every client has its address, so every "+
		"per-address limit (sign-in failures, GoTrue's own limits) is ONE bucket any client can empty for everyone. "+
		"Declare the proxy in %s and %s and unset %s; if your TLS terminator keeps the client's address, this does "+
		"not apply", envDirectClients, envPublicURL, envTrustedProxies, envClientIPHeader, envDirectClients)
}

// httpsPublicHost reports whether raw is an https URL whose host is not this
// machine (localhost, a loopback address): the address of a deployment
// reached over the network through something that terminates TLS.
func httpsPublicHost(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
		return false
	}
	h := u.Hostname()
	if strings.EqualFold(h, "localhost") || strings.HasSuffix(strings.ToLower(h), ".localhost") {
		return false
	}
	if a, err := netip.ParseAddr(h); err == nil && a.IsLoopback() {
		return false
	}
	return true
}

// validateClientTopology: gotrue mode must declare how clients reach muster.
//
// 🔴 WHY GoTrue MODE REFUSES AN UNDECLARED TOPOLOGY. muster forwards each
// request's client address to GoTrue (X-Muster-Client-IP), and GoTrue keys its
// own per-address limits on it — password sign-in and session refresh, passkey
// sign-in, password-reset links. Behind a proxy that is not declared trusted,
// that address is the PROXY's for every user, so every user shares one GoTrue
// bucket, and anyone can empty it and have GoTrue refuse everyone's correct
// sign-in. There is no safe guess: the operator must say either "these are my
// proxies" (MUSTER_TRUSTED_PROXIES) or "there is no proxy"
// (MUSTER_DIRECT_CLIENTS=1). Both at once contradict each other. Password mode
// has no GoTrue and is not held to this.
func (c config) validateClientTopology() error {
	trusted := c.ClientAddr.Header() != ""
	switch {
	case trusted && c.DirectClients:
		return fmt.Errorf("%s and %s=1 are both set: one says a proxy is in front of muster, the other that there is "+
			"none. Keep the one that is true", envTrustedProxies, envDirectClients)
	case api.AuthMode(c.AuthMode) != api.AuthModeGoTrue:
		return nil
	case !trusted && !c.DirectClients:
		return fmt.Errorf("%s=gotrue needs the client topology declared: set %s and %s to the proxy in front of "+
			"muster, or %s=1 if clients connect straight to muster with no proxy. Without either, every user behind "+
			"a proxy has the proxy's address, so GoTrue's per-address limits become one bucket anyone can empty "+
			"(docs/configuration.md#client-addresses-behind-a-proxy)",
			envAuthMode, envTrustedProxies, envClientIPHeader, envDirectClients)
	}
	return nil
}

// validateOfficerImagePullSecret refuses a MUSTER_OFFICER_IMAGE_PULL_SECRET
// that could not work, naming the variable:
//
//   - not a Secret name (a DNS subdomain): every officer instance on its own
//     image would be refused at apply;
//   - without the kubernetes provisioner and muster's own namespace
//     (MUSTER_AGENT_NETPOL_FROM_NAMESPACE, the driver's SecretSourceNamespace):
//     nothing would copy the Secret into an instance's namespace (and only the
//     kubernetes driver can pull with one);
//   - without MUSTER_OFFICER_IMAGE_REGISTRIES: no officer `image` can be
//     allowed, so the credential would never be used — an armed switch that
//     does nothing, refused rather than read as enabled.
func (c config) validateOfficerImagePullSecret() error {
	name := c.OfficerImagePullSecret
	if name == "" {
		return nil
	}
	if msgs := validation.IsDNS1123Subdomain(name); len(msgs) > 0 {
		return fmt.Errorf("invalid %s %q: it names a Secret, and a Secret's name is a DNS subdomain (%s)",
			envOfficerImagePullSecret, name, strings.Join(msgs, "; "))
	}
	if !c.agentNetworkPolicy() || c.AgentNetpolFromNS == "" {
		return fmt.Errorf("%s is set but nothing would copy the Secret into an officer instance's namespace: it needs "+
			"%s=%s with the %s kind and %s (muster's own namespace, where the Secret is kept). Set those, or unset it",
			envOfficerImagePullSecret, envAgentProvisioner, provisionerK8s, agents.KindClaudeCode, envAgentNetpolFromNS)
	}
	if !c.OfficerImageRegistries {
		return fmt.Errorf("%s is set but %s is not, so no officer `image` can be allowed and the Secret would never "+
			"be used. Set %s, or unset %s", envOfficerImagePullSecret, officers.ImageRegistriesEnv,
			officers.ImageRegistriesEnv, envOfficerImagePullSecret)
	}
	if !anyOfficerImage(c.Officers) {
		return fmt.Errorf("%s is set but no officer in %s declares an `image` (or a tiers.<pool>.image), so the Secret "+
			"would never be used. Declare the image, or unset %s", envOfficerImagePullSecret, envOfficers, envOfficerImagePullSecret)
	}
	// 🔴 ONE SECRET, ONE USE: a deploy-key pool's Secret is a key holder's
	// mount source; the pull Secret is never also one (each copy holds exactly
	// its own keys).
	for _, pool := range slices.Sorted(maps.Keys(c.AgentCCPoolDeployKeys)) {
		if c.AgentCCPoolDeployKeys[pool].Secret == name {
			return fmt.Errorf("%s=%s is also pool %s's deploy-key Secret in %s (a key holder mounts it): one Secret cannot be "+
				"both an image pull Secret and a key holder's; use two Secrets", envOfficerImagePullSecret, name, pool, envAgentCCPoolDeployKeys)
		}
	}
	return nil
}

// anyOfficerImage reports whether any declared officer pool runs its own
// runner image: an untiered officer's `image`, or a tiered one's
// tiers.<pool>.image.
func anyOfficerImage(os []officers.Officer) bool {
	for _, o := range os {
		if o.Image != "" || (o.Tiers != nil && (o.Tiers.Routine.Image != "" || o.Tiers.Judgement.Image != "")) {
			return true
		}
	}
	return false
}

// validateConnectors refuses a connector configuration that could only fail
// later, or that would quietly weaken a guarantee.
//
//   - the connector key equal to the GitHub key: one key protecting two
//     unrelated stores means a leak of either is a leak of both. Generate two.
//   - a connect port equal to the main port: the second listener could not bind,
//     and "only the connector surface on this port" would be false anyway.
//   - an agent connect URL without the store or without the connect port: agents
//     would be handed a URL that answers 503, or isolated agents a network
//     allowance to a port nothing serves the connector surface on.
//   - a connect port without the store: a listener serving routes that all 503.
//   - a connect port with the key but without the agent connect URL: the
//     listener would serve a connector surface no agent is told about.
//   - an internal_http connector or a GitHub App without the AGENT-facing
//     store (the key AND the agent connect URL): both reach agents only
//     through it, so either would be configured and do nothing.
//
// 🔴 THE KEY ALONE IS ACCEPTED, AND IT TURNS ON ONLY THE MEMBER HALF. The key
// seals two stores: members' own Claude and OpenRouter credentials (Account →
// Credentials, internal/credentials) and the agent-facing connector store.
// The first needs nothing else. The second is built only with
// MUSTER_AGENT_CONNECT_URL too (connectorStoreConfigured), because every
// agent-facing piece of it (the connector tools, the gateway prompt's push
// recipe, a claude-code pod's MCP server and git routing) tells the agent to
// use $MUSTER_CONNECT_URL: with no URL that variable is empty in every pod.
// So "Extensions.Connectors != nil" still implies "agents can reach it", and
// a key without the URL boots with the agent half OFF and says so (the boot
// banner's `connector store:` line and the connectors feature's reason)
// instead of refusing to boot.
func (c config) validateConnectors() error {
	agentStore := len(c.ConnectorEncKey) > 0 && c.AgentConnectURL != ""
	if len(c.InternalHTTP) > 0 && !agentStore {
		return fmt.Errorf("%s is set but the agent connector store is not (it needs %s and %s, with %s): an "+
			"internal_http connector is granted through it. Set them too", envInternalHTTPConnectors,
			envConnectorEncKey, envAgentConnectURL, envConnectPort)
	}
	if c.GitHubAppID != 0 && !agentStore {
		return fmt.Errorf("%s is set but the agent connector store is not (it needs %s and %s, with %s): the "+
			"GitHub App's tokens reach agents only through the connector proxy, whose grants live in that store. "+
			"Set them too", envGitHubAppID, envConnectorEncKey, envAgentConnectURL, envConnectPort)
	}
	if c.ConnectPort != 0 && len(c.ConnectorEncKey) == 0 {
		return fmt.Errorf("%s is set but %s is not: the connect listener would serve only refusals", envConnectPort, envConnectorEncKey)
	}
	if c.ConnectPort != 0 && c.AgentConnectURL == "" {
		return fmt.Errorf("%s is set but %s is not: the connect listener would serve a connector surface no "+
			"agent is told about. Set %s to its in-cluster URL, or unset %s (%s alone turns on members' own "+
			"credentials)", envConnectPort, envAgentConnectURL, envAgentConnectURL, envConnectPort, envConnectorEncKey)
	}
	if c.ConnectPort != 0 && c.ConnectPort == c.Port {
		return fmt.Errorf("%s (%d) is the same as the main port: pick a separate port for the connect listener", envConnectPort, c.ConnectPort)
	}
	if c.AgentConnectURL != "" {
		if len(c.ConnectorEncKey) == 0 || c.ConnectPort == 0 {
			return fmt.Errorf("%s is set but the connector store is not fully configured: it needs %s and %s",
				envAgentConnectURL, envConnectorEncKey, envConnectPort)
		}
		u, err := url.Parse(c.AgentConnectURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" {
			return fmt.Errorf("invalid %s %q: want a base URL like http://muster.<namespace>.svc:<port>", envAgentConnectURL, c.AgentConnectURL)
		}
	}
	return nil
}

// validateShipReadRepos refuses a shipping officer (a `ship` block) that
// declares `read_repos` on a deployment with no GitHub App of its own.
//
// 🔴 A shipping officer's read_repos are read with the DEPLOYMENT App's
// read-only token (PushGate.ReadCred = Server.deploymentReadCred), and that App
// exists only when MUSTER_GITHUB_APP_ID is set (buildApp). Without it the push
// gate would forward those reads anonymously while the officer's kickoff and
// its approve card promise a read-only token for each, so this configuration
// cannot boot.
func (c config) validateShipReadRepos() error {
	if c.GitHubAppID != 0 {
		return nil
	}
	for _, o := range c.Officers {
		if o.Ship != nil && len(o.ReadRepos) > 0 {
			return fmt.Errorf("officer %s declares `read_repos` beside a `ship` block, but %s is not set: a shipping officer "+
				"reads its read_repos with the deployment's own GitHub App (a read-only token for each), and without one those "+
				"reads would go anonymously. Set %s (with %s and %s), or remove read_repos",
				o.ID, envGitHubAppID, envGitHubAppID, envGitHubAppKey, envGitHubAppAccounts)
		}
	}
	return nil
}

// githubLoginRE is a GitHub user or organization login.
var githubLoginRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

// loadGitHubApp reads the GitHub App's four variables.
//
// 🔴 HALF A PAIR, AND A KEY THAT DOES NOT PARSE, REFUSE TO BOOT. Either would
// boot a server whose `github` connector fails every token mint — visible only
// hours later, as an agent whose clone never succeeds.
func (c *config) loadGitHubApp(getenv func(string) string) error {
	id := strings.TrimSpace(getenv(envGitHubAppID))
	key := getenv(envGitHubAppKey)
	accounts := splitList(getenv(envGitHubAppAccounts))
	accessRaw := getenv(envGitHubAppAccess)
	// 🔴 AN ACCESS MODE THAT IS NOT `read` OR `write` REFUSES TO BOOT. A typo of
	// `read` that fell back to the default would mint WRITE tokens on a
	// deployment whose operator asked for read-only ones.
	access, err := githubapp.ParseAccess(accessRaw)
	if err != nil {
		return fmt.Errorf("invalid %s: %v", envGitHubAppAccess, err)
	}
	if id == "" && strings.TrimSpace(key) == "" {
		if len(accounts) > 0 {
			return fmt.Errorf("%s is set but %s is not: an account allowlist needs its App", envGitHubAppAccounts, envGitHubAppID)
		}
		if strings.TrimSpace(accessRaw) != "" {
			return fmt.Errorf("%s is set but %s is not: an access mode needs its App", envGitHubAppAccess, envGitHubAppID)
		}
		return nil
	}
	if id == "" || strings.TrimSpace(key) == "" {
		return fmt.Errorf("%s and %s are a pair and only one is set: set both (the App's numeric ID, and the "+
			"PEM private key GitHub generated for it) or neither", envGitHubAppID, envGitHubAppKey)
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return fmt.Errorf("invalid %s %q: the App's numeric ID (the App's settings page, \"App ID\")", envGitHubAppID, id)
	}
	k, err := githubapp.ParsePrivateKey(key)
	if err != nil {
		// The error names the shape, never the value.
		return fmt.Errorf("invalid %s: %v", envGitHubAppKey, err)
	}
	// 🔴 REQUIRED. The App must be installable on "Any account" to reach an
	// organization its owner does not own, so a stranger can install it on their
	// own repositories; without the list those would become "connected".
	if len(accounts) == 0 {
		return fmt.Errorf("%s is set but %s is empty: name the GitHub accounts (users or organizations, "+
			"comma-separated) whose installations muster may use — anyone can install a public App",
			envGitHubAppID, envGitHubAppAccounts)
	}
	// 🔴 EACH ENTRY IS <login>:<id>, AND THE ID IS WHAT IS MATCHED. A login can be
	// renamed and then re-registered by anyone; the numeric id cannot. A bare
	// login is refused rather than resolved: resolving it at boot would trust
	// whoever holds the name today.
	parsed := make([]githubapp.Account, 0, len(accounts))
	seen := map[int64]string{}
	for _, a := range accounts {
		login, idStr, ok := strings.Cut(a, ":")
		if !ok {
			return fmt.Errorf("invalid %s entry %q: give the account's numeric id as well, as %s:<id> — a "+
				"login alone can be renamed and re-registered by someone else. Find the id with "+
				"`gh api users/%s -q .id`", envGitHubAppAccounts, a, a, a)
		}
		if !githubLoginRE.MatchString(login) {
			return fmt.Errorf("invalid %s entry %q: %q is not a GitHub login", envGitHubAppAccounts, a, login)
		}
		aid, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil || aid <= 0 {
			return fmt.Errorf("invalid %s entry %q: %q is not a numeric account id (`gh api users/%s -q .id`)",
				envGitHubAppAccounts, a, idStr, login)
		}
		// A repeated id is two labels for one account: the rename check could
		// only ever agree with one of them. Refused rather than guessed.
		if prev, dup := seen[aid]; dup {
			return fmt.Errorf("invalid %s: account id %d is listed twice (%q and %q); list each account once",
				envGitHubAppAccounts, aid, prev, a)
		}
		seen[aid] = a
		parsed = append(parsed, githubapp.Account{Login: login, ID: aid})
	}
	c.GitHubAppID, c.GitHubAppKey, c.GitHubAppAccounts, c.GitHubAppAccess = n, k, parsed, access
	return nil
}

// decodeEncryptionKey decodes a 32-byte AES key (the connector store's).
// Standard or raw base64, padded or not.
//
// 🔴 THERE IS NO "GENERATE ONE IF UNSET" BRANCH, AND ITS ABSENCE IS THE POINT.
// An ephemeral key would make every previously stored secret undecryptable on
// the next restart — a DATA loss dressed as a UI bug. Unset means the store is
// not built at all, which is visible on screen.
//
// It takes the 32 bytes in either of two encodings, and the two cannot be
// confused: hex is exactly 64 hex digits, and base64 of 32 bytes is 43 or 44
// characters. A 64-hex-digit value is therefore read as hex (as base64 it
// would be 48 bytes, never a key). Anything else must be base64 of exactly 32
// bytes. The refusal names the encoding it read: a value of hex digits only
// is reported as a hex key of the wrong length (the INSTALL.md helper's
// shape), not as base64 of some odd number of bytes.
func decodeEncryptionKey(v string) ([]byte, error) {
	const want = "want 32 random bytes as 64 hex digits (openssl rand -hex 32) or as base64 (openssl rand -base64 32)"
	hexOnly := isHexDigits(v)
	if hexOnly && len(v) == 64 {
		return hex.DecodeString(v)
	}
	got := -1
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(v); err == nil {
			if len(b) == 32 {
				return b, nil
			}
			got = len(b)
			break
		}
	}
	switch {
	case hexOnly:
		return nil, fmt.Errorf("is %d hex digits, %s", len(v), want)
	case got >= 0:
		return nil, fmt.Errorf("is base64 of %d bytes, %s", got, want)
	}
	return nil, errors.New("is neither hex nor base64: " + want)
}

// isHexDigits reports whether v is non-empty and every character is 0-9, a-f
// or A-F.
func isHexDigits(v string) bool {
	if v == "" {
		return false
	}
	for _, r := range v {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

// validate refuses a configuration this binary must not serve behind.
//
// 🔴 DATABASE_URL IS REQUIRED, AND THE PRECEDENT THAT MAKES IT OPTIONAL
// ELSEWHERE DOES NOT APPLY HERE. The permission router keeps an in-memory
// fallback because its core object — a pending approval request — is ephemeral
// by nature and a database-less run is a real, useful mode. muster's core object
// is a TASK, and a task board that came up empty because no database was
// configured renders exactly like a task board with no tasks: an empty list, no
// error, nothing logged, nothing for an operator to notice. That is the "lies
// silently" side of the line api.Extensions.defects draws, so it is refused at
// boot rather than served.
//
// ⚠ buildApp DOES accept a config with no DSN, and that is deliberate rather
// than an inconsistency: the assembly path and the deployment policy are
// separate claims, and the boot test needs the first without the second. The
// policy is HERE, it is tested, and main() applies it.
// validatePagesPublic checks the public pages listener's pair: both or
// neither, only with pages on, a port of its own, and a link base a client
// outside the owner's network can use (https, or http to this machine for a
// local test), with no path, query or credentials.
func (c config) validatePagesPublic() error {
	if c.PagesPublicListen == "" && c.PagesPublicURL == "" {
		return nil
	}
	if c.PagesPublicListen == "" || c.PagesPublicURL == "" {
		return fmt.Errorf("%s and %s are a pair and only one is set (%s=%s, %s=%s): the listener serves the links "+
			"only if they are written under its address, and the address works only if the listener is there. Set both or neither",
			envPagesPublicListen, envPagesPublicURL, envPagesPublicListen, presence(c.PagesPublicListen), envPagesPublicURL, presence(c.PagesPublicURL))
	}
	if !c.Pages {
		return fmt.Errorf("%s is set but %s is not: the public pages listener would serve only refusals. Set %s=1, or unset %s and %s",
			envPagesPublicListen, envPages, envPages, envPagesPublicListen, envPagesPublicURL)
	}
	for _, o := range []struct {
		env  string
		port int
	}{{envPort, c.Port}, {envBrowserPort, c.BrowserPort}, {envConnectPort, c.ConnectPort}, {envMetricsPort, c.MetricsPort}} {
		if o.port != 0 && o.port == c.PagesPublicPort {
			return fmt.Errorf("%s=%s collides with %s=%d: the public pages listener gets a port of its own", envPagesPublicListen, c.PagesPublicListen, o.env, o.port)
		}
	}
	u, err := url.Parse(c.PagesPublicURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		!(u.Scheme == "https" || u.Scheme == "http" && loopback.Host(u.Hostname())) {
		return fmt.Errorf("invalid %s %q: want an https:// origin with no path, query or credentials, e.g. https://pages.example.com "+
			"(http:// only to this machine)", envPagesPublicURL, c.PagesPublicURL)
	}
	return nil
}

func (c config) validate() error {
	// Accounts PR 6: an `mst_` value on the machine tier is a personal API
	// token or nothing, so neither shared secret may live in that namespace —
	// nor in the plugin token's (`mpl_`), refused on every other door.
	if reason := c.authConfig().SharedSecretPrefixRefusal(); reason != "" {
		return errors.New(reason)
	}
	if reason := hookTokenRefusal(c.HookToken); reason != "" {
		return errors.New(reason)
	}
	if c.Database == "" {
		return fmt.Errorf("%s is not set: muster is its Postgres database, and a server "+
			"started without one serves an EMPTY board that is indistinguishable from a "+
			"board with no tasks — no error, nothing logged. Set %s", envDatabase, envDatabase)
	}
	if c.Standalone && c.RouterURL != "" {
		return fmt.Errorf("%s=1 and %s are both set: they are contradictory claims about "+
			"whether a permission router exists. Unset one", envStandalone, envRouterURL)
	}
	if (c.ApprovalGateURL == "") != (c.ApprovalGateToken == "") {
		return fmt.Errorf("%s and %s are a pair and only one is set (%s=%s, %s=%s): half a gate "+
			"configuration would boot a relay that can never file a card. Set both or neither",
			envApprovalGateURL, envApprovalGateToken, envApprovalGateURL, presence(c.ApprovalGateURL),
			envApprovalGateToken, presence(c.ApprovalGateToken))
	}
	for _, h := range []struct{ env, v string }{
		{envRouterActorHeader, c.RouterActorHeader}, {envRouterTokenHeader, c.RouterTokenHeader},
	} {
		if h.v != "" && !headerName.MatchString(h.v) {
			return fmt.Errorf("%s=%q is not an HTTP header name (%s): the router would "+
				"never see the value sent under it. Fix or unset it", h.env, h.v, headerName)
		}
	}
	if err := api.ValidLegacyProvenancePrefix(c.LegacyProvenancePrefix); err != nil {
		return fmt.Errorf("%s: %v. Fix or unset it", envLegacyProvenancePrefix, err)
	}
	if c.ApprovalGateURL != "" {
		actor := c.RouterActor
		if actor == "" {
			actor = defaultRouterActor
		}
		if !routerActorLabel.MatchString(actor) || actor == routerReservedActor {
			return fmt.Errorf("%s=%q is not an actor label the permission router accepts "+
				"(%s, and not %q): with %s set, every approval card would be refused 403 "+
				"and every prompt would fall back to the terminal. Fix or unset it",
				envRouterActor, actor, routerActorLabel, routerReservedActor, envApprovalGateURL)
		}
	}
	if err := c.validateVAPID(); err != nil {
		return err
	}
	if _, err := push.ParseExtraHosts(c.PushExtraHosts); err != nil {
		return fmt.Errorf("%s: %v", envPushExtraHosts, err)
	}
	if _, err := push.ParseExtraHosts(c.NotifyLinkHosts); err != nil {
		return fmt.Errorf("%s: %v", envNotifyLinkHosts, err)
	}
	if _, err := c.assetLinks(); err != nil {
		return err
	}
	if _, err := c.ssoOrigins(); err != nil {
		return err
	}
	if err := c.validateSTT(); err != nil {
		return err
	}
	// 🔴 OFFICERS NEED THE CONNECTOR DOOR. An officer instance reaches its
	// tools only over muster's MCP server, served on the connect listener; with
	// it unset the instance boots with no officer tools and nothing says so.
	// validateConnectors (below) already holds MUSTER_AGENT_CONNECT_URL to the
	// key and the port, so this names the one variable and the set.
	// ⚠ POD officers only: a "runtime": "host" instance is a mirrored session
	// and reaches its officer tools through the mirror door (its host's
	// muster-mirror), not the connect listener — the Compose stack's officers,
	// which have no connect URL to set (onboarding: the .env.example officers
	// example could not boot).
	if slices.ContainsFunc(c.Officers, func(o officers.Officer) bool { return !o.OnHost() }) && c.AgentConnectURL == "" {
		return fmt.Errorf("%s declares pod officers but %s is not set: pod officer instances reach their tools only over muster's "+
			"MCP server on the connect listener, so they would boot with no officer tools. Set %s, %s and %s",
			envOfficers, envAgentConnectURL, envAgentConnectURL, envConnectPort, envConnectorEncKey)
	}
	if err := c.validateShipReadRepos(); err != nil {
		return err
	}
	if err := c.validateOfficerImagePullSecret(); err != nil {
		return err
	}
	if err := c.validateConnectors(); err != nil {
		return err
	}
	if err := c.validateAuthMode(); err != nil {
		return err
	}
	if err := c.validateOIDC(); err != nil {
		return err
	}
	if err := notes.ValidatePluginTaskNamespaces(c.PluginTaskNamespaces); err != nil {
		return fmt.Errorf("%s: %w", envPluginTaskNamespaces, err)
	}
	if c.FaroUpstream != "" {
		if u, err := url.Parse(c.FaroUpstream); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%s=%q is not an http(s) URL: the browser telemetry relay would forward every "+
				"post to nowhere. Set the Faro receiver's collect URL (http://<alloy>:<port>/collect) or unset it", envFaroUpstream, c.FaroUpstream)
		}
	}
	if err := c.validateChiefLLM(); err != nil {
		return err
	}
	if err := c.validateOfficerEgress(); err != nil {
		return err
	}
	if err := c.validateProvisioner(); err != nil {
		return err
	}
	return c.validateListeners()
}

// validateListeners refuses a configuration this server must not boot with: a
// metrics port that collides with another listener, and no MUSTER_HOOK_TOKEN.
//
// 🔴 THE HOOK TOKEN IS REQUIRED IN BOTH AUTH MODES, ON EVERY LAYOUT. It is the
// machine tier's credential and acts as user 1, the admin. The tier used to be
// "enforce-when-set", so a server started without it served every machine route
// to anyone who could reach it. No listener layout makes that safe to infer:
// a loopback bind behind a proxy on the same host is reachable from anywhere,
// and the request looks exactly like a local one. So the token is simply
// required, and the API fails closed without it too (api.requireHookToken).
//
// An EMPTY or blank value is unset: a Secret whose key holds "" arms nothing.
func (c config) validateListeners() error {
	if err := c.validatePagesPublic(); err != nil {
		return err
	}
	if c.MetricsPort != 0 && (c.MetricsPort == c.Port || c.MetricsPort == c.BrowserPort || c.MetricsPort == c.ConnectPort) {
		return fmt.Errorf("%s=%d collides with another listener's port: /metrics gets a listener of its own", envMetricsPort, c.MetricsPort)
	}
	if strings.TrimSpace(c.HookToken) == "" {
		return fmt.Errorf("%s is not set: it is the credential of every machine route, and muster does not "+
			"start without one. Set it to a secret, e.g. %s=$(openssl rand -hex 32), and give the same value "+
			"to the hosts and hooks that call muster", envHookToken, envHookToken)
	}
	return nil
}

// secureCookies resolves MUSTER_SECURE_COOKIES: an explicit value wins (an
// affirmative is on, anything else — 0, false, off — is the opt-out), and
// UNSET follows the public URL, on when it is https. A deployment reached over
// TLS therefore gets a Secure cookie without having to know the variable
// exists; a plain-http LAN port, where a Secure cookie would never be sent,
// keeps working.
func secureCookies(v, publicURL string) bool {
	if strings.TrimSpace(v) != "" {
		return envFlag(func(string) string { return v }, envSecureCookies)
	}
	return httpsURL(publicURL)
}

// sameSitePluginOrigin returns the first plugin origin pattern that shares the
// public URL's REGISTRABLE domain (eTLD+1, by the public suffix list), and
// whether there is one.
//
// 🔴 BY REGISTRABLE DOMAIN, NOT "UNDER MUSTER'S HOST". A browser lets a page set
// a cookie for any domain between its own host and the registrable domain, so
// `meet.example.com` can set one for `example.com` that `app.example.com`
// receives: a same-site sibling tosses cookies exactly as a subdomain does. An
// IP-address public URL has no registrable domain and compares by exact host
// (a plugin origin is never an IP, so it never matches). No public URL: no
// host to compare.
func sameSitePluginOrigin(origins []plugins.OriginPattern, publicURL string) (plugins.OriginPattern, bool) {
	u, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil || u.Hostname() == "" {
		return plugins.OriginPattern{}, false
	}
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	if net.ParseIP(host) != nil {
		for _, p := range origins {
			if !p.Wildcard && p.Host == host {
				return p, true
			}
		}
		return plugins.OriginPattern{}, false
	}
	site := registrableDomain(host)
	for _, p := range origins {
		// A wildcard's hosts are all below its zone: same-site when the zone's
		// registrable domain is muster's, or when muster's registrable domain
		// is itself below the zone (a zone that is a public suffix).
		if registrableDomain(p.Host) == site || (p.Wildcard && strings.HasSuffix(site, "."+p.Host)) {
			return p, true
		}
	}
	return plugins.OriginPattern{}, false
}

// registrableDomain is host's eTLD+1, or host itself when it has none (a
// single label, or a host that is itself a public suffix).
func registrableDomain(host string) string {
	if d, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return d
	}
	return host
}

// httpsURL reports whether raw is an https URL with a host.
func httpsURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && strings.EqualFold(u.Scheme, "https") && u.Host != ""
}

// faroSettings is the page's Faro configuration: with a relay upstream the
// page posts to muster's own relay route, same-origin; without one, to
// MUSTER_FARO_URL directly (the older, cross-origin arrangement).
func (c config) faroSettings(version string) ui.FaroSettings {
	f := ui.FaroSettings{URL: c.FaroURL, Key: c.FaroKey, Version: version, Tracing: c.FaroTracing}
	if c.FaroUpstream != "" {
		// The key never reaches the page: the relay adds it upstream.
		f.URL, f.Key, f.Relay = api.FaroRelayPath, "", true
	}
	return f
}

// pushConfigured reports whether the VAPID triple is set (validate has
// already refused a partial one).
func (c config) pushConfigured() bool {
	return c.VAPIDPublicKey != "" && c.VAPIDPrivateKey != "" && c.VAPIDSubject != ""
}

// vapid is the configured identity.
func (c config) vapid() push.VAPIDConfig {
	return push.VAPIDConfig{PublicKey: c.VAPIDPublicKey, PrivateKey: c.VAPIDPrivateKey, Subject: c.VAPIDSubject}
}

// pushAllowlist is the hosts a push endpoint may be on: the browser push
// services and MUSTER_PUSH_EXTRA_HOSTS (validate has already refused a bad
// entry, so a parse error here cannot happen and reads as no extra hosts).
func (c config) pushAllowlist() push.Allowlist {
	hosts, _ := push.ParseExtraHosts(c.PushExtraHosts)
	return push.NewAllowlist(hosts)
}

// notifyLinkHosts is MUSTER_NOTIFY_LINK_HOSTS as exact, lower-case host names
// (validate has already refused a bad entry, so a parse error here cannot
// happen and reads as none).
func (c config) notifyLinkHosts() []string {
	hosts, _ := push.ParseExtraHosts(c.NotifyLinkHosts)
	return hosts
}

// dialGuard is the ONE answer to "are configured-address dials guarded": the
// strict safedial.Guard with MUSTER_DIAL_DENY_PRIVATE=1, nil (no guard) without
// it. The postgres connector (api.Extensions.DialGuard) and the boot banner
// read it.
func (c config) dialGuard() *safedial.Guard {
	if !c.DialDenyPrivate {
		return nil
	}
	return &safedial.Guard{}
}

// assetLinks is the body of /.well-known/assetlinks.json, nil when neither
// MUSTER_ANDROID_PACKAGE nor MUSTER_ANDROID_CERT_SHA256 is set.
func (c config) assetLinks() ([]byte, error) {
	body, err := api.BuildAssetLinks(c.AndroidPackage, c.AndroidCertSHA256)
	if err != nil {
		return nil, fmt.Errorf("%s / %s: %v", envAndroidPackage, envAndroidCertSHA256, err)
	}
	return body, nil
}

// ssoOrigins is MUSTER_ANDROID_SSO_ORIGINS parsed: the exact https origins
// GET /api/device/web serves, empty (never nil) when unset. A malformed value
// is an error naming the variable, and validate refuses boot on it: a typo
// would otherwise ship as a sign-in that silently leaves the app.
func (c config) ssoOrigins() ([]string, error) {
	origins, err := api.ParseSSOOrigins(c.AndroidSSOOrigins)
	if err != nil {
		return nil, fmt.Errorf("%s: %v. Fix or unset it", envAndroidSSOOrigins, err)
	}
	return origins, nil
}

// validateVAPID refuses a partial VAPID triple, and a complete one that is not
// a working identity.
//
// 🔴 HALF A CONFIGURATION REFUSES BOOT, LIKE THE APPROVAL-GATE PAIR. With one
// or two of the three set the operator meant push to be on; booting without
// it would draw no Enable button and log nothing anyone reads, which is the
// "silent death" this subsystem's plan names as its first risk.
func (c config) validateVAPID() error {
	set := 0
	for _, v := range []string{c.VAPIDPublicKey, c.VAPIDPrivateKey, c.VAPIDSubject} {
		if v != "" {
			set++
		}
	}
	if set == 0 {
		return nil
	}
	if set != 3 {
		return fmt.Errorf("%s, %s and %s are a triple and only %d of them are set (%s=%s, %s=%s, %s=%s): "+
			"half a push configuration would boot with no push. Set the keypair (`muster-server vapid generate`; "+
			"the subject then defaults when unset) or none", envVAPIDPublicKey, envVAPIDPrivateKey, envVAPIDSubject, set,
			envVAPIDPublicKey, presence(c.VAPIDPublicKey), envVAPIDPrivateKey, presence(c.VAPIDPrivateKey),
			envVAPIDSubject, presence(c.VAPIDSubject))
	}
	if err := c.vapid().Validate(); err != nil {
		return fmt.Errorf("%s/%s/%s: %v", envVAPIDPublicKey, envVAPIDPrivateKey, envVAPIDSubject, err)
	}
	return nil
}

// presence renders whether a value is set, WITHOUT rendering the value.
//
// 🔴 IT EXISTS SO A REFUSAL CAN NAME WHICH HALF OF A PAIR IS MISSING WITHOUT
// PRINTING EITHER HALF. The runtime-config bundle is a multi-line configuration
// file and a multi-line shell script; `%q` on one of those produces a refusal
// nobody can read, and a truncation produces one that looks like corruption.
// Neither value is confidential — the credential is derived per agent and never
// travels in this bundle — so this is about legibility, not secrecy, and saying
// so matters: a reader who assumes secrecy will add redaction somewhere it is not
// needed, or assume the pair IS safe to log and print the next thing that is not.
func presence(v string) string {
	if v == "" {
		return "unset"
	}
	return "set"
}

// oneOf reports whether value is in choices.
//
// 🔴 IT IS ONE FUNCTION BECAUSE IT WAS TWO IDENTICAL LOOPS, AND THE SECOND ARRIVED
// WITH THE CHAT TIER. claude/RULES.md's "one rule, one place" is about the
// PREDICATE, not about any particular helper: a membership check open-coded per
// knob is wrong at N−1 sites in the same direction the moment one of them grows a
// case (a trim, a fold, an alias), and the disagreement is silent — an unrecognised
// value reads as "this tier was never enabled". The change that added the second
// copy also cited that rule while paying it elsewhere, which is how it was found.
func oneOf(value string, choices []string) bool {
	for _, choice := range choices {
		if value == choice {
			return true
		}
	}
	return false
}

// validateProvisioner refuses an agent-provisioning configuration that could
// only fail later.
//
// 🔴 IT IS A SEPARATE FUNCTION CALLED FROM validate, NOT A BLOCK BESIDE THE
// ROUTER CHECK, FOR THE REASON THE ROUTER CHECK ITSELF RECORDS: MUSTER_STANDALONE
// and MUSTER_ROUTER_URL are mutually exclusive and validate is where that is
// enforced, so a new knob added *beside* the existing checks rather than checked
// *against* them is how a contradictory pair ships unnoticed. Nothing here
// interacts with the router pair — stated because "I checked" and "there was
// nothing to check" are different claims and only one of them is worth writing.
//
// ⚠ EVERY REFUSAL HERE IS ABOUT A COMBINATION THAT WOULD OTHERWISE FAIL AT THE
// FIRST DISPATCH, IN A BACKGROUND GOROUTINE, WHOSE ONLY OUTPUT IS A LOG LINE the
// user who clicked dispatch never sees. That is the whole argument for boot-time
// refusal: the same misconfiguration is either one fatal line at start or a card
// that silently never provisions.
func (c config) validateProvisioner() error {
	// The Compose chief sets the agent plane itself and refused every variable
	// below that was set beside it (applyComposeChief): it has its own
	// requirements and none of these.
	if c.chiefCompose() {
		return c.validateComposeChief()
	}
	named := c.agentProvisioner()
	if !oneOf(named, provisionerChoices) {
		return fmt.Errorf("invalid %s %q: want one of %s", envAgentProvisioner,
			c.AgentProvisioner, strings.Join(provisionerChoices, ", "))
	}

	// 🔴 THE GATEWAY IS CHECKED *AGAINST* THE PROVISIONER, NOT BESIDE IT, AND THAT
	// IS THIS FUNCTION'S OWN STATED LESSON APPLIED TO THE NEXT KNOB. The pair below
	// is the mutually-exclusive kind: this binary's only source of an agent's
	// address is a driver, so a named runtime with no named driver is a chat tier
	// that can never resolve an endpoint. It would boot, print WIRED, and answer
	// every turn with a resolution error from inside a request handler.
	//
	// ⚠ THE REFUSED COMBINATION IS COHERENT IN api's CONTRACT AND UNBUILDABLE HERE,
	// which is a different claim and worth the distinction. api.Gateway's own doc
	// says chat without lifecycle describes "an installation whose instances are
	// provisioned by something else entirely" — true, and it needs an endpoint
	// source that is not a driver. There is none in this binary, so the refusal is
	// about this implementation rather than about the design.
	gw := c.agentGateway()
	if !oneOf(gw, gatewayChoices) {
		return fmt.Errorf("invalid %s %q: want one of %s", envAgentGateway,
			c.AgentGateway, strings.Join(gatewayChoices, ", "))
	}
	if gw != gatewayNone && c.AgentGatewayModel == "" {
		return fmt.Errorf("%s=%s but %s is not set: the runtime's passthrough sentinel is REQUIRED "+
			"in the wire's model field and there is no defensible default — it is the attached "+
			"image's own value, not this project's, and a wrong or missing one is an HTTP 400 from "+
			"inside a chat turn rather than a boot failure",
			envAgentGateway, gw, envAgentGatewayModel)
	}
	if gw != gatewayNone && named == provisionerNone {
		return fmt.Errorf("%s=%s but %s=%s: agent chat resolves each instance's address through "+
			"the provisioning driver, so there is nothing to talk to. Name a driver (%s), or unset "+
			"%s and leave the two chat routes refusing at api.requireGatewayProvisioner",
			envAgentGateway, gw, envAgentProvisioner, named,
			strings.Join([]string{provisionerNoop, provisionerK8s}, "/"), envAgentGateway)
	}

	// 🔴 THE RUNTIME-CONFIG BUNDLE IS CHECKED AGAINST THE GATEWAY IN BOTH
	// DIRECTIONS, AND THE TWO REFUSALS ARE DIFFERENT FAILURES RATHER THAN ONE
	// SYMMETRY. Missing-with-a-gateway is the measured defect: a provisioner that
	// comes up healthy and creates pods that CRASHLOOP, exit 78, restart for ever
	// and report 0/1 — because the agent runtime's gateway refuses to start
	// without its own configuration, and nothing in this binary was installing
	// one. Present-with-no-gateway is the armed-switch shape this function
	// already refuses twice: the bundle's installer writes a gateway CREDENTIAL,
	// and muster can only derive one when a scheme is named, so the bundle would
	// be placed and the credential would be empty — a well-formed configuration
	// the runtime accepts and then refuses every turn against with a 401.
	//
	// ⚠ THE PAIR IS CHECKED, NOT EACH HALF, so an operator who sets one of the
	// two keys gets a message naming the OTHER one rather than a pod that fails on
	// a missing input at startup.
	//
	// ⚠ IT IS PLACED AFTER THE DRIVER CROSS-CHECK DELIBERATELY, AND THE FIRST DRAFT
	// HAD IT BEFORE. A deployment that names a runtime with NO driver provisions
	// nothing, so a bundle is not what it is missing; refusing it for an absent
	// bundle sends the operator to create a ConfigMap no instance would ever read.
	// Each refusal in this function is ordered so the one an operator should act on
	// FIRST fires first.
	//
	// ⚠ NAMING A RUNTIME NOW COSTS AN OPERATOR THREE VARIABLES RATHER THAN ONE,
	// which is a real widening of this knob's commitment and is stated rather than
	// discovered: the sentinel, and these two.
	//
	// 🔴 WHAT THIS DOES *NOT* COVER, NAMED SO IT IS NOT READ AS COMPLETE:
	// MUSTER_AGENT_PROVISIONER=kubernetes WITH MUSTER_AGENT_GATEWAY=none still
	// provisions crashlooping pods, exactly as before this change. That
	// combination is a SUPPORTED deployment — config.AgentGateway's own doc
	// defends "lifecycle without chat", and it is what this binary ran for the
	// whole of the step that wired the provisioner — so refusing it here would
	// break a documented configuration to close a defect it shares. Keying the
	// requirement on the provisioner instead was considered and rejected for the
	// credential reason above: with no scheme named there is no bearer to inject,
	// so muster can place a bundle it cannot complete. doc_seams.go entry 1 carries
	// this as an open gap with its closing condition.
	if gw != gatewayNone && (c.AgentRuntimeConfig == "" || c.AgentRuntimeInstall == "") {
		return fmt.Errorf("%s=%s but %s and %s are not both set (%s is %s, %s is %s): the agent "+
			"runtime's gateway REFUSES TO START without its own configuration file — measured, it "+
			"exits 78 with `Missing config` and the pod crashloops for ever reporting 0/1 — and the "+
			"file's schema belongs to the image, not to this project, so it is supplied rather than "+
			"generated. Create the ConfigMap described in internal/agentspec/runtimeconfig.go and "+
			"project both keys into this pod, or unset %s",
			envAgentGateway, gw, envAgentRuntimeConfig, envAgentRuntimeInstall,
			envAgentRuntimeConfig, presence(c.AgentRuntimeConfig),
			envAgentRuntimeInstall, presence(c.AgentRuntimeInstall), envAgentGateway)
	}
	if gw == gatewayNone && (c.AgentRuntimeConfig != "" || c.AgentRuntimeInstall != "") {
		return fmt.Errorf("%s=%s but a runtime-config bundle is set (%s is %s, %s is %s): the bundle's "+
			"installer writes the agent gateway's CREDENTIAL, and this binary derives one only from a "+
			"NAMED scheme — so with no scheme the bundle would be installed with an empty credential, "+
			"which the runtime accepts and then refuses every turn against with a 401. Name a runtime "+
			"(%s), or unset both keys",
			envAgentGateway, gw, envAgentRuntimeConfig, presence(c.AgentRuntimeConfig),
			envAgentRuntimeInstall, presence(c.AgentRuntimeInstall), gatewayHooksSHA256)
	}

	if err := c.validateKinds(); err != nil {
		return err
	}
	if err := c.validateSessionRuntimes(); err != nil {
		return err
	}
	if err := c.validateCodexOfficers(); err != nil {
		return err
	}

	if err := c.validateNamespaceClusterRole(); err != nil {
		return err
	}
	if err := c.validateKubeQPS(); err != nil {
		return err
	}

	if named == provisionerNone {
		// Nothing else is read in this mode, so nothing else is refused. An
		// operator who set the image repository and forgot to name a driver is
		// covered by the banner, which says the seam is open.
		return nil
	}
	if c.AgentImageRepo == "" {
		return fmt.Errorf("%s=%s but %s is not set: an agent instance needs a runtime image and "+
			"there is no defensible default for an installation-specific registry. "+
			"agentspec.Build refuses this too, but it refuses inside a dispatch goroutine whose "+
			"only output is a log line", envAgentProvisioner, named, envAgentImageRepo)
	}
	if c.AgentAPIURL == "" {
		return fmt.Errorf("%s=%s but %s is not set: an instance with no base URL cannot reach "+
			"this server, so it would come up healthy and report nothing — the failure would look "+
			"like an idle agent", envAgentProvisioner, named, envAgentAPIURL)
	}
	if named == provisionerK8s && c.AgentNamespaceShared && c.AgentNamespace == "" {
		return fmt.Errorf("%s=1 but %s is not set: the shared layout puts every instance in one "+
			"named namespace and the kubernetes driver requires it. Either name the namespace or "+
			"unset %s and let each instance have its own (%s%s)",
			envAgentNSShared, envAgentNamespace, envAgentNSShared, c.AgentNamespacePrefix, "<name>")
	}
	// ⚠ THERE IS DELIBERATELY NO REFUSAL FOR MUSTER_AGENT_WORKSPACE_PERSIST, and
	// the first draft of this function had one — "the noop driver has no storage
	// to persist to". Measured against provision.DefaultNoopCapabilities, which
	// declares Persistence TRUE: the noop driver accepts a persistent workspace
	// and records it. The refusal would have rejected a working configuration
	// while reading like a safety check.
	return nil
}

// validateNamespaceClusterRole refuses MUSTER_AGENT_NAMESPACE_CLUSTERROLE where
// nothing would act on it — any driver but kubernetes, or the shared layout,
// where muster creates no namespace to bind itself in. Each refusal is an armed
// switch that would otherwise boot and do nothing. (A name that is not a
// ClusterRole's surfaces at the first dispatch, from waitForAccess, naming it.)
// validateKubeQPS refuses MUSTER_AGENT_KUBE_QPS with any driver but
// kubernetes: no other driver has a Kubernetes client for it to limit, so a
// set value would read as in force and do nothing.
func (c config) validateKubeQPS() error {
	if c.AgentKubeQPS != 0 && c.agentProvisioner() != provisionerK8s {
		return fmt.Errorf("%s is set but %s=%s: only the kubernetes driver has a Kubernetes API client to limit",
			envAgentKubeQPS, envAgentProvisioner, c.agentProvisioner())
	}
	return nil
}

func (c config) validateNamespaceClusterRole() error {
	role := c.AgentNamespaceClusterRole
	if role == "" {
		return nil
	}
	if c.agentProvisioner() != provisionerK8s {
		return fmt.Errorf("%s is set but %s=%s: only the kubernetes driver writes the per-namespace RoleBinding",
			envAgentNSClusterRole, envAgentProvisioner, c.agentProvisioner())
	}
	if c.AgentNamespaceShared {
		return fmt.Errorf("%s is set with %s=1: in the shared layout muster creates no namespace to bind itself "+
			"in; grant muster a Role in %s instead, and unset %s",
			envAgentNSClusterRole, envAgentNSShared, envAgentNamespace, envAgentNSClusterRole)
	}
	return nil
}

// retiredSessionRuntime is the MUSTER_CHIEF_SESSION_RUNTIMES entry this binary
// ignores rather than refuses: the gateway runtime that ran beside a
// claude-code chief's ccd, removed.
const retiredSessionRuntime = "gateway"

// withoutRetiredSessionRuntime is list without retiredSessionRuntime, and
// whether it held it.
func withoutRetiredSessionRuntime(list []string) ([]string, bool) {
	out, dropped := list[:0:0], false
	for _, rt := range list {
		if rt == retiredSessionRuntime {
			dropped = true
			continue
		}
		out = append(out, rt)
	}
	return out, dropped
}

// validateKinds refuses an agent-kinds configuration that could only fail at a
// dispatch.
//
// 🔴 EVERY REFUSAL HERE IS A CLAUDE-CODE POD THAT WOULD OTHERWISE BE BUILT BROKEN
// OR NOT AT ALL, IN A BACKGROUND GOROUTINE, AFTER THE OPERATOR'S CLICK ANSWERED
// 200: an unknown kind, an image that does not pin a version, an account list
// with no tokens behind it, an empty pool. And the armed-switch shape: claude-code
// settings with the kind not enabled are refused rather than ignored.
// validateSessionRuntimes refuses a MUSTER_CHIEF_SESSION_RUNTIMES entry that is
// not a session runtime or is listed twice, and claude-code while the
// claude-code kind is off (no chief could run such a session).
func (c config) validateSessionRuntimes() error {
	seen := map[string]bool{}
	for _, rt := range c.ChiefSessionRuntimes {
		if !slices.Contains(agents.SessionRuntimes, rt) {
			return fmt.Errorf("invalid %s entry %q: want a comma list of %s", envChiefSessionRuntimes, rt, strings.Join(agents.SessionRuntimes, ", "))
		}
		if seen[rt] {
			return fmt.Errorf("invalid %s: %q is listed twice", envChiefSessionRuntimes, rt)
		}
		seen[rt] = true
	}
	for _, rt := range []string{agents.SessionRuntimeClaudeCode, agents.SessionRuntimeOpencode} {
		// ccd runs both: an opencode session is a server beside the Claude
		// Code CLIs in a claude-code chief's pod.
		if seen[rt] && !c.claudeCodeEnabled() {
			return fmt.Errorf("invalid %s: it names %s, but %s does not enable %s, so no chief could run such a session",
				envChiefSessionRuntimes, rt, envAgentKinds, agents.KindClaudeCode)
		}
	}
	return nil
}

// opencodeSessionsInert is why MUSTER_CHIEF_SESSION_RUNTIMES's opencode
// cannot be offered — "" when it can, or is not named. ⚠ NOT A BOOT REFUSAL:
// the picker simply leaves OpenRouter out (internal/api opencodeOffered, the
// same predicate) and the boot banner says why, so a deployment can name the
// runtime before its key exists.
func (c config) opencodeSessionsInert() string {
	if !slices.Contains(c.ChiefSessionRuntimes, agents.SessionRuntimeOpencode) || c.ChiefSessions.On {
		return ""
	}
	return envChiefSessionsOpenRouter + " is not 1 (the chief sessions' OpenRouter spend door, with its own key " +
		envChiefSessionsKey + "), which every opencode session's model call goes through"
}

func (c config) validateKinds() error {
	seen := map[string]bool{}
	for _, k := range c.agentKinds() {
		if !agents.ValidKind(k) {
			return fmt.Errorf("invalid %s entry %q: want a comma list of %s", envAgentKinds, k, strings.Join(agents.Kinds, ", "))
		}
		if seen[k] {
			return fmt.Errorf("invalid %s: %q is listed twice", envAgentKinds, k)
		}
		seen[k] = true
	}
	if !seen[agents.KindGateway] {
		return fmt.Errorf("invalid %s %q: it must include %s — the supervisor and every agent "+
			"created before kinds existed are that kind, and the dispatch form defaults to it",
			envAgentKinds, strings.Join(c.AgentKinds, ","), agents.KindGateway)
	}
	// 🔴 THE NETWORK-POLICY SELECTOR IS REFUSED WHEREVER NOTHING WOULD RENDER IT,
	// AND THIS RUNS BEFORE THE KIND CHECKS BELOW ON PURPOSE. It has two ways to be
	// an armed switch — no confined kind (claude-code) is enabled, or one
	// is enabled on a driver that has no NetworkPolicies — and an operator who set
	// it believes their agents are confined to callers they named.
	if !c.agentNetworkPolicy() && (c.AgentNetpolFromNS != "" || c.AgentNetpolFromLabels != "") {
		return fmt.Errorf("%s or %s is set but nothing would render a NetworkPolicy from it: that needs %s to "+
			"include %s AND %s=%s (it is %s). Left set it would be an armed switch that does nothing — "+
			"agents you believe are confined, with no policy. Unset both, or enable the kind on that driver",
			envAgentNetpolFromNS, envAgentNetpolFromLabels, envAgentKinds, agents.KindClaudeCode,
			envAgentProvisioner, provisionerK8s, c.agentProvisioner())
	}
	if err := c.validateClaudeCodeKind(); err != nil {
		return err
	}
	// 🔴 THE KUBERNETES DRIVER WRITES A CONFINED AGENT'S NetworkPolicy BEFORE ITS
	// POD AND REFUSES THE AGENT WITHOUT IT — AND THE POLICY CANNOT BE RENDERED
	// WITHOUT KNOWING WHO MUSTER IS. The confined kinds' specs declare network
	// isolation unconditionally (agentspec.ClaudeCodeNetwork), so the driver has
	// to be given the selector. k8s.New refuses an empty one as well, at boot —
	// but in the driver's words (Config.NetworkPolicy.ControllerNamespace), which
	// name nothing an operator can set. Refused here first, naming both variables.
	if c.agentNetworkPolicy() {
		if c.AgentNetpolFromNS == "" || c.AgentNetpolFromLabels == "" {
			return fmt.Errorf("%s enables a confined kind (%s) on %s=%s but %s and %s are not both set (%s is %s, %s is %s): a "+
				"confined agent is created with a NetworkPolicy that admits connections from this server's own pods "+
				"and nothing else, and those two say which pods that is — the namespace this server runs in "+
				"and its pods' labels as key=value,key=value. There is no default: both are read off this "+
				"deployment's own pod template",
				envAgentKinds, agents.KindClaudeCode, envAgentProvisioner, provisionerK8s,
				envAgentNetpolFromNS, envAgentNetpolFromLabels,
				envAgentNetpolFromNS, presence(c.AgentNetpolFromNS),
				envAgentNetpolFromLabels, presence(c.AgentNetpolFromLabels))
		}
		if msgs := validation.IsDNS1123Label(c.AgentNetpolFromNS); len(msgs) > 0 {
			return fmt.Errorf("invalid %s %q: not a namespace name (%s)", envAgentNetpolFromNS,
				c.AgentNetpolFromNS, strings.Join(msgs, "; "))
		}
		if _, err := parsePodLabels(c.AgentNetpolFromLabels); err != nil {
			return fmt.Errorf("invalid %s %q: %v (want key=value,key=value — the labels on this server's own pods)",
				envAgentNetpolFromLabels, c.AgentNetpolFromLabels, err)
		}
	}
	return nil
}

// connectorStoreConfigured reports whether this deployment builds the
// AGENT-FACING connector store (Extensions.Connectors): a database to hold it,
// a key to seal its secrets, and the agent connect URL agents reach it on.
// The key without the URL builds only members' own credential store (buildApp
// keys that on the key alone); see validateConnectors.
func (c config) connectorStoreConfigured() bool {
	return c.Database != "" && len(c.ConnectorEncKey) > 0 && c.AgentConnectURL != ""
}

// ccPoolLimits is the account pool's limits: the configured values, with
// ccpool.DefaultCooldown where the cooldown is unset. An unset cap stays zero,
// which is NO cap: the per-account cap is opt-in.
func (c config) ccPoolLimits() ccpool.Limits {
	l := ccpool.DefaultLimits()
	if c.AgentCCCooldown != 0 {
		l.Cooldown = c.AgentCCCooldown
	}
	l.MaxConcurrentJobs = c.AgentCCMaxJobs
	return l
}

// validateClaudeCodeKind checks the claude-code kind's own settings: refused
// while the kind is off (an armed switch), required while it is on.
func (c config) validateClaudeCodeKind() error {
	if !c.claudeCodeEnabled() {
		if c.AgentCCBypassTasks {
			return fmt.Errorf("%s is on but %s does not include %s: there are no Claude Code task agents for it to "+
				"bypass permissions on, so it would be an armed switch that does nothing. Add %s to %s, or unset it",
				envAgentCCBypassTasks, envAgentKinds, agents.KindClaudeCode, agents.KindClaudeCode, envAgentKinds)
		}
		if c.AgentCCImage != "" || len(c.AgentCCAccountNames) > 0 || c.AgentCCStorage != "" || c.AgentCCEphemeral != "" {
			return fmt.Errorf("%s, %s, %s or %s is set but %s does not include %s: those settings would be "+
				"an armed switch that does nothing. Add %s to %s, or unset them",
				envAgentCCImage, envAgentCCAccounts, envAgentCCStorage, envAgentCCEphemeral, envAgentKinds, agents.KindClaudeCode,
				agents.KindClaudeCode, envAgentKinds)
		}
		if c.AgentCCCooldown != 0 || c.AgentCCMaxJobs != 0 {
			return fmt.Errorf("%s or %s is set but %s does not include %s: there is no Claude account pool for "+
				"them to limit. Add %s to %s, or unset them", envAgentCCCooldown, envAgentCCMaxJobs, envAgentKinds,
				agents.KindClaudeCode, agents.KindClaudeCode, envAgentKinds)
		}
		if c.AgentCCFailoverOff {
			return fmt.Errorf("%s=off is set but %s does not include %s: there are no Claude accounts to fail "+
				"over between. Add %s to %s, or unset it", envAgentCCFailover, envAgentKinds, agents.KindClaudeCode,
				agents.KindClaudeCode, envAgentKinds)
		}
		if len(c.AgentCCBypassPools) > 0 {
			return fmt.Errorf("%s is set but %s does not include %s: there are no Claude Code job lanes for it to "+
				"bypass permissions on, so it would be an armed switch that does nothing. Add %s to %s, or unset it",
				envAgentCCBypassPools, envAgentKinds, agents.KindClaudeCode, agents.KindClaudeCode, envAgentKinds)
		}
		if len(c.AgentCCPoolDeployKeys) > 0 || c.AgentCCPoolDeployKeysErr != nil {
			return fmt.Errorf("%s is set but %s does not include %s: there are no worker pools for it to give a "+
				"deploy key. Add %s to %s, or unset it", envAgentCCPoolDeployKeys, envAgentKinds, agents.KindClaudeCode,
				agents.KindClaudeCode, envAgentKinds)
		}
		if len(c.AgentCCEgressLockedPools) > 0 {
			return fmt.Errorf("%s is set but %s does not include %s: there are no worker pools for it to lock. "+
				"Add %s to %s, or unset it", envAgentCCEgressLockedPools, envAgentKinds, agents.KindClaudeCode,
				agents.KindClaudeCode, envAgentKinds)
		}
		return nil
	}
	if c.AgentCCPoolDeployKeysErr != nil {
		return c.AgentCCPoolDeployKeysErr
	}
	for _, p := range c.AgentCCEgressLockedPools {
		if !agents.ValidWorkerPool(p) {
			return fmt.Errorf("invalid %s entry %q: a worker pool name is 1-63 of [a-z0-9-], starting with a "+
				"letter or digit", envAgentCCEgressLockedPools, p)
		}
	}
	// 🔴 A LOCKED POOL'S NAME IS A LABEL VALUE (muster.agent/pool). A pool name
	// may end in "-", which a label value may not, and the apiserver would then
	// refuse every object of such a worker with 422 at dispatch. Refused here,
	// naming the variable that locks it.
	for _, l := range []struct {
		env   string
		pools []string
	}{
		{envAgentCCEgressLockedPools, c.AgentCCEgressLockedPools},
		{envAgentCCPoolDeployKeys, slices.Sorted(maps.Keys(c.AgentCCPoolDeployKeys))},
	} {
		for _, p := range l.pools {
			if msgs := validation.IsValidLabelValue(p); len(msgs) > 0 {
				return fmt.Errorf("invalid %s entry %q: the pool is egress-locked and its name is the value of the "+
					"pod label %s, but it is not a valid label value (%s); rename the pool (it must also end with a "+
					"letter or digit)", l.env, p, agentspec.LabelPool, strings.Join(msgs, "; "))
			}
		}
	}
	for _, p := range c.AgentCCBypassPools {
		if !agents.ValidWorkerPool(p) {
			return fmt.Errorf("invalid %s entry %q: a worker pool name is 1-63 of [a-z0-9-], starting with a "+
				"letter or digit", envAgentCCBypassPools, p)
		}
	}
	if c.agentProvisioner() == provisionerNone {
		return fmt.Errorf("%s includes %s but %s=%s: a kind is something a DRIVER provisions, so there is "+
			"nothing to build it with", envAgentKinds, agents.KindClaudeCode, envAgentProvisioner, provisionerNone)
	}
	if c.AgentCCImage == "" {
		return fmt.Errorf("%s includes %s but %s is not set: there is no default image (a reference names "+
			"a registry, which is installation state)", envAgentKinds, agents.KindClaudeCode, envAgentCCImage)
	}
	if !imagePinned(c.AgentCCImage) {
		return fmt.Errorf("invalid %s %q: it must pin a tag or a digest — the image carries a pinned CLI and "+
			"ccd's wire contract, and an unpinned reference lets two agents run different ones", envAgentCCImage, c.AgentCCImage)
	}
	if c.AgentCCStorage != "" {
		if _, err := resource.ParseQuantity(c.AgentCCStorage); err != nil {
			return fmt.Errorf("invalid %s %q: %v (want a Kubernetes quantity, e.g. 10Gi)", envAgentCCStorage, c.AgentCCStorage, err)
		}
	}
	if c.AgentCCEphemeral != "" {
		if q, err := resource.ParseQuantity(c.AgentCCEphemeral); err != nil || q.Sign() < 0 {
			return fmt.Errorf("invalid %s %q: want a Kubernetes quantity, e.g. 20Gi, or 0 for none", envAgentCCEphemeral, c.AgentCCEphemeral)
		}
	}
	if len(c.AgentCCAccountNames) == 0 {
		return fmt.Errorf("%s includes %s but %s names no account: the setup-token pool is EMPTY, so every "+
			"claude-code dispatch would build a pod with no credential", envAgentKinds, agents.KindClaudeCode, envAgentCCAccounts)
	}
	names := map[string]bool{}
	for _, name := range c.AgentCCAccountNames {
		if !ccpool.ValidName(name) {
			return fmt.Errorf("invalid %s entry %q: an account name is 1-32 of [a-z0-9-], not starting or "+
				"ending with '-'", envAgentCCAccounts, name)
		}
		if names[name] {
			return fmt.Errorf("invalid %s: account %q is listed twice", envAgentCCAccounts, name)
		}
		names[name] = true
		if c.AgentCCTokens[name] == "" {
			return fmt.Errorf("%s names account %q but %s%s is not set: an account with no token is a pod "+
				"that cannot answer one turn", envAgentCCAccounts, name, envAgentCCTokenPrefix, ccpool.EnvSuffix(name))
		}
	}
	return nil
}

// imagePinned reports whether an image reference names a digest or a tag (a ':'
// after the last '/').
func imagePinned(ref string) bool {
	if strings.Contains(ref, "@") {
		return true
	}
	slash := strings.LastIndex(ref, "/")
	return strings.Contains(ref[slash+1:], ":")
}

// osGetenv is os.Getenv as a value, so main() can hand loadConfig the real
// environment and tests can hand it a map.
func osGetenv(name string) string { return os.Getenv(name) }

// minAgentReapStoppedAfter is the shortest stopped window accepted. The reaper
// DESTROYS what it selects, so a value meant as days but written as minutes
// ("14m") is refused at boot rather than destroying every stopped agent on the
// next sweep.
const minAgentReapStoppedAfter = time.Hour

// parseAgentReapStoppedAfter reads MUSTER_AGENT_REAP_STOPPED_AFTER: unset is
// api.DefaultAgentReapStoppedAfter, "0" or "off" is 0 (the reaper is off), and
// anything else must be a Go duration of at least minAgentReapStoppedAfter.
func parseAgentReapStoppedAfter(raw string) (time.Duration, error) {
	v := strings.TrimSpace(raw)
	switch strings.ToLower(v) {
	case "":
		return api.DefaultAgentReapStoppedAfter, nil
	case "0", "off":
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w (want a Go duration, e.g. 336h, or 0/off)", envAgentReapStoppedAfter, v, err)
	}
	if d < minAgentReapStoppedAfter {
		return 0, fmt.Errorf("invalid %s %q: must be at least %s (or 0/off to turn the reaper off)", envAgentReapStoppedAfter, v, minAgentReapStoppedAfter)
	}
	return d, nil
}

// minHookTokenLen is the shortest MUSTER_HOOK_TOKEN muster boots with — the same
// floor as MUSTER_UI_PASSWORD's (api.minUIPasswordLen).
const minHookTokenLen = 12

// hookTokenPlaceholder is deploy/.env.example's placeholder value.
const hookTokenPlaceholder = "CHANGE-ME"

// hookTokenRefusal is why a SET MUSTER_HOOK_TOKEN is refused at boot, or "".
//
// 🔴 THE HOOK TOKEN ACTS AS USER 1, THE ADMIN, ON EVERY MACHINE ROUTE. The
// public deploy/.env.example ships it as CHANGE-ME, and before this check a
// stack whose operator filled in the UI password but missed this line came up
// healthy with a world-known admin bearer (measured: `Bearer CHANGE-ME` answered
// 200 on /api/tasks). MUSTER_UI_PASSWORD's placeholder was already refused (the
// web tier fails closed); this is the same rule for the machine tier, applied
// at boot because a machine credential has no page on which to explain itself.
//
// UNSET is refused too, in every mode, by validateListeners (one refusal for
// both modes, which says how to make a value).
func hookTokenRefusal(token string) string {
	switch {
	case token == "":
		return ""
	case strings.EqualFold(strings.TrimSpace(token), hookTokenPlaceholder):
		return fmt.Sprintf("%s is the placeholder %q from .env.example: it is the admin credential "+
			"of every machine route, and that value is public. Set it to a secret (openssl rand -hex 32)",
			envHookToken, hookTokenPlaceholder)
	case len(token) < minHookTokenLen:
		return fmt.Sprintf("%s is shorter than %d characters: it is the admin credential of every "+
			"machine route. Set it to a secret (openssl rand -hex 32)", envHookToken, minHookTokenLen)
	}
	return ""
}

// parseMorningReportTZ is the morning report's schedule from
// MUSTER_MORNING_REPORT_TZ (an IANA zone). Unset, it is the server's local zone
// (time.Local: the TZ variable, else /etc/localtime, else UTC — a container with
// neither runs it at 08:00 UTC). Read whether or not the report is on, so a bad
// value is refused at boot before anyone turns it on.
func parseMorningReportTZ(tz string) (morning.Schedule, error) {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return morning.In(time.Local), nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return morning.Schedule{}, fmt.Errorf("invalid %s %q: want an IANA time zone such as Europe/Berlin", envMorningReportTZ, tz)
	}
	return morning.In(loc), nil
}

// The bounds of MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS other than 0 (off).
//
// minChiefPrimaryRolloverTokens: below it a chief's primary would be rolled
// after only a few deliveries (its own instructions and tools are tens of
// thousands of tokens before any conversation), which is churn, not a guard.
// maxChiefPrimaryRolloverTokens: the largest context window muster's own
// table knows (agents.ClaudeContextWindow, 1M); a threshold above it could
// never be reached, so it is refused as the typo it most likely is (an extra
// zero) rather than silently doing nothing.
const (
	minChiefPrimaryRolloverTokens = 50_000
	maxChiefPrimaryRolloverTokens = 1_000_000
)

// parseChiefPrimaryRollover reads MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS: unset
// is api.DefaultChiefPrimaryRolloverTokens, 0 turns the rollover off, and
// anything but 0 or a whole number from minChiefPrimaryRolloverTokens to
// maxChiefPrimaryRolloverTokens refuses to boot.
func parseChiefPrimaryRollover(getenv func(string) string) (int64, error) {
	v := strings.TrimSpace(getenv(envChiefPrimaryRolloverTokens))
	if v == "" {
		return api.DefaultChiefPrimaryRolloverTokens, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || (n != 0 && (n < minChiefPrimaryRolloverTokens || n > maxChiefPrimaryRolloverTokens)) {
		return 0, fmt.Errorf("invalid %s %q: want 0 (off) or a whole number of tokens from %d to %d", envChiefPrimaryRolloverTokens, v,
			minChiefPrimaryRolloverTokens, maxChiefPrimaryRolloverTokens)
	}
	return n, nil
}

// defaultAgentCCEphemeral is a claude-code agent container's ephemeral-storage
// request and limit when MUSTER_AGENT_CC_EPHEMERAL_STORAGE is unset: room for
// a few toolchains in the image's Nix store and their caches, beside the
// separate /data volume.
const defaultAgentCCEphemeral = "20Gi"

// agentCCEphemeral is the configured ephemeral-storage quantity: the default
// when unset, "" (none) for any zero quantity ("0", "0Gi"), else the value.
// validateClaudeCodeKind has already refused one that does not parse.
func (c config) agentCCEphemeral() string {
	v := c.AgentCCEphemeral
	if v == "" {
		return defaultAgentCCEphemeral
	}
	if q, err := resource.ParseQuantity(v); err == nil && q.IsZero() {
		return ""
	}
	return v
}
