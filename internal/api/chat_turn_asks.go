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
// AN ASK OF THE TURN STILL RUNNING IS IN ITS CHAT NOW — the chief's and a
// dispatched agent's alike (docs/attention.md "Asks in the chat").
//
// A turn's rows are stored only when the turn ENDS (persistTurn; the kickoff
// turn too; an opencode turn's whole reply is read at its end). The card of an
// ask is drawn under the call that raised it (askCardsForChat, ownerCardsFor,
// chiefRaisedCards), so while the agent is still waiting on its question —
// blocked on attention_wait, or still working after asking — the call is not
// in the chat and the card was nowhere: the #chat-log refetch that would draw
// it is cancelled while a turn streams, and no ask event triggers it anyway.
//
// So the agent's asks filed in the turn not stored yet (turnAskOf) are drawn at
// the end of the chat (ui.TurnAsksSlot), open or answered, and re-read on every
// change of the owner's asks through the slot's own cheap read
// (serveChatTurnAsks). Once the turn's rows are stored the ask is older than
// the newest reply row, and its call draws it.
//
// 🔴 THE ROWS DECIDE, NEVER THE TURN COUNT. "The turn not stored yet" is read
// from the chat's rows (turnAsksSince), for the chief exactly as for a
// dispatched agent. The chief's slot used to draw only while sessionTurns
// still counted a turn in the chat, but every door ends that count BEFORE it
// stores the turn's rows (the chat socket, the composer, a delivered answer:
// persistTurn runs after), and the chat.turn event that ends the turn's
// "working…" re-fetches the log right then (on the page that sent the
// message, at its socket's "done": agentChatScript's owed refetch). A render
// in that gap drew the ask nowhere in view: not at the end (no turn counted),
// not at its call (not stored), only in the pin at the top of the chat — and
// a re-read of the slot emptied it. A chief on the gateway route asks in the
// middle of its turn and goes on working, and its turn's rows are written in
// one burst when the turn ends, so every one of its questions is exposed to
// that gap (whether a render lands in it is timing). Now the ask is in the slot from the moment it is filed until the row
// of its call is stored, then at its call: one card, always in view.
//
// 🔴 NO NEW PRIVILEGE, ONE ANSWER PATH. Each card is askCardOf's — askCardOwn
// in a dispatched agent's chat (the card its call draws), askCardChief in the
// chief's — and its controls post to askAnswerPath. Nothing here records an
// answer.
// ---------------------------------------------------------------------------

// turnAsksWindow is how many of a chat's newest rows the slot's own read
// (serveChatTurnAsks) looks through for the turn's start (turnAsksSince).
const turnAsksWindow = 50

// chatTurnAsks is the cards of the asks session's agent filed in the turn not
// stored yet (turnAskOf; lines is the chat's stored rows, oldest first, full
// when they are a capped window whose start is not the session's), oldest
// first, at most ui.AskCardsMax, less any a call already draws (placed). chief
// picks the card: askCardChief in the chief's chat (the viewer's own, or a
// team's they read), askCardOwn in any other (the viewer's own).
func (s *Server) chatTurnAsks(ctx context.Context, session agents.ChatSession, lines []ui.ChatLine, full bool, placed map[int64]bool, chief bool) []ui.AskCard {
	if s.ext.Attention == nil || session.AgentID <= 0 || session.ID <= 0 {
		return nil
	}
	since := turnAsksSince(session, lines, full)
	var mine []attention.Ask
	unstamped := false
	for _, a := range s.sessionAsks(ctx, attention.SessionAsksQuery{AgentID: session.AgentID}) {
		if turnAskOf(a, session, since, placed) {
			mine = append(mine, a)
			unstamped = unstamped || a.AskedSession == ""
		}
	}
	if len(mine) == 0 {
		return nil
	}
	// An ask stamped with no chat (a dispatched agent's attention_ask) is its
	// agent's LATEST chat's — the one its running turn is in. Read only when
	// such an ask is there to draw. Never the chief's: it stamps every
	// question it asks in a chat, and one it did not is its pin's
	// (chiefPinnedAsks), in every chat.
	if unstamped && (chief || s.latestSessionIDs(ctx, []int64{session.AgentID})[session.AgentID] != session.ID) {
		kept := mine[:0]
		for _, a := range mine {
			if a.AskedSession != "" {
				kept = append(kept, a)
			}
		}
		mine = kept
	}
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].ID < mine[j].ID })
	if len(mine) > ui.AskCardsMax {
		mine = mine[len(mine)-ui.AskCardsMax:]
	}
	if len(mine) == 0 {
		return nil
	}
	who := askCardOwn
	if chief {
		who = askCardChief
	}
	ctx = s.withAskCardFacts(ctx, mine)
	var out []ui.AskCard
	for _, a := range mine {
		if c, ok := s.askCardOf(ctx, a, who); ok {
			out = append(out, c)
		}
	}
	return out
}

// turnAsksSince is when the turn not stored yet began, at the latest: the
// newest stored REPLY row in lines (a turn's rows are all its agent's, written
// when it ends). A row the owner or muster wrote during the turn — a message
// typed while it runs, a routed request — is not a reply, and does not move it:
// counted, it would hide every ask the turn filed before that row. With no
// reply row: the oldest row of a full window (the turn began before it, so
// never later), else the session's start.
func turnAsksSince(session agents.ChatSession, lines []ui.ChatLine, full bool) time.Time {
	var since time.Time
	for _, l := range lines {
		if l.Role == "assistant" && l.At.After(since) {
			since = l.At
		}
	}
	switch {
	case !since.IsZero():
		return since
	case full && len(lines) > 0:
		return lines[0].At
	}
	return session.CreatedAt
}

// turnAskOf reports whether a is an ask of session's turn not stored yet
// (chatTurnAsks): a question session's agent raised — never one put to the
// chief, nor a notice — open or answered, raised after since, drawn at no call
// (placed), and asked in THIS chat: stamped with its key (the chief stamps
// every question it asks in a chat turn), or stamped with none (a dispatched
// agent's attention_ask: chatTurnAsks keeps it in the agent's latest chat).
func turnAskOf(a attention.Ask, session agents.ChatSession, since time.Time, placed map[int64]bool) bool {
	switch a.Status {
	case attention.Open, attention.Answered, attention.AnsweredInSession:
	default:
		return false
	}
	return a.ID > 0 && !placed[a.ID] && a.Asker.AgentID > 0 && a.Asker.AgentID == session.AgentID &&
		a.Kind == attention.KindAsk && !a.ToChief &&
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

// serveChatTurnAsks answers GET /ui/agents/{name}/chat-log?part=turn-asks
// (handleAgentChatLog, after its agent and session checks): the slot's
// content now, for the chief's chat and a dispatched agent's alike. Only the
// chat's newest turnAsksWindow rows are read: an ask filed after the newest
// reply among them has no stored call yet to draw it, and one before it is
// drawn by the log.
func (s *Server) serveChatTurnAsks(w http.ResponseWriter, r *http.Request, a agents.Agent, session agents.ChatSession) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if session.ID <= 0 || s.ext.Attention == nil {
		return
	}
	msgs, err := s.ext.Agents.ListRecentChatMessages(ctx, session.ID, turnAsksWindow)
	if err != nil {
		s.logger.Printf("agents: the running turn's asks of session %d: %v", session.ID, err)
		http.Error(w, "could not read the chat", http.StatusInternalServerError)
		return
	}
	// The chief's and a dispatched agent's alike, whether or not a turn is
	// still counted in this chat (sessionTurns): see "THE ROWS DECIDE" above.
	chief := s.isChiefAgent(ctx, a)
	cards := s.chatTurnAsks(ctx, session, chatLinesOf(msgs), len(msgs) >= turnAsksWindow, nil, chief)
	_, _ = w.Write([]byte(ui.TurnAsksInner(cards)))
}
