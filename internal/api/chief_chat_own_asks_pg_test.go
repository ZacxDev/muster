package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// A CHIEF CHAT DRAWS THE ASKS RAISED IN IT, AND NO OTHERS (chief_chat_asks.go;
// owner decision, docs/decisions.md), over a real Postgres. An owner's report:
// the first message of a brand-new chat brought a stack of cards about
// unrelated work into it, because every chief chat pinned every open ask of
// the chief's. The other half of the rule is that each of those asks is
// reachable without the chat: in the Asks queue, its count and its
// notification.
//
// Every fixture string is invented and pairwise distinct.

// ownAskChats is a chief with a primary and two side chats: the primary and
// side B each raised one ask under a call of its own, side A raised nothing.
// The other asks were raised in no chat that is still on the page.
type ownAskChats struct {
	*askChatFixture
	sideA, sideB   agents.ChatSession
	inPrimary, inB attention.Ask
	inOld          attention.Ask // an earlier primary's, replaced since
	noChat         attention.Ask // the chief's, asked outside any chat
	slots, muster  attention.Ask // the slots card raised by no chat's call; muster's own
	phone          *v2Pusher
}

func newOwnAskChats(t *testing.T) *ownAskChats {
	t.Helper()
	p := &ownAskChats{askChatFixture: newAskChatFixture(t)}
	f := p.askChatFixture
	p.phone = f.withPush(t)
	old := f.primary
	raise := func(sess agents.ChatSession, q string, opts ...string) attention.Ask {
		a, err := f.srv.raiseCard(f.in(sess), f.chief, q, opts, false, "", 0, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if a.AskedSession != sess.SessionKey {
			t.Fatalf("control: ask %d was asked in %q, want %q", a.ID, a.AskedSession, sess.SessionKey)
		}
		return a
	}
	atCall := func(sess agents.ChatSession, marker, toolID string, a attention.Ask) {
		f.seedCall(t, sess, marker, toolID, "mcp__muster__call_invite", `{}`,
			ccJSON(t, map[string]any{"status": callInviteAwaitingApproval, "ask_id": a.ID}))
	}
	p.inOld = raise(old, "Reglaze the old boathouse?", "Reglaze", "Leave the panes")
	cs, ok := f.srv.chiefChatStore()
	if !ok {
		t.Fatal("control: no chief chat store")
	}
	if _, _, err := cs.FreshPrimary(f.asOwner, f.chief.ID, old.ID, f.chief.Name, agents.SessionRuntimeLegacy, ""); err != nil {
		t.Fatal(err)
	}
	var err error
	if f.primary, err = f.st.DefaultSession(f.asOwner, f.chief.ID, f.chief.Name); err != nil || f.primary.ID == old.ID {
		t.Fatalf("control: no fresh primary (%+v, %v)", f.primary, err)
	}
	if p.sideA, err = f.st.CreateSession(f.asOwner, f.chief.ID, f.chief.Name); err != nil {
		t.Fatal(err)
	}
	if p.sideB, err = f.st.CreateSession(f.asOwner, f.chief.ID, f.chief.Name); err != nil {
		t.Fatal(err)
	}
	p.inPrimary = raise(f.primary, "Repaint the lighthouse lamp room?", "Repaint", "Leave the paint")
	atCall(f.primary, "Primary marker: the lighthouse.", "call_own_primary", p.inPrimary)
	p.inB = raise(p.sideB, "Restock the granary loft?", "Restock", "Skip the loft")
	atCall(p.sideB, "Side B marker: the granary.", "call_own_side_b", p.inB)

	// The chief's own, by its real tool, outside any chat's turn.
	n := f.task(t, "Weathervane sticks")
	raw := f.callRaw(f.chief, taskRouteAttentionTool, f.withTarget(taskRouteAttentionTool, map[string]any{"task_id": n.ID, "note": "which roof?"}))
	m := regexp.MustCompile(`"id":([0-9]+)`).FindStringSubmatch(raw)
	if m == nil {
		t.Fatalf("task_route_attention: %s", raw)
	}
	id, _ := strconv.ParseInt(m[1], 10, 64)
	if p.noChat = f.askStatus2(t, id); p.noChat.AskedSession != "" || p.noChat.Asker.AgentID != f.chief.ID {
		t.Fatalf("control: the task's card is not the chief's of no chat: %+v", p.noChat)
	}
	if p.slots, _, err = f.srv.raiseChiefSlotsCard(f.asOwner, plugins.ChiefBudget{Live: 1, LiveCap: 1}); err != nil {
		t.Fatal(err)
	}
	// muster's own question to the owner (a message nothing could be matched to).
	if p.muster, err = f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: attention.Asker{System: true, Label: "muster"},
		Question: "Which wharf is this delivery for?", Options: []string{"North wharf", "South wharf"}}); err != nil {
		t.Fatal(err)
	}
	f.srv.askFiled(p.muster)
	return p
}

// askStatus2 is ask id as stored.
func (f *askChatFixture) askStatus2(t *testing.T, id int64) attention.Ask {
	t.Helper()
	a, err := f.srv.ext.Attention.Get(f.asOwner, id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// elsewhere is every open ask raised in none of the chats still on the page.
func (p *ownAskChats) elsewhere() []attention.Ask {
	return []attention.Ask{p.inOld, p.noChat, p.slots, p.muster}
}

// askRows is the ids of the ask cards page draws, in order.
func askRows(page string) string {
	var ids []string
	for _, part := range strings.Split(page, `data-ask-card-row="`)[1:] {
		ids = append(ids, part[:strings.Index(part, `"`)])
	}
	return strings.Join(ids, ",")
}

// slotRead is the chief's chat's own re-read of its end (?part=turn-asks).
func (f *askChatFixture) slotRead(t *testing.T, sess agents.ChatSession) string {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/ui/agents/"+f.chief.Name+"/chat-log?part="+ui.TurnAsksPart, nil).WithContext(f.asOwner)
	f.srv.serveChatTurnAsks(w, r, f.chief, sess)
	if w.Code != http.StatusOK {
		t.Fatalf("the slot's read: %d %s", w.Code, w.Body)
	}
	return w.Body.String()
}

// 🔴 THE REPORT ITSELF: a new chat holds nothing but its own conversation —
// before its first message, once it is sent, and after the reply — while asks
// of every other origin are open. The primary, a side chat and the chat's own
// re-read keep the same rule: each draws the ask raised in it, once, at its
// call. RED before: side chat A drew five cards, and the primary four of
// other origins beside its own.
func TestAChiefChatDrawsOnlyTheAsksRaisedInIt(t *testing.T) {
	p := newOwnAskChats(t)
	f := p.askChatFixture
	say := func(role, text string) {
		m := agents.ChatMessage{AgentID: f.chief.ID, SessionID: p.sideA.ID, Role: role, Content: text}
		if role == "user" {
			m.TypedBy = f.owner
		}
		if _, err := f.st.AddChatMessage(f.asOwner, m); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []struct {
		name string
		do   func()
	}{{"opened", func() {}}, {"its first message sent", func() { say("user", "What is the tide tomorrow?") }},
		{"answered", func() { say("assistant", "High at nine.") }}} {
		step.do()
		if got := askRows(f.chat(t, p.sideA, true)); got != "" {
			t.Errorf("the new chat, %s, draws asks %s; want none", step.name, got)
		}
		if got := askRows(f.slotRead(t, p.sideA)); got != "" {
			t.Errorf("the new chat, %s: its re-read draws asks %s; want none", step.name, got)
		}
	}
	for _, c := range []struct {
		name   string
		sess   agents.ChatSession
		ask    attention.Ask
		marker string
	}{{"the primary", f.primary, p.inPrimary, "Primary marker"}, {"side chat B", p.sideB, p.inB, "Side B marker"}} {
		page := f.chat(t, c.sess, true)
		if got, want := askRows(page), strconv.FormatInt(c.ask.ID, 10); got != want {
			t.Errorf("%s draws asks %q, want its own %s alone", c.name, got, want)
		}
		if !ccBetween(page, c.ask.ID, c.marker, "") {
			t.Errorf("%s: its ask is not under its call", c.name)
		}
	}
}

// 🔴 NOTHING BECOMES UNREACHABLE: every open ask, of every origin, is on the
// Asks page's list, answerable or with its own page, is counted in the badge,
// and had its notification when it was filed. An INVARIANT GUARD: the queue
// never depended on the chats' pins; this is what lets them go.
func TestEveryAskOutsideItsChatIsInTheAsksQueue(t *testing.T) {
	p := newOwnAskChats(t)
	f := p.askChatFixture
	all := append(p.elsewhere(), p.inPrimary, p.inB)
	r := httptest.NewRequest(http.MethodGet, "/asks/items", nil).WithContext(f.asOwner)
	w := httptest.NewRecorder()
	f.srv.handleAttentionItems(w, r)
	list := w.Body.String()
	for _, a := range all {
		if !strings.Contains(list, `id="`+attentionAskKey(a.ID)+`"`) {
			t.Errorf("ask %d (%.40q) is not on the Asks list", a.ID, a.Question)
		}
	}
	n, err := f.srv.asksPendingCount(f.asOwner)
	if err != nil || n != len(all) {
		t.Errorf("the badge counts %d (%v), want %d", n, err, len(all))
	}
	f.srv.WaitForPushes()
	for _, a := range all {
		pushFor(t, p.phone, a.ID)
	}
	// Answered in the queue, the count follows.
	if w := f.answerFromCard(t, askAnswerPath(strconv.FormatInt(p.noChat.ID, 10)), p.noChat.Options[0], true); w.Code/100 != 2 {
		t.Fatalf("answering the task's card: %d %s", w.Code, w.Body)
	}
	if n, _ := f.srv.asksPendingCount(f.asOwner); n != len(all)-1 {
		t.Errorf("after one answer the badge counts %d, want %d", n, len(all)-1)
	}
}

// TestAnAskNamedInAReplyIsDrawnThere: the chief's reply in side chat A names
// the primary's open ask with [[ask:N]], and A draws that one, once, in the
// reply, answered through the ask's own route. The control: the marker in a
// code fence draws nothing.
func TestAnAskNamedInAReplyIsDrawnThere(t *testing.T) {
	p := newOwnAskChats(t)
	f := p.askChatFixture
	say := func(sess agents.ChatSession, text string) {
		m := agents.ChatMessage{AgentID: f.chief.ID, SessionID: sess.ID, Role: "assistant", Content: text}
		if _, err := f.st.AddChatMessage(f.asOwner, m); err != nil {
			t.Fatal(err)
		}
	}
	id := strconv.FormatInt(p.inPrimary.ID, 10)
	say(p.sideA, "```\n"+ui.AskMentionMarker(p.inPrimary.ID)+"\n```")
	if page := f.chat(t, p.sideA, true); strings.Contains(page, `data-ask-card-id="`) {
		t.Errorf("a fenced marker draws a card:\n%s", page)
	}
	say(p.sideA, "The lighthouse question is still open: "+ui.AskMentionMarker(p.inPrimary.ID))
	page := f.chat(t, p.sideA, true)
	if n, all := strings.Count(page, `data-ask-card-id="`+id+`"`), strings.Count(page, `data-ask-card-id="`); n != 1 || all != 1 {
		t.Errorf("side chat A draws the named ask %d times among %d cards; want it once, alone", n, all)
	}
	if !strings.Contains(page, `action="/asks/asks/`+id+`/answer"`) {
		t.Errorf("the named ask is not answered through its own route:\n%s", page)
	}
}

// TestTheSlotsCardIsDrawnInTheChatThatRaisedIt: the slots card a call in side
// chat A had raised is A's: at the end while no stored call draws it (the turn
// still runs, or its result was stored empty), at its call once a result names
// it, and in no other chat. RED before AskedSession was stored on it: with the
// pin gone it was drawn nowhere until a stored result named it.
func TestTheSlotsCardIsDrawnInTheChatThatRaisedIt(t *testing.T) {
	f := newAskChatFixture(t)
	side, err := f.st.CreateSession(f.asOwner, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	card, created, err := f.srv.raiseChiefSlotsCard(f.in(side), plugins.ChiefBudget{Live: 1, LiveCap: 1})
	if err != nil || !created {
		t.Fatalf("control: the slots card was not raised (%v, %v)", created, err)
	}
	id := strconv.FormatInt(card.ID, 10)
	for _, page := range []string{f.chat(t, side, true), f.slotRead(t, side)} {
		if got := askRows(page); got != id {
			t.Errorf("the chat that raised it draws asks %q, want the slots card %s", got, id)
		}
	}
	if got := askRows(f.chat(t, f.primary, true)) + askRows(f.slotRead(t, f.primary)); got != "" {
		t.Errorf("the primary draws asks %q raised in a side chat", got)
	}
	f.seedCall(t, side, "Slots marker.", "call_slots", "mcp__muster__"+chiefSlotsCardTool, `{}`, ccJSON(t, map[string]any{"slots_card": card.ID, "raised": true}))
	page := f.chat(t, side, true)
	if got := askRows(page); got != id || !ccBetween(page, card.ID, "Slots marker.", `id="`+ui.TurnAsksID+`"`) {
		t.Errorf("once its call names it the card is not drawn once, at the call (asks %q):\n%s", got, page)
	}
}

// TestTheHeldAskRuleTable is chiefHeldAsk's rule over every origin an open ask
// can have (no database): only one raised in THIS chat and drawn at no call.
func TestTheHeldAskRuleTable(t *testing.T) {
	const chief = int64(71)
	sess := agents.ChatSession{ID: 5, AgentID: chief, SessionKey: "chat-side-a"}
	for _, c := range []struct {
		name string
		ask  attention.Ask
		want bool
	}{
		{"this chat's", attention.Ask{AskedSession: "chat-side-a"}, true},
		{"another chat's", attention.Ask{AskedSession: "chat-side-b"}, false},
		{"no chat's", attention.Ask{}, false},
		{"another agent's", attention.Ask{AskedSession: "chat-side-a", Asker: attention.Asker{AgentID: chief + 1}}, false},
		{"put to the chief", attention.Ask{AskedSession: "chat-side-a", ToChief: true}, false},
		{"a notice", attention.Ask{AskedSession: "chat-side-a", Kind: attention.KindNotice}, false},
		{"answered", attention.Ask{AskedSession: "chat-side-a", Status: attention.Answered}, false},
		{"the slots card, raised here", attention.Ask{AskedSession: "chat-side-a", ChiefSlots: true, Kind: attention.KindNotice, Asker: attention.Asker{System: true}}, true},
		{"the slots card, raised elsewhere", attention.Ask{ChiefSlots: true, Kind: attention.KindNotice, Asker: attention.Asker{System: true}}, false},
	} {
		a := c.ask
		a.ID, a.CreatedAt = 601, time.Now()
		if a.Status == "" {
			a.Status = attention.Open
		}
		if a.Kind == "" {
			a.Kind = attention.KindAsk
		}
		if a.Asker == (attention.Asker{}) {
			a.Asker.AgentID = chief
		}
		if got := chiefHeldAsk(a, sess, nil); got != c.want {
			t.Errorf("%s: held %v, want %v", c.name, got, c.want)
		}
		if chiefHeldAsk(a, sess, map[int64]bool{601: true}) {
			t.Errorf("%s: held though a call draws it", c.name)
		}
	}
}

// 🔴 AN ASK IS THE CHAT'S WHOSE CALL RAISED IT, ALSO WHILE ANOTHER CHAT'S TURN
// RUNS. Side chat A's turn is running when the owner writes in side chat B, so
// B's turn began last; a question A's CLI then asks (POST /mcp, naming its
// lane) is A's, and one B's asks is B's. RED before the CLI named its lane:
// both were stamped with B, and A's question was drawn in B. A lane no turn of
// the agent's runs in names nothing: such a call is stamped as one that names
// none, with the latest turn.
func TestAnAskOfOneChatIsNotAnothersWhileBothTurnsRun(t *testing.T) {
	f := newAskChatFixture(t)
	var chats []agents.ChatSession
	for i := 0; i < 3; i++ {
		c, err := f.st.CreateSession(f.asOwner, f.chief.ID, f.chief.Name)
		if err != nil {
			t.Fatal(err)
		}
		chats = append(chats, c)
	}
	a, b, idle := chats[0], chats[1], chats[2]
	defer f.srv.turnSessions.begin(f.chief.ID, a.SessionKey)()
	defer f.srv.turnSessions.begin(f.chief.ID, b.SessionKey)()
	ask := func(lane, question string) attention.Ask {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + attentionAskTool + `","arguments":{"question":"` + question + `","headline":"` + question + `","options":["Yes","No"]}}}`
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		r.Header.Set("X-Muster-CC-Lane", lane)
		w := httptest.NewRecorder()
		f.srv.handleMCP(w, r.WithContext(context.WithValue(f.asOwner, agentCtxKey{}, f.chief)))
		m := regexp.MustCompile(`\\"id\\":([0-9]+)`).FindStringSubmatch(w.Body.String())
		if m == nil {
			t.Fatalf("attention_ask: %d %s", w.Code, w.Body)
		}
		id, _ := strconv.ParseInt(m[1], 10, 64)
		return f.askStatus2(t, id)
	}
	fromA := ask(agents.CCLaneID(a.SessionKey), "Dredge the canal basin?")
	fromB := ask(agents.CCLaneID(b.SessionKey), "Resand the bowling green?")
	if fromA.AskedSession != a.SessionKey || fromB.AskedSession != b.SessionKey {
		t.Fatalf("A's ask is stamped %q and B's %q; want %q and %q", fromA.AskedSession, fromB.AskedSession, a.SessionKey, b.SessionKey)
	}
	for _, c := range []struct {
		sess agents.ChatSession
		ask  attention.Ask
	}{{a, fromA}, {b, fromB}} {
		if got, want := askRows(f.chat(t, c.sess, true)), strconv.FormatInt(c.ask.ID, 10); got != want {
			t.Errorf("chat %s draws asks %q, want its own %s alone", c.sess.SessionKey, got, want)
		}
	}
	if got := ask(agents.CCLaneID(idle.SessionKey), "Repoint the churchyard wall?"); got.AskedSession != b.SessionKey {
		t.Errorf("a lane with no running turn is stamped %q; want the latest turn's %q", got.AskedSession, b.SessionKey)
	}
}
