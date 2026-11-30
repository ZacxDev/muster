package api

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
)

// AN OPENCODE CHAT'S TERMINAL (agents opencode_terminal.go): before the
// Terminal socket attaches an opencode chat's TUI, muster asks the chief's ccd
// to start it (openOpencodeTerminal); while it is attached, and for a while
// after, muster reads the turns the operator typed into it and stores them in
// the chat log, marked as typed in the Terminal (followTerminalTurns) — so the
// Rendered view and the Terminal do not drift apart.

// opencodeTerminalGateway is what the Terminal of an opencode chat needs of
// the agent gateway (agentgateway.Gateway); found by assertion.
type opencodeTerminalGateway interface {
	OpencodeTerminal(ctx context.Context, a agents.Agent, key, model string) (agents.OpencodeTerminal, error)
	OpencodeTerminalTurns(ctx context.Context, a agents.Agent, key, after string) (agents.OpencodeTerminalTurns, error)
}

// 🔴 THE SEAM: the gateway muster runs (internal/cmd/server buildGatewayWith)
// IS one, or every opencode Terminal would be refused "cannot reach".
var _ opencodeTerminalGateway = (*agentgateway.Gateway)(nil)

// terminalTurnsPoll is how often an open Terminal's typed turns are read;
// terminalTurnsTail how long after the Terminal closes they still are, while
// ccd says a turn is running or one is not done (a turn typed just before the
// close is still answered). A Server's own terminalFollowers.poll and .tail
// override them (tests), so a follower outliving its test reads its server's.
const (
	terminalTurnsPoll = 3 * time.Second
	terminalTurnsTail = 10 * time.Minute
)

// ocTerminalGateway is the gateway as opencodeTerminalGateway, if it is one.
func (s *Server) ocTerminalGateway() (opencodeTerminalGateway, bool) {
	if s.ext.Gateway == nil {
		return nil, false
	}
	g, ok := s.ext.Gateway.(opencodeTerminalGateway)
	return g, ok
}

// openOpencodeTerminal asks a's ccd to start opencode chat sess's TUI: the
// status and error to refuse the socket with, or 0 and nil.
func (s *Server) openOpencodeTerminal(ctx context.Context, a agents.Agent, sess agents.ChatSession) (int, error) {
	g, ok := s.ocTerminalGateway()
	if !ok {
		return http.StatusConflict, errors.New("this muster cannot reach the chief's runtime, so it cannot open an OpenRouter chat's terminal")
	}
	if _, err := g.OpencodeTerminal(ctx, a, sess.SessionKey, sess.Model); err != nil {
		if errors.Is(err, agentgateway.ErrOpencodeTerminalUnsupported) {
			return http.StatusConflict, err
		}
		return http.StatusBadGateway, err
	}
	return 0, nil
}

// terminalTurnLocks serialises the ingestion of one chat's terminal turns (two
// Terminals open on it), by session id.
type terminalTurnLocks struct{ m sync.Map }

func (l *terminalTurnLocks) lock(session int64) func() {
	v, _ := l.m.LoadOrStore(session, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// syncTerminalTurns stores every finished turn typed in opencode chat sess's
// Terminal that the chat does not hold yet. busy: ccd says a turn is running,
// or one is listed unfinished — worth reading again.
func (s *Server) syncTerminalTurns(ctx context.Context, g opencodeTerminalGateway, a agents.Agent, sess agents.ChatSession) (busy bool, err error) {
	defer s.terminalTurns.lock(sess.ID)()
	after := ""
	if st, ok := s.ext.Agents.(agents.TerminalTurnStore); ok {
		if after, err = st.LatestTerminalTurn(ctx, sess.ID); err != nil {
			return false, err
		}
	}
	got, err := g.OpencodeTerminalTurns(ctx, a, sess.SessionKey, after)
	if err != nil {
		return false, err
	}
	busy = got.Running
	stored := 0
	for _, t := range got.Turns {
		if !t.Done {
			busy = true
			// A turn after an unfinished one waits for it: the chat keeps
			// their order.
			break
		}
		ok, err := s.storeTerminalTurn(ctx, a, sess, t)
		if err != nil {
			return busy, err
		}
		if ok {
			stored++
		}
	}
	if stored > 0 {
		s.broadcastTo(a.OwnerID, EventChatReply, a.Name)
	}
	return busy, nil
}

// storeTerminalTurn writes one terminal turn's rows: its user row, then its
// answer's (text and tool calls), all carrying the turn's id. A turn the chat
// already holds (the user row's ErrTerminalTurnStored) writes nothing more.
//
// 🔴 ONE TRANSACTION (agents.ChatTxStore) when the store has them: the user
// row is the cursor the next read asks after (LatestTerminalTurn), so a user
// row stored without its answer — a failure half-way — would never be read
// again and the answer lost. Rolled back, the whole turn is read and stored
// again next time.
//
// 🔴 NO ROW IS TYPED_BY ANYONE: a turn typed in the TUI never passed muster's
// signed-in chat doors (TestEveryChatWriterIsClassified), so it is never
// quoted as the owner's covering words.
func (s *Server) storeTerminalTurn(ctx context.Context, a agents.Agent, sess agents.ChatSession, t agents.OpencodeTerminalTurn) (bool, error) {
	write := func(ctx context.Context) error {
		if _, err := s.ext.Agents.AddChatMessage(ctx, agents.ChatMessage{AgentID: a.ID, SessionID: sess.ID, Role: "user",
			Content: t.Text, TerminalTurn: t.ID}); err != nil {
			return err
		}
		for _, p := range t.Parts {
			kind, content := "text", p.Text
			if p.Kind == "tool_call" {
				kind, content = "tool_call", p.Input
			}
			if _, err := s.ext.Agents.AddChatMessage(ctx, agents.ChatMessage{AgentID: a.ID, SessionID: sess.ID, Role: "assistant",
				Content: content, Kind: kind, ToolID: p.ToolID, ToolName: p.ToolName, TerminalTurn: t.ID}); err != nil {
				return err
			}
		}
		return nil
	}
	var err error
	if tx, ok := s.ext.Agents.(agents.ChatTxStore); ok {
		err = tx.InChatTx(ctx, write)
	} else {
		err = write(ctx)
	}
	if errors.Is(err, agents.ErrTerminalTurnStored) {
		return false, nil
	}
	return err == nil, err
}

// terminalFollowers is the ONE follower of each opencode chat's terminal
// turns, by session id: a Terminal reconnecting, or a second one open on the
// same chat, joins it rather than starting another poller.
type terminalFollowers struct {
	mu sync.Mutex
	m  map[int64]*terminalFollower
	// poll and tail, when set, replace terminalTurnsPoll and
	// terminalTurnsTail (tests). Set before the server serves.
	poll, tail time.Duration
}

// terminalFollower counts the Terminals open on its chat. Guarded by
// terminalFollowers.mu.
type terminalFollower struct{ open int }

// followTerminalTurns follows opencode chat sess's terminal turns while the
// caller's Terminal is open: it joins the chat's follower, or starts one, and
// answers the call that leaves it (when the Terminal closes).
//
// 🔴 ctx IS THE OPENING REQUEST'S, CANCELLATION REMOVED: its principal is what
// the follower's every read and write runs as — the agent's gateway target
// and the chat rows are read and written under row-level security, and a bare
// context.Background() reads nothing (the store answers as nobody). A
// follower started by one Terminal serves the others on the same chat, all of
// which passed the same Terminal gate for that chat.
func (s *Server) followTerminalTurns(ctx context.Context, a agents.Agent, sess agents.ChatSession) (leave func()) {
	ctx = context.WithoutCancel(ctx)
	f := &s.terminalFollowers
	f.mu.Lock()
	if f.m == nil {
		f.m = map[int64]*terminalFollower{}
	}
	fl, ok := f.m[sess.ID]
	if !ok {
		fl = &terminalFollower{}
		f.m[sess.ID] = fl
	}
	fl.open++
	f.mu.Unlock()
	if !ok {
		safeGo(s.logger, "terminal turns follower", func() { s.runTerminalFollower(ctx, a, sess, fl) })
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			fl.open--
			f.mu.Unlock()
		})
	}
}

// runTerminalFollower syncs opencode chat sess's terminal turns every
// terminalTurnsPoll while any Terminal is open on it; once the last closes,
// on for up to terminalTurnsTail while ccd still reports a turn running or
// unfinished (one typed just before the close is still answered), then it
// ends — unless a Terminal opened again meanwhile, which it goes on serving.
//
// ⚠ IT OUTLIVES ITS SOCKETS ON PURPOSE AND NOTHING ENDS IT EARLY: its context
// is the opening request's without its cancellation (the principal, not the
// socket's lifetime), and a shutdown does not wait for it — it is bounded by
// the tail alone, and a sync cut off by an exit is read
// again by the chat's next Terminal (the cursor is the store's).
func (s *Server) runTerminalFollower(ctx context.Context, a agents.Agent, sess agents.ChatSession, fl *terminalFollower) {
	g, ok := s.ocTerminalGateway()
	f := &s.terminalFollowers
	open := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return fl.open
	}
	defer func() {
		f.mu.Lock()
		if f.m[sess.ID] == fl {
			delete(f.m, sess.ID)
		}
		f.mu.Unlock()
	}()
	if !ok {
		return
	}
	pull := func() bool {
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		busy, err := s.syncTerminalTurns(sctx, g, a, sess)
		if err != nil {
			s.logger.Printf("agents: terminal turns of %s session %d: %v", a.Name, sess.ID, err)
		}
		return busy
	}
	poll, tail := terminalTurnsPoll, terminalTurnsTail
	if f.poll > 0 {
		poll = f.poll
	}
	if f.tail > 0 {
		tail = f.tail
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	var deadline time.Time // zero while a Terminal is open
	for {
		<-tick.C
		busy := pull()
		if open() > 0 {
			deadline = time.Time{}
			continue
		}
		if deadline.IsZero() {
			deadline = time.Now().Add(tail)
		}
		if busy && time.Now().Before(deadline) {
			continue
		}
		// Done — unless a Terminal opened between the read and now.
		f.mu.Lock()
		if fl.open > 0 {
			f.mu.Unlock()
			deadline = time.Time{}
			continue
		}
		delete(f.m, sess.ID)
		f.mu.Unlock()
		return
	}
}
