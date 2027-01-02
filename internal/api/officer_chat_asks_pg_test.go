package api

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// AN OFFICER'S ASKS, AND WHAT IT DID AFTER THE ANSWER, IN THE CHAT WITH IT
// (officer_chat_asks.go), through the real server, the real built-in and
// attention stores and a real officer instance (outboundWorld): the ask is
// raised by the instance's own officer_ask_person, answered through the
// Attention view's own route, and the chat is read as the owner's browser
// reads it (GET /officers/{id}/chat-log).
//
// ⚠ THIS FILE NAMES ONLY WHAT origin/main ALREADY HAS (its routes, helpers
// and literal markup), so it compiles there and each test is shown RED
// against the code before the change, not merely absent.

// The literal routes and words the tests read (pinned here, never derived
// from the code under test).
const (
	tChatLogPath = "/officers/" + builtinOfficerID + "/chat-log"
	// tChatQuestionsPath is the questions slot's own re-read.
	tChatQuestionsPath = "/officers/" + builtinOfficerID + "/chat-questions"
	tChatReturn        = "/officers/" + builtinOfficerID + "?tab=chat"
	tAskQuestion       = "Post the launch thread today, or keep it held?"
	tAskPostToday      = "Post it today"
	tAskKeepHeld       = "Keep it held"
	tDoneSummary       = "Posted the launch thread at noon."
)

// chatLog is the Chat tab's log as user 1's browser re-reads it.
func (w *outboundWorld) chatLog() string {
	w.t.Helper()
	rec := w.do("GET", tChatLogPath, "", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("HX-Request", "true")
	})
	if rec.Code != http.StatusOK {
		w.t.Fatalf("the chat log: %d %.600s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// chatQuestions is the Chat tab's questions slot, as its own re-read reads it
// (GET /officers/{id}/chat-questions).
func (w *outboundWorld) chatQuestions() string {
	w.t.Helper()
	rec := w.do("GET", tChatQuestionsPath, "", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("HX-Request", "true")
	})
	if rec.Code != http.StatusOK {
		w.t.Fatalf("the chat questions: %d %.600s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// askOnItem enqueues an item of subject, has the instance claim it and ask
// the owner question with options: the item and the ask.
func (w *outboundWorld) askOnItem(subject, question string, options ...string) (int64, attention.Ask) {
	w.t.Helper()
	item, _, err := w.store.Enqueue(w.ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "plugin.plan", SubjectKey: subject}, time.Now())
	if err != nil {
		w.t.Fatal(err)
	}
	si := strconv.FormatInt(item, 10)
	if out := w.call(officers.ToolClaim, `{"item_id":"`+si+`"}`); isToolErr(out) {
		w.t.Fatalf("claim: %s", out)
	}
	opts := ""
	if len(options) > 0 {
		opts = `,"options":["` + strings.Join(options, `","`) + `"]`
	}
	if out := w.call(officers.ToolAskPerson, `{"item_id":"`+si+`","to":"owner","question":"`+question+`"`+opts+`}`); isToolErr(out) {
		w.t.Fatalf("ask: %s", out)
	}
	for _, a := range officerAsks(w.t, w.srv) {
		if a.Question == question {
			return item, a
		}
	}
	w.t.Fatalf("no open ask %q", question)
	return 0, attention.Ask{}
}

// chatCardOf is ask id's card in the log, "" for none.
func chatCardOf(log string, id int64) string {
	i := strings.Index(log, `data-chat-ask="`+strconv.FormatInt(id, 10)+`"`)
	if i < 0 {
		return ""
	}
	rest := log[i:]
	if j := strings.Index(rest[1:], `data-chat-ask="`); j > 0 {
		rest = rest[:j+1]
	}
	if j := strings.Index(rest, `data-chat-work="`); j > 0 {
		rest = rest[:j]
	}
	return rest
}

// TestAnOfficersAskIsACardInItsChat: an ask the officer raises on an item is
// a card in its chat — the question, each option as a button of THE Attention
// view's answer route coming back to the Chat tab, and the ask's own page.
// RED at main: the chat draws no ask at all.
func TestAnOfficersAskIsACardInItsChat(t *testing.T) {
	w := newOutboundWorld(t, true)
	_, a := w.askOnItem("plan-chat-1", tAskQuestion, tAskPostToday, tAskKeepHeld)
	id := strconv.FormatInt(a.ID, 10)
	card := chatCardOf(w.chatQuestions(), a.ID)
	for _, want := range []string{`data-chat-ask-state="open"`, tAskQuestion, `action="/asks/asks/` + id + `/answer"`,
		`name="option" value="` + tAskPostToday + `"`, `name="option" value="` + tAskKeepHeld + `"`,
		`name="return" value="` + tChatReturn + `"`, `href="/asks/asks/` + id + `"`} {
		if !strings.Contains(card, want) {
			t.Errorf("the chat's card lacks %q\n%.2000s", want, card)
		}
	}
}

// TestAnAnswerFromTheChatCardIsTheAttentionAnswer: the card's button posts
// to the Attention view's own route, which records the answer and lands back
// on the Chat tab; the card then shows the answer, by whom, and no buttons.
// RED at main: the route refuses the Chat tab as a return (it lands on the
// Asks page), and the chat draws no card.
func TestAnAnswerFromTheChatCardIsTheAttentionAnswer(t *testing.T) {
	w := newOutboundWorld(t, true)
	_, a := w.askOnItem("plan-chat-2", tAskQuestion, tAskPostToday, tAskKeepHeld)
	rec := w.post("/asks/asks/"+strconv.FormatInt(a.ID, 10)+"/answer", url.Values{"option": {tAskPostToday}, "return": {tChatReturn}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != tChatReturn {
		t.Fatalf("answer from the chat's card: %d %q, want 303 to %q", rec.Code, rec.Header().Get("Location"), tChatReturn)
	}
	got, err := w.srv.ext.Attention.Get(w.srv.attentionPrincipal(context.Background(), 1), a.ID)
	if err != nil || got.Status != attention.Answered || got.Answer != tAskPostToday {
		t.Fatalf("the ask after the chat's answer: %+v %v", got, err)
	}
	card := chatCardOf(w.chatQuestions(), a.ID)
	if !strings.Contains(card, `data-chat-ask-state="answered"`) || !strings.Contains(card, ">You answered") || !strings.Contains(card, tAskPostToday) {
		t.Errorf("the answered card does not say who answered what\n%.2000s", card)
	}
	if strings.Contains(card, `name="option"`) || strings.Contains(card, "/answer") {
		t.Errorf("the answered card still offers its buttons\n%.2000s", card)
	}
}

// TestAnAnswerElsewhereUpdatesTheChatCard: an ask answered on the Asks page
// (no return) reads answered in the chat; one dismissed there reads
// withdrawn. RED at main: the chat draws no card.
func TestAnAnswerElsewhereUpdatesTheChatCard(t *testing.T) {
	w := newOutboundWorld(t, true)
	_, answered := w.askOnItem("plan-chat-3", tAskQuestion, tAskPostToday, tAskKeepHeld)
	_, dismissed := w.askOnItem("plan-chat-4", "Which venue first?", "X", "Forum")
	if c := chatCardOf(w.chatQuestions(), answered.ID); !strings.Contains(c, `data-chat-ask-state="open"`) {
		t.Fatalf("before any answer the card is not open\n%.1500s", c)
	}
	if rec := w.post("/asks/asks/"+strconv.FormatInt(answered.ID, 10)+"/answer", url.Values{"option": {tAskKeepHeld}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("answer on the Asks page: %d", rec.Code)
	}
	if rec := w.post("/asks/asks/"+strconv.FormatInt(dismissed.ID, 10)+"/cancel", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("dismiss on the Asks page: %d", rec.Code)
	}
	log := w.chatQuestions()
	if c := chatCardOf(log, answered.ID); !strings.Contains(c, `data-chat-ask-state="answered"`) || !strings.Contains(c, ">You answered") || !strings.Contains(c, tAskKeepHeld) ||
		strings.Contains(c, `name="option"`) {
		t.Errorf("the card answered elsewhere does not read answered, without buttons\n%.1500s", c)
	}
	if c := chatCardOf(log, dismissed.ID); !strings.Contains(c, `data-chat-ask-state="withdrawn"`) || strings.Contains(c, `name="option"`) {
		t.Errorf("the card dismissed elsewhere does not read withdrawn\n%.1500s", c)
	}
}

// TestTheWorkAfterTheAnswerFollowsItsCardAboveTheChat: after the answer the
// item reads as being picked up (live), then being worked (live), then
// finished with the officer's own summary — right after its card, in the
// questions section ABOVE the conversation (newest first, operator
// decision), whose messages keep their own time order under it.
func TestTheWorkAfterTheAnswerFollowsItsCardAboveTheChat(t *testing.T) {
	gw := &laneChat{reply: func() (string, error) { return "Noted.", nil }}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	const before, later = "What is planned for today?", "Thanks, that is all for today."
	send := func(msg string) {
		t.Helper()
		if rec := w.post(tChatPath, url.Values{"message": {msg}}); rec.Code != http.StatusSeeOther {
			t.Fatalf("send %q: %d", msg, rec.Code)
		}
		w.srv.WaitForOfficerChats()
	}
	send(before)
	item, a := w.askOnItem("plan-chat-5", tAskQuestion, tAskPostToday, tAskKeepHeld)
	si := strconv.FormatInt(item, 10)
	if rec := w.post("/asks/asks/"+strconv.FormatInt(a.ID, 10)+"/answer", url.Values{"option": {tAskPostToday}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("answer: %d", rec.Code)
	}
	w.srv.SweepOfficerAttention(context.Background()) // re-opens the item with the answer
	work := func(log string) string {
		i := strings.Index(log, `data-chat-work="`+si+`"`)
		if i < 0 {
			return ""
		}
		return log[i:]
	}
	if wk := work(w.chatQuestions()); !strings.Contains(wk, `data-chat-work-state="picking-up"`) || !strings.Contains(wk[:strings.Index(wk, ">")], "data-chat-working") {
		t.Errorf("after the answer the item does not read as being picked up, live\n%.1500s", wk)
	}
	if out := w.call(officers.ToolClaim, `{"item_id":"`+si+`"}`); isToolErr(out) {
		t.Fatalf("claim after the answer: %s", out)
	}
	if wk := work(w.chatQuestions()); !strings.Contains(wk, `data-chat-work-state="working"`) || !strings.Contains(wk, "Working on it") ||
		!strings.Contains(wk[:strings.Index(wk, ">")], "data-chat-working") {
		t.Errorf("the claimed item does not read as being worked, live\n%.1500s", wk)
	}
	if out := w.call(officers.ToolComplete, `{"item_id":"`+si+`","headline":"Finished the item","outcome":"done","summary":"`+tDoneSummary+`"}`); isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	send(later)
	log := w.chatQuestions()
	wk := work(log)
	if !strings.Contains(wk, `data-chat-work-state="done"`) || !strings.Contains(wk, tDoneSummary) || strings.Contains(wk[:strings.Index(wk, ">")], "data-chat-working") {
		t.Errorf("the finished item does not read done with its summary, settled\n%.1500s", wk)
	}
	// The tab: the questions slot, then the conversation in time order.
	tab := chatSection(w.officerPage())
	order := []string{`id="` + ui.OfficerQuestionsID + `"`, `data-chat-questions`, `data-chat-ask="` + strconv.FormatInt(a.ID, 10) + `"`, `data-chat-work="` + si + `"`, `id="chat-log"`, before, later}
	last := -1
	for _, s := range order {
		i := strings.Index(tab, s)
		if i < 0 || i < last {
			t.Fatalf("the Chat tab is not in its order: %q at %d (after %d); want %q\n%.4000s", s, i, last, order, tab)
		}
		last = i
	}
}

// TestTheNewestQuestionIsFirst: two asks on two items read newest first in
// the Chat tab, through the real stores and the officer's own
// officer_ask_person. RED at main: the trail was drawn oldest first.
func TestTheNewestQuestionIsFirst(t *testing.T) {
	w := newOutboundWorld(t, true)
	_, older := w.askOnItem("plan-chat-order-1", "Which venue first?", "X", "Forum")
	time.Sleep(10 * time.Millisecond) // two distinct asked-at moments
	_, newer := w.askOnItem("plan-chat-order-2", tAskQuestion, tAskPostToday, tAskKeepHeld)
	log := w.chatQuestions()
	iNew := strings.Index(log, `data-chat-ask="`+strconv.FormatInt(newer.ID, 10)+`"`)
	iOld := strings.Index(log, `data-chat-ask="`+strconv.FormatInt(older.ID, 10)+`"`)
	if iNew < 0 || iOld < 0 || iNew > iOld {
		t.Fatalf("the newer ask (at %d) is not drawn before the older one (at %d)\n%.4000s", iNew, iOld, log)
	}
}

// TestAnotherOwnersOfficerAsksNeverAppear: the same officer id under user 2
// has an item with an ask raised to user 2; user 1's own item names that ask
// on its asks[] too. Neither draws in user 1's chat. CONTROL: user 1's own
// ask on the same officer draws, so the absence is the scope, not an empty
// chat. An INVARIANT GUARD for the scope (row-level security already hides
// user 2's rows from user 1); red at main only through its control.
func TestAnotherOwnersOfficerAsksNeverAppear(t *testing.T) {
	w := newOutboundWorld(t, true)
	mine, own := w.askOnItem("plan-chat-6", tAskQuestion, tAskPostToday, tAskKeepHeld)
	const theirs = "A question for the other owner only?"
	other, err := w.srv.ext.Attention.Create(w.srv.attentionPrincipal(context.Background(), w.other), attention.New{
		Asker: attention.Asker{System: true, Label: "officer " + builtinOfficerID}, Question: theirs, Options: []string{"Yes", "No"}})
	if err != nil {
		t.Fatal(err)
	}
	entry := `[{"ask_id":` + strconv.FormatInt(other.ID, 10) + `,"question":"` + theirs + `","options":["Yes","No"],"asked_by":"x","asked_at":"2000-01-01T00:00:00Z","status":"open"}]`
	sys := authz.System(context.Background())
	if err := w.store.PutType(sys, w.other, builtin.Type{Key: "marketing", Name: "Example", Charter: "neutral fixture charter", Policy: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if err := w.store.PutDef(sys, w.other, builtin.Def{Officer: builtinOfficerID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.f.pool.Exec(sys, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, asks) VALUES ($1, $2, 'plugin.plan', 'theirs-1', 'waiting', $3::jsonb)`,
		w.other, builtinOfficerID, entry); err != nil {
		t.Fatal(err)
	}
	if _, err := w.f.pool.Exec(sys, `UPDATE officer_items SET asks = asks || $2::jsonb WHERE id = $1`, mine, entry); err != nil {
		t.Fatal(err)
	}
	log := w.chatQuestions()
	if chatCardOf(log, own.ID) == "" {
		t.Fatalf("CONTROL: user 1's own ask is not in its chat\n%.2000s", log)
	}
	if strings.Contains(log, theirs) || chatCardOf(log, other.ID) != "" {
		t.Errorf("user 2's officer ask is drawn in user 1's chat\n%.2000s", log)
	}
}

// TestTheChatDrawsAskTextAsWritten (audit round 1): a question, an answer
// and the officer's summary with an em dash, a curly apostrophe, an emoji and
// a line break read as written — never spelled out as \u{…} escapes or a
// literal backslash-n. RED at 5816b10, which drew them through
// textscreen.VisibleEscape.
func TestTheChatDrawsAskTextAsWritten(t *testing.T) {
	w := newOutboundWorld(t, true)
	const (
		question = `Post it today \u2014 or hold?\nI\u2019ll draft it \ud83d\ude80`
		option   = `Yes \u2014 today \ud83d\ude80`
		summary  = `Posted it \u2014 at noon.\nThat\u2019s done \ud83d\ude80`
	)
	item, _, err := w.store.Enqueue(w.ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "plugin.plan", SubjectKey: "plan-text-1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	si := strconv.FormatInt(item, 10)
	if out := w.call(officers.ToolClaim, `{"item_id":"`+si+`"}`); isToolErr(out) {
		t.Fatalf("claim: %s", out)
	}
	if out := w.call(officers.ToolAskPerson, `{"item_id":"`+si+`","to":"owner","question":"`+question+`","options":["`+option+`","Hold"]}`); isToolErr(out) {
		t.Fatalf("ask: %s", out)
	}
	asks := officerAsks(t, w.srv)
	if len(asks) != 1 {
		t.Fatalf("asks: %+v", asks)
	}
	a := asks[0]
	if rec := w.post("/asks/asks/"+strconv.FormatInt(a.ID, 10)+"/answer", url.Values{"option": {a.Options[0]}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("answer: %d", rec.Code)
	}
	w.srv.SweepOfficerAttention(context.Background())
	if out := w.call(officers.ToolClaim, `{"item_id":"`+si+`"}`); isToolErr(out) {
		t.Fatalf("claim after the answer: %s", out)
	}
	if out := w.call(officers.ToolComplete, `{"item_id":"`+si+`","headline":"Finished the item","outcome":"done","summary":"`+summary+`"}`); isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	log := w.chatQuestions()
	card := chatCardOf(log, a.ID)
	work := log[strings.Index(log, `data-chat-work="`+si+`"`):]
	for name, part := range map[string]string{"the card": card, "the work line": work} {
		if strings.Contains(part, `\u{`) || strings.Contains(part, `\n`) {
			t.Errorf("%s spells its text out as escapes\n%.2000s", name, part)
		}
	}
	for _, want := range []string{"Post it today \u2014 or hold?", "I\u2019ll draft it \U0001F680", "Yes \u2014 today \U0001F680"} {
		if !strings.Contains(card, want) {
			t.Errorf("the card does not read %q as written\n%.2000s", want, card)
		}
	}
	for _, want := range []string{"Posted it \u2014 at noon.", "That\u2019s done \U0001F680"} {
		if !strings.Contains(work, want) {
			t.Errorf("the work line does not read %q as written\n%.2000s", want, work)
		}
	}
}

// TestALapsedClaimIsNotWorkingOnIt (audit round 1): an item claimed after
// the answer whose lease then ran out (still `claimed`: nothing has taken it
// again) reads as stopped, not "Working on it…", and is not marked for the
// fast re-read; the same item under a live lease is. And the fast re-read
// itself never runs on a hidden tab. RED at 5816b10 (a lapsed claim read
// "Working on it…" and fast-polled; the 3 s trigger had no hidden guard).
func TestALapsedClaimIsNotWorkingOnIt(t *testing.T) {
	w := newOutboundWorld(t, true)
	item, a := w.askOnItem("plan-lapse-1", tAskQuestion, tAskPostToday, tAskKeepHeld)
	si := strconv.FormatInt(item, 10)
	if rec := w.post("/asks/asks/"+strconv.FormatInt(a.ID, 10)+"/answer", url.Values{"option": {tAskPostToday}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("answer: %d", rec.Code)
	}
	w.srv.SweepOfficerAttention(context.Background())
	if out := w.call(officers.ToolClaim, `{"item_id":"`+si+`"}`); isToolErr(out) {
		t.Fatalf("claim after the answer: %s", out)
	}
	head := func() string {
		log := w.chatQuestions()
		i := strings.Index(log, `data-chat-work="`+si+`"`)
		if i < 0 {
			t.Fatalf("no work line for the item\n%.2000s", log)
		}
		return log[i : i+strings.Index(log[i:], "</div></div>")]
	}
	// CONTROL: under its live lease it is being worked, fast re-read.
	if h := head(); !strings.Contains(h, `data-chat-work-state="working"`) || !strings.Contains(h, "data-chat-working") {
		t.Fatalf("CONTROL: the live claim does not read as worked, live\n%s", h)
	}
	if _, err := w.f.pool.Exec(authz.System(context.Background()), `UPDATE officer_items SET lease_expires_at = now() - interval '1 minute' WHERE id = $1 AND status = 'claimed'`, item); err != nil {
		t.Fatal(err)
	}
	h := head()
	if strings.Contains(h, "Working on it") || strings.Contains(h, "data-chat-working") || !strings.Contains(h, `data-chat-work-state="stalled"`) {
		t.Errorf("a lapsed claim reads as being worked, or fast re-reads\n%s", h)
	}
	page := html.UnescapeString(chatSection(w.officerPage()))
	if !strings.Contains(page, "every 3s [document.visibilityState==='visible' && !this.closest('[hidden]')") {
		t.Errorf("the 3 s re-read runs on a hidden tab\n%.1500s", page)
	}
}
