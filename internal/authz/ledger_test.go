package authz

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// There are exactly four ways to put a Principal on a context: authz.System,
// authz.WithPrincipal, authz.Operator, and internal/api's (*Server).admit, which
// wraps the second. (The key is unexported — see the package doc — so there is
// no fifth.) Which code may reach each is pinned here as a ledger over the
// module's non-test source, and authz's own exported surface is pinned too,
// so a new alias for one of them cannot appear unlisted.
//
// 🔴 REFERENCES ARE RESOLVED BY THE TYPE CHECKER, NOT BY SPELLING. An earlier
// version matched `<import name>.System` in a syntax tree, and three shapes
// walked straight past it with every guard green: a dot-import calling bare
// `System(ctx)`; `var admitFn = (*Server).admit` at PACKAGE level, called from
// a handler; and `var Everyone = System` inside authz itself, which was never
// scanned. Here every package in the module (authz included) is type-checked
// from source and every identifier whose types.Info.Uses object IS one of the
// three functions is attributed to its enclosing top-level declaration — a
// FuncDecl, or the var/const a package-level initializer belongs to — so all
// three shapes land as an unlisted site. TestTheLedgerSeesEveryBypassShape
// type-checks each shape and demands it be seen.
//
// 🔴 EACH LEDGER IS SET EQUALITY. A new site fails (a handler minting its own
// principal, a request path reading every user's rows through System), and so
// does a vanished one (a loop that stopped calling System reads an empty board
// under row-level security; a wrapper that stopped calling admit hands its handler nothing).
//
// ⚠ SCOPE: the default build plus `-tags e2eterm` (the only build tag on any
// non-test file in this module, measured when this was written). A file behind
// some OTHER tag is not compiled by either pass and therefore not scanned.

const (
	modulePath = "github.com/ZacxDev/muster"
	authzPath  = modulePath + "/internal/authz"
	apiPath    = modulePath + "/internal/api"
)

// Each ledger entry is "<dir relative to the module>.<decl>".
var (
	// systemLedger: the background loops, which act for every user.
	//
	// ⚠ NOT LISTED, BECAUSE THERE IS NO LOOP TO LIST: ccpool's selection (it
	// runs inside a dispatch request; its one System site, markScope, is the
	// shared pool's marks, listed below), a GitHub mirror (none exists), and a reconciler (agents/reconcile.go is a pure decision table
	// that agentstatus drives).
	//
	// Accounts PR 3a added the two non-loop sites, each reading ONE row with
	// no principal to take its scope from, and handing nothing read on to a
	// caller:
	//   - agentByToken: the per-agent doors' token lookup. It is how the
	//     request's owner is LEARNED, so it cannot run as that owner; under
	//     row-level security with no principal it would see no rows and every
	//     agent door would 401.
	//   - notifyAgentRunning: BroadcastAgentChanged's status hook, which is
	//     handed only an agent name (by request handlers and loops alike) and
	//     re-reads the row to decide whether to push.
	//
	// Accounts PR 3b added two more, each reading one value of one row:
	//   - agentOwner: the agent-named SSE nudge (BroadcastAgentChanged) is
	//     handed only a NAME, by loops with no principal; the owner the event
	//     reaches is read here.
	//   - accountOfChecked (and roleOf through principalFor): the request principal's ROLE, kind and team memberships, read inside the wrappers before
	//     the principal it completes exists (as agentByToken learns the owner).
	systemLedger = []string{
		// `muster-server mirror token create <host> --team <id>` (team sharing
		// 2b.2): a TEAM host token, minted from the server's shell — which can
		// already do anything — with the team's audit row in the same
		// transaction; it mints only for an id that names a team.
		"internal/cmd/server.mirrorCreateTeamToken",
		// The feature registry's one boolean, at boot (officers O-B round 0):
		// is any live plugin bound to an officer, deployment-wide. It reads
		// EXISTS and hands on nothing else.
		"internal/cmd/server.pluginsBoundAtBoot",
		"internal/agentkickoff.(*Deliverer).Run",
		"internal/agentstatus.(*Promoter).Run",
		"internal/api.(*Server).RunTaskReap",
		"internal/api.(*Server).RunTaskRetention",
		// The content-media sweep (content_media_sweep.go): one System read
		// of the content entries, across owners, whose bound media no post
		// can need any more (plugins ContentMediaToPurge), then each one's
		// objects deleted and its row marked. Nothing read is handed on.
		"internal/api.(*Server).sweepContentMedia",
		"internal/api.(*Server).agentByToken",
		// The content-author launch token's lookup (migration 0245,
		// content_policies.go requireContentAuthor): agentByToken's shape for
		// a host hand-off session — the token names one host_dispatches row,
		// and that row's owner is who the request acts as, so it is LEARNED
		// here and cannot be read as that owner. Only the row's owner,
		// dispatch, host and task are handed on.
		"internal/api.(*Server).contentAuthorByToken",
		"internal/api.(*Server).agentOwner",
		"internal/api.(*Server).notifyAgentRunning",
		// The outcome tracker (agent_outcome.go): a turn's end, a work report or a
		// task's status records the agent's OWN row's outcome — from a request or
		// from the kickoff deliverer alike — and its sweep (agent_watchdog.go) acts
		// for every owner. Nothing read under System is returned to a caller.
		"internal/api.(*Server).AgentWatchdogPass",
		// Idle agents sleep, and wake (agent_sleep.go, agent_wake.go): the loop
		// reads every owner's agents and waiting rows. Each agent is stopped and
		// started, each message sent and each waiting start made AS ITS OWNER
		// (reapPrincipal, attentionPrincipal); nothing read under System is
		// returned to a caller.
		"internal/api.(*Server).RunAgentSleep",
		// The chief's automatic primary rollover (chief_primary_rollover.go):
		// one System read of every agent, kept to the owners of the rows
		// labelled chief. Each owner's chief is then resolved and rolled AS
		// THAT OWNER (attentionPrincipal, chiefAgent); nothing read under
		// System is returned to a caller.
		"internal/api.(*Server).ChiefPrimaryRolloverPass",
		"internal/api.outcomeCtx",
		// The chief on a host's sweep (chief_host_turns.go, three components
		// PR 5b; MUSTER_CHIEF_RUNTIME=host only): one read of which owners
		// chose a machine (chiefpref HostChiefs: owner id and host name, and
		// it refuses any context but one that sees every row). Each owner is
		// then reconciled as THAT owner (hostDispatchPrincipal); nothing read
		// under System is handed on.
		"internal/api.(*Server).sweepHostChiefs",
		"internal/api.(*Server).accountOfChecked", // principalFor (and roleOf through it): role, kind and team memberships
		// Team sharing phase 4 (slice 4.3): moving one of a person's tasks into
		// a team rewrites owner_id on the task and its children, which only the
		// system scope may (0127's owner_fixed). handleTaskMove checks the caller
		// owns the task and operates in the team, then hands notes.MoveToTeam
		// the system scope; the store re-checks the owner under the row lock and
		// hands nothing read back.
		"internal/api.(*Server).handleTaskMove",
		// Bring-your-own credentials: whose model-provider credentials an
		// OWNER's agents run on is decided by that owner's ROLE, and the pod-spec
		// path asks it from loops with no principal (and a member's principal
		// cannot read another user's row). It reads one role and returns one
		// boolean; every failure answers "the owner's own credentials".
		"internal/credentials.(*Plane).usesEnvironment",
		// Team sharing phase 4 acceptance fix: a rate limit is a property of
		// the ACCOUNT. The admin and every team on the server pool run on the
		// same environment accounts, so the pool's marks are kept once, under
		// the operator, and a team acting as itself reads and writes them
		// there (row-level security would otherwise hide the admin's marks,
		// and a team's first agent was placed on an exhausted account). Every
		// marks query names the owner, so this reaches only the pool's marks
		// rows (account health: timestamp, limit message, token fingerprint),
		// and only for an owner the Source puts on the shared pool.
		"internal/ccpool.(*Pool).markScope",
		// The Claude account usage poller (team sharing phase 4, round 0): it
		// reads the server pool's accounts as the pool's OWNER, which is
		// derived (credentials.Plane.EnvPoolOwner: the lowest-id enabled
		// admin) rather than fixed at user 1, so no fixed principal is its own.
		// Every usage-store and marks query names that owner, so the system
		// scope reaches the pool owner's readings and marks and nobody else's.
		"internal/ccusage.(*Poller).Run",
		// The mirror plugin's token lookup and its 30 s recheck: a host's token
		// must be found by its hash before anyone is known (mirror_tokens is
		// under RLS). What it yields — the token's owner — scopes everything after.
		// authenticate is that lookup, shared by /mirror/connect (ServeConnect)
		// and the AskUserQuestion hook's door (AuthenticateHost).
		"internal/mirror.(*Service).authenticate",
		"internal/mirror.(*Service).watchToken",
		// The spawning-host mark (mirror_tokens.spawned_at): written, before
		// the welcome, on the token THIS connection authenticated with (its
		// id, from authenticate above), one column, by id. Like the lookup it
		// follows, it runs before any principal is known.
		"internal/mirror.(*Service).markSpawned",
		// Accounts PR 4: the account store (users, invites). Both tables are
		// under FORCE row-level security (0009), and every query there (except
		// Role, which roleOf above calls under System) is how a request LEARNS
		// its user (a token's sub → users row) or runs for an anonymous
		// claim-link visitor — there is no principal to run as yet. One helper,
		// so the whole package is this one site.
		"internal/users.sys",
		// Instance branding (migration 0105): the server's ONE row, which no user
		// owns. instance_branding is under FORCE row-level security with a
		// scope_all policy only, so it is read as the system (Load: the sign-in
		// page and the public /brand/ images have no user at all) and written as
		// the system (Apply) only after Apply has checked the caller is an admin.
		// Nothing per-user is read or handed on.
		"internal/branding.(*PG).Load",
		"internal/branding.(*PG).Apply",
		// The usage ping's install id (migration 0200): the server's ONE row,
		// owned by no user, under FORCE row-level security with a scope_all
		// policy only. Read and written by the heartbeat's background loop,
		// which has no user; nothing per-user is read or handed on.
		"internal/usageping.(*PG).Load",
		"internal/usageping.(*PG).MarkSent",
		// The one-update-at-a-time lock (internal/updatelock): instance-wide
		// state in audit_log (the muster.update.* rows), read and appended by
		// an ADMIN's update start and Cancel (internal/api updates.go,
		// requireAdminRole). audit_log's self_read shows a person only their
		// own rows, and the lock must see every admin's run; like the
		// branding row above, it runs in the system scope through ONE
		// package helper, on its own rows only (object muster-update).
		"internal/updatelock.sys",
		// Accounts PR 6: a personal API token's lookup by hash. Like
		// agentByToken, it is how the request's user is LEARNED (api_tokens is
		// under FORCE RLS); only the row's user_id is handed on.
		"internal/api.(*Server).apiTokenUser",
		// Browser flows (0012): a RUNNER token's lookup by hash. Like
		// apiTokenUser, it is how the request's owner is LEARNED
		// (flow_runner_tokens is under FORCE RLS); only the row's owner and
		// host are handed on.
		"internal/api.(*Server).runnerTokenFor",
		// Plugins (0015): a PLUGIN token's lookup by hash, the same shape as
		// runnerTokenFor (plugins is under FORCE RLS); only the row's owner and
		// the plugin's own record are handed on.
		"internal/api.(*Server).pluginFor",
		// The mirrored sessions' MCP door (POST /mirror/mcp): a MIRROR token's
		// lookup by hash (mirror_tokens is under FORCE RLS), the same shape as
		// pluginFor; only the token's owner and host are handed on.
		"internal/api.(*Server).mirrorHostFor",
		// The send queue (migration 0019): the dispatcher's one helper. It reads
		// every owner's next queued message and moves rows between states; each
		// message is then probed and delivered as its own owner
		// (withPrincipalLedger's queuedPrincipal), never under System.
		"internal/sendqueue.sys",
		// The chief's stall nudges (migration 0064): the store's one helper. It
		// lists the owners the sweep visits, counts every owner's nudges for the
		// global hourly cap and reads the live decisions still in flight; each
		// decision is then acted on as its own owner (attentionPrincipal).
		"internal/chiefnudge.sys",
		// Managed sessions (migration 0272): which owners the sweep visits —
		// ids only (managed.PG.Owners); each session is then read, judged and
		// sent to as its own owner (attentionPrincipal).
		"internal/managed.sys",
		// The morning report (migration 0161): which owners get one — enabled
		// persons' ids only (morning.PG.Owners); each report is then built and
		// stored as its own owner (attentionPrincipal).
		"internal/morning.(*PG).Owners",
		// muster-native Web Push (migration 0013): the push store's one helper.
		// A send runs from hooks and loops with no request; a CLAIM must see
		// another user's row to move a shared device; a logout has already
		// ended its session. Every query through it filters on an explicit owner
		// (or a row handle carrying one) — see internal/push.Store.
		"internal/push.sys",
		// Paired devices (migration 0039): the device store's one helper. Two
		// lookups run through it, each how a request's owner is LEARNED by a
		// hash — redeeming a pairing code (the public pairing route, no
		// principal) and authenticating a device credential (devices and
		// device_pairing_codes are under FORCE RLS). Only the row's owner and
		// the device record are handed on.
		"internal/devices.sys",
		// Sign in with the muster app (migration 0174): signin_requests has no
		// owner (a request is anonymous until a phone approves it) and is under
		// FORCE RLS with a scope_all policy only, so every read and write is the
		// system's. Each is keyed by the hash of a secret the caller holds — the
		// QR code, or the requesting browser's binding cookie — and hands on one
		// row's state and details, never a list.
		"internal/signinreq.sys",
		// Session focus (migration 0020): which owners have anything to refresh
		// (focus.PGStore.Owners — owner ids only; the refresher and the retention
		// sweep then act as each owner, withPrincipalLedger's focusPrincipal), and
		// the retention delete across every owner (focus.PGStore.PruneAll — a
		// delete by age that returns only a count).
		"internal/focus.sys",
		// Session routing (migration 0021): the timeout sweep's read of which
		// routes are past their deadline (ids and owners only); each is then
		// timed out as its owner (withPrincipalLedger's routePrincipal).
		"internal/plugins.(*PGStore).ExpiredRoutes",
		// A chief's approved plugin instruction sections (migration 0141),
		// read while the provisioner builds the chief's spec — from loops and
		// requests alike, with no principal that is the chief's owner (the
		// shape of credentials.Plane.usesEnvironment). Every query names the
		// owner on both tables; only the rendered name, date and text are
		// handed on.
		"internal/plugins.(*PGStore).ApprovedChiefSections",
		// The host-dispatch sweep's owners: every owner with an open host
		// dispatch, then each is acted on as that owner (ViaHostDispatch).
		"internal/plugins.(*PGStore).HostDispatchOwners",
		// …and its read of every route still routed with a paste row (ids,
		// owners, targets, row ids), so a cancelled row or a vanished window
		// ends the route early; each is read and failed as its owner.
		"internal/plugins.(*PGStore).RoutedPastes",
		// File attachments (migration 0024): a signed link's read of ONE row by
		// its public id (uploads.PGStore.LinkTarget), made only after the link's
		// HMAC and expiry have been verified — the link is the credential, and
		// there is no principal to run as. Only what serving the file needs is
		// handed on (its key, type, name, and whether it was revoked).
		"internal/uploads.sys",
		// Shareable pages (migration 0116): a share link's read of ONE live
		// link by the sha256 of the presented token (pages.PGStore.LinkByToken)
		// — the link is the credential, and its row names the owner the
		// request then acts as (authz.ViaPageLink). Only the link row is
		// handed on.
		"internal/pages.sys",
		// A mirrored session's share links (migration 0211): a link's read of
		// ONE live link by the sha256 of the presented token
		// (sessionshare.PGStore.ByToken) — the link is the credential, and its
		// row names the owner the request then acts as (authz.ViaSessionLink);
		// and a link's end, recorded when muster saw its window close
		// (PGStore.End: by id, the audit row the owner's).
		"internal/sessionshare.sys",
		// A preview's chat token (migration 0228): the token's one lookup by
		// the sha256 of the presented token — the token is the credential, and
		// its row names the owner the request then acts as
		// (authz.ViaPreviewChat). Only the token row is handed on.
		"internal/api.(*Server).requirePreviewChatToken",
		// A session share's previews (migration 0213): the owner's live viewer
		// plugins read, and a share hand-off minted ON the owner's plugin, for
		// a holder who is not the owner (anonymous, or a guest who owns
		// nothing) — after internal/api read the share live and as the owner's.
		// Only the plugin rows and the code are handed on.
		"internal/plugins.(*PGStore).MintShareHandoff",
		"internal/plugins.(*PGStore).ViewerPluginsOf",
		// The attention queue (migration 0023): the expiry sweep moves every
		// owner's lapsed asks and hands each back with its owner, whose devices
		// alone are then told (attention.PGStore.ExpireDue's one helper) — and,
		// migration 0031, the answer-delivery sweep's two reads of every owner's
		// owed/lapsed deliveries (DueDeliveries, RecoverDeliveries), each row
		// handed back with its owner and delivered under THAT owner's principal.
		"internal/attention.sys",
		// Session wakes (migration 0177): the attention sweep's reads of every
		// owner's owed and in-flight wakes (Due) and of every owner's approved
		// drafts that settled without their outcome line (DraftOutcomesOwed;
		// ids and owners only), each handed back with its owner and delivered
		// under THAT owner's principal (internal/api session_wake.go).
		"internal/sessionwake.(*PGStore).Due",
		// An officer's task hand-offs (migration 0208): the attention sweep
		// retires every owner's undeliverable ones and reads a FAIR page of
		// every owner's due ones (ids, owners, tasks; the why is the
		// officer's own line), each then put to THAT owner's chief as that
		// owner (internal/api officer_task_handoff.go).
		"internal/officers/builtin.(*Store).HandoffsDue",
		"internal/sessionwake.(*PGStore).DraftOutcomesOwed",
		// …and (migration 0178) every owner's approved OFFICER drafts whose
		// retry chain ended without its outcome line (OfficerOutcomesOwed; ids,
		// owners, attempt and status only), each filed under THAT owner's
		// principal (internal/api session_wake_requests.go).
		"internal/sessionwake.(*PGStore).OfficerOutcomesOwed",
		// …and its draft half: every owner's PENDING reply drafts (ids, owners,
		// deadlines; no body), read once per process so a notification shown
		// before a restart is still withdrawn when its draft expires.
		"internal/plugins.(*PGStore).PendingDrafts",
		// …and every owner's drafts whose plugin check is past its deadline
		// (ids and owners only), each then lapsed as THAT owner (ViaAttention).
		"internal/plugins.(*PGStore).DraftChecksDue",
		// …and its unrouted-message half (migration 0051): every owner's
		// delivered messages the chief has not dispositioned past the delay, and
		// every owner's open ask raised for a message dispositioned since — each
		// row handed back with its owner, then raised or cancelled as THAT owner.
		"internal/plugins.(*PGStore).UnroutedDue",
		"internal/plugins.(*PGStore).UnroutedAsksToClose",
		// …and every owner's messages the chief's turn dropped, each handed back to
		// its chief, or put in front of its owner, as THAT owner (internal/api
		// dropped_messages.go).
		"internal/plugins.(*PGStore).DroppedMessages",
		// …the deliveries a server that died left behind, each settled as THAT owner,
		// and which owners' devices are owed word of a dropped message (ids only), each
		// then told as THAT owner.
		"internal/plugins.(*PGStore).AbandonedDeliveries",
		"internal/plugins.(*PGStore).DropPushesOwed",
		// …and every owner's assigned task events the chief took and did nothing
		// with, each put in front of THAT owner (internal/api task_turn_ended.go).
		"internal/plugins.(*PGStore).UnansweredTaskEvents",
		// …every owner's assigned task left with only an expired card (owner, ask
		// and task ids), each then reopened as THAT owner (internal/api
		// task_cards.go).
		"internal/plugins.(*PGStore).LapsedTaskCards",
		// …and every owner's assigned task whose card asking to approve a start
		// lapsed (the same ids), each then put in front of THAT owner
		// (internal/api start_card_return.go); and the same read for one task of
		// the principal's own, so what they are told is what the sweep does.
		"internal/plugins.(*PGStore).lapsedTaskStarts",
		// …and its held-dispatch half: every owner's CARD hold that lapsed unused
		// while its card is still open (owners, hold and ask ids, request keys;
		// no detail), each card then withdrawn — and its chief told — as THAT
		// owner (internal/api withdrawLapsedHoldCards).
		"internal/plugins.(*PGStore).LapsedCardHolds",
		// …and its expired-pairing half (migration 0192): every owner's PENDING
		// pairing requests past their expiry whose push is still out, claimed
		// once each (push_withdrawn_at; ids and owners only) — a sweep across
		// owners with no request principal, as PendingDrafts is; each push is
		// then withdrawn to THAT owner (internal/api withdrawExpiredPairs). An
		// owner scope cannot work: the sweep does not know the owners until it
		// reads them, and a pairing expiry is never stored as a state change.
		"internal/plugins.(*PGStore).TakeExpiredPairs",
		// Task claims (migration 0111): the claim sweep's read of every owner's
		// live session claims (owner, task, session, host — no text); each is
		// then judged against THAT owner's hosts and released as that owner
		// (internal/api ReleaseEndedClaims).
		"internal/api.(*Server).ReleaseEndedClaims",
		// The built-in officer store (#503 slices 6-7): the Attention sweep
		// reads every owner's waiting asks and due escalations (ids, the
		// officer, the item's kind/subject/summary for an escalation's text):
		// an ask is settled as its owner, an escalation is raised in Attention
		// as its recipient, and the item's own escalation bookkeeping
		// (NoticeRaised/NoticeAbandoned/SettleEscalation, one row each) is
		// written in the system scope, since the recipient need not own it.
		// (An officer's escalate_to is no longer checked here: escalationRefusal
		// reads the reach through the users store's MyTeams/TeamMembers, whose
		// own System is users.sys below — round 1 of O-C, Q1.)
		"internal/api.(*Server).SweepOfficerAttention",
		// …the declared-officer roster loader, which reads every owner's
		// DB-declared officer rows (the runtime fields, no charter) to run each
		// as its owner — as the scheduler below reads every owner's due
		// schedules.
		"internal/api.(*Server).loadDeclaredRoster",
		// …and its slug allocator, which asks whether an instance agent of a
		// candidate slug exists for ANY owner (an agent name is global), so
		// an orphan is never adopted by a new officer (round 0's F2): it
		// answers only taken or not.
		"internal/api.(*Server).slugHasAgents",
		// …and its scheduler (#503 slice 8): FireDue reads every owner's due
		// schedules and fires each with a compare-and-set, inserting the item
		// with that schedule's own owner_id.
		"internal/api.(*Server).RunOfficerScheduler",
		// …and its charter summaries (charter_summary.go, migration 0194):
		// the pass claims every owner's types whose charter has no summary
		// for its version, and writes each one's summary (or error) on that
		// type's own row; the model is called acting as the type's owner
		// (officerPrincipal), on that owner's key.
		"internal/api.(*Server).charterSummaryPass",
		// Plugin pairing (plugin_pairing.go, migration 0122): the
		// unauthenticated request has nobody signed in, so the owner it names
		// is LEARNED under System (as pluginFor learns a token's owner), and the
		// request — or a decoy — is written naming that owner; the poll finds
		// the request by its public id under System to learn whose it is, then
		// mints acting AS that owner (the WithPrincipal ledger below).
		"internal/api.(*Server).handlePairRequest",
		"internal/plugins.(*PGStore).RedeemPair",
		// SERVER-INSTALLED APP PLUGINS (migration 0172, core PR 1h): a server
		// app's row has NO OWNER, so row-level security shows it to no
		// principal and every read of it is an explicit System read keyed on
		// the app's own id. The hand-off mint's server arm (the code row is
		// written naming the minting PERSON, taken from the request first) and
		// fork 9's "does a live server app already have this entry URL" read
		// (on its own connection, or the person's RLS would see none and allow
		// every mint); the redeem (the code is how the person is LEARNED, as
		// the token is in pluginFor; the grant written naming that person);
		// THE gate LiveServerGrants (one statement over the app's grant rows,
		// keyed on the authenticated app's id, answering subjects and the
		// person each names); the admin's install, rotate and uninstall (a row
		// with no owner, audited as the actor); and a person's Hide/Show
		// (the grant row written naming the principal's own id).
		"internal/plugins.(*PGStore).mintServerHandoff",
		"internal/plugins.(*PGStore).serverAppAtEntry",
		"internal/plugins.(*PGStore).RedeemServerHandoff",
		"internal/plugins.(*PGStore).LiveServerGrants",
		"internal/plugins.(*PGStore).InstallServerApp",
		"internal/plugins.(*PGStore).RotateServerApp",
		"internal/plugins.(*PGStore).UninstallServerApp",
		"internal/plugins.(*PGStore).SetServerAppHidden",
		// …and its lists (core PR 1h.2): an admin's /admin/apps and the
		// CLI's list (every live server app, and its grants' subjects for the
		// live count THE gate makes), a person's tabs (live server apps that
		// person has not hidden, keyed on the principal's own id) and a
		// person's Account → Apps (every live server app with that person's
		// own grant row).
		"internal/plugins.(*PGStore).ServerApps",
		"internal/plugins.(*PGStore).liveGrantCount",
		"internal/plugins.(*PGStore).VisibleServerApps",
		"internal/plugins.(*PGStore).AccountServerApps",
		// LINKED SERVER APPS (migration 0179): plugin_server_pairs has no
		// owner either (forced RLS, scope_all only). The command line's
		// unlink (audited as the actor; the link itself is made inside
		// InstallServerApp), and the pairs read the two lists above show.
		"internal/plugins.(*PGStore).UnlinkServerApp",
		"internal/plugins.(*PGStore).serverPairs",
		// The machine job API (migration 0037): the reaper that fails every
		// owner's job left queued or running past its own deadline
		// (jobs.PGStore.ReapOverdue — one UPDATE that returns only a count).
		"internal/jobs.sys",
		// A pool submission's account failover asks whether a worker is idle
		// before restarting its pod: queued and running counts per agent,
		// whoever submitted the jobs (under the caller's RLS another user's
		// job would read as absent, and the worker as idle). Counts only, no row.
		"internal/jobs.(*PGStore).ActiveCounts",
		// The job queue's dispatch read: each free agent's oldest queued job
		// (ids, agents and owners only), across every owner, since another
		// owner's running job holds the agent too; each job is then read and run
		// as its owner (withPrincipalLedger's jobPrincipal).
		"internal/jobs.(*PGStore).Heads",
		// Scheduled host jobs (migration 0166): the store's one helper. The
		// scheduler's compare-and-set of every owner's DUE jobs (FireDue) and
		// the sweep's move of every owner's running runs whose result is
		// overdue to lost (LostRuns); each row is handed back with its owner
		// and acted on as THAT owner (withPrincipalLedger's hostJobPrincipal).
		"internal/hostjobs.sys",
		// The ask log (migration 0089): the retention sweep's one helper. It
		// clears question and answer text past the TTL and deletes rows past
		// 180 days, by age only, across every owner (asklog.PG.Purge), and
		// returns only counts.
		"internal/asklog.sys",
		// The answer-attempt log (migration 0116): the retention sweep's one
		// helper. It deletes rows past 30 days, by age only, across every
		// owner (askattempt.PG.Prune), and returns only a count.
		"internal/askattempt.sys",
		// The error log (migration 0258): error_events belongs to the install,
		// not to a user (scope_all, instance_branding's shape), so its one
		// helper is every read and write. It holds no user's rows; the pages
		// that show it check the caller is an admin first.
		"internal/errlog.sys",
		// The public demo's seed (`muster server demo-seed`, internal/demoseed):
		// its one helper reads which persons exist, which have demo content and
		// which have a question open, across every owner, and hands on only
		// user ids, roles and agent names. Every row it writes is written as
		// that user (withPrincipalLedger's demoseed.asUser). It refuses any
		// database not named …_demo.
		"internal/demoseed.sys",
	}
	// operatorLedger: work done as the OPERATOR (user 1) with no request —
	// the boot-time GitHub connect of the operator's own static token, and the
	// e2e fixture seed. Not System: each is one user's rows, not everyone's.
	//
	// internal/dbtest.AsOperator is the Postgres-backed TESTS' default
	// principal. It is listed because dbtest is ordinary (non-_test) source;
	// it is safe only because no non-test file imports dbtest
	// (TestOnlyTestFilesImportDBTest).
	operatorLedger = []string{
		// `muster-server mirror token create|ls|revoke`: the operator's tokens.
		"internal/cmd/server.runMirrorCLI",
		"e2e/seed.run",
		// The mirror-chat browser spec's own agent + chat (e2e/mkchat): fixture
		// rows filed under the operator, as the seed's are.
		"e2e/mkchat.run",
		// The Lander's page spec's changes (e2e/landerfix): the operator's rows, as
		// every one of the Lander's is. A fixture command, never linked into a
		// binary, and it refuses any database not ending in _e2e.
		"e2e/landerfix.run",
		"internal/dbtest.AsOperator",
		// The Compose chief's boot re-apply: the admin's (user 1's) chief, the
		// one the compose driver runs, re-applied on the current credential.
		"internal/api.(*Server).reapplyComposeChief",
		// The consumer usage collector (MUSTER_CC_CONSUMER_USAGE): it reads the
		// instances on the OPERATOR's pool accounts and their failover history,
		// so it acts as the operator and row-level security keeps every other
		// user's agents out of it.
		"internal/api.(*Server).consumerUsagePrincipal",
		// The Lander's queue (lander.go): the operator's repository, so the
		// operator's rows, notices and scoreboard page.
		"internal/api.(*Server).landerPrincipal",
	}
	// withPrincipalLedger: admit, and the send queue's delivery.
	//
	// queuedPrincipal is the one site outside a wrapper: a queued message is
	// probed and delivered with no request in flight, as the user who queued it
	// (from a signed-in session), through authz.ViaQueue. Its one caller is the
	// send queue's dispatcher (its AsOwner), handed each row's owner after it
	// read the row under System; the request path never calls it.
	withPrincipalLedger = []string{
		// The browser suite's agent-create token minter (e2e/mktoken): it mints
		// through the real token store AS the named fixture user, so row-level
		// security files the token under that user, as /account/tokens would.
		// A fixture command, never linked into a binary (modulegate's linkage
		// ledger), and it refuses any database not ending in _e2e.
		"e2e/mktoken.run",
		// The ask-log browser spec's fixture (e2e/askfix): it writes and clears
		// asks through the real store AS the named fixture user, so row-level
		// security confines it to that user's rows. A fixture command, never
		// linked into a binary, and it refuses any database not ending in _e2e.
		"e2e/askfix.run",
		// The morning report's browser fixture (e2e/morningfix): the same, for
		// one owner's report of a fixed day and one ask. A fixture command,
		// never linked into a binary, and it refuses any database not ending in
		// _e2e.
		"e2e/morningfix.run",
		// The Asks card feed's browser fixture (e2e/asksfeedfix): the same, for
		// one owner's queue of every kind. A fixture command, never linked into
		// a binary, and it refuses any database not ending in _e2e.
		"e2e/asksfeedfix.run",
		// The chief's slots card's browser fixture (e2e/slotsfix): the same,
		// for one owner's chief starts and slots card. A fixture command, never
		// linked into a binary, and it refuses any database not ending in _e2e.
		"e2e/slotsfix.run",
		// The chief-chat-asks browser fixture (e2e/chiefaskfix): the same, for
		// one owner's chief chats and the asks its calls raised. A fixture
		// command, never linked into a binary, and it refuses any database not
		// ending in _e2e.
		"e2e/chiefaskfix.run",
		// The Asks page's filter-chip, scroll and video fixture
		// (e2e/asksfiltfix): the same, for one owner's queue from several
		// sources and a second (member) owner's officer items. A fixture
		// command, never linked into a binary, and it refuses any database
		// not ending in _e2e.
		"e2e/asksfiltfix.asUser",
		// The Pages screens' browser fixture (e2e/pagesfix): it writes and
		// clears pages, versions, links and responses through the real store
		// AS the named fixture user. A fixture command, never linked into a
		// binary, and it refuses any database not ending in _e2e.
		"e2e/pagesfix.run",
		// The step-up card page's browser fixture (e2e/stepupfix): it writes
		// and clears one step-up confirmation card through the real attention
		// store AS the named fixture user, so row-level security files it
		// under that user. A fixture command, never linked into a binary, and
		// it refuses any database not ending in _e2e.
		"e2e/stepupfix.run",
		// The ask-page step-up spec's fixture (e2e/askstepupfix): it writes
		// and clears one chief's approval card and its card hold through the
		// real attention store AS the named fixture user, so row-level
		// security files it under that user. A fixture command, never linked
		// into a binary, and it refuses any database not ending in _e2e.
		"e2e/askstepupfix.run",
		// The public demo's seed (internal/demoseed): each person's demo
		// tasks, agents and transcripts are written, and the agent that asks
		// read, through the real stores AS that person (authz.ViaSession, their
		// own role), so row-level security files every row under them as their
		// own session would. The question itself is the server's own tool
		// dispatch (api.Server.KickoffTurnTools, the listed turnPrincipal). Run
		// only by an operator (`muster server demo-seed`), and it refuses any
		// database not named …_demo.
		"internal/demoseed.asUser",
		"internal/api.(*Server).admit",
		"internal/api.(*Server).queuedPrincipal",
		// The session focus refresher (internal/focus): each owner's sessions
		// are read and their focus written as that owner, through
		// authz.ViaFocus, after focus.PGStore.Owners read the owner ids.
		"internal/api.(*Server).focusPrincipal",
		// Session routing's timeout sweep: each due route is timed out, its
		// queued injection cancelled and its message handed back to the chief as
		// the route's owner, through authz.ViaRoute.
		"internal/api.(*Server).routePrincipal",
		// The attention queue: which of an owner's mirrored windows wait on the
		// person, read as that owner after the hub's nudge named them, through
		// authz.ViaAttention.
		"internal/api.(*Server).attentionPrincipal",
		// The silent signal to an owner's paired phones (phone_signal.go): the
		// summary computed as each of those phones reads it, its owner on the
		// device door (ViaDevice, which carries their teams). The owner is the
		// person whose change it is, whose own live phones were just listed.
		"internal/api.(*Server).phonePrincipal",
		// A session share link's own checks (internal/api session_share.go):
		// every live link of an owner checked against their hosts on the
		// hub's change nudge, as the link door's principal — the owner as a
		// member with no teams, authz.ViaSessionLink — so it reads exactly what
		// a lookup of one of those links reads.
		"internal/api.(*Server).sessionShareOwnerCtx",
		// A member's preview of a TEAM session (team sharing 2b.3b): the team's
		// viewer plugins read, and the hand-off written, as the team, through
		// the team plugin door authz.ViaPlugin, after a fresh viewer read.
		"internal/api.(*Server).teamPreviewPrincipal",
		// The AskUserQuestion watcher and open-question scan: the transcript of
		// the window showing a question, or of a waiting window, read as the
		// question's or the window's owner (its host's token's), through
		// authz.ViaAsk.
		"internal/api.(*Server).askPrincipal",
		// The stopped-agent reaper: each due agent is claimed and destroyed as
		// its owner, through authz.ViaReap, after
		// agents.PGStore.ListReapableStopped read the due rows under System.
		"internal/api.(*Server).reapPrincipal",
		// The officer wake loop: one officer's instance agents read, created,
		// started and stopped as the officer's configured owner, through
		// authz.ViaOfficer.
		"internal/api.(*Server).officerPrincipal",
		// A gateway agent's tool-enabled turn started outside an owner's
		// session — the kickoff deliverer's first turn (authz.ViaKickoff, after
		// the deliverer read the agent's row under System) and the machine
		// message door's turn (authz.ViaAgentMessage): its tool calls run as the
		// agent's owner. One site for both doors (gatewayTurnTools).
		"internal/api.(*Server).turnPrincipal",
		// The host-dispatch reconciler: one owner's host_dispatches rows moved on
		// a spawn reply, a listing or the not-seen sweep, through
		// authz.ViaHostDispatch.
		"internal/api.(*Server).hostDispatchPrincipal",
		// The job queue's runner: a job no request of this process holds (one a
		// restart left queued) is read and run as its owner, through
		// authz.ViaJobQueue, after jobs.PGStore.Heads read the head under System.
		"internal/api.(*Server).jobPrincipal",
		// The scheduled host job runner: one owner's host jobs, runs, job
		// page and Attention item, read and written as that owner — a host's
		// jobs message, a due fire FireDue moved under System, a host's
		// job-result, or a run LostRuns moved — through authz.ViaHostJob. A
		// team (or an account that cannot be read) is refused before it.
		"internal/api.(*Server).hostJobPrincipal",
		// The chief's routing-rule proposal (routing_rules.go): the SAME owner,
		// its door narrowed from a plugin delivery turn's authz.ViaPlugin to
		// authz.ViaAgent, so the rule store (which refuses every plugin
		// principal) records the chief's own write. Never a new user id.
		"internal/api.chiefWriteContext",
		// A turn a PERSON starts on an agent their TEAM owns (team sharing
		// slice 4.4, team_agents.go): after a fresh read of the person's role
		// in the team (operator or above), it runs as the agent's owner — the
		// team acting principal through authz.ViaAgent — so its credentials,
		// usage and reply are the team's. Never a new user id: the agent's
		// own owner, read by agentPrincipal.
		"internal/api.(*Server).turnActingContext",
		// The chief on a host's call (chief_host.go): a mirror-door call bound
		// to the owner's host chief's spawn record runs as the chief's row
		// does on the agent door — its owner through authz.ViaAgent. Never a
		// new user id: the chief row's own owner, which hostChiefOf checked
		// is the mirror token's owner; a team is refused.
		"internal/api.(*Server).hostChiefCallContext",
		// A container's Codex's tool call, run once its owner confirmed it
		// (codex_containers.go): the calling agent's own owner, as
		// requireConnectorAgent admits it, and only the admin's; a team is refused.
		"internal/api.(*Server).codexCallContext",
		// A TEAM MANAGER's lifecycle door (team sharing slice 4.5,
		// team_admin.go): after a FRESH read of the person's role says manager
		// of the team, the manager's start, stop, delete, credential rotation
		// or chief provisioning runs as the team — the team acting principal
		// through authz.ViaTeamAdmin. Never a new user id: the team the
		// person's own memberships name.
		"internal/api.(*Server).teamAdminContext",
		// A host officer machine's confirmed step-up (host_stepup.go): the
		// owner-authority call the owner's PHONE just confirmed (a signed
		// device action, single use, bound to the card) runs as that SAME
		// owner — the hook checked the device principal's user is the card's
		// — at the door it was asked through, authz.ViaMirrorHost. Never a
		// new user id.
		"internal/api.(*Server).stepUpPrincipal",
		// A builtin officer's operator chat (officer_own_state.go): the
		// confirm card an officer tool PROPOSES (a draft, a batch, a Re-file
		// or Drop) is written as the PERSON whose chat it is, so it lands in
		// that person's own officer_chat_cards rows (personal row-level
		// security) and nowhere else. It writes nothing else — the decision
		// is that person's own signed-in click. The user id is the one muster
		// minted into the chat's lane key for the person who opened the chat
		// (officers.OperatorChatID, the call proved by the lane's secret and
		// the key bound to the calling officer), and it is used only after a
		// FRESH read says they are the officer's owner or a manager of its
		// team. Never a team (refused), never an id the caller typed.
		"internal/api.(*Server).chatPersonPrincipal",
		// An embed of a page through that page's own live share link
		// (page_embeds.go): the owner requirePageLink admits a holder of the
		// link as, through the same door. Never an id a caller chose: the
		// link row LinksByTokens found by the token the page's author wrote.
		"internal/api.(*Server).linkedPageContext",
		// A pairing's hand-out (internal/plugins pairing.go): the token is
		// minted acting AS the request's owner, whose id the request row
		// names (read under System above) — the owner who approved it. Never
		// an id the caller chose.
		"internal/plugins.(*PGStore).RedeemPair",
	}
	// admitLedger: every authentication wrapper.
	admitLedger = []string{
		"internal/api.(*Server).admitAttributedService", // requireServiceToken + the service branch of requireHookOrServiceToken
		"internal/api.(*Server).admitAPIToken",          // personal tokens: the hook-tier wrappers + requireAPIToken (accounts PR 6)
		"internal/api.(*Server).requireAgentToken",
		"internal/api.(*Server).requireContentAuthor", // the agent door of content sets (0245): a pod agent's token (via requireAgentToken) or a host hand-off's launch token
		"internal/api.(*Server).requireConnectorAgent",
		"internal/api.(*Server).requireGoTrueSession", // requireSession's gotrue-mode half (accounts PR 4)
		"internal/api.(*Server).requireHookOrServiceToken",
		"internal/api.(*Server).requireHookToken",
		"internal/api.(*Server).requireRelayAgent",
		"internal/api.(*Server).requireMirrorHostToken",  // mirror host tokens: POST /mirror/mcp
		"internal/api.(*Server).requirePluginToken",      // plugin tokens (0015): /plugin/v1/*
		"internal/api.(*Server).admitServerPlugin",       // a server app acting for a person (0172): the act-for routes
		"internal/api.(*Server).requireDeviceToken",      // paired device credentials (0039): /api/device/*
		"internal/api.(*Server).requireRunnerToken",      // browser-flow runner tokens (0012): /runner/flows/*
		"internal/api.(*Server).requirePageLink",         // a page's share link (0116): /s/{token}/*
		"internal/api.(*Server).requirePageMediaCap",     // a page's media stream cap (0260): /page-media/{cap}, an HMAC admitting ViaPageLink
		"internal/api.(*Server).requireSessionLink",      // a session's share link (0211): /w/{token}/*
		"internal/api.(*Server).requirePreviewChatToken", // a preview's chat token (0228): /embed/preview-chat/api/*
		"internal/api.(*Server).requireSession",
	}
	// authzExports is authz's whole exported package scope. A new exported
	// name — `var Everyone = System`, a helper wrapping WithPrincipal — is a
	// new door until someone has decided it is not.
	authzExports = []string{
		"From", "IsAdmin", "IsPluginVia", "Membership", "Memberships", "MustFrom", "NewMemberships", "Operator", "OperatorUserID", "Principal", "Role", "RoleAdmin", "RoleMember",
		"System", "TeamManager", "TeamOperator", "TeamRole", "TeamViewer", "Via", "ViaAgent", "ViaAgentMessage", "ViaAsk", "ViaAttention", "ViaConnect", "ViaDevice", "ViaFocus", "ViaHook", "ViaHostDispatch", "ViaHostJob", "ViaJobQueue", "ViaKickoff", "ViaMirrorHost", "ViaOfficer", "ViaOperator", "ViaPageLink", "ViaPlugin", "ViaQueue", "ViaReap", "ViaRelay", "ViaRoute", "ViaRunner", "ViaServerPlugin", "ViaService",
		"ViaPreviewChat", "ViaSession", "ViaSessionLink", "ViaSystem", "ViaTeamAdmin", "ViaToken", "WithPrincipal", "WithTeamRead",
	}
	// withTeamReadLedger: every function that lets a principal's team
	// memberships reach the database on a door outside teamVias. The one
	// exception (operator decision): a person's chief reading its owner's
	// pages (page_list, page_get, and which of them it may embed in a page of
	// its own), never a write.
	withTeamReadLedger = []string{
		"internal/api.chiefPageReadContext",
	}
)

func TestSystemIsCalledOnlyByTheListedBackgroundLoops(t *testing.T) {
	assertLedger(t, "authz.System", scanModule(t).sites[targetSystem], systemLedger)
}

func TestOperatorIsCalledOnlyByTheListedOutOfRequestWrites(t *testing.T) {
	assertLedger(t, "authz.Operator", scanModule(t).sites[targetOperator], operatorLedger)
}

// TestOnlyTestFilesImportDBTest pins the premise of dbtest.AsOperator's place
// in the Operator ledger: a helper that acts as the operator is harmless in a
// test and a door anywhere else. It reads the import lists of every module
// package's NON-test files (the same `go list` the scan uses) and refuses any
// that names internal/dbtest, other than dbtest itself.
func TestOnlyTestFilesImportDBTest(t *testing.T) {
	const dbtestPath = modulePath + "/internal/dbtest"
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, tags := range []string{"", "e2eterm"} {
		cmd := exec.Command("go", "list", "-tags="+tags, "-f", "{{.ImportPath}}|{{join .Imports \",\"}}", "./...")
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list: %v", err)
		}
		seen := 0
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			pkg, imps, _ := strings.Cut(line, "|")
			seen++
			if pkg == dbtestPath {
				continue
			}
			for _, imp := range strings.Split(imps, ",") {
				if imp == dbtestPath {
					t.Errorf("%s (tags %q) imports internal/dbtest from a NON-test file. dbtest.AsOperator "+
						"acts as the operator with no request; outside a test that is an unledgered door.", pkg, tags)
				}
			}
		}
		// Positive control: the listing saw the module, not nothing.
		if seen < 20 {
			t.Fatalf("go list (tags %q) returned %d packages; the walk is not seeing the module", tags, seen)
		}
	}
}

func TestWithPrincipalIsCalledOnlyByAdmitAndTheSendQueue(t *testing.T) {
	assertLedger(t, "authz.WithPrincipal", scanModule(t).sites[targetWithPrincipal], withPrincipalLedger)
}

func TestWithTeamReadIsCalledOnlyForTheChiefsPageReads(t *testing.T) {
	assertLedger(t, "authz.WithTeamRead", scanModule(t).sites[targetWithTeamRead], withTeamReadLedger)
}

func TestOnlyTheAuthWrappersCallAdmit(t *testing.T) {
	assertLedger(t, "api.(*Server).admit", scanModule(t).sites[targetAdmit], admitLedger)
}

func TestAuthzExportsExactlyTheListedNames(t *testing.T) {
	assertLedger(t, "authz's exported scope", setOf(scanModule(t).authzExports), authzExports)
}

// TestTheLedgerSeesEveryBypassShape is the scanner's positive control, run
// through the SAME type-check as the real scan: each shape below is a way to
// reach a door that a syntax match missed, and each must be attributed.
func TestTheLedgerSeesEveryBypassShape(t *testing.T) {
	m := scanModule(t)
	cases := []struct {
		name, pkgPath, pkgName, src string
		target                      target
		wantSite                    string
		wantExport                  string
	}{{
		name: "B1 dot-import, bare System(ctx)", pkgPath: modulePath + "/internal/bypassone", pkgName: "bypassone",
		src: `package bypassone
import (
	"context"
	. "` + authzPath + `"
)
func Handler(ctx context.Context) context.Context { return System(ctx) }
`,
		target: targetSystem, wantSite: "internal/bypassone.Handler",
	}, {
		name: "B2 package-level method expression of admit", pkgPath: apiPath, pkgName: "api",
		src: `package api
import "net/http"
var admitFn = (*Server).admit
func (s *Server) handleBypass(w http.ResponseWriter, r *http.Request) { _ = admitFn }
`,
		target: targetAdmit, wantSite: "internal/api.admitFn",
	}, {
		name: "B3 alias inside authz", pkgPath: authzPath, pkgName: "authz",
		src:    "package authz\nvar Everyone = System\n",
		target: targetSystem, wantSite: "internal/authz.Everyone", wantExport: "Everyone",
	}, {
		name: "B4 aliased import, function value in a closure", pkgPath: modulePath + "/internal/bypassfour", pkgName: "bypassfour",
		src: `package bypassfour
import az "` + authzPath + `"
func F() { g := func() { h := az.WithPrincipal; _ = h }; g() }
`,
		target: targetWithPrincipal, wantSite: "internal/bypassfour.F",
	}, {
		name: "B5 Operator as a package-level function value", pkgPath: modulePath + "/internal/bypassfive", pkgName: "bypassfive",
		src: `package bypassfive
import "` + authzPath + `"
var asOperator = authz.Operator
`,
		target: targetOperator, wantSite: "internal/bypassfive.asOperator",
	}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sites, exports := m.checkWithExtra(t, c.pkgPath, c.pkgName, c.src)
			if !sites[c.target][c.wantSite] {
				t.Fatalf("the scan did not attribute %s to %s; it saw %v", c.target, c.wantSite, keys(sites[c.target]))
			}
			if c.wantExport != "" && !setOf(exports)[c.wantExport] {
				t.Fatalf("the export scan did not see %s; it saw %v", c.wantExport, exports)
			}
		})
	}
}

// --- the scanner ---------------------------------------------------------------

type target string

const (
	targetSystem        target = "authz.System"
	targetOperator      target = "authz.Operator"
	targetWithPrincipal target = "authz.WithPrincipal"
	targetAdmit         target = "api.(*Server).admit"
	targetWithTeamRead  target = "authz.WithTeamRead"
)

// targetOf reports which door obj is, if any. Objects are matched by package
// path and name rather than pointer identity, because a package type-checked
// from source and the same package read from export data are distinct objects.
func targetOf(obj types.Object) (target, bool) {
	fn, ok := obj.(*types.Func)
	if !ok || fn.Pkg() == nil {
		return "", false
	}
	sig := fn.Type().(*types.Signature)
	switch {
	case fn.Pkg().Path() == authzPath && sig.Recv() == nil && fn.Name() == "System":
		return targetSystem, true
	case fn.Pkg().Path() == authzPath && sig.Recv() == nil && fn.Name() == "WithPrincipal":
		return targetWithPrincipal, true
	case fn.Pkg().Path() == authzPath && sig.Recv() == nil && fn.Name() == "Operator":
		return targetOperator, true
	case fn.Pkg().Path() == authzPath && sig.Recv() == nil && fn.Name() == "WithTeamRead":
		return targetWithTeamRead, true
	case fn.Pkg().Path() == apiPath && sig.Recv() != nil && fn.Name() == "admit":
		return targetAdmit, true
	}
	return "", false
}

type listedPkg struct {
	ImportPath string
	Name       string
	Dir        string
	GoFiles    []string
	Export     string
	Module     *struct{ Path string }
}

type pass struct {
	fset    *token.FileSet
	imp     types.Importer
	ownPkgs []listedPkg
}

type module struct {
	root         string
	passes       []pass
	sites        map[target]map[string]bool
	authzExports []string
}

var (
	scanOnce sync.Once
	scanned  *module
	scanErr  error
)

func scanModule(t *testing.T) *module {
	t.Helper()
	scanOnce.Do(func() { scanned, scanErr = loadAndScan() })
	if scanErr != nil {
		t.Fatal(scanErr)
	}
	return scanned
}

func loadAndScan() (*module, error) {
	root, err := filepath.Abs("../..")
	if err != nil {
		return nil, err
	}
	if b, err := os.ReadFile(filepath.Join(root, "go.mod")); err != nil || !bytes.Contains(b, []byte("module "+modulePath+"\n")) {
		return nil, errors.New("module root " + root + " is not " + modulePath)
	}
	m := &module{root: root, sites: map[target]map[string]bool{}}
	files := 0
	for _, tags := range []string{"", "e2eterm"} {
		p, err := loadPass(root, tags)
		if err != nil {
			return nil, err
		}
		m.passes = append(m.passes, p)
		for _, lp := range p.ownPkgs {
			sites, exports, n, err := p.check(root, lp, "")
			if err != nil {
				return nil, err
			}
			files += n
			mergeSites(m.sites, sites)
			if lp.ImportPath == authzPath && tags == "" {
				m.authzExports = exports
			}
		}
	}
	// Positive control on the walk: a scan that type-checked a handful of
	// packages would report a short ledger exactly like a tidy one.
	if files < 200 {
		return nil, errors.New("type-checked only " + strconv.Itoa(files) + " source files across both passes; the load is broken")
	}
	return m, nil
}

func loadPass(root, tags string) (pass, error) {
	args := []string{"list", "-export", "-deps", "-json=ImportPath,Name,Dir,GoFiles,Export,Module"}
	if tags != "" {
		args = append(args, "-tags", tags)
	}
	args = append(args, "./...")
	// 🔴 NEVER REPLAYED FROM GO'S TEST CACHE: what the `go` subprocess below reads
	// (every package of the module) is invisible to the cache, which keys a result
	// only on the test binary and the files and variables the test process itself
	// touched. ci.yml gives MUSTER_TEST_NOCACHE a per-run value, and reading it
	// puts that value in the key (cmd/go: "env" lines of the test log).
	_ = os.Getenv("MUSTER_TEST_NOCACHE")
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return pass{}, errors.New("go list: " + err.Error() + ": " + stderr.String())
	}
	exports := map[string]string{}
	var own []listedPkg
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var lp listedPkg
		if err := dec.Decode(&lp); err == io.EOF {
			break
		} else if err != nil {
			return pass{}, err
		}
		exports[lp.ImportPath] = lp.Export
		if lp.Module != nil && lp.Module.Path == modulePath {
			own = append(own, lp)
		}
	}
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		f, ok := exports[path]
		if !ok || f == "" {
			return nil, errors.New("no export data for " + path)
		}
		return os.Open(f)
	})
	return pass{fset: fset, imp: imp, ownPkgs: own}, nil
}

// check type-checks one package from source (plus extra, an additional file,
// when non-empty) and returns the door references it contains and, for
// authz, its exported names.
func (p pass) check(root string, lp listedPkg, extra string) (map[target]map[string]bool, []string, int, error) {
	var files []*ast.File
	for _, name := range lp.GoFiles {
		f, err := parser.ParseFile(p.fset, filepath.Join(lp.Dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, nil, 0, err
		}
		files = append(files, f)
	}
	if extra != "" {
		f, err := parser.ParseFile(p.fset, filepath.Join(lp.Dir, "zz_extra.go"), extra, parser.SkipObjectResolution)
		if err != nil {
			return nil, nil, 0, err
		}
		files = append(files, f)
	}
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}}
	pkg, err := (&types.Config{Importer: p.imp}).Check(lp.ImportPath, p.fset, files, info)
	if err != nil {
		return nil, nil, 0, errors.New("type-check " + lp.ImportPath + ": " + err.Error())
	}
	rel, _ := filepath.Rel(root, lp.Dir)
	dir := filepath.ToSlash(rel)
	sites := map[target]map[string]bool{}
	for _, f := range files {
		for _, decl := range f.Decls {
			site := dir + "." + declName(decl)
			ast.Inspect(decl, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				if tg, ok := targetOf(info.Uses[id]); ok {
					if sites[tg] == nil {
						sites[tg] = map[string]bool{}
					}
					sites[tg][site] = true
				}
				return true
			})
		}
	}
	var exports []string
	for _, n := range pkg.Scope().Names() {
		if token.IsExported(n) {
			exports = append(exports, n)
		}
	}
	return sites, exports, len(lp.GoFiles), nil
}

// checkWithExtra type-checks pkgPath (an existing module package, or a new one
// when it is not in the module) with one extra source file, using the default
// pass's importer.
func (m *module) checkWithExtra(t *testing.T, pkgPath, pkgName, src string) (map[target]map[string]bool, []string) {
	t.Helper()
	p := m.passes[0]
	lp := listedPkg{ImportPath: pkgPath, Name: pkgName, Dir: filepath.Join(m.root, strings.TrimPrefix(pkgPath, modulePath+"/"))}
	for _, own := range p.ownPkgs {
		if own.ImportPath == pkgPath {
			lp = own
		}
	}
	sites, exports, _, err := p.check(m.root, lp, src)
	if err != nil {
		t.Fatal(err)
	}
	return sites, exports
}

func declName(decl ast.Decl) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if d.Recv != nil && len(d.Recv.List) == 1 {
			typ := d.Recv.List[0].Type
			star := ""
			if s, ok := typ.(*ast.StarExpr); ok {
				typ, star = s.X, "*"
			}
			if ix, ok := typ.(*ast.IndexExpr); ok { // generic receiver
				typ = ix.X
			}
			if id, ok := typ.(*ast.Ident); ok {
				if star != "" {
					return "(*" + id.Name + ")." + d.Name.Name
				}
				return id.Name + "." + d.Name.Name
			}
		}
		return d.Name.Name
	case *ast.GenDecl:
		var names []string
		for _, s := range d.Specs {
			switch sp := s.(type) {
			case *ast.ValueSpec:
				for _, n := range sp.Names {
					names = append(names, n.Name)
				}
			case *ast.TypeSpec:
				names = append(names, sp.Name.Name)
			}
		}
		if len(names) == 0 {
			return d.Tok.String()
		}
		return strings.Join(names, ",")
	}
	return "?"
}

func mergeSites(into, from map[target]map[string]bool) {
	for tg, s := range from {
		if into[tg] == nil {
			into[tg] = map[string]bool{}
		}
		for k := range s {
			into[tg][k] = true
		}
	}
}

func assertLedger(t *testing.T, what string, got map[string]bool, want []string) {
	t.Helper()
	g := keys(got)
	w := append([]string(nil), want...)
	sort.Strings(w)
	if strings.Join(g, "\n") != strings.Join(w, "\n") {
		t.Fatalf("%s is reached from:\n  %s\nthe ledger lists:\n  %s\n"+
			"A new site is a new way to put a principal on a context — justify it and add it here; "+
			"a missing one is a loop or wrapper that stopped attaching one.",
			what, strings.Join(g, "\n  "), strings.Join(w, "\n  "))
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func setOf(s []string) map[string]bool {
	out := map[string]bool{}
	for _, v := range s {
		out[v] = true
	}
	return out
}
