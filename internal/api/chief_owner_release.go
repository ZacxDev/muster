package api

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/stepup"
)

// ---------------------------------------------------------------------------
// THE OWNER'S OWN TURN RELEASES THE CHIEF'S GATE: agent_dispatch's owner_asked.
//
// A plugin message becomes work only as a GATED task (task_create_gated), and
// agent_dispatch refuses a gated task. Before this the only release was the owner
// removing the gate on the board — so an owner who TOLD their chief, in its
// chat, to do the work met a chief that could only answer "go and approve it on
// the board". The owner's decision: what they tell the chief to do, it does,
// without another screen.
//
// 🔴 THE PROPERTY THAT SURVIVES: TEXT FROM AN OUTSIDE SENDER NEVER RELEASES A
// GATE; ONLY A TURN THE OWNER TYPED DOES — and the SERVER checks that, not the
// chief. `owner_asked: true` is a claim a chief reading a plugin message can be
// talked into making, so the server releases only when ALL of these hold:
//
//  1. THE OWNER'S TURN IS IN FLIGHT on this chief, in a known ccd LANE: its
//     marker (agents owner_turn_*, migration 0069) names the chief's owner and
//     the lane. Only the owner's two signed-in chat doors set it
//     (runEnteredTurn, for handleAgentWS and handleAgentSend, when the typer IS
//     the agent's owner) — never a line typed from a session's view
//     (handleViewChief: typed, but no release from a view; ownerTurnTyper) —
//     and only once ccd ACCEPTED the text — its 103 after
//     the CLI's UserPromptSubmit for that very text, which names the lane
//     (agents.MarkTurnAccepted). A text ccd refused never marks; the marker is
//     cleared when muster's turn call returns, whatever it returns (a set still
//     in flight then is waited for and undone: markOwnerTurn), and lapses after
//     the turn budget.
//  2. EVERY OTHER CLI IN THE CHIEF'S POD IS IDLE, by its OWN account (ccd's GET
//     /v1/clis: the status each live Claude Code process writes in its sessions
//     file), and the owner's lane is among them. The pod's CLIs share one
//     muster credential, so a tool call does not say which CLI made it; but a
//     CLI makes a tool call only while it is working, so when the owner's lane
//     is the ONLY CLI working, a call from a CLI is the owner's lane's. The
//     claim is about Claude Code CLIs and nothing else. This is what refuses a turn ccd gave up on that the CLI is
//     still running (a zombie), a turn the CLI started by itself, `chief ask`
//     over the machine token, a job in a lane, and a muster-started turn in
//     another lane. A live CLI process with no sessions file to say what it is
//     doing counts as working (its own refusal). A ccd that cannot answer
//     (unreachable, an image without the route) refuses: fail closed.
//     🔴 ACCEPTED RISK — NOT AGAINST ARBITRARY SAME-USER PROCESSES (operator
//     decision, PR #626). A process a tool call starts in the pod (a detached
//     loop a Bash call left running; the claude-code chief runs every tool
//     with no prompt, and a job lane runs with bypassPermissions) runs as the
//     same user as the CLI and holds the agent's muster token. It can wait for
//     the owner's next turn — when this check passes — and call the MCP door
//     itself, so its owner_asked call carries the owner's authority (a gate
//     released, a route into the owner's own session, an agent started with no
//     approval card). Nothing inside the pod can tell such a process from the
//     CLI: they share one uid, so it can read, impersonate or hide behind any
//     process ccd could allow (a process-table scan was built and broken three
//     ways in audit, and removed). The operator accepted this together with the
//     token-exfiltration risk of the chief's bypass.
//     ⚠ NAMED LIMIT: the chief's agent token is not tied to its pod. Anyone
//     holding it who can reach a muster port that serves POST /mcp — the
//     connect port (MUSTER_CONNECT_PORT, api.OnlyConnectSurface) and, in
//     muster itself, the main port too, unless the deployment's front door
//     blocks /mcp — can act as the chief, including waiting for an owner turn
//     to make an owner_asked call.
//  3. NO MUSTER-STARTED TURN HOLDS THE CHIEF'S SESSION CLAIM. Mostly implied by
//     2 now; kept because the claim is taken before a delivery's CLI turn
//     starts, so it also covers the instant before that CLI reports busy.
//     🔴 OWNER AUTHORITY IS BOUND TO THE OWNER'S MESSAGE (operator decision):
//     a delivery that arrives WHILE the owner's turn is in flight never takes
//     the claim (agents.Store.ClaimKickoffForDelivery loses on a live marker),
//     so it cannot void the turn — it waits for it. A claim seen here was
//     therefore taken BEFORE the owner's text was accepted (a turn genuinely
//     started by something else), and still refuses. Before this, a route's
//     answer arriving mid-turn took the claim and waited for the CLI, and
//     every owner_asked call left in the owner's own turn was refused. No
//     delivery WAITS under the claim either: a route's answers and hand-back
//     (startRouteTurn), a plugin message, an answer to an ask and a nudge
//     each take the runtime's busy refusal at once and let the claim go.
//  4. THE CALL CAME OVER MCP. A gateway-runtime session's tool calls run in
//     muster's own process (AgentToolDispatch), from a session that is no CLI
//     and so invisible to 2; they never release.
//  5. THE GATE IS ONE THE CHIEF FILED: the task's only gate: tag is the exact
//     one task_create_gated set and recorded (plugins.ActionGatedTaskFiled). An
//     owner's own hold (gate:waiting-on-legal) is never released here.
//
// Each failure is its own refusal, and a refused call leaves the gate on and
// starts nothing. 1–3 run before the reservation and again under its lock; the
// gate is removed only AFTER the agent was created, so a refused start leaves
// the task gated; the release is then recorded as a comment quoting the owner's
// message that passed the check, verbatim, and the owner gets a push saying so.
//
// ⚠ WHAT IT CANNOT TELL: whether the owner's message was ABOUT this task. The
// chief decides that; the server bounds it to "the owner's own turn is the only
// thing running", and the push makes a misread visible at once. A line the
// owner types straight into a claude-code chief's TERMINAL goes to the CLI, not
// through muster, so it never marks a turn.
// ---------------------------------------------------------------------------

// notTyped is runEnteredTurn's typedBy for a turn no person typed into muster's
// chat: every caller but the owner's three chat doors (the chief chat's socket
// and form POST, and a session view's chief door — whose typed line still
// marks no owner turn: ownerTurnTyper) — and a paired phone's signed message to
// the chief (device_chief_message.go, signedTypedBy).
const notTyped int64 = 0

// ownerTypedBy is the user who typed a chat message arriving on ctx's request:
// the principal's user when the request came through a signed-in BROWSER
// session (authz.ViaSession), else 0.
//
// 🔴 ViaSession ONLY. A personal API token, the hook token (`chief ask`), a
// plugin, a relay, a route or a sweep is not the owner typing in the chat, and
// an all-scope principal is nobody in particular.
func ownerTypedBy(ctx context.Context) int64 {
	p, ok := authz.From(ctx)
	if !ok || p.All() || p.Via != authz.ViaSession || p.UserID <= 0 {
		return 0
	}
	return p.UserID
}

// ownerTurnStore is the agents store's owner-turn marker (migration 0069) and
// its chat-row read; found by assertion (pendingNoteAppender's pattern). A store
// without it marks nothing and releases nothing.
type ownerTurnStore interface {
	SetOwnerTurn(ctx context.Context, agentID, by, messageID int64, lane string, ttl time.Duration) error
	ClearOwnerTurn(ctx context.Context, agentID, messageID int64) error
	OwnerTurnInFlight(ctx context.Context, agentID int64) (agents.OwnerTurn, error)
	ChatMessage(ctx context.Context, id int64) (agents.ChatMessage, error)
}

var _ ownerTurnStore = (*agents.PGStore)(nil)

// ownerTurnWriteTimeout bounds one marker write.
const ownerTurnWriteTimeout = 10 * time.Second

// markOwnerTurn returns ctx carrying the owner-turn marker for a's turn whose
// user row is msg, typed by typedBy, and the function that clears it — to be
// called when the turn call returns. The marker is set only when typedBy is a's
// OWNER and only once ccd accepts the text (agents.WithTurnAccepted), in the
// lane it names; otherwise ctx comes back unchanged with a no-op.
//
// 🔴 THE CLEAR WINS, WHATEVER THE ORDER. ccd's 103 is handled on a transport
// goroutine, so the set can be running when the turn returns. Set and clear
// share a mutex and a done flag: a clear waits for a set in progress and then
// clears it; a set that starts after the clear sees done and writes nothing.
// So no marker outlives its turn — on success, error, cancellation or timeout.
func (s *Server) markOwnerTurn(ctx context.Context, a agents.Agent, msg agents.ChatMessage, typedBy int64) (context.Context, func()) {
	st, ok := s.ext.Agents.(ownerTurnStore)
	if !ok || msg.ID <= 0 || !s.typerSpeaksForOwner(ctx, a, typedBy, true) {
		return ctx, func() {}
	}
	bctx := context.WithoutCancel(ctx)
	ttl := agentTurnBudget(a.Kind)
	// 🔴 WHETHER THE TYPER'S SIGN-IN WAS FRESH WHEN THEY TYPED IT, for the one
	// say-so that needs it: starting an agent (dispatchTurnFor). The marker
	// itself still marks a stale owner's turn — a route or an end card rests on
	// it unchanged — but such a turn starts no agent on its own word.
	if stepup.Fresh(ctx, s.stepUpNow()) {
		s.freshTurns.note(msg.ID, time.Now().Add(ttl))
	}
	var mu sync.Mutex
	done := false
	ctx = agents.WithTurnAccepted(ctx, func(acc agents.TurnAcceptance) {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return
		}
		wctx, cancel := context.WithTimeout(bctx, ownerTurnWriteTimeout)
		defer cancel()
		if err := st.SetOwnerTurn(wctx, a.ID, typedBy, msg.ID, acc.Lane, ttl); err != nil {
			s.logger.Printf("agents: mark %s's owner turn (message %d): %v", a.Name, msg.ID, err)
		}
	})
	return ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		done = true
		// One retry, on a fresh context: a marker left set stays live — and so
		// able to release a gate — until the turn budget runs out.
		var err error
		for attempt := 0; attempt < 2; attempt++ {
			wctx, cancel := context.WithTimeout(bctx, ownerTurnWriteTimeout)
			err = st.ClearOwnerTurn(wctx, a.ID, msg.ID)
			cancel()
			if err == nil {
				return
			}
		}
		s.logger.Printf("🔴 agents: could NOT clear %s's owner-turn marker (message %d) after a retry: it stays live until "+
			"the turn budget (%s) runs out, so owner_asked can still release a gate on it until then: %v", a.Name, msg.ID, ttl, err)
	}
}

// inProcessToolCallKey marks a tool call muster dispatched in its own process
// (AgentToolDispatch: a gateway-runtime session's turn), as opposed to one that
// came over MCP from a CLI.
type inProcessToolCallKey struct{}

func withInProcessToolCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, inProcessToolCallKey{}, true)
}

func isInProcessToolCall(ctx context.Context) bool {
	v, _ := ctx.Value(inProcessToolCallKey{}).(bool)
	return v
}

// cliActivityReader is the gateway's read of a pod's CLIs (agentgateway
// CLIActivity, ccd's GET /v1/clis); found by assertion. A gateway without it
// releases nothing.
type cliActivityReader interface {
	CLIActivity(ctx context.Context, a agents.Agent) (agents.CLIActivity, error)
}

// The owner_asked refusals, each its own sentence (the condition that failed).
const (
	chiefReleaseNotChiefsGate = "owner_asked: this task's gate is not one you filed with task_create_gated (your owner set it, " +
		"or it carries a gate of theirs as well), so only your owner can release it, on the board; use task_route_attention"
	chiefReleaseNoOwnerTurn = "owner_asked: you are not answering a message your owner typed in your muster chat right now, " +
		"nor their answer to a question you asked them in this chat while answering one, so muster cannot release the gate " +
		"on their word (a plugin message, a note from muster, a turn you started yourself or anything typed in your terminal " +
		"never counts); ask them in the chat, or use task_route_attention"
	chiefReleaseNotOwnersTurn = "owner_asked: the message you are answering was not typed by your owner, so muster cannot " +
		"release the gate on it; use task_route_attention"
	chiefReleaseOutsideTurn = "owner_asked: muster is also running a turn for you that your owner did not type (a plugin " +
		"message, a relayed answer, a nudge), so muster cannot tell which of them asked for this; ask your owner again " +
		"in the chat once it is over, or use task_route_attention"
	chiefReleaseOtherCLIBusy = "owner_asked: another of your sessions is working at the same time as your owner's turn (a " +
		"turn still running, one you started yourself, a job or a question from outside), so muster cannot tell that this " +
		"call comes from your owner's; ask your owner again in the chat once only their turn is running, or use task_route_attention"
	chiefReleaseUnaccountedCLI = "owner_asked: a Claude Code process in your pod is running without a session record, so " +
		"muster cannot tell whether it is working at the same time as your owner's turn; ask your owner again in the chat, " +
		"or use task_route_attention"
	chiefReleaseCLIsUnknown = "owner_asked: muster could not read which of your sessions are working (your pod did not answer, " +
		"or its image is too old to say), so the gate was not released; ask your owner to release it on the board, or use " +
		"task_route_attention"
	chiefReleaseNotOverMCP = "owner_asked: this session is not a Claude Code session, and the gate is released only from one; " +
		"ask your owner to release it on the board, or use task_route_attention"
	chiefReleaseUnverifiable = "owner_asked: your owner's turn could not be read, so the gate was not released; " +
		"try again later or use task_route_attention"
	chiefReleaseChanged = "owner_asked: your owner's turn or the task's gate changed while the start was being checked; call again"
	// chiefReleaseTyperNotOperator: a TEAM's chief, on a marker whose typer is
	// no longer an operator (or above) of the team on a fresh read.
	chiefReleaseTyperNotOperator = "owner_asked: the member who typed the message you are answering is no longer an operator " +
		"of your team, so muster cannot release the gate on their word; use task_route_attention"
	// chiefReleaseTyperSignedOut: a TEAM's chief, on a marker whose typer's
	// sessions were cut off (a password reset) or signed out everywhere since
	// they typed it (typerSignedOutSince). A disabled typer is
	// chiefReleaseTyperNotOperator's (teamOperatorNow).
	chiefReleaseTyperSignedOut = "owner_asked: the member who typed the message you are answering was signed out of every " +
		"session since, so muster cannot release the gate on their word; use task_route_attention"
	// chiefReleaseStaleSignIn: the owner's turn is real, but it was typed on a
	// sign-in older than the step-up window, and starting an agent needs a
	// recent one (dispatchTurnFor).
	chiefReleaseStaleSignIn = "owner_asked: your owner typed this message on a sign-in older than the step-up window, and " +
		"starting an agent needs a recent one, so muster cannot release the gate on their word; ask your owner to release " +
		"it on the board, or use task_route_attention"
)

// ---------------------------------------------------------------------------
// A TEAM'S TYPED TURN (team sharing phase 4, slice 4.7; operator decision 4: "a
// member's own typed message counts (with a fresh sign-in, else an approval
// card); ONE SHARED ROOM"). No person is ever a team's id, so for a team's
// agent "the owner typed it" becomes: a PERSON who is an operator (or above)
// of the team typed it — on a FRESH read of their role, both when the marker is
// set and again when owner_asked is checked — and their sign-in was inside the
// step-up window (stepup.Fresh) WHEN THEY TYPED IT.
//
// 🔴 THE STEP-UP STAMP IS THE MARKER ITSELF. The sign-in time is judged at the
// moment the line is typed (markOwnerTurn runs on the typing request, before
// the turn waits for the runtime), and a member's marker is set ONLY when it
// was fresh then — so no column holds the time: a marker on a team agent
// exists only for a fresh typer. A stale typer's line is still sent and still
// stored with typed_by; it just marks nothing, so an owner_asked call on it is
// refused and agent_dispatch falls back to the approval card (with a
// request_key), whose answer needs its own fresh sign-in (teamCardRefusal).
// The other checks — the lane, the session claim, MCP only — are the owner's,
// unchanged: in the one shared room there is one lane.
// ---------------------------------------------------------------------------

// typerSpeaksForOwner reports whether a turn typed by typedBy speaks for agent
// a's owner: typedBy IS the owner (a person's own agent), or a's owner is a
// TEAM and typedBy is a person who is an operator or above of it now (fresh
// read, under System) — and, when atTyping, whose request's sign-in is fresh
// now (the step-up stamp; see above). Anything unreadable is false.
func (s *Server) typerSpeaksForOwner(ctx context.Context, a agents.Agent, typedBy int64, atTyping bool) bool {
	owner := agentOwnerID(a)
	switch {
	case typedBy <= 0 || owner <= 0:
		return false
	case typedBy == owner:
		return true
	case !s.ownerIsTeam(ctx, owner):
		return false
	case !s.teamOperatorNow(ctx, typedBy, owner):
		return false
	}
	return !atTyping || stepup.Fresh(ctx, s.stepUpNow())
}

// teamOperatorNow reports whether person is an ENABLED PERSON who is an
// operator or a manager of team, on a fresh read of their account
// (accountOfChecked, under System) and of their row (personNamer.ByID, persons
// only). An account that cannot be read, a team, a viewer or a DISABLED
// person is false: a disable keeps the team membership, so the role alone
// would still read operator. Every team say-so re-check is this one call —
// the typer's (typerSpeaksForOwner, at typing and when the chief calls) and
// the card answerer's (teamCardRefusal at the answer, teamCardAnswerer when
// the start completes). The terminal's DOOR is the request principal's role
// (refuseTeamAgentRoute); this is its re-read once the socket is registered
// for the membership sweep (teamAgentSocketOpen), closing a change that lands
// between the two.
func (s *Server) teamOperatorNow(ctx context.Context, person, team int64) bool {
	if person <= 0 || team <= 0 || person == team {
		return false
	}
	acct, err := s.accountOfChecked(ctx, person)
	if err != nil {
		s.logger.Printf("team dispatch: read user %d's role in team %d: %v (not an operator)", person, team, err)
		return false
	}
	if acct.Team {
		return false
	}
	if role, in := acct.Teams.RoleIn(team); !in || !role.AtLeast(authz.TeamOperator) {
		return false
	}
	pn, ok := s.ext.Users.(personNamer)
	if !ok {
		return false
	}
	u, err := pn.ByID(ctx, person)
	if err != nil {
		s.logger.Printf("team dispatch: read user %d (team %d): %v (not an operator)", person, team, err)
		return false
	}
	return !u.Disabled()
}

// typerSignedOutSince is "" when the member who typed msg (a member's marker on
// a TEAM's chief) still stands signed in as they were when they typed it; else
// ownerTurnFor's refusal. The marker is the step-up stamp (see above), but a
// sign-in fresh at typing can be ended before the chief calls: the account
// disabled or its password reset (users.sessions_not_before) or signed out
// everywhere (users.signed_out_at). ByID reads under System itself (users
// package), persons only. Either at or after the row was written
// ends the turn's say-so — the send queue's rule (sendQueueOwnerRefusal,
// "at or before, in whole seconds"), judged on the row's created_at, which no
// sign-in that typed it can postdate. No column holds that sign-in's time, so
// one bounded gap remains: a cutoff falling AFTER the sign-in but BEFORE the
// typing is not seen here. The session tier is what refuses that typing
// request — sessions_not_before durably; a sign-out everywhere through its
// in-memory cutoff (gotrueState.notBefore), so a restart between that
// sign-out and the typing, inside the step-up window, is the exposure.
// Both clocks are Postgres's. Unreadable: unverifiable (fail closed).
func (s *Server) typerSignedOutSince(ctx context.Context, typer int64, msg agents.ChatMessage) string {
	// A DISABLED typer is teamOperatorNow's (it runs first, through
	// typerSpeaksForOwner); a disable also moves sessions_not_before.
	switch cut, err := s.signedOutSince(ctx, typer, msg.CreatedAt); {
	case err != nil:
		s.logger.Printf("task routing: read the typer %d of message %d: %v", typer, msg.ID, err)
		return chiefReleaseUnverifiable
	case cut:
		return chiefReleaseTyperSignedOut
	}
	return ""
}

// signedOutSince is THE sign-out cutoff test of a team say-so given at `at`
// (a member's typed row's created_at, a card answer's resolved_at): true when
// person's sessions were cut off (users.sessions_not_before: a disable, a
// password reset) or signed out everywhere (users.signed_out_at) at or after
// it, in whole seconds — the send queue's rule (atOrBefore). err: the person
// could not be read (each caller fails closed). The typer's (typerSignedOutSince)
// and the card answerer's (teamCardAnswerer) are this one call.
func (s *Server) signedOutSince(ctx context.Context, person int64, at time.Time) (bool, error) {
	pn, ok := s.ext.Users.(personNamer)
	if !ok {
		return false, errors.New("no person reader")
	}
	u, err := pn.ByID(ctx, person)
	if err != nil {
		return false, err
	}
	return atOrBefore(at, u.SessionsNotBefore) || atOrBefore(at, u.SignedOutAt), nil
}

// gateRelease is a release agent_dispatch has verified and will apply once the
// agent exists: the gate tags to remove and the owner's message it rests on.
type gateRelease struct {
	gates []string
	msg   agents.ChatMessage
	// ask is the ask whose answer authorised a chained release (zero: the
	// owner's typed turn itself), named beside msg on the task and the push.
	ask attention.Ask
}

// gateTags is every gate: tag on tags.
func gateTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		if ns, _ := notes.ParseTag(t); ns == notes.NSGate {
			out = append(out, t)
		}
	}
	return out
}

// withoutTags is tags minus drop.
func withoutTags(tags, drop []string) []string {
	gone := map[string]bool{}
	for _, d := range drop {
		gone[d] = true
	}
	var out []string
	for _, t := range tags {
		if !gone[t] {
			out = append(out, t)
		}
	}
	return out
}

// gatedTaskLedger is the plugin store's record of which gate task_create_gated
// set on which task; found by assertion. A store without it releases nothing.
type gatedTaskLedger interface {
	RecordGatedTaskFiled(ctx context.Context, taskID, agentID int64, gate string) error
	GatedTaskFiled(ctx context.Context, taskID int64) (string, bool, error)
}

// chiefsGate is task n's gate tags when they are exactly the one gate
// task_create_gated filed on it, else the refusal.
func (s *Server) chiefsGate(ctx context.Context, n notes.Note) ([]string, string) {
	led, ok := s.ext.Plugins.(gatedTaskLedger)
	if !ok {
		return nil, chiefReleaseNotChiefsGate
	}
	filed, ok, err := led.GatedTaskFiled(ctx, n.ID)
	if err != nil {
		s.logger.Printf("task routing: read task %d's filed gate: %v", n.ID, err)
		return nil, chiefReleaseUnverifiable
	}
	gates := gateTags(n.Tags)
	if !ok || len(gates) != 1 || gates[0] != filed {
		return nil, chiefReleaseNotChiefsGate
	}
	return gates, ""
}

// onlyTheOwnersLaneWorks is "" when, of the CLIs in act, the owner's lane is
// listed and every OTHER one is idle; else the refusal. lane "" is ccd's
// primary CLI. The verdict is agents.OnlyTheOwnersLaneWorks's (one rule, so
// ccd's tests can pin their /v1/clis answer against it).
func onlyTheOwnersLaneWorks(act agents.CLIActivity, lane string) string {
	switch agents.OnlyTheOwnersLaneWorks(act, lane) {
	case agents.LaneVerdictUnaccounted:
		return chiefReleaseUnaccountedCLI
	case agents.LaneVerdictOtherBusy:
		return chiefReleaseOtherCLIBusy
	case agents.LaneVerdictOwnerMissing:
		return chiefReleaseCLIsUnknown
	}
	return ""
}

// ownerTurnFor is the owner's message whose turn is in flight on chief now —
// and the only thing working in its pod — or the refusal saying which condition
// failed (see the header).
func (s *Server) ownerTurnFor(ctx context.Context, chief agents.Agent) (agents.ChatMessage, string) {
	if isInProcessToolCall(ctx) {
		return agents.ChatMessage{}, chiefReleaseNotOverMCP
	}
	st, ok := s.ext.Agents.(ownerTurnStore)
	if !ok {
		return agents.ChatMessage{}, chiefReleaseUnverifiable
	}
	turn, err := st.OwnerTurnInFlight(ctx, chief.ID)
	if err != nil {
		s.logger.Printf("task routing: read %s's owner turn: %v", chief.Name, err)
		return agents.ChatMessage{}, chiefReleaseUnverifiable
	}
	if turn.MessageID <= 0 {
		return agents.ChatMessage{}, chiefReleaseNoOwnerTurn
	}
	if owner := agentOwnerID(chief); owner <= 0 || !s.typerSpeaksForOwner(ctx, chief, turn.By, false) {
		if owner > 0 && turn.By != owner && s.ownerIsTeam(ctx, owner) {
			// A member's marker whose typer is no longer an operator of the team
			// (removed, made a viewer or disabled since they typed it).
			return agents.ChatMessage{}, chiefReleaseTyperNotOperator
		}
		return agents.ChatMessage{}, chiefReleaseNotOwnersTurn
	}
	msg, err := st.ChatMessage(ctx, turn.MessageID)
	if err != nil || msg.AgentID != chief.ID || msg.Role != "user" {
		s.logger.Printf("task routing: %s's owner turn names message %d, which is not its own user row (%v)", chief.Name, turn.MessageID, err)
		return agents.ChatMessage{}, chiefReleaseUnverifiable
	}
	// A member's marker on a team's chief names the person who typed the row
	// it points at (runEnteredTurn writes both from one typedBy): the person a
	// dispatch's audit names (requested_by_user) is the row's typer.
	if turn.By != agentOwnerID(chief) && msg.TypedBy != turn.By {
		s.logger.Printf("task routing: %s's owner turn names user %d, but message %d was typed by %d", chief.Name, turn.By, msg.ID, msg.TypedBy)
		return agents.ChatMessage{}, chiefReleaseUnverifiable
	}
	// ...and their sign-in still stands: no disable, password reset or sign-out
	// everywhere since the row was typed (typerSignedOutSince).
	if turn.By != agentOwnerID(chief) {
		if why := s.typerSignedOutSince(ctx, turn.By, msg); why != "" {
			return agents.ChatMessage{}, why
		}
	}
	holder, err := s.ext.Agents.KickoffClaimHolder(ctx, chief.ID)
	if err != nil {
		s.logger.Printf("task routing: read %s's session claim: %v", chief.Name, err)
		return agents.ChatMessage{}, chiefReleaseUnverifiable
	}
	if holder != "" {
		return agents.ChatMessage{}, chiefReleaseOutsideTurn
	}
	rd, ok := s.ext.Gateway.(cliActivityReader)
	if !ok {
		return agents.ChatMessage{}, chiefReleaseCLIsUnknown
	}
	act, err := rd.CLIActivity(ctx, chief)
	if err != nil {
		s.logger.Printf("task routing: read %s's CLIs: %v", chief.Name, err)
		return agents.ChatMessage{}, chiefReleaseCLIsUnknown
	}
	if why := onlyTheOwnersLaneWorks(act, turn.Lane); why != "" {
		return agents.ChatMessage{}, why
	}
	return msg, ""
}

// dispatchTurnFor is ownerTurnFor for the say-so that STARTS AN AGENT
// (agent_dispatch, its gate release, a host dispatch): the owner's turn in
// flight, and typed on a FRESH sign-in (markOwnerTurn's record). A stale
// typer's turn is refused chiefReleaseStaleSignIn, and the chief falls back to
// an approval card, whose answer in the browser needs a fresh sign-in too
// (approvalSurfaceRefusal). Operator decision, "Gate dispatch only": a plain
// message to an existing agent, a route and an end card stay on ownerTurnFor.
//
// Or — no typed turn in flight — THE DELIVERY OF THE OWNER'S ANSWER to a
// question the chief asked in this chat during a turn that counted, answered
// by the owner on a fresh sign-in (chief_say_so.go, the chain): the owner's
// typed message the chain rests on is the say-so returned.
func (s *Server) dispatchTurnFor(ctx context.Context, chief agents.Agent) (saySo, string) {
	// A start that waited for a slot carries the say-so it was asked with
	// (agent_start_queue.go): no turn of the owner's is in flight any more.
	if so, carried, why := s.carriedSaySo(ctx, chief); carried {
		return so, why
	}
	return s.ownerSaySo(ctx, chief)
}

// verifyGateRelease is agent_dispatch's owner_asked check on open gated task n:
// the release to apply after the start, or the refusal.
func (s *Server) verifyGateRelease(ctx context.Context, chief agents.Agent, n notes.Note) (*gateRelease, string) {
	// A start that waited for a slot releases no gate: that takes the owner's
	// word in the turn it is given (agent_start_queue.go).
	if startRetryOf(ctx) != nil {
		return nil, chiefReleaseNoOwnerTurn
	}
	gates, why := s.chiefsGate(ctx, n)
	if why != "" {
		return nil, why
	}
	so, why := s.dispatchTurnFor(ctx, chief)
	if why != "" {
		return nil, why
	}
	return &gateRelease{gates: gates, msg: so.msg, ask: so.ask}, ""
}

// sameGates reports whether tags carry exactly the gates rel verified.
func (rel *gateRelease) sameGates(tags []string) bool {
	g := gateTags(tags)
	return len(g) == len(rel.gates) && strings.Join(g, "\x00") == strings.Join(rel.gates, "\x00")
}

// ownerReleaseAuthor is the author of the comment a release leaves on the task.
const ownerReleaseAuthor = "muster"

// quoted is msg's text as quote lines, verbatim.
func quoted(msg agents.ChatMessage) string {
	lines := strings.Split(strings.ReplaceAll(msg.Content, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

// ownerReleaseComment is that comment: which gate went, on which of the owner's
// messages — the one whose turn passed the check — quoted VERBATIM: the owner's
// own words, on the owner's own task, so the board shows why.
func ownerReleaseComment(chief agents.Agent, agentName string, gates []string, msg agents.ChatMessage, ask attention.Ask) string {
	return "muster released the gate (" + strings.Join(gates, ", ") + ") and " + firstNonBlank(chief.DisplayName, chief.Name) +
		" started " + agentName + " on it, " + releaseOnWhat(msg, ask) + " in its chat:\n\n" + quoted(msg) + releaseAnswerQuote(ask)
}

// releaseOnWhat is what a release rested on, in the comment's words: the
// owner's typed message, or — chained (chief_say_so.go) — their answer to
// the chief's question that followed from it.
func releaseOnWhat(msg agents.ChatMessage, ask attention.Ask) string {
	if ask.ID > 0 {
		return "on your answer to its question (ask #" + strconv.FormatInt(ask.ID, 10) + "), which followed from your own message #" +
			strconv.FormatInt(msg.ID, 10)
	}
	return "during your own message #" + strconv.FormatInt(msg.ID, 10)
}

// releaseAnswerQuote is a chained release's answer, quoted verbatim after the
// message it followed from ("" for a typed turn's own release).
func releaseAnswerQuote(ask attention.Ask) string {
	if ask.ID <= 0 {
		return ""
	}
	return "\n\nYour answer to ask #" + strconv.FormatInt(ask.ID, 10) + ":\n\n" + quoted(agents.ChatMessage{Content: ask.Answer})
}

// ownerReleaseStuckComment is the comment when the agent started but the gate
// tag could not be removed.
func ownerReleaseStuckComment(chief agents.Agent, agentName string, gates []string, msg agents.ChatMessage, ask attention.Ask) string {
	return firstNonBlank(chief.DisplayName, chief.Name) + " started " + agentName + " on this task " + releaseOnWhat(msg, ask) +
		" in its chat, but muster could not remove the gate (" + strings.Join(gates, ", ") +
		"): the agent is working while the task still shows it. Remove the gate on the board, or stop the agent.\n\n" + quoted(msg) +
		releaseAnswerQuote(ask)
}

// releasePushWords is what the release push names and quotes: the owner's
// message, or a chained release's answer, naming its ask.
func releasePushWords(rel *gateRelease) (what, words string) {
	if rel.ask.ID > 0 {
		return "your answer to ask #" + strconv.FormatInt(rel.ask.ID, 10), mirror.OneLine(rel.ask.Answer, ownerReleasePushBodyMax)
	}
	return "your message", mirror.OneLine(rel.msg.Content, ownerReleasePushBodyMax)
}

// errGateNotRemoved: applyGateRelease could not take the gate off.
var errGateNotRemoved = errors.New("the gate tag could not be removed")

// ownerReleasePushBodyMax bounds the owner's words quoted in the release push.
const ownerReleasePushBodyMax = 80

// teamGateReleasePushBody is a TEAM's gate-release push: the start's sentence
// (teamDispatchPushBody, built once), then the gate — released on the member's
// words, or, when stuck, that its tag could not be removed.
func teamGateReleasePushBody(started, words string, stuck bool) string {
	if stuck {
		return started + ", but its gate tag could not be removed"
	}
	return started + "; muster released its gate: " + mirror.OneLine(words, ownerReleasePushBodyMax)
}

// applyGateRelease removes rel's gates from task taskID once agentName was
// started on it, records the release as a comment and tells the owner with a
// push. The agent already runs, so nothing here undoes the start: a gate that
// cannot be removed is SAID — on the task and in the push — never left silent.
func (s *Server) applyGateRelease(ctx context.Context, chief agents.Agent, taskID int64, agentName string, rel *gateRelease) error {
	id := strconv.FormatInt(taskID, 10)
	what, words := releasePushWords(rel)
	body, title, pushBody := ownerReleaseComment(chief, agentName, rel.gates, rel.msg, rel.ask),
		"Task #"+id+": your chief released its gate",
		"Your chief released the gate on task #"+id+" on "+what+": "+words
	var failed error
	if _, err := s.ext.Notes.RemoveTags(ctx, taskID, rel.gates); err != nil {
		s.logger.Printf("task routing: remove task %d's gate after the start: %v", taskID, err)
		failed = errGateNotRemoved
		body, title = ownerReleaseStuckComment(chief, agentName, rel.gates, rel.msg, rel.ask), "Task #"+id+": agent started, gate still on"
		pushBody = "Your chief started an agent on task #" + id + " on " + what + ", but its gate tag could not be removed: " + words
	}
	if _, _, err := s.addTaskComment(ctx, commentByMuster, notes.Comment{NoteID: taskID, Author: ownerReleaseAuthor, Body: body}); err != nil {
		s.logger.Printf("task routing: record task %d's gate release: %v", taskID, err)
	}
	s.logger.Printf("task routing: task %d's gate %v released on owner message %d in %s's chat (removed: %v)", taskID, rel.gates, rel.msg.ID, chief.Name, failed == nil)
	s.broadcast(ctx, EventTaskChanged, id)
	// A TEAM's chief: the push names the member whose message it was
	// (team_dispatch.go's sentence, then the gate).
	if owner := agentOwnerID(chief); rel.msg.TypedBy > 0 && rel.msg.TypedBy != owner {
		pushBody = teamGateReleasePushBody(teamDispatchPushBody(s.personName(ctx, rel.msg.TypedBy),
			s.teamNames(ctx, []int64{owner})[owner], agentName, taskID), rel.msg.Content, failed != nil)
	}
	s.pushTask(agentOwnerID(chief), push.EventAgent, RouterNotification{
		Type: taskNotificationType, ID: id, Title: title, Body: pushBody, Tag: "task-" + id + "-gate-released",
	})
	return failed
}
