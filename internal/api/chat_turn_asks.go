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
// not at its call (not stored) — and a re-read of the slot emptied it. A chief on the gateway route asks in the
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
// picks the card: the chief's card (chiefAskCard: askCardChief, the viewer's
// own or a team's they read, with back the chat's own page) in the chief's
// chat, askCardOwn in any other (the viewer's own). In the chief's chat it
// also keeps every OPEN ask stamped with this chat that no call draws
// (chiefHeldAsk), however old.
func (s *Server) chatTurnAsks(ctx context.Context, session agents.ChatSession, lines []ui.ChatLine, full bool, placed map[int64]bool, chief bool, back string) []ui.AskCard {
	if s.ext.Attention == nil || session.AgentID <= 0 || session.ID <= 0 {
		return nil
	}
	return s.turnAsksFrom(ctx, session, lines, full, placed, chief, back, s.chatAsks(ctx, session, chief))
}

// chatAsks is the asks session's chat may draw at its end: its agent's own
// (sessionAsks) and, in the chief's chat, every OPEN one asked in this chat
// that list leaves out (chiefHeldAsk) — muster's slots card raised by a call
// here, and in a team chief's chat an ask filed under another member.
func (s *Server) chatAsks(ctx context.Context, session agents.ChatSession, chief bool) []attention.Ask {
	asks := s.sessionAsks(ctx, attention.SessionAsksQuery{AgentID: session.AgentID})
	if !chief {
		return asks
	}
	open, err := s.ext.Attention.Open(ctx)
	if err != nil {
		s.logger.Printf("chief chat: the open asks of session %d: %v", session.ID, err)
		return asks
	}
	have := map[int64]bool{}
	for _, a := range asks {
		have[a.ID] = true
	}
	for _, a := range open {
		if !have[a.ID] && chiefHeldAsk(a, session, nil) {
			asks = append(asks, a)
		}
	}
	return asks
}

// turnAsksFrom is chatTurnAsks over asks, the agent's session asks already
// read (sessionAsks).
func (s *Server) turnAsksFrom(ctx context.Context, session agents.ChatSession, lines []ui.ChatLine, full bool, placed map[int64]bool,
	chief bool, back string, asks []attention.Ask) []ui.AskCard {
	since := turnAsksSince(session, lines, full)
	var mine []attention.Ask
	unstamped := false
	for _, a := range asks {
		if turnAskOf(a, session, since, placed) || (chief && chiefHeldAsk(a, session, placed)) {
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
	// question it asks in a chat, and one it did not was asked in none, so no
	// chat of its draws it (chief_chat_asks.go).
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
	ctx = s.withAskCardFacts(ctx, mine)
	var out []ui.AskCard
	for _, a := range mine {
		var c ui.AskCard
		var ok bool
		if chief {
			// The card its call would draw (chiefRaisedCards): its answer
			// route, its options and its "Confirm it's you" are the same.
			c, ok = s.chiefAskCard(ctx, a, back)
		} else {
			c, ok = s.askCardOf(ctx, a, askCardOwn)
		}
		if ok {
			out = append(out, c)
		}
	}
	return out
}

// chiefHeldAsk reports whether a is an ask the chief's chat (session) keeps
// at its end until it is answered: OPEN, a question the chief raised (never
// one put to it, nor a notice) or the slots card a call here had muster raise,
// stamped with THIS chat, and drawn at no call here (placed) — whenever it was
// filed: a call that has scrolled out of the window the chat draws is one no
// call draws.
//
// 🔴 A CARD RAISED BY A CALL WHOSE RESULT IS STORED EMPTY HAS NO CALL TO BE
// DRAWN UNDER. The cards the chief's calls raise (agent_dispatch's held start
// and its approval, a call invite, a page share …: chiefRaiseKeys) are found
// by the id their result names; a gateway-route chief's results are stored
// empty, so its call drew none, and once its turn was stored the card was in
// view nowhere in the chat: a "Start this agent?" approval the owner never saw
// in the chat that asked it. So an open ask of
// this chat that no call draws stays in the slot at the end until it closes;
// one its call draws (a claude-code chief's result names it) is placed, and
// drawn there only.
//
// It holds for every ask the CHIEF ITSELF raises, because each one names the
// chat it was asked in: ask_owner (plain or proposing), attention_ask, and
// through raiseCard agent_dispatch's held start and approval, call_invite and
// the proposals (succession, end session, routing rule); page_share_request
// and task_route_attention through chiefAskedSession. And for the slots card
// (raiseChiefSlotsCard), muster's own, stamped with the chat whose call had it
// raised. Not for a host step-up confirmation: it is drawn at the call whose
// result names it.
func chiefHeldAsk(a attention.Ask, session agents.ChatSession, placed map[int64]bool) bool {
	raised := a.Asker.AgentID > 0 && a.Asker.AgentID == session.AgentID && a.Kind == attention.KindAsk && !a.ToChief
	return a.ID > 0 && a.Status == attention.Open && !placed[a.ID] && (raised || a.ChiefSlots) &&
		session.SessionKey != "" && a.AskedSession == session.SessionKey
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
// content now, for the chief's chat and a dispatched agent's alike. A
// dispatched agent's chat reads only its newest turnAsksWindow rows: an ask
// filed after the newest reply among them has no stored call yet to draw it,
// and one before it is drawn by the log. The chief's reads the log's window
// (chatHistoryCap) and places its asks as the log does (chiefCallPlaced), so
// an open ask it keeps at its end (chiefHeldAsk) is never also at its call.
func (s *Server) serveChatTurnAsks(w http.ResponseWriter, r *http.Request, a agents.Agent, session agents.ChatSession) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if session.ID <= 0 || s.ext.Attention == nil {
		return
	}
	chief := s.isChiefAgent(ctx, a)
	asks := s.chatAsks(ctx, session, chief)
	// The chief's chat keeps an open ask of it at its end until a call draws
	// it (chiefHeldAsk), so when one is open its slot must know every call the
	// log draws: it reads the log's own window and places the asks as the log
	// does (chiefCallPlaced). 🔴 ONLY THEN: that is the costly path (a raised
	// card's composition for each raising call), and this read runs on every
	// change of the owner's asks; with no open ask stamped with this chat,
	// nothing can be held and the slot needs only the newest reply, exactly as
	// a dispatched agent's (benchmarked: BenchmarkTheChiefsSlotRead).
	held := false
	if chief {
		for _, x := range asks {
			if chiefHeldAsk(x, session, nil) {
				held = true
				break
			}
		}
	}
	window := turnAsksWindow
	if held {
		window = chatHistoryCap
	}
	msgs, err := s.ext.Agents.ListRecentChatMessages(ctx, session.ID, window)
	if err != nil {
		s.logger.Printf("agents: the running turn's asks of session %d: %v", session.ID, err)
		http.Error(w, "could not read the chat", http.StatusInternalServerError)
		return
	}
	// The chief's and a dispatched agent's alike, whether or not a turn is
	// still counted in this chat (sessionTurns): see "THE ROWS DECIDE" above.
	lines := chatLinesOf(msgs)
	var placed map[int64]bool
	back := ""
	if chief {
		back = ui.AgentSessionHref(a.Name, session.ID)
	}
	if held {
		placed = s.chiefCallPlaced(ctx, session, lines, back)
	}
	cards := s.turnAsksFrom(ctx, session, lines, len(msgs) >= window, placed, chief, back, asks)
	_, _ = w.Write([]byte(ui.TurnAsksInner(cards)))
}

// chiefCallPlaced is the asks the chief's chat (session, its stored rows
// lines) draws AT A CALL, by the log's own rule (withChatLogLive →
// chiefChatPlaced): its question cards drawn with buttons, its attention_ask
// cards and the cards its calls raised. The slot's own read uses it so it
// leaves out exactly what the log draws elsewhere.
func (s *Server) chiefCallPlaced(ctx context.Context, session agents.ChatSession, lines []ui.ChatLine, back string) map[int64]bool {
	ctx, chat := withAskCardChat(ctx, session)
	v := ui.AgentDetailView{Messages: lines}
	v.OwnerCards, v.AskCards = s.chatCallCards(ctx, chat, session, lines, back, true)
	return chiefChatPlaced(&v)
}
