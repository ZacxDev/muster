package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sessionshare"
)

// FULL-ACCESS LINKS AND GUEST ACCOUNTS, end to end (session_guest.go): the
// share fixture's REAL mirror and muster-mirrors (A's build-01 with the shared
// session and a sibling, B's own build-01), a GUEST account holding a
// full-access grant on A's shared session, and a real Postgres. The guest
// acts through a browser session (the test's session override).

// guestFix is the share fixture plus a guest and their grant.
type guestFix struct {
	*shareFix
	guest int64
	grant sessionshare.Share
}

func newGuestFix(t *testing.T) *guestFix { return newGuestFixWith(t, false) }

func newGuestFixWith(t *testing.T, interactive bool) *guestFix {
	t.Helper()
	f := &guestFix{shareFix: newShareFixWith(t, interactive)}
	w := f.w
	f.guest = scanGuest(t, w, "Example Guest "+w.suffix)
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-01", Session: f.shared}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if f.grant, err = f.store.Redeem(context.Background(), l.Token, f.guest); err != nil {
		t.Fatal(err)
	}
	return f
}

// scanGuest inserts a guest account (the join flow's GoTrue half is the
// invite's, tested there) and removes it after.
func scanGuest(t *testing.T, w *isoWorld, name string) int64 {
	t.Helper()
	var id int64
	if err := w.pool.QueryRow(w.sys, `INSERT INTO users (role, kind, display_name) VALUES ('member', 'guest', $1) RETURNING id`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := authz.System(context.Background())
		_, _ = w.pool.Exec(bg, `DELETE FROM send_queue WHERE queued_by = $1`, id)
		_, _ = w.pool.Exec(bg, `UPDATE session_shares SET redeemed_by = NULL, redeemed_at = NULL, kind = 'read' WHERE redeemed_by = $1`, id)
		_, _ = w.pool.Exec(bg, `DELETE FROM users WHERE id = $1`, id)
	})
	return id
}

// openAs dials the terminal socket at query as uid (a browser session), and
// returns its text so far and a channel closed when it ends, or the
// upgrade's status when it is refused.
func (f *guestFix) openAs(t *testing.T, uid int64, query url.Values) (screen func() string, ended <-chan struct{}, status int) {
	t.Helper()
	return f.openWith(t, uid, query, sessionCookieFor(f.w.srv))
}

// staleCookie is a browser session signed in a day ago: past the step-up
// window, still inside the session's own lifetime.
func (f *guestFix) staleCookie() string {
	return sessionCookieName + "=" + auth.SignSession(f.w.srv.auth.uiSessionSecret(), time.Now().Add(-24*time.Hour), sessionTTL)
}

func (f *guestFix) openWith(t *testing.T, uid int64, query url.Values, cookie string) (screen func() string, ended <-chan struct{}, status int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := http.Header{}
	h.Set("Cookie", cookie)
	h.Set(isoUserHeader, strconv.FormatInt(uid, 10))
	h.Set("Origin", f.ts.URL)
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.ts.URL, "http")+"/mirror/terminal/ws?"+query.Encode(), &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		if resp != nil {
			return nil, nil, resp.StatusCode
		}
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.CloseNow() })
	var buf strings.Builder
	done := make(chan struct{})
	var mu = make(chan struct{}, 1)
	mu <- struct{}{}
	go func() {
		defer close(done)
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			<-mu
			buf.Write(b)
			mu <- struct{}{}
		}
	}()
	return func() string { <-mu; defer func() { mu <- struct{}{} }(); return buf.String() }, done, http.StatusSwitchingProtocols
}

func (f *guestFix) q(session string) url.Values {
	return url.Values{"host": {"build-01"}, "session": {session}, "owner": {strconv.FormatInt(f.w.a.uid, 10)}}
}

// TestAGuestReachesNothingElse: a guest holding a full grant on A's shared
// session watches it through the team path's own route (owner=), and gets
// 404 for everything else — A's sibling session on the same host, B's
// session, the task list, the board, an API token's mint, /mcp — and home
// sends them to their shared sessions. CONTROLS: the shared session's screen
// opens for the guest; and A, its owner, still opens her sibling.
func TestAGuestReachesNothingElse(t *testing.T) {
	f := newGuestFix(t)
	w := f.w
	screen, _, code := f.openAs(t, f.guest, f.q(f.shared))
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("CONTROL: the guest's screen of the shared session: %d; want the socket", code)
	}
	shareWaitFor(t, "the shared session's screen, to the guest", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of "+f.shared) })

	if _, _, code := f.openAs(t, f.guest, f.q(f.sibling)); code != http.StatusNotFound {
		t.Errorf("the guest's screen of A's SIBLING session on the same host: %d; want 404", code)
	}
	bq := url.Values{"host": {"build-01"}, "session": {f.bSession}, "owner": {strconv.FormatInt(w.b.uid, 10)}}
	if _, _, code := f.openAs(t, f.guest, bq); code != http.StatusNotFound {
		t.Errorf("the guest's screen of B's session: %d; want 404", code)
	}
	if _, _, code := f.openAs(t, w.a.uid, f.q(f.sibling)); code != http.StatusSwitchingProtocols {
		t.Errorf("CONTROL: A opens her own sibling: %d; want the socket", code)
	}
	as := cred{sessionUser: f.guest}
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/tasks", ""},
		{"GET", "/agents", ""},
		{"GET", "/attention", ""},
		{"GET", "/account", ""},
		{"POST", "/account/tokens", "name=mine&scope=full"},
		{"GET", sessionSharesPath + "?" + url.Values{"host": {"build-01"}, "session": {f.shared}}.Encode(), ""},
		{"POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`},
		{"GET", "/mirror/view?" + f.q(f.shared).Encode(), ""},
		{"GET", "/mirror/terminal?" + f.q(f.shared).Encode(), ""},
		{"GET", "/mirror/view/chief?" + f.q(f.shared).Encode(), ""},
	} {
		rec := w.do(w.h, c.method, c.path, c.body, as)
		// /mcp takes no browser session at all (an agent's token): 401.
		if want := map[bool]int{true: http.StatusUnauthorized, false: http.StatusNotFound}[c.path == "/mcp"]; rec.Code != want {
			t.Errorf("the guest's %s %s: %d; want %d", c.method, c.path, rec.Code, want)
		}
	}
	if rec := w.do(w.h, "GET", "/", "", as); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != sharedPath {
		t.Errorf("the guest's home: %d → %q; want 303 → %s", rec.Code, rec.Header().Get("Location"), sharedPath)
	}
	if rec := w.do(w.h, "GET", sharedSessionPath(f.grant.ID), "", as); rec.Code != http.StatusOK {
		t.Errorf("CONTROL: the guest's shared session page: %d; want 200", rec.Code)
	}
	if rec := w.do(w.h, "GET", sharedSessionPath(f.grant.ID), "", cred{sessionUser: w.b.uid}); rec.Code != http.StatusNotFound {
		t.Errorf("B opens the guest's grant's page: %d; want 404", rec.Code)
	}
}

// TestASecondRedeemerOfAFullLinkIsRefused: a full link binds to the FIRST
// account that redeems it. A second account's redemption — through the store
// and through POST /shared/redeem — is refused with the plain sentence, and
// the binding is unchanged; the first account redeeming it again is fine.
func TestASecondRedeemerOfAFullLinkIsRefused(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	first, second := scanGuest(t, w, "First "+w.suffix), scanGuest(t, w, "Second "+w.suffix)
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-01", Session: f.shared}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Redeem(context.Background(), l.Token, first); err != nil {
		t.Fatalf("the first redemption: %v", err)
	}
	if _, err := f.store.Redeem(context.Background(), l.Token, second); !errors.Is(err, sessionshare.ErrAlreadyRedeemed) {
		t.Errorf("the second redemption: %v; want ErrAlreadyRedeemed", err)
	}
	rec := w.do(w.h, "POST", sharedPath+"/redeem", url.Values{"token": {l.Token}}.Encode(), cred{sessionUser: w.b.uid})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "already in use by someone else") {
		t.Errorf("B redeems the bound link: %d; want 409 saying it is in use\n%s", rec.Code, truncate(rec.Body.String(), 300))
	}
	if g, err := f.store.Redeem(context.Background(), l.Token, first); err != nil || g.RedeemedBy != first {
		t.Errorf("the first account again: %+v, %v; want its own binding", g, err)
	}
	// And a full link is not a bearer link: its holder watches nothing by it.
	if rec := f.anon("GET", sessionshare.Path(l.Token)+"/ws"); rec.Code != http.StatusNotFound {
		t.Errorf("a full link's stream with no account: %d; want 404", rec.Code)
	}
}

// TestAQueuedSendWhoseGrantEndedIsNotSent: the delivery's re-check of a row a
// guest queued into A's session sends it while the grant is live and refuses
// it once the grant has expired (SendQueueGrantGone); a revoke cancels what
// the guest queued at once.
func TestAQueuedSendWhoseGrantEndedIsNotSent(t *testing.T) {
	f := newGuestFix(t)
	w := f.w
	it := sendqueue.Item{ID: 1, Owner: w.a.uid, QueuedBy: f.guest, Target: sendqueue.Target{Host: "build-01", Session: f.shared}}
	ctx := authz.System(context.Background())
	if why := w.srv.sendQueueOwnerRefusal(ctx, it); why != "" {
		t.Fatalf("CONTROL: the live grant's row: refused %q; want it sent", why)
	}
	if _, err := w.pool.Exec(w.sys, `UPDATE session_shares SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 minute' WHERE id = $1`, f.grant.ID); err != nil {
		t.Fatal(err)
	}
	if why := w.srv.sendQueueOwnerRefusal(ctx, it); why != SendQueueGrantGone {
		t.Errorf("the expired grant's row: %q; want %q", why, SendQueueGrantGone)
	}
	sibling := it
	sibling.Target.Session = f.sibling
	if _, err := w.pool.Exec(w.sys, `UPDATE session_shares SET expires_at = now() + interval '1 hour' WHERE id = $1`, f.grant.ID); err != nil {
		t.Fatal(err)
	}
	if why := w.srv.sendQueueOwnerRefusal(ctx, sibling); why != SendQueueGrantGone {
		t.Errorf("a row the guest claims in the SIBLING window: %q; want %q", why, SendQueueGrantGone)
	}

	gctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.guest, Role: authz.RoleMember, Via: authz.ViaSession, Guest: true})
	var row int64
	if err := w.pool.QueryRow(gctx, `INSERT INTO send_queue (owner_id, mirror_host, mirror_session, mirror_window, body, stepup_at)
		VALUES ($1, 'build-01', $2, '', 'hello', now()) RETURNING id`, w.a.uid, f.shared).Scan(&row); err != nil {
		t.Fatalf("the guest queues into the granted window: %v", err)
	}
	if _, err := f.store.Revoke(ownerCtx(w.a.uid), f.grant.ID); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := w.pool.QueryRow(w.sys, `SELECT state FROM send_queue WHERE id = $1`, row).Scan(&state); err != nil || state != "cancelled" {
		t.Errorf("the guest's queued send after the revoke: %q (%v); want cancelled", state, err)
	}
}

// TestAGuestsStreamEndsWithinTheBoundOfARevoke: a guest's open screen of the
// shared session ends within the sweep (100 ms here; 4 s in production) once
// A revokes the grant behind this process's back.
func TestAGuestsStreamEndsWithinTheBoundOfARevoke(t *testing.T) {
	f := newGuestFix(t)
	screen, ended, code := f.openAs(t, f.guest, f.q(f.shared))
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("the guest's screen: %d", code)
	}
	shareWaitFor(t, "the screen", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of ") })
	if _, err := f.store.Revoke(ownerCtx(f.w.a.uid), f.grant.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Errorf("the guest's open screen did not end within 2s of the revoke")
	}
	if _, _, code := f.openAs(t, f.guest, f.q(f.shared)); code != http.StatusNotFound {
		t.Errorf("the guest's screen after the revoke: %d; want 404", code)
	}
}

// TestAGuestAnswersOnlyItsSessionsOwnAsks: with a grant on the session showing
// conversation one, the guest answers that conversation's question (recorded
// as theirs, and audited as the owner's row) and is refused another
// conversation's on the same host (403).
func TestAGuestAnswersOnlyItsSessionsOwnAsks(t *testing.T) {
	f := newGuestFix(t)
	w := f.w
	if _, err := w.pool.Exec(w.sys, `UPDATE session_shares SET session_key = 'conv-one-'||$2 WHERE id = $1`, f.grant.ID, w.suffix); err != nil {
		t.Fatal(err)
	}
	ask := func(conv string) int64 {
		var id int64
		if err := w.pool.QueryRow(w.sys, `INSERT INTO attention_asks (owner_id, mirror_host, mirror_session, question, options, expires_at)
			VALUES ($1, 'build-01', $2, 'Which way?', '["Left","Right"]'::jsonb, now() + interval '1 hour') RETURNING id`, w.a.uid, conv+"-"+w.suffix).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = w.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE id = $1`, id) })
		return id
	}
	mine, other := ask("conv-one"), ask("conv-two")
	as := cred{sessionUser: f.guest}
	path := func(id int64) string { return sharedSessionPath(f.grant.ID) + "/asks/" + strconv.FormatInt(id, 10) + "/answer" }
	if rec := w.do(w.h, "POST", path(other), "answer=Left", as); rec.Code != http.StatusForbidden {
		t.Errorf("the guest answers ANOTHER conversation's ask: %d; want 403", rec.Code)
	}
	if rec := w.do(w.h, "POST", path(mine), "answer=Left", as); rec.Code != http.StatusSeeOther {
		t.Fatalf("the guest answers its session's ask: %d %s; want 303", rec.Code, truncate(rec.Body.String(), 200))
	}
	var by int64
	if err := w.pool.QueryRow(w.sys, `SELECT coalesce(answered_by_user, 0) FROM attention_asks WHERE id = $1 AND status = 'answered'`, mine).Scan(&by); err != nil || by != f.guest {
		t.Errorf("the answer's answered_by_user = %d (%v); want the guest %d", by, err, f.guest)
	}
	var n int
	if err := w.pool.QueryRow(w.sys, `SELECT count(*) FROM audit_log WHERE action = $1 AND object = $2 AND user_id = $3`,
		sessionshare.ActionGuestAnswer, sessionshare.Object(f.grant.ID), w.a.uid).Scan(&n); err != nil || n != 1 {
		t.Errorf("the owner's audit rows of the guest's answer: %d (%v); want 1", n, err)
	}
}

// TestAGuestTypingWithoutAFreshSignInIsRefused: on an -interactive host, the
// guest's send into the shared session with a sign-in from a day ago is
// refused with the step-up answer (403 and X-Muster-Step-Up: the composer
// then asks "Confirm it's you"), and so are live keys; with a fresh sign-in
// the same send passes the gate (not 403, not 404). A read-only link's holder
// typing is PR A's 403 (TestAReadOnlyLinkCannotType).
func TestAGuestTypingWithoutAFreshSignInIsRefused(t *testing.T) {
	f := newGuestFixWith(t, true)
	w := f.w
	send := func(cookie string) *httptest.ResponseRecorder {
		body := url.Values{"host": {"build-01"}, "session": {f.shared}, "text": {"hello"}}
		r := httptest.NewRequest("POST", "/mirror/terminal/send?owner="+strconv.FormatInt(w.a.uid, 10), strings.NewReader(body.Encode()))
		r.Host = "muster.test"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Cookie", cookie)
		r.Header.Set("Origin", "http://muster.test")
		r.Header.Set(isoUserHeader, strconv.FormatInt(f.guest, 10))
		rec := httptest.NewRecorder()
		w.h.ServeHTTP(rec, r)
		return rec
	}
	if rec := send(f.staleCookie()); rec.Code != http.StatusForbidden || rec.Header().Get("X-Muster-Step-Up") != "required" {
		t.Errorf("the guest's send on a day-old sign-in: %d (step-up %q) %q; want 403 asking for a fresh sign-in",
			rec.Code, rec.Header().Get("X-Muster-Step-Up"), truncate(rec.Body.String(), 200))
	}
	if rec := send(sessionCookieFor(w.srv)); rec.Code == http.StatusForbidden || rec.Code == http.StatusNotFound {
		t.Errorf("CONTROL: the guest's send on a fresh sign-in: %d %q; want it past the gates", rec.Code, truncate(rec.Body.String(), 200))
	}
	var n int
	if err := w.pool.QueryRow(w.sys, `SELECT count(*) FROM audit_log WHERE action = $1 AND object = $2 AND user_id = $3`,
		sessionshare.ActionGuestSend, sessionshare.Object(f.grant.ID), w.a.uid).Scan(&n); err != nil || n != 2 {
		t.Errorf("the owner's audit rows of the guest's two sends: %d (%v); want 2", n, err)
	}
	q := f.q(f.shared)
	q.Set("mode", terminalModeInteractive)
	if _, _, code := f.openWith(t, f.guest, q, f.staleCookie()); code != http.StatusForbidden {
		t.Errorf("the guest's live keys on a day-old sign-in: %d; want 403", code)
	}
}
