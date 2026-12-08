package api

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/sessionshare"
	"github.com/ZacxDev/muster/internal/ui"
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
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-01", Session: f.shared, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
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
		{"GET", "/send-queue?" + f.q(f.shared).Encode(), ""},
		{"POST", "/send-queue?owner=" + strconv.FormatInt(w.a.uid, 10), url.Values{"host": {"build-01"}, "session": {f.shared}, "text": {"hello"}}.Encode()},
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
	} else if rp := rec.Header().Get("Referrer-Policy"); rp != "same-origin" {
		// Under no-referrer the page's own form POSTs (answering a question)
		// carry `Origin: null`, which the origin check refuses wherever
		// Sec-Fetch-Site does not reach muster (measured on a deployment
		// behind proxies: every answer refused).
		t.Errorf("the guest's shared session page Referrer-Policy %q; want same-origin", rp)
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
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-01", Session: f.shared, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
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
	// And a full link is a bearer link for WATCHING only: with no account its
	// holder gets the read-only screen (TestAFullLinkWatchedWithoutAnAccount…),
	// never live keys, and the binding is still the first account's.
	if rec := f.anon("GET", sessionshare.Path(l.Token)+"/terminal/ws?mode="+terminalModeInteractive); rec.Code != http.StatusForbidden {
		t.Errorf("a full link's live keys with no account: %d; want 403", rec.Code)
	}
	if g, err := f.store.ByToken(context.Background(), l.Token); err != nil || g.RedeemedBy != first {
		t.Errorf("the binding after an anonymous request: %+v, %v; want still the first account's", g, err)
	}
}

// TestAGrantHolderQueuesNothing: B, a MEMBER (not a guest, so admit lets
// them past guestRoutes), redeems a full link to A's session and is answered
// 403 on the send queue's routes aimed at it — the list and a queued send —
// and nothing lands in send_queue. CONTROL: the same grant opens the
// session's screen.
func TestAGrantHolderQueuesNothing(t *testing.T) {
	f := newShareFixWith(t, true)
	w := f.w
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-01", Session: f.shared, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Redeem(context.Background(), l.Token, w.b.uid); err != nil {
		t.Fatal(err)
	}
	g := &guestFix{shareFix: f}
	if _, _, code := g.openAs(t, w.b.uid, g.q(f.shared)); code != http.StatusSwitchingProtocols {
		t.Fatalf("CONTROL: B's screen of A's shared session through the grant: %d; want the socket", code)
	}
	as := cred{sessionUser: w.b.uid}
	owner := strconv.FormatInt(w.a.uid, 10)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/send-queue?" + g.q(f.shared).Encode(), ""},
		{"POST", "/send-queue?owner=" + owner, url.Values{"host": {"build-01"}, "session": {f.shared}, "text": {"hello"}}.Encode()},
	} {
		rec := w.do(w.h, c.method, c.path, c.body, as)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), MirrorGrantRefusal) {
			t.Errorf("B's %s %s through the grant: %d %q; want 403 %q", c.method, c.path, rec.Code, truncate(rec.Body.String(), 200), MirrorGrantRefusal)
		}
	}
	var n int
	if err := w.pool.QueryRow(w.sys, `SELECT count(*) FROM send_queue WHERE owner_id = $1 AND queued_by = $2`, w.a.uid, w.b.uid).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows B queued into A's session: %d (%v); want 0", n, err)
	}
}

// TestAGuestsStreamEndsWithinTheBoundOfARevoke: a guest's open screen of the
// shared session ends at once when A revokes the grant (shareLiveClose).
func TestAGuestsStreamEndsWithinTheBoundOfARevoke(t *testing.T) {
	f := newGuestFix(t)
	screen, ended, code := f.openAs(t, f.guest, f.q(f.shared))
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("the guest's screen: %d", code)
	}
	shareWaitFor(t, "the screen", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of ") })
	form := url.Values{"host": {"build-01"}, "session": {f.shared}}
	if rec := f.w.do(f.w.h, "POST", sessionSharesPath+"/"+itoa(f.grant.ID)+"/revoke", form.Encode(), cred{sessionUser: f.w.a.uid}); rec.Code != http.StatusSeeOther {
		t.Fatalf("A revokes the grant on the Share page: %d", rec.Code)
	}
	select {
	case <-ended:
	case <-time.After(time.Second):
		t.Errorf("the guest's open screen did not end within 1s of the revoke")
	}
	if _, _, code := f.openAs(t, f.guest, f.q(f.shared)); code != http.StatusNotFound {
		t.Errorf("the guest's screen after the revoke: %d; want 404", code)
	}
}

// TestAGuestAnswersOnlyItsSessionsOwnAsks: the guest holds a grant on a
// Claude Code window showing conversation one. They answer that
// conversation's question (recorded as theirs, and audited as the owner's
// row) and are refused another conversation's on the same host (403). After a
// /clear in the window (conversation two) the link still works, and the
// window's questions are now conversation two's: one's is refused.
func TestAGuestAnswersOnlyItsSessionsOwnAsks(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	one, two := "conv-one-"+w.suffix, "conv-two-"+w.suffix
	wb := &windowBackend{gen: one, open: true, server: fixtureTmuxServer}
	key := func() string {
		for _, h := range f.svc.Hosts(ownerCtx(w.a.uid)) {
			if h.Host != "build-02" {
				continue
			}
			if e, ok := h.Find("conv", "@1"); ok && e.Online {
				return e.SessionKey()
			}
		}
		return ""
	}
	f.connectHost(t, w.a.uid, "build-02", wb, func() bool { return key() == one })
	guest := scanGuest(t, w, "Asking Guest "+w.suffix)
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-02", Session: "conv", Window: "@1", TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := f.store.Redeem(context.Background(), l.Token, guest)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(conv string) int64 {
		var id int64
		if err := w.pool.QueryRow(w.sys, `INSERT INTO attention_asks (owner_id, mirror_host, mirror_session, question, options, expires_at)
			VALUES ($1, 'build-02', $2, 'Which way?', '["Left","Right"]'::jsonb, now() + interval '1 hour') RETURNING id`, w.a.uid, conv).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = w.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE id = $1`, id)
		})
		return id
	}
	mine, other := ask(one), ask(two)
	as := cred{sessionUser: guest}
	path := func(id int64) string {
		return sharedSessionPath(grant.ID) + "/asks/" + strconv.FormatInt(id, 10) + "/answer"
	}
	if rec := w.do(w.h, "POST", path(other), "answer=Left", as); rec.Code != http.StatusForbidden {
		t.Errorf("the guest answers ANOTHER conversation's ask: %d; want 403", rec.Code)
	}
	if rec := w.do(w.h, "POST", path(mine), "answer=Left", as); rec.Code != http.StatusSeeOther {
		t.Fatalf("the guest answers its window's ask: %d %s; want 303", rec.Code, truncate(rec.Body.String(), 200))
	}
	var by int64
	if err := w.pool.QueryRow(w.sys, `SELECT coalesce(answered_by_user, 0) FROM attention_asks WHERE id = $1 AND status = 'answered'`, mine).Scan(&by); err != nil || by != guest {
		t.Errorf("the answer's answered_by_user = %d (%v); want the guest %d", by, err, guest)
	}
	var n int
	if err := w.pool.QueryRow(w.sys, `SELECT count(*) FROM audit_log WHERE action = $1 AND object = $2 AND user_id = $3`,
		sessionshare.ActionGuestAnswer, sessionshare.Object(grant.ID), w.a.uid).Scan(&n); err != nil || n != 1 {
		t.Errorf("the owner's audit rows of the guest's answer: %d (%v); want 1", n, err)
	}

	// A /clear in the window: the link follows the window to conversation two.
	wb.setGen(two)
	shareWaitFor(t, "the hub to show conversation two", 5*time.Second, func() bool { return key() == two })
	stale := ask(one)
	if rec := w.do(w.h, "POST", path(stale), "answer=Left", as); rec.Code != http.StatusForbidden {
		t.Errorf("after the /clear, the guest answers conversation ONE's ask: %d; want 403", rec.Code)
	}
	if rec := w.do(w.h, "POST", path(other), "answer=Right", as); rec.Code != http.StatusSeeOther {
		t.Errorf("after the /clear, the guest answers its window's (conversation two's) ask: %d %s; want 303", rec.Code, truncate(rec.Body.String(), 200))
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

// TestAMemberWhoRedeemedReadsNoneOfTheOwnersAsksElsewhere: B, a MEMBER, redeems
// A's full link. One of A's open questions on that very host is invisible to
// B everywhere but the shared session's own page: B's Attention list, its
// item and ask routes, and the attention store itself as B's agent token
// would read it (the MCP tools' path) — and B cannot answer it there. The
// question stays open. CONTROL: A, its owner, reads it.
//
// 🔴 RED at e197e6fc2: the grant policies applied on every reader, so the ask
// was in B's /attention and B answered it with no step-up and no audit row.
func TestAMemberWhoRedeemedReadsNoneOfTheOwnersAsksElsewhere(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-01", Session: f.shared, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Redeem(context.Background(), l.Token, w.b.uid); err != nil {
		t.Fatal(err)
	}
	question := "Private question " + w.suffix
	var ask int64
	if err := w.pool.QueryRow(w.sys, `INSERT INTO attention_asks (owner_id, mirror_host, mirror_session, question, options, expires_at)
		VALUES ($1, 'build-01', $2, $3, '["Left","Right"]'::jsonb, now() + interval '1 hour') RETURNING id`, w.a.uid, "conv-"+w.suffix, question).Scan(&ask); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = w.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE id = $1`, ask)
	})
	if a, err := w.srv.ext.Attention.Get(ownerCtx(w.a.uid), ask); err != nil || a.Question != question {
		t.Fatalf("CONTROL: A reads her own ask: %+v, %v", a, err)
	}
	as := cred{sessionUser: w.b.uid}
	for _, path := range []string{"/attention", "/attention/items", "/attention/asks/" + strconv.FormatInt(ask, 10)} {
		if rec := w.do(w.h, "GET", path, "", as); strings.Contains(rec.Body.String(), question) {
			t.Errorf("B's GET %s shows A's question (%d)", path, rec.Code)
		}
	}
	tokenCtx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: w.b.uid, Role: authz.RoleMember, Via: authz.ViaToken})
	if open, err := w.srv.ext.Attention.Open(tokenCtx); err != nil {
		t.Fatal(err)
	} else {
		for _, a := range open {
			if a.ID == ask {
				t.Errorf("A's ask is open to B's token (the MCP tools' read)")
			}
		}
	}
	if _, err := w.srv.ext.Attention.Get(tokenCtx, ask); err == nil {
		t.Errorf("B's token reads A's ask by id")
	}
	if _, err := w.srv.ext.Attention.Answer(tokenCtx, ask, "Left"); err == nil {
		t.Errorf("B's token answered A's ask")
	}
	_ = w.do(w.h, "POST", "/attention/asks/"+strconv.FormatInt(ask, 10)+"/answer", "answer=Left", as)
	var status string
	if err := w.pool.QueryRow(w.sys, `SELECT status FROM attention_asks WHERE id = $1`, ask).Scan(&status); err != nil || status != "open" {
		t.Errorf("A's ask after B's answer on /attention: %q (%v); want still open", status, err)
	}
}

// TestAGrantOnARestartedTmuxReachesNothing: a guest's full grant on A's
// conv/@1; A's tmux restarts (a new server, the same session name and @1).
// With the hub's change nudge switched OFF — so only the grant path's own
// check can catch it — the guest's screen of conv/@1, a send into it, and the
// shared session's page are all 404, and no send is audited. CONTROL: before
// the restart the screen opens.
//
// 🔴 RED at e197e6fc2: mirrorGrantGate never asked whether the grant's window
// was still the one it was made on.
func TestAGrantOnARestartedTmuxReachesNothing(t *testing.T) {
	f := &guestFix{shareFix: newShareFixWith(t, true)}
	w := f.w
	wb := &windowBackend{gen: "conv-one", open: true, server: "500:1790000005"}
	_, server, _ := f.connectWindowHost(t, w.a.uid, "build-09", wb)
	guest := scanGuest(t, w, "Restart Guest "+w.suffix)
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-09", Session: "conv", Window: "@1", TmuxServer: "500:1790000005"}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := f.store.Redeem(context.Background(), l.Token, guest)
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"host": {"build-09"}, "session": {"conv"}, "window": {"@1"}, "owner": {strconv.FormatInt(w.a.uid, 10)}}
	screen, _, code := f.openAs(t, guest, q)
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("CONTROL: the guest's screen before the restart: %d", code)
	}
	shareWaitFor(t, "the screen", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of conv") })

	f.svc.SetNotify(func(int64) {}) // only the grant path's own check remains
	wb.setServer("600:1790000006")
	shareWaitFor(t, "the hub to see the new tmux server", 5*time.Second, func() bool { return server() == "600:1790000006" })
	if _, _, code := f.openAs(t, guest, q); code != http.StatusNotFound {
		t.Errorf("the guest's screen after the restart: %d; want 404", code)
	}
	body := url.Values{"host": {"build-09"}, "session": {"conv"}, "window": {"@1"}, "text": {"hello"}}
	r := httptest.NewRequest("POST", "/mirror/terminal/send?owner="+strconv.FormatInt(w.a.uid, 10), strings.NewReader(body.Encode()))
	r.Host = "muster.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Cookie", sessionCookieFor(w.srv))
	r.Header.Set("Origin", "http://muster.test")
	r.Header.Set(isoUserHeader, strconv.FormatInt(guest, 10))
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("the guest's send after the restart: %d %q; want 404", rec.Code, truncate(rec.Body.String(), 200))
	}
	if rec := w.do(w.h, "GET", sharedSessionPath(grant.ID), "", cred{sessionUser: guest}); rec.Code != http.StatusNotFound {
		t.Errorf("the shared session's page after the restart: %d; want 404", rec.Code)
	}
	var n int
	if err := w.pool.QueryRow(w.sys, `SELECT count(*) FROM audit_log WHERE action = $1 AND object = $2`,
		sessionshare.ActionGuestSend, sessionshare.Object(grant.ID)).Scan(&n); err != nil || n != 0 {
		t.Errorf("sends audited through the grant after the restart: %d (%v); want 0", n, err)
	}
}

// TestARedeemersOwnSharePageListsOnlyTheirOwnLinks: B redeems A's full link
// to build-01/<shared>, and B's own build-01 also has a session of that name.
// B's Share page for their own window lists none of A's links. CONTROL: A's
// page for hers lists it.
//
// 🔴 RED at e197e6fc2: ListForWindow had no owner filter, and the grant's
// guest_read policy showed B A's link.
func TestARedeemersOwnSharePageListsOnlyTheirOwnLinks(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-01", Session: f.shared, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Redeem(context.Background(), l.Token, w.b.uid); err != nil {
		t.Fatal(err)
	}
	f.backendB.add(f.shared)
	shareWaitFor(t, "B's own session of the same name", 5*time.Second, func() bool { return f.svc.Hub().Online(w.b.uid, "build-01", f.shared) })
	page := func(uid int64) string {
		q := url.Values{"host": {"build-01"}, "session": {f.shared}}
		rec := w.do(w.h, "GET", sessionSharesPath+"?"+q.Encode(), "", cred{sessionUser: uid})
		if rec.Code != http.StatusOK {
			t.Fatalf("user %d's Share page: %d", uid, rec.Code)
		}
		return rec.Body.String()
	}
	if !strings.Contains(page(w.a.uid), `data-share-link="`+strconv.FormatInt(l.ID, 10)+`"`) {
		t.Fatalf("CONTROL: A's Share page does not list her link")
	}
	if strings.Contains(page(w.b.uid), `data-share-link=`) {
		t.Errorf("B's own Share page lists a link B does not own")
	}
}

// TestAGrantSendIsAimedByTheWindowItsBodyNames: a guest holds full grants on
// two of A's sessions. A send whose host and session are in its FORM BODY
// (where the send handler reads them) is audited on that session's grant
// only. A send naming its window in the query alone — not where the handler
// reads it — is refused 404 and audited nowhere.
//
// 🔴 RED at e197e6fc2: the gate filtered on the query only, so a body-named
// send was audited on every grant the guest held.
func TestAGrantSendIsAimedByTheWindowItsBodyNames(t *testing.T) {
	f := newGuestFixWith(t, true)
	w := f.w
	l2, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-01", Session: f.sibling, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.store.Redeem(context.Background(), l2.Token, f.guest)
	if err != nil {
		t.Fatal(err)
	}
	send := func(query string, body url.Values) int {
		r := httptest.NewRequest("POST", "/mirror/terminal/send?owner="+strconv.FormatInt(w.a.uid, 10)+query, strings.NewReader(body.Encode()))
		r.Host = "muster.test"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("Origin", "http://muster.test")
		r.Header.Set(isoUserHeader, strconv.FormatInt(f.guest, 10))
		rec := httptest.NewRecorder()
		w.h.ServeHTTP(rec, r)
		return rec.Code
	}
	audits := func(id int64) int {
		var n int
		if err := w.pool.QueryRow(w.sys, `SELECT count(*) FROM audit_log WHERE action = $1 AND object = $2`,
			sessionshare.ActionGuestSend, sessionshare.Object(id)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if code := send("", url.Values{"host": {"build-01"}, "session": {f.shared}, "text": {"hello"}}); code == http.StatusNotFound || code == http.StatusForbidden {
		t.Fatalf("CONTROL: the body-named send: %d; want it past the gates", code)
	}
	if a, b := audits(f.grant.ID), audits(second.ID); a != 1 || b != 0 {
		t.Errorf("audit rows after a send to %s: its grant %d, the other grant %d; want 1 and 0", f.shared, a, b)
	}
	q := "&" + url.Values{"host": {"build-01"}, "session": {f.sibling}}.Encode()
	if code := send(q, url.Values{"text": {"hello"}}); code != http.StatusNotFound {
		t.Errorf("a send naming its window in the query alone: %d; want 404", code)
	}
	if a, b := audits(f.grant.ID), audits(second.ID); a != 1 || b != 0 {
		t.Errorf("audit rows after the query-named send: %d and %d; want still 1 and 0", a, b)
	}
}

// pasteBackend is a shareBackend whose host takes typing into a session's
// active pane, keeping each paste.
type pasteBackend struct {
	*shareBackend
	pmu    sync.Mutex
	pastes []string
}

func (b *pasteBackend) ActivePane(context.Context, string) (string, bool) { return "%9", true }

func (b *pasteBackend) PastePane(_ context.Context, _, text string) error {
	b.pmu.Lock()
	defer b.pmu.Unlock()
	b.pastes = append(b.pastes, text)
	return nil
}

func (b *pasteBackend) pasted() []string {
	b.pmu.Lock()
	defer b.pmu.Unlock()
	return append([]string(nil), b.pastes...)
}

// TestAGuestsSendComesBackToTheirSharedSession: on an -interactive host that
// takes the paste, a guest's send the browser submitted (no script) is
// delivered and redirected to the page of the shared session they typed from
// — a page a guest is served (guestRoutes) — and the plain confirm page's Back
// link points there too. Before this both pointed at /mirror/terminal, which
// is 404 to a guest (refuseGuestElsewhere). CONTROL: the owner's same send
// comes back to her Terminal with notice=sent, and her confirm page's Back
// link is that Terminal.
func TestAGuestsSendComesBackToTheirSharedSession(t *testing.T) {
	f := newGuestFixWith(t, true)
	w := f.w
	session := "typed" + w.suffix
	pb := &pasteBackend{shareBackend: &shareBackend{sessions: []string{session}, server: fixtureTmuxServer}}
	f.connectHost(t, w.a.uid, "build-02", pb, func() bool { return f.svc.Hub().Online(w.a.uid, "build-02", session) })
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-02", Session: session, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := f.store.Redeem(context.Background(), l.Token, f.guest)
	if err != nil {
		t.Fatal(err)
	}
	owner := strconv.FormatInt(w.a.uid, 10)
	navSend := func(uid int64, query, text string) *httptest.ResponseRecorder {
		body := url.Values{"host": {"build-02"}, "session": {session}, "text": {text}, "nonce": {newSendNonce()}}
		r := httptest.NewRequest("POST", ui.MirrorTerminalSendPath+query, strings.NewReader(body.Encode()))
		r.Host = "muster.test"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("Origin", "http://muster.test")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.Header.Set(isoUserHeader, strconv.FormatInt(uid, 10))
		rec := httptest.NewRecorder()
		w.h.ServeHTTP(rec, r)
		return rec
	}
	backLink := regexp.MustCompile(`id="stepup-cancel" href="([^"]*)"`)
	confirmBack := func(uid int64, query string) string {
		t.Helper()
		form := url.Values{"kind": {"terminal"}, "host": {"build-02"}, "session": {session}, "text": {"confirmed"}, "password": {"not the password"}}
		rec := w.do(w.h, "POST", "/mirror/confirm-send"+query, form.Encode(), cred{sessionUser: uid})
		m := backLink.FindStringSubmatch(rec.Body.String())
		if rec.Code != http.StatusOK || m == nil {
			t.Fatalf("user %d's confirm page: %d, Back link found %v\n%s", uid, rec.Code, m != nil, truncate(rec.Body.String(), 300))
		}
		return html.UnescapeString(m[1])
	}
	guestPage := sharedSessionPath(grant.ID)
	reachable := func(what, loc string) {
		t.Helper()
		if loc != guestPage {
			t.Errorf("%s: %q; want the shared session's page %s", what, loc, guestPage)
		}
		if rec := w.do(w.h, "GET", loc, "", cred{sessionUser: f.guest}); rec.Code != http.StatusOK {
			t.Errorf("%s: the guest's GET %s: %d; want 200 (a page the guest is served)", what, loc, rec.Code)
		}
	}

	rec := navSend(f.guest, "?owner="+owner, "from the guest")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("the guest's browser-submitted send: %d %q; want 303", rec.Code, truncate(rec.Body.String(), 300))
	}
	if got := pb.pasted(); !slices.Equal(got, []string{"from the guest"}) {
		t.Fatalf("pasted after the guest's send: %q; want the guest's message", got)
	}
	reachable("the guest's redirect after a send", rec.Header().Get("Location"))
	reachable("the guest's confirm page's Back link", confirmBack(f.guest, "?owner="+owner))

	// CONTROL: the owner, on her own host — unchanged.
	term := ui.MirrorTerminalPath("build-02", session)
	if rec := navSend(w.a.uid, "", "from the owner"); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != term+"&notice=sent" {
		t.Errorf("CONTROL: the owner's send: %d → %q; want 303 → %s&notice=sent", rec.Code, rec.Header().Get("Location"), term)
	}
	if back := confirmBack(w.a.uid, ""); back != term {
		t.Errorf("CONTROL: the owner's confirm page's Back link: %q; want %s", back, term)
	}
}
