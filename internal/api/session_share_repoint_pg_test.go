package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/mirrorhost"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sessionshare"
	"github.com/ZacxDev/muster/internal/ui"
)

// SESSION LINKS: 14 DAYS, RE-POINTING AND WATCHING A FULL LINK WITHOUT AN
// ACCOUNT, end to end (session_share.go, session_share_repoint.go, migration
// 0224): the share fixture's REAL mirror, REAL muster-mirrors and a real
// Postgres. Every name is invented.

// restartBackend is a host listing one session, "conv", whose one window is
// re-created by a tmux restart: a new tmux server, and (as tmux numbers its
// windows afresh) possibly another window id. Its screen prints its session
// and screen, so a frame says which window it came from.
type restartBackend struct {
	mu                     sync.Mutex
	open                   bool
	window, server, screen string
}

// restart is a tmux restart: the window comes back as window under server,
// showing screen.
func (b *restartBackend) restart(window, server, screen string) {
	b.mu.Lock()
	b.window, b.server, b.screen = window, server, screen
	b.mu.Unlock()
}

func (b *restartBackend) List(context.Context) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open {
		return nil, nil
	}
	return []string{"conv"}, nil
}

func (b *restartBackend) Windows(context.Context) ([]mirrorhost.WindowInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open {
		return nil, nil
	}
	return []mirrorhost.WindowInfo{{Session: "conv", ID: b.window, Pane: "%7", Active: true, TmuxServer: b.server}}, nil
}

func (b *restartBackend) Attach(_ context.Context, session string, _ bool, _, _ uint16) (mirrorhost.Terminal, error) {
	pr, pw := io.Pipe()
	b.mu.Lock()
	text := "screen of " + session + b.screen + "\r\n"
	b.mu.Unlock()
	go func() { _, _ = pw.Write([]byte(text)) }()
	return &sentinelTerm{r: pr, w: pw}, nil
}

func (b *restartBackend) AttachWindow(ctx context.Context, session, _ string, ro bool, c, r uint16) (mirrorhost.Terminal, error) {
	return b.Attach(ctx, session, ro, c, r)
}

// hostWindow is owner's host's conv window as the hub lists it now: its id
// and tmux server ("" for none listed).
func (f *shareFix) hostWindow(owner int64, host string) (window, server string) {
	for _, h := range f.svc.Hosts(ownerCtx(owner)) {
		if h.Host != host || !h.Online {
			continue
		}
		if e, ok := h.Find("conv", ""); ok && e.Online {
			return e.Window, e.TmuxServer
		}
	}
	return "", ""
}

// connectRestartHost connects owner's host (backend b) and waits until its
// window is listed.
func (f *shareFix) connectRestartHost(t *testing.T, owner int64, host string, b *restartBackend) {
	t.Helper()
	b.mu.Lock()
	want := b.window
	b.mu.Unlock()
	f.connectHost(t, owner, host, b, func() bool { win, _ := f.hostWindow(owner, host); return win == want })
}

// windowQuery is a Share page's address of host's conv/window.
func shareQuery(host, session, window string) url.Values {
	q := url.Values{"host": {host}, "session": {session}}
	if window != "" {
		q.Set("window", window)
	}
	return q
}

// linkTo makes a link of kind to host's session/window through the Share
// page's real form, as owner, and returns its token.
func (f *shareFix) linkTo(t *testing.T, owner int64, q url.Values, kind, lifetime string) string {
	t.Helper()
	form := url.Values{"lifetime": {lifetime}, "kind": {kind}}
	for k, v := range q {
		form[k] = v
	}
	form.Set("tmux_server", f.shownTmuxServer(t, owner, q))
	rec := f.w.do(f.w.h, "POST", sessionSharesPath, form.Encode(), cred{sessionUser: owner})
	m := sessionLinkTokenRE.FindStringSubmatch(rec.Body.String())
	if rec.Code != http.StatusOK || m == nil {
		t.Fatalf("make a %s link to %v: %d %s", kind, q, rec.Code, truncate(rec.Body.String(), 300))
	}
	return m[1]
}

// repoint presses "Point at this window" on owner's Share page of q for link
// id, with cookie (a fresh sign-in when ""), carrying the tmux server the
// page showed.
func (f *shareFix) repoint(t *testing.T, owner, id int64, q url.Values, cookie string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{}
	for k, v := range q {
		form[k] = v
	}
	form.Set("tmux_server", f.shownTmuxServer(t, owner, q))
	if cookie == "" {
		cookie = sessionCookieFor(f.w.srv)
	}
	r := httptest.NewRequest("POST", sessionSharesPath+"/"+strconv.FormatInt(id, 10)+"/repoint", strings.NewReader(form.Encode()))
	r.Host = "muster.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Cookie", cookie)
	r.Header.Set("Origin", "http://muster.test")
	r.Header.Set(isoUserHeader, strconv.FormatInt(owner, 10))
	rec := httptest.NewRecorder()
	f.w.h.ServeHTTP(rec, r)
	return rec
}

// staleSignIn is a browser session signed in a day ago: past the step-up
// window, inside the session's own lifetime.
func (f *shareFix) staleSignIn() string {
	return sessionCookieName + "=" + auth.SignSession(f.w.srv.auth.uiSessionSecret(), time.Now().Add(-24*time.Hour), sessionTTL)
}

// shareRow is one link's stored state.
type shareRow struct {
	ended, revoked, repointed bool
	created, expires          time.Time
	window, server, hash      string
	redeemedBy                int64
}

func (f *shareFix) row(t *testing.T, id int64) shareRow {
	t.Helper()
	var r shareRow
	var ended, revoked, repointed *time.Time
	var by *int64
	if err := f.w.pool.QueryRow(f.w.sys, `SELECT ended_at, revoked_at, repointed_at, created_at, expires_at, window_id, tmux_server, token_sha256, redeemed_by
		FROM session_shares WHERE id = $1`, id).Scan(&ended, &revoked, &repointed, &r.created, &r.expires, &r.window, &r.server, &r.hash, &by); err != nil {
		t.Fatal(err)
	}
	r.ended, r.revoked, r.repointed = ended != nil, revoked != nil, repointed != nil
	if by != nil {
		r.redeemedBy = *by
	}
	return r
}

// links is how many session_shares rows owner has.
func (f *shareFix) links(t *testing.T, owner int64) int {
	t.Helper()
	var n int
	if err := f.w.pool.QueryRow(f.w.sys, `SELECT count(*) FROM session_shares WHERE owner_id = $1`, owner).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *shareFix) waitEnded(t *testing.T, id int64) {
	t.Helper()
	shareWaitFor(t, "link "+itoa(id)+" to be recorded ended", 5*time.Second, func() bool { return f.row(t, id).ended })
}

// TestALinkLastsFourteenDaysAndNoMore: the Share page offers 14 days for
// both kinds of link, and a 14-day link lasts exactly 14 days; 15 days is
// refused by the route (400), by the store (ErrBadLifetime) and — past both —
// by Postgres (session_shares_window), whose bound is 14 days and a minute.
//
// 🔴 RED at the base: there the 14-day choice was refused 400 (the same case
// in TestALinkLastsOnlyAChosenWindow, run at origin/main) and Postgres refused
// a 14-day row (0211's session_shares_window). The store half is RED with 14
// days dropped from sessionshare.Lifetimes.
func TestALinkLastsFourteenDaysAndNoMore(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	// The store first, so its own refusal is what a store regression trips.
	tgt := sessionshare.Target{Host: "build-01", Session: f.shared, TmuxServer: fixtureTmuxServer}
	for _, kind := range []sessionshare.Kind{sessionshare.KindRead, sessionshare.KindFull} {
		if _, err := f.store.Create(ownerCtx(w.a.uid), tgt, kind, 15*24*time.Hour); !errors.Is(err, sessionshare.ErrBadLifetime) {
			t.Errorf("a 15-day %s link through the store: %v; want ErrBadLifetime", kind, err)
		}
		l, err := f.store.Create(ownerCtx(w.a.uid), tgt, kind, 14*24*time.Hour)
		if err != nil {
			t.Errorf("a 14-day %s link through the store: %v", kind, err)
		} else if d := l.ExpiresAt.Sub(l.CreatedAt); d != 14*24*time.Hour {
			t.Errorf("a 14-day %s link through the store lasts %s", kind, d)
		}
	}
	page := w.do(w.h, "GET", sessionSharesPath+"?"+shareQuery("build-01", f.shared, "").Encode(), "", cred{sessionUser: w.a.uid})
	if !strings.Contains(page.Body.String(), `name="lifetime" value="14d"`) || !strings.Contains(page.Body.String(), "14 days") {
		t.Errorf("the Share page offers no 14 days:\n%s", truncate(page.Body.String(), 2000))
	}
	if !strings.Contains(page.Body.String(), `name="lifetime" value="24h" checked`) {
		t.Errorf("the Share page's default is not 24 hours any more")
	}
	tok := f.makeLink(t, w.a.uid, f.shared, "14d")
	r := f.row(t, f.linkID(t, tok))
	if got := r.expires.Sub(r.created); got != 14*24*time.Hour {
		t.Errorf("a 14-day link lasts %s; want 336h0m0s", got)
	}
	form := url.Values{"host": {"build-01"}, "session": {f.shared}, "lifetime": {"15d"}, "kind": {"read"}, "tmux_server": {fixtureTmuxServer}}
	if rec := w.do(w.h, "POST", sessionSharesPath, form.Encode(), cred{sessionUser: w.a.uid}); rec.Code != http.StatusBadRequest ||
		strings.TrimSpace(rec.Body.String()) != "sessionshare: a link lasts 1 hour, 8 hours, 24 hours, 7 days or 14 days" {
		t.Errorf("a 15-day link through the route: %d %q; want 400 naming the five choices", rec.Code, rec.Body.String())
	}
	// Postgres's own bound, reached past the Go check: a row inserted with
	// an expiry chosen by hand.
	insert := func(expiry string) error {
		_, err := w.pool.Exec(ownerCtx(w.a.uid), `INSERT INTO session_shares (host, session, window_id, tmux_server, kind, token_sha256, expires_at)
			VALUES ('build-01', $1, '', $2, 'full', encode(sha256(convert_to($1 || $3, 'UTF8')), 'hex'), now() + $3::interval)`, f.shared, fixtureTmuxServer, expiry)
		return err
	}
	if err := insert("14 days"); err != nil {
		t.Errorf("Postgres refuses a 14-day row: %v", err)
	}
	err := insert("15 days")
	if err == nil || !strings.Contains(err.Error(), "session_shares_window") {
		t.Errorf("Postgres takes a 15-day row: %v; want session_shares_window to refuse it", err)
	}
}

// TestAnEndedLinkIsPointedAtThisWindow: a link to conv/@1; tmux restarts
// there, and the session comes back as conv/@2 under a new server, showing
// something else. The link is ended (404). The Share page of conv/@2 lists it
// under the ended links with "Point at this window" (a step-up form); the
// owner presses it; the SAME address now opens conv/@2's screen, until the
// SAME expiry; the old row is retired (re-pointed, its token hash gone) and
// the new one is listed live; one audit row names both. A second press on the
// old id is refused.
//
// 🔴 At the base there is no re-point: the link stays a 404 for good. RED
// with the old row kept (its token hash not replaced) and with the expiry
// extended.
func TestAnEndedLinkIsPointedAtThisWindow(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	b := &restartBackend{open: true, window: "@1", server: "700:1790000007", screen: " before the restart"}
	f.connectRestartHost(t, w.a.uid, "build-21", b)
	tok := f.linkTo(t, w.a.uid, shareQuery("build-21", "conv", "@1"), "read", "8h")
	old := f.linkID(t, tok)
	before := f.row(t, old)

	b.restart("@2", "701:1790000008", " after the restart")
	shareWaitFor(t, "the hub to list conv/@2", 5*time.Second, func() bool { win, _ := f.hostWindow(w.a.uid, "build-21"); return win == "@2" })
	f.waitEnded(t, old)
	if rec := f.anon("GET", sessionshare.Path(tok)); rec.Code != http.StatusNotFound {
		t.Fatalf("CONTROL: the link after the restart: %d; want 404", rec.Code)
	}

	q := shareQuery("build-21", "conv", "@2")
	page := w.do(w.h, "GET", sessionSharesPath+"?"+q.Encode(), "", cred{sessionUser: w.a.uid}).Body.String()
	for _, want := range []string{`data-share-ended="` + itoa(old) + `"`, `action="/session-shares/` + itoa(old) + `/repoint"`, "data-step-up-form", ui.SessionShareRepointWords, "musterStepUp"} {
		if !strings.Contains(page, want) {
			t.Errorf("the Share page of conv/@2 lacks %q", want)
		}
	}
	if strings.Contains(page, `data-share-link="`+itoa(old)+`"`) {
		t.Errorf("the ended link is listed as working")
	}

	rec := f.repoint(t, w.a.uid, old, q, "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != sessionSharesPath+"?"+q.Encode() {
		t.Fatalf("Point at this window: %d → %q; want 303 back to the Share page\n%s", rec.Code, rec.Header().Get("Location"), truncate(rec.Body.String(), 400))
	}
	now := f.linkID(t, tok)
	if now == old {
		t.Fatalf("the link's token still names the old row %d", old)
	}
	after, retired := f.row(t, now), f.row(t, old)
	if after.window != "@2" || after.server != "701:1790000008" || after.ended || after.revoked || after.repointed {
		t.Errorf("the re-pointed link: %+v; want live on @2 under 701:1790000008", after)
	}
	if !after.expires.Equal(before.expires) || !after.created.Equal(before.created) {
		t.Errorf("re-pointing moved the expiry: %s → %s (made %s → %s); want unchanged", before.expires, after.expires, before.created, after.created)
	}
	if !retired.repointed || !retired.ended || retired.window != "@1" || retired.server != "700:1790000007" || retired.hash == before.hash {
		t.Errorf("the old row: %+v; want ended, re-pointed, still on @1, its token hash replaced", retired)
	}
	screen, _ := f.openScreen(t, tok, "")
	shareWaitFor(t, "the re-pointed link's screen", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of conv after the restart") })
	var detail string
	if err := w.pool.QueryRow(w.sys, `SELECT detail::text FROM audit_log WHERE action = $1 AND object = $2 AND user_id = $3`,
		sessionshare.ActionRepoint, sessionshare.Object(now), w.a.uid).Scan(&detail); err != nil {
		t.Errorf("the owner's audit row of the re-point: %v", err)
	} else if !strings.Contains(detail, `"repointed_from": `+itoa(old)) || !strings.Contains(detail, `"from_window": "@1"`) || !strings.Contains(detail, `"window": "@2"`) {
		t.Errorf("the re-point's audit row: %s; want it to name link %d on @1 and the new @2", detail, old)
	}
	page = w.do(w.h, "GET", sessionSharesPath+"?"+q.Encode(), "", cred{sessionUser: w.a.uid}).Body.String()
	if !strings.Contains(page, `data-share-link="`+itoa(now)+`"`) || strings.Contains(page, `data-share-ended=`) {
		t.Errorf("the Share page after the re-point does not list the link as working, or still lists an ended one")
	}
	if rec := f.repoint(t, w.a.uid, old, q, ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), SessionShareRepointGone) {
		t.Errorf("pointing the old row again: %d; want 404 %q", rec.Code, SessionShareRepointGone)
	}
}

// endedOn makes a read link to A's session on build-01 and closes its window
// (the session leaves the host's list, then comes back), so the link is
// ended and its session listed again. It returns the link's id.
func (f *shareFix) endedOn(t *testing.T, session string) int64 {
	t.Helper()
	tok := f.makeLink(t, f.w.a.uid, session, "1h")
	id := f.linkID(t, tok)
	f.backendA.drop(session)
	f.waitEnded(t, id)
	f.backendA.add(session)
	shareWaitFor(t, session+" to be listed again", 5*time.Second, func() bool { return f.svc.Hub().Online(f.w.a.uid, "build-01", session) })
	return id
}

// TestARepointIsRefusedUnlessTheLinkEndedAndIsTheOwners: "Point at this
// window" is refused 404, writing no row, for a link that never ended, one
// revoked or expired after it ended, one made for ANOTHER session of the
// owner's, and — through B's own Share page — another owner's. Neither the
// revoked nor the expired one is listed. CONTROL: the owner's own ended link
// on that session is re-pointed (303).
func TestARepointIsRefusedUnlessTheLinkEndedAndIsTheOwners(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	q := shareQuery("build-01", f.shared, "")
	revoked, expired, mine := f.endedOn(t, f.shared), f.endedOn(t, f.shared), f.endedOn(t, f.shared)
	live := f.linkID(t, f.makeLink(t, w.a.uid, f.shared, "1h"))
	if _, err := f.store.Revoke(ownerCtx(w.a.uid), revoked); err != nil {
		t.Fatalf("revoking an ended link: %v", err)
	}
	if _, err := w.pool.Exec(w.sys, `UPDATE session_shares SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 minute' WHERE id = $1`, expired); err != nil {
		t.Fatal(err)
	}
	other := f.endedOn(t, f.sibling)
	page := w.do(w.h, "GET", sessionSharesPath+"?"+q.Encode(), "", cred{sessionUser: w.a.uid}).Body.String()
	for id, listed := range map[int64]bool{revoked: false, expired: false, other: false, mine: true} {
		if got := strings.Contains(page, `data-share-ended="`+itoa(id)+`"`); got != listed {
			t.Errorf("link %d listed as re-pointable on the Share page: %v; want %v", id, got, listed)
		}
	}

	rows := f.links(t, w.a.uid)
	for name, id := range map[string]int64{"never ended": live, "revoked": revoked, "expired": expired, "another session's": other} {
		if rec := f.repoint(t, w.a.uid, id, q, ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), SessionShareRepointGone) {
			t.Errorf("pointing a %s link: %d; want 404 %q", name, rec.Code, SessionShareRepointGone)
		}
	}
	// B, on B's own Share page of B's own session, names A's ended link.
	if rec := f.repoint(t, w.b.uid, mine, shareQuery("build-01", f.bSession, ""), ""); rec.Code != http.StatusNotFound {
		t.Errorf("B pointing A's link at B's window: %d; want 404", rec.Code)
	}
	if n := f.links(t, w.a.uid); n != rows {
		t.Errorf("the refused presses wrote rows: %d → %d", rows, n)
	}
	if n := f.links(t, w.b.uid); n != 0 {
		t.Errorf("B has %d links after pointing A's; want 0", n)
	}
	if rec := f.repoint(t, w.a.uid, mine, q, ""); rec.Code != http.StatusSeeOther {
		t.Errorf("CONTROL: A pointing her own ended link: %d; want 303\n%s", rec.Code, truncate(rec.Body.String(), 300))
	}
}

// TestARepointNeedsAFreshSignIn: the owner's press with a sign-in from a day
// ago is refused 403 with the step-up header and the refusal on the Share
// page (with its dialog), and points nothing; the same press on a fresh
// sign-in goes through. (It is sessionShareRepointGate, in freshGates.)
func TestARepointNeedsAFreshSignIn(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	id := f.endedOn(t, f.shared)
	q := shareQuery("build-01", f.shared, "")
	rows := f.links(t, w.a.uid)
	rec := f.repoint(t, w.a.uid, id, q, f.staleSignIn())
	if rec.Code != http.StatusForbidden || rec.Header().Get("X-Muster-Step-Up") != "required" || !says(rec.Body.String(), SessionShareRepointStepUp) {
		t.Errorf("a stale press: %d (step-up %q); want 403 asking to confirm\n%s", rec.Code, rec.Header().Get("X-Muster-Step-Up"), truncate(rec.Body.String(), 400))
	}
	if !strings.Contains(rec.Body.String(), "musterStepUp") {
		t.Errorf("the refusal's page carries no confirm dialog")
	}
	if r := f.row(t, id); r.repointed || f.links(t, w.a.uid) != rows {
		t.Errorf("a stale press pointed the link (%+v) or wrote a row", r)
	}
	if rec := f.repoint(t, w.a.uid, id, q, ""); rec.Code != http.StatusSeeOther || !f.row(t, id).repointed {
		t.Errorf("CONTROL: a fresh press: %d; want 303 and the link re-pointed", rec.Code)
	}
}

// guestSend is uid's browser-submitted send of text into host/session (the
// grant path: owner=).
func (f *shareFix) guestSend(uid int64, host, session, window, text string) *httptest.ResponseRecorder {
	body := url.Values{"host": {host}, "session": {session}, "text": {text}, "nonce": {newSendNonce()}}
	if window != "" {
		body.Set("window", window)
	}
	r := httptest.NewRequest("POST", ui.MirrorTerminalSendPath+"?owner="+strconv.FormatInt(f.w.a.uid, 10), strings.NewReader(body.Encode()))
	r.Host = "muster.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Cookie", sessionCookieFor(f.w.srv))
	r.Header.Set("Origin", "http://muster.test")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Sec-Fetch-Mode", "navigate")
	r.Header.Set("Sec-Fetch-Dest", "document")
	r.Header.Set(isoUserHeader, strconv.FormatInt(uid, 10))
	rec := httptest.NewRecorder()
	f.w.h.ServeHTTP(rec, r)
	return rec
}

// TestAGuestKeepsItsAccountAndTypesAgainAfterARepoint: a guest bound to a
// full link types into it; the window goes away and the link ends. While it
// is re-pointable the guest is NOT due for removal (not even with no grace at
// all), and its send is 404. The owner points it at the session's window: the
// guest types again (the paste lands) through the new row, whose binding is
// the same account, while the old row's page is 404. CONTROL: once the owner
// revokes the link, the guest is due.
//
// 🔴 RED with the base's guestEnded (it counted ended_at): the guest was due
// as soon as its window went away; and RED with the binding not copied to the
// new row.
func TestAGuestKeepsItsAccountAndTypesAgainAfterARepoint(t *testing.T) {
	f := newShareFixWith(t, true)
	w := f.w
	session := "typed" + w.suffix
	pb := &pasteBackend{shareBackend: &shareBackend{sessions: []string{session}, server: fixtureTmuxServer}}
	f.connectHost(t, w.a.uid, "build-22", pb, func() bool { return f.svc.Hub().Online(w.a.uid, "build-22", session) })
	guest := scanGuest(t, w, "Repoint Guest "+w.suffix)
	l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-22", Session: session, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := f.store.Redeem(context.Background(), l.Token, guest)
	if err != nil {
		t.Fatal(err)
	}
	if rec := f.guestSend(guest, "build-22", session, "", "first"); rec.Code != http.StatusSeeOther || !slices.Equal(pb.pasted(), []string{"first"}) {
		t.Fatalf("CONTROL: the guest's send before: %d, pasted %q", rec.Code, pb.pasted())
	}
	due := func() bool {
		ids, err := f.store.GuestsDue(context.Background(), 0, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(ids, guest)
	}

	pb.drop(session)
	f.waitEnded(t, grant.ID)
	if rec := f.guestSend(guest, "build-22", session, "", "while gone"); rec.Code != http.StatusNotFound {
		t.Errorf("the guest's send while its window is gone: %d; want 404", rec.Code)
	}
	if due() {
		t.Errorf("🔴 the guest of a re-pointable link is due for removal")
	}
	if _, err := f.store.RemoveGuest(context.Background(), guest, 0, func(context.Context, string) error { return nil }); !errors.Is(err, sessionshare.ErrGuestNotDue) {
		t.Errorf("removing the guest of a re-pointable link: %v; want ErrGuestNotDue", err)
	}

	pb.add(session)
	shareWaitFor(t, "the session to be listed again", 5*time.Second, func() bool { return f.svc.Hub().Online(w.a.uid, "build-22", session) })
	if rec := f.repoint(t, w.a.uid, grant.ID, shareQuery("build-22", session, ""), ""); rec.Code != http.StatusSeeOther {
		t.Fatalf("Point at this window: %d %s", rec.Code, truncate(rec.Body.String(), 300))
	}
	now := f.linkID(t, l.Token)
	if r := f.row(t, now); r.redeemedBy != guest {
		t.Fatalf("the re-pointed link is bound to %d; want the guest %d", r.redeemedBy, guest)
	}
	if rec := f.guestSend(guest, "build-22", session, "", "second"); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != sharedSessionPath(now) {
		t.Errorf("the guest's send after the re-point: %d → %q; want 303 → %s", rec.Code, rec.Header().Get("Location"), sharedSessionPath(now))
	}
	if got := pb.pasted(); !slices.Equal(got, []string{"first", "second"}) {
		t.Errorf("pasted: %q; want the guest's two messages and nothing from while it was gone", got)
	}
	if rec := w.do(w.h, "GET", sharedSessionPath(grant.ID), "", cred{sessionUser: guest}); rec.Code != http.StatusNotFound {
		t.Errorf("the old row's shared page: %d; want 404", rec.Code)
	}
	if rec := w.do(w.h, "GET", sharedSessionPath(now), "", cred{sessionUser: guest}); rec.Code != http.StatusOK {
		t.Errorf("the new row's shared page: %d; want 200", rec.Code)
	}
	if due() {
		t.Errorf("the guest of a live re-pointed link is due for removal")
	}
	if _, err := f.store.Revoke(ownerCtx(w.a.uid), now); err != nil {
		t.Fatal(err)
	}
	if !due() {
		t.Errorf("CONTROL: the guest is not due once its one link is revoked (no grace)")
	}
}

// TestTheGuestTimerCountsOnlyRevokesExpiriesAndRepoints pins guestEnded on
// each way a guest's one link can stand, two hours on (grace one hour): a
// link whose window went away and that is still within its lifetime keeps the
// guest; one that then expired, or was revoked, does not; a retired row whose
// successor is live keeps it through the successor, and once the successor
// is revoked it does not.
func TestTheGuestTimerCountsOnlyRevokesExpiriesAndRepoints(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := w.pool.Exec(w.sys, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range []struct {
		name string
		set  func(id int64)
		due  bool
	}{
		{"its window went away two hours ago, still within its lifetime", func(id int64) {
			exec(`UPDATE session_shares SET created_at = now() - interval '3 hours', ended_at = now() - interval '2 hours', expires_at = now() + interval '1 day' WHERE id = $1`, id)
		}, false},
		{"its window went away, and it expired two hours ago", func(id int64) {
			exec(`UPDATE session_shares SET created_at = now() - interval '4 hours', ended_at = now() - interval '3 hours', expires_at = now() - interval '2 hours' WHERE id = $1`, id)
		}, true},
		{"its window went away, and it was revoked two hours ago", func(id int64) {
			exec(`UPDATE session_shares SET ended_at = now() - interval '3 hours', revoked_at = now() - interval '2 hours' WHERE id = $1`, id)
		}, true},
		{"live", func(int64) {}, false},
	} {
		guest := scanGuest(t, w, "Timer Guest "+strconv.Itoa(i)+" "+w.suffix)
		l, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-01", Session: f.shared, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, 24*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Redeem(ctx, l.Token, guest); err != nil {
			t.Fatal(err)
		}
		c.set(l.ID)
		ids, err := f.store.GuestsDue(ctx, time.Hour, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(ids, guest); got != c.due {
			t.Errorf("%s: the guest is due %v; want %v", c.name, got, c.due)
		}
	}

	// Re-pointed: the retired row stops holding the guest, its successor
	// holds it.
	guest := scanGuest(t, w, "Timer Guest moved "+w.suffix)
	id := f.endedOn(t, f.sibling)
	exec(`UPDATE session_shares SET kind = 'full' WHERE id = $1`, id)
	var tok string
	tok, err := sessionshare.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE session_shares SET token_sha256 = $2 WHERE id = $1`, id, sessionshare.TokenHash(tok))
	if _, err := w.pool.Exec(w.sys, `UPDATE session_shares SET redeemed_by = $2, redeemed_at = now() WHERE id = $1`, id, guest); err != nil {
		t.Fatal(err)
	}
	moved, err := f.store.Repoint(ownerCtx(w.a.uid), id, sessionshare.Target{Host: "build-01", Session: f.sibling, TmuxServer: fixtureTmuxServer})
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE session_shares SET repointed_at = now() - interval '2 hours' WHERE id = $1`, id)
	if ids, _ := f.store.GuestsDue(ctx, time.Hour, 0, 1000); slices.Contains(ids, guest) {
		t.Errorf("re-pointed two hours ago, its successor live: the guest is due")
	}
	exec(`UPDATE session_shares SET revoked_at = now() - interval '2 hours' WHERE id = $1`, moved.ID)
	if ids, _ := f.store.GuestsDue(ctx, time.Hour, 0, 1000); !slices.Contains(ids, guest) {
		t.Errorf("re-pointed, its successor revoked two hours ago: the guest is not due")
	}
}

// fullLink makes a full-access link to A's shared session through the store
// (the Share page offers the kind only in GoTrue mode) and returns it.
func (f *shareFix) fullLink(t *testing.T) sessionshare.Share {
	t.Helper()
	l, err := f.store.Create(ownerCtx(f.w.a.uid), sessionshare.Target{Host: "build-01", Session: f.shared, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestAFullLinkWatchedWithoutAnAccountIsReadOnlyAndBindsNothing: a full link's
// join page offers "Continue without an account" (/w/<token>/watch). With no
// credential at all that page shows the session read-only — its screen, and
// "Make an account to type" — and writes NO binding (redeemed_by and
// redeemed_at stay NULL); its first watch is audited once, as the owner's
// anonymous row. Live keys are refused 403 (as a read link's), the preview
// hand-off it mints carries the READ role (the gateway then refuses Open and
// Close, 403 read_only) and an anonymous audit row, and a question's answer
// route is not theirs. The link is then still claimed by an account (the
// redeem binds it), after which watching without an account still works and
// no longer offers to make an account.
//
// 🔴 RED with the base's door rule restored (a full link opened its join page
// and nothing else): watching was 404. RED too with watching writing
// redeemed_at, and with the read-only view keeping the full kind (the
// preview hand-off then carried role full).
func TestAFullLinkWatchedWithoutAnAccountIsReadOnlyAndBindsNothing(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	f.withPreviews(t)
	pid, ptok := viewerPluginFor(t, w, w.a.uid)
	l := f.fullLink(t)
	join := f.anon("GET", sessionshare.Path(l.Token))
	if join.Code != http.StatusOK || !strings.Contains(join.Body.String(), `href="`+sessionshare.Path(l.Token)+`/watch"`) || !strings.Contains(join.Body.String(), "Continue without an account") {
		t.Fatalf("the join page offers no way to watch without an account: %d\n%s", join.Code, truncate(join.Body.String(), 800))
	}
	for i := 0; i < 2; i++ {
		page := f.anon("GET", sessionshare.Path(l.Token)+"/watch")
		body := page.Body.String()
		if page.Code != http.StatusOK || !strings.Contains(body, `data-ws="`+sessionshare.Path(l.Token)+`/terminal/ws"`) {
			t.Fatalf("watching without an account: %d\n%s", page.Code, truncate(body, 600))
		}
		// (Markup only: the owner's Preview panel's script names routes of
		// its own.)
		for _, leak := range []string{`id="mv-input"`, `id="mv-send"`, `name="text"`, `data-keys=""`, `id="shared-asks"`, `id="stepup-dialog"`} {
			if strings.Contains(body, leak) {
				t.Errorf("the read-only page carries %q", leak)
			}
		}
		if !strings.Contains(body, ui.SessionLinkJoinWords) || !strings.Contains(body, `data-session-link="`+sessionshare.Path(l.Token)+`/watch"`) {
			t.Errorf("the read-only page of an unclaimed link offers no join, or polls the wrong address")
		}
	}
	unbound := func(what string) {
		t.Helper()
		var by *int64
		var at *time.Time
		if err := w.pool.QueryRow(w.sys, `SELECT redeemed_by, redeemed_at FROM session_shares WHERE id = $1`, l.ID).Scan(&by, &at); err != nil || by != nil || at != nil {
			t.Errorf("%s: redeemed_by %v, redeemed_at %v (%v); want both NULL", what, by, at, err)
		}
	}
	unbound("after two watches")
	if n := f.auditCount(t, sessionshare.ActionWatch, l.ID); n != 1 {
		t.Errorf("audit rows of watching without an account, after two: %d; want 1", n)
	}
	if n := f.auditCount(t, sessionshare.ActionRedeem, l.ID); n != 0 {
		t.Errorf("redeem audit rows after watching: %d; want 0", n)
	}
	if rec := f.anon("GET", sessionshare.Path(l.Token)+"/terminal/ws?mode="+terminalModeInteractive); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), SessionLinkReadOnlyRefusal) {
		t.Errorf("live keys without an account: %d %q; want 403 %q", rec.Code, rec.Body.String(), SessionLinkReadOnlyRefusal)
	}
	screen, _ := f.openScreen(t, l.Token, "")
	shareWaitFor(t, "the read-only screen", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of "+f.shared) })

	mint := httptest.NewRequest("POST", sessionshare.Path(l.Token)+"/preview-handoff", strings.NewReader(`{"plugin":`+strconv.FormatInt(pid, 10)+`}`))
	mint.Host = "muster.test"
	mint.Header.Set("Content-Type", "application/json")
	mrec := httptest.NewRecorder()
	w.h.ServeHTTP(mrec, mint)
	red := f.pluginCall("/plugin/v1/handoffs/redeem", ptok, `{"code":"`+shareCodeOf(t, mrec)+`"}`)
	var h plugins.Handoff
	if err := json.Unmarshal(red.Body.Bytes(), &h); red.Code != http.StatusOK || err != nil || h.Share == nil {
		t.Fatalf("redeem: %d %s", red.Code, red.Body.String())
	}
	if h.Share.ID != l.ID || h.Share.Role != "read" {
		t.Errorf("the anonymous watcher's preview hand-off: share %d role %q; want %d read", h.Share.ID, h.Share.Role, l.ID)
	}
	var via, detail string
	if err := w.pool.QueryRow(w.sys, `SELECT via, detail::text FROM audit_log WHERE action = $1 AND object = $2 AND user_id = $3`,
		sessionshare.ActionGuestPreviewHandoff, sessionshare.Object(l.ID), w.a.uid).Scan(&via, &detail); err != nil || via != "session-link" || strings.Contains(detail, `"guest"`) {
		t.Errorf("the hand-off's audit row: via %q detail %s (%v); want session-link with no guest", via, detail, err)
	}
	if rec := f.anon("POST", sharedSessionPath(l.ID)+"/asks/1/answer"); rec.Code == http.StatusOK || (rec.Code == http.StatusSeeOther && rec.Header().Get("Location") == sharedSessionPath(l.ID)) {
		t.Errorf("an answer without an account: %d → %q; want it refused", rec.Code, rec.Header().Get("Location"))
	}
	unbound("after the screen, the preview and the answer")

	// The link can still be claimed, by an account — B, a member here.
	if _, err := f.store.Redeem(context.Background(), l.Token, w.b.uid); err != nil {
		t.Fatalf("claiming the link after anonymous watching: %v", err)
	}
	page := f.anon("GET", sessionshare.Path(l.Token)+"/watch")
	if page.Code != http.StatusOK || strings.Contains(page.Body.String(), ui.SessionLinkJoinWords) {
		t.Errorf("watching a claimed link without an account: %d, join offered %v; want 200 with no join", page.Code, strings.Contains(page.Body.String(), ui.SessionLinkJoinWords))
	}
	var by int64
	if err := w.pool.QueryRow(w.sys, `SELECT redeemed_by FROM session_shares WHERE id = $1`, l.ID).Scan(&by); err != nil || by != w.b.uid {
		t.Errorf("after an anonymous watch of a claimed link, it is bound to %d (%v); want B %d", by, err, w.b.uid)
	}
}

// TestTheSharePageTellsTheGuestFromAnonymousWatchers: a full link claimed by
// a guest, with the guest's screen open and one screen open without an
// account. The Share page says the guest is here AND that one person is
// watching without an account; with only the anonymous screen open, it says
// the guest joined and one person watches without an account — never that
// the guest is here.
func TestTheSharePageTellsTheGuestFromAnonymousWatchers(t *testing.T) {
	gf := newGuestFix(t)
	w := gf.w
	row := func() string {
		page := w.do(w.h, "GET", sessionSharesPath+"?"+shareQuery("build-01", gf.shared, "").Encode(), "", cred{sessionUser: w.a.uid}).Body.String()
		i := strings.Index(page, `data-share-link="`+itoa(gf.grant.ID)+`"`)
		if i < 0 {
			t.Fatalf("the Share page does not list the full link")
		}
		end := strings.Index(page[i:], "</li>")
		return page[i : i+end]
	}
	anonScreen, _ := gf.openScreen(t, gf.grant.Token, "")
	shareWaitFor(t, "the anonymous screen", 5*time.Second, func() bool { return strings.Contains(anonScreen(), "screen of "+gf.shared) })
	r := row()
	if !strings.Contains(r, "Example Guest "+w.suffix+" joined") || !strings.Contains(r, "1 person is watching without an account") || strings.Contains(r, "is here now") {
		t.Errorf("anonymous only: the row says %q; want the guest joined, 1 without an account, not here", r)
	}
	screen, _, code := gf.openAs(t, gf.guest, gf.q(gf.shared))
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("the guest's own screen: %d", code)
	}
	shareWaitFor(t, "the guest's screen", 5*time.Second, func() bool { return strings.Contains(screen(), "screen of "+gf.shared) })
	if r := row(); !strings.Contains(r, "Example Guest "+w.suffix+" is here now") || !strings.Contains(r, "1 person is watching without an account") {
		t.Errorf("both: the row says %q; want the guest here and 1 without an account", r)
	}
}

// TestAnonymousViewsNeverTakeTheAccountsSlots: three views of a full link
// without an account fill the anonymous quota (a fourth is refused); the
// bound account's own view still opens, and its three are its own.
//
// 🔴 RED with one shared quota: the account's view was refused while three
// strangers watched.
func TestAnonymousViewsNeverTakeTheAccountsSlots(t *testing.T) {
	s := &Server{}
	s.shareLive.sweep.Do(func() {}) // no sweep: this test opens views by hand
	full := sessionshare.Share{ID: 7, Kind: sessionshare.KindFull, ExpiresAt: time.Now().Add(time.Hour), RedeemedBy: 9}
	anon := full.ReadOnlyView()
	var dones []func()
	defer func() {
		for _, d := range dones {
			d()
		}
	}()
	open := func(l sessionshare.Share) bool {
		_, done, ok := s.shareLiveOpen(context.Background(), l)
		if ok {
			dones = append(dones, done)
		}
		return ok
	}
	for i := 0; i < sessionLinkMaxViews; i++ {
		if !open(anon) {
			t.Fatalf("anonymous view %d refused", i+1)
		}
	}
	if open(anon) {
		t.Errorf("a fourth anonymous view opened")
	}
	for i := 0; i < sessionLinkMaxViews; i++ {
		if !open(full) {
			t.Errorf("🔴 the bound account's view %d was refused while %d anonymous views were open", i+1, sessionLinkMaxViews)
		}
	}
	if open(full) {
		t.Errorf("a fourth view of the bound account opened")
	}
	if v := s.shareWatching([]int64{7})[7]; v != (shareViews{Account: 3, Anonymous: 3}) {
		t.Errorf("the link's views: %+v; want 3 and 3", v)
	}
}

// TestEveryShareDoorFollowsARepoint is the behavioural half of the share-door
// ledger (TestTheShareDoorsAreExactlyThese): a guest's full link and a read
// link on conv/@1, and a preview code minted for the guest on @1; tmux
// restarts (conv/@2, a new server); the owner points both links at conv/@2.
// Then every door reaches @2 through the new rows and nothing through the
// old: the link door (ByToken) opens @2's screen; the grant gate
// (MyGrantsOn) opens @2 for the guest and answers @1 404; the guest's page
// (MyGrants, grantOfRequest) is the new row's, the old row's is 404; the
// gateway's liveness check (LiveOwnedAmong) answers the new ids live and the
// old ones dead; and the preview code minted for @1 redeems to nothing.
func TestEveryShareDoorFollowsARepoint(t *testing.T) {
	gf := &guestFix{shareFix: newShareFixWith(t, false)}
	f := gf.shareFix
	w := f.w
	f.withPreviews(t)
	pid, ptok := viewerPluginFor(t, w, w.a.uid)
	b := &restartBackend{open: true, window: "@1", server: "710:1790000017", screen: " on the first tmux"}
	f.connectRestartHost(t, w.a.uid, "build-23", b)
	guest := scanGuest(t, w, "Door Guest "+w.suffix)
	full, err := f.store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-23", Session: "conv", Window: "@1", TmuxServer: "710:1790000017"}, sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := f.store.Redeem(context.Background(), full.Token, guest)
	if err != nil {
		t.Fatal(err)
	}
	readTok := f.linkTo(t, w.a.uid, shareQuery("build-23", "conv", "@1"), "read", "1h")
	readOld := f.linkID(t, readTok)
	mint := w.do(w.h, "POST", sharedSessionPath(grant.ID)+"/preview-handoff", `{"plugin":`+strconv.FormatInt(pid, 10)+`}`, cred{sessionUser: guest})
	oldCode := shareCodeOf(t, mint)

	b.restart("@2", "711:1790000018", " on the second tmux")
	shareWaitFor(t, "the hub to list conv/@2", 5*time.Second, func() bool { win, _ := f.hostWindow(w.a.uid, "build-23"); return win == "@2" })
	f.waitEnded(t, grant.ID)
	f.waitEnded(t, readOld)
	q := shareQuery("build-23", "conv", "@2")
	for _, id := range []int64{grant.ID, readOld} {
		if rec := f.repoint(t, w.a.uid, id, q, ""); rec.Code != http.StatusSeeOther {
			t.Fatalf("pointing link %d at conv/@2: %d %s", id, rec.Code, truncate(rec.Body.String(), 300))
		}
	}
	grantNew, readNew := f.linkID(t, full.Token), f.linkID(t, readTok)

	// The link door.
	screen, _ := f.openScreen(t, readTok, "")
	shareWaitFor(t, "the read link's screen of @2", 5*time.Second, func() bool { return strings.Contains(screen(), "on the second tmux") })
	// The grant gate, by the window the request names.
	owner := strconv.FormatInt(w.a.uid, 10)
	gq := url.Values{"host": {"build-23"}, "session": {"conv"}, "window": {"@2"}, "owner": {owner}}
	gs, _, code := gf.openAs(t, guest, gq)
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("the guest's screen of @2 after the re-point: %d", code)
	}
	shareWaitFor(t, "the guest's screen of @2", 5*time.Second, func() bool { return strings.Contains(gs(), "on the second tmux") })
	gq.Set("window", "@1")
	if _, _, code := gf.openAs(t, guest, gq); code != http.StatusNotFound {
		t.Errorf("the guest's screen of @1 after the re-point: %d; want 404", code)
	}
	// The guest's page.
	if rec := w.do(w.h, "GET", sharedSessionPath(grantNew), "", cred{sessionUser: guest}); rec.Code != http.StatusOK {
		t.Errorf("the guest's page of the new row: %d; want 200", rec.Code)
	}
	if rec := w.do(w.h, "GET", sharedSessionPath(grant.ID), "", cred{sessionUser: guest}); rec.Code != http.StatusNotFound {
		t.Errorf("the guest's page of the old row: %d; want 404", rec.Code)
	}
	// The gateway's check, by share id.
	ids := []int64{grant.ID, readOld, grantNew, readNew}
	slices.Sort(ids)
	var parts []string
	for _, id := range ids {
		parts = append(parts, itoa(id))
	}
	chk := f.pluginCall(sharesCheckPath, ptok, `{"shares":[`+strings.Join(parts, ",")+`]}`)
	var live struct{ Live []int64 }
	if err := json.Unmarshal(chk.Body.Bytes(), &live); err != nil || chk.Code != http.StatusOK {
		t.Fatalf("the check: %d %s", chk.Code, chk.Body.String())
	}
	slices.Sort(live.Live)
	want := []int64{grantNew, readNew}
	slices.Sort(want)
	if !slices.Equal(live.Live, want) {
		t.Errorf("the gateway's check answers %v live; want only the new rows %v", live.Live, want)
	}
	// A preview code minted for @1.
	if rec := f.pluginCall("/plugin/v1/handoffs/redeem", ptok, `{"code":"`+oldCode+`"}`); rec.Code != http.StatusNotFound {
		t.Errorf("🔴 a preview code minted for the old window redeems after the re-point: %d %s", rec.Code, rec.Body.String())
	}
	// And Postgres keeps a row's window for good.
	if _, err := w.pool.Exec(w.sys, `UPDATE session_shares SET window_id = '@2' WHERE id = $1`, grant.ID); err == nil || !strings.Contains(err.Error(), "never changes") {
		t.Errorf("moving a row's window in place: %v; want session_shares_binding_fixed to refuse it", err)
	}
}
