package api

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefusage"
)

// The chat session a chief's turn runs in, for the owner card it raises
// (raiseOwnerCard stores it, attention_delivery delivers the answer there).
//
// Two doors reach a tool call: an in-process turn's dispatch, whose ctx is the
// turn's own (withTurnSession), and a claude-code chief's CLI calling /mcp on a
// request of its own. That request names the CLI it comes from
// (agents.HeaderCCLane, withCallLane), and the chat is that CLI's: laneSession.
// Only a ccd that predates the header names none, and only for it is the chat
// the turn muster is running for the agent at that moment (turnSessions, set by
// chatTurn for the turn's whole run).

type turnSessionKey struct{}

// withTurnSession marks ctx as a turn in chat session key.
func withTurnSession(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, turnSessionKey{}, key)
}

// turnSessionRegistry is agent id -> its running turns, in the order they
// began.
type turnSessionRegistry struct {
	mu   sync.Mutex
	runs map[int64][]turnSessionRun
}

// turnSessionRun is one running turn: its session's key, and whether it runs in
// a lane of its own (a turn route) rather than in the agent's original CLI.
type turnSessionRun struct {
	key  string
	lane bool
}

// begin records agent's turn in key, in the original CLI, until the returned
// func is called; beginIn also takes a lane's.
func (r *turnSessionRegistry) begin(agent int64, key string) func() {
	return r.beginIn(agent, turnSessionRun{key: key})
}

func (r *turnSessionRegistry) beginIn(agent int64, run turnSessionRun) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs == nil {
		r.runs = map[int64][]turnSessionRun{}
	}
	r.runs[agent] = append(r.runs[agent], run)
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		l := r.runs[agent]
		for i := len(l) - 1; i >= 0; i-- {
			if l[i] == run {
				l = append(l[:i:i], l[i+1:]...)
				break
			}
		}
		if len(l) == 0 {
			delete(r.runs, agent)
		} else {
			r.runs[agent] = l
		}
	}
}

// open is every chat session key agent has a turn running in now (a copy).
func (r *turnSessionRegistry) open(agent int64) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, run := range r.runs[agent] {
		out = append(out, run.key)
	}
	return out
}

// original is the session whose turn runs in agent's original CLI now; "" when
// none does, or when turns of several chats claim it (that CLI runs one at a
// time, so which of them it is cannot be told).
func (r *turnSessionRegistry) original(agent int64) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := ""
	for _, run := range r.runs[agent] {
		switch {
		case run.lane || run.key == key:
		case key != "":
			return ""
		default:
			key = run.key
		}
	}
	return key
}

// current is the session of agent's turn begun last.
func (r *turnSessionRegistry) current(agent int64) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.runs[agent]; len(l) > 0 {
		return l[len(l)-1].key
	}
	return ""
}

type callLaneKey struct{}

// withCallLane marks ctx as a tool call of the CLI whose lane is lane: "" is
// the original CLI, which says so with an EMPTY header (measured on the pinned
// CLI); a ccd that predates the header sends none, and its ctx is not marked.
func withCallLane(ctx context.Context, lane string) context.Context {
	return context.WithValue(ctx, callLaneKey{}, lane)
}

// laneSession is the chat a tool call from agent's CLI in lane belongs to.
//
// 🔴 THE CLI'S OWN CHAT, OR NONE; NEVER "THE TURN THAT RUNS NOW". An ask
// stamped with another chat is drawn in it, its notification opens it and its
// answer is delivered there. And a CLI calls tools with no turn of its own
// running: work it left in the background, or its owner typing in its
// Terminal. So a lane is its session, running turn or not; the original CLI is
// the chat whose turn runs in it, and with none, no chat: the ask waits on the
// Asks page and its answer goes to the primary chat.
func (s *Server) laneSession(ctx context.Context, agent int64, lane string) string {
	if lane == "" {
		return s.turnSessions.original(agent)
	}
	for _, k := range s.turnSessions.open(agent) {
		if agents.CCLaneID(k) == lane {
			return k
		}
	}
	if s.ext.Agents == nil {
		return ""
	}
	list, err := s.ext.Agents.ListSessions(ctx, agent)
	if err != nil {
		s.logger.Printf("agents: the chat of agent %d's lane %q: %v (naming none)", agent, lane, err)
		return ""
	}
	for _, sess := range list {
		if agents.CCLaneID(sess.SessionKey) == lane {
			return sess.SessionKey
		}
	}
	return ""
}

// THE TURN'S OWN INPUT: the chat_messages row a turn was started for (the
// owner's line runEnteredTurn stored), so the owner's view line a tool call
// answers is read relative to THAT row, not to whatever the newest row is
// (ownerViewLine). The same two doors: an in-process dispatch reads its turn's
// ctx (withTurnInput); a CLI's /mcp call reads the registry, which answers
// only while exactly ONE turn runs for the agent and that turn's input is
// known — two overlapping turns (one waiting out the other's busy, a delivery
// beside a typed turn) cannot be told apart, so they answer 0.

type turnInputKey struct{}

// withTurnInput marks ctx as the turn whose input is chat message id.
func withTurnInput(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, turnInputKey{}, id)
}

// turnInputFrom is ctx's turn input, 0 for none.
func turnInputFrom(ctx context.Context) int64 {
	id, _ := ctx.Value(turnInputKey{}).(int64)
	return id
}

// turnInputRegistry is agent id -> the inputs of its running turns (0 for a
// turn whose input muster did not store first: a delivery, a nudge).
type turnInputRegistry struct {
	mu   sync.Mutex
	runs map[int64][]int64
}

// begin records agent's turn with input id until the returned func is called.
func (r *turnInputRegistry) begin(agent, id int64) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs == nil {
		r.runs = map[int64][]int64{}
	}
	r.runs[agent] = append(r.runs[agent], id)
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		l := r.runs[agent]
		for i := len(l) - 1; i >= 0; i-- {
			if l[i] == id {
				l = append(l[:i:i], l[i+1:]...)
				break
			}
		}
		if len(l) == 0 {
			delete(r.runs, agent)
		} else {
			r.runs[agent] = l
		}
	}
}

// only is the input of agent's one running turn; 0 when none runs, more than
// one does, or its input is unknown.
func (r *turnInputRegistry) only(agent int64) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.runs[agent]; len(l) == 1 {
		return l[0]
	}
	return 0
}

// turnInputOf is the input row of the turn agent's tool call runs in: ctx's
// turn, else the one turn muster is running for it now, else 0 (unknown).
func (s *Server) turnInputOf(ctx context.Context, agent int64) int64 {
	if id := turnInputFrom(ctx); id > 0 {
		return id
	}
	return s.turnInputs.only(agent)
}

// chiefAskedSession is the chat an ask agent agentID files now is asked in
// (attention.New.AskedSession): its turn's chat (turnSessionOf) when the agent
// is the chief, "" for any other agent, for none (0), and outside a chat's
// turn. Every ask the chief itself raises carries it — raiseCard, attention_ask,
// page_share_request, task_route_attention — so the chat that asked draws the
// card even when the call's stored result names none (chat_turn_asks.go
// chiefHeldAsk).
func (s *Server) chiefAskedSession(ctx context.Context, agentID int64) string {
	if agentID <= 0 {
		return ""
	}
	if _, chief, err := s.agentIsChief(ctx, agentID); err != nil || !chief {
		return ""
	}
	return s.turnSessionOf(ctx, agentID)
}

// turnSessionOf is the chat session key agent's tool call belongs to: ctx's
// turn, else its CLI's own chat (laneSession), else (a ccd that names no CLI)
// that of the turn muster is running for it now; "" for unknown: the answer
// goes to its default session.
func (s *Server) turnSessionOf(ctx context.Context, agent int64) string {
	if k, _ := ctx.Value(turnSessionKey{}).(string); k != "" {
		return k
	}
	if lane, ok := ctx.Value(callLaneKey{}).(string); ok {
		return s.laneSession(ctx, agent, lane)
	}
	return s.turnSessions.current(agent)
}

// THE TURN ITSELF: what started it, and an identity of its own. A turn's
// INPUT ROW cannot answer either while it runs: a plugin delivery and an
// attention answer store their row only after the turn (their input is 0
// here), so "the newest row" during such a turn is the PREVIOUS turn's. So
// every turn is recorded as the door started it — its chiefusage.Trigger, the
// one each door already sets for the token telemetry — under a serial no other
// turn shares, on the same two doors: ctx for an in-process dispatch, the
// registry for a CLI's /mcp call (one running turn only, as turnInputs).

// turnRecord is one running turn: serial is its own (never a row's id), and
// trigger what started it.
type turnRecord struct {
	serial  int64
	trigger chiefusage.Trigger
}

type turnRecordKey struct{}

// withTurnRecord marks ctx as turn r.
func withTurnRecord(ctx context.Context, r turnRecord) context.Context {
	return context.WithValue(ctx, turnRecordKey{}, r)
}

// turnRecordRegistry is agent id -> its running turns.
type turnRecordRegistry struct {
	mu   sync.Mutex
	runs map[int64][]turnRecord
}

// begin records agent's turn r until the returned func is called.
func (g *turnRecordRegistry) begin(agent int64, r turnRecord) func() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.runs == nil {
		g.runs = map[int64][]turnRecord{}
	}
	g.runs[agent] = append(g.runs[agent], r)
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		l := slices.DeleteFunc(g.runs[agent], func(x turnRecord) bool { return x.serial == r.serial })
		if len(l) == 0 {
			delete(g.runs, agent)
		} else {
			g.runs[agent] = l
		}
	}
}

// only is agent's one running turn; false when none runs or several do.
func (g *turnRecordRegistry) only(agent int64) (turnRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if l := g.runs[agent]; len(l) == 1 {
		return l[0], true
	}
	return turnRecord{}, false
}

// beginTurnRecord starts recording agent's turn, started as ctx's door says
// (chiefusage.TriggerFrom), under a fresh serial: the ctx to run it in and the
// func that ends the record. The serial starts at the boot's milliseconds ×
// 1000, so a restart does not reuse a turn id a stored hold still names, and
// it stays inside a JSON number's exact range.
func (s *Server) beginTurnRecord(ctx context.Context, agent int64) (context.Context, func()) {
	s.turnSerial.CompareAndSwap(0, time.Now().UnixMilli()*1000)
	r := turnRecord{serial: s.turnSerial.Add(1), trigger: chiefusage.TriggerFrom(ctx)}
	return withTurnRecord(ctx, r), s.turnRecords.begin(agent, r)
}

// currentTurn is the turn agent's tool call runs in: ctx's, else the one turn
// muster is running for it now; false when that is unknown (none, or several).
func (s *Server) currentTurn(ctx context.Context, agent int64) (turnRecord, bool) {
	if r, ok := ctx.Value(turnRecordKey{}).(turnRecord); ok && r.serial > 0 {
		return r, true
	}
	return s.turnRecords.only(agent)
}
