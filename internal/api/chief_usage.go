package api

import (
	"context"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// THE CHIEF'S TOKEN TELEMETRY (internal/chiefusage; docs/usage.md): one
// chief_turn_usage row per chief turn — what started it, what it did and the
// tokens its runtime reported — and one plugin_message_handling row per
// inbound plugin message naming who handled it. The usage page (usage.go)
// reads both.
//
// 🔴 ONE RECORDER PER TURN, IN chatTurn: every door's chief turn passes it (the
// plugin deliverer, the owner's chat and view doors, an answer's delivery, a
// hand-back), so no door can run a chief turn the page does not count. The
// door only says what started the turn (chiefusage.WithTrigger). The two
// callers that run a chief call outside chatTurn record through the same
// recorder themselves: gatewayTurn (the machine door, the kickoff) and the
// stall check (chief_nudge.go askChiefForNudge, trigger nudge_check).
// ---------------------------------------------------------------------------

// chiefTurnUsage is one chief turn's recorder: the runtime's usage sink, the
// tools the turn called and when it began.
type chiefTurnUsage struct {
	s       *Server
	chief   agents.Agent
	trigger chiefusage.Trigger
	usage   *agents.TurnUsage
	start   time.Time
	// began is when the turn began on the server's clock (Server.now), the
	// clock an outcome's outcome_at is written on: what a recovery compares
	// (outcomeChiefRecovered).
	began time.Time
	// session and model: the turn's chat session (0: none stored) and the
	// model it runs on (beginChiefTurnUsage).
	session int64
	model   string

	mu    sync.Mutex
	tools []string
}

// beginChiefTurnUsage starts the recorder for a's turn under ctx: nil (and ctx
// unchanged) when nothing records — no telemetry store, or a is not its
// owner's chief.
//
// sessionKey names the turn's chat session: its row (when one is stored under
// that key — a recap or a stall check has none) is recorded with the turn, and
// the model it runs on (chiefTurnModel), which is what the chief chat's context
// chip reads back (chief_chats.go).
func (s *Server) beginChiefTurnUsage(ctx context.Context, a agents.Agent, sessionKey string) (context.Context, *chiefTurnUsage) {
	if s.ext.ChiefUsage == nil || !s.isChiefAgent(ctx, a) {
		return ctx, nil
	}
	u := &chiefTurnUsage{s: s, chief: a, trigger: chiefusage.TriggerFrom(ctx), start: time.Now(), began: s.now(), model: chiefTurnModel(a, agents.ChatSession{})}
	if st, ok := s.sessionRuntimeStore(); ok && sessionKey != "" {
		if sess, err := st.SessionByKey(ctx, a.ID, sessionKey); err == nil {
			u.session, u.model = sess.ID, chiefTurnModel(a, sess)
		}
	}
	ctx, u.usage = agents.WithTurnUsage(ctx)
	return ctx, u
}

// chiefTurnModel is the model a chief turn in sess runs on, as muster knows
// it: the session's own (a Claude Code lane started with --model), else the
// agent's; "" unknown.
//
// 🔴 A claude-code chief with neither runs on its CLI's DEFAULT, which muster
// does not know — and which may be a 1M-window model — so it is "" (unknown),
// never a guessed 200k that would tint a half-empty 1M context red (PR #609
// F3). Its chip gets a share from the window the CLI itself reported for the
// turn instead (chiefusage.Turn.ContextWindow; contextWindow), and shows the
// count alone when there is none; and its model from the one the CLI reported
// (turnModel).
func chiefTurnModel(a agents.Agent, sess agents.ChatSession) string {
	switch {
	case sess.Model != "":
		return sess.Model
	case a.Model != "":
		return a.Model
	}
	return ""
}

// turnModel is the model a chief turn is recorded on (chief_turn_usage.model,
// what the chat's context chip and ⓘ name): the model the runtime REPORTED
// the turn ran on (agents.TurnUsage.Model: a Claude Code CLI's status line),
// else the one muster started the session on (chiefTurnModel). A reading wins
// over the configuration: a session on the CLI's default has no configured
// model at all, and an alias ("opus") is not the id it resolved to.
func turnModel(reported, configured string) string {
	if reported != "" {
		return reported
	}
	return configured
}

// observe is emit, noting every tool the turn calls.
func (u *chiefTurnUsage) observe(emit agents.StreamEmit) agents.StreamEmit {
	return func(ev agents.StreamEvent) {
		if ev.Kind == "tool_call" && ev.ToolName != "" {
			u.mu.Lock()
			u.tools = append(u.tools, ev.ToolName)
			u.mu.Unlock()
		}
		if emit != nil {
			emit(ev)
		}
	}
}

// finish records the turn, which ended with err (nil for an answer). A turn
// the runtime refused as busy (another holds the session) ran nothing and is
// not recorded: the wait sends it again, and that send is the turn.
//
// 🔴 AN ANSWER IS ALSO THE CHIEF'S RECOVERY (chiefTurnAnswered, the one
// recovery point): this is the recorder every door's chief turn passes — the
// chat doors, the machine door and the stall check — so the failed-turn notice
// and the usage-limit notice are settled here, whichever door answered.
func (u *chiefTurnUsage) finish(ctx context.Context, reply string, err error) {
	if _, busy := agentgateway.TurnInFlight(err); busy {
		return
	}
	// A turn to an OpenRouter primary the door refused before admitting any
	// request, re-queued for the Claude primary (chief_primary_model.go): no
	// model ran it, so it is no turn of the chief's — not recorded, as a busy
	// one is not.
	if isPrimaryRequeued(err) {
		return
	}
	if err == nil {
		u.s.chiefTurnAnswered(ctx, u.chief, u.began, reply)
	}
	in, out, read, create, known := u.usage.Snapshot()
	fill, _ := u.usage.Context()
	u.mu.Lock()
	tools := append([]string(nil), u.tools...)
	u.mu.Unlock()
	outcome, proposed := chiefusage.OutcomeOf(tools, err != nil)
	t := chiefusage.Turn{Chief: u.chief.ID, Trigger: u.trigger, Outcome: outcome, RuleProposed: proposed, Known: known,
		Tokens:   chiefusage.Tokens{Input: in, Output: out, CacheRead: read, CacheCreation: create},
		Duration: time.Since(u.start), SessionID: u.session, Model: turnModel(u.usage.Model(), u.model), ContextTokens: fill,
		ContextWindow: u.usage.Window()}
	bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if rerr := u.s.ext.ChiefUsage.RecordTurn(bctx, t); rerr != nil {
		u.s.logger.Printf("chief usage: record %s's turn (%s): %v", u.chief.Name, u.trigger.Kind, rerr)
	}
}

// recordHandling records that handler handled plugin message m of plugin p
// (ruleID for a rule's hit, fallbackRuleID for a hand-off to the chief after a
// rule could not route it). Nothing without the telemetry store.
func (s *Server) recordHandling(ctx context.Context, p plugins.Plugin, m plugins.Message, handler string, ruleID, fallbackRuleID int64) {
	if s.ext.ChiefUsage == nil || m.ID <= 0 {
		return
	}
	bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	h := chiefusage.Handling{MessageID: m.ID, Plugin: p.Name, Sender: m.Sender, Handler: handler, RuleID: ruleID, FallbackRuleID: fallbackRuleID}
	if err := s.ext.ChiefUsage.RecordHandling(bctx, h); err != nil {
		s.logger.Printf("chief usage: record message %d's handler %s: %v", m.ID, handler, err)
	}
}

// turnTriggerFor is what started a turn entered by runEnteredTurn: a line
// the owner typed on a session's view (about set), one they typed in the
// chat, or — typed by nobody — muster's own (a route's answer or hand-back:
// startRouteTurn).
func turnTriggerFor(typedBy int64, about *chatSubject) chiefusage.Trigger {
	switch {
	case typedBy > 0 && about != nil:
		return chiefusage.Trigger{Kind: chiefusage.TriggerView}
	case typedBy > 0:
		return chiefusage.Trigger{Kind: chiefusage.TriggerOwnerChat}
	}
	return chiefusage.Trigger{Kind: chiefusage.TriggerHandBack}
}
