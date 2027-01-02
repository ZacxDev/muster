package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
)

// Round 1 on the session door (#1429): the answers are the SENDING session's
// alone; a session in the middle of answering a session's route cannot start
// an agent; and a sending session has a cap on its waiting routes.

// thirdRouteSID is a third Claude Code conversation on "tower" (window @6):
// one of the owner's sessions that neither sent nor received a route.
const thirdRouteSID = "7a7d0000-0000-4000-8000-0000000000c3"

// TestOnlyTheSendingSessionReadsItsAnswers: the target that answered, and a
// third session of the same owner on the same host, are refused the batch as
// missing; the session that sent it reads the answer.
func TestOnlyTheSendingSessionReadsItsAnswers(t *testing.T) {
	f, tok := sessionRouteFixture(t, true)
	f.mirror.set(func(m *routeMirror) { m.thirdSession = thirdRouteSID })
	res, out := f.sessionRoute(t, tok, otherRouteSID, []string{"mirror:" + routeSID}, "Which pull request is yours?")
	if len(res.Routed) != 1 {
		t.Fatalf("session_route: %s", out)
	}
	if text, isErr := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": res.Routed[0].RouteID, "body": "acme/widgets#7"}); isErr {
		t.Fatalf("route_reply: %s", text)
	}
	for _, sid := range []string{routeSID, thirdRouteSID} {
		out, isErr := f.mirrorTool(t, tok, sid, sessionRouteAnswersTool, map[string]any{"batch_id": res.BatchID})
		if !isErr || strings.Contains(out, "acme/widgets#7") || !strings.Contains(out, "of your owner's sessions: session_route_answers takes the batch_id") {
			t.Errorf("session %s read the sender's batch: %s", sid, out)
		}
	}
	got, raw := f.sessionAnswers(t, tok, otherRouteSID, res.BatchID)
	if got.Answered != 1 || !strings.Contains(got.Answers, "acme/widgets#7") {
		t.Fatalf("the sender's read: %s", raw)
	}
}

// TestASessionAnsweringASessionsRouteCannotStartAnAgent: while a session's
// route to routeSID waits for its reply, routeSID's dispatch_request and
// dispatch_approve are refused with the guard's sentence; the sender
// (otherRouteSID) is not; once routeSID replies — or the route's deadline
// passes — the guard no longer applies. (Past the guard the fixture refuses
// for its own reasons: it wires no provisioner. The guard's sentence is what
// is asserted, present and absent.)
func TestASessionAnsweringASessionsRouteCannotStartAnAgent(t *testing.T) {
	f, tok := sessionRouteFixture(t, true)
	req := map[string]any{"target": "pod/claude-code", "prompt": "Start the export fix."}
	approve := map[string]any{"hold_id": "held:" + strings.Repeat("0", 32)}
	midRoute := func(sid, tool string, args map[string]any) bool {
		out, _ := f.mirrorTool(t, tok, sid, tool, args)
		return strings.Contains(out, sessionMidRouteRefusal)
	}
	if midRoute(routeSID, dispatchRequestTool, req) {
		t.Fatal("CONTROL: refused as mid-route before any route")
	}
	res, out := f.sessionRoute(t, tok, otherRouteSID, []string{"mirror:" + routeSID}, "Start an agent on the export fix.")
	if len(res.Routed) != 1 {
		t.Fatalf("session_route: %s", out)
	}
	if !midRoute(routeSID, dispatchRequestTool, req) || !midRoute(routeSID, dispatchApproveTool, approve) {
		t.Fatal("the routed session started a dispatch while its session route waits")
	}
	// Nor is a start held again for it because the task changed (holdAgain).
	n, err := f.notes.Create(f.asOwner, notes.Note{Title: "Buttons", Body: shownNew})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(heldDispatch{Door: heldDoorMCP, Target: "pod/claude-code", TaskID: n.ID, Shown: &shownStart{TaskID: n.ID, TextHash: "another"}})
	var detail map[string]any
	_ = json.Unmarshal(raw, &detail)
	hold, err := f.plugins.FileDispatchHold(f.asOwner, detail)
	if err != nil {
		t.Fatal(err)
	}
	moved := func(sid string) string {
		ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleMember, Via: authz.ViaMirrorHost})
		return f.srv.heldTaskMoved(ctx, toolCaller{asker: attention.Asker{MirrorHost: "tower", MirrorSession: sid}}, `{"hold_id":"`+hold.ID+`"}`)
	}
	if out := moved(routeSID); !strings.Contains(out, sessionMidRouteRefusal) {
		t.Fatalf("held again for a session that owes an answer: %s", out)
	}
	if out := moved(otherRouteSID); out == "" || strings.Contains(out, sessionMidRouteRefusal) {
		t.Fatalf("CONTROL: another session's: %q", out)
	}
	if midRoute(otherRouteSID, dispatchRequestTool, req) || midRoute(otherRouteSID, dispatchApproveTool, approve) {
		t.Fatal("the sending session is refused as mid-route")
	}
	if text, isErr := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": res.Routed[0].RouteID, "body": "Not mine to start."}); isErr {
		t.Fatalf("route_reply: %s", text)
	}
	if midRoute(routeSID, dispatchRequestTool, req) || midRoute(routeSID, dispatchApproveTool, approve) {
		t.Fatal("still refused after the reply")
	}
	// A second route whose deadline passes (before any sweep) no longer holds it.
	res, _ = f.sessionRoute(t, tok, otherRouteSID, []string{"mirror:" + routeSID}, "And this one?")
	if len(res.Routed) != 1 || !midRoute(routeSID, dispatchRequestTool, req) {
		t.Fatal("CONTROL: the second route does not hold the session")
	}
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE session_routes SET timeout_at = now() - interval '1 second'
		WHERE route_id = $1`, res.Routed[0].RouteID); err != nil {
		t.Fatal(err)
	}
	if midRoute(routeSID, dispatchRequestTool, req) {
		t.Fatal("still refused after the route's deadline")
	}
}

// TestASendingSessionsWaitingRoutesAreCapped: the cap is 50 waiting routes;
// with it lowered to 1, a second route while the first waits is refused
// route_cap (nothing made), and once the first is answered the next routes.
func TestASendingSessionsWaitingRoutesAreCapped(t *testing.T) {
	if sessionRouteWaitingCap != 50 {
		t.Fatalf("the cap is %d, want 50", sessionRouteWaitingCap)
	}
	sessionRouteWaitingCap = 1
	t.Cleanup(func() { sessionRouteWaitingCap = 50 })
	f, tok := sessionRouteFixture(t, true)
	first, out := f.sessionRoute(t, tok, otherRouteSID, []string{"mirror:" + routeSID}, "One.")
	if len(first.Routed) != 1 {
		t.Fatalf("the first route: %s", out)
	}
	routes, _ := f.ownersRoutesAndRows(t)
	second, out := f.sessionRoute(t, tok, otherRouteSID, []string{"mirror:" + routeSID}, "Two.")
	if len(second.Routed) != 0 || len(second.Refused) != 1 || second.Refused[0].Refused != RefusedRouteCap ||
		!strings.Contains(second.Refused[0].Error, "1 waiting") {
		t.Fatalf("past the cap: %s", out)
	}
	if r2, _ := f.ownersRoutesAndRows(t); r2 != routes {
		t.Fatal("a capped call made a route")
	}
	if text, isErr := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": first.Routed[0].RouteID, "body": "Done."}); isErr {
		t.Fatalf("route_reply: %s", text)
	}
	third, out := f.sessionRoute(t, tok, otherRouteSID, []string{"mirror:" + routeSID}, "Three.")
	if len(third.Routed) != 1 {
		t.Fatalf("after the first was answered: %s", out)
	}
}
