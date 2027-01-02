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
// and had its notification when it was filed — the slots card excepted, which is
// never pushed: slots are not the owner's to manage. An INVARIANT GUARD: the queue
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
		if a.ID != p.slots.ID {
			pushFor(t, p.phone, a.ID)
		}
	}
	p.phone.mu.Lock()
	pushed := len(p.phone.got)
	for _, n := range p.phone.got {
		if n.Tag == attentionTag(attentionAskKey(p.slots.ID)) {
			t.Errorf("the slots card was pushed: %+v", n)
		}
	}
	p.phone.mu.Unlock()
	if pushed != len(all)-1 {
		t.Errorf("%d notifications for %d asks, want one for each but the slots card", pushed, len(all))
	}
	// The one kind listed and counted but never pushed, as before: muster
	// asking where a message belongs (mustersRoutingAsk).
	if !askPushedWhenFiled(p.noChat) || askPushedWhenFiled(attention.Ask{Kind: attention.KindAsk, Asker: attention.Asker{System: true}, PluginMessageID: 7}) {
		t.Error("which asks are pushed when filed changed")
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

// heldTurns is a gateway whose turns run until released: started names each
// one's session once its request is with the runtime.
type heldTurns struct {
	Gateway
	started chan string
	release map[string]chan struct{}
}

func (g *heldTurns) ChatWithTools(_ context.Context, _ agents.Agent, key, _, _ string, _ []agents.ToolDef, _ agents.ToolDispatch, _ agents.StreamEmit) (string, error) {
	g.started <- key
	<-g.release[key]
	return "done", nil
}

func (g *heldTurns) Chat(_ context.Context, _ agents.Agent, key, _ string, _ func(string)) (string, error) {
	g.started <- key
	<-g.release[key]
	return "done", nil
}

// 🔴 AN ASK IS THE CHAT'S WHOSE CLI RAISED IT, WHATEVER ELSE RUNS. The primary
// is an ordinary one (no runtime of its own: its turns run in the original CLI),
// its turn is running, and a side chat's turn began after it. Each CLI asks
// over POST /mcp, naming its lane as ccd's config has it do — the original CLI
// with an EMPTY header:
//
//   - the primary's ask is the primary's, not the side chat's whose turn began
//     last (RED: stamped with the side chat);
//   - a side chat with NO turn running (work left in the background, its owner
//     typing in its Terminal) asks in its own chat (RED: the running one's);
//   - the original CLI with no turn of its own running asks in no chat (RED: the
//     running side chat's): it is drawn in none, its notification opens its own
//     page, and its answer goes to the primary.
//
// The notification and the answer follow the chat in every case. A ccd that
// names no CLI keeps the turn begun last, the best there is to go by.
func TestAnAskIsItsOwnCLIsChatsWhateverElseRuns(t *testing.T) {
	f := newAskChatFixture(t)
	lane := func() agents.ChatSession {
		c, err := f.st.CreateSessionOn(f.asOwner, f.chief.ID, f.chief.Name, agents.SessionRuntimeClaudeCode, "opus")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	side, idle := lane(), lane()
	if f.primary.Runtime != "" {
		t.Fatalf("control: the primary has runtime %q, want none", f.primary.Runtime)
	}
	gw := &heldTurns{Gateway: f.srv.ext.Gateway, started: make(chan string, 1),
		release: map[string]chan struct{}{f.primary.SessionKey: make(chan struct{}), side.SessionKey: make(chan struct{})}}
	f.srv.ext.Gateway = gw
	run := func(sess agents.ChatSession) (end func()) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			if _, err := f.srv.chatTurn(f.asOwner, f.chief, sess.SessionKey, "go on", nil); err != nil {
				t.Errorf("the turn in %s: %v", sess.SessionKey, err)
			}
		}()
		select {
		case <-gw.started:
		case <-done:
			t.Fatalf("control: the turn in %s never reached the runtime", sess.SessionKey)
		}
		return func() { close(gw.release[sess.SessionKey]); <-done }
	}
	ask := func(question string, lane ...string) attention.Ask {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + attentionAskTool + `","arguments":{"question":"` + question + `","headline":"` + question + `","options":["Yes","No"]}}}`
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		if len(lane) > 0 {
			r.Header["X-Muster-Cc-Lane"] = lane
		}
		w := httptest.NewRecorder()
		f.srv.handleMCP(w, r.WithContext(context.WithValue(f.asOwner, agentCtxKey{}, f.chief)))
		m := regexp.MustCompile(`\\"id\\":([0-9]+)`).FindStringSubmatch(w.Body.String())
		if m == nil {
			t.Fatalf("attention_ask: %d %s", w.Code, w.Body)
		}
		id, _ := strconv.ParseInt(m[1], 10, 64)
		return f.askStatus2(t, id)
	}
	// follows: the ask's chat is want ("" for none), and its notification and
	// its answer go there (none: its own page, and the primary).
	follows := func(who string, a attention.Ask, want string) {
		t.Helper()
		if a.AskedSession != want {
			t.Errorf("%s: asked in %q, want %q", who, a.AskedSession, want)
			return
		}
		wantOpen, wantAnswer := askPagePath(a.ID), f.primary.SessionKey
		if want != "" {
			sess, err := f.st.SessionByKey(f.asOwner, f.chief.ID, want)
			if err != nil {
				t.Fatal(err)
			}
			wantOpen, wantAnswer = ui.AskInChatHref(ui.AgentSessionHref(f.chief.Name, sess.ID), a.ID), want
		}
		if got := f.srv.openTarget(f.asOwner, attentionAskKey(a.ID)); got != wantOpen {
			t.Errorf("%s: its notification opens %q, want %q", who, got, wantOpen)
		}
		if got, err := f.srv.answerSession(f.asOwner, f.chief, a.AskedSession); err != nil || got.SessionKey != wantAnswer {
			t.Errorf("%s: its answer goes to %q (%v), want %q", who, got.SessionKey, err, wantAnswer)
		}
	}
	endPrimary := run(f.primary)
	endSide := run(side)
	inPrimary := ask("Dredge the canal basin?", "")
	follows("the original CLI, the primary's turn running", inPrimary, f.primary.SessionKey)
	inSide := ask("Resand the bowling green?", agents.CCLaneID(side.SessionKey))
	follows("the side chat's CLI", inSide, side.SessionKey)
	inIdle := ask("Repoint the churchyard wall?", agents.CCLaneID(idle.SessionKey))
	follows("a CLI with no turn running", inIdle, idle.SessionKey)
	follows("a lane that is no chat's", ask("Rehang the lych gate?", agents.CCLaneID("no-such-chat")), "")
	endPrimary()
	noChat := ask("Relag the pump house?", "")
	follows("the original CLI, no turn of its own running", noChat, "")
	follows("a ccd that names no CLI", ask("Regrade the towpath?"), side.SessionKey)
	endSide()

	for _, c := range []struct {
		sess    agents.ChatSession
		has     attention.Ask
		foreign []attention.Ask
	}{
		{f.primary, inPrimary, []attention.Ask{inSide, inIdle, noChat}},
		{side, inSide, []attention.Ask{inPrimary, inIdle, noChat}},
		{idle, inIdle, []attention.Ask{inPrimary, inSide, noChat}},
	} {
		page := f.chat(t, c.sess, true)
		if ccCard(page, c.has.ID) == "" {
			t.Errorf("chat %s does not draw its own ask %d", c.sess.SessionKey, c.has.ID)
		}
		for _, a := range c.foreign {
			if ccCard(page, a.ID) != "" {
				t.Errorf("chat %s draws ask %d (%q), asked in %q", c.sess.SessionKey, a.ID, a.Question, a.AskedSession)
			}
		}
	}
}

// Turns of two chats that both claim the original CLI: it runs one at a time,
// and which one is not known, so neither is named.
func TestTheOriginalCLIsChatIsNamedOnlyWhenItIsOne(t *testing.T) {
	var r turnSessionRegistry
	if got := r.original(1); got != "" {
		t.Errorf("no turn: %q", got)
	}
	endLane := r.beginIn(1, turnSessionRun{key: "side", lane: true})
	if got := r.original(1); got != "" {
		t.Errorf("a lane's turn alone: %q", got)
	}
	endA := r.begin(1, "a")
	endA2 := r.begin(1, "a")
	if got := r.original(1); got != "a" {
		t.Errorf("one chat's turns: %q, want a", got)
	}
	endB := r.begin(1, "b")
	if got := r.original(1); got != "" {
		t.Errorf("two chats' turns: %q, want none", got)
	}
	endB()
	endA2()
	if got := r.original(1); got != "a" {
		t.Errorf("after b's ended: %q, want a", got)
	}
	endA()
	endLane()
	if len(r.runs) != 0 {
		t.Errorf("left over: %v", r.runs)
	}
}
