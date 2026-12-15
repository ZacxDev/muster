package api

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sendqueue"
)

// HOW THE OWNER IS TOLD when the chief's route finds no exact target, and what
// counts as one (route_exact_target.go): every "surfaced" is an OPEN card or
// ask, a card is raised once, an item already handled is refused for that
// before anything is raised, a session that dropped a task is not its owner,
// and a paste mid-send keeps its route.

// openAsksFor is how many asks about message id are open to the owner now.
func (f *routeFixture) openAsksFor(t *testing.T, id int64) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM attention_asks
		WHERE plugin_message_id = $1 AND status = 'open' AND expires_at > now()`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAMessageWhoseEarlierAskExpiredGetsAnOpenAsk (REGRESSION, F3): the
// message had an ask once, and it expired. A no_exact_target route of it must
// leave an ask OPEN to the owner, since the refusal says one is; it used to
// say so while nothing was open (the old index refused a second ask in any
// state).
func TestAMessageWhoseEarlierAskExpiredGetsAnOpenAsk(t *testing.T) {
	f := newExactRouteFixture(t)
	m := f.gatedFixture.deliveredMessage(t, f.owner, f.chief.ID, "exact-expired-ask")
	if err := f.srv.raiseMessageAsk(f.asOwner, m, "an earlier ask", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET status = 'expired', resolved_at = now()
		WHERE plugin_message_id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	if n := f.openAsksFor(t, m.ID); n != 0 {
		t.Fatalf("control: %d open asks after the expiry, want 0", n)
	}
	r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
	if r.Refused != RefusedNoExactTarget {
		t.Fatalf("refusal: %+v", r)
	}
	if n := f.openAsksFor(t, m.ID); n != 1 || !r.surfaced() {
		t.Fatalf("after the refusal: %d open asks, surfaced=%v (%q); want 1 open ask and the refusal saying so", n, r.surfaced(), r.Error)
	}
	// Once more: still exactly one open ask, and still truthfully surfaced.
	r = parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
	if n := f.openAsksFor(t, m.ID); n != 1 || !r.surfaced() {
		t.Fatalf("a second refusal: %d open asks, surfaced=%v; want 1 and surfaced", n, r.surfaced())
	}
}

// TestAnAskPastItsExpiryIsNotCalledSurfaced (F3): the message's ask is still
// open in its row but past its expiry (the expiry sweep has not run), so the
// owner no longer sees it and no new one can be raised beside it. The refusal
// must say nothing was put in front of the owner, and tell the chief to.
func TestAnAskPastItsExpiryIsNotCalledSurfaced(t *testing.T) {
	f := newExactRouteFixture(t)
	m := f.gatedFixture.deliveredMessage(t, f.owner, f.chief.ID, "exact-ask-past-expiry")
	if err := f.srv.raiseMessageAsk(f.asOwner, m, "an earlier ask", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 minute'
		WHERE plugin_message_id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
	want := "no exact identifier names exactly one live session for this message (no pull request, branch or task link names a " +
		"live session), so muster routes it nowhere: focus titles, folder names and other words are never a target. muster " +
		"could not put it in front of your owner: tell your owner, naming it."
	if r.Refused != RefusedNoExactTarget || r.Error != want {
		t.Fatalf("refusal:\n got %q\nwant %q", r.Error, want)
	}
}

// TestAClaimedTaskWithNoExactTargetIsNotCalledSurfaced (REGRESSION, F3): a
// session no window shows claimed the task, so it is no exact target and
// task_route_attention raises no card (claimed). The refusal must say that,
// not that the owner has it.
func TestAClaimedTaskWithNoExactTargetIsNotCalledSurfaced(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Compact the archive", "It is large.")
	if _, err := f.notes.ClaimByLink(f.asOwner, n.ID, notes.SessionLink{SessionID: "0ff11e00-0000-4000-8000-0000000000c1"}, "Archive bot", false); err != nil {
		t.Fatal(err)
	}
	r := parseRefusal(t, f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`))
	want := "no exact identifier names exactly one live session for this task (no pull request, branch or task link names a " +
		"live session), so muster routes it nowhere: focus titles, folder names and other words are never a target. no card was " +
		"raised: Archive bot already claimed this task, so someone is on it; nothing more to do."
	if r.Refused != RefusedNoExactTarget || r.Error != want {
		t.Fatalf("refusal:\n got %q\nwant %q", r.Error, want)
	}
	if asks := f.taskAsks(t, n); len(asks) != 0 {
		t.Fatalf("a claimed task raised cards: %q", asks)
	}
}

// TestASecondTaskRouteAttentionRaisesNoSecondCard (REGRESSION, F1): the
// chief's task_route_attention twice for one task: one open card, and the
// second call says the owner already has it.
func TestASecondTaskRouteAttentionRaisesNoSecondCard(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Renew the domain", "It lapses soon.")
	first := f.srv.toolTaskRouteAttention(f.asOwner, f.chief, n.ID, "first", "")
	second := f.srv.toolTaskRouteAttention(f.asOwner, f.chief, n.ID, "second", "")
	if toolRefused(first) || toolRefused(second) {
		t.Fatalf("the calls: %s / %s", first, second)
	}
	if asks := f.taskAsks(t, n); len(asks) != 1 {
		t.Fatalf("two calls left %d open cards, want 1: %q", len(asks), asks)
	}
	var res struct {
		AlreadyOpen bool `json:"already_open"`
	}
	if json.Unmarshal([]byte(second), &res) != nil || !res.AlreadyOpen {
		t.Fatalf("the second call: %s; want already_open", second)
	}
}

// TestANoPRMessageRefusedTwiceRaisesOneAsk (F1): the same no-PR message
// refused twice leaves exactly one open ask, one notification to the owner.
func TestANoPRMessageRefusedTwiceRaisesOneAsk(t *testing.T) {
	f := newExactRouteFixture(t)
	m := f.gatedFixture.deliveredMessage(t, f.owner, f.chief.ID, "exact-no-pr-twice")
	for i := 0; i < 2; i++ {
		if r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, ""))); r.Refused != RefusedNoExactTarget || !r.surfaced() {
			t.Fatalf("refusal %d: %+v", i, r)
		}
	}
	if n := f.openAsksFor(t, m.ID); n != 1 {
		t.Fatalf("%d open asks, want 1", n)
	}
}

// TestAMessageAlreadyRoutedIsRefusedForThatAndRaisesNoAsk (REGRESSION, F2):
// the message has an open route; then its pull request's authorship is gone,
// so no exact identifier names a session. route_to_session must answer
// already_routed and raise nothing; it used to resolve first and ask the owner.
func TestAMessageAlreadyRoutedIsRefusedForThatAndRaisesNoAsk(t *testing.T) {
	f := newExactRouteFixture(t)
	m := f.deliveredMessage(t, f.owner, f.chief.ID, "exact-already-routed")
	f.route(t, m)
	if _, err := f.pool.Exec(authz.System(context.Background()), `DELETE FROM session_prs WHERE owner_id = $1`, f.owner); err != nil {
		t.Fatal(err)
	}
	text := f.chiefRoute(t, routeArgs(m, ""))
	if got := refusedAs(text); got != RefusedAlreadyRouted {
		t.Fatalf("a second route of a routed message: %s; want %s", text, RefusedAlreadyRouted)
	}
	if n := f.openAsksFor(t, m.ID); n != 0 {
		t.Fatalf("a message already routed raised %d ask(s)", n)
	}
}

// TestASessionThatOnlyFiledATaskIsNotItsOwner (REGRESSION, F4): routeSID
// created the task and holds no claim on it: not its owner, so the route
// finds no exact target.
func TestASessionThatOnlyFiledATaskIsNotItsOwner(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Hand this off", "For whoever picks it up.")
	f.linkTask(t, n, routeSID, notes.RoleCreated)
	if r := parseRefusal(t, f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`)); r.Refused != RefusedNoExactTarget {
		t.Fatalf("a task only filed by routeSID: %+v; want no_exact_target", r)
	}
	if got := f.routeTargets(t); len(got) != 0 {
		t.Fatalf("routed to %v", got)
	}
}

// TestASessionThatReleasedItsClaimIsNotItsOwner (REGRESSION, F4): routeSID
// claimed the task (on host tower) and released the claim. It dropped the
// task, so the route finds no exact target.
func TestASessionThatReleasedItsClaimIsNotItsOwner(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Rotate the backup key", "Before Friday.")
	if _, err := f.notes.ClaimByLink(f.asOwner, n.ID, notes.SessionLink{SessionID: routeSID, ClaimHost: "tower"}, "the widget session", false); err != nil {
		t.Fatal(err)
	}
	if text := f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`); refusedAs(text) != "" {
		t.Fatalf("control: while it holds the claim the task routes to it: %s", text)
	}
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE session_routes SET state = 'failed', finished_at = now()
		WHERE owner_id = $1 AND task_id = $2`, f.owner, n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.notes.ReleaseClaims(f.asOwner, n.ID); err != nil {
		t.Fatal(err)
	}
	if r := parseRefusal(t, f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`)); r.Refused != RefusedNoExactTarget {
		t.Fatalf("after the release: %+v; want no_exact_target", r)
	}
}

// TestARoutePasteMidSendIsNotTimedOut (REGRESSION, F5): the route's paste is
// being sent (claimed, no outcome yet) when its deadline passes: the deadline
// moves, the route stays routed.
func TestARoutePasteMidSendIsNotTimedOut(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Rebuild the search index", "It is stale.")
	f.linkTask(t, n, routeSID, notes.RoleWorked)
	text := f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`,"subject":"mirror:`+routeSID+`"}`)
	var res struct {
		RouteID string `json:"route_id"`
	}
	if json.Unmarshal([]byte(text), &res) != nil || res.RouteID == "" {
		t.Fatalf("route: %s", text)
	}
	r := f.routeState(t, res.RouteID)
	if _, ok, err := f.queue.Claim(context.Background(), *r.SendQueueID, time.Now(), sendqueue.Claim{By: "test", Lease: time.Minute}); err != nil || !ok {
		t.Fatalf("claim the paste: %v %v", ok, err)
	}
	if it := f.queueRow(t, *r.SendQueueID); it.State != sendqueue.Sending {
		t.Fatalf("control: the paste is %s, want sending", it.State)
	}
	deadlinePassed(t, res.RouteID)
	if k, err := f.srv.RouteTimeoutPass(context.Background()); err != nil || k != 0 {
		t.Fatalf("a route whose paste is mid-send: %d timed out (%v), want 0", k, err)
	}
	if got := f.routeState(t, res.RouteID); got.State != plugins.RouteRouted {
		t.Fatalf("the route is %s, want routed", got.State)
	}
}
