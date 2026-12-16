package api

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN ASK OF THE TURN STILL RUNNING IS IN ITS CHAT NOW (operator report: the
// chief's asks reached the owner as notifications, not as cards in its chat).
//
// The cause, reproduced on real asks: a turn's rows are stored only when the
// turn ENDS (persistTurn; an opencode turn's whole reply is read at its end,
// ccd's ocTurnOutcome). The card of an ask is drawn under the call that
// raised it (askCardsForChat, ownerCardsFor, chiefRaisedCards), so while the
// chief is still waiting on its question — blocked on attention_wait, or
// still working after asking — the call is not in the chat and the card was
// nowhere: the #chat-log refetch that would draw it is cancelled while a turn
// streams, and no ask event triggers it anyway.
//
// So an ask the chat's agent filed IN THIS CHAT (its AskedSession — the chief
// stamps every question it asks in a chat turn: raiseCard, toolAttentionAsk)
// AFTER the chat's newest stored row is drawn at the end of the chat while a
// turn runs in it (ui.TurnAsksSlot), re-read on every change of the owner's
// asks. With no turn running, an ask no call draws is pinned, as before. Once the
// turn's rows are stored the ask is older than the newest row, and its call
// draws it (or, never placed, the pin does: chiefPinnedAsks).
// ---------------------------------------------------------------------------

// chatTurnAsks is the cards of the asks session's agent filed in session
// after lines' newest row (all of them for a chat with no rows), oldest
// first, at most ui.AskCardsMax — less any a call already draws (placed). The
// viewer's own, or a team's they read (askCardOf, askCardChief).
func (s *Server) chatTurnAsks(ctx context.Context, session agents.ChatSession, lines []ui.ChatLine, placed map[int64]bool) []ui.AskCard {
	if s.ext.Attention == nil || session.AgentID <= 0 || session.SessionKey == "" {
		return nil
	}
	var since time.Time
	if n := len(lines); n > 0 {
		since = lines[n-1].At
	}
	var mine []attention.Ask
	for _, a := range s.sessionAsks(ctx, attention.SessionAsksQuery{AgentID: session.AgentID}) {
		if a.Asker.AgentID != session.AgentID || a.AskedSession != session.SessionKey || a.Kind != attention.KindAsk || a.ToChief ||
			placed[a.ID] || !a.CreatedAt.After(since) {
			continue
		}
		mine = append(mine, a)
	}
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].ID < mine[j].ID })
	if len(mine) > ui.AskCardsMax {
		mine = mine[len(mine)-ui.AskCardsMax:]
	}
	if len(mine) == 0 {
		return nil
	}
	ctx = s.withAskCardFacts(ctx, mine)
	var out []ui.AskCard
	for _, a := range mine {
		if c, ok := s.askCardOf(ctx, a, askCardChief); ok {
			out = append(out, c)
		}
	}
	return out
}

// serveChatTurnAsks answers GET /ui/agents/{name}/chat-log?part=turn-asks
// (handleAgentChatLog, after its agent and session checks): the slot's
// content now — nothing for a chat that is not a chief's, as the full log
// draws no slot there. Its newest row is the only one read: an ask filed after
// it has no stored call yet to draw it.
func (s *Server) serveChatTurnAsks(w http.ResponseWriter, r *http.Request, a agents.Agent, session agents.ChatSession) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if session.ID <= 0 || !s.sessionTurns.inFlight(session.SessionKey) || !s.isChiefAgent(ctx, a) {
		return // no turn running here: an ask no call draws is the pin's
	}
	msgs, err := s.ext.Agents.ListRecentChatMessages(ctx, session.ID, 1)
	if err != nil {
		s.logger.Printf("agents: the running turn's asks of session %d: %v", session.ID, err)
		http.Error(w, "could not read the chat", http.StatusInternalServerError)
		return
	}
	_, _ = w.Write([]byte(ui.TurnAsksInner(s.chatTurnAsks(ctx, session, chatLinesOf(msgs), nil))))
}
