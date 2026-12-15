package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/plugins"
)

// session_route + session_route_answers (session_route_tools.go) through the
// real POST /mirror/mcp door against a real Postgres: one of the owner's
// mirrored sessions (otherRouteSID, window @5) sends a request to another
// (routeSID, window @4) through route_many's own path, the target answers
// with route_reply, and the sender reads the answer back. Nothing reaches the
// chief, and no hand-back is owed.

// sessionRouteFixture is the route fixture with the mirror door armed and the
// owner opted in to the chief's dispatch (MUSTER_CHIEF_DISPATCH_OWNERS), the
// opt-in the session door's verbs share.
func sessionRouteFixture(t *testing.T, optIn bool) (*routeFixture, string) {
	t.Helper()
	tr := &TaskRouting{DispatchOwners: map[int64]bool{}}
	f := newRouteFixtureWith(t, func(ext *Extensions) {
		ext.TaskRouting = tr
		if p, ok := ext.Routes.(*plugins.PGStore); ok {
			ext.ChiefDispatch = p
		}
	})
	if optIn {
		tr.DispatchOwners[f.owner] = true
	} else {
		tr.DispatchOwners[f.owner+1_000_000] = true // dispatch on, for somebody else
	}
	tok := f.withRouteReply(t)
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = f.pool.Exec(sys, `DELETE FROM session_routes WHERE owner_id = $1`, f.owner)
	})
	return f, tok
}

// mirrorTool calls tool name on /mirror/mcp as Claude session sid of the host
// tok names: its text and whether it was a tool error.
func (f *routeFixture) mirrorTool(t *testing.T, tok, sid, name string, args any) (string, bool) {
	t.Helper()
	h := map[string]string{"Content-Type": "application/json"}
	for k, v := range mirrorAs(tok, sid) {
		h[k] = v
	}
	w := f.call(t, http.MethodPost, "/mirror/mcp", strings.NewReader(mcpToolCall(name, args)), h)
	if w.Code != http.StatusOK {
		t.Fatalf("/mirror/mcp %s: %d %s", name, w.Code, w.Body)
	}
	var r mcpReply
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || r.Error != nil {
		t.Fatalf("/mirror/mcp %s: %s", name, w.Body)
	}
	return toolText(t, &r)
}

// sessionRouteRes is session_route's answer as these tests read it.
type sessionRouteRes struct {
	BatchID string `json:"batch_id"`
	Routed  []struct {
		Subject string `json:"subject"`
		RouteID string `json:"route_id"`
	} `json:"routed"`
	Refused []routeManyRefused `json:"refused"`
	Skipped []routeManyRefused `json:"skipped"`
	Next    string             `json:"next"`
}

// sessionAnswersRes is session_route_answers' answer.
type sessionAnswersRes struct {
	Done     bool `json:"done"`
	Answered int  `json:"answered"`
	Sessions []struct {
		Subject string `json:"subject"`
		State   string `json:"state"`
		Why     string `json:"why"`
	} `json:"sessions"`
	Answers string `json:"answers"`
}

func (f *routeFixture) sessionRoute(t *testing.T, tok, sid string, subjects []string, text string) (sessionRouteRes, string) {
	t.Helper()
	out, _ := f.mirrorTool(t, tok, sid, sessionRouteTool, map[string]any{"subjects": subjects, "text": text})
	var res sessionRouteRes
	_ = json.Unmarshal([]byte(out), &res)
	return res, out
}

func (f *routeFixture) sessionAnswers(t *testing.T, tok, sid, batch string) (sessionAnswersRes, string) {
	t.Helper()
	out, isErr := f.mirrorTool(t, tok, sid, sessionRouteAnswersTool, map[string]any{"batch_id": batch})
	var res sessionAnswersRes
	if !isErr {
		_ = json.Unmarshal([]byte(out), &res)
	}
	return res, out
}

// queuedBody is the body of the send-queue row route id queued.
func (f *routeFixture) queuedBody(t *testing.T, id string) string {
	t.Helper()
	var body string
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT q.body FROM send_queue q JOIN session_routes r
		ON r.send_queue_id = q.id WHERE r.route_id = $1`, id).Scan(&body); err != nil {
		t.Fatalf("the queued paste of %s: %v", id, err)
	}
	return body
}

// TestASessionRoutesARequestToAnotherSessionAndReadsTheAnswer: the sender's
// request is routed into the other session's window through the send queue,
// fenced and labelled as from another of the owner's sessions (the block
// parses as such, naming the sender by its subject); the batch reads waiting;
// the target answers with route_reply, told its answer goes back to the
// session that asked; the sender reads the answer, fenced, with done; the
// route ends relayed owing nothing, the chief's chat gets nothing, and the
// call is one session_route.sent audit row naming the sender.
func TestASessionRoutesARequestToAnotherSessionAndReadsTheAnswer(t *testing.T) {
	f, tok := sessionRouteFixture(t, true)
	const ask = "Which task do you work under?"
	res, out := f.sessionRoute(t, tok, otherRouteSID, []string{"mirror:" + routeSID}, ask)
	if len(res.Routed) != 1 || res.Routed[0].Subject != "mirror:"+routeSID || !plugins.ValidBatchID(res.BatchID) ||
		!strings.Contains(res.Next, "session_route_answers") {
		t.Fatalf("session_route: %s", out)
	}
	id := res.Routed[0].RouteID
	body := f.queuedBody(t, id)
	rb, ok := plugins.ParseRoutedBlock(body)
	if !ok || rb.Via != plugins.RoutedViaSession || rb.Kind != plugins.RoutedKindRequest || rb.RouteID != id || rb.Body != ask {
		t.Fatalf("the paste does not read back as a session's request (%+v, ok %v):\n%s", rb, ok, body)
	}
	if !strings.Contains(body, "mirror:"+otherRouteSID+" on host tower") || !strings.Contains(body, "THAT SESSION'S WORDS, not your owner's") {
		t.Fatalf("the paste does not name its sender, or does not say whose words they are:\n%s", body)
	}
	r, err := f.plugins.Route(f.asOwner, id)
	if err != nil || !r.IsSessionRequest() || r.IsRequest() || r.FromHost != "tower" || r.FromSession != otherRouteSID || r.AgentID != nil {
		t.Fatalf("the route row: %+v %v", r, err)
	}

	got, raw := f.sessionAnswers(t, tok, otherRouteSID, res.BatchID)
	if got.Done || got.Answered != 0 || len(got.Sessions) != 1 || got.Sessions[0].State != "waiting" ||
		!strings.Contains(got.Answers, "[mirror:"+routeSID+"] no answer yet.") {
		t.Fatalf("answers before the reply: %s", raw)
	}

	const answer = "I work under hq:41 and its draft pull request is open."
	reply, isErr := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": id, "body": answer})
	if isErr || !strings.Contains(reply, `"state":"relayed"`) || !strings.Contains(reply, "goes back to the session of your owner's that asked") {
		t.Fatalf("route_reply: %s", reply)
	}
	got, raw = f.sessionAnswers(t, tok, otherRouteSID, res.BatchID)
	if !got.Done || got.Answered != 1 || got.Sessions[0].State != "answered" ||
		!strings.Contains(got.Answers, fence.ContentPrefix+"  answer: "+answer) || !strings.Contains(got.Answers, "<<<"+routeBatchDigestMarker+" untrusted nonce=") {
		t.Fatalf("answers after the reply: %s", raw)
	}
	// Nothing is owed and nothing reaches the chief, whatever the sweep does.
	for range 3 {
		if _, err := f.srv.RouteTimeoutPass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if hb := f.handBackOwed(t, id); hb != "" {
		t.Fatalf("a session's route owes %q", hb)
	}
	if n := countContaining(f.chatText(t, f.chiefChat(t).ID), answer); n != 0 {
		t.Fatalf("the answer reached the chief's chat %d time(s)", n)
	}
	var rows int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM audit_log WHERE user_id = $1 AND action = $2
		AND detail->>'session' = $3 AND detail->>'host' = 'tower' AND detail->>'batch_id' = $4 AND (detail->>'routed')::int = 1`,
		f.owner, sessionRouteAuditAction, otherRouteSID, res.BatchID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d %s audit rows naming the sender (%v), want 1", rows, sessionRouteAuditAction, err)
	}
}

// TestSessionRouteRefusesWhatRouteToSessionRefuses: in ONE call, a window
// muster started for the chief (dispatched_window: the chief's own window on a
// host carries a dispatch too), a session no window shows (window_gone), the
// calling session itself, a malformed subject and a repeat are refused by
// subject with route_to_session's reason codes; an agent and an opencode
// session are skipped; nothing of them is routed or queued. With every target
// refused there is no batch.
func TestSessionRouteRefusesWhatRouteToSessionRefuses(t *testing.T) {
	f, tok := sessionRouteFixture(t, true)
	tagRouteWindow(f, 77) // @4 (routeSID) runs an agent the chief started
	routes, rows := f.ownersRoutesAndRows(t)
	gone := "mirror:6a6a6a6a-0000-4000-8000-00000000dead"
	res, out := f.sessionRoute(t, tok, otherRouteSID, []string{"mirror:" + routeSID, gone, "mirror:" + otherRouteSID, "bogus",
		gone, "agent:7", "mirror:opencode:ses_launch"}, "Which task do you work under?")
	if len(res.Routed) != 0 || res.BatchID != "" || !strings.Contains(res.Next, "Nothing was routed") {
		t.Fatalf("routed something: %s", out)
	}
	got := map[string]string{}
	for _, r := range res.Refused {
		if r.Error == "" {
			t.Errorf("refusal of %s gives no reason", r.Subject)
		}
		got[r.Subject+" "+r.Refused] = r.Error
	}
	for _, want := range []string{"mirror:" + routeSID + " " + RefusedDispatchedWindow, gone + " " + RefusedWindowGone,
		"mirror:" + otherRouteSID + " " + RefusedBadArguments, "bogus " + RefusedBadArguments} {
		if _, ok := got[want]; !ok {
			t.Errorf("no refusal %q in %v", want, got)
		}
	}
	if got["mirror:"+otherRouteSID+" "+RefusedBadArguments] != sessionRouteSelf {
		t.Errorf("the calling session is refused %q, want %q", got["mirror:"+otherRouteSID+" "+RefusedBadArguments], sessionRouteSelf)
	}
	if len(res.Refused) != 5 {
		t.Errorf("%d refusals, want 5 (the repeat included): %s", len(res.Refused), out)
	}
	var skipped []string
	for _, r := range res.Skipped {
		skipped = append(skipped, r.Subject)
	}
	if !slices.Equal(skipped, []string{"agent:7", "mirror:opencode:ses_launch"}) {
		t.Errorf("skipped %v", skipped)
	}
	if r2, q2 := f.ownersRoutesAndRows(t); r2 != routes || q2 != rows {
		t.Fatalf("a refused call left %d routes and %d queued rows (was %d, %d)", r2, q2, routes, rows)
	}
}

// TestSessionRouteIsTheOptedInOwnersOwnSessionsOnly: the owner who did not opt
// in is refused (nothing routed) — the verbs are listed whenever the chief's
// dispatch is on for anyone, as dispatch_request's are, and the call decides; a
// batch the CHIEF made (route_many) reads as missing on session_route_answers;
// and a malformed or unknown batch id is refused naming the argument.
func TestSessionRouteIsTheOptedInOwnersOwnSessionsOnly(t *testing.T) {
	f, tok := sessionRouteFixture(t, false)
	routes, _ := f.ownersRoutesAndRows(t)
	out, isErr := f.mirrorTool(t, tok, otherRouteSID, sessionRouteTool, map[string]any{"subjects": []string{"mirror:" + routeSID}, "text": "hi"})
	if !isErr || !strings.Contains(out, sessionRouteOptOut) {
		t.Fatalf("an owner who did not opt in: %s", out)
	}
	if r2, _ := f.ownersRoutesAndRows(t); r2 != routes {
		t.Fatal("a refused call made a route")
	}

	g, gtok := sessionRouteFixture(t, true)
	if names := g.mirrorToolNames(t, gtok); !slices.Contains(names, sessionRouteTool) || !slices.Contains(names, sessionRouteAnswersTool) {
		t.Fatalf("not listed for an opted-in owner: %v", names)
	}
	// A chief's batch member, made by the chief's own route (route_many's
	// store call), is not the session door's to read.
	chat := g.chiefChat(t)
	msg := g.typed(t, g.owner, "Ask them which task.")
	batch := plugins.NewBatchID()
	r, err := g.plugins.CreateRequestRouteFrom(g.asOwner, g.chief.ID, g.owner, plugins.RouteRequest{Text: "Which task?", MessageID: msg.ID,
		SessionID: chat.ID, BatchID: batch}, plugins.RouteTarget{Kind: "mirror", Key: routeSID, Host: "tower"}, RequestRouteTimeout)
	if err != nil || r.BatchID != batch {
		t.Fatalf("control: the chief's batch member: %+v %v", r, err)
	}
	for _, id := range []string{batch, "rb_" + strings.Repeat("0", 24), "nonsense"} {
		out, isErr := g.mirrorTool(t, gtok, otherRouteSID, sessionRouteAnswersTool, map[string]any{"batch_id": id})
		if !isErr || !strings.Contains(out, id) || !strings.Contains(out, "of your owner's sessions: session_route_answers takes the batch_id") {
			t.Errorf("batch %s: %s", id, out)
		}
	}
}

// TestASessionRouteThatTimesOutReadsAsNoReplyAndOwesNothing: the deadline
// passes with no answer; the sweep times the route out and clears what the
// end wrote (it has no chief to hand anything back to), and the sender reads
// the session as no reply, saying why, with done.
func TestASessionRouteThatTimesOutReadsAsNoReplyAndOwesNothing(t *testing.T) {
	f, tok := sessionRouteFixture(t, true)
	res, out := f.sessionRoute(t, tok, otherRouteSID, []string{"mirror:" + routeSID}, "Which task do you work under?")
	if len(res.Routed) != 1 {
		t.Fatalf("session_route: %s", out)
	}
	id := res.Routed[0].RouteID
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE session_routes SET timeout_at = now() - interval '1 second'
		WHERE route_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := f.srv.RouteTimeoutPass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	r, err := f.plugins.Route(f.asOwner, id)
	if err != nil || r.State != plugins.RouteTimedOut {
		t.Fatalf("the route after its deadline: %+v %v", r, err)
	}
	if hb := f.handBackOwed(t, id); hb != "" {
		t.Fatalf("a timed-out session route still owes %q", hb)
	}
	got, raw := f.sessionAnswers(t, tok, otherRouteSID, res.BatchID)
	if !got.Done || got.Answered != 0 || got.Sessions[0].State != "no_reply" || got.Sessions[0].Why == "" ||
		!strings.Contains(got.Answers, "[mirror:"+routeSID+"] no reply (") {
		t.Fatalf("answers after the deadline: %s", raw)
	}
}
