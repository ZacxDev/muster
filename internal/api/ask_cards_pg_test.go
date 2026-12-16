package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
)

// ASKS IN THE CHAT THAT RAISED THEM (ask_cards.go), on a real Postgres: each
// ask is raised through the real attention_ask tool (POST /mcp) and the chat
// is read the way the browser reads it. The literal routes, field names and
// headers are pinned here, never read from the code under test.

const (
	tInlineQuestion = "Ship the retry fix tonight?"
	tInlineShip     = "Ship it tonight"
	tInlineHold     = "Hold for Monday"
)

// askChatRowsFor is an agent's stored turn around an attention_ask call whose
// result is result (what the tool returned; "" for a runtime that stores it
// empty), between two replies with words of their own.
func askChatRowsFor(result string) []agents.ChatMessage {
	return []agents.ChatMessage{
		{Role: "user", Content: "Fix the flaky login test", TypedBy: 1},
		{Role: "assistant", Content: "Before I change the retry, one question."},
		{Role: "assistant", Kind: "tool_call", ToolID: "call_inline_q", ToolName: attentionAskTool,
			Content: `{"question":"` + tInlineQuestion + `","options":["` + tInlineShip + `","` + tInlineHold + `"]}`},
		{Role: "assistant", Kind: "tool_result", ToolID: "call_inline_q", ToolName: attentionAskTool, ToolOK: true, Content: result},
		{Role: "assistant", Content: "I have asked; carrying on with the docs meanwhile."},
	}
}

// askToolText raises the ask as token through POST /mcp: the tool's own text.
func (f *attnFixture) askToolText(t *testing.T, token string) (string, int64) {
	t.Helper()
	text, isErr, rpc := f.tool(t, token, attentionAskTool, map[string]any{"question": tInlineQuestion, "options": []string{tInlineShip, tInlineHold}})
	if rpc != nil || isErr {
		t.Fatalf("ask: %v %s", rpc, text)
	}
	id, ok := ui.ReadAskToolResult(text)
	if !ok {
		t.Fatalf("the tool named no ask: %s", text)
	}
	return text, id
}

// TestADispatchedAgentsAskIsInItsChatWhereItWasAsked: the agent's chat — as
// GET /ui/agents/{name}/chat-log draws it — holds the ask's card right under
// the attention_ask call and before the agent's next words: the question, its
// options as buttons and a box for one's own answer, posting to the ask's own
// answer route. RED at origin/main: the chat drew the call's row alone.
func TestADispatchedAgentsAskIsInItsChatWhereItWasAsked(t *testing.T) {
	f := newAttnFixture(t)
	text, id := f.askToolText(t, f.opTok)
	addRows(t, f.pool, 1, f.op, askChatRowsFor(text)...)
	w := f.call(t, http.MethodGet, "/ui/agents/"+f.op.Name+"/chat-log", nil, f.operator())
	if w.Code != http.StatusOK {
		t.Fatalf("chat-log: %d", w.Code)
	}
	body := w.Body.String()
	sid := strconv.FormatInt(id, 10)
	before, card, after := strings.Index(body, "Before I change the retry"), strings.Index(body, `id="ask-card-`+sid+`"`), strings.Index(body, "carrying on with the docs")
	if before < 0 || card < 0 || after < 0 || !(before < card && card < after) {
		t.Fatalf("the card is not where it was asked (%d, %d, %d):\n%s", before, card, after, body)
	}
	for _, want := range []string{
		`data-ask-card="open" data-ask-card-id="` + sid + `"`, `>` + tInlineQuestion + `</a>`,
		`name="option" value="` + tInlineShip + `"`, `name="option" value="` + tInlineHold + `"`, `name="answer"`,
		`<form id="akf-` + sid + `" method="post" action="/attention/asks/` + sid + `/answer"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the chat's card lacks %s", want)
		}
	}
}

// TestTheChiefsOwnAskIsInItsChat: the chief is an agent too: its attention_ask
// is drawn in ITS chat for its owner (a member, not the operator) — with the
// result muster wrote, and with the EMPTY result an opencode session stores
// (the ask filed while the call ran). Composed through withChatLogLive, the
// one composer of #chat-log. RED at origin/main: no card either way.
func TestTheChiefsOwnAskIsInItsChat(t *testing.T) {
	for _, stored := range []string{"as written", "empty"} {
		t.Run(stored, func(t *testing.T) {
			f := newAttnFixture(t)
			// As muster writes a turn: the owner's line as it begins, then
			// the ask, then the turn's own rows when it ends.
			rows := askChatRowsFor("")
			addRows(t, f.pool, f.member, f.chief, rows[0])
			text, id := f.askToolText(t, f.chiefTok)
			if stored == "empty" {
				text = ""
			}
			rows = askChatRowsFor(text)
			sess := addRows(t, f.pool, f.member, f.chief, rows[1:]...)
			ctx := asUser(f.member)
			msgs, err := agents.NewPG(f.pool).ListChatMessages(ctx, sess.ID)
			if err != nil {
				t.Fatal(err)
			}
			v := ui.AgentDetailView{Name: f.chief.Name, Messages: chatLinesOf(msgs), ActiveSessionID: sess.ID}
			f.srv.withChatLogLive(ctx, &v, sess)
			body, _, err := ui.ChatLogBody(v)
			if err != nil {
				t.Fatal(err)
			}
			sid := strconv.FormatInt(id, 10)
			if !strings.Contains(string(body), `data-ask-card="open" data-ask-card-id="`+sid+`"`) || !strings.Contains(string(body), `action="/attention/asks/`+sid+`/answer"`) {
				t.Errorf("the chief's chat has no answerable card for its ask %s:\n%s", sid, body)
			}
			// The operator reads none of it: not their chat, not their ask.
			v2 := ui.AgentDetailView{Name: f.chief.Name, Messages: chatLinesOf(msgs), ActiveSessionID: sess.ID}
			f.srv.withChatLogLive(asUser(1), &v2, sess)
			if len(v2.AskCards) != 0 {
				t.Errorf("another person's view draws the chief's ask: %+v", v2.AskCards)
			}
		})
	}
}

// cardPost posts form to path as askCardJS posts a card's answer: the
// session's cookie, same-origin, HX-Request and the Asks card header.
func (f *attnFixture) cardPost(t *testing.T, path string, form url.Values, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	h := merge(f.operator(), map[string]string{"Content-Type": "application/x-www-form-urlencoded", ui.AsksCardHeader: "1"})
	return f.call(t, http.MethodPost, path, strings.NewReader(form.Encode()), merge(h, hdr))
}

// TestAnInlineAnswerIsTheAskPagesAnswer: the card's form posts to EXACTLY the
// action the ask's own page posts to; an answer sent as the card sends it is
// recorded once, and the card — in the chat and on the live read — then reads
// answered with the answer, the Asks queue's Done tab too; a second answer, a
// post from another origin and one with no session are refused as the ask
// page's own are, and change nothing.
func TestAnInlineAnswerIsTheAskPagesAnswer(t *testing.T) {
	f := newAttnFixture(t)
	text, id := f.askToolText(t, f.opTok)
	addRows(t, f.pool, 1, f.op, askChatRowsFor(text)...)
	sid := strconv.FormatInt(id, 10)
	page := f.page(t, "/attention/asks/"+sid)
	m := regexp.MustCompile(`<form[^>]* method="POST" action="(/attention/asks/` + sid + `/answer)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("the ask page has no answer form")
	}
	log := nodeHTML(f.call(t, http.MethodGet, "/ui/agents/"+f.op.Name+"/chat-log", nil, f.operator()))
	if !strings.Contains(log, `method="post" action="`+m[1]+`"`) {
		t.Fatalf("the card does not post to the ask page's own action %s", m[1])
	}
	// Refused BEFORE anything is recorded: another origin, no session.
	if w := f.call(t, http.MethodPost, m[1], strings.NewReader("option="+url.QueryEscape(tInlineShip)),
		map[string]string{"Cookie": f.operator()["Cookie"], "Content-Type": "application/x-www-form-urlencoded", "Origin": "http://elsewhere.test", ui.AsksCardHeader: "1", "HX-Request": "true"}); w.Code != http.StatusForbidden {
		t.Errorf("another origin: %d", w.Code)
	}
	if w := f.call(t, http.MethodPost, m[1], strings.NewReader("option="+url.QueryEscape(tInlineShip)),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "http://example.com", ui.AsksCardHeader: "1", "HX-Request": "true"}); w.Code < 300 || w.Code == http.StatusOK {
		t.Errorf("no session: %d", w.Code)
	}
	if a := f.askStatus(t, id); a.Status != attention.Open {
		t.Fatalf("a refused post changed the ask: %+v", a)
	}
	if w := f.cardPost(t, m[1], url.Values{"option": {tInlineShip}}, nil); w.Code/100 != 2 {
		t.Fatalf("the card's answer: %d %s", w.Code, w.Body)
	}
	if a := f.askStatus(t, id); a.Status != attention.Answered || a.Answer != tInlineShip {
		t.Fatalf("the ask after the card's answer: %+v", a)
	}
	// A second answer: the card's post and the ask page's post are one refusal.
	second := f.cardPost(t, m[1], url.Values{"answer": {"changed my mind"}}, nil)
	pageSecond := f.call(t, http.MethodPost, m[1], strings.NewReader("answer=changed"), merge(f.operator(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"}))
	if second.Code != http.StatusConflict || pageSecond.Code != http.StatusConflict || !strings.Contains(second.Body.String(), "no longer open") {
		t.Errorf("a second answer: card %d %q, page %d", second.Code, second.Body, pageSecond.Code)
	}
	if a := f.askStatus(t, id); a.Answer != tInlineShip {
		t.Errorf("the second answer changed it: %+v", a)
	}
	// Both places say answered.
	log = nodeHTML(f.call(t, http.MethodGet, "/ui/agents/"+f.op.Name+"/chat-log", nil, f.operator()))
	live := f.page(t, ui.AskCardsPath+"?id="+sid)
	for name, b := range map[string]string{"the chat": log, "the live read": live} {
		if !strings.Contains(b, `data-ask-card="answered" data-ask-card-id="`+sid+`"`) || !strings.Contains(b, ">You answered · <time") ||
			!strings.Contains(b, ">"+tInlineShip+"</span>") || strings.Contains(b, `action="/attention/asks/`+sid+`/answer"`) {
			t.Errorf("%s does not read answered:\n%s", name, b)
		}
	}
	if done := f.page(t, "/attention/history?tab=done"); !strings.Contains(done, tInlineQuestion) {
		t.Errorf("the Asks queue's Done tab does not list the ask answered in the chat")
	}
}

// nodeHTML is a 200's body.
func nodeHTML(w *httptest.ResponseRecorder) string {
	if w.Code != http.StatusOK {
		return ""
	}
	return w.Body.String()
}

// TestAnAnswerInTheQueueFlipsTheChatCard: answered on the Asks page's own
// form (no card header), the ask's card in the chat and on the live read the
// page re-reads it with reads answered; one dismissed there reads withdrawn.
func TestAnAnswerInTheQueueFlipsTheChatCard(t *testing.T) {
	f := newAttnFixture(t)
	text, id := f.askToolText(t, f.opTok)
	addRows(t, f.pool, 1, f.op, askChatRowsFor(text)...)
	other := f.ask(t, f.opTok, "Rotate the staging key?", "rotate")
	sid, oid := strconv.FormatInt(id, 10), strconv.FormatInt(other, 10)
	if live := f.page(t, ui.AskCardsPath+"?id="+sid+"&id="+oid); strings.Count(live, `data-ask-card="open"`) != 2 {
		t.Fatalf("before: %s", live)
	}
	if w := f.call(t, http.MethodPost, "/attention/asks/"+sid+"/answer", strings.NewReader("option="+url.QueryEscape(tInlineHold)),
		merge(f.operator(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})); w.Code != http.StatusSeeOther {
		t.Fatalf("the queue's answer: %d", w.Code)
	}
	if w := f.call(t, http.MethodPost, "/attention/asks/"+oid+"/cancel", strings.NewReader(""),
		merge(f.operator(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})); w.Code != http.StatusSeeOther {
		t.Fatalf("the queue's dismissal: %d", w.Code)
	}
	live := f.page(t, ui.AskCardsPath+"?id="+sid+"&id="+oid)
	if !strings.Contains(live, `data-ask-card="answered" data-ask-card-id="`+sid+`"`) || !strings.Contains(live, ">"+tInlineHold+"</span>") ||
		!strings.Contains(live, `data-ask-card="cancelled" data-ask-card-id="`+oid+`"`) || !strings.Contains(live, ">cancelled</span>") {
		t.Errorf("the live read after the queue:\n%s", live)
	}
	if log := nodeHTML(f.call(t, http.MethodGet, "/ui/agents/"+f.op.Name+"/chat-log", nil, f.operator())); !strings.Contains(log, `data-ask-card="answered" data-ask-card-id="`+sid+`"`) {
		t.Errorf("the chat's card does not read answered:\n%s", log)
	}
}

// TestAMirroredSessionsAskIsInItsRenderedView: the Rendered view's socket
// draws the ask its window's session raised — through the real store, read as
// the owner — under its attention_ask call and before its next words, whole
// and answerable; an ask ANOTHER session raised, named by a result in this
// window's transcript, draws nothing — nor does one raised by the SAME session
// key on ANOTHER host (mirrorAskCards' host check). RED at origin/main: no
// card op.
func TestAMirroredSessionsAskIsInItsRenderedView(t *testing.T) {
	f := newAttnFixture(t)
	mine := f.mirrorAsk(t, tInlineQuestion)
	theirs := f.askAs(t, attention.Asker{MirrorHost: "ws", MirrorSession: "7a1b2c3d-0000-4000-8000-00000000beef", Label: "other"}, "Somebody else's question?")
	elsewhere := f.askAs(t, attention.Asker{MirrorHost: "elsewhere", MirrorSession: focusSID, Label: "main:1 @ elsewhere"}, "Another host's question?")
	call := func(id, n string) []cctranscript.Event {
		return []cctranscript.Event{
			{Kind: cctranscript.KindToolCall, ToolID: "toolu_" + n, Tool: "mcp__muster__attention_ask", Input: `{"question":"q"}`},
			{Kind: cctranscript.KindToolResult, ToolID: "toolu_" + n, OK: true, Output: `{"id":` + id + `,"status":"pending"}`},
		}
	}
	events := []cctranscript.Event{{Kind: cctranscript.KindText, Text: "Before I change the retry, one question."}}
	events = append(events, call(strconv.FormatInt(mine.ID, 10), "a")...)
	events = append(events, cctranscript.Event{Kind: cctranscript.KindText, Text: "I have asked; carrying on with the docs meanwhile."})
	events = append(events, call(strconv.FormatInt(theirs.ID, 10), "b")...)
	events = append(events, call(strconv.FormatInt(elsewhere.ID, 10), "c")...)
	f.mirror.v2.mu.Lock()
	f.mirror.v2.batches = []mirror.Msg{{Type: mirror.TypeEvents, Reset: true, Gen: "g", Offset: 10, Events: events}}
	f.mirror.v2.mu.Unlock()
	ts := httptest.NewServer(f.h)
	t.Cleanup(ts.Close)
	c, _, err := dialTerm(t, f.srv, ts, ui.MirrorViewWSPath("ws", "main")+"&window="+url.QueryEscape("@1"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20) // the batch holds every row and its whole card
	b := readBatch(t, c)
	var seq []string
	for _, raw := range b["ops"].([]any) {
		op := raw.(map[string]any)
		h, _ := op["html"].(string)
		id, _ := op["id"].(string)
		switch {
		case strings.Contains(h, "Before I change the retry"):
			seq = append(seq, "before")
		case id == "ask-card-"+strconv.FormatInt(mine.ID, 10):
			if !strings.Contains(h, `data-ask-card="open"`) || !strings.Contains(h, `name="answer"`) || !strings.Contains(h, `action="/attention/asks/`+strconv.FormatInt(mine.ID, 10)+`/answer"`) {
				t.Errorf("the card op is not whole and answerable: %s", h)
			}
			seq = append(seq, "card")
		case strings.Contains(h, "carrying on with the docs"):
			seq = append(seq, "after")
		}
		if strings.Contains(h, "Another host") || id == "ask-card-"+strconv.FormatInt(elsewhere.ID, 10) {
			t.Errorf("the same session key's ask on another host is drawn: %v", op)
		}
		if strings.Contains(h, "Somebody else") || id == "ask-card-"+strconv.FormatInt(theirs.ID, 10) {
			t.Errorf("another session's ask is drawn: %v", op)
		}
	}
	if strings.Join(seq, ",") != "before,card,after" {
		t.Errorf("ops %v, want before,card,after", seq)
	}
}
