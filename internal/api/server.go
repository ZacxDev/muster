// Package api is muster's HTTP surface: the Server, its dependencies, and the
// single place a route may be registered.
//
// 🔴 ROUTE REGISTRATION IS UNCONDITIONAL, AND THAT IS A DELIBERATE DEPARTURE
// FROM THE CODE THIS WAS CARVED OUT OF.
//
// Upstream, roughly half the route table sits behind `if s.ext.X == nil {
// return }` guards, so the set of registered routes is a function of the
// FIXTURE as much as of the code. That is not a hypothetical cost: it left that
// project's route golden seven routes short, with two separate guards green
// over the hole, because the fixture the recorder used had one dependency
// unset. The golden then described the fixture and was read as describing
// production.
//
// Here, every route registers on every boot and each handler answers its own
// "this server has nothing to serve from" case — a 503 naming the missing
// dependency, or a rendered panel saying so on screen. Three things follow, and
// they are the reason this is worth the handful of extra nil checks:
//
//   - the route golden is a claim about the CODE. `RegisterRoutes` takes no
//     fixture and cannot be given one, so there is no configuration in which
//     the recording and production disagree. TestRegistrationIsIndependentOfDependencies
//     asserts exactly that, by recording from a bare server AND a fully-wired
//     one and demanding set equality.
//   - a no-database boot serves a UI that explains itself instead of a
//     navigation of 404s. A panel that says "no database is configured" is a
//     better first run than a tab whose partial 404s silently.
//   - "which routes exist" stops being a thing a reader has to simulate.
//
// The precedent is upstream's own: its seam and gate registrars are
// unconditional for this exact reason, and their comments say so.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ZacxDev/muster/internal/askq"
	"github.com/ZacxDev/muster/internal/attention"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/hostjobs"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/repeatlog"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sse"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/updatelock"
	"github.com/ZacxDev/muster/web"
)

// --- SSE event names --------------------------------------------------------
//
// 🔴 THIS IS THE muster HALF OF A THIRTEEN-NAME BLOCK. The eight that are not
// here — request created/resolved, auto-approve, suggestion, attention, tmux,
// terminal-write and transcript — name changes to state this service does not
// hold. A browser watching muster's /events sees these and nothing else.
// (privilege.created was one of them until the privilege subsystem was removed.)
const (
	// EventTaskChanged nudges an open Tasks board to re-fetch a card.
	EventTaskChanged = "task.changed"
	// EventAgentChanged announces an agent status/identity change.
	EventAgentChanged = "agent.changed"
	// EventChatReply announces a persisted assistant turn.
	EventChatReply = "chat.reply"
	// EventChatTurn announces that a conversation of the named agent started
	// or stopped working: its first turn began, or its last one ended
	// (countSessionTurn). Open chats of the agent re-fetch #chat-log on it and
	// draw "working…" from the server's count.
	EventChatTurn = "chat.turn"
	// EventConnectorChanged announces a connector request, decision or change.
	EventConnectorChanged = "connector.changed"
	// EventAttentionChanged announces that something entered or left the
	// owner's attention queue (attention.go) — and that a reply draft's
	// delivery status moved: a plugin claimed it or reported its result
	// (draftStatusMoved), so the Asks page's Archived view re-reads. Spelled with "_queue" so it can
	// never be read as the router's own attention events on a mirrored bus.
	EventAttentionChanged = "attention_queue.changed"
)

// Server is muster's HTTP application.
type Server struct {
	bus    *sse.Broadcaster
	logger *log.Logger
	// asks is the question store (mirror_ask.go): the AskUserQuestion calls the
	// muster-mirror ask hook registered, shown in the rendered view while the
	// terminal shows its own picker, until the CLI's record resolves them.
	asks *askq.Store
	// mcpStarts is which CLI starts have been given their tools (mcp_ready.go).
	mcpStarts mcpStarts
	// askWatch is the running question watches (mirror_ask.go).
	askWatch askWatchers
	// askAttemptPrune is when the answer-attempt log was last pruned
	// (ask_attempts.go).
	askAttemptPrune struct {
		sync.Mutex
		last time.Time
	}
	// errorLogPrune is when the error log was last pruned (errors.go).
	errorLogPrune struct {
		sync.Mutex
		last time.Time
	}
	// browserErrors is POST /telemetry/errors' rate windows (errors.go).
	browserErrors browserErrors
	// errorReportLimits is POST /api/error-reports' per-install windows
	// (error_reports.go).
	errorReportLimits errorReportLimits
	// askAttemptWrites is the answer-attempt rows being written after their
	// door answered (ask_attempts.go).
	askAttemptWrites askAttemptWriters
	// holdCostSends is the per-hold cost reports being sent to HQ in the
	// background (officer_llm.go, llmHoldsEnded).
	holdCostSends holdCostSenders
	// askScan is the open-question scan's reads (mirror_ask_scan.go).
	askScan askScans
	// ocAnswered is the opencode asks lately answered from a card
	// (mirror_opencode_ask.go: openCodeAnswers).
	ocAnswered openCodeAnswers
	// fleetPRs is the fleet reader's cache of GitHub's pull-request answers
	// (fleet_read.go): its own, two minutes long, beside the closed-review
	// settle's (pr_closed.go).
	fleetPRs prStateCache
	// fleetOwners is fleet_list's cache of each stopped session's owner facts
	// (last_owner_message_at, chief_texts_since_owner), per episode and streak
	// (fleet_read.go).
	fleetOwners fleetOwnerCache
	// sessionRepos is the repo chip's cache of each mirrored session's
	// newest pull requests' repositories (session_repo_cache.go): what
	// fleet_list weighs, kept so a page render reads none.
	sessionRepos sessionRepoCache
	// ledgers is the rendered views' tool-context ledger checkpoints, which a
	// resuming socket starts from (mirror_ledger.go).
	ledgers ledgerCheckpoints
	auth    AuthConfig
	router  RouterPort

	// hostDispatchCardSource reads a host dispatch's live card (chat_log_live.go
	// hostDispatchCard); nil until host dispatches are recorded.
	hostDispatchCardSource func(ctx context.Context, id int64) (ui.DispatchCard, error)

	// chiefSwitch is each owner's chief-switch lock (chief_toggle.go
	// chiefSwitchLock): owner id → *sync.Mutex.
	chiefSwitch sync.Map
	// hostChief is the chief-on-a-host reconciler's per-owner state and paste
	// locks (chief_host_turns.go).
	hostChief hostChiefState

	// fleetChatOpen is each owner's Fleet-chat lock (fleet_digest.go
	// fleetChat): owner id → *sync.Mutex.
	fleetChatOpen sync.Map

	// streams ends every open SSE stream when shutdown begins. See EndStreams.
	streams streamEnd

	// inviteLimits throttles invite redemption and the password reset
	// (accounts PR 5; login_invite.go).
	inviteLimits inviteLimits
	// appSignIn throttles "Sign in with the muster app" (signin_app.go).
	appSignIn appSignInLimits
	// hostJoin is `muster host join`'s attempts and throttles (host_join.go).
	hostJoin hostJoinState
	// appSignInAfterMint, when set, runs between the GoTrue mint of an app
	// sign-in's session and its re-check. TEST-ONLY: nothing in production
	// sets it; it lets a test land a revocation in that gap.
	appSignInAfterMint func()
	// loginRateAddr counts wrong operator passwords per client address;
	// loginRefusedLog rate-limits the log of refused unknown devices
	// (known_device.go, passwordGate).
	loginRateAddr   boundedWindow
	loginRefusedLog everyMinute
	// passkeyChallenges is the sign-in challenges muster issued and has not
	// seen used, one global table capped at passkeyChallengeCap, the oldest
	// evicted (passkeys.go). Its cap is set in New.
	passkeyChallenges boundedWindow
	// llmRefusedLog rate-limits the log of refused /llm/ paths (officer_llm.go).
	llmRefusedLog everyMinute

	// approvals is the claude-code approval relay's in-memory ledger: which agent
	// filed which request, and which agents report a blocked terminal. See
	// approvals.go.
	approvals approvalLedger
	// agentWork is each dispatched claude-code agent's live work counts, as its
	// pod last reported them (agent_work.go).
	agentWork agentWorkLedger
	// approvalGatePort is the queue the approval relay files through: a
	// standalone deployment may arm the relay without arming any router
	// behaviour. See UseApprovalGate.
	approvalGatePort GatePort

	startedAt time.Time
	now       func() time.Time
	// waitingGrace is how long a waiting window's push is held
	// (session_push.go): EpisodeWaitingGrace, set by New; a test may set
	// another, 0 for none.
	waitingGrace time.Duration
	// clearRetry is the deferred re-checks (recheckLater): the episode
	// withdrawals deferred until their push's fan-out has had
	// pushBroadcastTimeout (clearEpisodeLater, session_push.go), and the
	// re-sent withdrawals of push_order.go.
	clearRetry episodeClearRetries
	// pushOrder sequences the sends of a withdrawn tag per owner
	// (goNotifyOrdered, push_order.go).
	pushOrder pushOrder
	// statusRuns is the status hook's per-owner coalescing and negative reads
	// (episodeStatusMoved, session_state.go).
	statusRuns episodeStatusRuns

	// askLog is the ask log's capture state (ask_log.go), nil when
	// Extensions.AskLog is unset; set by UseExtensions.
	askLog *askLogger

	// nudgeReadHook, when set (a test), replaces the chief nudge sweep's
	// transcript read (chief_nudge.go nudgeTranscript).
	nudgeReadHook func(ctx context.Context, c chiefnudge.Session) (nudgeRead, error)
	// handoffRecordedHook, when set (a test), runs right after an
	// officer_task_handoff with a target recorded its row and before its card
	// is filed (officer_task_handoff.go): where a concurrent sweep could land.
	handoffRecordedHook func(ctx context.Context)
	// nudgeKick wakes the chief nudge sweep (kickNudges), made once.
	nudgeKick     chan struct{}
	nudgeKickOnce sync.Once
	// managedNote is why a managed session's last check, though due, did not run
	// (a managed.Note), by id (managed_sessions.go): its page says so meanwhile.
	managedNote sync.Map
	// managedSaid is what an owner's last press on a managed session did, by
	// owner, until their next page says it once (managedFlash): never read from a
	// link, which could then claim something was saved.
	managedSaid sync.Map
	// nudgeRetry is the stall checks the chief refused, retried bounded
	// (chief_nudge_retry.go).
	nudgeRetry nudgeRetries
	// ownerChecked is, per open episode, the streak its owner-acted read last
	// succeeded on (session_state.go episodeOwnerActed).
	ownerChecked episodeChecks
	// hostsUnread is, per owner and host, since when THIS process has known
	// the host unreadable (session_state.go hostUnreads): a held wait on it is
	// pushed only once that has lasted the waiting grace.
	hostsUnread hostUnreads

	// pushInFlight registers every outstanding notification fan-out so a
	// graceful shutdown can wait for them. Add happens on the CALLER's
	// goroutine; see goNotify. An open task-push debounce window counts too,
	// from the moment the handler opens it (ownerBuffer), because its push is
	// sent later from the timer's goroutine.
	pushInFlight sync.WaitGroup
	// contentReviewPushed is each content set's last pushed review key
	// (content_sets_ui.go notifyContentReview), by set id.
	contentReviewPushed sync.Map
	// contentReviewLimit is each content set's own review-push budget
	// (contentReviewBurst per pushOwnerWindow), keyed by set id.
	contentReviewLimit ownerRateLimit
	// contentReviewTrailing holds the sets whose trailing review push is
	// armed (armContentReviewTrailing), by set id; contentReviewAfter is how
	// it is scheduled (nil: time.AfterFunc; a test runs it by hand).
	contentReviewTrailing sync.Map
	contentReviewAfter    func(time.Duration, func())
	// pluginInFlight registers every plugin message delivery started by the
	// message route (plugins.go), so shutdown waits for each to record its
	// outcome; pluginDeliverer is built by UseExtensions (nil: none wired).
	pluginInFlight sync.WaitGroup
	// mailResumeState is the mail resume's in-flight sessions (mail_resume.go).
	mailResumeState
	// destroyInFlight registers every background agent teardown destroyAgent
	// starts — the provisioner's Destroy AND its after-steps (the chief-start
	// release, the broadcasts, a door's done hook such as the MCP door's task
	// reopen). Add happens on the CALLER's goroutine, Done when the last
	// after-step has returned. Tests wait on it (waitDestroys) instead of
	// sleeping past the row's deletion.
	destroyInFlight sync.WaitGroup
	pluginDeliverer *plugins.Deliverer
	// triageClaimed, when set (tests only), runs inside the task triage once it
	// has claimed the event and before it acts (task_triage.go).
	triageClaimed func()
	// taskForwardTurn starts the turn a task_forward hands an agent
	// (task_routing.go); built by UseExtensions only when a gateway is wired
	// (nil: the forward is stored and no turn starts).
	taskForwardTurn func(ctx context.Context, a agents.Agent, session agents.ChatSession, text string)
	// answerTurn runs the turn an answer delivery pushes into the asking
	// agent's session (attention_delivery.go): runDeliveredTurn, set by
	// UseExtensions only when a gateway is wired (nil: the answer stays queued).
	answerTurn func(ctx context.Context, a agents.Agent, session agents.ChatSession, text string, emit agents.StreamEmit) ([]agents.TurnPart, error)
	// pluginRetrying holds the owners whose queued messages a claim is
	// retrying now (plugin_drafts.go), so concurrent claims start one retry;
	// draftWake wakes waiting claims when this process approves a draft.
	pluginRetrying sync.Map
	// taskTurnMu files one unanswered task's card at a time (task_turn_ended.go).
	taskTurnMu sync.Mutex
	// startAgainMu replaces one start card at a time (start_as_shown.go).
	startAgainMu sync.Mutex
	draftWake  draftSignal
	// pluginPlacing holds the ids of the new plugin messages
	// dispatchPluginMessage is placing now, which the retry of queued messages
	// leaves alone; pluginPlacingMu closes the gap between a message's insert
	// and its mark (storePluginMessage).
	pluginPlacing   sync.Map
	pluginPlacingMu sync.RWMutex
	// pairLimit is POST /plugin/v1/pair's per-address allowance (plugin_pairing.go).
	pairLimit pairLimiter
	// refWriteWake wakes waiting task-write claims when this process queues a
	// write on a plugin task reference (task_ref_queue.go).
	refWriteWake draftSignal
	// routeKick wakes the route sweep (RunRouteTimeouts) early: a route just
	// ended owing its chief a hand-back.
	routeKick     chan struct{}
	routeKickOnce sync.Once
	// routeGoneMu guards routeGone: for each routed paste whose target window
	// the route sweep last found missing, when it first did (routedPastePass).
	routeGoneMu sync.Mutex
	routeGone   map[string]time.Time
	// attention is the attention queue's process state (attention.go): the
	// waiters' wake-up and each owner's last-seen waiting sessions.
	attention attentionState
	// brand is the instance branding's cached row (branding.go).
	brand brandCache
	// themeFiles memoises the kit files built from the current theme (theme.go).
	themeFiles themeFiles
	// jobLanes runs one machine job per agent at a time (jobs.go); ownJobs is
	// the jobs this process accepted and has not finished; jobSecond
	// is a test seam for a job's timeout unit (zero: a real second); jobNow is
	// the reaper's clock (nil: time.Now); jobFinishBackoff is the pause between
	// outcome-write attempts (zero: jobFinishRetryPause). jobDrains is each
	// agent's queue runner in this process (jobs_queue.go).
	jobLanes  jobLanes
	ownJobs   ownJobs
	jobDrains jobDrains
	// jobsStopping is set by StopJobs at the start of a graceful shutdown:
	// this process takes no more jobs from the table (jobs_queue.go).
	jobsStopping atomic.Bool
	// poolFailovers serialises a pool submission's account failover per
	// (owner, pool) (jobs.go createPoolJob).
	poolFailovers    keyedLocks
	jobSecond        time.Duration
	jobNow           func() time.Time
	jobFinishBackoff time.Duration
	// jobRateLimitBackoff is the first wait before a job's turn is sent again
	// after a transient 429 (zero: JobRateLimitBackoff; jobs.go runJobTurn).
	jobRateLimitBackoff time.Duration
	// jobNotReadyWait and jobNotReadyPoll are JobNotReadyWait and
	// JobNotReadyPoll when set (tests).
	jobNotReadyWait, jobNotReadyPoll time.Duration
	// poolNoFailoverLog rate-limits a pool's "no worker failed over" line per
	// (owner, pool) (jobs.go failoverBlockedWorker).
	poolNoFailoverLog repeatlog.Limiter
	// startReturnNext is when a task whose start card lapsed, and that could not be
	// put back in front of its owner, is tried again (start_card_return.go).
	startReturnNext sync.Map
	// unroutedNow is the unrouted-message sweep's clock (nil: time.Now;
	// unrouted.go).
	unroutedNow func() time.Time
	// mirrorMCPFails counts failed mirror-token checks on /mirror/mcp, per
	// (address, token hash) (mirror_mcp.go).
	mirrorMCPFails boundedWindow
	// hostDecisions are the owner-authority calls from a host officer's
	// machine waiting for the owner's phone (host_stepup.go).
	hostDecisions hostDecisions
	// stepUpCards is the browser door's state for deciding those cards with a
	// passkey: the challenges minted per card (stepup_web_confirm.go).
	stepUpCards stepUpCardWeb
	// passkeyEnrol is the enrolment gate's tickets (passkey_enrol.go).
	passkeyEnrol passkeyEnrolState
	// tokenRequests are the machines' open requests for a narrow key, each
	// waiting for its owner's card or its one collect (token_request.go).
	tokenRequests tokenRequests
	// passkeyMeta serialises each account's read-modify-write of its passkey
	// records (passkeyMetaKey is ONE app_metadata value: two writers each
	// reading the map and writing it back lose one's change). In process:
	// muster runs one replica.
	passkeyMeta keyedLocks
	// pairingPermits is which pairing codes may pair a step-up key
	// (pairing_gate.go).
	pairingPermits pairingPermits
	// freshTurns: which owner turns were typed on a fresh sign-in
	// (stepup_gate.go, dispatchTurnFor).
	freshTurns freshOwnerTurns
	// freshAnswers: which asks were answered on a fresh sign-in, and
	// answerLanes the ccd lane each answer's delivery turn runs in
	// (chief_say_so.go: an answer chained from the owner's typed message).
	freshAnswers freshOwnerTurns
	answerLanes  answerLaneRegistry
	// stepUpActivity is the step-up window's sliding record: per browser
	// session, its last step-up action that succeeded (stepup.Activity,
	// stepup_slide.go). In memory, like freshTurns.
	stepUpActivity stepup.Activity
	// stepUpClock is the password-mode step-up clock (stepUpNow; nil:
	// time.Now). A test sets it to walk a session through its window.
	stepUpClock func() time.Time
	// features is the evaluated feature registry (features.go; UseFeatures).
	features features.Set

	// terminals is every live agent terminal, so a shutdown can end them and
	// wait for their releases. See EndTerminals.
	terminals terminalSet
	// terminalTurns serialises storing an opencode chat's terminal turns
	// (terminal_turns.go).
	terminalTurns terminalTurnLocks
	// terminalFollowers is each opencode chat's one terminal-turns follower
	// (terminal_turns.go).
	terminalFollowers terminalFollowers
	// sends remembers delivered composer messages by nonce, so a send posted
	// twice is delivered once (composer.go).
	sends sendNonces
	// transcribe throttles the message box's microphone (transcribe.go).
	transcribe transcribeLimits
	// uploadLimits throttles the composer's attach button (uploads.go).
	uploadLimits uploadLimits
	// pageState is shareable pages' process state (pages.go): the share
	// links' rate limits, the owner-push coalescing and page_responses' waits.
	pageState pageState

	// loginRate throttles password attempts on the human tier.
	loginRate rateLimiter
	// faro is the browser telemetry relay (faro_relay.go); nil = off.
	faro *faroRelay
	// scrollRate throttles the Terminal view's drag-to-scroll, per user
	// (mirror_scroll.go).
	scrollRate keyedRate

	// gt is the GoTrue wiring (accounts PR 4); nil unless UseGoTrue was
	// called. See accounts.go.
	gt *gotrueState
	// oidc is single sign-on (oidc_signin.go; UseOIDC), nil when off.
	oidc *oidcState

	// agentCLIPath is where the agent-facing CLI binary is read from.
	agentCLIPath string

	// readyCheck is the readiness probe's dependency check (e.g. a DB ping).
	readyCheck func(context.Context) error

	// extDefects are wiring mistakes found at UseExtensions time that must not
	// be served with. See handleReady.
	extDefects []string

	ext Extensions

	// --- agent activity bookkeeping ---
	activeAgentsMu  sync.Mutex
	activeAgents    map[string]agentPhase
	activeAgentsNow func() time.Time
	// turns counts chat turns per agent and lets the chief replacement close
	// one (turn_gate.go).
	turns turnGate
	// chatBusyWait / chatBusyPoll bound how long a typed message waits for the
	// agent's turn in flight (chat_busy.go); zero = the defaults.
	chatBusyWait time.Duration
	chatBusyPoll time.Duration
	// chatHTMLEvery is how often, at most, this server's chat streams render
	// a reply's html (chat_stream.go); zero = chatStreamHTMLEvery. A test sets
	// it before its socket opens.
	chatHTMLEvery time.Duration
	// buildVersion is the build this server reports (Server.version); empty =
	// BuildVersion. A test sets it instead of reassigning BuildVersion.
	buildVersion string
	// updates is the update check (updates.go, UseUpdates); nil when it is
	// off. deployMode is how this server was deployed (UseDeployMode).
	// updateLock is the server-wide one-update-at-a-time lock
	// (UseUpdateLock); nil uses updateLockMem, this process's own.
	updates       UpdateSource
	deployMode    string
	updateLock    updatelock.Store
	updateLockMem updatelock.Mem
	// turnRoleChecked, test-only (nil in production): called when a member's
	// turn on a team agent has passed turnActingContext's first role read, so
	// a test can change the membership between that read and the send.
	turnRoleChecked func(a agents.Agent)
	// routeAnswersCap is how many owed route answers one combined turn carries
	// (deliverRouteAnswers); zero = routeAnswersPerTurn. A test lowers it.
	routeAnswersCap int
	// sessionTurns counts the turns running per chat session, which is what
	// draws a reloaded page's "working…" (session_turns.go).
	sessionTurns sessionTurnCount
	// freshPrimaries holds each chief (by id) a fresh primary is being made
	// for, switch and handover (chief_chats.go handleChiefFreshPrimary).
	freshPrimaries sync.Map
	// replacedPrimaries holds each chat (by session id) a fresh primary
	// archived in this process, with the primary that replaced it: an owner's
	// line typed into it from a page still showing it is refused
	// (refuseReplacedPrimary), never run in the archived conversation.
	replacedPrimaries sync.Map
	// continuing holds each SOURCE chat (by session id) being continued in a
	// new session, handover included (chief_continue.go handleChiefContinue).
	continuing sync.Map
	// chiefLimit is each owner's open "every Claude account at its limit"
	// notice (chief_limit.go).
	chiefLimit chiefLimitState
	// turnSessions is the chat session of each agent's running turn
	// (turn_session.go): where an owner card it raises is answered.
	turnSessions turnSessionRegistry
	// turnInputs is the input row of each agent's running turn
	// (turn_session.go): the owner's line a tool call answers.
	turnInputs turnInputRegistry
	// turnRecords is each agent's running turns as the doors started them
	// (turn_session.go): a serial of the turn's own and its trigger.
	turnRecords turnRecordRegistry
	turnSerial  atomic.Int64

	// sendQueue is the send queue's dispatcher (send_queue.go); nil until
	// RunSendQueue starts it.
	sendQueueMu sync.Mutex
	sendQueue   *sendqueue.Dispatcher
	// sendQueueClock is the queue's clock; nil is time.Now (a test sets it).
	sendQueueClock func() time.Time
	// callInviteWaits is each call-invite paste's back-off while HQ cannot be
	// reached (call_invite.go), on sendQueueClock.
	callInviteWaits callInviteBackoff
	// focusRefresher runs session focus refreshes (focus.go); built once, on
	// first use, from the extensions.
	focusOnce      sync.Once
	focusRefresher *focus.Refresher

	// suggestIdleWaitFor overrides suggestIdleWait (a test's; 0 = the
	// constant).
	suggestIdleWaitFor time.Duration

	// --- debounced task notifications, one buffer PER OWNER (push_task.go) ---
	taskCreateAfter  afterFunc
	createdBuf       ownerBuffer[createdTaskRef]
	taskCommentAfter afterFunc
	commentBuf       ownerBuffer[commentedTaskRef]

	// pushLimit is the per-owner notification rate cap (push_routes.go).
	pushLimit ownerRateLimit
	// appPushLimit is the owner's own budget for the `app` event
	// (appOwnerBurst, push_routes.go): knocks never spend pushLimit.
	appPushLimit ownerRateLimit
	// phoneSummaries keeps each owner's last computed phone summary
	// (phone_summary.go); phoneSignals says when their phones are told that it
	// changed (phone_signal.go).
	phoneSummaries phoneSummaries
	phoneSignals   phoneSignals
	// notifySenders is the per-SENDER cap on the notifications an agent or a
	// session sends its owner itself — notify_owner and page_update's push
	// (notify_owner.go), each its own bucket per sender.
	notifySenders senderRateLimit
	// appNotifies is the cap on an `app` plugin's knock notifications
	// (plugin_notify.go): per (plugin, ref) and per plugin.
	appNotifies appNotifyLimit
	// serverTasks is a server app's task-write caps (plugin_server.go):
	// per (app, person) and per app.
	serverTasks serverTaskLimit
	// ownersChecks is a server app's POST /plugin/v1/owners/check cap.
	ownersChecks ownersCheckLimit
	// browserRefusals throttles the browser listener's refusal log line,
	// one a minute per route or door (browser_listener.go).
	browserRefusals browserRefusalLogs
	// pushOffLogged: the "push is not configured" drop has been logged once
	// (logPushOff). On a server with no push at all every notification is
	// dropped, so it is said once rather than once per notification.
	pushOffLogged atomic.Bool
	// charterNoKeyLogged is the owners (int64 → true) whose missing model key
	// the charter summary pass has logged since boot (logCharterSummaryPass):
	// a configuration, said once per owner, not once per type per pass.
	charterNoKeyLogged sync.Map
	// personOwners remembers the owner ids known to be persons (never
	// teams; users.kind never changes), so the push fan-out
	// (teamPushRecipients) reads nothing for them after the first time.
	personOwners sync.Map
	// teamOwners remembers the owner ids known to be teams, so a failed
	// recipient read is counted as a dropped TEAM push only for a team
	// (teamPushRecipients).
	teamOwners sync.Map
	// capHolds is each owner's officer hold notices shown and not yet ended
	// — a cap hold (officerCapHoldNotice) or a held auto-restart
	// (officerAutoRestartNotice) — by tag: the team sweep's "officer cap
	// holds" kind reads them. In memory, as the episode is.
	capHoldsMu sync.Mutex
	capHolds   map[int64]map[string]bool
	// teamLive is every open request a member holds on a team's surface — a
	// team agent's terminal, a team host's view, an event stream subscribed
	// to the team — by team and member, so a removal, a downgrade or the
	// membership sweep ends it (team_live.go). teamLiveEvery overrides the
	// sweep's interval (tests; 0 = DisableSweepInterval).
	teamLive      teamLiveSet
	teamLiveEvery time.Duration
	// shareLive is every open view a session share link holds, and the
	// link lookups' failure counts (session_share.go). shareLiveEvery
	// overrides its sweep's interval (tests).
	shareLive      shareLiveSet
	shareLiveEvery time.Duration
	// deviceLimits throttle the pairing route and the device tier
	// (devices.go).
	deviceLimits deviceLimits

	taskProvisionedMu       sync.Mutex
	taskProvisionedNotified map[int64]bool

	// agentOutcomes is the outcome tracker's in-process state (agent_outcome.go):
	// activity-write throttling and the turns open in this process.
	agentOutcomes outcomeTracker

	// chiefReply is the "your chief replied" push's in-process state
	// (chief_reply_push.go): which chief chats an open page is showing, and
	// when each chief last filed an ask.
	chiefReply chiefReplyState

	// hostOutcomes serializes the host-dispatch outcome reconciler and drops a
	// snapshot older than one it applied (host_dispatch_outcome.go).
	hostOutcomes hostOutcomeSeq

	taskDoneMu       sync.Mutex
	taskDoneNotified map[int64]bool

	// taskReapAfter is the idle window the stale-task reaper uses.
	taskReapAfter time.Duration
	// boardWithinOverride overrides the Tasks document's board-build bound
	// (shellBoardWithin, the const) when positive — for tests.
	boardWithinOverride time.Duration
	// agentReapStoppedAfter is how long an agent may stay stopped before the
	// stopped-agent reaper destroys it (agent_reap.go); <= 0 is off.
	agentReapStoppedAfter time.Duration
	// wakeNudge asks RunAgentSleep to look at what waits now (agent_wake.go);
	// wakeDeliveries is the agents this process is handing waiting messages to.
	wakeNudge      chan struct{}
	wakeDeliveries agentSet
	// wokenTurns counts the turns that are a message that waited (keepOverMove).
	wokenTurns turnCount
	// wakeWork and sleepWork bound what the two sweeps run at once; sleepAsked
	// is when an agent that stayed awake may be asked again (agent_sleep.go).
	wakeWork, sleepWork keyedWork
	sleepAsked          askAgain
	// sleepStays logs why an agent stays awake, once per reason.
	sleepStays repeatlog.Limiter
	// roomBeing is the room being made, by owner (makeRoom); roomGroup is all
	// of that work.
	roomMu    sync.Mutex
	roomBeing map[int64]*roomWork
	roomGroup sync.WaitGroup
	// sleepMarked, when set (tests only), runs between a sleep's mark and its
	// look at what the agent is doing: where a message races it.
	sleepMarked func(agents.Agent)
	// reapInstancesWithin bounds the stopped-agent reaper's read of the
	// provisioner's instances (agent_reap.go).
	reapInstancesWithin time.Duration

	// officerRT is the officer runtime (officers.go); nil when no officer is
	// declared (EnableOfficers).
	officerRT *officerRuntime
	// officerStore is the built-in officer backend's store (EnableOfficerStore);
	// nil while it is off.
	officerStore *builtin.Store
	// officerLapseNext is when the officer sweep next reads the items due to
	// lapse (officerLapseDue: a day-scale bound, read every
	// officerLapseEvery, not every sweep).
	officerLapseMu   sync.Mutex
	officerLapseNext time.Time
	// charterKick wakes RunCharterSummaries (charter_summary.go), made once
	// by charterSummaryKicks.
	charterKick     chan struct{}
	charterKickOnce sync.Once
	// lander is the merge queue (EnableLander, lander.go); nil while off.
	lander *landerRuntime
	// hostJobs is scheduled host jobs' store (EnableHostJobs, hostjobs.go);
	// nil while they are off. hostJobsNow is its clock (nil: time.Now; a test
	// sets it).
	hostJobs    *hostjobs.Store
	hostJobsNow func() time.Time
	// hostJobReports is why a host's last jobs message could not be
	// recorded, per (owner, host), and its Attention item (hostjobs.go).
	hostJobReports hostJobReportErrs
	// officerChats is the operator chats' turns in flight on this replica
	// (officer_operator_chat.go).
	officerChats operatorChats
	// spawnLender is the host spawns' team lending (EnableHostSpawnLending,
	// officer_spawn_share.go); nil with no database.
	spawnLender officers.HostSpawnLender
	// chiefLLM is the admin's chief's place on the LLM proxy (chief_llm.go).
	// nil unless EnableChiefLLM was called; while nil, every chief is refused
	// by POST /llm/v1/messages as any non-routine agent is. Once set, only the
	// admin's chief is served, and any other user's chief is refused 403.
	chiefLLM *chiefLLMRuntime
	// chiefSessions is the admin's chief's OpenRouter sessions' spend door
	// (chief_session_llm.go). nil unless EnableChiefSessionsLLM was called;
	// while nil, every request carrying X-Muster-Chief-Session is refused 400.
	chiefSessions *chiefSessionsRuntime
	// codex is Codex in containers (codex_containers.go); nil unless
	// EnableCodexContainers was called: then no chat is offered on it, and both
	// its doors refuse.
	codex *codexContainers
	// previewChat is chat inside a preview (preview_chat.go); nil when no
	// management key is configured: its doors then say it is not set up.
	previewChat *previewChatRuntime

	// taskLeader is the cross-process singleton gate for the background loops.
	taskLeader LeaderGate

	// connectProxy is the connector proxy, built by UseExtensions when a
	// connector store is wired. See connectors.go.
	connectProxy *connectors.Proxy
	// pgExec runs postgres connectors' queries (connector_tools.go's
	// postgres_query), built by UseExtensions with connectProxy. Its pools
	// outlive a re-wiring only until the next UseExtensions closes them.
	pgExec *connectors.PostgresExecutor

	// principalProbe, when set, is called by admit (principal.go) with every
	// request it hands to a handler. TEST-ONLY: nothing in production sets it,
	// and it exists so principal_test.go can observe the principal at the
	// hand-off without running the handler.
	principalProbe func(*http.Request)
	// serverNobodyProbe, when set (tests only), sees each request a server
	// app's acts-as-nobody route hands on (admitServerPlugin with no subject),
	// which carries NO principal, so principalProbe does not see it.
	serverNobodyProbe func(*http.Request)

	// sessionUserOverride, when set, names the user a valid browser session
	// acts as (principal.go's sessionUserID). TEST-ONLY until PR 4's GoTrue
	// mode resolves the session's user for real.
	sessionUserOverride func(*http.Request) int64

	// droppedEventProbe, when set, is called with every event publish drops
	// for naming no owner. TEST-ONLY: the positive control for "no production
	// path broadcasts without an owner".
	droppedEventProbe func(sse.Event)
}

// LeaderGate is the cross-process singleton gate the background loops consult.
//
// 🔴 DECLARED HERE, CONSUMER-SIDE, RATHER THAN IMPORTED FROM THE DATABASE
// PACKAGE. The implementation is a Postgres session advisory lock, which means
// it belongs to whatever owns the pool — and this package must be buildable,
// and testable, without one. Upstream this was a concrete type from the db
// package and the coupling was invisible until the carve tried to move the
// loops without the pool.
type LeaderGate interface {
	// TryAcquire reports whether this process currently holds the lease.
	TryAcquire(ctx context.Context) bool
}

// RouterPort is everything muster asks of the permission router it was
// extracted from.
//
// 🔴 IT IS ONE INTERFACE, DECLARED CONSUMER-SIDE, SO "WHAT muster STILL NEEDS
// FROM THE OTHER SERVICE" IS A LIST A READER CAN COUNT. That is the number the
// extraction is judged on: every method here is a coupling that survived, and
// an interface that grows is the extraction going backwards. internal/router
// implements it over HTTP; a test implements it in memory.
//
// ⚠ A nil RouterPort IS A SUPPORTED DEPLOYMENT. muster runs standalone — the
// board, the agents, the connectors and the repos all work — and the four
// features below degrade, each saying so where a human can see it.
type RouterPort interface {
	SessionLivenessProbe
	// PublishEvent puts one event on the router's SSE bus.
	PublishEvent(ctx context.Context, name, data string) error
	// Notify fans a notification out to the router's push subscriptions.
	Notify(ctx context.Context, n RouterNotification) error
	// Directories returns distinct working directories the router has observed.
	Directories(ctx context.Context, query string, limit int) ([]string, error)
	// SessionMeta returns what the router knows about one session, and whether
	// it holds a record at all.
	//
	// 🔴 IT IS SEPARATE FROM SessionsExisting RATHER THAN A WIDER VERSION OF IT,
	// AND THE NARROWNESS OF THE OTHER ONE IS THE REASON. The decorator that
	// composes DetailAvailable wants ONE BIT per id and must not be able to reach
	// for a project, a cwd or a transcript — a port that can is a port a future
	// handler will use to render another service's data. This method serves the
	// WRITE path, which genuinely needs the project/cwd to denormalise onto the
	// link row, and it is a single lookup rather than a batch because its caller
	// links one session at a time.
	SessionMeta(ctx context.Context, sessionID string) (SessionMeta, bool, error)
}

// SessionMeta is what the router can say about one session.
type SessionMeta struct {
	SessionID string
	Project   string
	Cwd       string
	Host      string
}

// RouterNotification is the notification body RouterPort.Notify takes.
type RouterNotification struct {
	Type  string
	ID    string
	Title string
	Body  string
	Tag   string
	Data  map[string]string
	// Ask (an attention ask's chips) and Update (a re-push replacing the
	// notification under the same tag) reach a paired phone's payload v2 only
	// (push.Payload); the router and the browser never see them.
	Ask    *push.V2Ask
	Update bool
	// AskActions: payload v2 offers Ask's signed actions (device_actions.go).
	AskActions bool
	// AskOptionsOnly: of those, only an answer per option (push.Payload's;
	// an officer's task's dispatch card, officer_card.go).
	AskOptionsOnly bool
	// Actions: signed actions that are not an ask's (a connector request's
	// Approve and Deny, push.ConnectorActions), for payload v2 only.
	Actions []push.V2Action
	// Draft: an officer draft's phone decision card for a draft_media phone
	// (push.V2Draft, phone_decisions.go), for payload v2 only, with Ask.
	Draft *push.V2Draft
	// TitleKeep is a part of Title the title rule keeps verbatim
	// (textplain.TitleKeeping): a mirrored window's tmux target. "" for none.
	TitleKeep string
	// CodenameTitle is the title to send INSTEAD of Title when the owner
	// turned on "Start notification titles with the tmux name" (the one rule,
	// names.go codenameTitle, made it: the window's codename first), with
	// CodenameKeep its TitleKeep. "" for a push that names no mirrored window:
	// it always sends Title. goNotify decides, once, per owner.
	CodenameTitle, CodenameKeep string
	// Silent: a quiet re-show of a notification already alerted for
	// (push.Payload.Silent — browsers that honour it only). Muster-native push
	// only; the router is never sent an attention notification.
	Silent bool
	// skip is a member of the owning TEAM this notification is not sent to:
	// the person whose own action it reports (a team task comment's author,
	// teamTaskCommented). 0 for none; it never touches a personal owner.
	skip int64
	// managersOnly sends a TEAM-owned notification to the team's managers
	// alone (teamPushRecipients): a push only a manager can act on, a team
	// agent's connector request (onConnectorRequested). It never touches a
	// personal owner.
	managersOnly bool
	// wait, when set, is Done once this notification has been handed to every
	// recipient's devices (or refused): the disable sweep waits on it before
	// the disable deletes the person's phones (team_withdraw.go).
	wait *sync.WaitGroup
	// unmuted: a withdrawal no toggle can silence (withdrawSettled). Read
	// only for push.EventResolved.
	unmuted bool
	// pushKind is the notification's kind (push.Kinds) when its event's
	// default (push.EventKinds) is not it: set by the attention sends, whose
	// one event carries asks, confirmations, waiting sessions and officers'
	// notices. "" for the event's default.
	pushKind push.Kind
	// inlineAsk is the ask this notification is about when it may draw
	// option buttons (an attention ask, not a confirmation): goNotify asks
	// askAnswersByTap — the chat ask cards' own rule, for one tap — for EACH
	// recipient, so a team's ask or one not plain draws Open alone.
	inlineAsk *attention.Ask
	// outcome, when set, is told what became of this notification for each
	// recipient — delivered to n devices, or the drop's reason
	// (pushDrop*) — by goNotify, the one place that decides it. Set with
	// wait, a caller can REPORT the outcome instead of guessing it
	// (notify_owner's result, notify_owner.go).
	outcome *pushOutcome
}

// pushOutcome collects what goNotify decided for one notification, per
// recipient. Safe for the fan-out goroutine and a waiting reader.
type pushOutcome struct {
	mu        sync.Mutex
	delivered int      // devices (and the router, counted 1) that accepted it
	devices   int      // devices asked
	drops     []string // a reason per recipient that got nothing
}

func (o *pushOutcome) addDelivered(devices, delivered int) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.devices += devices
	o.delivered += delivered
}

func (o *pushOutcome) addDrop(reason string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.drops = append(o.drops, reason)
}

// read is the outcome so far: how many accepted it, how many were asked, and
// the drop reasons.
func (o *pushOutcome) read() (delivered, devices int, drops []string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.delivered, o.devices, append([]string(nil), o.drops...)
}

// rateLimiter is a fixed-window counter. A token bucket would be smoother; a
// window is three fields and no goroutine, and the property that matters — a
// hard ceiling on attempts per minute — is the same.
//
// Two uses: allow gates an attempt before it runs (the scroll limiter, keyed
// per user); fail counts an attempt only after it was judged wrong, and over
// reads the count without adding to it (the operator-password count,
// Server.loginRate: passwordGate refuses only an unknown device with it).
type rateLimiter struct {
	mu          sync.Mutex
	windowStart time.Time
	count       int
}

// over reports whether the window at now already holds burst or more
// attempts, without recording one.
func (l *rateLimiter) over(now time.Time, burst int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.windowStart) >= window {
		l.windowStart = now
		l.count = 0
	}
	return l.count >= burst
}

// fail records one FAILED attempt at now and reports whether the window is
// now past burst (the caller answers that failure 429). It is never consulted
// for an attempt that succeeded, so it cannot refuse a correct credential.
func (l *rateLimiter) fail(now time.Time, burst int, window time.Duration) (over bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.windowStart) >= window {
		l.windowStart = now
		l.count = 0
	}
	l.count++
	return l.count > burst
}

// allow reports whether one more attempt may proceed at now, and records it.
func (l *rateLimiter) allow(now time.Time, burst int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.windowStart) >= window {
		l.windowStart = now
		l.count = 0
	}
	if l.count >= burst {
		return false
	}
	l.count++
	return true
}

// --- retention windows ------------------------------------------------------
const (
	// chatRetention bounds chat_messages (the agent web-chat transcript).
	chatRetention = 90 * 24 * time.Hour
	// connectorAuditRetention bounds connector_audit (proxied requests and grant
	// decisions).
	connectorAuditRetention = 90 * 24 * time.Hour

	// defaultTaskReapAfter is how long a task may sit untouched before the
	// sweep tags it stale.
	defaultTaskReapAfter = 7 * 24 * time.Hour

	// TaskReapInterval is how often the idle-task reaper sweeps.
	//
	// 🔴 IT IS NOT THE RETENTION INTERVAL, AND THE DIFFERENCE IS A FIXED BUG
	// RATHER THAN A PREFERENCE. The reap used to ride a 24h ticker, whose first
	// tick lands a full interval after boot — so whether it ran at all was
	// decided by whether the pod outlived a deploy, and it usually did not.
	TaskReapInterval = 30 * time.Minute
)

// staleTaskTag is the tag the idle-task reaper adds. It is a DESCRIPTIVE tag with
// no reserved namespace, so an operator can delete the chip from the Edit modal
// like any other; nothing in this codebase removes it automatically, and
// re-flagging deliberately does not depend on it — see notes.ReapCommentAuthor.
const staleTaskTag = "stale"

// New builds a Server. Attach dependencies with UseExtensions before Handler.
func New(bus *sse.Broadcaster, authCfg AuthConfig, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.Default()
	}
	return &Server{
		asks:                    askq.New(),
		appPushLimit:            ownerRateLimit{burst: appOwnerBurst},
		contentReviewLimit:      ownerRateLimit{burst: contentReviewBurst},
		bus:                     bus,
		logger:                  logger,
		auth:                    authCfg,
		startedAt:               time.Now(),
		now:                     time.Now,
		waitingGrace:            EpisodeWaitingGrace,
		agentCLIPath:            defaultAgentCLIPath,
		activeAgents:            make(map[string]agentPhase),
		activeAgentsNow:         time.Now,
		taskCreateAfter:         realAfterFunc,
		taskCommentAfter:        realAfterFunc,
		taskProvisionedNotified: make(map[int64]bool),
		taskDoneNotified:        make(map[int64]bool),
		taskReapAfter:           defaultTaskReapAfter,
		agentReapStoppedAfter:   DefaultAgentReapStoppedAfter,
		wakeNudge:               make(chan struct{}, 1),
		reapInstancesWithin:     defaultAgentReapInstancesWithin,
		passkeyChallenges:       boundedWindow{cap: passkeyChallengeCap},
	}
}

// UseRouter attaches the permission-router client. Call before Handler.
//
// ⚠ A nil port is the standalone deployment and is supported; see RouterPort.
func (s *Server) UseRouter(r RouterPort) { s.router = r }

// UseApprovalGate attaches the queue the claude-code approval relay
// (approvals.go) files cards through, and nothing else uses. A nil gate is
// supported: the relay answers 503 and every prompt falls back to the terminal.
func (s *Server) UseApprovalGate(g GatePort) { s.approvalGatePort = g }

// SetTaskReapAfter overrides the idle window the stale-task sweep uses.
func (s *Server) SetTaskReapAfter(d time.Duration) { s.taskReapAfter = d }

// SetReadyCheck installs the readiness probe's dependency check (e.g. a DB ping).
func (s *Server) SetReadyCheck(fn func(context.Context) error) { s.readyCheck = fn }

// SetTaskLeaderGate installs the cross-process singleton gate for the
// background loops: RunTaskRetention and RunTaskReap.
//
// A nil gate leaves the loops unguarded, which is the single-process dev path.
func (s *Server) SetTaskLeaderGate(g LeaderGate) { s.taskLeader = g }

// leadsTaskLoops reports whether this process may run a background loop body.
func (s *Server) leadsTaskLoops(ctx context.Context) bool {
	if s.taskLeader == nil {
		return true
	}
	return s.taskLeader.TryAcquire(ctx)
}

// Handler builds the http.Handler for the whole service.
func (s *Server) Handler() http.Handler {
	return s.withMiddleware(s.routedMux())
}

// routedMux is every route behind the browser listener's doorless rule
// (browser_listener.go): Handler without the middleware.
func (s *Server) routedMux() http.Handler {
	mux := http.NewServeMux()
	s.registerAll(mux)
	return s.browserListenerGate(mux)
}

// --- route registration -----------------------------------------------------

// registerAll wires every muster route onto mux.
//
// 🔴 IT IS THE ONLY REGISTRATION SITE IN THE MODULE, AND THE ROUTE GATE RESTS
// ON THAT. RegisterRoutes (routes.go) calls exactly this, against a bare
// server; Handler calls it against the real one. A second registration site
// would make the golden a record of a subset while reading as a record of the
// whole — which is the failure the gate exists to prevent, so
// TestRoutePatternScannerCanSeeALiteralRoute derives the set of literal route
// patterns from the sources and checks it against what the recorder saw.
//
// 🔴 NO `if dep == nil { return }` MAY APPEAR IN THIS CALL TREE. See the
// package doc. TestRegistrationIsIndependentOfDependencies is the mechanical
// check, and it is a RELATIONSHIP guard — it records twice, from two different
// servers, and compares — not a count.
func (s *Server) registerAll(mux Mux) {
	// --- Open: no app auth. Health, assets, PWA. ---
	//
	// /metrics is NOT here: it is served only on its own listener
	// (MetricsHandler, MUSTER_METRICS_PORT), never on a port the public edge
	// routes to.
	//
	// ⚠ "Open" here means muster asks for no session — and do not assume an edge
	// in front of it asks either. A deployment that relies on muster's own
	// sign-in (per-user accounts, invites) has no forward-auth gate. muster's
	// browser listener refuses /readyz and every machine door itself
	// (browser_listener.go), so an edge need not, but /health, /static/,
	// /manifest.webmanifest, /sw.js and /.well-known/assetlinks.json are
	// reachable by anyone. Keep every one of them free of anything per-user
	// (pwa.go).
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.Handle("GET /static/", staticHandler())
	// PWA: served from root so the service worker's scope is "/" and the
	// manifest resolves relative to the document root.
	mux.HandleFunc("GET /sw.js", s.handleServiceWorker)
	mux.HandleFunc("GET /manifest.webmanifest", s.handleManifest)
	// Digital Asset Links for the Android app's passkeys (assetlinks.go):
	// fetched by Android with no session; 404 when not configured.
	mux.HandleFunc("GET "+AssetLinksPath, s.handleAssetLinks)
	// Browser/PWA auto-fetches we do not serve an asset for: answer 204 (open,
	// no auth) so they stop generating 404 noise.
	mux.HandleFunc("GET /favicon.ico", handleNoContent)
	mux.HandleFunc("GET /apple-touch-icon.png", handleNoContent)
	mux.HandleFunc("GET /apple-touch-icon-precomposed.png", handleNoContent)

	// --- The human login tier: open by necessity, since it is how a caller
	// stops being anonymous. ---
	s.registerLoginRoutes(mux)
	// Accounts PR 5: the invitee's page, the password reset (open, like
	// login), and the admin pages (requireAdmin).
	s.registerInviteRoutes(mux)
	// Single sign-on (oidc_signin.go): open like login, and Account's link,
	// unlink and confirm (requireSession). 404 while it is off.
	s.registerOIDCRoutes(mux)
	s.registerAdminRoutes(mux)
	s.registerTeamPages(mux)
	s.registerAccountTeams(mux)
	s.registerOfficerSpawnPages(mux)
	s.registerTeamOfficerPages(mux)
	s.registerOfficerPages(mux)
	s.registerTeamChiefPages(mux)
	s.registerTeamConnectorPages(mux)
	// A team's host tokens (team sharing 2b.2, team_hosts_page.go).
	s.registerTeamHostPages(mux)
	// Joining a machine from the browser (host_join.go): `muster host join`'s
	// doors and Account → Hosts.
	s.registerHostJoinRoutes(mux)
	s.registerTeamPluginPages(mux)
	// Instance branding (branding.go): the public instance document and
	// logo images, and the admin's writes (requireAdminRole).
	s.registerBrandingRoutes(mux)
	s.registerThemeRoutes(mux)
	s.registerAppearanceRoutes(mux)
	s.registerUpdateRoutes(mux)
	// Personal API tokens (accounts PR 6): /api/whoami, /api/tokens, /account/tokens.
	s.registerAPITokenRoutes(mux)
	// A narrow key a machine requests and its owner approves on their phone
	// (token_request.go): a mirror host token's own door.
	s.registerTokenRequestRoutes(mux)
	// The machine job API (jobs.go): the service tier only.
	s.registerJobRoutes(mux)
	// Claude account utilization (cc_usage.go): the service tier or an
	// account-usage token.
	s.registerCCUsageRoutes(mux)
	// Paired devices (the Android app, Phase 1): the pairing code, Account →
	// Devices, and the /api/device/* tier (devices.go).
	s.registerDeviceRoutes(mux)

	// --- The SPA shell. Each tab is a real route (deep-linking + back/forward);
	// they all serve the shell with the matching tab active, derived from the
	// path. ---
	//
	// 🔴 THE SET IS DERIVED FROM ui.TabKeys, NOT TYPED OUT. Upstream kept a
	// hand-written run of HandleFunc calls beside a hand-written tab registry and
	// its own comment records the result: a "sixth tab registry" that no
	// structural test could see, where a tab present in the nav and absent from
	// the route table still rendered — with the wrong heading, from the fallback
	// branch, silently. Deriving the routes from the same slice the nav is
	// derived from removes the failure mode instead of testing for it.
	mux.HandleFunc("GET /{$}", s.requireSession(s.handleIndex))
	for _, tab := range ui.TabKeys() {
		mux.HandleFunc("GET /"+tab, s.requireSession(s.handleIndex))
	}
	// The retired Agents list page's URL: home's redirect, or the onboarding
	// page when home has nowhere to go (nav_agents.go).
	mux.HandleFunc("GET "+ui.HomeFallbackPath, s.requireSession(s.handleAgentsHome))
	mux.HandleFunc("GET /events", s.requireSession(s.handleEvents))
	// The sidebar's agent list (nav_agents.go): a partial every nav document loads.
	mux.HandleFunc("GET "+ui.NavAgentsPath, s.requireSession(s.handleNavAgents))
	mux.HandleFunc("GET "+ui.NavWaitingPath, s.requireSession(s.handleNavWaiting))
	// The sidebar as a document of its own, which a page's own view opens in a
	// frame (nav_agents.go).
	mux.HandleFunc("GET "+ui.NavFramePath, s.requireSession(s.handleNavFrame))
	// The sidebar's Asks tab (nav_asks.go): read once the tab is shown.
	mux.HandleFunc("GET "+ui.NavAsksPath, s.requireSession(s.handleNavAsks))
	// Its Pages tab (nav_pages.go): the same.
	mux.HandleFunc("GET "+ui.NavPagesTabPath, s.requireSession(s.handleNavPages))
	// A session view's Preview button (plugin_chip.go), which its slot polls.
	mux.HandleFunc("GET "+ui.PreviewButtonPath, s.requireSession(s.handlePreviewButton))
	// Its panel's Pages tab: the window's session's pages.
	mux.HandleFunc("GET "+ui.SessionPagesPath, s.requireSession(s.handleSessionPages))
	// And its Asks tab: the window's sessions' asks (session_asks.go).
	mux.HandleFunc("GET "+ui.SessionAsksPath, s.requireSession(s.handleSessionAsks))
	// The browser telemetry relay (faro_relay.go): a signed-in page's Faro
	// batches, forwarded to MUSTER_FARO_UPSTREAM; 404 while it is unset.
	mux.HandleFunc("POST "+FaroRelayPath, s.requireOperatorWrite(s.handleFaroRelay))
	// The manifest's share_target. Session-gated like the shell it renders; a
	// GET, so a share that meets the login page survives the round trip in
	// ?next=. It writes nothing — see handleShare.
	mux.HandleFunc("GET /share", s.requireSession(s.handleShare))
	// The desktop app badge's count. Session-gated: it is task data.
	mux.HandleFunc("GET /ui/tasks/review-count", s.requireSession(s.handleReviewCount))
	mux.HandleFunc("GET /ui/chief/panel", s.requireSession(s.handleChiefPanel))
	// 🔴 THREAD SEARCH IS requireSession AND ONLY requireSession. It returns
	// MESSAGE CONTENT — an excerpt cut out of a chat message body — so no machine
	// credential may reach it, however many neighbouring routes those credentials
	// open. TestChiefThreadSearchIsOperatorOnly asserts the refusals.
	mux.HandleFunc("GET /ui/chief/threads/search", s.requireSession(s.handleChiefThreadSearch))
	// chief is the reserved-name agent; nothing else can create one.
	mux.HandleFunc("POST /chief/provision", s.requireSession(s.requireLifecycleProvisioner(s.handleChiefProvision)))
	// Replacing the chief (chief_replace.go): delete + re-create on another kind,
	// behind an explicit confirm. requireArmedHookToken: a machine write that
	// destroys an agent must not be served open on an unarmed server; a personal
	// token acts as its owner.
	mux.HandleFunc("POST /api/chief/replace", s.requireArmedHookToken(s.requireLifecycleProvisioner(s.handleChiefReplace)))
	// The chief's per-user on/off switch on the Account page (chief_toggle.go).
	mux.HandleFunc("POST "+accountChiefPath, s.requireOperatorWrite(s.handleAccountChief))
	// Account → Chief → Runs on (chief_host.go): the chief on one of the
	// caller's machines. Refused unless MUSTER_CHIEF_RUNTIME=host.
	// It takes a FRESH sign-in, the join approval's gate (chiefHostGate).
	mux.HandleFunc(chiefHostGate.route, s.requireOperatorWrite(s.requireFreshSignIn(s.handleAccountChiefHost, chiefHostGate)))
	// "Show tmux sessions" on the Account page (notify_prefs.go).
	mux.HandleFunc("POST "+accountNotifyTmuxPath, s.requireOperatorWrite(s.handleAccountNotifySwitch))
	mux.HandleFunc("POST "+accountNotifyCodenamePath, s.requireOperatorWrite(s.handleAccountNotifySwitch))
	// "Let sessions answer routed requests without confirming" on the Account
	// page (route_reply_pref.go).
	mux.HandleFunc("POST "+accountRouteReplyNoConfirmPath, s.requireOperatorWrite(s.handleAccountRouteReplyNoConfirm))

	s.registerNotesRoutes(mux)
	s.registerAgentRoutes(mux)
	// Pins (internal/pins): the session switcher's pin toggle, 404 without a store.
	s.registerPinRoutes(mux)
	// Session tags (internal/sessiontags): the ⋯ menu's tag editor, 404 without a store.
	s.registerSessionTagRoutes(mux)
	s.registerSessionNameRoutes(mux)
	s.registerSessionDriftRoutes(mux)
	// The send queue (internal/sendqueue): Queue, its list, Cancel; 404 without a store.
	s.registerSendQueueRoutes(mux)
	// Focus history (internal/focus): one page of a session's past focus; 404 without a store.
	s.registerFocusHistoryRoutes(mux)
	s.registerPaletteRoutes(mux)
	s.registerAgentSelfServiceRoutes(mux)
	s.registerConnectorRoutes(mux)
	s.registerLLMRoutes(mux)
	s.registerCredentialRoutes(mux)
	s.registerApprovalRoutes(mux)
	s.registerAgentWorkRoutes(mux)
	s.registerOfficerRoutes(mux)
	// The built-in officer store's admin API (officer_admin.go): 404 while it is off.
	s.registerOfficerAdminRoutes(mux)
	s.registerDeclaredOfficerRoutes(mux) // officer_declared.go
	// Scheduled host jobs (hostjobs.go): 404 while they are off.
	s.registerHostJobRoutes(mux)
	// The Lander (lander.go, lander_page.go): 404 while it is off.
	s.registerLanderRoutes(mux)
	s.registerMirrorRoutes(mux)
	// Suggested replies (suggest.go): the composer's set, its counts and the
	// per-user toggle.
	s.registerSuggestRoutes(mux)
	// Browser flows (internal/flows): /flows, /api/flows/jobs, /runner/flows/*.
	s.registerFlowRoutes(mux)
	// Plugins (internal/plugins): /plugins and /plugin/v1/*, 404 while off.
	s.registerPluginRoutes(mux)
	s.registerPreviewChatRoutes(mux)
	// Routing rules (routing_rules.go): /rules, 404 with plugins off; and the
	// chief's usage page (usage.go): /usage, 404 without a database.
	s.registerRoutingRuleRoutes(mux)
	s.registerUsageRoutes(mux)
	// The answer-attempt log's page (answers_page.go): /answers, 404 without a database.
	s.registerAnswersRoutes(mux)
	s.registerErrorRoutes(mux)
	// The attention queue (attention.go): /asks, its list and its badge; 404 without a store.
	s.registerAttentionRoutes(mux)
	// Reading the ask log (ask_log_read.go): /api/asks/log, /api/asks/summary and the Asks page's Log tab.
	s.registerAskLogReadRoutes(mux)
	// The fleet report with no chief turn (fleet_report_read.go): the owner's
	// token's /api/fleet-report and the /fleet-report page.
	s.registerFleetReportReadRoutes(mux)
	// The mirrored sessions' MCP door (mirror_mcp.go): a host's token, its own sessions; 404 without the mirror plugin.
	s.registerMirrorMCPRoutes(mux)
	// muster-native Web Push (push_routes.go): the subscribe flow and the
	// account page's Notifications section.
	s.registerPushRoutes(mux)
	// Dictation (transcribe.go): the message box's microphone.
	s.registerTranscribeRoutes(mux)
	// File attachments (uploads.go): the attach button, and the signed link.
	s.registerUploadRoutes(mux)
	s.registerAskMediaRoutes(mux)
	// Shareable pages (pages.go): the share links a viewer opens, and the
	// owner's Pages screen.
	s.registerPageRoutes(mux)
	// An owner-asks key's asks and pages (token_asks.go).
	s.registerTokenAskRoutes(mux)
	// An officer-relay key's reads and queue (token_relay.go).
	s.registerTokenRelayRoutes(mux)
	// An officer-items-read key's one read (token_officer_items.go).
	s.registerTokenOfficerItemsRoutes(mux)
	// A mirrored session's share links (session_share.go): the owner's Share
	// page, and the page a link's holder opens.
	s.registerSessionShareRoutes(mux)
	s.registerManagedRoutes(mux)
	// Full-access links and guest accounts (session_guest.go).
	s.registerSessionGuestRoutes(mux)
	// A shared session's previews (session_preview.go).
	s.registerSessionPreviewRoutes(mux)
	// `muster doctor`'s server half (doctor.go): the armed hook token's read.
	s.registerDoctorRoutes(mux)
	// The feature registry (features.go): the Features page.
	s.registerFeatureRoutes(mux)
}

// registerAgentSelfServiceRoutes wires the agent callback API. These are
// authenticated by the calling agent's unique hooks token (not a session), so an
// agent pod can read/comment/advance its task.
func (s *Server) registerAgentSelfServiceRoutes(mux Mux) {
	mux.HandleFunc("GET /agent/muster", s.requireAgentToken(s.handleAgentCLIDownload))
	mux.HandleFunc("GET /agent/task", s.requireAgentToken(s.handleAgentTask))
	mux.HandleFunc("POST /agent/task/comment", s.requireAgentToken(s.handleAgentTaskComment))
	mux.HandleFunc("PATCH /agent/task/status", s.requireAgentToken(s.handleAgentTaskStatus))
}

// --- open handlers ----------------------------------------------------------

func handleNoContent(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

// staticHandler serves web.Files under /static/: the embedded web/static
// directory and the generated files (the pages' scripts, web/generated.go).
func staticHandler() http.Handler {
	sub, err := fs.Sub(web.Files, "static")
	if err != nil {
		// web.Files always contains "static"; an error here is a programming
		// bug, not a runtime condition.
		panic("api: embedded static fs missing 'static' dir: " + err.Error())
	}
	files := http.StripPrefix("/static/", http.FileServerFS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 🔴 A MISSING FILE IS no-store, ANSWERED HERE. Go's file server drops
		// the handler's Cache-Control on its error path, so its 404 carried
		// none — and an edge that kept a script's 404 for minutes would turn
		// the seconds two builds overlap in a rollout into a page with no
		// code. A directory (the bare /static/ listing) goes to the file
		// server as before.
		rel := strings.TrimPrefix(strings.TrimPrefix(path.Clean(r.URL.Path), "/static"), "/")
		if rel == "" {
			rel = "."
		}
		if _, err := fs.Stat(sub, rel); err != nil {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", staticCacheControl(r.URL.Path, r.URL.Query().Get("v")))
		files.ServeHTTP(w, r)
	})
}

// staticCacheControl is the Cache-Control for a /static/ request.
//
// 🔴 ONLY A URL CARRYING THE FILE'S CURRENT HASH IS CACHED FOR LONG. Pages link
// web.Asset's /static/<file>?v=<content hash>: that URL names these exact
// bytes, so it is immutable. The bare path of a stylesheet, icon or vendored
// script is "no-cache" (stored, but revalidated): with no header at all, the
// edge applied its own max-age=14400 and served 0.43.0 the previous release's
// app.css for hours.
//
// 🔴 ANOTHER BUILD'S ?v= IS no-store, AND SO IS A PAGE SCRIPT'S BARE PATH. In a
// rollout a page rendered by one build can ask a pod of the other for its
// files, and this pod answers with ITS bytes (200) — deliberately: refusing
// would leave that page with no code at all, where the neighbouring build's
// script leaves it working. But those bytes are not the ones the URL names,
// so nothing may keep them under it, and no-cache did not ensure that: the
// CDN in front rewrites an origin no-cache into max-age=14400 on what the
// browser gets (measured), which left the wrong bytes in the HTTP cache for
// four hours — read by every load without the service worker and by the
// worker's own network fallback. no-store survives the CDN (measured). A
// /static/js/ path with no ?v= is linked by no page, so it is no-store too;
// the bare paths of the other files keep no-cache, which older cached
// documents link. The service worker also refuses such bytes on its own: it
// stores a script only when its body hashes to its ?v= (sw.js namesItsBytes;
// e2e/sw-install.test.mjs).
func staticCacheControl(path, v string) string {
	h := web.AssetHash(path)
	switch {
	case h != "" && v == h:
		return "public, max-age=31536000, immutable"
	case v != "", strings.HasPrefix(path, "/static/js/"):
		return "no-store"
	}
	return "no-cache"
}

// shellFeatures says which optional subsystems this server holds, for the
// documents that draw a navigation.
//
// 🔴 IT IS THE ONE DERIVATION, AND EVERY DOCUMENT GOES THROUGH IT. Four handlers
// render a document carrying the sidebar; deciding the tab set at each of them
// would be four copies of one predicate, which is the shape that ends up wrong at
// three of the four in the same direction. It reads the SAME field the handler
// guards on (Extensions.Connectors), so the page and the route cannot disagree about
// whether a subsystem exists.
//
// ⚠ IT IS NOT A READINESS OR PERMISSION CHECK. A tab hidden here is a surface the
// build does not have, not one this caller may not see — every route stays
// registered and answers for itself (see internal/api/routes.go).
//
// Admin (accounts PR 5) draws the sidebar's Admin link: the request's
// principal is an admin AND the admin pages have a store to serve. It is a
// LINK only — requireAdmin is what refuses a member, whatever the nav drew.
func (s *Server) shellFeatures(ctx context.Context) ui.Features {
	p, _ := authz.From(ctx)
	// ONE predicate for "an admin" (authz.IsAdmin): the Admin link adds the
	// admin pages' store to it; setup details (Features.Setup) take it alone.
	setup := authz.IsAdmin(ctx)
	officers := s.navOfficersVisible(ctx)
	// Connectors and Push also read the feature registry: it can
	// only take a control away (featureOff), never draw one over nothing.
	f := ui.Features{Connectors: s.ext.Connectors != nil && !s.featureOff(features.Connectors),
		Admin: setup && s.adminPagesServed(), Setup: setup, Push: s.pushServed() && !s.featureOff(features.Push),
		Attention: s.ext.Attention != nil, Pages: s.pagesOn(), Officers: s.officersOn(),
		// The sidebar's Officers section (internal/ui nav_officers.go): drawn
		// only when the viewer can see an officer — in memory, no read.
		OfficerRows: officers > 0, OfficerCount: officers,
		SnapUser: p.UserID, SnapBuild: s.version(), Brand: s.uiBrand(ctx), FleetDigest: s.ext.FleetDigest,
		// The Work report link (fleet_report_read.go): its history is focus's.
		FleetReport: s.ext.Focus != nil,
		// The app tabs (plugin_app.go): read only while plugins are on and
		// MUSTER_PLUGIN_ORIGINS is set.
		Apps: s.appTabs(ctx),
		// The settings registry's facts (internal/ui settings.go): which
		// settings pages exist here, all from memory. A session-share guest
		// has no account page, so no settings at all.
		Settings: s.settingsAccess(p)}
	// The version at More's foot, and a newer release (updates.go).
	s.updateFeatures(ctx, &f)
	return f
}

// settingsAccess is the settings registry's facts for principal p (internal/ui
// settings.go): which settings pages exist here, all from memory. A
// session-share guest has no account page, so no settings at all.
func (s *Server) settingsAccess(p authz.Principal) ui.SettingsAccess {
	return ui.SettingsAccess{Guest: p.Guest, GoTrue: s.auth.goTrueMode() && s.gt != nil, Teams: s.accountTeams() != nil,
		HostJoin: s.hostJoinServed(), Apps: s.adminAppsServed(), Appearance: s.appearanceServed(),
		Routing: s.ext.NotifyPrefs != nil && routesOn(s.ext)}
}

// settingsFeatures is the part of shellFeatures the settings tiles read —
// the role and the registry's facts — without the nav's reads (the app tabs).
// The SAME predicates as shellFeatures (authz.IsAdmin, adminPagesServed,
// settingsAccess), so a tile and a search result cannot disagree.
func (s *Server) settingsFeatures(ctx context.Context) ui.Features {
	p, _ := authz.From(ctx)
	setup := authz.IsAdmin(ctx)
	return ui.Features{Setup: setup, Admin: setup && s.adminPagesServed(), Settings: s.settingsAccess(p)}
}

// handleIndex serves the document shell. The active tab is derived from the
// request path so each tab deep-links.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	// `/` opens the chief's chat (nav_agents.go, redirectHome) — except the
	// service worker's offline copy, `/?shell=1`, which it fetches with
	// redirect:'manual' and would refuse as a redirect (web/static/sw.js).
	if r.URL.Path == "/" && r.URL.Query().Get(offlineShellParam) != "1" {
		s.redirectHome(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// /tasks?new=1 is the manifest's "New task" shortcut: the board with the
	// composer open. It is the same mechanism a share uses (ComposePage).
	if r.URL.Query().Get("new") == "1" && tabFromPath(r.URL.Path) == "tasks" {
		if err := ui.RenderComposePage(w, s.navFeatures(r), ""); err != nil {
			s.logger.Printf("error rendering composer page: %v", err)
		}
		return
	}
	// A shell document carries this user's board (and list) now: private keeps
	// every shared cache (an edge, a proxy) out of it, no-cache makes every
	// ordinary navigation ask again. NOT no-store, deliberately: that would also
	// take the document out of the back/forward cache and the HTTP-cache Back
	// that restoreJS catches up (viewDocumentCacheControl has the measurement);
	// sign-out's Clear-Site-Data: "cache" drops both copies.
	w.Header().Set("Cache-Control", shellDocumentCacheControl)
	tab := tabFromPath(r.URL.Path)
	// The global switcher bar (navFeatures) — not on the service worker's
	// offline copy, which is kept and shown later: its rows would be whatever
	// was recent when the copy was fetched.
	var feat ui.Features
	data := ui.ShellData{}
	if r.URL.Query().Get(offlineShellParam) == "1" {
		feat = s.shellFeatures(r.Context())
	} else {
		feat = s.navFeatures(r)
		data = s.shellData(r.Context(), tab, feat)
	}
	if err := ui.RenderPageWith(w, tab, feat, data); err != nil {
		s.logger.Printf("error rendering index page: %v", err)
	}
}

// shellDocumentCacheControl is what a shell document (handleIndex) says to
// caches. The same statement as a view document's, for the same reasons.
const shellDocumentCacheControl = viewDocumentCacheControl

// offlineShellParam, set to "1", asks for the shell WITHOUT its first-paint
// data: no board, no list — what the service worker stores as its offline "/"
// (web/static/sw.js, SHELL_FETCH).
//
// 🔴 THE OFFLINE SHELL OUTLIVES THE SESSION THAT FETCHED IT. The worker caches
// "/" at install, with the session cookie, and serves it to any offline
// navigation — after a sign-out too: Clear-Site-Data: "cache" does not empty
// Cache Storage, and activate carries the entry forward across deploys. A "/"
// carrying the board would show one user's tasks to whoever opens the app
// offline next. So the worker asks for this board-less copy by URL — a request
// it makes explicitly, not a header a browser or a proxy might omit — and
// stores it under "/". TestTheOfflineShellURLIsBoardless and
// e2e/tests/board-first-paint.spec.ts pin both ends.
const offlineShellParam = "shell"

// shellData is what the shell draws on its first paint (ui.ShellData): on the
// Tasks tab (/tasks) the task BOARD (tasksShellData); every other tab draws
// its panel from its own load. (The Agents tab, which drew its list here, is
// retired — GET /agents is home's redirect, handleAgentsHome.)
func (s *Server) shellData(ctx context.Context, tab string, feat ui.Features) ui.ShellData {
	if ui.ShellTab(tab, feat) == "tasks" {
		return s.tasksShellData(ctx)
	}
	return ui.ShellData{}
}

// tasksShellData is the Tasks tab's first paint: the board for the default
// query (no filter, first page), built by tasksView — the one build GET
// /ui/tasks serves — and the event mark it was built at (ui/tasks_list_ssr.go).
//
// 🔴 THE MARK IS READ BEFORE THE BOARD, AND THAT ORDER IS THE CONTRACT. An
// event published after the mark read makes the stream's hello differ, so the
// shell re-fetches; read after the board, an event landing between the two
// reads would be missing from the board AND match the hello — a stale board
// with nothing to correct it until the next event.
//
// ⚠ A FAILED BUILD DRAWS THE OLD WAY (the skeleton its own load fills), not an
// error: that load reports its own failure (cgTasksListFailed).
//
// 🔴 THE DOCUMENT'S FIRST BYTE WAITS ON THE BOARD AT MOST shellBoardWithin. A
// stalled database would otherwise hold the whole page — the shell, its
// scripts, every other tab — for as long as it stalls. Past the bound the
// build's context is cancelled and the document draws the skeleton, whose own
// load (GET /ui/tasks) waits for the board as it always did. The wait is a
// select, not only the context, so a store that does not honour cancellation
// cannot hold the page either.
func (s *Server) tasksShellData(ctx context.Context) ui.ShellData {
	if s.ext.Notes == nil {
		return ui.ShellData{}
	}
	mark := s.streamMark(ctx)
	within := s.boardWithinOverride
	if within <= 0 {
		within = shellBoardWithin
	}
	bctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	type built struct {
		v   ui.TasksView
		err error
	}
	done := make(chan built, 1)
	// safeGo: a panic in the build is recovered and logged; the select below
	// then falls back at the bound.
	safeGo(s.logger, "shell board", func() {
		v, err := s.tasksView(bctx, nil)
		done <- built{v, err}
	})
	var b built
	select {
	case b = <-done:
	case <-bctx.Done():
		b.err = bctx.Err()
	}
	if b.err != nil {
		s.logger.Printf("notes: shell board: %v (drawing the skeleton)", b.err)
		return ui.ShellData{}
	}
	return ui.ShellData{}.WithTasks(b.v, mark)
}

// shellBoardWithin bounds the Tasks document's board build (tasksShellData).
const shellBoardWithin = 1500 * time.Millisecond

// tabFromPath maps a request path to a tab key.
//
// 🔴 IT DOES NOT ENUMERATE THE TABS. It takes the first path segment and lets
// the UI clamp it, so this function cannot fall out of step with the tab
// registry — the upstream "sixth registry" defect. An unknown segment clamps to
// the default tab, which is also what an unrouted path would have done.
func tabFromPath(p string) string {
	seg := strings.TrimPrefix(p, "/")
	if i := strings.IndexByte(seg, '/'); i >= 0 {
		seg = seg[:i]
	}
	return seg
}

// handleHealth is the LIVENESS probe: the process is up and serving. It does NOT
// touch the database, so a slow/down database never triggers a restart loop.
func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	uptime := s.now().Sub(s.startedAt).Seconds()
	s.writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": s.version(),
		"uptime":  uptime,
	})
}

// handleReady is the READINESS probe: serve traffic only if the backing
// dependencies are reachable AND the wiring is sound.
//
// 🔴 THE WIRING CHECK IS NOT DECORATION, AND IT IS THE THING THAT MAKES
// "FORGET TO COMPOSE SESSION LIVENESS" LOUD. A Server whose notes store was
// never wrapped serves perfectly: every page renders, nothing errors, and every
// transcript row says "no transcript recorded" over transcripts that are alive.
// There is no request that fails, so there is nothing for a probe to catch —
// unless the probe asks about the wiring itself. It does, here, and a defect
// keeps the pod out of rotation rather than putting a wrong sentence in front
// of an operator. See UseExtensions.
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	// 🔴 THE BODY IS THE STATUS AND NOTHING ELSE: this route answers anyone,
	// and the reason (which wiring is missing, that the database is down, the
	// build) goes to the log, where the operator reads it.
	if len(s.extDefects) > 0 {
		s.logger.Printf("readyz: not ready: server wiring is incomplete: %v", s.extDefects)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "not ready",
		})
		return
	}
	if s.readyCheck != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.readyCheck(ctx); err != nil {
			s.logger.Printf("readyz: not ready: database unreachable: %v", err)
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "not ready"})
			return
		}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

// MetricsHandler is the metrics listener's whole handler: GET /metrics (the
// Prometheus exposition of the default registry) and a 404 for every other
// path.
//
// 🔴 IT IS A SEPARATE HANDLER, NOT A ROUTE ON registerAll's MUX, BECAUSE THE
// METRICS NAME SPEND, BUDGETS AND VOLUMES. Every listener the main handler
// backs is one a public edge may route to, and a plain proxy forwards every
// path; /metrics on its own port is unreachable from there unless an operator
// routes that port too (TestMetricsAreServedOnlyOnTheMetricsListener).
func MetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.Handler())
	return mux
}

// --- PWA assets: see pwa.go (the manifest, sw.js, /share, the badge count) ---

// streamMark is the event mark of ctx's /events stream as it stands now
// (sse.Broadcaster.Mark over streamOwners), "" when the server has no bus. A
// document reads it BEFORE it reads what it draws; the stream's hello carries
// the mark read after it subscribed, and equal marks mean nothing in between
// was missed (ui.StreamHelloEvent).
func (s *Server) streamMark(ctx context.Context) string {
	if s.bus == nil {
		return ""
	}
	return s.bus.Mark(streamOwners(ctx)...)
}

// handleEvents is muster's own SSE stream.
//
// 🔴 muster SERVES ITS OWN /events RATHER THAN PROXYING THE ROUTER'S, AND THE
// ROUTE IS MARKED `shared` IN THE PARTITION MANIFEST FOR THAT REASON. A browser
// on muster's origin cannot open an EventSource against another origin without
// CORS, and a page that renders muster's board must see muster's task.changed
// events. The router keeps its own copy for its own events; the two streams
// carry disjoint event names.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	if s.bus == nil {
		http.Error(w, "this server has no event bus", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	// 🔴 THE STREAM IS THE SESSION USER'S, AND ONLY THEIRS (accounts PR 3b) —
	// AND, SINCE TEAM SHARING 2b.3, THEIR TEAMS' (streamOwners). requireSession
	// attached the principal; the bus delivers this subscriber only the events
	// its user owns, or a team the user is a member of owns. A principal-less
	// or scope-all request cannot reach here (requireSession admits a user),
	// and would subscribe as nobody (0) if it did.
	//
	// 🔴 THE TEAMS ARE THE REQUEST'S, AND THE STREAM ENDS WHEN ONE IS LEFT
	// (teamEventsOpen): a removal from a team — here, on another replica or
	// through the CLI — ends this stream within the membership sweep, and the
	// page reconnects subscribed to the teams the person is in then.
	tctx, _, untrack := s.teamEventsOpen(r.Context())
	defer untrack()
	r = r.WithContext(tctx)
	owners := streamOwners(r.Context())
	id, ch := s.bus.Subscribe(owners...)
	defer s.bus.Unsubscribe(id)

	// Initial comment so clients know the stream is open and proxies flush.
	fmt.Fprint(w, ": connected\n\n")
	// muster.hello: this stream's event mark, read AFTER Subscribe — every event
	// published after it is on this stream. A shell that drew its board at the
	// same mark skips its first-open resync (ui/tasks_list_ssr.go); see
	// sse.Broadcaster.Mark for why the order of the two reads is the guarantee.
	hello, _ := json.Marshal(map[string]string{"mark": s.bus.Mark(owners...)})
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ui.StreamHelloEvent, hello)
	flusher.Flush()

	ctx, cancel := s.streamContext(r.Context())
	defer cancel()
	// The page judges the stream alive by hearing from it (ui/live.go): a
	// board where nothing changes sends nothing, so it beats.
	beat := time.NewTicker(socketSettingsOf(r.Context()).heartbeatEvery())
	defer beat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			fmt.Fprintf(w, "event: %s\ndata: {}\n\n", ui.LivePingEvent)
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Name, ev.Data)
			flusher.Flush()
		}
	}
}

// --- background loops -------------------------------------------------------

// RunTaskRetention drives the daily retention sweep until ctx is cancelled:
// each tick deletes connector audit entries and agent chat messages older than
// their windows, then reaps idle tasks.
//
// 🔴 A FOLLOWER SKIPS THE TICK AND CONTINUES — never `return`. A follower that
// exited would be permanently sweep-less for the rest of the process's life and
// would look identical to a healthy one.
func (s *Server) RunTaskRetention(ctx context.Context, interval time.Duration) {
	// A background loop acts for every user (accounts PR 2/6); see internal/authz.
	ctx = authz.System(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !s.leadsTaskLoops(ctx) {
				continue
			}
			s.taskRetentionPass(ctx)
		}
	}
}

// taskRetentionPass runs one retention sweep over muster's domains — connector
// audit entries, agent chat messages, the push log — and then reaps idle
// tasks.
//
// 🔴 THE SINGLE-SNAPSHOT PROPERTY IS PRESERVED WITHIN THIS PASS. It takes one
// timestamp and keys every domain's cutoff on it. No cutoff here was ever
// compared against one in the router's half, and reapIdleTasks' `now` is only
// used for its own idle-window arithmetic, so the two services' clocks have
// nothing to disagree about.
//
// Ordering: the deletes, then the reap. (Runbook runs and resolved privilege
// requests were swept here too until both subsystems were removed.)
func (s *Server) taskRetentionPass(ctx context.Context) {
	now := s.now()
	if s.ext.Connectors != nil {
		if n, err := s.ext.Connectors.PruneAudit(ctx, now.Add(-connectorAuditRetention)); err != nil {
			s.logger.Printf("retention: delete old connector audit entries: %v", err)
		} else if n > 0 {
			s.logger.Printf("retention: deleted %d connector audit entr(ies) older than %s", n, connectorAuditRetention)
		}
	}
	if s.ext.Agents != nil {
		if n, err := s.ext.Agents.DeleteChatMessagesOlderThan(ctx, now.Add(-chatRetention)); err != nil {
			s.logger.Printf("retention: delete old chat messages: %v", err)
		} else if n > 0 {
			s.logger.Printf("retention: deleted %d chat message(s) older than %s", n, chatRetention)
		}
	}
	s.prunePushLog(ctx, now)
	s.reapIdleTasks(ctx, now)
}

// RunTaskReap drives the idle-task reaper, and the stopped-agent reaper
// (agent_reap.go), until ctx is cancelled.
//
// 🔴 It is a SEPARATE loop from RunTaskRetention, and that is a fixed bug rather
// than a preference — see TaskReapInterval.
func (s *Server) RunTaskReap(ctx context.Context, interval time.Duration) {
	// A background loop acts for every user (accounts PR 2/6); see internal/authz.
	ctx = authz.System(ctx)
	// 🔴 Announce at ENTRY, unconditionally. The pass is silent when it flags
	// nothing, so without this line a process whose reaper was never wired and one
	// sweeping a board with no idle tasks emit BYTE-IDENTICAL logs. That
	// indistinguishability is what let the ticker defect hide for the whole of the
	// feature's production life upstream.
	s.logger.Printf("task reaper: sweeping every %s for tasks idle for >%s", interval, s.taskReapAfter)
	// The stopped-agent reaper rides this loop (agent_reap.go), announced here
	// for the same reason.
	if s.agentReapStoppedAfter > 0 {
		s.logger.Printf("agent reaper: sweeping every %s for agents stopped for >%s", interval, s.agentReapStoppedAfter)
	} else {
		s.logger.Printf("agent reaper: off (MUSTER_AGENT_REAP_STOPPED_AFTER)")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !s.leadsTaskLoops(ctx) {
				continue
			}
			s.reapIdleTasks(ctx, s.now())
			s.reapStoppedAgents(ctx)
		}
	}
}

// reapIdleTasks tags tasks untouched for longer than taskReapAfter as `stale`
// and posts one system comment, so an idle task is visible but flagged rather
// than silently destroyed. A non-positive taskReapAfter disables it.
//
// 🔴 IT MUST NOT WRITE notes.updated_at, WHICH IS THE FIELD IT SELECTS ON. The
// whole reap is delegated to a single Store.FlagIdle call for that reason: a
// previous implementation called AddTags then AddComment, and BOTH write
// `updated_at = now()`, so every sweep reset the idle clock on everything it
// touched (self-perpetuating re-reaps) and, because the list came back
// `updated_at DESC` and the loop bumped in that order, sorted the MOST idle task
// HIGHEST. Do not "simplify" this back into AddTags+AddComment.
//
// 🔴 ListSummaries, NOT List. This loop reads exactly two fields — n.ID and
// n.UpdatedAt — and List hydrates every attachment, EVERY COMMENT OF EVERY NOTE
// and every session link on the way. At this interval that unused fan-out would
// be paid ~48 times a day over a set that only grows.
func (s *Server) reapIdleTasks(ctx context.Context, now time.Time) {
	if s.ext.Notes == nil || s.taskReapAfter <= 0 {
		return
	}
	all, err := s.ext.Notes.ListSummaries(ctx)
	if err != nil {
		s.logger.Printf("task-reap: list tasks: %v", err)
		return
	}
	cutoff := now.Add(-s.taskReapAfter)
	body := fmt.Sprintf("Task idle for >%s — tagged **%s** by the retention sweep.", s.taskReapAfter, staleTaskTag)
	reaped := 0
	for _, n := range all {
		if !n.UpdatedAt.Before(cutoff) {
			continue
		}
		ok, err := s.ext.Notes.FlagIdle(ctx, n.ID, staleTaskTag, body)
		if err != nil {
			s.logger.Printf("task-reap: flag idle task %d: %v", n.ID, err)
			continue
		}
		if !ok {
			continue
		}
		s.broadcastTo(n.OwnerID, EventTaskChanged, strconv.FormatInt(n.ID, 10))
		reaped++
	}
	if reaped > 0 {
		s.logger.Printf("task-reap: tagged %d idle task(s) %s (untouched for >%s)", reaped, staleTaskTag, s.taskReapAfter)
	}
}

// --- broadcast helpers ------------------------------------------------------

// broadcast publishes one SSE event carrying an id, OWNED BY THE USER THE
// REQUEST ACTS AS (ctx's principal).
//
// 🔴 EVERY EVENT HAS AN OWNER AND REACHES ONLY THAT USER (accounts PR 3b). The
// bus used to fan every event to every open stream, which with a second user
// is a cross-user leak with no handler bug (task ids, agent names, connector
// grant ids). The classification of every call site:
//
//   - request handlers (session, hook/service, agent, connect, relay doors):
//     broadcast(ctx, …). Under row-level security a request can only have
//     touched its OWN principal's rows, so the principal's user IS the owner
//     of the task / agent / connector / grant the event names.
//   - the idle-task reaper (authz.System): broadcastTo(n.OwnerID, …) — the
//     task row's owner, read with it (notes.ListSummaries).
//   - the agent-named nudge handed only a NAME, by the loops' OnChange hooks
//     (BroadcastAgentChanged): agentChangedFor(s.agentOwner(name), …).
//   - the mirror plugin's host nudge (BroadcastAgentsChangedFor): the host's
//     owner, named by the hub.
//
// None is global: there is no "every user" event, so there is no path that
// delivers to everyone. A zero owner (a System context reaching broadcast, or
// an agent name that no longer resolves) is DROPPED and logged — fail closed
// — never sent to all. TestEveryBroadcastCallSiteIsClassified pins the list.
func (s *Server) broadcast(ctx context.Context, name, id string) {
	s.broadcastTo(requestOwner(ctx), name, id)
}

// requestOwner is the user a request-scoped event belongs to: the principal's
// user, or 0 ("nobody") for a scope-all or principal-less context.
func requestOwner(ctx context.Context) int64 {
	p, ok := authz.From(ctx)
	if !ok || p.All() {
		return 0
	}
	return p.UserID
}

// streamOwners is the owners an event stream opened under ctx subscribes to,
// in order: the principal's user, then each team it is a member of on this
// door (Principal.TeamScope: the browser session; every other door none), by
// team id. A principal-less or scope-all context subscribes as nobody (0).
// ONE RULE for the stream and for the board document's mark (tasksShellData),
// so a document drawn at the stream's mark has missed none of either's events.
func streamOwners(ctx context.Context) []int64 {
	owners := []int64{requestOwner(ctx)}
	if p, ok := authz.From(ctx); ok && !p.All() {
		for _, m := range p.TeamScope().List() {
			if m.Role.AtLeast(authz.TeamViewer) && m.Team != p.UserID {
				owners = append(owners, m.Team)
			}
		}
	}
	return owners
}

// broadcastTo publishes one SSE event carrying an id to owner's streams.
func (s *Server) broadcastTo(owner int64, name, id string) {
	data, _ := json.Marshal(map[string]any{"id": id})
	s.publish(sse.Event{Name: name, Data: string(data), OwnerID: owner})
}

// publish is the ONE place an event leaves for the bus and the router mirror.
//
// 🔴 IT ALSO MIRRORS ONTO THE ROUTER'S BUS WHEN ONE IS WIRED, so an operator
// with the router's page open sees muster's changes without a second
// EventSource — BUT ONLY AN ADMIN'S EVENTS. The router is the operator's own
// service (the same one the approval relay files cards on, which takes only
// admin-owned agents — operator decision), and its bus has no notion of a
// muster user, so a member's event mirrored there would be the very leak the
// owner filter closes. Best-effort by design: a failed mirror must never fail
// the write that caused it.
func (s *Server) publish(ev sse.Event) {
	if ev.OwnerID <= 0 {
		s.logger.Printf("sse: dropped %s %s: it names no owner (fail closed; see broadcast)", ev.Name, ev.Data)
		if s.droppedEventProbe != nil {
			s.droppedEventProbe(ev)
		}
		return
	}
	if s.bus != nil {
		s.bus.Broadcast(ev)
	}
	// 🔴 AND THE ONE PLACE A PHONE'S SUMMARY LEARNS IT IS OLD (phone_signal.go):
	// what redraws an open page's Asks list, agents or unread mark is what can
	// change the summary, so a new writer that tells the pages tells the phones.
	switch ev.Name {
	case EventAttentionChanged, EventAgentChanged, EventChatReply:
		s.phoneChanged(ev.OwnerID)
	case EventTaskChanged:
		s.phoneWorkChanged(ev.OwnerID) // a task's title or status
	}
	s.mirrorToRouter(ev.OwnerID, ev.Name, ev.Data)
}

// agentOwner is the owner of the agent named name, or 0 when it does not
// resolve. It reads under authz.System — the nudges it serves are handed only
// a name, by background loops (no principal) as well as handlers — and hands
// nothing on but the id. System ledger entry.
func (s *Server) agentOwner(name string) int64 {
	if s.ext.Agents == nil {
		return 0
	}
	a, err := s.ext.Agents.GetByName(authz.System(context.Background()), name)
	if err != nil {
		return 0
	}
	return a.OwnerID
}

// pushBroadcastTimeout bounds one notification fan-out.
const pushBroadcastTimeout = 15 * time.Second

// goNotify is the ONE place a notification fan-out is spawned.
//
// 🔴 "ONE PLACE" IS ASSERTED, NOT DESCRIBED: TestNotifyFanOutHasOneCallSite
// fails if a second call site of router.Notify appears, and
// TestNativePushHasOneSendSite pins PushService.SendTo to sendPush, whose
// only callers are this function and the account page's "send test". Every
// notification helper in this package routes through here, so the
// registration on s.pushInFlight, the timeout, the owner's preferences, the
// rate cap and the "only log a delivery that reached someone" rule are each
// spelled once instead of once per caller.
//
// 🔴 EVERY NOTIFICATION HAS ONE OWNER, AND ONLY THAT OWNER'S DEVICES ARE ASKED.
// owner is the user the event is ABOUT (the task's, the agent's, the
// connector request's); muster-native push delivers to that owner's own
// subscriptions (push.Service.SendTo → the store's owner-filtered read), and
// the router — the operator's service, with no notion of a muster user — is
// reached only for an admin owner (routerServes), as before. event is the
// /account toggle that can mute it (push.Events).
//
// It runs the fan-out in its own goroutine — delivery latency must never block
// the handler that triggered it — but performs the Add SYNCHRONOUSLY, on the
// caller's goroutine. That ordering is the whole contract: a shutdown that
// called Wait between the goroutine starting and its Add would wait for nothing
// and return immediately, and the notification would be lost on exit.
//
// The router hop is logged on failure rather than swallowed: a silent
// best-effort is indistinguishable from a working one, which is how upstream's
// own push pipeline was dead for months without anyone noticing.
//
// onDelivered, when non-nil, is called when a delivery reached someone: with
// the device count for muster-native push, and with -1 (an unknown count,
// spelled as one rather than as a plausible zero or one) for the router.
func (s *Server) goNotify(owner int64, event string, n RouterNotification, onDelivered func(int)) {
	// 🔴 EVERY DROP IS LOGGED (logPushDrop), here and per recipient below:
	// a notification that silently reached nobody is indistinguishable from
	// one that was never sent (TestEveryPushDropIsLogged).
	if !s.notifiable() {
		s.logPushOff(n.Tag, event)
		n.outcome.addDrop(pushDropOff)
		return
	}
	if owner <= 0 {
		s.logPushDrop(n.Tag, event, owner, pushDropNoOwner)
		n.outcome.addDrop(pushDropNoOwner)
		return
	}
	// 🔴 THE ONE PUSH TITLE SINK. Every notification — the browser payload, the
	// native device's payload v2 (push.Payload.V2) and the router — leaves
	// through here, so the title rule is applied to the TITLE here, once, at
	// emit time. The BODY is not touched: a task or comment body is already
	// plained upstream, before it is truncated (taskTitle,
	// commentNotificationText), and running the rule again is not idempotent;
	// the other bodies (a connector's reason, a reply draft's sender line) are
	// not titles and are sent as written. TestTheTitleSinkLedger
	// (internal/textplain) pins both halves and that sendPush and router.Notify
	// are reached from nowhere else.
	//
	// 🔴 AND THE ONE PLACE "Start notification titles with the tmux name" IS
	// READ (notifyCodenameFirstOn): a push that declared a CodenameTitle
	// (names.go codenameTitle) is sent under it instead when its owner turned
	// the switch on — decided here, on the push's own goroutine (a read of the
	// owner's preference must not block the caller), before the title rule.
	// Off, unreadable, or no CodenameTitle: Title, byte for byte as before.
	// Both kinds of device (the browser's payload and payload v2) and the
	// router get the one title chosen here.
	// 🔴 THE Add IS ON THE CALLER'S GOROUTINE AND THE Done RUNS HOWEVER fn
	// ENDS, panic included: safeGoDone defers Done, so a shutdown cannot be
	// left waiting on a fan-out that panicked, which is the one property this
	// pairing has to keep. It runs AFTER the panic is logged (safeGoDone), and
	// so does n.wait's below, so neither waiter is released mid-log.
	//
	// 🔴 AND THE ONE TEAM FAN-OUT (team sharing phase 2b, part C;
	// team_notify.go). When owner is a TEAM, the recipients are read first
	// (teamPushRecipients: its operators and managers with notify on) and the
	// WHOLE per-owner decision below runs once for EACH of them, in this
	// order: that member's codename switch; the team prefix ("platform · ")
	// on the title it picked; the title rule, once, over the prefixed title;
	// pushAllowed with that member's mutes and rate cap; sendPush, which stays
	// "owner, and only owner"; and routerServes for that member. Expanding in
	// sendPush instead would run all of these against the team, which has no
	// mutes, one shared cap and no preferences. A person is their own one
	// recipient, with no prefix: exactly as before.
	s.pushInFlight.Add(1)
	if n.wait != nil {
		n.wait.Add(1)
	}
	safeGoDone(s.logger, "notify tag="+n.Tag, &s.pushInFlight, func() {
		if n.wait != nil {
			defer n.wait.Done()
		}
		// Below n.wait's Done, so a panic is logged before it runs (as
		// safeGoDone does for pushInFlight's).
		defer recoverGoroutine(s.logger, "notify tag="+n.Tag)
		ctx, cancel := context.WithTimeout(context.Background(), pushBroadcastTimeout)
		defer cancel()
		recipients, prefix := s.teamPushRecipients(ctx, owner, event, n.skip, n.managersOnly)
		if len(recipients) == 0 {
			s.logPushDrop(n.Tag, event, owner, pushDropNoRecipient)
			n.outcome.addDrop(pushDropNoRecipient)
		}
		for _, to := range recipients {
			// Each recipient decides on its own copy (a declared
			// RouterNotification, so the push-title ledgers see it).
			var m RouterNotification = n
			// The team's prefix goes on whichever title that member's switch
			// picked (the same as prefixing both), and before the title rule.
			// A withdrawal has no title, and gets none. pushTitleFor is the
			// one rule (ask_headline.go): an ask's sender line on the Asks
			// card and its page is this same title.
			m.Title = pushTitleFor(m, m.CodenameTitle != "" && s.notifyCodenameFirstOn(s.attentionPrincipal(ctx, to), to), prefix)
			// drop is this recipient's reason for getting nothing from
			// muster's own push ("" when it was delivered, or not ours to
			// send); it is logged only if the router does not take it either.
			drop := ""
			if s.pushServed() {
				if m.unmuted && event == push.EventResolved {
					drop = ""
				} else {
					drop = s.pushAllowed(ctx, to, event)
				}
				if drop == "" {
					p := push.Payload{Type: m.Type, ID: m.ID, Title: m.Title, Body: m.Body, Tag: m.Tag, Data: m.Data,
						Ask: m.Ask, Update: m.Update, AskActions: m.AskActions, AskOptionsOnly: m.AskOptionsOnly, Actions: m.Actions, Draft: m.Draft, Silent: m.Silent}
					if p.Type != push.TypeResolved {
						// Its kind's badge and buttons (push_kinds.go); a
						// withdrawal shows nothing, and carries neither.
						p.Kind, p.Badge, p.WebActions = webPresentation(event, m, to)
					}
					rep := s.sendPush(ctx, to, event, p)
					n.outcome.addDelivered(rep.Devices, rep.Delivered)
					switch {
					case event == push.EventResolved:
						// A withdrawal shows nothing, and Safari browsers are
						// spared it (withoutSilentPenalty), so "no device"
						// here is the rule working, not a drop.
					case rep.Devices == 0:
						drop = pushDropNoDevice
					case rep.Delivered == 0:
						drop = pushDropFailed
					}
					if rep.Delivered > 0 && onDelivered != nil {
						onDelivered(rep.Delivered)
					}
				}
			}
			// The router knows nothing of "resolved" (it closes its own cards).
			// Nor of the attention queue's items: it has no attention card, and its
			// own notifications for a waiting session are its own (attention.go).
			if s.router == nil || event == push.EventResolved || event == push.EventAttention || !s.routerServes(to) {
				if !s.pushServed() {
					drop = pushDropRouterOnly
				}
				if drop != "" {
					s.logPushDrop(m.Tag, event, to, drop)
					n.outcome.addDrop(drop)
				}
				continue
			}
			if err := s.router.Notify(ctx, m); err != nil {
				s.logger.Printf("router: notify tag=%s: %v", m.Tag, err)
				if drop != "" || !s.pushServed() {
					s.logPushDrop(m.Tag, event, to, firstNonBlank(drop, pushDropFailed))
					n.outcome.addDrop(firstNonBlank(drop, pushDropFailed))
				}
				continue
			}
			n.outcome.addDelivered(0, 1)
			if onDelivered != nil {
				onDelivered(-1)
			}
		}
	})
}

// notifiable reports whether ANY notification can be delivered: muster's own
// push, or the router. Every notify helper returns early when it cannot, so a
// deployment with neither does no buffering, no timers and no reads.
func (s *Server) notifiable() bool { return s.router != nil || s.pushServed() }

// logPushOff logs the drop of a notification on a server where nothing can be
// delivered (notifiable false) — ONCE per process: there every notification
// is dropped, so the one line says so for all of them (and the boot banner's
// `web push:` line says it at start).
func (s *Server) logPushOff(tag, event string) {
	if s.pushOffLogged.CompareAndSwap(false, true) {
		s.logger.Printf("push: dropped tag=%s event=%s: %s; every later one goes the same way, unlogged",
			tag, event, pushDropSentence(pushDropOff))
	}
}

// mirrorToRouter forwards one of owner's events to the router's SSE bus, if
// configured and owner is an admin (see publish).
func (s *Server) mirrorToRouter(owner int64, name, data string) {
	if s.router == nil {
		return
	}
	// Same pairing, same reasoning, as goNotify above.
	s.pushInFlight.Add(1)
	safeGoDone(s.logger, "router publish "+name, &s.pushInFlight, func() {
		ctx, cancel := context.WithTimeout(context.Background(), pushBroadcastTimeout)
		defer cancel()
		if s.roleOf(ctx, owner) != authz.RoleAdmin {
			return
		}
		if err := s.router.PublishEvent(ctx, name, data); err != nil {
			s.logger.Printf("router: publish %s: %v", name, err)
		}
	})
}

// BroadcastAgentChanged fires an SSE agent.changed nudge for the named agent so
// an open Tasks tab, the sidebar and the agent's page refresh live. Best-effort + nil-safe: it
// is wired into the reconciler's status-change hook, which runs on a background
// goroutine, so it must never panic.
//
// It is handed only a NAME (the loops' OnChange hooks), so the owner the
// nudge reaches is read from the row (agentOwner). A request that has the
// agent in hand calls agentChangedFor with the request's owner instead.
func (s *Server) BroadcastAgentChanged(agentName string) {
	if s == nil {
		return
	}
	s.agentChangedFor(s.agentOwner(agentName), agentName)
}

// BroadcastAgentsChangedFor nudges owner's open sidebars and pages to re-fetch, with
// no agent named — the mirror plugin's host connected / dropped / re-listed
// hook, which knows the host's owner and nothing else.
func (s *Server) BroadcastAgentsChangedFor(owner int64) {
	if s == nil {
		return
	}
	s.broadcastTo(owner, EventAgentChanged, "")
	// The same nudge is how the attention queue learns a mirrored session
	// started (or stopped) waiting on the person.
	s.attentionMirrorChanged(owner)
	// And how a session share link learns its window closed, or its host came
	// back under a new tmux server, whether anyone has it open or not.
	s.sessionSharesHostsChanged(owner)
}

// agentChangedFor is BroadcastAgentChanged for an owner already known.
func (s *Server) agentChangedFor(owner int64, agentName string) {
	s.broadcastTo(owner, EventAgentChanged, agentName)
	// Ride the same status-change hook to fire the "agent ready" notification
	// ONCE when a task-linked agent first reaches `running`. It re-reads the
	// agent to see the new status + NoteID and dedupes internally.
	s.notifyAgentRunning(agentName)
}

// WaitForPushes blocks until every in-flight notification fan-out has finished.
// Call during graceful shutdown.
//
// It first sends the task pushes still in an open debounce window
// (flushTaskPushWindows): each window holds a count on pushInFlight from the
// moment it opens (ownerBuffer), so without the flush a wait would sit out the
// rest of the window, and a shutdown bounded below it would drop the push.
func (s *Server) WaitForPushes() {
	s.flushTaskPushWindows()
	s.pushInFlight.Wait()
}

// --- small helpers ----------------------------------------------------------

func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.logger.Printf("error writing JSON response: %v", err)
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// truncate shortens s to at most n runes, appending an ellipsis when cut.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
