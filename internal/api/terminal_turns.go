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

// 🔴 THE SEAM: the gateway muster runs (cmd/muster-server buildGatewayWith)
// IS one, or every opencode Terminal would be refused "cannot reach".
var _ opencodeTerminalGateway = (*agentgateway.Gateway)(nil)

// terminalTurnsPoll is how often an open Terminal's typed turns are read;
// terminalTurnsTail how long after the Terminal closes they still are, while
// ccd says a turn is running or one is not done (a turn typed just before the
// close is still answered).
var (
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
// 🔴 NO ROW IS TYPED_BY ANYONE: a turn typed in the TUI never passed muster's
// signed-in chat doors (TestEveryChatWriterIsClassified), so it is never
// quoted as the owner's covering words.
func (s *Server) storeTerminalTurn(ctx context.Context, a agents.Agent, sess agents.ChatSession, t agents.OpencodeTerminalTurn) (bool, error) {
	_, err := s.ext.Agents.AddChatMessage(ctx, agents.ChatMessage{AgentID: a.ID, SessionID: sess.ID, Role: "user",
		Content: t.Text, TerminalTurn: t.ID})
	if errors.Is(err, agents.ErrTerminalTurnStored) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, p := range t.Parts {
		kind, content := "text", p.Text
		if p.Kind == "tool_call" {
			kind, content = "tool_call", p.Input
		}
		if _, err := s.ext.Agents.AddChatMessage(ctx, agents.ChatMessage{AgentID: a.ID, SessionID: sess.ID, Role: "assistant",
			Content: content, Kind: kind, ToolID: p.ToolID, ToolName: p.ToolName, TerminalTurn: t.ID}); err != nil {
			return true, err
		}
	}
	return true, nil
}

// followTerminalTurns syncs opencode chat sess's terminal turns every
// terminalTurnsPoll until attached is closed (the Terminal's socket ended),
// then once more, and then on for up to terminalTurnsTail while ccd still
// reports a turn running or unfinished. Its context is detached from the
// socket's, so the tail outlives it; ctx ends it early (a shutdown).
func (s *Server) followTerminalTurns(ctx context.Context, a agents.Agent, sess agents.ChatSession, attached <-chan struct{}) {
	g, ok := s.ocTerminalGateway()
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
	tick := time.NewTicker(terminalTurnsPoll)
	defer tick.Stop()
	for open := true; open; {
		select {
		case <-ctx.Done():
			return
		case <-attached:
			open = false
		case <-tick.C:
			pull()
		}
	}
	deadline := time.Now().Add(terminalTurnsTail)
	for pull() && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
