package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sendqueue"
)

// call_invite (call_invite.go) through the real server against a real
// Postgres: the chief's call over the real /mcp door, the HQ check against a
// stub HQ reached through the owner's own `hq` connector and the connector
// policy's guarded dialer, the request route and its send-queue row, the
// owner's card for a teammate's ask, and the paste's re-check.

const (
	testInviteID     = int64(17)
	testRecordingID  = int64(4123)
	testInviteReason = "It wrote the changelog migration list we are talking about."
	testHQSecret     = "hq_FAKE-call-invite-secret-5d1e"
)

// stubHQ is HQ's invite route: GET /api/v1/call-agents/invites/{id}. Its
// knobs say what the next answer is; it records every request it saw.
type stubHQ struct {
	mu sync.Mutex
	// status is the answer's HTTP status (200 by default); down aborts the
	// connection with no answer at all.
	status int
	down   bool
	// The invite as HQ describes it.
	id           int64
	live         bool
	state        string
	askerIsOwner bool
	// codeSHA is the code_sha256 answered ("" = the SHA-256 of testInviteCode).
	codeSHA string
	expires time.Time
	// seen is each request's method, path (with query) and Authorization.
	seen []string
}

func (h *stubHQ) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.seen = append(h.seen, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
	down, status := h.down, h.status
	sum := sha256.Sum256([]byte(testInviteCode))
	code := hex.EncodeToString(sum[:])
	if h.codeSHA != "" {
		code = h.codeSHA
	}
	body, _ := json.Marshal(map[string]any{"invite_id": h.id, "live": h.live, "state": h.state, "room": "call-1-2",
		"recording_id": testRecordingID, "asker_is_owner": h.askerIsOwner, "expires_at": h.expires.UTC().Format(time.RFC3339),
		"created_at": h.expires.Add(-15 * time.Minute).UTC().Format(time.RFC3339), "code_sha256": code,
		"inviter": map[string]any{"agent_id": 7, "name": "chief", "label": "chief (agent of someone)", "open": true}})
	h.mu.Unlock()
	if down {
		panic(http.ErrAbortHandler) // the connection drops: no HTTP answer
	}
	if status == http.StatusNotFound {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"no such invite","code":"not_found"}`))
		return
	}
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func (h *stubHQ) set(f func(*stubHQ)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f(h)
}

func (h *stubHQ) requests() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.seen...)
}

// newCallInviteFixture is the proposal fixture (a running chief, the
// attention store, routing without plugins) with the owner's `hq` connector
// pointing at a stub HQ that answers invite testInviteID live, asked by the
// owner, expiring in 15 minutes; and the window idle.
func newCallInviteFixture(t *testing.T) (*routeFixture, *answerTurnPod, *stubHQ, *time.Time) {
	t.Helper()
	f, pod := newProposalFixture(t)
	hq := &stubHQ{status: http.StatusOK, id: testInviteID, live: true, state: "live", askerIsOwner: true,
		expires: time.Now().Add(15 * time.Minute)}
	up := httptest.NewServer(hq)
	t.Cleanup(up.Close)
	_, port, _ := net.SplitHostPort(up.Listener.Addr().String())
	f.srv.ext.ConnectorPolicy = connectors.Policy{AllowLoopback: true, InsecureHTTP: true,
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}}
	if _, err := f.store.CreateConnector(f.asOwner, connectors.NewConnector{Name: "hq", Hosts: []string{"hq.fake.test:" + port},
		Scheme: connectors.SchemeBearer, Secret: testHQSecret}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	f.srv.sendQueueClock = func() time.Time { return now }
	f.mirror.set(func(m *routeMirror) {
		m.state = &mirror.AgentState{Status: mirror.StatusIdle, Since: 1000, Observed: now.Add(-10 * time.Second)}
	})
	return f, pod, hq, &now
}

// inviteArgs is call_invite's arguments for subject sub.
func inviteArgs(sub, code, reason string) map[string]any {
	return inviteArgsFor(testInviteID, sub, code, reason)
}

// inviteArgsFor is inviteArgs for invite id (an invite is routed once, so a
// test that routes several uses several ids, and sets the stub's id to match).
func inviteArgsFor(id int64, sub, code, reason string) map[string]any {
	return map[string]any{"session": sub, "invite_id": id, "invite_code": code, "reason": reason}
}

// chiefAsks is how many attention asks the chief has raised.
func (f *routeFixture) chiefAsks(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM attention_asks WHERE agent_id = $1`,
		f.chief.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestACallInviteTheOwnerAskedForIsQueuedWithNoCardAndPastedOnceIdle: HQ says
// the owner asked (asker_is_owner) and the invite is live with this code, so
// call_invite answers queued, raises no card, and makes ONE call-invite route
// whose paste is muster's prompt (the recording and code HQ vouched for, the
// reason as the fenced body), pasted only once the window has been idle for
// the send queue's wait — after HQ is asked again at the paste. HQ was asked
// with the owner's own token, by the invite's id, never by its code.
//
// RED by mutation: hq.AskerIsOwner's branch inverted (a card, nothing queued);
// the route's CallInviteID not written (insertRouteTx: route.CallInviteID 0,
// so the paste skips HQ: 1 request instead of 2); routeTimeout's call-invite
// case removed (a 4-hour deadline); the code put in the URL (the seen request
// carries it).
func TestACallInviteTheOwnerAskedForIsQueuedWithNoCardAndPastedOnceIdle(t *testing.T) {
	f, _, hq, now := newCallInviteFixture(t)
	if names := f.chiefToolNames(t); !strings.Contains(","+strings.Join(names, ",")+",", ","+callInviteToolName+",") {
		t.Fatalf("the chief's tools/list lacks call_invite: %v", names)
	}
	text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs("mirror:"+routeSID, testInviteCode, testInviteReason))
	if isErr {
		t.Fatalf("call_invite refused a live invite the owner asked for: %s", text)
	}
	var res struct {
		Status  string `json:"status"`
		RouteID string `json:"route_id"`
	}
	if err := json.Unmarshal([]byte(text), &res); err != nil || res.Status != "queued" || !plugins.ValidRouteID(res.RouteID) {
		t.Fatalf("call_invite's answer: %s", text)
	}
	if n := f.chiefAsks(t); n != 0 {
		t.Errorf("%d cards raised for an invite the owner asked for, want none", n)
	}
	r := f.routeState(t, res.RouteID)
	if !r.IsCallInvite() || r.CallInviteID != testInviteID || r.TargetKey != routeSID || r.State != plugins.RouteRouted ||
		r.RequestText != "call invite #17 (HQ recording 4123): "+testInviteReason {
		t.Fatalf("the route row: %+v", r)
	}
	if got := r.TimeoutAt.Sub(r.CreatedAt); got < 13*time.Minute || got > 16*time.Minute {
		t.Errorf("the route's deadline is %s after it, want the invite's own 15 minutes", got)
	}
	reqs := hq.requests()
	if len(reqs) != 1 || reqs[0] != "GET /api/v1/call-agents/invites/17 Bearer "+testHQSecret {
		t.Fatalf("HQ saw %q, want one GET of the invite by id with the owner's token", reqs)
	}
	items := f.queued(t)
	if len(items) != 1 || r.SendQueueID == nil || *r.SendQueueID != items[0].ID {
		t.Fatalf("queued %+v for route %+v", items, r)
	}
	body := items[0].Body
	b, ok := plugins.ParseRoutedBlock(body)
	if !ok || b.Kind != plugins.RoutedKindRequest || b.RouteID != res.RouteID || b.Body != testInviteReason {
		t.Errorf("the paste does not read back as the call-invite block: %+v %v", b, ok)
	}
	for _, w := range []string{CallInvitePromptVersion, "call_agent_join with session_id 4123, invite_code " + testInviteCode,
		"call_agent_wait", "call_agent_say", "call_agent_leave", "|   body: " + testInviteReason} {
		if !strings.Contains(body, w) {
			t.Errorf("the paste lacks %q:\n%s", w, body)
		}
	}
	if _, err := mirror.SanitizePaste(body); err != nil {
		t.Fatalf("the block cannot be pasted: %v", err)
	}
	d := f.srv.newSendQueueDispatcher()
	if _, err := d.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := f.mirror.pastes(); n != 0 {
		t.Fatalf("pasted %d time(s) before the idle wait", n)
	}
	*now = now.Add(f.srv.sendQueueIdle())
	if _, err := d.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := f.mirror.pastes(); n != 1 {
		t.Fatalf("pasted %d time(s) once idle past the wait, want 1", n)
	}
	if reqs := hq.requests(); len(reqs) != 2 || reqs[1] != reqs[0] {
		t.Errorf("HQ saw %q, want the paste's own re-check, the same GET", reqs)
	}
	for _, q := range hq.requests() {
		if strings.Contains(q, testInviteCode) || strings.Contains(q, "?") {
			t.Errorf("the invite code (or a query) reached HQ's URL: %q", q)
		}
	}
}

// TestACallInviteToABusySessionWaitsForIdle: the session is working, so the
// invite is queued (call_invite answers queued) and not pasted while it stays
// busy, however long; once it has been idle for the wait, it is pasted.
//
// RED by mutation: routing the invite around the send queue (a direct paste),
// or the queue's own idle rule (sendqueue.Decide) pasting into a busy window.
func TestACallInviteToABusySessionWaitsForIdle(t *testing.T) {
	f, _, _, now := newCallInviteFixture(t)
	f.mirror.set(func(m *routeMirror) {
		m.state = &mirror.AgentState{Status: mirror.StatusBusy, Since: 1000, Observed: now.Add(-time.Second)}
	})
	text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs("mirror:"+routeSID, testInviteCode, testInviteReason))
	if isErr || !strings.Contains(text, `"status":"queued"`) {
		t.Fatalf("call_invite to a busy session: %s", text)
	}
	d := f.srv.newSendQueueDispatcher()
	for i := 0; i < 2; i++ {
		*now = now.Add(f.srv.sendQueueIdle())
		f.mirror.set(func(m *routeMirror) {
			m.state = &mirror.AgentState{Status: mirror.StatusBusy, Since: 1000, Observed: now.Add(-time.Second)}
		})
		if _, err := d.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.mirror.pastes(); n != 0 {
		t.Fatalf("pasted %d time(s) into a busy session", n)
	}
	f.mirror.set(func(m *routeMirror) {
		m.state = &mirror.AgentState{Status: mirror.StatusIdle, Since: 2000, Observed: now.Add(-time.Second)}
	})
	if _, err := d.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(f.srv.sendQueueIdle())
	if _, err := d.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := f.mirror.pastes(); n != 1 {
		t.Fatalf("pasted %d time(s) once the session went idle, want 1", n)
	}
}

// TestCallInviteChecksTheInviteWithHQ: each HQ answer that does not vouch for
// the invite is refused with its own reason, queues nothing, makes no route
// and raises no card; the live answer (the positive control, last) is queued.
//
// RED by mutation, per row: the !Live check removed (expired, used,
// inviter_gone and the unreadable state would queue); the hash compare
// removed (mismatch would queue); 404 read as "unavailable" (invite_unknown's
// code); 401/403 read as "unavailable" (the token rows answer hq_unavailable,
// the retryable code, instead of hq_token_refused); the transport error
// swallowed as live (down); the invite-id check
// removed (the wrong-id answer would queue); the ErrNotFound branch of the
// connector read removed (no_hq_connector would read hq_unavailable).
func TestCallInviteChecksTheInviteWithHQ(t *testing.T) {
	f, _, hq, _ := newCallInviteFixture(t)
	sub := "mirror:" + routeSID
	other := sha256.Sum256([]byte("cai_" + strings.Repeat("Z", 43)))
	reset := func(h *stubHQ) {
		h.status, h.down, h.id, h.live, h.state, h.askerIsOwner, h.codeSHA = http.StatusOK, false, testInviteID, true, "live", true, ""
	}
	for _, c := range []struct {
		name string
		set  func(*stubHQ)
		want string
	}{
		{"expired", func(h *stubHQ) { h.live, h.state = false, "expired" }, "invite_not_live:expired"},
		{"used", func(h *stubHQ) { h.live, h.state = false, "used" }, "invite_not_live:used"},
		{"inviter gone", func(h *stubHQ) { h.live, h.state = false, "inviter_gone" }, "invite_not_live:inviter_gone"},
		{"an unreadable state", func(h *stubHQ) { h.live, h.state = false, "Gone! <b>" }, "invite_not_live:unknown"},
		{"another code's hash", func(h *stubHQ) { h.codeSHA = hex.EncodeToString(other[:]) }, RefusedInviteMismatch},
		{"not found", func(h *stubHQ) { h.status = http.StatusNotFound }, RefusedInviteUnknown},
		{"HQ down", func(h *stubHQ) { h.down = true }, RefusedHQUnavailable},
		{"HQ failing", func(h *stubHQ) { h.status = http.StatusBadGateway }, RefusedHQUnavailable},
		{"the token unauthorized", func(h *stubHQ) { h.status = http.StatusUnauthorized }, RefusedHQTokenRefused},
		{"the token forbidden", func(h *stubHQ) { h.status = http.StatusForbidden }, RefusedHQTokenRefused},
		{"another invite's answer", func(h *stubHQ) { h.id = testInviteID + 1 }, RefusedHQUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			hq.set(reset)
			hq.set(c.set)
			routes, rows := f.ownersRoutesAndRows(t)
			asks, seen := f.chiefAsks(t), len(hq.requests())
			text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs(sub, testInviteCode, testInviteReason))
			if !isErr || refusedAs(text) != c.want {
				t.Fatalf("call_invite: %s\nwant refused %q", text, c.want)
			}
			if r2, q2 := f.ownersRoutesAndRows(t); r2 != routes || q2 != rows || f.chiefAsks(t) != asks {
				t.Errorf("a refused invite left %d routes (was %d), %d rows (was %d), %d cards (was %d)", r2, routes, q2, rows, f.chiefAsks(t), asks)
			}
			if n := len(hq.requests()) - seen; n != 1 {
				t.Errorf("HQ was asked %d times, want once", n)
			}
		})
	}
	t.Run("no hq connector", func(t *testing.T) {
		hq.set(reset)
		seen := len(hq.requests())
		if err := f.store.DeleteConnector(f.asOwner, "hq"); err != nil {
			t.Fatal(err)
		}
		text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs(sub, testInviteCode, testInviteReason))
		if !isErr || refusedAs(text) != RefusedNoHQConnector || len(hq.requests()) != seen {
			t.Fatalf("call_invite with no hq connector: %s (HQ asked %d times)", text, len(hq.requests())-seen)
		}
	})
}

// TestACallInviteCodeOfTheWrongShapeNeverReachesHQ: arguments of the wrong
// shape — a code that is not cai_ and 43 base64url characters, a reason that
// is empty, over 200 characters, or not one line (a newline anywhere, even
// trailing, a carriage return, a tab, an escape, a Unicode line separator), no
// invite id, no session — are refused bad_arguments before HQ is asked
// anything. Control: the right shape (a plain 200-character reason) asks HQ
// once.
//
// RED by mutation: callInviteCodeRE loosened to any string (the bad codes ask
// HQ); the code check moved after checkCallInvite (HQ is asked);
// cleanCallInviteReason's control-character check removed (every one-line
// row is accepted and asks HQ; the trailing newline only because TrimSpace
// then cleans it, which is the silent cleaning this refuses); the check run
// on the trimmed reason instead of the raw one (the trailing-newline row).
func TestACallInviteCodeOfTheWrongShapeNeverReachesHQ(t *testing.T) {
	f, _, hq, _ := newCallInviteFixture(t)
	sub := "mirror:" + routeSID
	for name, args := range map[string]map[string]any{
		"a short code":            inviteArgs(sub, "cai_short", testInviteReason),
		"a 44-character code":     inviteArgs(sub, testInviteCode+"x", testInviteReason),
		"another prefix":          inviteArgs(sub, "xyz_"+strings.TrimPrefix(testInviteCode, "cai_"), testInviteReason),
		"a slash in the code":     inviteArgs(sub, "cai_"+strings.Repeat("a", 42)+"/", testInviteReason),
		"an empty reason":         inviteArgs(sub, testInviteCode, "   "),
		"a 201-character reason":  inviteArgs(sub, testInviteCode, strings.Repeat("é", 201)),
		"no invite id":            {"session": sub, "invite_code": testInviteCode, "reason": testInviteReason},
		"a session of no shape":   inviteArgs("session-five", testInviteCode, testInviteReason),
		"no reason":               {"session": sub, "invite_id": testInviteID, "invite_code": testInviteCode},
		"an invite id of zero":    {"session": sub, "invite_id": 0, "invite_code": testInviteCode, "reason": testInviteReason},
		"a code that is a number": {"session": sub, "invite_id": testInviteID, "invite_code": 5, "reason": testInviteReason},
		"a newline in the reason": inviteArgs(sub, testInviteCode, "It wrote\nthe changelog job."),
		"a trailing newline":      inviteArgs(sub, testInviteCode, "It wrote the changelog job.\n"),
		"a carriage return":       inviteArgs(sub, testInviteCode, "It wrote\rthe changelog job."),
		"a tab in the reason":     inviteArgs(sub, testInviteCode, "It wrote\tthe changelog job."),
		"an escape in the reason": inviteArgs(sub, testInviteCode, "It wrote \x1b[31mthe changelog job."),
		"a line separator":        inviteArgs(sub, testInviteCode, "It wrote\u2028the changelog job."),
	} {
		text, isErr := f.chiefMCP(t, callInviteToolName, args)
		if !isErr || refusedAs(text) != RefusedBadArguments {
			t.Errorf("%s: %s, want refused bad_arguments", name, text)
		}
	}
	if n := len(hq.requests()); n != 0 {
		t.Fatalf("HQ was asked %d times for arguments of the wrong shape", n)
	}
	// Control: a 200-character reason and the right code reach HQ.
	if text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs(sub, testInviteCode, strings.Repeat("é", 200))); isErr {
		t.Fatalf("control: the right shape was refused: %s", text)
	}
	if n := len(hq.requests()); n != 1 {
		t.Fatalf("control: HQ was asked %d times for the right shape, want once", n)
	}
}

// TestACallInviteGoesOnlyToASessionRouteToSessionCouldReach: a session no
// window shows, an agent, a window muster started for the chief, and a
// read-only host are each refused with route_to_session's own reason, BEFORE
// HQ is asked, and nothing is routed. A worker agent of the same owner is not
// offered the tool and is refused it by name; the chief's in-process
// (gateway) call is refused too. Control: the reachable session is queued.
//
// RED by mutation: the resolveRouteTarget call removed from toolCallInvite
// (HQ is asked first; routeItem would still refuse, but after it); the
// chief-only flag dropped from the registry (the worker is offered it); the
// isInProcessToolCall refusal removed (the gateway call reaches HQ).
func TestACallInviteGoesOnlyToASessionRouteToSessionCouldReach(t *testing.T) {
	f, _, hq, _ := newCallInviteFixture(t)
	// The fixture's host shows routeSID and otherRouteSID (the proposal
	// fixture's second window); unshownRouteSID is in no window.
	const unshownRouteSID = "c0ffee00-0000-4000-8000-0000000000c1"
	for _, c := range []struct {
		name, sub string
		knob      func(*routeMirror)
		want      string
	}{
		{"a session no window shows", "mirror:" + unshownRouteSID, nil, RefusedWindowGone},
		{"a window holding another conversation", "mirror:" + routeSID, func(m *routeMirror) { m.claudeSession = otherRouteSID }, RefusedWindowGone},
		{"an agent", "agent:" + strconv.FormatInt(f.worker.ID, 10), nil, RefusedUnsupported},
		{"a window muster started for the chief", "mirror:" + routeSID, func(m *routeMirror) { m.dispatch = 7 }, RefusedDispatchedWindow},
		{"a read-only host", "mirror:" + routeSID, func(m *routeMirror) { m.interactive = false }, RefusedHostNotInteractve},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.knob != nil {
				f.mirror.set(c.knob)
				t.Cleanup(func() {
					f.mirror.set(func(m *routeMirror) { m.claudeSession, m.dispatch, m.interactive = "", 0, true })
				})
			}
			routes, rows := f.ownersRoutesAndRows(t)
			text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs(c.sub, testInviteCode, testInviteReason))
			if !isErr || refusedAs(text) != c.want {
				t.Fatalf("call_invite to %s: %s, want refused %s", c.sub, text, c.want)
			}
			if r2, q2 := f.ownersRoutesAndRows(t); r2 != routes || q2 != rows {
				t.Errorf("a refused target left %d routes, %d rows (was %d, %d)", r2, q2, routes, rows)
			}
		})
	}
	if n := len(hq.requests()); n != 0 {
		t.Fatalf("HQ was asked %d times for targets that cannot take it", n)
	}
	// The worker: not offered, and refused by name.
	raw, _ := json.Marshal(inviteArgs("mirror:"+routeSID, testInviteCode, testInviteReason))
	if got := f.srv.dispatchAgentTool(f.asOwner, f.worker, callInviteToolName, string(raw)); got != toolErr("%s is available to your owner's chief agent only", callInviteToolName) {
		t.Errorf("a worker calling call_invite: %s", got)
	}
	for _, d := range f.srv.MCPToolDefsFor(f.asOwner, f.worker) {
		if d.Name == callInviteToolName {
			t.Errorf("a worker is offered call_invite")
		}
	}
	// The chief on the gateway path (in-process): refused, HQ not asked.
	if got := f.srv.AgentToolDispatch(f.asOwner, f.chief)(callInviteToolName, string(raw)); refusedAs(got) != RefusedUnsupported {
		t.Errorf("the chief's in-process call_invite: %s", got)
	}
	if n := len(hq.requests()); n != 0 {
		t.Fatalf("HQ was asked %d times by refused callers", n)
	}
	// Control: the reachable session takes it.
	if text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs("mirror:"+routeSID, testInviteCode, testInviteReason)); isErr {
		t.Fatalf("control: the reachable session was refused: %s", text)
	}
}

// TestATeammatesCallInviteWaitsForTheOwnersCard: HQ does not confirm the
// owner asked (asker_is_owner false: a teammate asked, or no ask was named),
// so call_invite answers awaiting_approval and raises ONE card — muster's
// question (pinned literally: it never says who asked), its two buttons, the
// session and the reason
// in muster's block — and queues nothing. The owner's approval routes and
// queues muster's prompt WITHOUT asking HQ (the card carries what HQ vouched
// for when it was raised); HQ is asked once, at the paste, which goes ahead
// once idle, and the chief's delivered answer says so. A "Don't invite"
// sends nothing and asks HQ nothing. An approval of an invite that died
// while the card waited is routed, then dropped at the paste (never pasted,
// the route failed with HQ's reason). Each subtest uses its own invite (an
// invite is routed once).
//
// RED by mutation: callInviteCardQuestion reworded (the literal); the
// !AskerIsOwner branch removed (queued with no card);
// makeProposedRoute's call_invite branch removed (the approval routes the
// reason as a plain request: the route is no call invite, the paste asks HQ
// nothing); a checkCallInvite put back into makeApprovedCallInvite (the
// approval asks HQ: "the approval asked HQ 1 times, want none"); the
// proposal's InviteRecordingID not stored (the approval is refused: "the
// card carries no call invite"); callInviteDeliveryLine not wired (the
// delivered answer lacks it).
func TestATeammatesCallInviteWaitsForTheOwnersCard(t *testing.T) {
	f, pod, hq, now := newCallInviteFixture(t)
	hq.set(func(h *stubHQ) { h.askerIsOwner = false })
	sub := "mirror:" + routeSID
	call := func(id int64) attention.Ask {
		t.Helper()
		hq.set(func(h *stubHQ) { h.id = id })
		text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgsFor(id, sub, testInviteCode, testInviteReason))
		var res struct {
			Status string `json:"status"`
			AskID  int64  `json:"ask_id"`
		}
		if isErr || json.Unmarshal([]byte(text), &res) != nil || res.Status != "awaiting_approval" || res.AskID <= 0 {
			t.Fatalf("call_invite for a teammate's ask: %s", text)
		}
		a, err := f.srv.ext.Attention.Get(f.asOwner, res.AskID)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}

	t.Run("approved", func(t *testing.T) {
		card := call(testInviteID)
		p := card.Proposes
		if p == nil || p.Tool != callInviteToolName || p.Subject != sub || p.Text != testInviteReason || p.InviteID != testInviteID ||
			p.InviteCode != testInviteCode || p.InviteRecordingID != testRecordingID || p.InviteExpiresAt == "" ||
			card.Question != "Not confirmed as asked by you: your chief wants to pull one of your sessions into the HQ call. Invite it?" ||
			strings.Join(card.Options, "|") != callInviteApprove+"|"+callInviteDecline {
			t.Fatalf("the card: %+v (proposal %+v)", card, p)
		}
		if routes, rows := f.ownersRoutesAndRows(t); routes != 0 || rows != 0 {
			t.Fatalf("a teammate's invite queued %d routes, %d rows before the owner approved", routes, rows)
		}
		seen := len(hq.requests())
		pod.inTurn()
		if err := f.answerAs(authz.ViaSession, card.ID, callInviteApprove, attention.AnswerSource{}); err != nil {
			t.Fatalf("the owner's approval: %v", err)
		}
		if n := len(hq.requests()) - seen; n != 0 {
			t.Errorf("the approval asked HQ %d times, want none (the paste asks)", n)
		}
		routes := f.ownersRoutes(t)
		if len(routes) != 1 || !routes[0].IsCallInvite() || routes[0].CallInviteID != testInviteID || routes[0].TargetKey != routeSID {
			t.Fatalf("routes after the approval: %+v", routes)
		}
		a, err := f.srv.ext.Attention.Get(f.asOwner, card.ID)
		if err != nil || a.ProposalOutcome != "routed:"+routes[0].RouteID {
			t.Fatalf("the card's outcome %q (%v)", a.ProposalOutcome, err)
		}
		items := f.queued(t)
		if len(items) != 1 || !strings.Contains(items[0].Body, "invite_code "+testInviteCode) {
			t.Fatalf("queued %+v, want the call-invite prompt", items)
		}
		*now = now.Add(f.srv.sendQueueIdle())
		if _, err := f.srv.newSendQueueDispatcher().Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if n := f.mirror.pastes(); n != 1 {
			t.Fatalf("pasted %d time(s) after the approval, want 1", n)
		}
		if n := len(hq.requests()) - seen; n != 1 {
			t.Errorf("HQ was asked %d times by the approval and the paste, want once (the paste)", n)
		}
		f.srv.WaitForAttentionDeliveries()
		turns := pod.taken()
		if len(turns) == 0 || !strings.Contains(turns[len(turns)-1], " Your owner approved the call invite, so muster has ALREADY queued "+
			"its call-invite prompt for "+sub+" (route_id "+routes[0].RouteID+")") {
			t.Errorf("the delivered answer does not tell the chief: %q", turns)
		}
	})

	t.Run("declined", func(t *testing.T) {
		card := call(testInviteID + 1)
		routes, rows := f.ownersRoutesAndRows(t)
		seen := len(hq.requests())
		pod.inTurn()
		if err := f.answerAs(authz.ViaSession, card.ID, callInviteDecline, attention.AnswerSource{}); err != nil {
			t.Fatal(err)
		}
		f.srv.WaitForAttentionDeliveries()
		if r2, q2 := f.ownersRoutesAndRows(t); r2 != routes || q2 != rows || len(hq.requests()) != seen {
			t.Errorf("a declined invite: %d routes, %d rows (was %d, %d); HQ asked %d more times", r2, q2, routes, rows, len(hq.requests())-seen)
		}
		turns := pod.taken()
		if len(turns) == 0 || !strings.Contains(turns[len(turns)-1], " muster sent nothing for the call invite: your owner did not approve it.") {
			t.Errorf("the delivered decline does not say nothing was sent: %q", turns)
		}
	})

	t.Run("approved after the invite died", func(t *testing.T) {
		card := call(testInviteID + 2)
		hq.set(func(h *stubHQ) { h.live, h.state = false, "inviter_gone" })
		t.Cleanup(func() { hq.set(func(h *stubHQ) { h.live, h.state = true, "live" }) })
		routes, rows := f.ownersRoutesAndRows(t)
		seen, pasted := len(hq.requests()), f.mirror.pastes()
		pod.inTurn()
		if err := f.answerAs(authz.ViaSession, card.ID, callInviteApprove, attention.AnswerSource{}); err != nil {
			t.Fatal(err)
		}
		if n := len(hq.requests()) - seen; n != 0 {
			t.Errorf("the approval of a dead invite asked HQ %d times, want none", n)
		}
		r2, q2 := f.ownersRoutesAndRows(t)
		if r2 != routes+1 || q2 != rows+1 {
			t.Fatalf("an approval of a dead invite made %d routes, %d rows (was %d, %d), want one more of each (queued, checked at paste)", r2, q2, routes, rows)
		}
		a, err := f.srv.ext.Attention.Get(f.asOwner, card.ID)
		if err != nil || !strings.HasPrefix(a.ProposalOutcome, "routed:") {
			t.Fatalf("the card's outcome %q (%v), want routed", a.ProposalOutcome, err)
		}
		routeID := strings.TrimPrefix(a.ProposalOutcome, "routed:")
		// the paste itself, of the row the approval queued (the session idle)
		if out := f.deliver(t); out.Sent || out.Superseded || out.Detail != "Not sent: the call invite is no longer live (HQ says inviter_gone)." {
			t.Fatalf("the paste of a dead invite approved on the card: %+v", out)
		}
		if n := f.mirror.pastes() - pasted; n != 0 {
			t.Fatalf("a dead invite approved on the card was pasted %d time(s)", n)
		}
		if n := len(hq.requests()) - seen; n != 1 {
			t.Errorf("HQ was asked %d times, want once (at the paste)", n)
		}
		if r := f.routeState(t, routeID); r.State != plugins.RouteFailed || r.Error != "the call invite is no longer live (HQ says inviter_gone)" {
			t.Fatalf("the route of a dead invite after the paste check: %+v", r)
		}
	})
}

// TestAPasteTimeCheckDropsADeadInvite: an invite queued live and dead by the
// time its paste would be made (the chief left the call) is NEVER pasted: the
// row's outcome says why, the route fails with that reason, owing the chief
// the hand-back that tells it.
//
// RED by mutation: the IsCallInvite branch removed from sendQueueRoutedGate
// (it is pasted); callInvitePasteGate returning "" on a dead invite (pasted);
// its FailRoute removed (the route stays routed, nothing owed).
func TestAPasteTimeCheckDropsADeadInvite(t *testing.T) {
	f, _, hq, _ := newCallInviteFixture(t)
	text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs("mirror:"+routeSID, testInviteCode, testInviteReason))
	if isErr {
		t.Fatalf("call_invite: %s", text)
	}
	var res struct {
		RouteID string `json:"route_id"`
	}
	_ = json.Unmarshal([]byte(text), &res)
	hq.set(func(h *stubHQ) { h.live, h.state = false, "inviter_gone" })
	out := f.deliver(t)
	if out.Sent || out.Superseded || out.Detail != "Not sent: the call invite is no longer live (HQ says inviter_gone)." {
		t.Fatalf("the paste of a dead invite: %+v", out)
	}
	if n := f.mirror.pastes(); n != 0 {
		t.Fatalf("a dead invite was pasted %d time(s)", n)
	}
	r := f.routeState(t, res.RouteID)
	if r.State != plugins.RouteFailed || r.Error != "the call invite is no longer live (HQ says inviter_gone)" {
		t.Fatalf("the route after a dropped paste: %+v", r)
	}
	why, owed, err := f.plugins.HandBackOwed(f.asOwner, res.RouteID)
	if err != nil || !owed || why != r.Error {
		t.Errorf("the hand-back owed: %q %v (%v), want the reason, owed", why, owed, err)
	}
	if got := f.srv.handBackText(f.asOwner, r, why, false); got != callInviteHandBack(why) ||
		!strings.Contains(got, "ask HQ for a new invite (call_agent_invite) and call call_invite again") {
		t.Errorf("the chief's hand-back: %q", got)
	}
}

// TestAPasteTimeCheckWaitsWhileHQIsUnreachable: HQ cannot be asked at the
// moment of the paste, so nothing is pasted, the row goes back to queued
// (Superseded) and the route stays routed; once HQ answers live, the paste is
// made.
//
// RED by mutation: sendQueueDeliver's SendQueueCallInviteWait case removed
// (the row ends failed: Superseded false); callInvitePasteGate treating
// hq_unavailable as dead (the route fails).
func TestAPasteTimeCheckWaitsWhileHQIsUnreachable(t *testing.T) {
	f, _, hq, _ := newCallInviteFixture(t)
	text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs("mirror:"+routeSID, testInviteCode, testInviteReason))
	if isErr {
		t.Fatalf("call_invite: %s", text)
	}
	var res struct {
		RouteID string `json:"route_id"`
	}
	_ = json.Unmarshal([]byte(text), &res)
	hq.set(func(h *stubHQ) { h.down = true })
	out := f.deliver(t)
	if out.Sent || !out.Superseded || out.Detail != SendQueueCallInviteWait {
		t.Fatalf("the paste with HQ unreachable: %+v, want back to queued", out)
	}
	if n := f.mirror.pastes(); n != 0 {
		t.Fatalf("pasted %d time(s) with HQ unreachable", n)
	}
	if r := f.routeState(t, res.RouteID); r.State != plugins.RouteRouted {
		t.Fatalf("the route with HQ unreachable: %s, want still routed", r.State)
	}
	hq.set(func(h *stubHQ) { h.down = false })
	if out := f.deliver(t); !out.Sent {
		t.Fatalf("the paste once HQ answers: %+v", out)
	}
	if n := f.mirror.pastes(); n != 1 {
		t.Fatalf("pasted %d time(s) once HQ answered, want 1", n)
	}
}

// TestACallInviteIsRoutedOnce: an invite already routed is refused
// invite_already_routed on a second call_invite — to the same session, to
// another session, and when HQ then does not confirm the owner asked (no card
// raised) — BEFORE HQ is asked, and the one route stays the only one.
//
// RED by mutation: toolCallInvite's CallInviteRoute read removed (the index
// still refuses the insert, but only after HQ is asked: HQ is asked 3 more
// times, not 0; and the unconfirmed-asker call raises a card instead of being
// refused); CallInviteRoute keyed on another column (it finds nothing: the
// same).
func TestACallInviteIsRoutedOnce(t *testing.T) {
	f, _, hq, _ := newCallInviteFixture(t)
	text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs("mirror:"+routeSID, testInviteCode, testInviteReason))
	if isErr || !strings.Contains(text, `"status":"queued"`) {
		t.Fatalf("control: the first call_invite: %s", text)
	}
	seen := len(hq.requests())
	for _, c := range []struct {
		name, sub string
		asker     bool
	}{
		{"the same session", "mirror:" + routeSID, true},
		{"another session", "mirror:" + otherRouteSID, true},
		{"an asker HQ does not confirm", "mirror:" + otherRouteSID, false},
	} {
		hq.set(func(h *stubHQ) { h.askerIsOwner = c.asker })
		text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs(c.sub, testInviteCode, testInviteReason))
		if !isErr || refusedAs(text) != RefusedInviteAlreadyRouted || !strings.Contains(text, "an invite works once") {
			t.Errorf("%s: a second call_invite of a routed invite: %s, want refused %s", c.name, text, RefusedInviteAlreadyRouted)
		}
	}
	if n := len(hq.requests()) - seen; n != 0 {
		t.Errorf("HQ was asked %d times about an invite already routed, want none", n)
	}
	if n := f.chiefAsks(t); n != 0 {
		t.Errorf("%d cards raised for an invite already routed, want none", n)
	}
	if routes := f.ownersRoutes(t); len(routes) != 1 || routes[0].CallInviteID != testInviteID {
		t.Fatalf("routes: %+v, want the first one only", routes)
	}
}

// TestTheDatabaseKeepsOneRoutePerCallInvite: a second insert of a route
// carrying an invite the owner already routed — through the store, past any
// tool check, to another session — fails with plugins.ErrCallInviteRouted.
// Control: the same insert with another invite id is made, so the refusal is
// the invite's and not the row's.
//
// RED by mutation: 0239's session_routes_one_route_per_call_invite index
// dropped (the insert succeeds); insertRouteTx's mapping of it removed (a raw
// unique-violation error, not ErrCallInviteRouted).
func TestTheDatabaseKeepsOneRoutePerCallInvite(t *testing.T) {
	f, _, _, _ := newCallInviteFixture(t)
	text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs("mirror:"+routeSID, testInviteCode, testInviteReason))
	if isErr {
		t.Fatalf("call_invite: %s", text)
	}
	routes := f.ownersRoutes(t)
	if len(routes) != 1 {
		t.Fatalf("routes: %+v", routes)
	}
	r := routes[0]
	// 🔴 The package's tests share one database and the route sweep reads
	// every owner's routes (ExpiredRoutes), so a route this test leaves routed
	// with a near deadline is timed out by ANOTHER test's sweep, miscounting
	// it. The deadline is long, and the control route is ended at once, owing
	// no hand-back.
	insert := func(invite int64) (plugins.Route, error) {
		return f.plugins.CreateRequestRouteFrom(f.asOwner, f.chief.ID, f.owner, plugins.RouteRequest{Text: "call invite again",
			MessageID: r.RequestMessageID, SessionID: r.ChiefSessionID, CallInviteID: invite},
			plugins.RouteTarget{Kind: plugins.RouteTargetMirror, Key: otherRouteSID, Label: "another session", Host: r.TargetHost}, 24*time.Hour)
	}
	if _, err := insert(testInviteID); !errors.Is(err, plugins.ErrCallInviteRouted) {
		t.Fatalf("a second route of invite %d: %v, want ErrCallInviteRouted", testInviteID, err)
	}
	control, err := insert(testInviteID + 50)
	if err != nil {
		t.Fatalf("control: a route of another invite: %v", err)
	}
	if _, err := f.plugins.FailRoute(f.asOwner, control.RouteID, "test control, ended", ""); err != nil {
		t.Fatalf("end the control route: %v", err)
	}
	if got, ok, err := f.plugins.CallInviteRoute(f.asOwner, f.owner, testInviteID); err != nil || !ok || got.RouteID != r.RouteID {
		t.Errorf("CallInviteRoute(%d): %+v %v %v, want the first route", testInviteID, got.RouteID, ok, err)
	}
}

// TestACardApprovedAfterItsInviteWasRoutedRoutesNothing: HQ did not confirm
// the owner asked, so a card waits; meanwhile the same invite is routed (a
// second call_invite, HQ now confirming the owner). The card's approval then
// makes no second route: its outcome is the invite_already_routed sentence.
//
// RED by mutation: 0239's unique index dropped (a second route of the invite
// is made: 2 routes); insertRouteTx's mapping or routeItem's
// ErrCallInviteRouted case removed (the outcome is "the route could not be
// made", not the sentence).
func TestACardApprovedAfterItsInviteWasRoutedRoutesNothing(t *testing.T) {
	f, pod, hq, _ := newCallInviteFixture(t)
	sub := "mirror:" + routeSID
	hq.set(func(h *stubHQ) { h.askerIsOwner = false })
	text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs(sub, testInviteCode, testInviteReason))
	var res struct {
		Status string `json:"status"`
		AskID  int64  `json:"ask_id"`
	}
	if isErr || json.Unmarshal([]byte(text), &res) != nil || res.Status != "awaiting_approval" {
		t.Fatalf("call_invite with the asker not confirmed: %s", text)
	}
	hq.set(func(h *stubHQ) { h.askerIsOwner = true })
	if text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs(sub, testInviteCode, testInviteReason)); isErr ||
		!strings.Contains(text, `"status":"queued"`) {
		t.Fatalf("control: the owner-confirmed call_invite while the card waits: %s", text)
	}
	pod.inTurn()
	if err := f.answerAs(authz.ViaSession, res.AskID, callInviteApprove, attention.AnswerSource{}); err != nil {
		t.Fatalf("the owner's approval: %v", err)
	}
	a, err := f.srv.ext.Attention.Get(f.asOwner, res.AskID)
	if err != nil || a.ProposalOutcome != "refused:"+callInviteAlreadyRoutedWhy {
		t.Fatalf("the card's outcome %q (%v), want refused: %s", a.ProposalOutcome, err, callInviteAlreadyRoutedWhy)
	}
	if routes := f.ownersRoutes(t); len(routes) != 1 {
		t.Fatalf("routes after the approval: %d, want the one route", len(routes))
	}
}

// TestAPasteTimeCheckBacksOffWhileHQIsDown: with HQ down, the dispatcher asks
// it once at the paste, then not again until the back-off has passed — 5 s,
// then 10, 20, 40, 80, then 120 s and 120 s again (the cap) — each time not
// one second before it and once at it, the row staying queued and the route
// routed throughout; once HQ answers, the paste is made. The clock is the
// queue's injected one.
//
// RED by mutation: sendQueueProbe's back-off check removed (HQ is asked on the
// tick a second before each delay ends); callInvitePasteGate not recording the
// failure (the same); the doubling or the cap changed (an ask comes a tick
// early or late against the literal delays).
func TestAPasteTimeCheckBacksOffWhileHQIsDown(t *testing.T) {
	f, _, hq, now := newCallInviteFixture(t)
	text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs("mirror:"+routeSID, testInviteCode, testInviteReason))
	if isErr {
		t.Fatalf("call_invite: %s", text)
	}
	var res struct {
		RouteID string `json:"route_id"`
	}
	_ = json.Unmarshal([]byte(text), &res)
	id := f.queued(t)[0].ID
	hq.set(func(h *stubHQ) { h.down = true })
	d := f.srv.newSendQueueDispatcher()
	tick := func(after time.Duration, wantAsks int, what string) {
		t.Helper()
		*now = now.Add(after)
		seen := len(hq.requests())
		if _, err := d.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if n := len(hq.requests()) - seen; n != wantAsks {
			t.Fatalf("%s: HQ asked %d times, want %d", what, n, wantAsks)
		}
		if row := f.queueRow(t, id); row.State != sendqueue.Queued || f.mirror.pastes() != 0 {
			t.Fatalf("%s: the row is %s (%q), %d pastes; want still queued, none", what, row.State, row.Detail, f.mirror.pastes())
		}
	}
	tick(f.srv.sendQueueIdle(), 1, "the first paste attempt")
	for _, delay := range []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second,
		80 * time.Second, 120 * time.Second, 120 * time.Second} {
		tick(delay-time.Second, 0, "a second before the "+delay.String()+" back-off ends")
		tick(time.Second, 1, "as the "+delay.String()+" back-off ends")
	}
	if r := f.routeState(t, res.RouteID); r.State != plugins.RouteRouted {
		t.Fatalf("the route while HQ is down: %s, want still routed", r.State)
	}
	hq.set(func(h *stubHQ) { h.down = false })
	*now = now.Add(2 * time.Minute)
	if _, err := d.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := f.mirror.pastes(); n != 1 {
		t.Fatalf("pasted %d time(s) once HQ answered, want 1", n)
	}
}

// TestAPasteTimeCheckFailsTheRouteWhenHQRefusesTheToken: HQ answers 401 (and,
// for another invite, 403) at the paste, so the row is NOT requeued — it ends
// failed, never pasted — and the route fails with the token's reason, owing
// the chief the hand-back. Each status gets its own invite.
//
// RED by mutation: hqCallInvite's 401/403 case removed (read as unavailable:
// the row goes back to queued, the route stays routed); callInviteDeadReason's
// token case removed (the generic "(hq_token_refused)" reason).
func TestAPasteTimeCheckFailsTheRouteWhenHQRefusesTheToken(t *testing.T) {
	f, _, hq, _ := newCallInviteFixture(t)
	const why = "the call invite could not be checked with HQ (the hq connector token is refused)"
	for i, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		invite := testInviteID + 100 + int64(i)
		hq.set(func(h *stubHQ) { h.status, h.id = http.StatusOK, invite })
		text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgsFor(invite, "mirror:"+routeSID, testInviteCode, testInviteReason))
		var res struct {
			RouteID string `json:"route_id"`
		}
		if isErr || json.Unmarshal([]byte(text), &res) != nil || res.RouteID == "" {
			t.Fatalf("HTTP %d: call_invite: %s", status, text)
		}
		items := f.queued(t)
		id := items[len(items)-1].ID
		hq.set(func(h *stubHQ) { h.status = status })
		out := f.dispatchRow(t, id)
		if out.Sent || out.Superseded || out.Detail != "Not sent: "+why+"." {
			t.Fatalf("HTTP %d at the paste: %+v, want failed with the token's reason", status, out)
		}
		if row := f.queueRow(t, id); row.State != sendqueue.Failed {
			t.Errorf("HTTP %d: the row is %s, want failed (not requeued)", status, row.State)
		}
		r := f.routeState(t, res.RouteID)
		if r.State != plugins.RouteFailed || r.Error != why {
			t.Errorf("HTTP %d: the route: %s %q, want failed with the token's reason", status, r.State, r.Error)
		}
		if reason, owed, err := f.plugins.HandBackOwed(f.asOwner, res.RouteID); err != nil || !owed || reason != why {
			t.Errorf("HTTP %d: the hand-back owed: %q %v (%v)", status, reason, owed, err)
		}
	}
	if n := f.mirror.pastes(); n != 0 {
		t.Fatalf("pasted %d time(s) with the token refused", n)
	}
}

// TestSendNowOfACallInviteWhileHQIsDownKeepsItQueued: a person's Send now of
// a call-invite row while HQ cannot be reached asks HQ at once, pastes
// nothing, and leaves the row QUEUED (so its words, "it stays queued and
// muster tries again", are true); the route stays routed. A Send now once HQ
// answers pastes it, back-off or not. Driven through the dispatcher's SendNow
// with the delivery the handler passes it (sendQueueDeliver).
//
// RED by mutation: Dispatcher.SendNow ignoring KeepQueued (o.Superseded =
// false, as before: the row ends failed); sendQueueDeliver not setting
// KeepQueued (the same).
func TestSendNowOfACallInviteWhileHQIsDownKeepsItQueued(t *testing.T) {
	f, _, hq, _ := newCallInviteFixture(t)
	text, isErr := f.chiefMCP(t, callInviteToolName, inviteArgs("mirror:"+routeSID, testInviteCode, testInviteReason))
	if isErr {
		t.Fatalf("call_invite: %s", text)
	}
	var res struct {
		RouteID string `json:"route_id"`
	}
	_ = json.Unmarshal([]byte(text), &res)
	id := f.queued(t)[0].ID
	ctx := f.srv.queuedPrincipal(context.Background(), f.owner)
	sendNow := func() sendqueue.Outcome {
		t.Helper()
		_, o, err := f.srv.sendQueueDispatcher().SendNow(ctx, ctx, id, 0, func(octx context.Context, it sendqueue.Item, _ sendqueue.AgentState) sendqueue.Outcome {
			return f.srv.sendQueueDeliver(octx, it)
		})
		if err != nil {
			t.Fatalf("Send now: %v", err)
		}
		return o
	}
	hq.set(func(h *stubHQ) { h.down = true })
	seen := len(hq.requests())
	if o := sendNow(); o.Sent || !o.Superseded || o.Detail != SendQueueCallInviteWait {
		t.Fatalf("Send now with HQ down: %+v, want kept queued with the wait's words", o)
	}
	if n := len(hq.requests()) - seen; n != 1 {
		t.Errorf("Send now asked HQ %d times, want once", n)
	}
	if row := f.queueRow(t, id); row.State != sendqueue.Queued {
		t.Fatalf("the row after a Send now with HQ down: %s (%q), want queued", row.State, row.Detail)
	}
	if r := f.routeState(t, res.RouteID); r.State != plugins.RouteRouted || f.mirror.pastes() != 0 {
		t.Fatalf("the route %s, %d pastes; want routed, none", r.State, f.mirror.pastes())
	}
	hq.set(func(h *stubHQ) { h.down = false })
	if o := sendNow(); !o.Sent {
		t.Fatalf("control: Send now once HQ answers (inside the back-off): %+v", o)
	}
	if n := f.mirror.pastes(); n != 1 {
		t.Fatalf("pasted %d time(s), want 1", n)
	}
}
