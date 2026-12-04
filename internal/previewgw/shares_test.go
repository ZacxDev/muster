package previewgw

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/preview/wire"
)

// A SESSION SHARE'S PREVIEWS (shares.go), through the real gateway with the
// fake muster: a share's page, its entry codes and its cookie.

// shareSession enters the session page through share id (role) on window,
// as muster's share hand-off would, and returns its page token.
func (e *gwEnv) shareSession(t *testing.T, window string, id int64, role string, exp time.Time) string {
	t.Helper()
	a := e.enter(t, e.fm.shareHandoff("mpl_owner1", 1, "alpha", "main", window, id, role, exp), 10)
	if a.status != http.StatusOK {
		t.Fatalf("enter through share %d: HTTP %d\n%s", id, a.status, a.body)
	}
	return pageToken(t, a)
}

// cookieNamed is the value a response sets for cookie name, "" for none.
func cookieNamed(a answer, name string) string {
	resp := http.Response{Header: a.header}
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

func withShareCookie(id, v string) http.Header {
	return http.Header{"Cookie": {ShareCookie + "=" + v}, "Sec-Fetch-Site": {"same-origin"}, "Origin": {"https://" + pHost(id)}}
}

// TestAReadShareOpensOnlyWhatIsAlreadyOpen: a read share's page on @1 lists
// the open preview but no offer and no Close; Open on an offer and Close are
// 403 read_only; Open on the open preview mints an entry code whose use sets
// a SHARE cookie — never an owner cookie — that the app is reached with; and
// that cookie is not an owner cookie (checkOwnerCookie refuses it).
// CONTROL: the owner's own page lists the offer and Close.
func TestAReadShareOpensOnlyWhatIsAlreadyOpen(t *testing.T) {
	e := newGW(t, gwOpts{})
	fh, owner, id, _ := e.openedPreview(t)
	agentOpen(t, fh, "r9", "@1", 8000) // a second listener's preview, so offers and previews both exist
	e.relist(t, fh, 1, "alpha", wire.Listener{Port: 5173, Process: "vite", Window: "@1"}, wire.Listener{Port: 9000, Process: "docs", Window: "@1"})
	if l := e.do(t, http.MethodGet, webHost(), listPath, bearer(owner), ""); !strings.Contains(l.body, `data-port="9000"`) || !strings.Contains(l.body, "data-close") {
		t.Fatalf("CONTROL: the owner's list lacks the offer or Close:\n%s", l.body)
	}
	tok := e.shareSession(t, "@1", 41, ShareRead, e.clock.Now().Add(time.Hour))
	l := e.do(t, http.MethodGet, webHost(), listPath, bearer(tok), "")
	if l.status != http.StatusOK || !strings.Contains(l.body, `data-preview="`+id+`"`) || strings.Contains(l.body, `data-port="9000"`) || strings.Contains(l.body, "data-close") {
		t.Errorf("the read share's list: HTTP %d; want the open preview, no offer, no Close\n%s", l.status, l.body)
	}
	if _, _, a := e.openURL(t, tok, `{"port":9000}`); a.status != http.StatusForbidden || strings.TrimSpace(a.body) != codeReadOnly {
		t.Errorf("a read share's Open on an offer: HTTP %d %q; want 403 %s", a.status, a.body, codeReadOnly)
	}
	if a := e.do(t, http.MethodPost, webHost(), closePath, bearer(tok), `{"preview":"`+id+`"}`); a.status != http.StatusForbidden || strings.TrimSpace(a.body) != codeReadOnly {
		t.Errorf("a read share's Close: HTTP %d %q; want 403 %s", a.status, a.body, codeReadOnly)
	}
	u, _, a := e.openURL(t, tok, `{"preview":"`+id+`"}`)
	if u == "" {
		t.Fatalf("a read share's Open on the open preview: HTTP %d %s", a.status, a.body)
	}
	got := e.useEntry(t, id, entryCodeOf(t, u, id), "document")
	if v := cookieNamed(got, OwnerCookie); v != "" {
		t.Fatalf("🔴 a share's entry set an OWNER cookie")
	}
	share := cookieNamed(got, ShareCookie)
	if share == "" {
		t.Fatalf("a share's entry set no share cookie (HTTP %d)", got.status)
	}
	if _, ok := e.g.sign.checkOwnerCookie(share, id, 1, e.clock.Now()); ok {
		t.Errorf("🔴 a share cookie passes as an owner cookie")
	}
	if r := e.do(t, http.MethodGet, pHost(id), "/", withShareCookie(id, share), ""); r.status != http.StatusOK || r.body != appBody+"/" {
		t.Errorf("the share cookie on its preview: HTTP %d %q; want the app", r.status, r.body)
	}
}

// TestAShareReachesOnlyItsWindow: a share on @2 does not list @1's preview,
// cannot open it (404), and a share cookie for @1's preview minted through a
// share on @2 is refused (403) — the window is checked against the share,
// not only the cookie.
func TestAShareReachesOnlyItsWindow(t *testing.T) {
	e := newGW(t, gwOpts{})
	_, _, id, _ := e.openedPreview(t)
	tok := e.shareSession(t, "@2", 42, ShareFull, e.clock.Now().Add(time.Hour))
	if l := e.do(t, http.MethodGet, webHost(), listPath, bearer(tok), ""); strings.Contains(l.body, id) {
		t.Errorf("a share on @2 lists @1's preview:\n%s", l.body)
	}
	if _, _, a := e.openURL(t, tok, `{"preview":"`+id+`"}`); a.status != http.StatusNotFound {
		t.Errorf("a share on @2 opens @1's preview: HTTP %d; want 404", a.status)
	}
	forged, err := e.g.sign.mintShareCookie(shareClaim{Preview: id, Owner: 1, Share: 42, Expires: e.clock.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if r := e.do(t, http.MethodGet, pHost(id), "/", withShareCookie(id, forged), ""); r.status != http.StatusForbidden {
		t.Errorf("a share on @2's cookie on @1's preview: HTTP %d; want 403", r.status)
	}
}

// TestAFullShareOpensAndClosesAndTellsMuster: a full share opens a preview
// from an offer and closes it; the gateway's next share check hands muster
// both events and the in-use mark.
func TestAFullShareOpensAndClosesAndTellsMuster(t *testing.T) {
	e := newGW(t, gwOpts{})
	e.hostWithOffers(t, wire.Listener{Port: 5173, Process: "vite", Window: "@1"})
	tok := e.shareSession(t, "@1", 43, ShareFull, e.clock.Now().Add(time.Hour))
	u, id, a := e.openURL(t, tok, `{"port":5173}`)
	if u == "" {
		t.Fatalf("a full share's Open on an offer: HTTP %d %s", a.status, a.body)
	}
	share := cookieNamed(e.useEntry(t, id, entryCodeOf(t, u, id), "document"), ShareCookie)
	if r := e.do(t, http.MethodGet, pHost(id), "/", withShareCookie(id, share), ""); r.status != http.StatusOK {
		t.Fatalf("the full share's preview: HTTP %d", r.status)
	}
	if a := e.do(t, http.MethodPost, webHost(), closePath, bearer(tok), `{"preview":"`+id+`"}`); a.status != http.StatusOK {
		t.Fatalf("a full share's Close: HTTP %d %s", a.status, a.body)
	}
	e.g.CheckShares(context.Background())
	e.fm.mu.Lock()
	checks := append([]ShareCheck(nil), e.fm.shareChecks...)
	e.fm.mu.Unlock()
	if len(checks) == 0 {
		t.Fatal("no share check reached muster")
	}
	c := checks[len(checks)-1]
	var actions []string
	for _, ev := range c.Events {
		if ev.Share == 43 && ev.Preview == id {
			actions = append(actions, ev.Action)
		}
	}
	if strings.Join(actions, ",") != "open,close" || len(c.InUse) != 1 || c.InUse[0] != 43 {
		t.Errorf("the check muster got: events %v, in use %v; want open,close for share 43, and 43 in use", actions, c.InUse)
	}
}

// TestARevokedShareIsCutAtTheNextCheck: muster answering a share not live
// ends it at the gateway's next share check — its open WebSocket closes
// (1008 session_expired), its cookie is refused, its page token too — while
// the owner's own cookie still admits. And a share past its expiry is
// refused even with no check (the cookie and the page never outlive it).
func TestARevokedShareIsCutAtTheNextCheck(t *testing.T) {
	e := newGW(t, gwOpts{})
	app := wsEchoApp(t, nil)
	e.serve(4190, app.port)
	fh := e.hostFor(t, 1, "alpha", wire.Listener{Port: 4190, Process: "vite", Window: "@1"})
	_ = fh
	ownerOwn, _, _ := func() (string, string, string) { id, c, tk := e.admitIn(t, 1, "alpha", "@1", 4190); return c, id, tk }()
	tok := e.shareSession(t, "@1", 44, ShareRead, e.clock.Now().Add(time.Hour))
	var id string
	e.g.mu.Lock()
	for pid, p := range e.g.previews {
		if p.Window == "@1" && p.Port == 4190 {
			id = pid
		}
	}
	e.g.mu.Unlock()
	u, _, a := e.openURL(t, tok, `{"preview":"`+id+`"}`)
	if u == "" {
		t.Fatalf("open: HTTP %d %s", a.status, a.body)
	}
	share := cookieNamed(e.useEntry(t, id, entryCodeOf(t, u, id), "document"), ShareCookie)
	c, _, err := e.wsDial(t, id, "/", withShareCookie(id, share), nil)
	if err != nil {
		t.Fatalf("the share's WebSocket: %v", err)
	}
	defer c.CloseNow()
	wsEcho(t, c, "open")
	e.g.CheckShares(context.Background())
	wsEcho(t, c, "still open after a live check")

	e.fm.killShare(44)
	e.g.CheckShares(context.Background())
	if code, reason := wsClosedWith(t, c); code != websocket.StatusPolicyViolation || reason != codeSessionExpired {
		t.Errorf("after the check: closed %d %q; want 1008 %s", code, reason, codeSessionExpired)
	}
	if r := e.do(t, http.MethodGet, pHost(id), "/", withShareCookie(id, share), ""); r.status != http.StatusForbidden {
		t.Errorf("the dead share's cookie: HTTP %d; want 403", r.status)
	}
	if l := e.do(t, http.MethodGet, webHost(), listPath, bearer(tok), ""); l.status != http.StatusUnauthorized {
		t.Errorf("the dead share's page: HTTP %d; want 401", l.status)
	}
	if oc, _, err := e.wsDial(t, id, "/", own(id, ownerOwn), nil); err != nil {
		t.Errorf("CONTROL: the owner's own cookie after the share ended: %v; want admitted", err)
	} else {
		oc.CloseNow()
	}

	// Expiry needs no check: a share 1.5 s from its end admits at +0.5 s and
	// is refused at +3 s.
	tok2 := e.shareSession(t, "@1", 45, ShareRead, e.clock.Now().Add(1500*time.Millisecond))
	u, _, _ = e.openURL(t, tok2, `{"preview":"`+id+`"}`)
	share2 := cookieNamed(e.useEntry(t, id, entryCodeOf(t, u, id), "document"), ShareCookie)
	e.clock.Advance(500 * time.Millisecond)
	if sc, _, err := e.wsDial(t, id, "/", withShareCookie(id, share2), nil); err != nil {
		t.Errorf("the share at +0.5 s: %v; want admitted", err)
	} else {
		sc.CloseNow()
	}
	e.clock.Advance(2500 * time.Millisecond)
	if r := e.do(t, http.MethodGet, pHost(id), "/", withShareCookie(id, share2), ""); r.status != http.StatusForbidden {
		t.Errorf("the share at +3 s, past its expiry: HTTP %d; want 403", r.status)
	}
}
