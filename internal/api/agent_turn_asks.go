package api

import (
	"context"
	"sort"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// A DISPATCHED AGENT'S ASKS IN ITS CHAT WHILE ITS TURN RUNS (docs/attention.md
// "Asks in the chat"). An ask is drawn under the attention_ask call that raised
// it (askCardsForChat), and that call is in the chat only once its turn is
// STORED (persistTurn writes a turn's rows when it ends). An agent that asks
// and then waits on the answer (attention_wait) is inside that turn, so its
// chat drew no card at exactly the moment the owner had to answer: the ask was
// on the Asks page only.
//
// turnAsksFor is the asks of that turn not stored yet: drawn after the
// conversation (ui.AgentDetailView.TurnAsks), open or answered, until the turn
// is stored and its call draws the card instead.
//
// 🔴 NO NEW PRIVILEGE, ONE ANSWER PATH. The rows are the viewer's own
// (SessionAsks names the owner), each card is askCardOf's askCardOwn card —
// the very card the call draws — and its controls post to askAnswerPath.
// Nothing here records an answer.
// ---------------------------------------------------------------------------

// turnAsksFor is agent session.AgentID's asks raised in session's turn that is
// not stored yet, as their cards, oldest first, at most ui.AskCardsMax: asks
// turnAskOf admits after the newest STORED reply row of lines (the stored
// conversation, newest last) and none drawn at a call (placed). Only in the
// agent's latest session (the one its running turn is in): an older one's
// newest row is older still, and would draw every later ask as its own. nil
// when there are none or a read fails (the chat then draws what it did).
func (s *Server) turnAsksFor(ctx context.Context, session agents.ChatSession, lines []ui.ChatLine, placed map[int64]bool) []ui.AskCard {
	if s.ext.Attention == nil || session.AgentID <= 0 {
		return nil
	}
	since := turnAsksSince(session, lines)
	var asks []attention.Ask
	for _, a := range s.sessionAsks(ctx, attention.SessionAsksQuery{AgentID: session.AgentID}) {
		if turnAskOf(a, session, since, placed) {
			asks = append(asks, a)
		}
	}
	if len(asks) == 0 {
		return nil
	}
	if s.latestSessionIDs(ctx, []int64{session.AgentID})[session.AgentID] != session.ID {
		return nil
	}
	sort.SliceStable(asks, func(i, j int) bool { return asks[i].ID < asks[j].ID })
	if len(asks) > ui.AskCardsMax {
		asks = asks[len(asks)-ui.AskCardsMax:]
	}
	// Everything their cards read, once for all of them (ask_card_facts.go).
	ctx = s.withAskCardFacts(ctx, asks)
	var out []ui.AskCard
	for _, a := range asks {
		if c, ok := s.askCardOf(ctx, a, askCardOwn); ok {
			out = append(out, c)
		}
	}
	return out
}

// turnAsksSince is when session's turn not stored yet began, at the latest:
// the newest stored reply row (a turn's rows are all the agent's, written when
// it ends), else the session's start. A row the owner or muster wrote during
// the turn (a typed message, a routed request) is not a reply, and does not
// move it.
func turnAsksSince(session agents.ChatSession, lines []ui.ChatLine) time.Time {
	since := session.CreatedAt
	for _, l := range lines {
		if l.Role == "assistant" && l.At.After(since) {
			since = l.At
		}
	}
	return since
}

// turnAskOf reports whether a is an ask of session's turn not stored yet
// (turnAsksFor): the session's agent's own question — never an owner card (the
// chief's ask_owner) or one put to the chief, nor one asked in another of its
// chats — open or answered, raised after since, drawn at no call (placed).
func turnAskOf(a attention.Ask, session agents.ChatSession, since time.Time, placed map[int64]bool) bool {
	switch a.Status {
	case attention.Open, attention.Answered, attention.AnsweredInSession:
	default:
		return false
	}
	return a.ID > 0 && !placed[a.ID] && a.Asker.AgentID > 0 && a.Asker.AgentID == session.AgentID &&
		a.Kind == attention.KindAsk && !a.OwnerCard && !a.ToChief &&
		(a.AskedSession == "" || a.AskedSession == session.SessionKey) && a.CreatedAt.After(since)
}

// askCardsPlaced is the asks a chat draws at a call (its AskCards).
func askCardsPlaced(cards map[string]ui.AskCard) map[int64]bool {
	placed := map[int64]bool{}
	for _, c := range cards {
		placed[c.ID] = true
	}
	return placed
}
