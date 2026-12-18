package api

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE CHIEF'S OPEN ASKS ARE PINNED IN EVERY ONE OF ITS CHATS
// (chiefPinnedAsks), over a real Postgres. An operator report: the chief page
// opened on the side chat viewed last, which pinned only its own unplaced
// asks, so none of the chief's open asks (raised in the primary) was in
// sight. The operator's decision: every chief chat pins all of the chief's
// open asks that no call in THAT chat draws, whichever chat raised them.
//
// Every fixture string is invented and pairwise distinct.

// pinChats is a chief with a primary and two side chats, each having raised
// one ask under a call of its own.
type pinChats struct {
	*askChatFixture
	sideA, sideB     agents.ChatSession
	inPrimary, inB   attention.Ask
	theirs, workers  attention.Ask
	toChief, settled attention.Ask
}

func newPinChats(t *testing.T) *pinChats {
	t.Helper()
	p := &pinChats{askChatFixture: newAskChatFixture(t)}
	f := p.askChatFixture
	var err error
	if p.sideA, err = f.st.CreateSession(f.asOwner, f.chief.ID, f.chief.Name); err != nil {
		t.Fatal(err)
	}
	if p.sideB, err = f.st.CreateSession(f.asOwner, f.chief.ID, f.chief.Name); err != nil {
		t.Fatal(err)
	}
	if p.sideA.IsDefault || p.sideB.IsDefault || p.sideA.SessionKey == f.primary.SessionKey || p.sideB.SessionKey == p.sideA.SessionKey {
		t.Fatalf("control: the side chats are not distinct non-primary chats (%+v %+v)", p.sideA, p.sideB)
	}
	// raise is the chief asking q in chat sess, under a call there (marker).
	raise := func(sess agents.ChatSession, marker, toolID, q string, opts ...string) attention.Ask {
		a, err := f.srv.raiseCard(f.in(sess), f.chief, q, opts, true, "", 0, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if a.AskedSession != sess.SessionKey {
			t.Fatalf("control: ask %d was asked in %q, want %q", a.ID, a.AskedSession, sess.SessionKey)
		}
		f.seedCall(t, sess, marker, toolID, "mcp__muster__call_invite", `{}`,
			ccJSON(t, map[string]any{"status": callInviteAwaitingApproval, "ask_id": a.ID}))
		return a
	}
	p.inPrimary = raise(f.primary, "Primary marker: the lighthouse.", "call_pin_primary", "Repaint the lighthouse lamp room?", "Repaint", "Leave the paint")
	p.inB = raise(p.sideB, "Side B marker: the granary.", "call_pin_side_b", "Restock the granary loft?", "Restock", "Skip the loft")

	// Never pinned anywhere: another owner's ask, the owner's own ask of
	// another agent (the worker's), a question put TO the chief, and one of
	// the chief's already answered.
	other := f.newMember(t)
	// (The schema refuses another owner's ask in this chief's name, so theirs
	// is muster's own, as the slots card is.)
	if p.theirs, err = f.srv.ext.Attention.Create(f.as(other), attention.New{Asker: attention.Asker{System: true, Label: "muster"},
		Question: "Another owner's question about the windmill?", Options: []string{"Windmill yes"}}); err != nil {
		t.Fatal(err)
	}
	if p.workers, err = f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: callerOfAgent(f.worker).asker,
		Question: "The worker's question about the weir?", Options: []string{"Weir yes"}}); err != nil {
		t.Fatal(err)
	}
	if p.toChief, err = f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: callerOfAgent(f.chief).asker,
		Question: "A question to the chief about the quay?", Options: []string{"Quay yes"}, ToChief: true}); err != nil {
		t.Fatal(err)
	}
	if p.settled, err = f.srv.raiseCard(f.in(f.primary), f.chief, "Drain the old millpond?", []string{"Drain", "Keep water"}, false, "", 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.srv.answerAsk(stepup.WithAuthTime(f.asOwner, time.Now()), p.settled.ID, "Drain"); err != nil {
		t.Fatal(err)
	}
	return p
}

// pinnedIDs is the ids of the asks page's pin draws, in order.
func pinnedIDs(page string) []string {
	pin := ccPin(page)
	var ids []string
	for _, part := range strings.Split(pin, `data-ask-card-row="`)[1:] {
		ids = append(ids, part[:strings.Index(part, `"`)])
	}
	return ids
}

func idsOf(asks ...attention.Ask) []string {
	var out []string
	for _, a := range asks {
		out = append(out, strconv.FormatInt(a.ID, 10))
	}
	return out
}

// TestASideChatPinsTheChiefsOpenAsksFromEveryChat: side chat A, which raised
// nothing, pins the ask raised in the primary AND the one raised in side
// chat B, newest first, each with its own question and options, answerable
// through its answer route; nothing else. The primary pins B's but not its
// own (drawn at its call there, once), and B pins the primary's but not its
// own. RED at origin/main: side chat A pinned nothing, the primary did not
// pin B's (a live side chat's), and B did not pin the primary's.
func TestASideChatPinsTheChiefsOpenAsksFromEveryChat(t *testing.T) {
	p := newPinChats(t)
	f := p.askChatFixture

	pageA := f.chat(t, p.sideA, true)
	if got, want := strings.Join(pinnedIDs(pageA), ","), strings.Join(idsOf(p.inB, p.inPrimary), ","); got != want {
		t.Fatalf("side chat A pins %q, want %q (B's, then the primary's)\n%s", got, want, ccPin(pageA))
	}
	// Named "Open asks": its heading, or — folded in a chat with nothing in it
	// yet (ui askPinGroup) — its accessible name, with the line counting them.
	if pin := ccPin(pageA); !strings.Contains(pin, `>Open asks</h2>`) &&
		!(strings.Contains(pin, `aria-label="Open asks"`) && strings.Contains(pin, ">2 open asks<")) {
		t.Errorf("the pin is not named \"Open asks\":\n%s", pin)
	}
	for _, c := range []struct {
		ask     attention.Ask
		title   string
		options string
	}{
		{p.inPrimary, "Repaint the lighthouse lamp room?", "Repaint|Leave the paint"},
		{p.inB, "Restock the granary loft?", "Restock|Skip the loft"},
	} {
		title, options, action := ccParts(ccCard(ccPin(pageA), c.ask.ID))
		if title != c.title || strings.Join(options, "|") != c.options {
			t.Errorf("ask %d pinned in A reads %q %q; want %q %q", c.ask.ID, title, options, c.title, c.options)
		}
		if want := "/asks/asks/" + strconv.FormatInt(c.ask.ID, 10) + "/answer"; action != want {
			t.Errorf("ask %d pinned in A posts to %q, want %q", c.ask.ID, action, want)
		}
	}
	for _, leak := range []string{"windmill", "weir", "quay", "millpond"} {
		if strings.Contains(pageA, leak) {
			t.Errorf("side chat A draws %q (another owner's, another agent's, a question to the chief, or an answered ask)", leak)
		}
	}

	pageP := f.chat(t, f.primary, true)
	if got, want := strings.Join(pinnedIDs(pageP), ","), strings.Join(idsOf(p.inB), ","); got != want {
		t.Errorf("the primary pins %q, want only B's %q\n%s", got, want, ccPin(pageP))
	}
	if n := strings.Count(pageP, `data-ask-card-row="`+strconv.FormatInt(p.inPrimary.ID, 10)+`"`); n != 1 || !ccBetween(pageP, p.inPrimary.ID, "Primary marker", "") {
		t.Errorf("the primary's own ask is drawn %d times (want once, at its call)", n)
	}
	pageB := f.chat(t, p.sideB, true)
	if got, want := strings.Join(pinnedIDs(pageB), ","), strings.Join(idsOf(p.inPrimary), ","); got != want {
		t.Errorf("side chat B pins %q, want only the primary's %q\n%s", got, want, ccPin(pageB))
	}
	if n := strings.Count(pageB, `data-ask-card-row="`+strconv.FormatInt(p.inB.ID, 10)+`"`); n != 1 || !ccBetween(pageB, p.inB.ID, "Side B marker", "") {
		t.Errorf("B's own ask is drawn %d times (want once, at its call)", n)
	}
}

// TestAnAskAnsweredInOneChatLeavesEveryOthersPin: the primary's ask, answered
// from side chat A's pin through the answer route, is recorded once, leaves
// A's pin and B's, and is drawn answered at its call in the primary; a second
// answer from B's stale card is refused and changes nothing. RED at
// origin/main: A drew no card to answer.
func TestAnAskAnsweredInOneChatLeavesEveryOthersPin(t *testing.T) {
	p := newPinChats(t)
	f := p.askChatFixture
	staleB := ccCard(ccPin(f.chat(t, p.sideB, true)), p.inPrimary.ID)
	_, _, staleAction := ccParts(staleB)

	_, _, action := ccParts(ccCard(ccPin(f.chat(t, p.sideA, true)), p.inPrimary.ID))
	if action == "" {
		t.Fatal("side chat A draws no answerable card for the primary's ask")
	}
	if w := f.answerFromCard(t, action, "Leave the paint", true); w.Code/100 != 2 {
		t.Fatalf("the answer from A's pin: %d %s", w.Code, w.Body)
	}
	if a := f.askStatus(t, p.inPrimary.ID); a.Status != attention.Answered || a.Answer != "Leave the paint" || a.AnsweredVia.Via != attention.ViaBrowser {
		t.Fatalf("the primary's ask after A's answer: %+v %q via %q", a.Status, a.Answer, a.AnsweredVia.Via)
	}
	if got, want := strings.Join(pinnedIDs(f.chat(t, p.sideA, true)), ","), strings.Join(idsOf(p.inB), ","); got != want {
		t.Errorf("A pins %q after the answer, want %q", got, want)
	}
	if got := pinnedIDs(f.chat(t, p.sideB, true)); len(got) != 0 {
		t.Errorf("B still pins %v after the answer in A", got)
	}
	if row := ccCard(f.chat(t, f.primary, true), p.inPrimary.ID); !strings.Contains(row, `data-ask-card="answered"`) || strings.Contains(row, "<form") {
		t.Errorf("the primary's card is not drawn answered at its call:\n%s", row)
	}
	// B's card, drawn before the answer: a second answer is refused.
	if staleAction != action {
		t.Fatalf("control: B's card posts to %q, A's to %q", staleAction, action)
	}
	if w := f.answerFromCard(t, staleAction, "Repaint", true); w.Code != http.StatusConflict {
		t.Errorf("a second answer from B's stale card: %d; want 409", w.Code)
	}
	if a := f.askStatus(t, p.inPrimary.ID); a.Answer != "Leave the paint" {
		t.Errorf("a second answer changed the recorded one to %q", a.Answer)
	}
}

// TestAnAskNamedInASideChatsReplyIsDrawnOnceThere: the chief's reply in side
// chat A names the primary's open ask with [[ask:N]]. A draws it once, in
// the reply (one card, one form), and its pin holds only B's ask; the control
// is the same reply in a code fence, which draws no card, so the ask stays
// pinned. RED at f06fee620: the ask was drawn twice (the reply's card and the
// pin's, two forms with one id).
func TestAnAskNamedInASideChatsReplyIsDrawnOnceThere(t *testing.T) {
	p := newPinChats(t)
	f := p.askChatFixture
	say := func(sess agents.ChatSession, text string) {
		m := agents.ChatMessage{AgentID: f.chief.ID, SessionID: sess.ID, Role: "assistant", Content: text}
		if _, err := f.st.AddChatMessage(f.asOwner, m); err != nil {
			t.Fatal(err)
		}
	}
	id := strconv.FormatInt(p.inPrimary.ID, 10)
	say(p.sideA, "The lighthouse question is still open: "+ui.AskMentionMarker(p.inPrimary.ID))
	page := f.chat(t, p.sideA, true)
	if n := strings.Count(page, `data-ask-card-id="`+id+`"`); n != 1 {
		t.Errorf("side chat A draws the named ask %d times; want once", n)
	}
	if n := strings.Count(page, `id="akf-`+id+`"`); n != 1 {
		t.Errorf("side chat A has %d answer forms for the named ask; want one", n)
	}
	if got, want := strings.Join(pinnedIDs(page), ","), strings.Join(idsOf(p.inB), ","); got != want {
		t.Errorf("side chat A pins %q, want only B's %q\n%s", got, want, ccPin(page))
	}
	// Control: a marker in a code fence draws no card, so the ask stays pinned.
	say(p.sideB, "```\n"+ui.AskMentionMarker(p.inPrimary.ID)+"\n```")
	pageB := f.chat(t, p.sideB, true)
	if got, want := strings.Join(pinnedIDs(pageB), ","), strings.Join(idsOf(p.inPrimary), ","); got != want {
		t.Errorf("side chat B (a fenced marker) pins %q, want the primary's %q", got, want)
	}
}

// unscopedAsks is mentionAsks whose Open answers every row, whatever its
// owner or state.
type unscopedAsks struct{ mentionAsks }

func (u unscopedAsks) Open(context.Context) ([]attention.Ask, error) {
	var out []attention.Ask
	for _, a := range u.rows {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// TestThePinRuleTable is chiefPinnedAsks's rule over a fixed set of open
// asks (no database): only the chief's own open questions (and the slots
// card muster raised for it) that THIS chat does not draw, whatever chat
// they were asked in, newest first.
func TestThePinRuleTable(t *testing.T) {
	const chief, owner = int64(71), int64(1)
	now := time.Now()
	ask := func(id int64, q string, f func(*attention.Ask)) attention.Ask {
		a := attention.Ask{ID: id, Kind: attention.KindAsk, Owner: owner, Asker: attention.Asker{AgentID: chief, Label: "chief"},
			Question: q, Options: []string{"Yes " + q}, Status: attention.Open, CreatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour)}
		if f != nil {
			f(&a)
		}
		return a
	}
	rows := map[int64]attention.Ask{}
	for _, a := range []attention.Ask{
		ask(601, "Asked in the primary?", func(a *attention.Ask) { a.AskedSession = "chat-primary" }),
		ask(602, "Asked in another side chat?", func(a *attention.Ask) { a.AskedSession = "chat-side-b" }),
		ask(603, "Asked in this chat, drawn here?", func(a *attention.Ask) { a.AskedSession = "chat-side-a" }),
		ask(604, "Asked in no chat?", nil),
		ask(605, "Another agent's?", func(a *attention.Ask) { a.Asker.AgentID = chief + 1 }),
		ask(606, "To the chief?", func(a *attention.Ask) { a.ToChief = true }),
		ask(607, "A notice?", func(a *attention.Ask) { a.Kind = attention.KindNotice }),
		ask(608, "Answered?", func(a *attention.Ask) { a.Status = attention.Answered }),
		ask(609, "Another owner's?", func(a *attention.Ask) { a.Owner = owner + 1 }),
	} {
		rows[a.ID] = a
	}
	s, _ := mentionServer(t)
	ext := s.ext
	// Open answers EVERY row, any owner and any state (row-level security
	// rolled back, the worst case), so another owner's ask (609) is refused by
	// the server's own owner check (askCardOf), not by the fake.
	ext.Attention = unscopedAsks{mentionAsks{rows: rows}}
	s.UseExtensions(ext)
	var got []string
	for _, c := range s.chiefPinnedAsks(cardsAs(owner), chief, map[int64]bool{603: true}, "") {
		got = append(got, strconv.FormatInt(c.ID, 10))
	}
	if strings.Join(got, ",") != "604,602,601" {
		t.Fatalf("pinned %v; want [604 602 601]", got)
	}
	if ui.AskPinHeading != "Open asks" {
		t.Errorf("the pin's heading is %q", ui.AskPinHeading)
	}
}
