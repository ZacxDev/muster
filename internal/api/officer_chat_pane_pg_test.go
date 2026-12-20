package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/sse"
	"github.com/ZacxDev/muster/internal/ui"
)

// AN OFFICER'S CHAT TAB IS THE AGENT CHAT IN OFFICER MODE, through the real
// server and store (the browser half: e2e/tests/officer-chat-pane.spec.ts).
//
// ⚠ THIS FILE NAMES ONLY WHAT origin/main ALREADY HAS (its routes, helpers
// and literal markup), so it compiles there and each regression test is
// shown RED against the code before the change, not merely absent.

// toolLaneChat is laneChat whose turns also tell their whole event stream
// (agentgateway.Gateway.ChatEvents): two tools the runtime ran, then the
// reply's text.
type toolLaneChat struct{ *laneChat }

func (g toolLaneChat) ChatEvents(ctx context.Context, a agents.Agent, sessionKey, message string, emit agents.StreamEmit) (string, error) {
	reply, err := g.laneChat.Chat(ctx, a, sessionKey, message, nil)
	if err != nil || emit == nil {
		return reply, err
	}
	emit(agents.StreamEvent{Kind: "tool_call", ToolID: "call-a", ToolName: "Bash", ToolArgs: `{"command":"ls drafts"}`, Native: true})
	emit(agents.StreamEvent{Kind: "tool_result", ToolID: "call-a", ToolName: "Bash", ToolOK: true, ToolOutput: "launch.md", Native: true})
	emit(agents.StreamEvent{Kind: "tool_call", ToolID: "call-b", ToolName: "Read", ToolArgs: `{"file_path":"launch.md"}`, Native: true})
	emit(agents.StreamEvent{Kind: "tool_result", ToolID: "call-b", ToolName: "Read", ToolOK: true, ToolOutput: "# Launch", Native: true})
	emit(agents.StreamEvent{Kind: "text", Text: reply})
	return reply, nil
}

// TestAnOfficerChatsToolCallsAreStoredAndDrawnAsChips: a turn whose officer
// ran two tools is stored as an agent chat stores one — the person's message,
// a row per tool call and result, the reply — and the Chat tab's log draws the
// calls as the agent page does: chips, folded into one "2 tool calls" group,
// then the reply. The chief's reader of the chat (operatorChatMessages) still
// reads only the words. A re-read sending the version it holds is answered
// 204, as an agent's log is.
//
// RED at origin/main 2f1346c58: the lane turned through Gateway.Chat with no
// callback, so no tool row was stored and the log drew the reply alone; and a
// re-read was always answered in full (no version).
func TestAnOfficerChatsToolCallsAreStoredAndDrawnAsChips(t *testing.T) {
	const reply = "Two drafts wait on you."
	gw := toolLaneChat{&laneChat{reply: func() (string, error) { return reply, nil }}}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	if rec := w.post(tChatPath, url.Values{"text": {"What waits on me?"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("send: %d", rec.Code)
	}
	w.srv.WaitForOfficerChats()
	log := w.chatLog()
	for _, want := range []string{`data-tool-group-count="2"`, `data-tool-row`, ">Bash<", ">Read<", reply} {
		if !strings.Contains(log, want) {
			t.Errorf("the chat log lacks %q:\n%.4000s", want, log)
		}
	}
	if strings.Count(log, `data-bubble="assistant"`) != 1 {
		t.Errorf("the reply is not drawn once:\n%.4000s", log)
	}
	if i, j := strings.Index(log, `data-tool-group-count="2"`), strings.Index(log, reply); i < 0 || j < i {
		t.Errorf("the tool calls (%d) are not drawn before the reply (%d)", i, j)
	}
	o, _, ok := w.srv.operatorChatOfficer(1, builtinOfficerID)
	if !ok {
		t.Fatal("the officer does not chat")
	}
	msgs := w.srv.operatorChatMessages(asUser(1), o, officers.OperatorChatID(1, 1, builtinOfficerID), operatorChatShown)
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Text != reply {
		t.Errorf("the chief's reader reads %+v; want the message and the reply only", msgs)
	}
	// The conditional re-read.
	first := w.do("GET", tChatLogPath, "", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("HX-Request", "true")
	})
	ver := first.Header().Get(ui.ChatLogVersionHeader)
	if ver == "" {
		t.Fatal("the chat log carries no version")
	}
	again := w.do("GET", tChatLogPath, "", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("HX-Request", "true")
		r.Header.Set(ui.ChatLogVersionHeader, ver)
	})
	if again.Code != http.StatusNoContent || again.Body.Len() != 0 {
		t.Errorf("an unchanged re-read is answered %d with %d bytes; want 204, empty", again.Code, again.Body.Len())
	}
}

// TestTheOfficerChatSaysWorkingFromTheServerAndTellsOnlyThePerson: while a
// turn runs, a FRESH read of the page (a reload) draws the agent chat's
// working row showing — from the server's count of the chat's turns, not the
// browser that sent it — and once it ends, hidden. Every chat.turn event of it
// names the chat (its own event id) and goes to the person: none names the
// officer's instance, which countSessionTurn's broadcast would (to the
// instance's owner — for a team officer, every member).
//
// RED at origin/main 2f1346c58 for the row: the log drew "Answering…" beside a
// working row always drawn hidden. The event check is an INVARIANT GUARD (the
// base sent only the chat's own events too).
func TestTheOfficerChatSaysWorkingFromTheServerAndTellsOnlyThePerson(t *testing.T) {
	release, entered := make(chan struct{}), make(chan struct{}, 1)
	gw := &laneChat{reply: func() (string, error) {
		entered <- struct{}{}
		<-release
		return "Nothing waits on you.", nil
	}}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	bus := sse.New(512)
	w.srv.bus = bus
	_, events := bus.Subscribe(1)
	released := false
	t.Cleanup(func() {
		if !released {
			close(release)
			w.srv.WaitForOfficerChats()
		}
	})
	if rec := w.post(tChatPath, url.Values{"text": {"Anything for me?"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("send: %d", rec.Code)
	}
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the turn never reached the lane")
	}
	const showing, hidden = `<div id="chat-working" data-turn-in-flight="" class="flex `, `<div id="chat-working" class="hidden `
	if tab := chatSection(w.officerPage()); !strings.Contains(tab, showing) {
		t.Errorf("a fresh read mid-turn does not draw the working row showing:\n%.4000s", tab)
	}
	close(release)
	released = true
	w.srv.WaitForOfficerChats()
	if tab := chatSection(w.officerPage()); !strings.Contains(tab, hidden) || strings.Contains(tab, showing) {
		t.Errorf("after the turn the working row is not hidden:\n%.4000s", tab)
	}
	want, _ := json.Marshal(map[string]any{"id": "officer-chat/1/" + builtinOfficerID})
	turns := 0
	for drained := false; !drained; {
		select {
		case ev := <-events:
			if ev.Name != EventChatTurn {
				continue
			}
			turns++
			if ev.Data != string(want) {
				t.Errorf("a chat.turn event of the officer's chat names %s; want only %s", ev.Data, want)
			}
		default:
			drained = true
		}
	}
	// CONTROL: the subscription heard the chat's own start and end.
	if turns < 2 {
		t.Errorf("CONTROL: %d chat.turn events heard; want the start and the end", turns)
	}
}

// TestTheOfficerChatsQuestionsAreTheirOwnSlot: the officer's asks are drawn
// in their own slot ABOVE the conversation, re-read on their own route
// (GET /officers/{id}/chat-questions) — on an ask raised or answered, and on a
// timer only while a row shows the officer working after an answer — and the
// log's re-read no longer carries them.
//
// RED at origin/main 2f1346c58: no such route (404), and the questions were
// part of the log's partial.
func TestTheOfficerChatsQuestionsAreTheirOwnSlot(t *testing.T) {
	w := newOutboundWorld(t, true)
	_, a := w.askOnItem("plan-chat-slot-1", tAskQuestion, tAskPostToday, tAskKeepHeld)
	rec := w.do("GET", tChatQuestionsPath, "", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("HX-Request", "true")
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("the questions slot's route: %d", rec.Code)
	}
	card := `data-chat-ask="` + jsonInt(a.ID) + `"`
	if !strings.Contains(rec.Body.String(), card) {
		t.Errorf("the questions slot lacks the ask:\n%.3000s", rec.Body.String())
	}
	if log := w.chatLog(); strings.Contains(log, "data-chat-questions") {
		t.Errorf("the log's re-read still carries the questions:\n%.3000s", log)
	}
	slot := openTag(chatSection(w.officerPage()), "officer-chat-questions")
	for _, want := range []string{
		`hx-get="` + tChatQuestionsPath + `"`,
		`sse:attention_queue.changed[`, `every 3s [`, `!!this.querySelector(&#39;[data-chat-working]&#39;)]`,
	} {
		if !strings.Contains(slot, want) {
			t.Errorf("the questions slot lacks %q:\n%s", want, slot)
		}
	}
}

// TestTheChatTabShowsAnUnseenReplyAndShowingItReadsIt: the officer chat has
// its own unread mark. A reply of the officer's the person has not seen draws
// a dot after the page's Chat tab label (never a bell entry: the
// notifications count no officer chat lane — the store's test,
// TestAnOfficerChatLaneIsNeverAnAgentsLatest); POST /officers/{id}/chat/read —
// what the pane's script sends while the tab is on screen, naming the newest
// stored message it drew — takes it away, but only as far as that message.
// Another person's view of the same officer has no dot: the mark is read off
// the viewer's own chat only.
//
// RED at 792c9b045: no dot at all (and no read route: 404). RED at
// bc39fc425: the mark read everything up to now, the reply after the drawn
// message included.
func TestTheChatTabShowsAnUnseenReplyAndShowingItReadsIt(t *testing.T) {
	gw := &laneChat{reply: func() (string, error) { return "Three drafts are ready.", nil }}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	const dot = `data-officer-chat-unread=""`
	if page := w.officerPage(); strings.Contains(page, dot) {
		t.Fatal("a chat with nothing in it draws the unread dot")
	}
	if rec := w.post(tChatPath, url.Values{"text": {"What is ready?"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("send: %d", rec.Code)
	}
	w.srv.WaitForOfficerChats()
	page := w.officerPage()
	tab := page[strings.LastIndex(page[:strings.Index(page, ">Chat<")], "<"):]
	if i := strings.Index(tab, "</button>"); i < 0 || !strings.Contains(tab[:i], dot) {
		t.Fatalf("the Chat tab draws no dot for the unseen reply:\n%.600s", tab)
	}
	// Another person's view of the officer: no chat of theirs, no dot.
	v, found, err := w.srv.officerView(asUser(1), 1, builtinOfficerID)
	if err != nil || !found {
		t.Fatalf("the officer: %v %v", found, err)
	}
	sc := officerScope{Owner: 1, Manage: true}
	if !w.srv.officerChatUnread(asUser(1), sc, v) {
		t.Fatal("CONTROL: the person's own chat does not read unread")
	}
	if w.srv.officerChatUnread(asUser(2), sc, v) {
		t.Error("another person reads the person's chat as unread")
	}
	// The mark goes only as far as what the page drew (through: the newest
	// stored message on screen). Drawn up to the person's own message, the
	// reply stored after it stays unread.
	var asked, replied int64
	key := officers.ChatSessionKey(officers.OperatorChatID(1, 1, builtinOfficerID))
	if err := w.f.pool.QueryRow(authz.System(context.Background()), `SELECT
		(SELECT m.id FROM chat_messages m JOIN chat_sessions s ON s.id = m.session_id WHERE s.session_key = $1 AND m.role = 'user' ORDER BY m.id DESC LIMIT 1),
		(SELECT m.id FROM chat_messages m JOIN chat_sessions s ON s.id = m.session_id WHERE s.session_key = $1 AND m.role = 'assistant' ORDER BY m.id DESC LIMIT 1)`, key).Scan(&asked, &replied); err != nil {
		t.Fatal(err)
	}
	if rec := w.post(tChatPath+"/read", url.Values{"through": {strconv.FormatInt(asked, 10)}}); rec.Code != http.StatusNoContent {
		t.Fatalf("the read mark: %d %.300s", rec.Code, rec.Body.String())
	}
	if page := w.officerPage(); !strings.Contains(page, dot) {
		t.Error("read up to the person's own message, the reply stored after it no longer reads unread")
	}
	if rec := w.post(tChatPath+"/read", url.Values{"through": {strconv.FormatInt(replied, 10)}}); rec.Code != http.StatusNoContent {
		t.Fatalf("the read mark: %d %.300s", rec.Code, rec.Body.String())
	}
	if page := w.officerPage(); strings.Contains(page, dot) {
		t.Error("the Chat tab still draws the dot after the chat was read up to the reply")
	}
}

// jsonInt is n in decimal.
func jsonInt(n int64) string { b, _ := json.Marshal(n); return string(b) }

// TestAnHQChatLaneStoresOnlyItsReply: an HQ chat's lane turn whose officer
// ran tools stores the member's turn and the reply's text only — as before
// the person's chat began storing tool rows: nothing reads an HQ lane's tool
// rows. (The person's chat stores them:
// TestAnOfficerChatsToolCallsAreStoredAndDrawnAsChips.)
//
// RED at b0cda763d (the first push of this branch): every lane stored them.
func TestAnHQChatLaneStoresOnlyItsReply(t *testing.T) {
	c := newChatPGWith(t, chatPGOpts{tools: true})
	c.hq.AddChat(offB, "c-77", "triage")
	c.hq.MemberSays("c-77", "member1", "Member One", "Is the API healthy?")
	c.pass(t)
	if n := len(c.chat.sent()); n != 1 {
		t.Fatalf("%d gateway turns, want 1", n)
	}
	sess, err := c.pg.SessionByKeyAnyAgent(c.ctx, "officer-chat:c-77")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := c.pg.ListChatMessages(c.ctx, sess.ID)
	if err != nil || len(stored) != 2 || stored[0].Role != "user" || stored[1].Kind != "text" || stored[1].Content != "lane reply" {
		t.Fatalf("the HQ lane's session holds %+v (%v); want the turn and the reply's text only", stored, err)
	}
}

// TestTheQuestionsSlotIsEmptyWhenThereIsNoChat: for an officer that cannot
// chat here now (one that runs in a window on one of your machines), the
// questions slot's route draws nothing — never the questions of a chat that
// is not there, nor the reason a second time: the log says it, once.
//
// RED at b0cda763d: it drew the questions regardless (an ask on its item).
func TestTheQuestionsSlotIsEmptyWhenThereIsNoChat(t *testing.T) {
	w := newOutboundWorldWith(t, true, outboundFixture{onHost: true})
	_, a := w.askOnItem("plan-chat-host-1", tAskQuestion, tAskPostToday, tAskKeepHeld)
	// CONTROL: the ask is one the slot would draw (the officer's page draws
	// it in Needs you, so it is there to be drawn).
	if !strings.Contains(w.officerPage(), tAskQuestion) {
		t.Fatalf("CONTROL: the officer's ask %d is not on its page", a.ID)
	}
	get := func(path string) string {
		rec := w.do("GET", path, "", func(r *http.Request) {
			r.Header.Set("Cookie", sessionCookieFor(w.srv))
			r.Header.Set("HX-Request", "true")
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	const why = "It runs in a window on one of your machines: chat with it in that window."
	log, questions := get(tChatLogPath), get(tChatQuestionsPath)
	// CONTROL: the log says why (the rule the slot must share).
	if !strings.Contains(log, "data-chat-unavailable") || !strings.Contains(log, why) {
		t.Fatalf("CONTROL: the log does not say why there is no chat:\n%.1000s", log)
	}
	if questions != "" {
		t.Errorf("the questions slot answers %q; want nothing (the log says why)", questions)
	}
}
