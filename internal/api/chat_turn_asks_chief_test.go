package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// A CHIEF'S QUESTION STAYS IN VIEW FROM THE MOMENT IT IS FILED UNTIL ITS CALL
// IS STORED, AND IS DRAWN ONCE (chat_turn_asks.go, "THE ROWS DECIDE"). The
// fixture is a chief on the gateway route: it asks with muster_ask_owner in
// the middle of its turn and goes on working, every tool result of its turn is
// stored EMPTY (so its question card is found by what it asked: matchAskCalls),
// and the turn's rows are written in one burst when the turn ends — after the
// turn's count has already ended (persistTurn runs after every door's
// countSessionTurn end). Read as HTML only, through withChatLogLive (the one
// composer of #chat-log) and the slot's own route.

const (
	gwAsk     = int64(731) // the chief's ask_owner card, asked in its chat during the turn
	gwSession = int64(9)
	gwKey     = "sk-chief-gateway"
	gwCall    = "call-gw-ask"
)

// gwAgents is turnAsksAgents whose every session is the chief's (agent 40) chat.
type gwAgents struct{ turnAsksAgents }

func (gwAgents) GetSession(_ context.Context, id int64) (agents.ChatSession, error) {
	return agents.ChatSession{ID: id, AgentID: 40, SessionKey: gwKey}, nil
}

// gwRows is the chief's chat: an earlier turn, then the owner's message that
// started the turn (stored when it starts). stored adds that turn's rows, as
// the gateway route stores them: its tool calls with EMPTY results, then its
// reply. claudeCode spells them as a claude-code chief does instead: the
// mcp__muster__ prefix and a result naming the ask.
func gwRows(turnAt time.Time, stored, claudeCode bool) []agents.ChatMessage {
	rows := []agents.ChatMessage{
		{ID: 1, Role: "user", Content: "Set up the nightly scan.", TypedBy: 1, CreatedAt: turnAt.Add(-30 * time.Minute)},
		{ID: 2, Role: "assistant", Content: "Scan settings drafted.", CreatedAt: turnAt.Add(-29 * time.Minute)},
		{ID: 3, Role: "user", Content: "Pick the faster box.", TypedBy: 1, CreatedAt: turnAt.Add(-2 * time.Minute)},
	}
	if !stored {
		return rows
	}
	pfx, result := "muster_", ""
	if claudeCode {
		pfx, result = "mcp__muster__", `{"asked":true,"ask_id":731}`
	}
	return append(rows,
		agents.ChatMessage{ID: 4, Role: "assistant", Kind: "tool_call", ToolID: "call-gw-list", ToolName: pfx + "attention_list", Content: `{}`, CreatedAt: turnAt},
		agents.ChatMessage{ID: 5, Role: "assistant", Kind: "tool_result", ToolID: "call-gw-list", ToolName: pfx + "attention_list", ToolOK: true, CreatedAt: turnAt},
		agents.ChatMessage{ID: 6, Role: "assistant", Kind: "tool_call", ToolID: gwCall, ToolName: pfx + "ask_owner",
			Content: `{"question":"Which box runs the nightly scan?","options":[{"label":"amber box"},{"label":"basalt box"}]}`, CreatedAt: turnAt},
		agents.ChatMessage{ID: 7, Role: "assistant", Kind: "tool_result", ToolID: gwCall, ToolName: pfx + "ask_owner", ToolOK: true, Content: result, CreatedAt: turnAt},
		agents.ChatMessage{ID: 8, Role: "assistant", Content: "Waiting on your pick of box.", CreatedAt: turnAt},
	)
}

// gwFixture is mentionServer with the chief's one ask: an owner card asked in
// its chat a minute before the turn's rows are stored (turnAt), still open.
func gwFixture(t *testing.T, stored, claudeCode bool) (*Server, time.Time) {
	t.Helper()
	s, now := mentionServer(t)
	turnAt := now.Add(-10 * time.Second)
	ask := attention.Ask{ID: gwAsk, Kind: attention.KindAsk, Owner: 1, Asker: attention.Asker{AgentID: 40, Label: "chief"}, OwnerCard: true,
		AskedSession: gwKey, Question: "Which box runs the nightly scan?", Options: []string{"amber box", "basalt box"},
		Status: attention.Open, CreatedAt: turnAt.Add(-time.Minute), ExpiresAt: now.Add(time.Hour)}
	ext := s.ext
	ext.Attention = turnAsksStore{mentionAsks{rows: map[int64]attention.Ask{gwAsk: ask}}}
	ext.Agents = gwAgents{turnAsksAgents{latest: gwSession, msgs: gwRows(turnAt, stored, claudeCode)}}
	s.UseExtensions(ext)
	return s, turnAt
}

// gwLog draws the chief's chat (session gwSession) as owner 1, with a turn
// counted in it (counted) or none.
func gwLog(t *testing.T, s *Server, turnAt time.Time, stored, claudeCode, counted bool) string {
	t.Helper()
	if counted {
		_, end := s.sessionTurns.beginEdge(gwKey)
		defer end()
	}
	v := ui.AgentDetailView{Name: "chief", Status: "running", ActiveSessionID: gwSession, Messages: chatLinesOf(gwRows(turnAt, stored, claudeCode))}
	s.withChatLogLive(cardsAs(1), &v, agents.ChatSession{ID: gwSession, AgentID: 40, SessionKey: gwKey})
	body, _, err := ui.ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// gwSlot is the slot's own read (GET the chat log with ?part=turn-asks), as
// owner 1, with a turn counted in the chat or none.
func gwSlot(t *testing.T, s *Server, counted bool) string {
	t.Helper()
	if counted {
		_, end := s.sessionTurns.beginEdge(gwKey)
		defer end()
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/ui/agents/chief/chat-log?session=9&part=turn-asks", nil).WithContext(cardsAs(1))
	r.SetPathValue("name", "chief")
	s.handleAgentChatLog(w, r)
	if w.Code != 200 {
		t.Fatalf("the slot's read: %d\n%s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

const gwCard = `data-ask-card-id="731"`

// TestAChiefsAskIsInViewBetweenItsTurnsEndAndItsRows: the turn has ENDED — no
// turn is counted in the chat any more — and its rows are not stored yet (the
// gap every door leaves between its count's end and persistTurn, which the
// turn's end re-fetches the log into). The chief's question is drawn at the
// end of the chat, in the slot, after the owner's message, once — not only in
// the pin at the top of the chat, out of view — and the slot's own read still
// answers it, so a re-read in the gap does not empty the slot.
// RED before "THE ROWS DECIDE": the log pinned it at the top (no slot card)
// and the slot's read answered nothing.
func TestAChiefsAskIsInViewBetweenItsTurnsEndAndItsRows(t *testing.T) {
	s, turnAt := gwFixture(t, false, false)
	html := gwLog(t, s, turnAt, false, false, false)
	if n := strings.Count(html, gwCard); n != 1 {
		t.Fatalf("the ask is drawn %d times, want once:\n%s", n, html)
	}
	msg, slot, card := strings.Index(html, "Pick the faster box."), strings.Index(html, `id="chat-turn-asks"`), strings.Index(html, gwCard)
	if msg < 0 || slot < msg || card < slot {
		t.Errorf("the ask is not in the slot after the owner's message (message %d, slot %d, card %d):\n%s", msg, slot, card, html)
	}
	if strings.Contains(html, "data-ask-pin") {
		t.Errorf("the ask is pinned at the top of the chat instead:\n%s", html)
	}
	if body := gwSlot(t, s, false); strings.Count(body, gwCard) != 1 {
		t.Errorf("the slot's read, with no turn counted, does not answer the ask once:\n%s", body)
	}
}

// TestAChiefsAskIsInTheSlotWhileItsTurnIsCounted: while the turn is still
// counted, the ask is in the slot (the log and the slot's read). An
// INVARIANT GUARD: green before and after the fix (the case #1454 drew).
func TestAChiefsAskIsInTheSlotWhileItsTurnIsCounted(t *testing.T) {
	s, turnAt := gwFixture(t, false, false)
	html := gwLog(t, s, turnAt, false, false, true)
	if n, slot, card := strings.Count(html, gwCard), strings.Index(html, `id="chat-turn-asks"`), strings.Index(html, gwCard); n != 1 || slot < 0 || card < slot {
		t.Errorf("mid-turn: the ask drawn %d times (slot %d, card %d), want once in the slot:\n%s", n, slot, card, html)
	}
	if body := gwSlot(t, s, true); strings.Count(body, gwCard) != 1 {
		t.Errorf("mid-turn: the slot's read does not answer the ask once:\n%s", body)
	}
}

// TestAChiefsStoredAskIsDrawnOnceAtItsCall: once the turn's rows are stored,
// the question is the chief's question card under its call — matched by what
// it asked for the gateway route's EMPTY result, named by the result for a
// claude-code chief — and NOT also in the slot or the pin, whether or not
// another turn is counted in the chat (the answer's delivery, say); and the
// slot's own read answers nothing for it. An INVARIANT GUARD of the "one card"
// half: it pins that drawing the slot by the rows (not the count) never adds
// a second card for an ask its stored call draws.
func TestAChiefsStoredAskIsDrawnOnceAtItsCall(t *testing.T) {
	for _, cc := range []bool{false, true} {
		for _, counted := range []bool{false, true} {
			s, turnAt := gwFixture(t, true, cc)
			html := gwLog(t, s, turnAt, true, cc, counted)
			if n := strings.Count(html, `data-owner-ask-id="731"`); n != 1 {
				t.Errorf("claude-code %v, counted %v: the question card is drawn %d times, want once:\n%s", cc, counted, n, html)
			}
			if strings.Contains(html, gwCard) || strings.Contains(html, "data-ask-pin") {
				t.Errorf("claude-code %v, counted %v: the stored ask is drawn a second time (slot or pin):\n%s", cc, counted, html)
			}
			call, reply := strings.Index(html, `data-tool-id="`+gwCall+`"`), strings.Index(html, "Waiting on your pick of box.")
			if call < 0 || reply < call {
				t.Errorf("claude-code %v, counted %v: the card is not under its call, before the reply (%d, %d):\n%s", cc, counted, call, reply, html)
			}
			if body := gwSlot(t, s, counted); strings.Contains(body, gwCard) {
				t.Errorf("claude-code %v, counted %v: the slot's read draws the stored ask:\n%s", cc, counted, body)
			}
		}
	}
}
