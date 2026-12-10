package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sendqueue"
)

// A REPLY ON A THREAD A SESSION STARTED (migration 0054), through the real
// server against a real Postgres: the plugin's `thread`, the hook's
// POST /api/plugin-threads, and the route muster makes itself (routeByThread)
// — or the chief's ordinary delivery when it must not.

// threadTurns is a plugin deliverer's chief turn that records each delivered
// message instead of reaching a runtime: a delivery to the chief is a call.
type threadTurns struct {
	mu   sync.Mutex
	sent []string
}

func (g *threadTurns) Resolve(context.Context, agents.Agent) (agentgateway.Target, error) {
	return agentgateway.Target{}, nil
}

func (g *threadTurns) turn(_ context.Context, _ agents.Agent, _, message string, _ agents.StreamEmit) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sent = append(g.sent, message)
	return "noted", nil
}

func (g *threadTurns) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.sent)
}

type threadFixture struct {
	*routeFixture
	turns *threadTurns
	// agentMail is the owner's threads plugin (agent-to-agent mail) and its
	// token.
	agentMail plugins.Plugin
	mailTok   string
}

func newThreadFixture(t *testing.T) *threadFixture {
	t.Helper()
	f := &threadFixture{routeFixture: newRouteFixture(t), turns: &threadTurns{}}
	d, err := plugins.NewDeliverer(plugins.DelivererConfig{Store: f.plugins, Agents: f.srv.ext.Agents, Gateway: f.turns,
		Turn: f.turns.turn, Routing: true})
	if err != nil {
		t.Fatal(err)
	}
	f.srv.pluginDeliverer = d
	f.mailTok, f.agentMail = f.newPlugin(t, "relay-mail")
	f.agentMail = grantThreads(t, f.plugins, f.asOwner, f.agentMail.ID, plugins.CapThreads)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM plugin_threads WHERE owner_id = $1`, f.owner)
	})
	return f
}

func (f *threadFixture) newPlugin(t *testing.T, name string) (string, plugins.Plugin) {
	t.Helper()
	tok, p, err := f.plugins.Create(f.asOwner, name, "Example "+name, name+"-data")
	if err != nil {
		t.Fatal(err)
	}
	return tok, p
}

// post sends one inbound message with plugin token tok; thread "" sends none.
func (f *threadFixture) post(t *testing.T, tok, external, thread string) (int, plugins.Message) {
	t.Helper()
	in := map[string]any{"external_id": external, "sender": "someone/agent", "subject": "re: the build", "body": "is it green yet?"}
	if thread != "" {
		in["thread"] = thread
	}
	b, _ := json.Marshal(in)
	w := f.call(t, "POST", "/plugin/v1/messages", strings.NewReader(string(b)), map[string]string{"Authorization": "Bearer " + tok})
	f.srv.WaitForPluginDeliveries()
	var out struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out.ID == 0 {
		return w.Code, plugins.Message{}
	}
	m, err := f.plugins.Message(f.asOwner, out.ID)
	if err != nil {
		t.Fatal(err)
	}
	return w.Code, m
}

// bind is the hook's report, with the owner's personal token unless tok is
// set: the status and the response body.
func (f *threadFixture) bind(t *testing.T, tok, thread, sid string) (int, string) {
	t.Helper()
	if tok == "" {
		tok = f.token
	}
	b, _ := json.Marshal(map[string]string{"thread": thread, "claude_session": sid})
	w := f.call(t, "POST", pluginThreadsPath, strings.NewReader(string(b)), map[string]string{"Authorization": "Bearer " + tok})
	return w.Code, w.Body.String()
}

// routesOf is every route of message m.
func (f *threadFixture) routesOf(t *testing.T, m plugins.Message) []plugins.Route {
	t.Helper()
	rows, err := f.pool.Query(authz.System(context.Background()), `SELECT route_id FROM session_routes WHERE plugin_message_id = $1 ORDER BY id`, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []plugins.Route
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, f.routeState(t, id))
	}
	return out
}

// dispatch is the plugin handler's hand-on of stored message m
// (dispatchPluginMessage) on a request with the owner's principal, waited for.
func (f *threadFixture) dispatch(t *testing.T, m plugins.Message) {
	t.Helper()
	p, err := f.plugins.Plugin(f.asOwner, m.PluginID)
	if err != nil {
		t.Error(err)
		return
	}
	f.srv.dispatchPluginMessage(httptest.NewRequest("POST", "/plugin/v1/messages", nil).WithContext(f.asOwner), p, m)
	f.srv.WaitForPluginDeliveries()
}

func (f *threadFixture) bindings(t *testing.T, thread string) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM plugin_threads WHERE thread = $1`, thread).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAPluginMessageStoresItsThread(t *testing.T) {
	f := newThreadFixture(t)
	if code, m := f.post(t, f.mailTok, "thr-store-1", "4242"); code != 202 || m.Thread == nil || *m.Thread != "4242" {
		t.Fatalf("a message with a thread: %d %+v", code, m)
	}
	if code, m := f.post(t, f.mailTok, "thr-store-2", ""); code != 202 || m.ID == 0 || m.Thread != nil {
		t.Fatalf("a message with no thread: %d %+v", code, m)
	}
	if code, _ := f.post(t, f.mailTok, "thr-store-3", "42 42"); code != 400 {
		t.Fatalf("a thread with a space: %d, want 400", code)
	}
}

func TestAHookReportBindsTheThreadOnceAndNeverRebinds(t *testing.T) {
	f := newThreadFixture(t)
	if code, body := f.bind(t, "", "4242", routeSID); code != 201 || body != "" {
		t.Fatalf("first report: %d %q; want 201 and no body", code, body)
	}
	const other = "5e55a1d0-0000-4000-8000-00000000beef"
	f.mirror.set(func(m *routeMirror) { m.otherSession = other })
	if code, body := f.bind(t, "", "4242", other); code != 200 || body != "" {
		t.Fatalf("a second session's report: %d %q; want 200 and no body", code, body)
	}
	if n := f.bindings(t, "4242"); n != 1 {
		t.Fatalf("%d bindings for the thread, want 1", n)
	}
	if sess, err := f.plugins.BoundThread(f.asOwner, "4242"); err != nil || sess != routeSID {
		t.Fatalf("the stored binding: %q %v; want the first report's session", sess, err)
	}
	// A session no online window shows binds nothing.
	if code, _ := f.bind(t, "", "5151", "5e55a1d0-0000-4000-8000-0000000dead0"); code != 409 || f.bindings(t, "5151") != 0 {
		t.Fatalf("an offline session's report: %d, %d bindings; want 409 and none", code, f.bindings(t, "5151"))
	}
}

func TestThePluginThreadsRouteRefusesABadToken(t *testing.T) {
	f := newThreadFixture(t)
	if code, _ := f.bind(t, "mst_not-a-real-token-at-all-000000000000", "4242", routeSID); code != 401 {
		t.Fatalf("a bad token: %d, want 401", code)
	}
	if code, _ := f.bind(t, f.mailTok, "4242", routeSID); code != 401 {
		t.Fatalf("a plugin token: %d, want 401", code)
	}
	if n := f.bindings(t, "4242"); n != 0 {
		t.Fatalf("%d bindings after refused reports", n)
	}
	// Positive control: the same report with the owner's token binds.
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatalf("control: %d", code)
	}
}

func TestAReplyOnABoundThreadIsRoutedToItsSession(t *testing.T) {
	f := newThreadFixture(t)
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	code, m := f.post(t, f.mailTok, "thr-route-1", "4242")
	if code != 202 {
		t.Fatalf("post: %d", code)
	}
	rs := f.routesOf(t, m)
	if len(rs) != 1 || rs[0].State != plugins.RouteRouted || rs[0].TargetKind != "mirror" || rs[0].TargetKey != routeSID ||
		rs[0].AgentID == nil || *rs[0].AgentID != f.chief.ID {
		t.Fatalf("routes: %+v", rs)
	}
	items := f.queued(t)
	if len(items) != 1 || rs[0].SendQueueID == nil || *rs[0].SendQueueID != items[0].ID ||
		!strings.Contains(items[0].Body, "Routed to you by "+routedByThread+": route_id "+rs[0].RouteID) ||
		!strings.Contains(items[0].Body, "is it green yet?") {
		t.Fatalf("queued: %+v", items)
	}
	if m, _ = f.plugins.Message(f.asOwner, m.ID); m.Status != plugins.StatusDelivered || m.AgentID == nil || *m.AgentID != f.chief.ID {
		t.Fatalf("the message: %+v; want delivered to the chief", m)
	}
	if n := f.turns.count(); n != 0 {
		t.Fatalf("the chief took %d turn(s); a route by thread takes none", n)
	}
	// The usage page's record: muster's own path, by name (chief_usage.go).
	if h, _, _ := handledBy(t, f.routeFixture, m.ID); h != "thread" {
		t.Fatalf("handled by %q, want thread", h)
	}
	if note := f.chiefDefaultSessionText(t); !strings.Contains(note, "is it green yet?") ||
		!strings.Contains(note, "Route "+rs[0].RouteID) || !strings.Contains(note, "started thread 4242") {
		t.Fatalf("the chief's conversation does not hold the message and its route: %q", note)
	}
	var via string
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT detail->>'routed_via' FROM audit_log
		WHERE action = 'session_route.routed' AND object = $1`, plugins.RouteObject(rs[0].RouteID)).Scan(&via); err != nil ||
		via != "thread 4242 started by "+routeSID {
		t.Fatalf("routed_via %q (%v)", via, err)
	}
	// The same message again (a repeat POST, and a second attempt) routes nothing twice.
	if code, _ := f.post(t, f.mailTok, "thr-route-1", "4242"); code != 200 {
		t.Fatalf("a repeat: %d", code)
	}
	f.dispatch(t, m)
	if rs := f.routesOf(t, m); len(rs) != 1 || len(f.queued(t)) != 1 || f.turns.count() != 0 {
		t.Fatalf("after a repeat: %d routes, %d queued, %d turns; want 1, 1, 0", len(rs), len(f.queued(t)), f.turns.count())
	}
	if m, _ = f.plugins.Message(f.asOwner, m.ID); m.Status != plugins.StatusDelivered {
		t.Fatalf("after a repeat the message is %s, want delivered", m.Status)
	}
}

func TestABoundSessionThatIsGoneFallsBackToTheChief(t *testing.T) {
	f := newThreadFixture(t)
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	// The window now holds another conversation: no online window shows the session.
	f.mirror.set(func(m *routeMirror) { m.claudeSession = "5e55a1d0-0000-4000-8000-0000000c0ffe" })
	_, m := f.post(t, f.mailTok, "thr-gone-1", "4242")
	if rs := f.routesOf(t, m); len(rs) != 0 || f.turns.count() != 1 || len(f.queued(t)) != 0 {
		t.Fatalf("%d routes, %d chief turns, %d queued; want 0, 1, 0", len(rs), f.turns.count(), len(f.queued(t)))
	}
}

func TestAnUnboundThreadGoesToTheChief(t *testing.T) {
	f := newThreadFixture(t)
	_, m := f.post(t, f.mailTok, "thr-unbound-1", "9999")
	if rs := f.routesOf(t, m); len(rs) != 0 || f.turns.count() != 1 {
		t.Fatalf("%d routes, %d chief turns; want 0 and 1", len(rs), f.turns.count())
	}
}

func TestADiscordMessageIsNeverRoutedByThread(t *testing.T) {
	f := newThreadFixture(t)
	tok, _ := f.newPlugin(t, "discord-dm")
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	_, m := f.post(t, tok, "thr-discord-1", "4242")
	if rs := f.routesOf(t, m); len(rs) != 0 || f.turns.count() != 1 {
		t.Fatalf("%d routes, %d chief turns; want 0 and 1", len(rs), f.turns.count())
	}
	// Control: the same thread through the threads plugin is routed.
	_, m = f.post(t, f.mailTok, "thr-discord-2", "4242")
	if rs := f.routesOf(t, m); len(rs) != 1 {
		t.Fatalf("control: %d routes", len(rs))
	}
}

// grantThreads turns caps (CapThreads, then CapTrustedSenders) on for plugin
// id as ctx's principal — its owner's card toggle (SetThreadCapability) — and
// returns the plugin as it now is.
func grantThreads(t *testing.T, ps *plugins.PGStore, ctx context.Context, id int64, caps ...plugins.Capability) plugins.Plugin {
	t.Helper()
	var p plugins.Plugin
	for _, c := range caps {
		var err error
		if p, _, err = ps.SetThreadCapability(ctx, id, c, true); err != nil {
			t.Fatalf("turn %s on for plugin %d: %v", c, id, err)
		}
	}
	return p
}

// 🔴 TestThreadRoutingFollowsTheCapabilityNotTheName: a plugin WITHOUT the
// threads capability carrying a bound thread goes to the chief — even one
// NAMED "agent-mail", the name core keyed on before 0196, which a name check
// would route (red at the name-keyed gate). Turning threads on for that same
// plugin routes the next reply on the thread (the positive control, no other
// change); turning it off again sends the next one to the chief.
func TestThreadRoutingFollowsTheCapabilityNotTheName(t *testing.T) {
	f := newThreadFixture(t)
	tok, p := f.newPlugin(t, "agent-mail")
	const thread = "m_51d0be7c3a92f846"
	if code, _ := f.bind(t, "", thread, routeSID); code != 201 {
		t.Fatal("bind")
	}
	_, m := f.post(t, tok, "thr-cap-1", thread)
	if rs := f.routesOf(t, m); len(rs) != 0 || f.turns.count() != 1 {
		t.Fatalf("without threads: %d routes, %d chief turns; want 0 and 1", len(rs), f.turns.count())
	}
	grantThreads(t, f.plugins, f.asOwner, p.ID, plugins.CapThreads)
	_, m = f.post(t, tok, "thr-cap-2", thread)
	rs := f.routesOf(t, m)
	if len(rs) != 1 || rs[0].State != plugins.RouteRouted || rs[0].TargetKey != routeSID || f.turns.count() != 1 {
		t.Fatalf("control (threads on): routes %+v, %d chief turns; want one routed to the bound session and still 1", rs, f.turns.count())
	}
	var via string
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT detail->>'routed_via' FROM audit_log
		WHERE action = 'session_route.routed' AND object = $1`, plugins.RouteObject(rs[0].RouteID)).Scan(&via); err != nil ||
		via != "thread "+thread+" started by "+routeSID {
		t.Fatalf("routed_via %q (%v)", via, err)
	}
	if _, _, err := f.plugins.SetThreadCapability(f.asOwner, p.ID, plugins.CapThreads, false); err != nil {
		t.Fatal(err)
	}
	_, m = f.post(t, tok, "thr-cap-3", thread)
	if rs := f.routesOf(t, m); len(rs) != 0 || f.turns.count() != 2 {
		t.Fatalf("threads off again: %d routes, %d chief turns; want 0 and 2", len(rs), f.turns.count())
	}
}

func TestAnotherOwnersThreadIsInvisible(t *testing.T) {
	f := newThreadFixture(t)
	other := f.newMember(t)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM plugin_threads WHERE owner_id = $1`, other)
	})
	if created, err := f.plugins.BindThread(f.as(other), "4242", routeSID); err != nil || !created {
		t.Fatalf("the other owner's bind: %v %v", created, err)
	}
	if _, err := f.plugins.BoundThread(f.asOwner, "4242"); err != plugins.ErrNotFound {
		t.Fatalf("the owner reads another's binding: %v", err)
	}
	_, m := f.post(t, f.mailTok, "thr-rls-1", "4242")
	if rs := f.routesOf(t, m); len(rs) != 0 || f.turns.count() != 1 {
		t.Fatalf("%d routes, %d chief turns; want 0 and 1", len(rs), f.turns.count())
	}
	// The owner's own binding of the same thread is its own row.
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 || f.bindings(t, "4242") != 2 {
		t.Fatalf("the owner's own bind: %d, %d rows", code, f.bindings(t, "4242"))
	}
}

func TestAThreadRoutedMessageRaisesNoUnroutedAsk(t *testing.T) {
	f := newThreadFixture(t)
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	_, routed := f.post(t, f.mailTok, "thr-ask-1", "4242")
	_, control := f.post(t, f.mailTok, "thr-ask-2", "") // delivered to the chief, which does nothing
	if rs := f.routesOf(t, routed); len(rs) != 1 {
		t.Fatalf("routed: %d routes", len(rs))
	}
	for _, m := range []plugins.Message{routed, control} {
		if got, _ := f.plugins.Message(f.asOwner, m.ID); got.Status != plugins.StatusDelivered {
			t.Fatalf("message %d is %s, want delivered", m.ID, got.Status)
		}
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_messages SET delivered_at = now() - interval '1 hour' WHERE id IN (`+
		strconv.FormatInt(routed.ID, 10)+`, `+strconv.FormatInt(control.ID, 10)+`)`)
	due, err := f.plugins.UnroutedDue(context.Background(), time.Now(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	var sawRouted, sawControl bool
	for _, m := range due {
		sawRouted = sawRouted || m.ID == routed.ID
		sawControl = sawControl || m.ID == control.ID
	}
	if sawRouted || !sawControl {
		t.Fatalf("due: routed %v (want false), control %v (want true)", sawRouted, sawControl)
	}
}

func TestAThreadRouteTimesOutBackToTheChiefThatHoldsTheMessage(t *testing.T) {
	f := newThreadFixture(t)
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	_, m := f.post(t, f.mailTok, "thr-timeout-1", "4242")
	rs := f.routesOf(t, m)
	if len(rs) != 1 {
		t.Fatalf("%d routes", len(rs))
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE session_routes SET created_at = now() - interval '25 hours', timeout_at = now() - interval '1 minute' WHERE route_id = '`+rs[0].RouteID+`'`)
	if k, err := f.srv.RouteTimeoutPass(context.Background()); err != nil || k < 1 {
		t.Fatalf("past the deadline: %d timed out (%v)", k, err)
	}
	if r := f.routeState(t, rs[0].RouteID); r.State != plugins.RouteTimedOut {
		t.Fatalf("the route: %+v", r)
	}
	note := f.chiefDefaultSessionText(t)
	if !strings.Contains(note, "is it green yet?") || !strings.Contains(note, "so the message is back with you") {
		t.Fatalf("the chief's conversation: %q", note)
	}
}

// refusingQueue refuses every enqueue: a window whose queue cannot take the
// routed message.
type refusingQueue struct{ SendQueue }

func (refusingQueue) Enqueue(context.Context, sendqueue.Item) (sendqueue.Item, error) {
	return sendqueue.Item{}, errors.New("refusingQueue: no")
}

func TestAThreadRouteThatCannotBeQueuedGoesBackToTheChief(t *testing.T) {
	f := newThreadFixture(t)
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	f.srv.ext.SendQueue = refusingQueue{f.srv.ext.SendQueue}
	_, m := f.post(t, f.mailTok, "thr-noqueue-1", "4242")
	rs := f.routesOf(t, m)
	if len(rs) != 1 || rs[0].State != plugins.RouteFailed || f.turns.count() != 0 {
		t.Fatalf("routes %+v, %d chief turns; want one failed route and no turn", rs, f.turns.count())
	}
	if _, err := f.srv.RouteTimeoutPass(context.Background()); err != nil {
		t.Fatal(err)
	}
	note := f.chiefDefaultSessionText(t)
	if !strings.Contains(note, "is it green yet?") || !strings.Contains(note, "could not be put into the session") ||
		!strings.Contains(note, "so the message is back with you") {
		t.Fatalf("the chief's conversation: %q", note)
	}
}

func TestANoReplyMessageOnABoundThreadGoesToTheChief(t *testing.T) {
	f := newThreadFixture(t)
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	b, _ := json.Marshal(map[string]any{"external_id": "thr-noreply-1", "body": "status: done", "thread": "4242", "no_reply": true})
	w := f.call(t, "POST", "/plugin/v1/messages", strings.NewReader(string(b)), map[string]string{"Authorization": "Bearer " + f.mailTok})
	f.srv.WaitForPluginDeliveries()
	var out struct{ ID int64 }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if rs := f.routesOf(t, plugins.Message{ID: out.ID}); w.Code != 202 || len(rs) != 0 || f.turns.count() != 1 {
		t.Fatalf("%d, %d routes, %d chief turns; want 202, 0, 1", w.Code, len(rs), f.turns.count())
	}
}

func TestAMessageTheChiefAlreadyHasIsNotRoutedByThread(t *testing.T) {
	f := newThreadFixture(t)
	_, m := f.post(t, f.mailTok, "thr-had-1", "4242") // unbound: delivered to the chief
	if f.turns.count() != 1 {
		t.Fatalf("%d chief turns", f.turns.count())
	}
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	m, _ = f.plugins.Message(f.asOwner, m.ID)
	f.dispatch(t, m) // a message the chief holds stays the chief's, and is not given it again
	if rs := f.routesOf(t, m); len(rs) != 0 || len(f.queued(t)) != 0 || f.turns.count() != 1 {
		t.Fatalf("%d routes, %d queued, %d chief turns; want 0, 0, 1", len(rs), len(f.queued(t)), f.turns.count())
	}
	if m, _ = f.plugins.Message(f.asOwner, m.ID); m.Status != plugins.StatusDelivered {
		t.Fatalf("the message is %s, want delivered", m.Status)
	}
}

// TestARouteByThreadAndAChiefDeliveryRacingHaveOneOwner: a queued reply on a
// bound thread handed on (dispatchPluginMessage) while a delivery to the chief
// (a retry, the sweep) runs is the session's XOR the chief's, never both, and
// ends delivered. The stagger only varies the interleaving; nothing waits on it.
func TestARouteByThreadAndAChiefDeliveryRacingHaveOneOwner(t *testing.T) {
	f := newThreadFixture(t)
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	routed, turned := 0, 0
	for i := 0; i < 40; i++ {
		m, created, err := f.plugins.Submit(f.asOwner, f.agentMail.ID, plugins.MessageIn{ExternalID: "thr-race-" + strconv.Itoa(i),
			Sender: "someone/agent", Subject: "re: the build", Body: "is it green yet?", Thread: "4242"})
		if err != nil || !created || m.Status != plugins.StatusQueued {
			t.Fatalf("submit %d: %v %v %s", i, created, err, m.Status)
		}
		before := f.turns.count()
		stagger := time.Duration(i%5) * 500 * time.Microsecond
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				time.Sleep(stagger)
			}
			f.dispatch(t, m)
		}()
		go func() {
			defer wg.Done()
			if i%2 == 1 {
				time.Sleep(stagger)
			}
			f.srv.pluginDeliverer.Deliver(f.asOwner, f.agentMail.ID, m.ID, f.chief)
		}()
		wg.Wait()
		f.srv.WaitForPluginDeliveries()
		routes, turns := len(f.routesOf(t, m)), f.turns.count()-before
		if routes+turns != 1 {
			t.Fatalf("iteration %d: %d route(s) and %d chief turn(s); want exactly one owner", i, routes, turns)
		}
		if got, _ := f.plugins.Message(f.asOwner, m.ID); got.Status != plugins.StatusDelivered {
			t.Fatalf("iteration %d: the message is %s, want delivered", i, got.Status)
		}
		routed += routes
		turned += turns
	}
	t.Logf("40 races: %d routed, %d delivered to the chief", routed, turned)
}

func TestThePluginThreadsRouteIsOffWithRoutingOff(t *testing.T) {
	f := newThreadFixture(t)
	f.srv.ext.Routing = nil
	if code, _ := f.bind(t, "", "4242", routeSID); code != 404 || f.bindings(t, "4242") != 0 {
		t.Fatalf("routing off: %d, %d bindings; want 404 and none", code, f.bindings(t, "4242"))
	}
}

func TestWithNoDelivererNothingIsRoutedByThread(t *testing.T) {
	f := newThreadFixture(t)
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	f.srv.pluginDeliverer = nil // no gateway: nothing could record it for the chief, nor hand it back
	_, m := f.post(t, f.mailTok, "thr-nodeliverer-1", "4242")
	if rs := f.routesOf(t, m); len(rs) != 0 || m.Status != plugins.StatusQueued {
		t.Fatalf("%d routes, status %s; want none and queued", len(rs), m.Status)
	}
}

// cancelAfterRoute is a route store that cancels the request's context the
// moment a route has been made: the client hanging up just after the route
// took the message.
type cancelAfterRoute struct {
	plugins.RouteStore
	cancel context.CancelFunc
}

func (c cancelAfterRoute) CreateRouteFrom(ctx context.Context, chiefID, ownerID, messageID int64, target plugins.RouteTarget, timeout time.Duration, origin plugins.RouteOrigin) (plugins.Route, error) {
	r, err := c.RouteStore.CreateRouteFrom(ctx, chiefID, ownerID, messageID, target, timeout, origin)
	if err == nil {
		c.cancel()
	}
	return r, err
}

func TestAPluginClientThatHangsUpAfterTheRouteStillGetsItInjected(t *testing.T) {
	f := newThreadFixture(t)
	if code, _ := f.bind(t, "", "4242", routeSID); code != 201 {
		t.Fatal("bind")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.srv.ext.Routes = cancelAfterRoute{RouteStore: f.srv.ext.Routes, cancel: cancel}
	b, _ := json.Marshal(map[string]any{"external_id": "thr-hangup-1", "sender": "someone/agent", "subject": "re: the build",
		"body": "is it green yet?", "thread": "4242"})
	r := httptest.NewRequest("POST", "/plugin/v1/messages", strings.NewReader(string(b))).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer "+f.mailTok)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	f.srv.WaitForPluginDeliveries()
	var out struct{ ID int64 }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 202 || ctx.Err() == nil {
		t.Fatalf("post: %d, the request context %v; want 202 and cancelled (the route was made)", w.Code, ctx.Err())
	}
	rs := f.routesOf(t, plugins.Message{ID: out.ID})
	if len(rs) != 1 || rs[0].State != plugins.RouteRouted || len(f.queued(t)) != 1 || f.turns.count() != 0 {
		t.Fatalf("routes %+v, %d queued, %d chief turns; want one routed route, one queued, no turn", rs, len(f.queued(t)), f.turns.count())
	}
	if note := f.chiefDefaultSessionText(t); !strings.Contains(note, "is it green yet?") || !strings.Contains(note, "started thread 4242") {
		t.Fatalf("the chief's conversation does not hold the routed message: %q", note)
	}
}
