package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notifypref"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/users"
)

// THE OWNER'S "LET SESSIONS ANSWER ROUTED REQUESTS WITHOUT CONFIRMING" SWITCH
// through the real server and Postgres (route_reply_pref.go, host_stepup.go
// routeReplySpared): route_reply over POST /mirror/mcp from the session the
// chief routed to, on a host the step-up gate COVERS with rule 1 off — an
// agent muster started there is still running (an open host dispatch). The
// unit cases (a remote caller, a team, a failed audit) are
// route_reply_no_confirm_test.go.

// coverTower makes the routed host "tower" one the step-up gate covers, with
// rule 1 off: the host-dispatch store wired, and a running host dispatch of
// the owner's on it. The switch's store and the audit store are wired too.
func (f *routeFixture) coverTower(t *testing.T) {
	t.Helper()
	f.srv.ext.NotifyPrefs = notifypref.NewPG(f.pool)
	f.srv.ext.Users = users.NewPG(f.pool)
	f.srv.ext.ChiefDispatch = f.plugins
	var id int64
	if err := f.pool.QueryRow(authz.System(context.Background()), `INSERT INTO host_dispatches (owner_id, host, runtime, repo, reservation_id, status)
		VALUES ($1, 'tower', 'claude', 'acme/widgets', $2, 'running') RETURNING id`, f.owner, time.Now().UnixNano()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = f.pool.Exec(sys, `DELETE FROM host_dispatches WHERE id = $1`, id)
		_, _ = f.pool.Exec(sys, `DELETE FROM audit_log WHERE user_id = $1 AND action = 'stepup.route_reply_auto_confirmed'`, f.owner)
		_, _ = f.pool.Exec(sys, `DELETE FROM notify_preferences WHERE owner_id = $1`, f.owner)
	})
}

// noConfirmAudits is route id's stepup.route_reply_auto_confirmed rows, as
// "<destination>/<allowed_by>/<session>".
func (f *routeFixture) noConfirmAudits(t *testing.T, id string) []string {
	t.Helper()
	rows, err := f.pool.Query(authz.System(context.Background()), `SELECT detail->>'destination', detail->>'allowed_by', detail->>'session'
		FROM audit_log WHERE user_id = $1 AND action = 'stepup.route_reply_auto_confirmed' AND object = $2 ORDER BY id`, f.owner, "route:"+id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d, by, sess string
		if err := rows.Scan(&d, &by, &sess); err != nil {
			t.Fatal(err)
		}
		out = append(out, d+"/"+by+"/"+sess)
	}
	return out
}

// carded is whether a route_reply's answer is the step-up gate's card.
func carded(text string) bool { return strings.Contains(text, "confirmation") }

// TestTheSwitchSparesARequestAndALocalTaskOnACoveredHost: for an owner who
// never chose (the switch's default, on), route_reply from the routed
// session answers a REQUEST route and a LOCAL task's route with no card, on a
// host the gate covers, and each writes one audit row naming its
// destination. The control, on the same host and session: a reply to an
// outside sender's plugin message is carded (so the host IS covered and rule
// 1 does not apply).
func TestTheSwitchSparesARequestAndALocalTaskOnACoveredHost(t *testing.T) {
	f, _ := newRequestRouteFixture(t, true)
	tok := f.withRouteReply(t)
	f.allow(t, "example-inbox:someone@example.test")
	_, m := f.pluginMessage(t, "example-inbox", "no-confirm-control", "someone@example.test", true)
	msgID := f.route(t, m)
	reqID, _ := f.routeRequest(t, f.chiefChat(t).ID)
	f.coverTower(t)

	if text, _ := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": msgID, "body": "Noon works for us."}); !carded(text) {
		t.Fatalf("CONTROL: a reply to an outside sender on the covered host: %s, want the card", text)
	}
	if a := f.noConfirmAudits(t, msgID); len(a) != 0 {
		t.Fatalf("the carded control wrote audit rows %v", a)
	}

	text, isErr := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": reqID, "body": "Added the migration numbers."})
	if isErr || carded(text) {
		t.Fatalf("a reply to the owner's request on the covered host: %s, want it answered with no card", text)
	}
	if st := f.routeState(t, reqID).State; st == plugins.RouteRouted {
		t.Fatalf("the request route is still %s after the reply", st)
	}
	if a := f.noConfirmAudits(t, reqID); len(a) != 1 || a[0] != "request/route_reply_no_confirm/"+routeSID {
		t.Fatalf("the request reply's audit rows: %v", a)
	}

	task := f.newTask(t, f.owner, "Fix the nightly export")
	taskID := f.routeTask(t, task)
	text, isErr = f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": taskID, "body": "The export is fixed in the draft PR."})
	if isErr || carded(text) {
		t.Fatalf("a reply to a local task's route on the covered host: %s, want it answered with no card", text)
	}
	if st := f.routeState(t, taskID).State; st == plugins.RouteRouted {
		t.Fatalf("the task route is still %s after the reply", st)
	}
	if a := f.noConfirmAudits(t, taskID); len(a) != 1 || a[0] != "task/route_reply_no_confirm/"+routeSID {
		t.Fatalf("the task reply's audit rows: %v", a)
	}
	// Both answers are recorded as ones no card confirmed.
	for _, id := range []string{reqID, taskID} {
		if !f.routeState(t, id).AnsweredUnconfirmed {
			t.Fatalf("route %s: the spared answer is not recorded as unconfirmed", id)
		}
	}
}

// TestTheSwitchOffCardsARequestOnACoveredHost: the owner turned it off — the
// same request reply is carded, the route keeps waiting and nothing is
// audited.
func TestTheSwitchOffCardsARequestOnACoveredHost(t *testing.T) {
	f, _ := newRequestRouteFixture(t, true)
	tok := f.withRouteReply(t)
	reqID, _ := f.routeRequest(t, f.chiefChat(t).ID)
	f.coverTower(t)
	if err := f.srv.ext.NotifyPrefs.SetRouteReplyNoConfirm(f.as(f.owner), f.owner, false); err != nil {
		t.Fatal(err)
	}
	text, _ := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": reqID, "body": "Added the migration numbers."})
	if !carded(text) {
		t.Fatalf("a request reply with the switch off: %s, want the card", text)
	}
	if st := f.routeState(t, reqID).State; st != plugins.RouteRouted {
		t.Fatalf("the carded request route is %s, want still routed", st)
	}
	if a := f.noConfirmAudits(t, reqID); len(a) != 0 {
		t.Fatalf("a carded reply wrote audit rows %v", a)
	}
}

// TestTheSwitchStillCardsAReferenceTaskAndAnotherSession: with the switch on
// (the default) on the covered host, a reply to a task route whose task is a
// REFERENCE (synced from a tracker: its comment goes upstream) is carded, and
// so is a reply to a request route from ANOTHER session of the same host.
func TestTheSwitchStillCardsAReferenceTaskAndAnotherSession(t *testing.T) {
	f, _ := newRequestRouteFixture(t, true)
	tok := f.withRouteReply(t)
	task := f.newTask(t, f.owner, "Synced from the tracker")
	taskID := f.routeTask(t, task)
	p, _ := f.pluginMessage(t, "example-tracker", "no-confirm-ref", "tracker@example.test", true)
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE notes SET ext_key = 'tracker:KEY-31', ext_plugin_id = $2,
		ext_snapshot = '{}'::jsonb WHERE id = $1`, task.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := f.srv.ext.Notes.Get(f.asOwner, task.ID); err != nil || !n.IsReference() {
		t.Fatalf("CONTROL: the task is not read as a reference: %+v %v", n.Ref, err)
	}
	reqID, _ := f.routeRequest(t, f.chiefChat(t).ID)
	f.coverTower(t)

	if text, _ := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": taskID, "body": "Commented upstream."}); !carded(text) {
		t.Fatalf("a reply to a reference task's route: %s, want the card", text)
	}
	if text, _ := f.routeReplyCall(t, tok, otherRouteSID, map[string]any{"route_id": reqID, "body": "Not mine."}); !carded(text) {
		t.Fatalf("a request reply from another session of the host: %s, want the card", text)
	}
	for _, id := range []string{taskID, reqID} {
		if a := f.noConfirmAudits(t, id); len(a) != 0 {
			t.Fatalf("route %s: a carded reply wrote audit rows %v", id, a)
		}
	}
	// Control: the routed session's own request reply is spared.
	if text, isErr := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": reqID, "body": "Added the migration numbers."}); isErr || carded(text) {
		t.Fatalf("CONTROL: the routed session's request reply: %s, want no card", text)
	}
}

// refWrites is how many upstream writes are queued for task id.
func (f *routeFixture) refWrites(t *testing.T, id int64) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM task_ref_writes WHERE note_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// makeReference turns task id into a reference of a plugin of the owner's,
// as a plugin sync converting a tagged local task does.
func (f *routeFixture) makeReference(t *testing.T, id int64, external string) {
	t.Helper()
	p, _ := f.pluginMessage(t, "example-tracker", external, "tracker@example.test", true)
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE notes SET ext_key = $3, ext_plugin_id = $2,
		ext_snapshot = '{}'::jsonb WHERE id = $1`, id, p.ID, "tracker:KEY-"+external); err != nil {
		t.Fatal(err)
	}
	if n, err := f.srv.ext.Notes.Get(f.asOwner, id); err != nil || !n.IsReference() {
		t.Fatalf("CONTROL: task %d is not read as a reference: %v", id, err)
	}
}

// TestAnUnconfirmedAnswerIsNeverQueuedUpstreamWhenItsTaskBecameAReference
// (the TOCTOU the switch opens): a task route is answered as the switch's gate
// answers it — marked as confirmed by no card — while its task is LOCAL; a
// plugin sync then makes the task a REFERENCE before the relay runs (the
// sweep's deferred path). The relay queues NOTHING upstream: the answer is
// kept on the task in muster only, the route ends relayed, and the owner gets
// a step-up card to send it upstream.
//
// The control, through the same relay: the same flow answered WITHOUT the mark
// (a carded, confirmed reply) queues exactly one upstream write — so the
// count can move.
func TestAnUnconfirmedAnswerIsNeverQueuedUpstreamWhenItsTaskBecameAReference(t *testing.T) {
	f := newRouteFixture(t)
	f.srv.ext.Attention = attention.NewPG(f.pool)
	run := func(marked bool, external string) (int64, string) {
		t.Helper()
		task := f.newTask(t, f.owner, "Synced later "+external)
		id := f.routeTask(t, task)
		ctx := f.asOwner
		if marked {
			ctx = plugins.WithAnswerUnconfirmed(ctx)
		}
		if _, _, err := f.plugins.AnswerRoute(ctx, id, "Fixed in the draft PR ("+external+")."); err != nil {
			t.Fatal(err)
		}
		if got := f.routeState(t, id); got.State != plugins.RouteAnswered || got.AnsweredUnconfirmed != marked {
			t.Fatalf("route %s answered: state %s unconfirmed %v, want answered %v", id, got.State, got.AnsweredUnconfirmed, marked)
		}
		f.makeReference(t, task.ID, external)
		// Past plugins.RelayGrace: the sweep retries an answered route's relay
		// only once its relay could no longer be merely in progress.
		if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE session_routes SET answered_at = now() - interval '5 minutes'
			WHERE route_id = $1`, id); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			if _, err := f.srv.RouteTimeoutPass(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		if st := f.routeState(t, id).State; st != plugins.RouteRelayed {
			t.Fatalf("route %s after the sweep: %s, want relayed", id, st)
		}
		return task.ID, id
	}

	taskID, routeID := run(true, "31")
	if n := f.refWrites(t, taskID); n != 0 {
		t.Fatalf("an unconfirmed answer queued %d upstream write(s) on a task that became a reference", n)
	}
	n, err := f.srv.ext.Notes.Get(f.asOwner, taskID)
	if err != nil {
		t.Fatal(err)
	}
	local := 0
	for _, c := range n.Comments {
		if c.Body == "Fixed in the draft PR (31)." {
			local++
		}
	}
	if local != 1 {
		t.Fatalf("the unconfirmed answer is on the task %d time(s) in muster, want 1: %+v", local, n.Comments)
	}
	asks, err := f.srv.ext.Attention.Open(f.asOwner)
	if err != nil {
		t.Fatal(err)
	}
	cards := 0
	for _, a := range asks {
		if a.StepUp != nil && a.StepUp.Tool == routeUpstreamCardTool && strings.Contains(a.StepUp.Details, routeID) {
			cards++
		}
	}
	if cards != 1 {
		t.Fatalf("%d card(s) ask the owner to send the answer upstream, want 1", cards)
	}

	// Control: a confirmed (unmarked) answer through the same relay is queued.
	ctrlTask, _ := run(false, "32")
	if n := f.refWrites(t, ctrlTask); n != 1 {
		t.Fatalf("CONTROL: a confirmed answer queued %d upstream write(s), want 1", n)
	}
}
