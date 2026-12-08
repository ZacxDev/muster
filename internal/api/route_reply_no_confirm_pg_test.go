package api

import (
	"context"
	"strings"
	"testing"
	"time"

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
