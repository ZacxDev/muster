package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// "Your chief replied" (chief_reply_push.go): the owner's chief finishes a
// reply to a line they typed, through the real composer door, and the owner
// is pushed only when no visible page shows that chat.

// replyGateway plays the chief's runtime: each turn streams emits as text
// deltas, then (with hold set) says so on reached and waits for hold to
// close, then runs during (with the turn's tool dispatch), and answers reply.
type replyGateway struct {
	mu      sync.Mutex
	emits   []string
	reply   string
	hold    chan struct{}
	reached chan struct{}
	during  func(agents.ToolDispatch)
}

func (g *replyGateway) Chat(context.Context, agents.Agent, string, string, func(string)) (string, error) {
	return "", nil
}

func (g *replyGateway) ChatWithTools(ctx context.Context, _ agents.Agent, _, _, _ string, _ []agents.ToolDef, dispatch agents.ToolDispatch, emit agents.StreamEmit) (string, error) {
	g.mu.Lock()
	emits, reply, hold, reached, during := g.emits, g.reply, g.hold, g.reached, g.during
	g.mu.Unlock()
	agents.MarkTurnAccepted(ctx, agents.TurnAcceptance{Lane: markerLane})
	for _, e := range emits {
		if emit != nil {
			emit(agents.StreamEvent{Kind: "text", Text: e})
		}
	}
	if hold != nil {
		close(reached)
		<-hold
	}
	if during != nil {
		during(dispatch)
	}
	return reply, nil
}

func (g *replyGateway) set(emits []string, reply string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.emits, g.reply, g.hold, g.reached, g.during = emits, reply, nil, nil, nil
}

type chiefReplyFixture struct {
	*attnFixture
	gw     *replyGateway
	store  *memPush
	pusher *payloadPusher
	chief  agents.Agent
	sess   agents.ChatSession
}

const chiefReplyEP = "chief-reply-owner"

// newChiefReplyFixture: user 1 (the session cookie's user) owns a chief, has
// one push device, and the chief's runtime is replyGateway.
func newChiefReplyFixture(t *testing.T) *chiefReplyFixture {
	t.Helper()
	gw := &replyGateway{}
	store, pusher := &memPush{}, &payloadPusher{}
	f := newAttnFixture(t, func(ext *Extensions, _ *pgxpool.Pool) {
		ext.Gateway = gw
		ext.Push = push.NewService(store, pusher, push.VAPIDConfig{PublicKey: "k"}, nil)
	})
	claim(t, store, 1, ep(chiefReplyEP))
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	chief := f.agentFor(t, 1, "crchief-"+suffix, "chief", "cr-chief-token-"+suffix)
	// The lowest-id agent labelled chief is user 1's chief (resolveChief):
	// unlabel any another test of this package left (view_chief_pg_test.go's
	// note).
	if _, err := f.pool.Exec(authz.System(context.Background()),
		`UPDATE agents SET display_name = '' WHERE owner_id = 1 AND lower(trim(display_name)) = 'chief' AND id <> $1`, chief.ID); err != nil {
		t.Fatal(err)
	}
	if !f.srv.isChiefAgent(asUser(1), chief) {
		t.Fatal("instrument check: the fixture's chief is not user 1's chief")
	}
	sess, err := agents.NewPG(f.pool).LatestOrCreateSession(asUser(1), chief.ID, chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	return &chiefReplyFixture{attnFixture: f, gw: gw, store: store, pusher: pusher, chief: chief, sess: sess}
}

// newChat is another chat session of the chief.
func (f *chiefReplyFixture) newChat(t *testing.T) agents.ChatSession {
	t.Helper()
	s, err := agents.NewPG(f.pool).CreateSession(asUser(1), f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *chiefReplyFixture) assistantRows(t *testing.T, sess agents.ChatSession) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(authz.System(context.Background()),
		`SELECT count(*) FROM chat_messages WHERE session_id = $1 AND role = 'assistant'`, sess.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// send types text in sess's composer as the owner (POST /agents/{name}/send,
// the turn running in the background) and returns once its reply is stored
// and every push it caused has been handed to the pusher.
func (f *chiefReplyFixture) send(t *testing.T, sess agents.ChatSession, text string) {
	t.Helper()
	before := f.assistantRows(t, sess)
	f.post(t, sess, text)
	eventuallyAPI(t, "the reply is stored", func() bool { return f.assistantRows(t, sess) > before })
	f.srv.WaitForPushes()
}

// post sends text into sess as the chat page's form does: the session in the
// form BODY (its hidden input) as well as the action's query. handleAgentSend
// reads only the body (PostFormValue); with the query alone the turn went to
// the chief's most recently updated chat, which is sess only by luck of timing.
func (f *chiefReplyFixture) post(t *testing.T, sess agents.ChatSession, text string) {
	t.Helper()
	id := strconv.FormatInt(sess.ID, 10)
	rd, hdr := form(url.Values{"text": {text}, "session": {id}, "nonce": {"cr-nonce-" + strconv.FormatInt(time.Now().UnixNano(), 36)}})
	if w := f.call(t, http.MethodPost, ui.AgentSendPath(f.chief.Name)+"?session="+id, rd, merge(f.operator(), hdr)); w.Code != http.StatusNoContent {
		t.Fatalf("the send: %d %s", w.Code, w.Body)
	}
}

// presence is the chat script's report (POST /ui/agents/{name}/chat-presence).
func (f *chiefReplyFixture) presence(t *testing.T, sess agents.ChatSession, client string, visible bool) {
	t.Helper()
	v := "0"
	if visible {
		v = "1"
	}
	rd, hdr := form(url.Values{"visible": {v}, "client": {client}})
	if w := f.call(t, http.MethodPost, ui.ChatPresencePath(f.chief.Name, sess.ID), rd, merge(f.operator(), hdr)); w.Code != http.StatusNoContent {
		t.Fatalf("the presence report: %d %s", w.Code, w.Body)
	}
}

// replyPushes is every "your chief replied" push the owner's device got.
func (f *chiefReplyFixture) replyPushes() []push.Payload {
	var out []push.Payload
	for _, p := range f.pusher.to(ep(chiefReplyEP)) {
		if strings.HasPrefix(p.Tag, "chief-reply-") {
			out = append(out, p)
		}
	}
	return out
}

// TestAChiefReplyIsPushedWhenNoPageShowsTheChat: the owner sends, no page
// shows the chat; the turn's end pushes exactly once — the title, the reply's
// first line plain (no markdown, the link said as words), the chat's tag and
// a tap opening THAT chat.
func TestAChiefReplyIsPushedWhenNoPageShowsTheChat(t *testing.T) {
	f := newChiefReplyFixture(t)
	f.gw.set(nil, "## **Done**: the build is green, see https://ci.example.com/run/77\n\n```sh\nmake test\n```\nMore below.")
	f.send(t, f.sess, "run the whole release checklist")
	got := f.replyPushes()
	if len(got) != 1 {
		t.Fatalf("pushes after the reply: %d (%+v); want exactly 1", len(got), got)
	}
	p := got[0]
	wantURL := ui.AgentSessionHref(f.chief.Name, f.sess.ID)
	if p.Title != "Your chief replied" || p.Body != "Done: the build is green, see a link" ||
		p.Tag != "chief-reply-"+strconv.FormatInt(f.sess.ID, 10) || p.Data["url"] != wantURL {
		t.Fatalf("the push is %+v; want title %q, body %q, tag chief-reply-%d, url %q", p, "Your chief replied",
			"Done: the build is green, see a link", f.sess.ID, wantURL)
	}
}

// TestAVisibleChatSuppressesTheReplyPush: a page showing the chat (a visible
// report) means no push; the same reply with nothing showing pushes (the
// control, so the suppression is not a dead instrument).
func TestAVisibleChatSuppressesTheReplyPush(t *testing.T) {
	f := newChiefReplyFixture(t)
	f.gw.set(nil, "All done.")
	f.presence(t, f.sess, "tab-a", true)
	f.send(t, f.sess, "while I watch")
	if got := f.replyPushes(); len(got) != 0 {
		t.Fatalf("a visible viewer was pushed anyway: %+v", got)
	}
	// Another tab going hidden does not clear the one still showing.
	f.presence(t, f.sess, "tab-b", true)
	f.presence(t, f.sess, "tab-b", false)
	f.send(t, f.sess, "still watching in tab a")
	if got := f.replyPushes(); len(got) != 0 {
		t.Fatalf("another tab hiding cleared the visible one: %+v", got)
	}
	// Control: the viewer leaves.
	f.presence(t, f.sess, "tab-a", false)
	f.send(t, f.sess, "now I walk away")
	if got := f.replyPushes(); len(got) != 1 {
		t.Fatalf("control: with nobody showing the chat, %d pushes; want 1", len(got))
	}
}

// TestAHiddenTabIsAway: an open tab that went hidden (visible, then hidden)
// does not suppress; nor does a visible client that stopped reporting once
// its time ran out; nor a page showing ANOTHER chat of the chief, and the
// push opens the chat that replied.
func TestAHiddenTabIsAway(t *testing.T) {
	f := newChiefReplyFixture(t)
	f.gw.set(nil, "Finished the migration.")
	f.presence(t, f.sess, "tab-a", true)
	f.presence(t, f.sess, "tab-a", false)
	f.send(t, f.sess, "migrate it")
	if got := f.replyPushes(); len(got) != 1 {
		t.Fatalf("a hidden tab: %d pushes; want 1", len(got))
	}

	// A visible report that went silent: away once chatPresenceTTL passes.
	f.presence(t, f.sess, "tab-c", true)
	real := f.srv.now
	f.srv.now = func() time.Time { return real().Add(chatPresenceTTL + time.Second) }
	t.Cleanup(func() { f.srv.now = real })
	f.send(t, f.sess, "and the next one")
	if got := f.replyPushes(); len(got) != 2 {
		t.Fatalf("a silent client past its time: %d pushes in all; want 2", len(got))
	}
	f.srv.now = real

	// A page on another chat: this one is still away, and its push opens it.
	side := f.newChat(t)
	// The chat on screen is the chief's most recently updated one, as it is
	// when the previous turn's late session touch (AddChatMessage's UPDATE,
	// after the reply row this test waits for) lands after side was created:
	// the send must reach side by its id, not by being the newest chat.
	if _, err := f.pool.Exec(authz.System(context.Background()),
		`UPDATE chat_sessions SET updated_at = now() + interval '1 hour' WHERE id = $1`, f.sess.ID); err != nil {
		t.Fatal(err)
	}
	f.presence(t, f.sess, "tab-d", true)
	f.send(t, side, "in the side chat")
	got := f.replyPushes()
	if len(got) != 3 || got[2].Tag != "chief-reply-"+strconv.FormatInt(side.ID, 10) ||
		got[2].Data["url"] != ui.AgentSessionHref(f.chief.Name, side.ID) {
		t.Fatalf("a reply in another chat: %+v; want a third push tagged and opening chat %d", got, side.ID)
	}
}

// TestTheChiefReplyToggleMutesIt: with "Your chief replied" unchecked on
// /account (the real form), no push; the other events stay on.
func TestTheChiefReplyToggleMutesIt(t *testing.T) {
	f := newChiefReplyFixture(t)
	var on []string
	for _, e := range push.Events {
		if e.Name != push.EventChiefReply {
			on = append(on, e.Name)
		}
	}
	rd, hdr := form(url.Values{"on": on})
	if w := f.call(t, http.MethodPost, accountPushPrefsPath, rd, merge(f.operator(), hdr)); w.Code != http.StatusSeeOther {
		t.Fatalf("save the toggles: %d %s", w.Code, w.Body)
	}
	if muted, _ := f.store.Muted(asUser(1), 1); len(muted) != 1 || muted[0] != push.EventChiefReply {
		t.Fatalf("instrument check: muted = %v; want only %s", muted, push.EventChiefReply)
	}
	f.gw.set(nil, "Done.")
	f.send(t, f.sess, "a long job")
	if got := f.replyPushes(); len(got) != 0 {
		t.Fatalf("the chief-reply toggle is off and it pushed: %+v", got)
	}
}

// TestNoReplyPushUntilTheTurnEnds: the reply streams in parts; while the turn
// is still running (its text already streamed) nothing is pushed; its end
// pushes once, quoting the streamed reply.
func TestNoReplyPushUntilTheTurnEnds(t *testing.T) {
	f := newChiefReplyFixture(t)
	f.gw.set([]string{"Working on it", " — first part.\n", "Second part."}, "")
	hold, reached := make(chan struct{}), make(chan struct{})
	f.gw.mu.Lock()
	f.gw.hold, f.gw.reached = hold, reached
	f.gw.mu.Unlock()
	before := f.assistantRows(t, f.sess)
	f.post(t, f.sess, "a heavy task")
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn never streamed")
	}
	f.srv.WaitForPushes()
	if got := f.replyPushes(); len(got) != 0 {
		t.Fatalf("pushed mid-turn, after streamed parts: %+v", got)
	}
	close(hold)
	eventuallyAPI(t, "the reply is stored", func() bool { return f.assistantRows(t, f.sess) > before })
	f.srv.WaitForPushes()
	got := f.replyPushes()
	if len(got) != 1 || got[0].Body != "Working on it — first part." {
		t.Fatalf("after the turn ended: %+v; want one push quoting the streamed first line", got)
	}
}

// TestATurnThatAskedIsNotPushedTwice: the chief's turn files an ask
// (attention_ask, which pushes it); the reply that ends that turn is not
// pushed again. Positive control: the ask's own push arrived.
func TestATurnThatAskedIsNotPushedTwice(t *testing.T) {
	f := newChiefReplyFixture(t)
	f.gw.set(nil, "I asked you which repository to use.")
	var out string
	f.gw.mu.Lock()
	f.gw.during = func(d agents.ToolDispatch) {
		out = d(attentionAskTool, `{"question":"Which repository should I use?"}`)
	}
	f.gw.mu.Unlock()
	f.send(t, f.sess, "set up the project")
	if !strings.Contains(out, `"pending"`) {
		t.Fatalf("instrument check: attention_ask answered %q", out)
	}
	var asks int
	for _, p := range f.pusher.to(ep(chiefReplyEP)) {
		if strings.HasPrefix(p.Tag, "attention-") {
			asks++
		}
	}
	if asks != 1 {
		t.Fatalf("positive control: %d ask pushes; want the ask's 1", asks)
	}
	if got := f.replyPushes(); len(got) != 0 {
		t.Fatalf("a turn that already pushed its ask was pushed again: %+v", got)
	}
	// The next turn, with no ask, pushes as usual.
	f.gw.set(nil, "Set up in repo A.")
	f.send(t, f.sess, "use repo A")
	if got := f.replyPushes(); len(got) != 1 {
		t.Fatalf("the next turn: %d pushes; want 1", len(got))
	}
}

// TestAWorkersReplyIsNotAChiefReply: a non-chief agent's turn on a line its
// owner typed is never pushed (control: the same call on the chief is), and a
// presence report naming a session that is not the chief's is a 404.
func TestAWorkersReplyIsNotAChiefReply(t *testing.T) {
	f := newChiefReplyFixture(t)
	f.gw.set(nil, "Worker done.")
	sess, err := agents.NewPG(f.pool).LatestOrCreateSession(asUser(1), f.op.ID, f.op.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.srv.runEnteredTurn(f.operatorCtx(), f.op, sess, "do it", 1, nil, nil); err != nil {
		t.Fatal(err)
	}
	f.srv.WaitForPushes()
	if got := f.replyPushes(); len(got) != 0 {
		t.Fatalf("a worker's reply was pushed as the chief's: %+v", got)
	}
	// Control: the same call on the chief pushes.
	if _, err := f.srv.runEnteredTurn(f.operatorCtx(), f.chief, f.sess, "do it", 1, nil, nil); err != nil {
		t.Fatal(err)
	}
	f.srv.WaitForPushes()
	if got := f.replyPushes(); len(got) != 1 {
		t.Fatalf("control: the chief's reply pushed %d times; want 1", len(got))
	}
	// A presence report naming the worker's session on the chief is a 404.
	rd, hdr := form(url.Values{"visible": {"1"}, "client": {"x"}})
	if w := f.call(t, http.MethodPost, ui.ChatPresencePath(f.chief.Name, sess.ID), rd, merge(f.operator(), hdr)); w.Code != http.StatusNotFound {
		t.Fatalf("a report on another agent's session: %d; want 404", w.Code)
	}
}

// TestATurnTheOwnerDidNotTypeIsNotPushed: a chief turn muster started on its
// own words (runUserTurn: notTyped — the fresh-primary handover's door) ends
// with a reply and pushes nothing; the owner's own line through the same
// function's core does (control).
func TestATurnTheOwnerDidNotTypeIsNotPushed(t *testing.T) {
	f := newChiefReplyFixture(t)
	f.gw.set(nil, "Handover read.")
	if _, err := f.srv.runUserTurn(f.operatorCtx(), f.chief, f.sess, "muster: here is the handover", nil); err != nil {
		t.Fatal(err)
	}
	f.srv.WaitForPushes()
	if got := f.replyPushes(); len(got) != 0 {
		t.Fatalf("a turn the owner did not type was pushed: %+v", got)
	}
	if _, err := f.srv.runEnteredTurn(f.operatorCtx(), f.chief, f.sess, "and my own question", 1, nil, nil); err != nil {
		t.Fatal(err)
	}
	f.srv.WaitForPushes()
	if got := f.replyPushes(); len(got) != 1 {
		t.Fatalf("control: the owner's own line pushed %d times; want 1", len(got))
	}
}

func (f *chiefReplyFixture) operatorCtx() context.Context { return asUser(1) }

// TestAnAskAnsweredBeforeTheTurnEndsDoesNotHoldTheReplyBack: the chief asks
// mid-turn and waits; the owner answers (on their phone, say) and the turn
// goes on to its reply — the owner is waiting on it, so it is pushed.
func TestAnAskAnsweredBeforeTheTurnEndsDoesNotHoldTheReplyBack(t *testing.T) {
	f := newChiefReplyFixture(t)
	f.gw.set(nil, "Used repo A, as you said.")
	f.gw.mu.Lock()
	f.gw.during = func(d agents.ToolDispatch) {
		out := d(attentionAskTool, `{"question":"Which repo?"}`)
		var r struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal([]byte(out), &r); err != nil || r.ID == 0 {
			t.Errorf("attention_ask answered %q", out)
			return
		}
		if _, err := f.attn.Answer(asUser(1), r.ID, "repo A"); err != nil {
			t.Errorf("answer: %v", err)
		}
	}
	f.gw.mu.Unlock()
	f.send(t, f.sess, "set it up")
	if got := f.replyPushes(); len(got) != 1 {
		t.Fatalf("a reply after the owner answered the turn's ask: %d pushes; want 1", len(got))
	}
}

// TestTheReplyAfterAnAnsweredAskIsPushedWhenAway (round 0, Q1): the owner
// answers the chief's ask on /attention; the answer is delivered as a turn and
// the chief replies. Away: one push, tagged and opening the chat the answer
// went to. With that chat on screen: none (and the control after hiding: one).
func TestTheReplyAfterAnAnsweredAskIsPushedWhenAway(t *testing.T) {
	f := newDeliveryFixture(t)
	if _, err := f.pool.Exec(authz.System(context.Background()),
		`UPDATE agents SET display_name = '' WHERE owner_id = 1 AND lower(trim(display_name)) = 'chief' AND id <> $1`, f.chief.ID); err != nil {
		t.Fatal(err)
	}
	pushes := func() []push.Payload {
		var out []push.Payload
		for _, p := range f.pusher.to(ep("attn-operator")) {
			if strings.HasPrefix(p.Tag, "chief-reply-") {
				out = append(out, p)
			}
		}
		return out
	}
	answer := func(q string) {
		id := f.ask(t, f.chiefTok, q, "yes", "no")
		f.answerForm(t, id, "yes")
		if a := f.delivery(t, id); a.Delivery != attention.DeliveryDelivered || a.DeliveredSession != f.def.ID {
			t.Fatalf("instrument check: delivery %q into %d; want delivered into %d", a.Delivery, a.DeliveredSession, f.def.ID)
		}
		f.srv.WaitForPushes()
	}
	answer("Ship it?")
	got := pushes()
	if len(got) != 1 || got[0].Tag != "chief-reply-"+strconv.FormatInt(f.def.ID, 10) ||
		got[0].Data["url"] != ui.AgentSessionHref(f.chief.Name, f.def.ID) || got[0].Title != "Your chief replied" {
		t.Fatalf("after the answered ask's reply, away: %+v; want one push for chat %d", got, f.def.ID)
	}
	presence := func(visible string) {
		rd, hdr := form(url.Values{"visible": {visible}, "client": {"tab"}})
		if w := f.call(t, http.MethodPost, ui.ChatPresencePath(f.chief.Name, f.def.ID), rd, merge(f.operator(), hdr)); w.Code != http.StatusNoContent {
			t.Fatalf("presence: %d %s", w.Code, w.Body)
		}
	}
	presence("1")
	answer("Ship the next one?")
	if got := pushes(); len(got) != 1 {
		t.Fatalf("the chat was on screen and the reply pushed: %d pushes in all; want still 1", len(got))
	}
	presence("0")
	answer("And the last?")
	if got := pushes(); len(got) != 2 {
		t.Fatalf("control: hidden again, %d pushes in all; want 2", len(got))
	}
}

// TestATeamChiefsReplyIsNotPushed (round 1): a TEAM's chief ends the turn
// that delivers a member's answer (deliverAnswer's call: waiting) — nothing
// is pushed to the team's members, whose presence muster does not record.
// Control: the same call on the owner's own chief pushes.
func TestATeamChiefsReplyIsNotPushed(t *testing.T) {
	f := newChiefReplyFixture(t)
	f.srv.ext.Users = users.NewPG(f.pool)
	team := newTeam(t, f.pool, f.member)
	claim(t, f.store, f.member, ep("team-manager"))
	sfx := strconv.FormatInt(time.Now().UnixNano(), 36)
	chief := f.agentFor(t, team, "tmchief-"+sfx, "chief", "tm-chief-token-"+sfx)
	tctx := f.srv.attentionPrincipal(context.Background(), team)
	if !f.srv.isChiefAgent(tctx, chief) {
		t.Fatal("instrument check: the team's agent is not the team's chief")
	}
	sess, err := agents.NewPG(f.pool).LatestOrCreateSession(tctx, chief.ID, chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	parts := []agents.TurnPart{{Kind: "text", Content: "Shipped, as you answered."}}
	f.srv.chiefReplied(tctx, chief, sess, true, f.srv.now(), parts)
	f.srv.WaitForPushes()
	for _, p := range f.pusher.to(ep("team-manager")) {
		if strings.HasPrefix(p.Tag, "chief-reply-") {
			t.Fatalf("a team chief's reply was pushed to a team member: %+v", p)
		}
	}
	// Control: the owner's own chief, the same call.
	f.srv.chiefReplied(f.operatorCtx(), f.chief, f.sess, true, f.srv.now(), parts)
	f.srv.WaitForPushes()
	if got := f.replyPushes(); len(got) != 1 {
		t.Fatalf("control: a person's chief pushed %d times; want 1", len(got))
	}
}
