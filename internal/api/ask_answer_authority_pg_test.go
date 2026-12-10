package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE OWNER'S ANSWER TO A CARD THAT PROPOSED AN ACTION (ask_answer_authority.go),
// through the real server against a real Postgres: the chief asks with
// ask_owner and names what it proposes; the owner answers on the Attention
// view or their phone; muster delivers the answer as a turn of the chief (the
// real deliverAnswer, its claim, its marker, ccd's accept); in THAT turn the
// chief calls route_to_session / agent_dispatch with owner_asked: true.
//
// The literal sentences below are typed here, not read from the
// implementation's constants, where a test pins a contract.
// ---------------------------------------------------------------------------

// The approving option and a declining one, as the chief labels them.
const (
	approveRoute = "Yes, route it"
	approveStart = "Yes, start it"
	askDecline   = "No"
	relayedIdea  = "Please add a retry log line to the changelog job."
)

// Refusal fragments, as the chief reads them.
const (
	wantOtherAction  = "the answer this turn delivers approved a different action"
	wantNotOwner     = "the answer this turn delivers was not given by your owner"
	wantStaleAnswer  = "the answer this turn delivers was given on a sign-in older than the step-up"
	wantNoTurnRoute  = "owner_asked: you are not answering a message your owner typed in your muster chat right now, so muster cannot route text in their name"
	wantNoTurnStart  = "owner_asked: you are not answering a message your owner typed in your muster chat right now"
	refusedNotOwners = `"refused":"not_owners_turn"`
)

// answerTurnPod is the chief's runtime for these tests: ccd that accepts each
// turn in the owner's lane (agents.MarkTurnAccepted — what ccd's 103 does),
// then runs the chief's calls in that turn (during), as the chief's CLI makes
// them over MCP while the turn is in flight. Its CLIs are podLanes'.
type answerTurnPod struct {
	*podLanes
	mu     sync.Mutex
	during func()
	texts  []string
}

func (p *answerTurnPod) run(ctx context.Context, m string) (string, error) {
	agents.MarkTurnAccepted(ctx, agents.TurnAcceptance{Lane: ownerLane})
	p.mu.Lock()
	p.texts = append(p.texts, m)
	f := p.during
	p.mu.Unlock()
	if f != nil {
		f()
	}
	return "On it.", nil
}

func (p *answerTurnPod) Chat(ctx context.Context, _ agents.Agent, _, m string, _ func(string)) (string, error) {
	return p.run(ctx, m)
}

func (p *answerTurnPod) ChatWithTools(ctx context.Context, _ agents.Agent, _, _, m string, _ []agents.ToolDef, _ agents.ToolDispatch, _ agents.StreamEmit) (string, error) {
	return p.run(ctx, m)
}

// inTurn sets the chief's calls for the next delivered turn; each result is
// recorded (no t inside: the delivery runs on its own goroutine).
func (p *answerTurnPod) inTurn(calls ...func() string) *[]string {
	out := &[]string{}
	var mu sync.Mutex
	p.mu.Lock()
	p.during = func() {
		for _, c := range calls {
			r := c()
			mu.Lock()
			*out = append(*out, r)
			mu.Unlock()
		}
	}
	p.mu.Unlock()
	return out
}

func (p *answerTurnPod) taken() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.texts...)
}

// armForAnswers gives srv the pod as its runtime, an attention store, no
// delivery grace, and a fake terminal: what a delivered answer turn needs.
func armForAnswers(t *testing.T, srv *Server, pool attention.Store, lanes *podLanes) *answerTurnPod {
	t.Helper()
	pod := &answerTurnPod{podLanes: lanes}
	srv.ext.Gateway, srv.ext.Provisioner = pod, newFakeTerminal()
	if srv.ext.Attention == nil {
		srv.ext.Attention = pool
	}
	if srv.answerTurn == nil {
		t.Fatal("control: the server has no delivery runner (a gateway was not wired at UseExtensions)")
	}
	zero := time.Duration(0)
	srv.attention.graceOverride = &zero
	return pod
}

// askOwnerProposing raises an ask_owner card as chief, proposing proposes
// (nil: none), with options; it returns the stored ask's id.
func askOwnerProposing(t *testing.T, srv *Server, ctx context.Context, chief agents.Agent, question string, proposes map[string]any, options ...string) int64 {
	t.Helper()
	opts := make([]map[string]any, 0, len(options))
	for _, o := range options {
		opts = append(opts, map[string]any{"label": o})
	}
	args := map[string]any{"question": question, "options": opts}
	if proposes != nil {
		args["proposes"] = proposes
	}
	raw, _ := json.Marshal(args)
	out := srv.dispatchAgentTool(ctx, chief, askOwnerTool, string(raw))
	id, ok := ui.ReadOwnerCardResult(out)
	if !ok || id <= 0 {
		t.Fatalf("ask_owner stored no card: %s", out)
	}
	return id
}

// answerVia answers card id as owner through door via (fresh: a sign-in
// inside the step-up window), the one answer path every door takes.
func answerVia(t *testing.T, srv *Server, owner int64, via authz.Via, fresh bool, id int64, answer string) {
	t.Helper()
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: owner, Role: authz.RoleMember, Via: via})
	if fresh {
		ctx = stepup.WithAuthTime(ctx, time.Now())
	}
	if _, err := srv.answerAskFrom(ctx, id, answer, attention.AnswerSource{}); err != nil {
		t.Fatalf("answer %d %q via %s: %v", id, answer, via, err)
	}
}

// delivered waits for the answer deliveries this server started and checks
// ask id's was delivered.
func delivered(t *testing.T, srv *Server, ctx context.Context, id int64) attention.Ask {
	t.Helper()
	srv.WaitForAttentionDeliveries()
	a, err := srv.ext.Attention.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if a.Delivery != attention.DeliveryDelivered {
		t.Fatalf("ask %d's delivery is %q (%s), want delivered", id, a.Delivery, a.DeliveryDetail)
	}
	return a
}

// newAnswerRouteFixture is the request-route fixture armed for delivered answers.
func newAnswerRouteFixture(t *testing.T) (*routeFixture, *answerTurnPod) {
	t.Helper()
	f, lanes := newRequestRouteFixture(t, false)
	f.withRouteReply(t)
	pod := armForAnswers(t, f.srv, attention.NewPG(f.pool), lanes)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE agent_id = $1`, f.chief.ID)
	})
	return f, pod
}

// routeCall is the chief's route_to_session {text, subject, owner_asked}.
func (f *routeFixture) routeCall(sub string) func() string {
	return func() string {
		raw, _ := json.Marshal(requestArgs(relayedIdea, sub))
		return f.srv.dispatchAgentTool(f.asOwner, f.chief, routeToSessionToolName, string(raw))
	}
}

func routeProposal(sub string) map[string]any {
	return map[string]any{"approve": approveRoute, "tool": "route_to_session", "subject": sub}
}

// mustRoute: text is a routed request route whose owner row is row.
func mustRoute(t *testing.T, text string, row int64) string {
	t.Helper()
	var res struct {
		RouteID        string `json:"route_id"`
		State          string `json:"state"`
		OwnerMessageID int64  `json:"owner_message_id"`
	}
	if err := json.Unmarshal([]byte(text), &res); err != nil || res.State != "routed" || !plugins.ValidRouteID(res.RouteID) ||
		(row > 0 && res.OwnerMessageID != row) {
		t.Fatalf("the route was not made on the owner's say-so (want owner row %d): %s", row, text)
	}
	return res.RouteID
}

// mustRefuseRoute: text is route_to_session's not_owners_turn refusal carrying want.
func mustRefuseRoute(t *testing.T, what, text, want string) {
	t.Helper()
	if !strings.Contains(text, refusedNotOwners) || !strings.Contains(text, want) {
		t.Errorf("%s: %s\nwant a not_owners_turn refusal carrying %q", what, text, want)
	}
}

// deliveredRow is the chief's chat row holding ask id's delivered answer.
func deliveredRow(t *testing.T, pool interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, ctx context.Context, chief, id int64) int64 {
	t.Helper()
	var row int64
	if err := pool.QueryRow(ctx, `SELECT id FROM chat_messages WHERE agent_id = $1 AND role = 'user' AND content LIKE $2 ORDER BY id DESC LIMIT 1`,
		chief, "muster: your owner answered attention #"+strconv.FormatInt(id, 10)+",%").Scan(&row); err != nil {
		t.Fatalf("the delivered answer's row: %v", err)
	}
	return row
}

// (a) + (f) for a route: the owner's answer approving ask A, from the
// Attention view or from the phone, delivered in that turn, routes exactly
// what A proposed; the route names muster's row of the answer, and the paste
// quotes the owner's answer beside the chief's relay. The chat tap (the
// owner's next TYPED message) routes it too.
//
// 🔴 RED on origin/main (the card's proposes stripped, which main has no
// field for): every door is refused not_owners_turn.
func TestTheOwnersAnswerRoutesExactlyWhatTheCardProposed(t *testing.T) {
	for _, door := range []string{"attention-view", "phone", "chat-tap"} {
		t.Run(door, func(t *testing.T) {
			f, pod := newAnswerRouteFixture(t)
			sub := "mirror:" + routeSID
			id := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Route your changelog idea to the changelog session?",
				routeProposal(sub), approveRoute, askDecline)
			if door == "chat-tap" {
				// A tap in the chat is the owner's next typed message (ui/owner_ask.go):
				// the typed turn, unchanged.
				f.typed(t, f.owner, approveRoute)
				mustRoute(t, f.routeCall(sub)(), 0)
				return
			}
			via := map[string]authz.Via{"attention-view": authz.ViaSession, "phone": authz.ViaDevice}[door]
			got := pod.inTurn(f.routeCall(sub))
			answerVia(t, f.srv, f.owner, via, true, id, approveRoute)
			a := delivered(t, f.srv, f.asOwner, id)
			if len(*got) != 1 {
				t.Fatalf("the delivered turn made %d calls (turns taken: %d)", len(*got), len(pod.taken()))
			}
			row := deliveredRow(t, f.pool, f.asOwner, f.chief.ID, id)
			routeID := mustRoute(t, (*got)[0], row)
			r := f.routeState(t, routeID)
			if r.RequestMessageID != row || r.RequestText != relayedIdea {
				t.Fatalf("the route row: %+v (want owner row %d)", r, row)
			}
			items := f.queued(t)
			if len(items) != 1 {
				t.Fatalf("queued %d items, want the one route", len(items))
			}
			for _, w := range []string{"relaying a request your owner approved by answering its question (attention #" + strconv.FormatInt(id, 10) + ")",
				"|   your owner answered: " + approveRoute, "|   body: " + relayedIdea} {
				if !strings.Contains(items[0].Body, w) {
					t.Errorf("the paste lacks %q:\n%s", w, items[0].Body)
				}
			}
			// The delivered text is stored once (before the turn, not again after).
			var n int
			if err := f.pool.QueryRow(f.asOwner, `SELECT count(*) FROM chat_messages WHERE agent_id = $1 AND content LIKE $2`,
				f.chief.ID, "muster: your owner answered attention #"+strconv.FormatInt(id, 10)+",%").Scan(&n); err != nil || n != 1 {
				t.Errorf("the delivered answer is stored %d times (%v), want once", n, err)
			}
			if !strings.HasPrefix(a.Question, `muster: answering "`+approveRoute+`" lets your chief send your request to session `+sub+` (route_to_session), once, in the turn that delivers your answer; any other answer lets it do nothing.`) {
				t.Errorf("the stored question does not open with muster's line naming the proposal:\n%s", a.Question)
			}
		})
	}
}

// (b) + (c) for a route: the same delivered answer does NOT authorise a route
// to another session, nor one of another ask's proposal (ask B, approved too)
// — and once the delivered turn is over, the exact proposed route is refused
// in any later turn, including the turn delivering a later answer of "No".
func TestTheOwnersAnswerAuthorisesNothingElseAndNotLater(t *testing.T) {
	f, pod := newAnswerRouteFixture(t)
	s1, s2 := "mirror:"+routeSID, "mirror:"+otherRouteSID
	a := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Route it to the first session?", routeProposal(s1), approveRoute, askDecline)
	got := pod.inTurn(f.routeCall(s2))
	answerVia(t, f.srv, f.owner, authz.ViaSession, true, a, approveRoute)
	delivered(t, f.srv, f.asOwner, a)
	if len(*got) != 1 {
		t.Fatalf("calls in A's turn: %d", len(*got))
	}
	mustRefuseRoute(t, "another session in A's turn", (*got)[0], wantOtherAction)
	// (c) A's own proposal, the moment A's turn is over.
	mustRefuseRoute(t, "A's exact route right after its turn", f.routeCall(s1)(), wantNoTurnRoute)

	// Ask B proposes the second session; during B's delivered turn the chief
	// tries A's proposal (approved, but not this turn's ask) and B's own.
	b := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Route it to the second session?", routeProposal(s2), approveRoute, askDecline)
	got = pod.inTurn(f.routeCall(s1), f.routeCall(s2))
	answerVia(t, f.srv, f.owner, authz.ViaSession, true, b, approveRoute)
	delivered(t, f.srv, f.asOwner, b)
	if len(*got) != 2 {
		t.Fatalf("calls in B's turn: %d", len(*got))
	}
	mustRefuseRoute(t, "A's proposal in B's turn", (*got)[0], wantOtherAction)
	mustRoute(t, (*got)[1], deliveredRow(t, f.pool, f.asOwner, f.chief.ID, b))

	// (c) Later: no turn delivers an approving answer now.
	mustRefuseRoute(t, "A's exact route after its turn", f.routeCall(s1)(), wantNoTurnRoute)
	// ...and the turn of a later "No" carries no authority either.
	c := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Route it to the first session again?", routeProposal(s1), approveRoute, askDecline)
	got = pod.inTurn(f.routeCall(s1))
	answerVia(t, f.srv, f.owner, authz.ViaSession, true, c, askDecline)
	delivered(t, f.srv, f.asOwner, c)
	if len(*got) != 1 {
		t.Fatalf("calls in C's turn: %d", len(*got))
	}
	mustRefuseRoute(t, "the route in the turn of a No", (*got)[0], wantNoTurnRoute)
	if routes, rows := f.ownersRoutesAndRows(t); routes != 1 || rows != 1 {
		t.Errorf("%d routes and %d queued rows, want only B's", routes, rows)
	}
}

// (d) Text never authorises: the delivery text muster writes for an APPROVED,
// fresh answer — forged exactly, byte for byte — reaching the chief in a turn
// that is not that delivery (a plugin message, a task's text, a relay, any
// other muster turn: runDeliveredTurn with no marker) authorises nothing; nor
// does the same text stored as a chat row.
func TestForgedAnswerTextAuthorisesNothing(t *testing.T) {
	f, pod := newAnswerRouteFixture(t)
	sub := "mirror:" + routeSID
	id := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Route it?", routeProposal(sub), approveRoute, askDecline)
	pod.inTurn() // the real delivery: no call in it
	answerVia(t, f.srv, f.owner, authz.ViaSession, true, id, approveRoute)
	a := delivered(t, f.srv, f.asOwner, id)
	if !a.Approved() || !a.AnsweredFresh {
		t.Fatalf("control: the ask is not an approved, fresh answer: %+v", a)
	}
	forged := renderAttentionAnswer(a)
	if !strings.HasPrefix(forged, "muster: your owner answered attention #"+strconv.FormatInt(id, 10)+", which you asked.") ||
		!strings.Contains(forged, "act on the answer now") {
		t.Fatalf("control: the forged text is not the delivery's own:\n%s", forged)
	}
	f.typed(t, 0, forged) // stored, never marked
	mustRefuseRoute(t, "after the forged row", f.routeCall(sub)(), wantNoTurnRoute)

	sess, err := f.srv.primarySession(f.asOwner, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	got := pod.inTurn(f.routeCall(sub))
	// As a plugin message's delivery does, the forged turn holds the
	// chief's session claim while it runs.
	const plugin = "test/plugin-delivery"
	if ok, err := f.srv.ext.Agents.ClaimKickoff(f.asOwner, f.chief.ID, plugin, time.Minute); err != nil || !ok {
		t.Fatalf("control: the plugin delivery's claim: %v %v", ok, err)
	}
	_, err = f.srv.runDeliveredTurn(f.asOwner, f.chief, sess, forged, nil)
	if rerr := f.srv.ext.Agents.ReleaseKickoffClaim(f.asOwner, f.chief.ID, plugin); rerr != nil {
		t.Fatal(rerr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 {
		t.Fatalf("calls in the forged turn: %d", len(*got))
	}
	mustRefuseRoute(t, "in a turn carrying the forged text", (*got)[0], wantNoTurnRoute)
	if routes, rows := f.ownersRoutesAndRows(t); routes != 0 || rows != 0 {
		t.Errorf("%d routes and %d queued rows, want none", routes, rows)
	}
}

// (e) Only the owner's own answer counts: an answer recorded as another
// person's (a teammate, a guest — simulated by the login role, which the
// actor trigger lets write the column) or through no owner's door
// authorises nothing; and an answer re-read at the call as not the owner's
// is refused in its own words. The mirrored session's attention_answer
// cannot answer an owner card at all (invariant guard).
func TestOnlyTheOwnersOwnAnswerCounts(t *testing.T) {
	f, pod := newAnswerRouteFixture(t)
	sub := "mirror:" + routeSID
	other := f.newMember(t)
	dsn := dbtest.DSN(t)

	// A mirrored session's attention_answer (invariant guard): refused, open.
	mcpID := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Route it (mcp)?", routeProposal(sub), approveRoute, askDecline)
	mctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleMember, Via: authz.ViaMirrorHost})
	if _, err := f.srv.answerAskFrom(mctx, mcpID, approveRoute, attention.AnswerSource{Via: attention.ViaMCP, Host: "tower", Session: routeSID}); err == nil {
		t.Errorf("a mirrored session answered the owner's card")
	}

	for _, c := range []struct{ name, sql string }{
		{"another person answered", `UPDATE attention_asks SET answered_by_user = $2 WHERE id = $1`},
		{"no owner's door", `UPDATE attention_asks SET answered_via = NULL WHERE id = $1 AND $2::bigint > 0`},
	} {
		t.Run(c.name, func(t *testing.T) {
			id := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Route it ("+c.name+")?", routeProposal(sub), approveRoute, askDecline)
			// The answer is recorded, then rewritten before its delivery runs:
			// a held session claim leaves the background delivery queued.
			const hold = "test/answer-authority-hold"
			if ok, err := f.srv.ext.Agents.ClaimKickoff(f.asOwner, f.chief.ID, hold, time.Minute); err != nil || !ok {
				t.Fatalf("control: hold the chief's session claim: %v %v", ok, err)
			}
			answerVia(t, f.srv, f.owner, authz.ViaSession, true, id, approveRoute)
			f.srv.WaitForAttentionDeliveries()
			dbtest.OwnerExec(t, dsn, c.sql, id, other)
			if err := f.srv.ext.Agents.ReleaseKickoffClaim(f.asOwner, f.chief.ID, hold); err != nil {
				t.Fatal(err)
			}
			got := pod.inTurn(f.routeCall(sub))
			if r := f.srv.deliverAnswer(context.Background(), f.owner, id); r != answerDelivered {
				t.Fatalf("delivery: %s", r)
			}
			if len(*got) != 1 {
				t.Fatalf("calls: %d", len(*got))
			}
			mustRefuseRoute(t, c.name, (*got)[0], wantNoTurnRoute)
		})
	}

	// Re-read at the call: the marker is set for the owner's answer, and the
	// row then names another answerer.
	id := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Route it (re-read)?", routeProposal(sub), approveRoute, askDecline)
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	got := pod.inTurn(func() string {
		if _, err := conn.Exec(context.Background(), `UPDATE attention_asks SET answered_by_user = $2 WHERE id = $1`, id, other); err != nil {
			return "control failed: " + err.Error()
		}
		return f.routeCall(sub)()
	})
	answerVia(t, f.srv, f.owner, authz.ViaSession, true, id, approveRoute)
	delivered(t, f.srv, f.asOwner, id)
	if len(*got) != 1 {
		t.Fatalf("calls: %d", len(*got))
	}
	mustRefuseRoute(t, "the answerer re-read at the call", (*got)[0], wantNotOwner)
}

// (g) The typed path is unchanged: a route on the owner's typed turn passes
// with no card at all, and names the typed row (invariant guard: green on
// both sides).
func TestTheTypedTurnStillRoutes(t *testing.T) {
	f, _ := newAnswerRouteFixture(t)
	said := f.typed(t, f.owner, "Send this to the changelog session: "+relayedIdea)
	mustRoute(t, f.routeCall("mirror:"+routeSID)(), said.ID)
}

// ---- agent_dispatch --------------------------------------------------------

// newAnswerDispatchFixture is the release fixture (dispatch opted in, the
// pod's CLIs: only the owner's lane working) armed for delivered answers.
func newAnswerDispatchFixture(t *testing.T) (*releaseFixture, *answerTurnPod) {
	t.Helper()
	f := newReleaseFixture(t)
	pod := armForAnswers(t, f.srv, f.srv.ext.Attention, f.pod)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE agent_id = $1`, f.chief.ID)
	})
	return f, pod
}

func (f *releaseFixture) startProposal(taskID int64) map[string]any {
	return map[string]any{"approve": approveStart, "tool": "agent_dispatch",
		"target": plugins.PodTarget(chiefTestTarget(f.srv.ext)), "task_id": taskID}
}

func (f *releaseFixture) startCall(taskID int64) func() string {
	return func() string { return f.call(f.chief, agentDispatchTool, ownerAsked(taskID)) }
}

// (a) + (f) for an agent start: the owner's answer approving the start on
// task n, from the Attention view on a fresh sign-in or from the phone,
// delivered in that turn, starts exactly that agent; the reservation names
// the card and the delivered row.
//
// 🔴 RED on origin/main (proposes stripped): refused, nothing started.
func TestTheOwnersAnswerStartsExactlyTheProposedAgent(t *testing.T) {
	for _, via := range []authz.Via{authz.ViaSession, authz.ViaDevice} {
		t.Run(string(via), func(t *testing.T) {
			f, pod := newAnswerDispatchFixture(t)
			n := f.task(t, "answer-approved start")
			id := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Start an agent on this task?", f.startProposal(n.ID), approveStart, askDecline)
			got := pod.inTurn(f.startCall(n.ID))
			answerVia(t, f.srv, f.owner, via, true, id, approveStart)
			delivered(t, f.srv, f.asOwner, id)
			if len(*got) != 1 {
				t.Fatalf("calls: %d", len(*got))
			}
			f.startedOne(t, (*got)[0], n.ID)
			d := f.reservationDetail(t, n.ID)
			if d["owner_answer"] != float64(id) || d["owner_message"] != float64(deliveredRow(t, f.pool, f.asOwner, f.chief.ID, id)) {
				t.Errorf("the reservation does not name the card and its delivered row: %v", d)
			}
		})
	}
}

// (b) + (c) + stale for an agent start: in the delivered turn, a start on
// ANOTHER task, a route (another kind) and — for a card proposing a route —
// a start are refused; a start on a stale sign-in's answer is refused in its
// own words; after the turn, the proposed start is refused.
func TestTheOwnersAnswerStartsNothingElse(t *testing.T) {
	f, pod := newAnswerDispatchFixture(t)
	n, m := f.task(t, "the proposed task"), f.task(t, "another task")
	routeKind := func() string {
		raw, _ := json.Marshal(requestArgs(relayedIdea, "mirror:"+routeSID))
		return f.srv.dispatchAgentTool(f.asOwner, f.chief, routeToSessionToolName, string(raw))
	}
	id := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Start an agent on the first task?", f.startProposal(n.ID), approveStart, askDecline)
	got := pod.inTurn(f.startCall(m.ID), routeKind)
	answerVia(t, f.srv, f.owner, authz.ViaSession, true, id, approveStart)
	delivered(t, f.srv, f.asOwner, id)
	if len(*got) != 2 {
		t.Fatalf("calls: %d", len(*got))
	}
	f.mustRefuse(t, (*got)[0], wantOtherAction, m.ID)
	mustRefuseRoute(t, "a route on a start's answer", (*got)[1], wantOtherAction)
	f.mustRefuse(t, f.startCall(n.ID)(), wantNoTurnStart, n.ID)

	// A card proposing a ROUTE: its answer starts nothing.
	r := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Route it?", routeProposal("mirror:"+routeSID), approveRoute, askDecline)
	got = pod.inTurn(f.startCall(n.ID))
	answerVia(t, f.srv, f.owner, authz.ViaSession, true, r, approveRoute)
	delivered(t, f.srv, f.asOwner, r)
	f.mustRefuse(t, (*got)[0], wantOtherAction, n.ID)

	// A stale sign-in's answer starts nothing (a route on it would pass).
	s := askOwnerProposing(t, f.srv, f.asOwner, f.chief, "Start it (stale)?", f.startProposal(n.ID), approveStart, askDecline)
	got = pod.inTurn(f.startCall(n.ID))
	answerVia(t, f.srv, f.owner, authz.ViaSession, false, s, approveStart)
	delivered(t, f.srv, f.asOwner, s)
	f.mustRefuse(t, (*got)[0], wantStaleAnswer, n.ID)
}

// The card's proposal is refused at ask_owner when it cannot be one: a host
// target, an approve that is no option, a tool no card may propose, a
// multi-select card — each before anything is asked.
func TestAskOwnerRefusesAProposalItCannotCarry(t *testing.T) {
	f, _ := newAnswerDispatchFixture(t)
	for _, c := range []struct {
		name     string
		proposes map[string]any
		multi    bool
		want     string
	}{
		{"host target", map[string]any{"approve": approveStart, "tool": "agent_dispatch", "target": "host/tower/claude"}, false, "starts a pod agent only"},
		{"approve not an option", map[string]any{"approve": "Sure", "tool": "agent_dispatch", "target": "pod/claude-code"}, false, "must be exactly one of the options' labels"},
		{"route_many", map[string]any{"approve": approveStart, "tool": "route_many"}, false, "proposes.tool is route_to_session or agent_dispatch"},
		{"multi", map[string]any{"approve": approveStart, "tool": "agent_dispatch", "target": "pod/claude-code"}, true, "a multi-select question cannot propose an action"},
	} {
		raw, _ := json.Marshal(map[string]any{"question": "Start it?", "options": []map[string]any{{"label": approveStart}, {"label": askDecline}},
			"proposes": c.proposes, "multi": c.multi})
		out := f.srv.dispatchAgentTool(f.asOwner, f.chief, askOwnerTool, string(raw))
		if !strings.Contains(out, c.want) {
			t.Errorf("%s: %s\nwant a refusal carrying %q", c.name, out, c.want)
		}
		if _, ok := ui.ReadOwnerCardResult(out); ok {
			t.Errorf("%s: a card was stored", c.name)
		}
	}
}
