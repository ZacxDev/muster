package api

import (
	"context"
	"net/http/httptest"
	"strconv"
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

// A CARD THE CHIEF'S CALL RAISED, WHOSE RESULT IS STORED EMPTY, IS STILL IN
// ITS CHAT (chat_turn_asks.go chiefHeldAsk). The fixture: a gateway-route
// chief's agent_dispatch held its start for the owner's approval — muster
// filed the approval card (an owner card stamped with the chat), the call's
// result was stored EMPTY so it names no card — and the chat has moved on
// since (a later turn stored after it). A claude-code chief's result names the
// card (ask_id): drawn under its call, and nowhere else.

const (
	gwHold      = int64(761) // the approval card agent_dispatch's hold raised
	gwHoldOther = int64(762) // the chief's open ask of another chat
	gwHoldNone  = int64(763) // the chief's open ask of no chat
	gwHoldCall  = "call-gw-dispatch"
)

func gwHoldRows(turnAt time.Time, claudeCode bool) []agents.ChatMessage {
	pfx, result := "muster_", ""
	if claudeCode {
		pfx, result = "mcp__muster__", `{"held":true,"ask_id":761}`
	}
	return []agents.ChatMessage{
		{ID: 1, Role: "user", Content: "Start a helper on the parser.", TypedBy: 1, CreatedAt: turnAt.Add(-time.Minute)},
		{ID: 2, Role: "assistant", Kind: "tool_call", ToolID: gwHoldCall, ToolName: pfx + "agent_dispatch",
			Content: `{"target":"pod/gateway","prompt":"fix the parser","request_key":"k-parser","owner_asked":true}`, CreatedAt: turnAt},
		{ID: 3, Role: "assistant", Kind: "tool_result", ToolID: gwHoldCall, ToolName: pfx + "agent_dispatch", ToolOK: true, Content: result, CreatedAt: turnAt},
		{ID: 4, Role: "assistant", Content: "Held for your approval.", CreatedAt: turnAt},
		{ID: 5, Role: "user", Content: "What else is open?", TypedBy: 1, CreatedAt: turnAt.Add(2 * time.Minute)},
		{ID: 6, Role: "assistant", Content: "Nothing else right now.", CreatedAt: turnAt.Add(3 * time.Minute)},
	}
}

func gwHoldFixture(t *testing.T, claudeCode bool) (*Server, []agents.ChatMessage) {
	t.Helper()
	s, now := mentionServer(t)
	turnAt := now.Add(-10 * time.Minute)
	ask := attention.Ask{ID: gwHold, Kind: attention.KindAsk, Owner: 1, Asker: attention.Asker{AgentID: 40, Label: "chief"}, OwnerCard: true,
		AskedSession: gwKey, Question: "Start this agent on the parser fix?", Options: []string{"Approve and start", "Don't start"},
		Status: attention.Open, CreatedAt: turnAt.Add(-5 * time.Second), ExpiresAt: now.Add(time.Hour)}
	// The chief's other open asks: one stamped with ANOTHER chat (a side
	// chat's) and one stamped with none (a task's card): never this chat's
	// end, always its pin.
	other, none := ask, ask
	other.ID, other.AskedSession, other.Question = gwHoldOther, gwKey+":side", "Rename the side board?"
	none.ID, none.AskedSession, none.Question = gwHoldNone, "", "Release the stuck task?"
	rows := gwHoldRows(turnAt, claudeCode)
	ext := s.ext
	ext.Attention = turnAsksStore{mentionAsks{rows: map[int64]attention.Ask{gwHold: ask, gwHoldOther: other, gwHoldNone: none}}}
	ext.Agents = gwAgents{turnAsksAgents{latest: gwSession, msgs: rows}}
	s.UseExtensions(ext)
	return s, rows
}

func gwHoldLog(t *testing.T, s *Server, rows []agents.ChatMessage) string {
	t.Helper()
	v := ui.AgentDetailView{Name: "chief", Status: "running", ActiveSessionID: gwSession, Messages: chatLinesOf(rows)}
	s.withChatLogLive(cardsAs(1), &v, agents.ChatSession{ID: gwSession, AgentID: 40, SessionKey: gwKey})
	body, _, err := ui.ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// gwRow is ask id's card row in html ("" for none): from its row's start to
// the end of its answer form.
func gwRow(html string, id int64) string {
	i := strings.Index(html, `<div id="ask-card-`+strconv.FormatInt(id, 10)+`"`)
	if i < 0 {
		return ""
	}
	rest := html[i:]
	if j := strings.Index(rest, "</form></div>"); j >= 0 {
		return rest[:j+len("</form></div>")]
	}
	return rest
}

const gwHoldCard = `data-ask-card-id="761"`

// TestAChiefsRaisedCardWithAnEmptyResultIsInItsChat: the gateway-route
// chief's held-start approval card, whose call's result was stored empty, is
// drawn in the chat that asked — once, at its end (the slot, after the later
// turn), not only in the pin at the top — and the slot's own read answers it,
// so a re-read keeps it there.
// RED before chiefHeldAsk: the card was the pin's alone, and the slot's read
// answered nothing.
func TestAChiefsRaisedCardWithAnEmptyResultIsInItsChat(t *testing.T) {
	s, rows := gwHoldFixture(t, false)
	html := gwHoldLog(t, s, rows)
	if n := strings.Count(html, gwHoldCard); n != 1 {
		t.Fatalf("the approval card is drawn %d times, want once:\n%s", n, html)
	}
	later, slot, card := strings.Index(html, "Nothing else right now."), strings.Index(html, `id="chat-turn-asks"`), strings.Index(html, gwHoldCard)
	if later < 0 || slot < later || card < slot {
		t.Errorf("the approval card is not at the chat's end (later reply %d, slot %d, card %d):\n%s", later, slot, card, html)
	}
	pin := ccPin(html)
	if strings.Contains(pin, gwHoldCard) {
		t.Errorf("the approval card is pinned at the top instead:\n%s", html)
	}
	for _, id := range []int64{gwHoldOther, gwHoldNone} {
		mark := `data-ask-card-id="` + strconv.FormatInt(id, 10) + `"`
		if strings.Count(html, mark) != 1 || !strings.Contains(pin, mark) {
			t.Errorf("ask %d (another chat's, or none's) is not drawn once, in the pin:\n%s", id, html)
		}
	}
	if body := gwSlot(t, s, false); strings.Count(body, gwHoldCard) != 1 || strings.Contains(body, `data-ask-card-id="762"`) || strings.Contains(body, `data-ask-card-id="763"`) {
		t.Errorf("the slot's read does not answer the approval card once (and no other chat's ask):\n%s", body)
	}
	// Once answered it leaves the end: kept only while OPEN.
	a := s.ext.Attention.(turnAsksStore).rows[gwHold]
	a.Status, a.Answer = attention.Answered, "Approve and start"
	s.ext.Attention.(turnAsksStore).rows[gwHold] = a
	if html := gwHoldLog(t, s, rows); strings.Contains(html, gwHoldCard) {
		t.Errorf("the answered approval card is still drawn at the chat's end:\n%s", html)
	}
}

// TestAChiefsRaisedCardIsTheCardItsCallDraws: the card kept at the chat's end
// is byte for byte the card its call draws where the result names it (a
// claude-code chief): the same answer route, options and "Confirm it's you"
// (chiefAskCard, the one composer) — so its answer goes through the ask's own
// answer route, step-up included. And a claude-code chief's card is drawn
// under its call only: not also at the end, not pinned, not in the slot's
// read (an INVARIANT GUARD of the "one card" half; green before the fix).
func TestAChiefsRaisedCardIsTheCardItsCallDraws(t *testing.T) {
	cs, ccRows := gwHoldFixture(t, true)
	cc := gwHoldLog(t, cs, ccRows)
	if n := strings.Count(cc, gwHoldCard); n != 1 {
		t.Fatalf("claude-code: the approval card is drawn %d times, want once:\n%s", n, cc)
	}
	call, held, slot, card := strings.Index(cc, "Start a helper on the parser."), strings.Index(cc, "Held for your approval."),
		strings.Index(cc, `id="chat-turn-asks"`), strings.Index(cc, gwHoldCard)
	if card < call || card > held || slot < held {
		t.Errorf("claude-code: the approval card is not under its call (call %d, card %d, reply %d, slot %d):\n%s", call, card, held, slot, cc)
	}
	if strings.Contains(ccPin(cc), gwHoldCard) {
		t.Errorf("claude-code: the approval card is pinned as well:\n%s", cc)
	}
	if body := gwSlot(t, cs, false); strings.Contains(body, gwHoldCard) {
		t.Errorf("claude-code: the slot's read draws the card its call draws:\n%s", body)
	}
	atCall := gwRow(cc, gwHold)
	if atCall == "" || !strings.Contains(atCall, `action="`+askAnswerPath("761")+`"`) {
		t.Fatalf("claude-code: no answerable card row under the call:\n%s", cc)
	}
	gs, gRows := gwHoldFixture(t, false)
	if atEnd := gwRow(gwHoldLog(t, gs, gRows), gwHold); atEnd != atCall {
		t.Errorf("the card at the chat's end is not the card its call draws:\nend:  %s\ncall: %s", atEnd, atCall)
	}
	if slotRead := gwSlot(t, gs, false); !strings.Contains(slotRead, atCall) {
		t.Errorf("the slot's read is not the card its call draws:\nslot: %s\ncall: %s", slotRead, atCall)
	}
}

// TestAChiefsAnsweredAskStaysUntilItsTurnIsStored: an ask the owner answered
// while the turn that asked it is still not stored (its card tapped in the
// slot) stays in the slot, drawn ANSWERED with the answer — chiefHeldAsk keeps
// only OPEN asks, so it is the turn's own rule (turnAskOf) that keeps it —
// and once the turn's rows land it is the question card under its call,
// answered, and nowhere else.
func TestAChiefsAnsweredAskStaysUntilItsTurnIsStored(t *testing.T) {
	s, turnAt := gwFixture(t, false, false)
	rows := s.ext.Attention.(turnAsksStore).rows
	a := rows[gwAsk]
	a.Status, a.Answer, a.ResolvedAt = attention.Answered, "basalt box", turnAt
	rows[gwAsk] = a
	html := gwLog(t, s, turnAt, false, false, false)
	slot, card := strings.Index(html, `id="chat-turn-asks"`), strings.Index(html, `data-ask-card="answered" `+gwCard)
	if strings.Count(html, gwCard) != 1 || slot < 0 || card < slot || !strings.Contains(html, ">basalt box</span>") {
		t.Errorf("the answered ask of the turn not stored yet is not in the slot, answered, once (slot %d, card %d):\n%s", slot, card, html)
	}
	if body := gwSlot(t, s, false); !strings.Contains(body, `data-ask-card="answered" `+gwCard) {
		t.Errorf("the slot's read does not keep the answered ask:\n%s", body)
	}
	html = gwLog(t, s, turnAt, true, false, false)
	if strings.Count(html, `data-owner-ask-id="731"`) != 1 || !strings.Contains(html, `data-owner-ask-state="answered"`) || strings.Contains(html, gwCard) {
		t.Errorf("once stored, the answered ask is not the answered question card under its call alone:\n%s", html)
	}
}

// gwAttnRows is a gateway chief's stored turn that asked with attention_ask
// (muster_ prefix, its result stored EMPTY, found by what it asked:
// askCardsForChat), then went on.
func gwAttnRows(turnAt time.Time) []agents.ChatMessage {
	return []agents.ChatMessage{
		{ID: 1, Role: "user", Content: "Check the release gate.", TypedBy: 1, CreatedAt: turnAt.Add(-time.Minute)},
		{ID: 2, Role: "assistant", Kind: "tool_call", ToolID: "call-gw-attn", ToolName: "muster_attention_ask",
			Content: `{"question":"Hold the release for the flaky suite?","options":["Hold it","Ship anyway"]}`, CreatedAt: turnAt},
		{ID: 3, Role: "assistant", Kind: "tool_result", ToolID: "call-gw-attn", ToolName: "muster_attention_ask", ToolOK: true, CreatedAt: turnAt},
		{ID: 4, Role: "assistant", Content: "Asked about the gate.", CreatedAt: turnAt},
	}
}

// TestAChiefsAttentionAskAtItsCallIsNotAlsoInTheSlot: an OPEN attention_ask
// of this chat that its (empty-result) call draws is placed by the slot's own
// read too (chatCallCards' attention_ask leg): drawn under its call, once,
// and never in the slot.
func TestAChiefsAttentionAskAtItsCallIsNotAlsoInTheSlot(t *testing.T) {
	s, now := mentionServer(t)
	turnAt := now.Add(-10 * time.Minute)
	ask := attention.Ask{ID: 771, Kind: attention.KindAsk, Owner: 1, Asker: attention.Asker{AgentID: 40, Label: "chief"}, AskedSession: gwKey,
		Question: "Hold the release for the flaky suite?", Options: []string{"Hold it", "Ship anyway"},
		Status: attention.Open, CreatedAt: turnAt.Add(-5 * time.Second), ExpiresAt: now.Add(time.Hour)}
	rows := gwAttnRows(turnAt)
	ext := s.ext
	ext.Attention = turnAsksStore{mentionAsks{rows: map[int64]attention.Ask{771: ask}}}
	ext.Agents = gwAgents{turnAsksAgents{latest: gwSession, msgs: rows}}
	s.UseExtensions(ext)
	html := gwHoldLog(t, s, rows)
	call, card, reply := strings.Index(html, "Check the release gate."), strings.Index(html, `data-ask-card-id="771"`), strings.Index(html, "Asked about the gate.")
	if strings.Count(html, `data-ask-card-id="771"`) != 1 || card < call || card > reply {
		t.Errorf("the attention_ask card is not drawn once under its call (call %d, card %d, reply %d):\n%s", call, card, reply, html)
	}
	if body := gwSlot(t, s, false); strings.Contains(body, `data-ask-card-id="771"`) {
		t.Errorf("the slot's read draws the card its call draws:\n%s", body)
	}
}

// TestTheChiefsSlotReadSeesACallBeyondFiftyRows: the raising call of an open
// card (a claude-code chief's: its result names the card) lies more than
// turnAsksWindow rows back, inside the log's window: the log draws it under
// the call, so the slot's own read — which reads the log's window when a card
// is held — must place it too, and draw nothing.
func TestTheChiefsSlotReadSeesACallBeyondFiftyRows(t *testing.T) {
	s, rows := gwHoldFixture(t, true)
	at := rows[len(rows)-1].CreatedAt
	for i := 0; i < 2*turnAsksWindow; i++ {
		role, content := "user", "Filler question "+strconv.Itoa(i)+"?"
		if i%2 == 1 {
			role, content = "assistant", "Filler answer "+strconv.Itoa(i)+"."
		}
		at = at.Add(time.Second)
		rows = append(rows, agents.ChatMessage{ID: int64(100 + i), Role: role, Content: content, TypedBy: map[bool]int64{true: 1}[role == "user"], CreatedAt: at})
	}
	if len(rows) <= turnAsksWindow || len(rows) > chatHistoryCap {
		t.Fatalf("control: %d rows, want between %d and %d", len(rows), turnAsksWindow, chatHistoryCap)
	}
	ext := s.ext
	ext.Agents = gwAgents{turnAsksAgents{latest: gwSession, msgs: rows}}
	s.UseExtensions(ext)
	if html := gwHoldLog(t, s, rows); strings.Count(html, gwHoldCard) != 1 || strings.Index(html, gwHoldCard) > strings.Index(html, "Held for your approval.") {
		t.Fatalf("control: the log does not draw the card once under its call:\n%s", html)
	}
	if body := gwSlot(t, s, false); strings.Contains(body, gwHoldCard) {
		t.Errorf("the slot's read draws a card the log draws under a call %d rows back:\n%s", len(rows)-1, body)
	}
}

// BenchmarkTheChiefsSlotRead is the chief's slot read (?part=turn-asks) over
// a 200-row chat with 10 of the chief's open asks: "held", each stamped with
// this chat and raised at a call (a claude-code result naming it) — the costly
// path, placing every card the log draws — and "none", the same asks stamped
// with another chat — the cheap path. Stores are in memory: this measures the
// read's own work, not its database round trips (TestTheChiefsSlotReadsInBoundedStatements).
func BenchmarkTheChiefsSlotRead(b *testing.B) {
	for _, held := range []bool{true, false} {
		name := map[bool]string{true: "held", false: "none"}[held]
		b.Run(name, func(b *testing.B) {
			s, now := mentionServer(&testing.T{})
			turnAt := now.Add(-time.Hour)
			asks := map[int64]attention.Ask{}
			var rows []agents.ChatMessage
			id := int64(1)
			at := turnAt
			add := func(m agents.ChatMessage) {
				m.ID, m.CreatedAt = id, at
				id++
				at = at.Add(time.Second)
				rows = append(rows, m)
			}
			for i := int64(0); i < 10; i++ {
				ask := attention.Ask{ID: 800 + i, Kind: attention.KindAsk, Owner: 1, Asker: attention.Asker{AgentID: 40, Label: "chief"}, OwnerCard: true,
					AskedSession: gwKey, Question: "Start agent " + strconv.FormatInt(i, 10) + "?", Options: []string{"Approve and start", "Don't start"},
					Status: attention.Open, CreatedAt: at, ExpiresAt: now.Add(time.Hour)}
				if !held {
					ask.AskedSession = gwKey + ":side"
				}
				asks[ask.ID] = ask
				call := "call-bench-" + strconv.FormatInt(i, 10)
				add(agents.ChatMessage{Role: "user", Content: "start one", TypedBy: 1})
				add(agents.ChatMessage{Role: "assistant", Kind: "tool_call", ToolID: call, ToolName: "mcp__muster__agent_dispatch", Content: `{"target":"pod/gateway"}`})
				add(agents.ChatMessage{Role: "assistant", Kind: "tool_result", ToolID: call, ToolName: "mcp__muster__agent_dispatch", ToolOK: true,
					Content: `{"held":true,"ask_id":` + strconv.FormatInt(ask.ID, 10) + `}`})
			}
			for len(rows) < chatHistoryCap {
				add(agents.ChatMessage{Role: "assistant", Content: "A reply line."})
			}
			ext := s.ext
			ext.Attention = turnAsksStore{mentionAsks{rows: asks}}
			ext.Agents = gwAgents{turnAsksAgents{latest: gwSession, msgs: rows}}
			s.UseExtensions(ext)
			ctx := cardsAs(1)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				w := httptest.NewRecorder()
				r := httptest.NewRequest("GET", "/ui/agents/chief/chat-log?session=9&part=turn-asks", nil).WithContext(ctx)
				r.SetPathValue("name", "chief")
				s.handleAgentChatLog(w, r)
			}
		})
	}
}
