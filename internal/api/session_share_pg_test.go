package api

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/mirrorhost"
	"github.com/ZacxDev/muster/internal/sessionshare"
)

// SHARING ONE MIRRORED SESSION, end to end (session_share.go): a REAL mirror
// plugin, a REAL muster-mirror for A's build-01 listing two sessions (the one
// shared and a sibling), B's own build-01 listing one, and a real Postgres.
// Every name is invented; each session's screen prints its own canary, so a
// frame says which session it came from.

// shareBackend plays tmux for a set of sessions that can change: each screen
// prints "screen of <session>".
type shareBackend struct {
	mu       sync.Mutex
	sessions []string
}

// windowBackend is a host that lists WINDOWS (mirrorhost.WindowLister): one
// session, "conv", whose window @1 is a Claude Code pane showing conversation
// gen — a /clear or a restart there is a new gen. Its screen prints its
// session.
type windowBackend struct {
	mu   sync.Mutex
	gen  string
	open bool
}

func (b *windowBackend) setGen(g string) { b.mu.Lock(); b.gen = g; b.mu.Unlock() }
func (b *windowBackend) close()          { b.mu.Lock(); b.open = false; b.mu.Unlock() }

func (b *windowBackend) List(context.Context) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open {
		return nil, nil
	}
	return []string{"conv"}, nil
}

func (b *windowBackend) Windows(context.Context) ([]mirrorhost.WindowInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open {
		return nil, nil
	}
	return []mirrorhost.WindowInfo{{Session: "conv", ID: "@1", Pane: "%7", Active: true,
		Claude: &mirrorhost.ClaudePane{Pane: "%7", Gen: b.gen, PID: 4242}}}, nil
}

func (b *windowBackend) Attach(_ context.Context, session string, _ bool, _, _ uint16) (mirrorhost.Terminal, error) {
	pr, pw := io.Pipe()
	go func() { _, _ = pw.Write([]byte("screen of " + session + "\r\n")) }()
	return &sentinelTerm{r: pr, w: pw}, nil
}

func (b *windowBackend) AttachWindow(ctx context.Context, session, _ string, ro bool, c, r uint16) (mirrorhost.Terminal, error) {
	return b.Attach(ctx, session, ro, c, r)
}

func (b *shareBackend) List(context.Context) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.sessions...), nil
}

func (b *shareBackend) Attach(_ context.Context, session string, _ bool, _, _ uint16) (mirrorhost.Terminal, error) {
	pr, pw := io.Pipe()
	go func() { _, _ = pw.Write([]byte("screen of " + session + "\r\n")) }()
	return &sentinelTerm{r: pr, w: pw}, nil
}

// drop removes session from the list: its window closes.
func (b *shareBackend) drop(session string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var keep []string
	for _, s := range b.sessions {
		if s != session {
			keep = append(keep, s)
		}
	}
	b.sessions = keep
}

type shareFix struct {
	w        *isoWorld
	ts       *httptest.Server
	svc      *mirror.Service
	store    *sessionshare.PGStore
	backendA *shareBackend
	// shared is the session A shares; sibling another of A's on the same
	// host; bSession B's own, on B's own build-01.
	shared, sibling, bSession string
	// interactive: the build-01s run -interactive.
	interactive bool
}

func newShareFix(t *testing.T) *shareFix { return newShareFixWith(t, false) }

// newShareFixWith is newShareFix with both build-01s -interactive or not.
func newShareFixWith(t *testing.T, interactive bool) *shareFix {
	t.Helper()
	w := newIsoWorld(t)
	f := &shareFix{w: w, store: sessionshare.NewPG(w.pool), interactive: interactive}
	w.srv.ext.SessionShares = f.store
	w.srv.ext.PublicURL = "https://muster.example.test"
	w.srv.shareLiveEvery = 100 * time.Millisecond
	tokens := mirror.NewPG(w.pool)
	f.svc = mirror.NewService(tokens, log.New(io.Discard, "", 0))
	w.srv.ext.Mirror, w.srv.ext.MirrorTokens = f.svc, tokens
	f.ts = httptest.NewServer(w.h)
	t.Cleanup(f.ts.Close)
	f.shared, f.sibling, f.bSession = "shared"+w.suffix, "sibling"+w.suffix, "bown"+w.suffix
	t.Cleanup(func() {
		bg := authz.System(context.Background())
		for _, uid := range []int64{w.a.uid, w.b.uid} {
			_, _ = w.pool.Exec(bg, `DELETE FROM session_shares WHERE owner_id = $1`, uid)
			_, _ = w.pool.Exec(bg, `DELETE FROM mirror_tokens WHERE owner_id = $1`, uid)
		}
	})
	f.backendA = &shareBackend{sessions: []string{f.shared, f.sibling}}
	f.connect(t, w.a.uid, f.backendA, f.shared)
	f.connect(t, w.b.uid, &shareBackend{sessions: []string{f.bSession}}, f.bSession)
	return f
}

// connect runs a real muster-mirror for owner's build-01.
func (f *shareFix) connect(t *testing.T, owner int64, b *shareBackend, wait string) {
	t.Helper()
	f.connectHost(t, owner, "build-01", b, func() bool { return f.svc.Hub().Online(owner, "build-01", wait) })
}

// connectHost runs a real muster-mirror for owner's host with backend b, and
// waits until ready says it is listed.
func (f *shareFix) connectHost(t *testing.T, owner int64, host string, b mirrorhost.Backend, ready func() bool) {
	t.Helper()
	tokens := mirror.NewPG(f.w.pool)
	tok, _, err := tokens.CreateToken(authz.WithPrincipal(context.Background(), authz.Principal{UserID: owner, Role: authz.RoleMember, Via: authz.ViaSession}), host)
	if err != nil {
		t.Fatal(err)
	}
	c, err := mirrorhost.New(mirrorhost.Config{URL: f.ts.URL, Token: tok, Host: host, Backend: b,
		Interactive: f.interactive, AllowHTTP: true, Refresh: 30 * time.Millisecond, ViewPoll: 20 * time.Millisecond, Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = c.RunOnce(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("%s never came online for owner %d", host, owner)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ownerCtx acts as uid in its browser session (the owner's own store calls).
func ownerCtx(uid int64) context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: uid, Role: authz.RoleMember, Via: authz.ViaSession})
}

var sessionLinkTokenRE = regexp.MustCompile(`/w/([A-Za-z0-9_-]{43})`)

// makeLink makes a link to session as uid through the Share page's real form
// and returns its token.
func (f *shareFix) makeLink(t *testing.T, uid int64, session, lifetime string) string {
	t.Helper()
	form := url.Values{"host": {"build-01"}, "session": {session}, "lifetime": {lifetime}, "kind": {"read"}}
	rec := f.w.do(f.w.h, "POST", sessionSharesPath, form.Encode(), cred{sessionUser: uid})
	if rec.Code != http.StatusOK {
		t.Fatalf("make a link to %s: %d %s", session, rec.Code, truncate(rec.Body.String(), 300))
	}
	m := sessionLinkTokenRE.FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatalf("the Share page's answer carries no link:\n%s", truncate(rec.Body.String(), 600))
	}
	return m[1]
}

// anon is a request with no credential at all, as a link's holder sends.
func (f *shareFix) anon(method, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Host = "muster.test"
	rec := httptest.NewRecorder()
	f.w.h.ServeHTTP(rec, r)
	return rec
}

// openScreen dials a link's screen socket with no credential and returns its
// text so far and a channel closed when the socket ends.
func (f *shareFix) openScreen(t *testing.T, token, query string) (screen func() string, ended <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := http.Header{}
	h.Set("Origin", f.ts.URL)
	u := "ws" + strings.TrimPrefix(f.ts.URL, "http") + sessionshare.Path(token) + "/terminal/ws"
	if query != "" {
		u += "?" + query
	}
	c, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("dial the link's screen: %v (%d)", err, code)
	}
	t.Cleanup(func() { c.CloseNow() })
	var mu sync.Mutex
	var buf strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			mu.Lock()
			buf.Write(b)
			mu.Unlock()
		}
	}()
	return func() string { mu.Lock(); defer mu.Unlock(); return buf.String() }, done
}

func shareWaitFor(t *testing.T, what string, within time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %s", what, within)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// auditCount is how many audit rows of action name link id.
func (f *shareFix) auditCount(t *testing.T, action string, id int64) int {
	t.Helper()
	var n int
	if err := f.w.pool.QueryRow(f.w.sys, `SELECT count(*) FROM audit_log WHERE action = $1 AND object = $2`, action, sessionshare.Object(id)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// linkID is the id of token's row.
func (f *shareFix) linkID(t *testing.T, token string) int64 {
	t.Helper()
	var id int64
	if err := f.w.pool.QueryRow(f.w.sys, `SELECT id FROM session_shares WHERE token_sha256 = $1`, sessionshare.TokenHash(token)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestASessionLinkShowsThatSessionToAnyoneAndNothingElse: A makes a read-only
// link on the Share page; with no credential at all its page opens, names the
// session, carries no navigation, no composer and no other session's name,
// and its screen socket shows the shared session's screen — even when the
// request names A's sibling session, or B's, in its query. The page lists the
// link (with "someone is watching" while the socket is open); create and the
// first open are audited, a second open is not.
func TestASessionLinkShowsThatSessionToAnyoneAndNothingElse(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	tok := f.makeLink(t, w.a.uid, f.shared, "24h")
	id := f.linkID(t, tok)
	if n := f.auditCount(t, sessionshare.ActionCreate, id); n != 1 {
		t.Errorf("audit rows of the create: %d; want 1", n)
	}

	page := f.anon("GET", sessionshare.Path(tok))
	body := page.Body.String()
	if ws := `data-ws="` + sessionshare.Path(tok) + `/terminal/ws"`; page.Code != http.StatusOK || !strings.Contains(body, ws) {
		t.Fatalf("GET the link with no credential: %d; want 200 with the screen at %s\n%s", page.Code, ws, truncate(body, 600))
	}
	// No tmux name in its top layer: not the shared session's own either.
	for _, leak := range []string{f.shared, f.sibling, f.bSession, `href="/tasks"`, `href="/agents"`, "mv-compose", `name="text"`, "/mirror/"} {
		if strings.Contains(body, leak) {
			t.Errorf("the holder's page carries %q", leak)
		}
	}
	if cc := page.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("the holder's page Cache-Control %q; want no-store", cc)
	}
	if rp := page.Header().Get("Referrer-Policy"); rp != "no-referrer" {
		t.Errorf("the holder's page Referrer-Policy %q; want no-referrer", rp)
	}
	_ = f.anon("GET", sessionshare.Path(tok))
	if n := f.auditCount(t, sessionshare.ActionRedeem, id); n != 1 {
		t.Errorf("audit rows of the first open, after two opens: %d; want 1", n)
	}

	// The query cannot re-aim the socket: naming the sibling, or B's
	// session, still shows the shared one.
	for _, q := range []string{"", url.Values{"session": {f.sibling}}.Encode(), url.Values{"session": {f.bSession}, "host": {"build-01"}}.Encode()} {
		screen, _ := f.openScreen(t, tok, q)
		shareWaitFor(t, "the shared session's screen (query "+q+")", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of "+f.shared) })
		if s := screen(); strings.Contains(s, f.sibling) || strings.Contains(s, f.bSession) {
			t.Errorf("query %q: the link's screen shows another session: %q", q, s)
		}
	}
	list := w.do(w.h, "GET", sessionSharesPath+"?"+url.Values{"host": {"build-01"}, "session": {f.shared}}.Encode(), "", cred{sessionUser: w.a.uid})
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `data-share-link="`) || !strings.Contains(list.Body.String(), "watching now") {
		t.Errorf("A's Share page: %d; want the link listed as watched now\n%s", list.Code, truncate(list.Body.String(), 3000))
	}
	if strings.Contains(list.Body.String(), tok) {
		t.Errorf("A's Share page shows a link's token again; it is shown once, when made")
	}
}

// TestAnExpiredRevokedEndedAndUnknownLinkAnswerTheSame404: four links that do
// not work — expired, revoked, ended (its window closed) and unknown — and a
// malformed one each get the SAME answer, byte for byte but the Date. CONTROL:
// a live link opens (200), so the 404s are about the link.
func TestAnExpiredRevokedEndedAndUnknownLinkAnswerTheSame404(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	live := f.makeLink(t, w.a.uid, f.shared, "1h")
	expired := f.makeLink(t, w.a.uid, f.shared, "1h")
	revoked := f.makeLink(t, w.a.uid, f.shared, "1h")
	ended := f.makeLink(t, w.a.uid, f.sibling, "1h")
	if _, err := w.pool.Exec(w.sys, `UPDATE session_shares SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 hour' WHERE id = $1`, f.linkID(t, expired)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Revoke(ownerCtx(w.a.uid), f.linkID(t, revoked)); err != nil {
		t.Fatal(err)
	}
	f.backendA.drop(f.sibling)
	shareWaitFor(t, "the sibling session to leave the host's list", 5*time.Second, func() bool { return !f.svc.Hub().Online(w.a.uid, "build-01", f.sibling) })

	if rec := f.anon("GET", sessionshare.Path(live)); rec.Code != http.StatusOK {
		t.Fatalf("CONTROL: the live link: %d; want 200", rec.Code)
	}
	shape := func(rec *httptest.ResponseRecorder) string {
		var keys []string
		for k := range rec.Header() {
			if k != "Date" {
				keys = append(keys, k+": "+strings.Join(rec.Header()[k], ","))
			}
		}
		sort.Strings(keys)
		return http.StatusText(rec.Code) + "\n" + strings.Join(keys, "\n") + "\n\n" + rec.Body.String()
	}
	want := ""
	for name, tok := range map[string]string{"expired": expired, "revoked": revoked, "ended": ended,
		"unknown": strings.Repeat("Q", 43), "malformed": "short"} {
		rec := f.anon("GET", sessionshare.Path(tok))
		if rec.Code != http.StatusNotFound || rec.Body.String() != sessionLinkGone {
			t.Errorf("%s link: %d %q; want 404 %q", name, rec.Code, rec.Body.String(), sessionLinkGone)
		}
		got := shape(rec)
		if want == "" {
			want = got
		} else if got != want {
			t.Errorf("%s link's answer differs from the others':\n%s\n---\n%s", name, got, want)
		}
	}
	var endedAt *time.Time
	if err := w.pool.QueryRow(w.sys, `SELECT ended_at FROM session_shares WHERE id = $1`, f.linkID(t, ended)).Scan(&endedAt); err != nil || endedAt == nil {
		t.Errorf("the ended link's row was not recorded as ended (%v, %v)", endedAt, err)
	}
}

// TestAReadOnlyLinkCannotType: a link's holder asking the screen for live keys
// is refused 403, and the link door opens no write route at all. CONTROL: the
// same socket without live keys opens.
func TestAReadOnlyLinkCannotType(t *testing.T) {
	f := newShareFix(t)
	tok := f.makeLink(t, f.w.a.uid, f.shared, "1h")
	rec := f.anon("GET", sessionshare.Path(tok)+"/terminal/ws?mode="+terminalModeInteractive)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), SessionLinkReadOnlyRefusal) {
		t.Errorf("live keys through a read-only link: %d %q; want 403 %q", rec.Code, rec.Body.String(), SessionLinkReadOnlyRefusal)
	}
	screen, _ := f.openScreen(t, tok, "")
	shareWaitFor(t, "CONTROL: the read-only screen", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of "+f.shared) })
	// Its one write mints a preview hand-off (session_preview.go): it types
	// nothing into the session.
	for route := range sessionLinkRoutes {
		if !strings.HasPrefix(route, "GET ") && route != "POST /w/{token}/preview-handoff" {
			t.Errorf("the link door opens a write route: %s", route)
		}
	}
}

// TestAnOpenViewEndsWithinTheBoundOfARevokeAnExpiryOrTheSessionEnding: an
// open screen socket ends
//   - at once when its owner revokes the link on the Share page;
//   - within a sweep of its window closing.
//
// (Its expiry: TestAnOpenViewEndsAtItsLinksExpiry.)
//
// The bound the docs promise is 10 s; the sweep here runs every 100 ms.
func TestAnOpenViewEndsWithinTheBoundOfARevokeAnExpiryOrTheSessionEnding(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	open := func(tok string) <-chan struct{} {
		screen, ended := f.openScreen(t, tok, "")
		shareWaitFor(t, "the screen", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of ") })
		return ended
	}
	ends := func(what string, ended <-chan struct{}, within time.Duration) {
		t.Helper()
		select {
		case <-ended:
		case <-time.After(within):
			t.Errorf("%s: the open view did not end within %s", what, within)
		}
	}

	tok := f.makeLink(t, w.a.uid, f.shared, "1h")
	ended := open(tok)
	form := url.Values{"host": {"build-01"}, "session": {f.shared}}
	if rec := w.do(w.h, "POST", sessionSharesPath+"/"+itoa(f.linkID(t, tok))+"/revoke", form.Encode(), cred{sessionUser: w.a.uid}); rec.Code != http.StatusSeeOther {
		t.Fatalf("revoke on the Share page: %d", rec.Code)
	}
	ends("revoked on the Share page", ended, time.Second)
	if n := f.auditCount(t, sessionshare.ActionRevoke, f.linkID(t, tok)); n != 1 {
		t.Errorf("audit rows of the revoke: %d; want 1", n)
	}

	tok = f.makeLink(t, w.a.uid, f.shared, "1h")
	ended = open(tok)
	f.backendA.drop(f.shared)
	ends("its window closed", ended, 3*time.Second)
	if rec := f.anon("GET", sessionshare.Path(tok)); rec.Code != http.StatusNotFound {
		t.Errorf("the link of a closed window: %d; want 404", rec.Code)
	}
}

// TestALinkSurvivesANewConversationInItsWindow: the link follows the WINDOW.
// The shared session is a Claude Code pane; the link is made on its first
// conversation; the pane then starts another (a /clear, a restart). With the
// hub showing the new conversation and several sweeps past, the open view is
// still open and the link still opens (200), and its row is not ended.
//
// 🔴 RED at the session_key binding (sessionShareEnded compared the window's
// conversation with the one the link was made on): the sweep ended the view
// and the link answered 404.
func TestALinkSurvivesANewConversationInItsWindow(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	wb := &windowBackend{gen: "conv-one", open: true}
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
	f.connectHost(t, w.a.uid, "build-02", wb, func() bool { return key() == "conv-one" })
	form := url.Values{"host": {"build-02"}, "session": {"conv"}, "window": {"@1"}, "lifetime": {"1h"}, "kind": {"read"}}
	rec := w.do(w.h, "POST", sessionSharesPath, form.Encode(), cred{sessionUser: w.a.uid})
	m := sessionLinkTokenRE.FindStringSubmatch(rec.Body.String())
	if rec.Code != http.StatusOK || m == nil {
		t.Fatalf("make a link to the Claude window: %d %s", rec.Code, truncate(rec.Body.String(), 300))
	}
	tok := m[1]
	screen, ended := f.openScreen(t, tok, "")
	shareWaitFor(t, "the screen", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of conv") })

	wb.setGen("conv-two")
	shareWaitFor(t, "the hub to show the new conversation", 5*time.Second, func() bool { return key() == "conv-two" })
	select {
	case <-ended:
		t.Fatalf("the open view ended when its window started a new conversation")
	case <-time.After(600 * time.Millisecond): // six sweeps at 100 ms
	}
	if rec := f.anon("GET", sessionshare.Path(tok)); rec.Code != http.StatusOK {
		t.Errorf("the link after a new conversation in its window: %d; want 200", rec.Code)
	}
	var endedAt *time.Time
	if err := w.pool.QueryRow(w.sys, `SELECT ended_at FROM session_shares WHERE id = $1`, f.linkID(t, tok)).Scan(&endedAt); err != nil || endedAt != nil {
		t.Errorf("the link's ended_at = %v (%v); want NULL", endedAt, err)
	}
	// CONTROL: the window closing still ends it.
	wb.close()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Errorf("the open view did not end within 3 s of its window closing")
	}
	if rec := f.anon("GET", sessionshare.Path(tok)); rec.Code != http.StatusNotFound {
		t.Errorf("the link after its window closed: %d; want 404", rec.Code)
	}
}

// TestAnOpenViewEndsAtItsLinksExpiry: an open screen socket ends at its
// link's expiry — still open half a second before it, closed within three
// seconds after (the fixture's expiry is 1.5 s out, so the assertions
// overshoot the boundary on both sides). The sweep is set to an hour here, so
// it is the view's own deadline, not the sweep, that ends it.
func TestAnOpenViewEndsAtItsLinksExpiry(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	w.srv.shareLiveEvery = time.Hour
	tok := f.makeLink(t, w.a.uid, f.shared, "1h")
	if _, err := w.pool.Exec(w.sys, `UPDATE session_shares SET expires_at = now() + interval '1500 milliseconds' WHERE id = $1`, f.linkID(t, tok)); err != nil {
		t.Fatal(err)
	}
	screen, ended := f.openScreen(t, tok, "")
	shareWaitFor(t, "the screen", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of ") })
	select {
	case <-ended:
		t.Fatalf("the view ended before its link expired")
	case <-time.After(500 * time.Millisecond):
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Errorf("expired: the open view did not end within 3s of its link's expiry")
	}
}

// TestAnotherOwnersLinkCannotBeRevokedOrListed: B naming A's link id on the
// revoke route gets 404 and the link stays live; B's Share page of A's
// session is 404 (B's own build-01 lists no such session). CONTROL: A's own
// revoke of the same id answers 303.
func TestAnotherOwnersLinkCannotBeRevokedOrListed(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	tok := f.makeLink(t, w.a.uid, f.shared, "1h")
	id := f.linkID(t, tok)
	if rec := w.do(w.h, "POST", sessionSharesPath+"/"+itoa(id)+"/revoke", "", cred{sessionUser: w.b.uid}); rec.Code != http.StatusNotFound {
		t.Errorf("B revokes A's link: %d; want 404", rec.Code)
	}
	if rec := f.anon("GET", sessionshare.Path(tok)); rec.Code != http.StatusOK {
		t.Errorf("A's link after B's revoke: %d; want 200 (still live)", rec.Code)
	}
	q := url.Values{"host": {"build-01"}, "session": {f.shared}}.Encode()
	if rec := w.do(w.h, "GET", sessionSharesPath+"?"+q, "", cred{sessionUser: w.b.uid}); rec.Code != http.StatusNotFound {
		t.Errorf("B's Share page of A's session: %d; want 404", rec.Code)
	}
	if rec := w.do(w.h, "POST", sessionSharesPath, url.Values{"host": {"build-01"}, "session": {f.shared}, "lifetime": {"1h"}}.Encode(), cred{sessionUser: w.b.uid}); rec.Code != http.StatusNotFound {
		t.Errorf("B makes a link to A's session: %d; want 404", rec.Code)
	}
	if rec := w.do(w.h, "POST", sessionSharesPath+"/"+itoa(id)+"/revoke", "", cred{sessionUser: w.a.uid}); rec.Code != http.StatusSeeOther {
		t.Errorf("CONTROL: A revokes her own link: %d; want 303", rec.Code)
	}
}

// TestALinkLastsOnlyAChosenWindow: a lifetime outside the four choices is
// refused 400, and each of the four sets an expiry that far out.
func TestALinkLastsOnlyAChosenWindow(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	for _, bad := range []string{"", "2h", "30d", "24"} {
		form := url.Values{"host": {"build-01"}, "session": {f.shared}, "lifetime": {bad}}
		if rec := w.do(w.h, "POST", sessionSharesPath, form.Encode(), cred{sessionUser: w.a.uid}); rec.Code != http.StatusBadRequest {
			t.Errorf("lifetime %q: %d; want 400", bad, rec.Code)
		}
	}
	for v, d := range map[string]time.Duration{"1h": time.Hour, "8h": 8 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour} {
		tok := f.makeLink(t, w.a.uid, f.shared, v)
		var got time.Duration
		if err := w.pool.QueryRow(w.sys, `SELECT extract(epoch FROM expires_at - created_at)::bigint * 1000000000 FROM session_shares WHERE id = $1`, f.linkID(t, tok)).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != d {
			t.Errorf("lifetime %s: the link lasts %s; want %s", v, got, d)
		}
	}
}

// TestLinkGuessingIsThrottledBeforeTheLookup: past the failed-lookup limit an
// address is answered 429 — even for a LIVE link — until the window passes.
// CONTROL: the live link opened before the limit was reached.
func TestLinkGuessingIsThrottledBeforeTheLookup(t *testing.T) {
	f := newShareFix(t)
	defer func(n int) { sessionLinkMissLimit = n }(sessionLinkMissLimit)
	sessionLinkMissLimit = 3
	tok := f.makeLink(t, f.w.a.uid, f.shared, "1h")
	if rec := f.anon("GET", sessionshare.Path(tok)); rec.Code != http.StatusOK {
		t.Fatalf("CONTROL: the live link before any miss: %d", rec.Code)
	}
	for i := 0; i < 3; i++ {
		if rec := f.anon("GET", sessionshare.Path(strings.Repeat("Z", 42)+string(rune('a'+i)))); rec.Code != http.StatusNotFound {
			t.Fatalf("guess %d: %d; want 404", i, rec.Code)
		}
	}
	if rec := f.anon("GET", sessionshare.Path(tok)); rec.Code != http.StatusTooManyRequests {
		t.Errorf("the live link past the limit: %d; want 429", rec.Code)
	}
}
