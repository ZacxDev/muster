package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
)

// The browser listener (MUSTER_BROWSER_PORT) is the port a public deployment
// exposes. It serves browser sessions, personal (mst_) and device (mdv_)
// tokens, share links and the unauthenticated sign-in set, and nothing else;
// the main port serves everything (browser_listener.go).
//
// 🔴 THE EXPECTATIONS BELOW ARE WRITTEN OUT HERE, NOT READ FROM
// browser_listener.go. The walk is over the routes the router registers
// (recordRoutes) and the doors this package's own principal tests drive
// (routeVias, publicRoutes); what the browser listener should serve is this
// file's literal claim, so a table edit that opens a machine door or closes a
// browser route turns the walk red with that route's name.

// wantBrowserDoors is every door the browser listener should admit.
var wantBrowserDoors = map[authz.Via]bool{
	authz.ViaSession:  true,
	authz.ViaToken:    true,
	authz.ViaDevice:   true,
	authz.ViaPageLink: true,
	// A mirrored session's share link: a holder opens it in a browser.
	authz.ViaSessionLink: true,
	// A preview's chat token: the chat frame runs in the viewer's browser.
	authz.ViaPreviewChat: true,
}

// machineCredentials is every credential kind that is NOT a browser's: each one
// is presented to every route on the browser listener.
var machineCredentials = []authz.Via{
	authz.ViaHook, authz.ViaService, authz.ViaAgent, authz.ViaRunner,
	authz.ViaPlugin, authz.ViaServerPlugin, authz.ViaMirrorHost,
}

// wantBrowserOpen is every route without a door the browser listener should
// serve. Every other route in publicRoutes is refused there.
var wantBrowserOpen = map[string]bool{
	"GET /login": true, "POST /login": true, "POST /logout": true,
	"GET /auth/claim": true, "POST /auth/claim": true,
	"GET /invite": true, "POST /invite": true,
	"POST /shared/join": true,
	"GET /auth/reset":   true, "POST /auth/reset": true,
	"POST /auth/passkey/options": true, "POST /auth/passkey/verify": true,
	"POST /auth/clear-caches": true,
	"POST /login/app":         true, "GET /login/app/status": true, "POST /login/app/redeem": true,
	"GET /auth/qr": true, "POST /auth/qr": true,
	"GET /auth/oidc/start": true, "GET /auth/oidc/callback": true,
	"GET /static/": true, "GET /sw.js": true, "GET /manifest.webmanifest": true,
	"GET /favicon.ico": true, "GET /apple-touch-icon.png": true, "GET /apple-touch-icon-precomposed.png": true,
	"GET /api/instance":   true,
	"GET /brand/logo.png": true, "GET /brand/icon-192.png": true, "GET /brand/icon-512.png": true,
	"GET /ui-kit/v1/kit.css": true, "GET /ui-kit/v1/theme.css": true, "GET /ui-kit/v1/icons.svg": true, "GET /ui-kit/v1/kit.js": true,
	"GET /ui-kit/v1/pdf.mjs": true, "GET /ui-kit/v1/pdf.worker.mjs": true, "GET /embed/preview-chat": true,
	"GET /.well-known/assetlinks.json": true, "GET /api/device/web": true, "POST /api/device/pair": true,
	"GET /f/{id}": true,
	// A page's media stream (page_asset_stream.go): a share link's video, as
	// its shell is.
	"GET /page-media/{cap}": true,
	"GET /health":           true,
}

// isBrowserRefusal reports whether rec is one of the browser listener's 403s.
func isBrowserRefusal(rec *httptest.ResponseRecorder) bool {
	e := errorOf(rec)
	return rec.Code == http.StatusForbidden && e == BrowserListenerRefusal
}

// doorsOf is, for every route, the doors routeVias says admit it.
func doorsOf() map[string][]authz.Via {
	out := map[string][]authz.Via{}
	for via, patterns := range routeVias {
		for _, p := range patterns {
			out[p] = append(out[p], via)
		}
	}
	return out
}

// browserWalk is one listener-by-listener walk of every registered route.
type browserWalk struct {
	t       *testing.T
	s       *Server
	main    http.Handler
	browser http.Handler
	seen    *[]authz.Principal
	nobody  *int

	// machine is every machine-only route (machineOnlyRoutes): refused in front
	// of the mux with the one refusal, whatever door it has.
	machine map[string][]authz.Via

	admitted, refused, openServed, openRefused int
}

func newBrowserWalk(t *testing.T, cfg AuthConfig) *browserWalk {
	t.Helper()
	s, h, seen := newPrincipalTestServerWith(t, cfg)
	// Every drive of a /w/ route here ends as a link-door MISS after the door
	// admitted it (this server has no mirror, so the window check refuses),
	// and the walk drives each of those routes many times from one address:
	// past sessionLinkMissLimit the later ones would be the throttle's 429,
	// never reaching the door this walk is about. (The throttle has its own
	// test, TestLinkGuessingIsThrottledBeforeTheLookup.)
	defer func(n int) { t.Cleanup(func() { sessionLinkMissLimit = n }) }(sessionLinkMissLimit)
	sessionLinkMissLimit = 1 << 20
	nobody := new(int)
	s.serverNobodyProbe = func(*http.Request) { *nobody++; panic(errProbeAbort) }
	return &browserWalk{t: t, s: s, main: h, browser: BrowserListener(h), seen: seen, nobody: nobody}
}

func (bw *browserWalk) do(h http.Handler, method, path string, via authz.Via, cred bool) (*httptest.ResponseRecorder, bool) {
	*bw.seen, *bw.nobody = nil, 0
	req := httptest.NewRequest(method, path, strings.NewReader(""))
	if cred {
		credential(bw.s, req, via)
	}
	rec, aborted := serveRec(bw.t, h, req)
	return rec, aborted
}

// doorWanted is whether the browser listener should admit via.
func (bw *browserWalk) doorWanted(via authz.Via) bool {
	return wantBrowserDoors[via]
}

// refusalFor is the 403 body the browser listener should answer via's door on
// pattern: a machine-only route's one refusal, else the shared secrets' own
// (refused before their compare) or admit's.
func (bw *browserWalk) refusalFor(pattern string, via authz.Via) string {
	if _, machine := bw.machine[pattern]; machine {
		return BrowserListenerRefusal
	}
	switch via {
	case authz.ViaHook, authz.ViaService:
		return SharedTokenOffMachineListenerRefusal
	}
	return BrowserListenerRefusal
}

// walkDoorRoute drives one route that a door guards.
func (bw *browserWalk) walkDoorRoute(t *testing.T, pattern string, doors []authz.Via, sessions bool) {
	method, path := concretePath(pattern)
	for _, via := range doors {
		if via == authz.ViaSession && !sessions {
			continue
		}
		want := authz.Principal{UserID: authz.OperatorUserID, Role: doorRole(via), Via: via}
		// The main port: the door still opens the route.
		if rec, aborted := bw.do(bw.main, method, path, via, true); !aborted || len(*bw.seen) != 1 || (*bw.seen)[0] != want {
			t.Errorf("main port, %s door, %s: status %d %q saw %v; want the handler reached as %v",
				via, pattern, rec.Code, rec.Body.String(), *bw.seen, want)
		}
		rec, aborted := bw.do(bw.browser, method, path, via, true)
		if bw.doorWanted(via) {
			if !aborted || len(*bw.seen) != 1 || (*bw.seen)[0] != want {
				t.Errorf("browser port, %s door, %s: status %d %q saw %v; want the handler reached as %v",
					via, pattern, rec.Code, rec.Body.String(), *bw.seen, want)
			}
			bw.admitted++
			continue
		}
		if aborted || len(*bw.seen) != 0 || rec.Code != http.StatusForbidden || errorOf(rec) != bw.refusalFor(pattern, via) {
			t.Errorf("browser port, %s door, %s: status %d %q saw %v; want 403 %q and no handler",
				via, pattern, rec.Code, rec.Body.String(), *bw.seen, bw.refusalFor(pattern, via))
		}
		bw.refused++
	}
	// Every machine credential, whether or not this route's door takes it:
	// none may reach a handler on the browser listener.
	for _, via := range machineCredentials {
		if bw.doorWanted(via) {
			continue
		}
		rec, aborted := bw.do(bw.browser, method, path, via, true)
		if aborted || len(*bw.seen) != 0 {
			t.Errorf("browser port, %s credential, %s: reached the handler as %v (status %d)", via, pattern, *bw.seen, rec.Code)
		}
	}
}

// walkServerNobodyRoute drives a route a server app's token opens as nobody.
func (bw *browserWalk) walkServerNobodyRoute(t *testing.T, pattern string) {
	method, path := concretePath(pattern)
	// The app's token alone: a nobody route refuses an act-for header.
	do := func(h http.Handler) (*httptest.ResponseRecorder, bool) {
		*bw.seen, *bw.nobody = nil, 0
		req := httptest.NewRequest(method, path, strings.NewReader(""))
		req.Header.Set("Authorization", "Bearer "+pServerPluginToken)
		return serveRec(bw.t, h, req)
	}
	if _, aborted := do(bw.main); !aborted || *bw.nobody != 1 {
		t.Errorf("main port, %s: the server app's token did not reach the handler", pattern)
	}
	rec, aborted := do(bw.browser)
	if aborted || *bw.nobody != 0 || rec.Code != http.StatusForbidden || errorOf(rec) != BrowserListenerRefusal {
		t.Errorf("browser port, %s: status %d %q; want 403 %q and no handler", pattern, rec.Code, rec.Body.String(), BrowserListenerRefusal)
	}
	bw.refused++
}

// walkDoorlessRoute drives one route that attaches no principal, bare and with
// every credential kind.
func (bw *browserWalk) walkDoorlessRoute(t *testing.T, pattern string) {
	method, path := concretePath(pattern)
	served := wantBrowserOpen[pattern]
	kinds := append([]authz.Via{""}, machineCredentials...)
	for _, via := range kinds {
		if rec, _ := bw.do(bw.main, method, path, via, via != ""); isBrowserRefusal(rec) {
			t.Errorf("main port, %s (credential %q): answered the browser listener's refusal %q", pattern, via, rec.Body.String())
		}
		rec, _ := bw.do(bw.browser, method, path, via, via != "")
		switch {
		case served && isBrowserRefusal(rec):
			t.Errorf("browser port, %s (credential %q): refused %q; it is a browser route", pattern, via, rec.Body.String())
		case !served:
			want := BrowserListenerRefusal
			if rec.Code != http.StatusForbidden || errorOf(rec) != want {
				t.Errorf("browser port, %s (credential %q): status %d %q; want 403 %q", pattern, via, rec.Code, rec.Body.String(), want)
			}
		}
	}
	if served {
		bw.openServed++
	} else {
		bw.openRefused++
	}
}

// run walks every route the router registers.
func (bw *browserWalk) run(t *testing.T, sessions bool) {
	doors := doorsOf()
	public := map[string]bool{}
	for _, p := range publicRoutes {
		public[p] = true
	}
	nobody := map[string]bool{}
	for _, p := range serverNobodyRoutes {
		nobody[p] = true
	}
	bw.machine = machineOnlyRoutes(t)
	routes := recordRoutes(t)
	for _, pattern := range routes {
		t.Run(pattern, func(t *testing.T) {
			switch {
			case public[pattern]:
				bw.walkDoorlessRoute(t, pattern)
			case nobody[pattern]:
				bw.walkServerNobodyRoute(t, pattern)
			case len(doors[pattern]) > 0:
				bw.walkDoorRoute(t, pattern, doors[pattern], sessions)
			default:
				t.Errorf("%s is registered but in neither publicRoutes nor routeVias", pattern)
			}
		})
	}
	// Positive controls on the walk itself: it saw the whole router, and every
	// outcome it asserts happened at least once.
	if len(routes) < 400 {
		t.Fatalf("instrument check: the router registered only %d routes", len(routes))
	}
	if bw.admitted == 0 || bw.refused == 0 || bw.openServed == 0 || bw.openRefused == 0 {
		t.Fatalf("instrument check: admitted %d, refused %d, open served %d, open refused %d: an outcome was never observed",
			bw.admitted, bw.refused, bw.openServed, bw.openRefused)
	}
	t.Logf("%d routes: %d door admissions and %d door refusals on the browser port; %d doorless routes served, %d refused",
		len(routes), bw.admitted, bw.refused, bw.openServed, bw.openRefused)
}

// TestTheBrowserListenerServesOnlyItsAllowlist walks every registered route on
// both listeners, in password mode (where a session cookie can be minted
// here, so the session door is driven too).
func TestTheBrowserListenerServesOnlyItsAllowlist(t *testing.T) {
	bw := newBrowserWalk(t, AuthConfig{HookToken: pHookToken, ServiceToken: pServiceToken, UIPassword: pPassword})
	bw.run(t, true)
}

// TestTheBrowserListenerServesOnlyItsAllowlistInGoTrueMode is the same walk in
// the mode a public deployment runs (sessions are GoTrue's there and are driven
// by the gotrue session tests; every other door is driven here).
func TestTheBrowserListenerServesOnlyItsAllowlistInGoTrueMode(t *testing.T) {
	bw := newBrowserWalk(t, AuthConfig{Mode: AuthModeGoTrue, HookToken: pHookToken, ServiceToken: pServiceToken})
	bw.run(t, false)
}

// TestTheDoorlessLedgerIsEveryRouteWithoutADoor pins browserListenerDoorlessRoutes
// to publicRoutes — the routes this package's principal tests prove attach no
// principal — both ways. A doorless route missing from the ledger would be
// served on the browser listener without a decision; a stale row would keep
// vouching for a route that is gone.
func TestTheDoorlessLedgerIsEveryRouteWithoutADoor(t *testing.T) {
	public := map[string]bool{}
	for _, p := range publicRoutes {
		public[p] = true
	}
	var missing, stale []string
	for p := range public {
		if _, ok := browserListenerDoorlessRoutes[p]; !ok {
			missing = append(missing, p)
		}
	}
	for p := range browserListenerDoorlessRoutes {
		if !public[p] {
			stale = append(stale, p)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("routes without a door that browserListenerDoorlessRoutes does not decide (add each with its grant):\n  %s",
			strings.Join(missing, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("browserListenerDoorlessRoutes rows that are not a route without a door:\n  %s", strings.Join(stale, "\n  "))
	}
	if len(public) < 40 {
		t.Fatalf("instrument check: only %d public routes", len(public))
	}
}

// TestTheServedHandlerAppliesTheBrowserListenerRule drives Handler — the one
// internal/cmd/server serves, middleware included — rather than routedMux, so the
// seam between the two is pinned: a doorless machine route and a machine door
// are refused on the browser listener and served on the main one, and a
// browser route is served on both.
func TestTheServedHandlerAppliesTheBrowserListenerRule(t *testing.T) {
	s := New(nil, AuthConfig{Mode: AuthModeGoTrue, HookToken: pHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Agents: principalAgents{}, Connectors: principalConnectors{}})
	main := s.Handler()
	browser := BrowserListener(main)
	for _, c := range []struct {
		method, path, token string
		browserRefused      bool
	}{
		{http.MethodGet, "/readyz", "", true},
		{http.MethodPost, "/mcp", pAgentToken, true},
		{http.MethodGet, "/agent/task", pAgentToken, true},
		{http.MethodGet, "/mirror/connect", "", true},
		{http.MethodGet, "/health", "", false},
		{http.MethodGet, "/manifest.webmanifest", "", false},
	} {
		for _, l := range []struct {
			name string
			h    http.Handler
		}{{"main", main}, {"browser", browser}} {
			req := httptest.NewRequest(c.method, c.path, strings.NewReader("{}"))
			if c.token != "" {
				req.Header.Set("X-Muster-Token", c.token)
			}
			rec, _ := serveRec(t, l.h, req)
			want := c.browserRefused && l.name == "browser"
			if got := isBrowserRefusal(rec); got != want {
				t.Errorf("%s listener, %s %s: browser refusal = %v (status %d %q); want %v",
					l.name, c.method, c.path, got, rec.Code, rec.Body.String(), want)
			}
		}
	}
}

// TestABrowserListenerRefusalCarriesItsMarker: the refusal's body sets
// BrowserListenerRefusedField to true, the field muster-mirror and `muster
// doctor` branch on.
func TestABrowserListenerRefusalCarriesItsMarker(t *testing.T) {
	s := New(nil, AuthConfig{Mode: AuthModeGoTrue, HookToken: pHookToken}, log.New(io.Discard, "", 0))
	rec, _ := serveRec(t, BrowserListener(s.Handler()), httptest.NewRequest(http.MethodGet, "/readyz", nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusForbidden ||
		body[BrowserListenerRefusedField] != true || body["error"] != BrowserListenerRefusal {
		t.Fatalf("status %d body %q; want 403 with %q true and the refusal sentence", rec.Code, rec.Body.String(), BrowserListenerRefusedField)
	}
}

// TestTheBrowserListenerRefusalLogIsOnceAMinutePerRoute: 100 refused requests
// on each of two credential-free routes write one line per route; a minute
// later the next refusal writes one more, naming how many were skipped.
func TestTheBrowserListenerRefusalLogIsOnceAMinutePerRoute(t *testing.T) {
	logs := &bytes.Buffer{}
	s := New(nil, AuthConfig{Mode: AuthModeGoTrue, HookToken: pHookToken}, log.New(logs, "", 0))
	clock := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	h := BrowserListener(s.Handler())
	routes := []string{"/readyz", "/llm/anything"}
	hit := func(path string) {
		rec, _ := serveRec(t, h, httptest.NewRequest(http.MethodGet, path, nil))
		if !isBrowserRefusal(rec) {
			t.Fatalf("%s: status %d %q; want the browser refusal", path, rec.Code, rec.Body.String())
		}
	}
	lines := func(route string) int {
		n := 0
		for _, l := range strings.Split(logs.String(), "\n") {
			if strings.HasPrefix(l, BrowserListenerRefusalLogPrefix) && strings.Contains(l, "the "+route) {
				n++
			}
		}
		return n
	}
	for i := 0; i < 100; i++ {
		for _, p := range routes {
			hit(p)
		}
		clock = clock.Add(100 * time.Millisecond) // 10s in all: inside one minute
	}
	for _, route := range []string{"route GET /readyz", "machine prefix /llm"} {
		if n := lines(route); n != 1 {
			t.Fatalf("100 refusals of %s in 10s wrote %d log lines; want 1\n%s", route, n, logs.String())
		}
	}
	clock = clock.Add(time.Minute)
	hit("/readyz")
	if n := lines("route GET /readyz"); n != 2 || !strings.Contains(logs.String(), "(99 more like it in the last minute not logged)") {
		t.Fatalf("a refusal a minute later: %d lines; want 2, the second naming 99 skipped\n%s", n, logs.String())
	}
	if n := lines("machine prefix /llm"); n != 1 {
		t.Fatalf("another route's refusal moved /llm/'s count to %d", n)
	}
}
