package api

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/flows"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/plugins"
)

// THE BROWSER LISTENER IS NOT A LIVE-TOKEN ORACLE.
//
// The browser listener is the port a public deployment exposes, so a caller
// there must not be able to tell a live machine credential from a guessed one.
// A machine-only route used to look the credential up before the browser
// listener refused it: a live token met admit's 403, a dead one its wrapper's
// 401, and a leaked or guessed token's liveness was readable from the internet.
// Machine-only routes are now refused in front of the mux, before any
// credential is read (browser_listener.go, browserListenerGate), so valid,
// invalid, absent and malformed credentials get one answer.
//
// 🔴 THE ROUTE SET IS DERIVED FROM THE PRINCIPAL LEDGERS, NOT FROM
// browser_listener.go: every registered route whose doors (routeVias) include
// no browser door, every server-app nobody route, and every doorless route the
// browser listener should refuse (publicRoutes minus wantBrowserOpen). A new
// machine route is walked here the day it is classified.

// oracleCred is one way a request can present a credential.
type oracleCred struct {
	name string
	// door is the door this credential opens when it is the valid one; ""
	// for absent, malformed and wrong ones.
	door authz.Via
	set  func(*http.Request)
}

// oracleCreds is every credential kind, each live and dead, plus none and
// malformed ones. The dead tokens keep their kind's shape, so each reaches its
// store's lookup on a route that looks it up.
func oracleCreds() []oracleCred {
	hdr := func(k, v string) func(*http.Request) { return func(r *http.Request) { r.Header.Set(k, v) } }
	bearer := func(v string) func(*http.Request) { return hdr("Authorization", "Bearer "+v) }
	both := func(a, b func(*http.Request)) func(*http.Request) {
		return func(r *http.Request) { a(r); b(r) }
	}
	dead := func(live string) string { return live[:len(live)-4] + "ZZZZ" }
	return []oracleCred{
		{"absent", "", func(*http.Request) {}},
		{"malformed bearer", "", bearer("not a token")},
		{"malformed X-Muster-Token", "", hdr("X-Muster-Token", "x")},
		{"basic auth", "", hdr("Authorization", "Basic dXNlcjpwYXNz")},
		{"live hook secret", authz.ViaHook, hdr("X-Muster-Token", pHookToken)},
		{"dead hook secret", "", hdr("X-Muster-Token", dead(pHookToken))},
		{"live service secret", authz.ViaService, both(bearer(pServiceToken), hdr(ActorHeader, "oracle-test"))},
		{"dead service secret", "", both(bearer(dead(pServiceToken)), hdr(ActorHeader, "oracle-test"))},
		// An agent's own token opens the agent, connector and relay doors.
		{"live agent token", authz.ViaAgent, hdr("X-Muster-Token", pAgentToken)},
		{"dead agent token", "", hdr("X-Muster-Token", dead(pAgentToken))},
		{"live agent token as bearer", authz.ViaAgent, bearer(pAgentToken)},
		{"dead agent token as bearer", "", bearer(dead(pAgentToken))},
		{"live runner token", authz.ViaRunner, bearer(pRunnerToken)},
		{"dead runner token", "", bearer(dead(pRunnerToken))},
		{"live plugin token", authz.ViaPlugin, bearer(pPluginToken)},
		{"dead plugin token", "", bearer(dead(pPluginToken))},
		{"live server app token", authz.ViaServerPlugin, both(bearer(pServerPluginToken), hdr(MusterActForHeader, pServerSubject))},
		{"dead server app token", "", both(bearer(dead(pServerPluginToken)), hdr(MusterActForHeader, pServerSubject))},
		{"live server app token alone", authz.ViaServerPlugin, bearer(pServerPluginToken)},
		{"live mirror host token", authz.ViaMirrorHost, bearer(pMirrorToken)},
		{"dead mirror host token", "", bearer(dead(pMirrorToken))},
		// The browser's own credentials, on a route none of them opens.
		{"live personal token", authz.ViaToken, bearer(pAPIToken)},
		{"dead personal token", "", bearer(dead(pAPIToken))},
		{"live device token", authz.ViaDevice, bearer(pDeviceToken)},
		{"dead device token", "", bearer(dead(pDeviceToken))},
	}
}

// lookupCount counts every credential lookup the fakes below answer.
type lookupCount struct{ n int }

type oracleAgents struct {
	principalAgents
	c *lookupCount
}

func (a oracleAgents) GetByHooksToken(ctx context.Context, tok string) (agents.Agent, error) {
	a.c.n++
	return a.principalAgents.GetByHooksToken(ctx, tok)
}

type oracleFlows struct {
	principalFlows
	c *lookupCount
}

func (f oracleFlows) AuthenticateRunner(ctx context.Context, tok string) (flows.RunnerToken, error) {
	f.c.n++
	return f.principalFlows.AuthenticateRunner(ctx, tok)
}

type oraclePlugins struct {
	principalPlugins
	c *lookupCount
}

func (p oraclePlugins) Authenticate(ctx context.Context, tok string) (plugins.Plugin, error) {
	p.c.n++
	return p.principalPlugins.Authenticate(ctx, tok)
}

type oracleMirrorTokens struct {
	principalMirrorTokens
	c *lookupCount
}

func (m oracleMirrorTokens) Authenticate(ctx context.Context, tok string) (mirror.Token, error) {
	m.c.n++
	return m.principalMirrorTokens.Authenticate(ctx, tok)
}

type oracleAPITokens struct {
	principalAPITokens
	c *lookupCount
}

func (a oracleAPITokens) Authenticate(ctx context.Context, tok string) (apitokens.Token, error) {
	a.c.n++
	return a.principalAPITokens.Authenticate(ctx, tok)
}

type oracleDevices struct {
	principalDevices
	c *lookupCount
}

func (d oracleDevices) Authenticate(ctx context.Context, tok string) (devices.Device, error) {
	d.c.n++
	return d.principalDevices.Authenticate(ctx, tok)
}

type oraclePages struct {
	principalPages
	c *lookupCount
}

func (p oraclePages) LinkByToken(ctx context.Context, tok string) (pages.Link, error) {
	p.c.n++
	return p.principalPages.LinkByToken(ctx, tok)
}

// machineOnlyRoutes is every registered route the browser listener serves to
// nobody, from the ledgers (see the file header), with the doors that open it.
//
// A route a narrower-scoped personal token reaches (tokenScopeRoutes) is a
// browser route whatever routeVias says: routeVias's personal token is a full
// one, which POST /api/agents refuses, but an agent-create token opens it.
func machineOnlyRoutes(t *testing.T) map[string][]authz.Via {
	t.Helper()
	scoped := map[string]bool{}
	for _, routes := range tokenScopeRoutes {
		for p := range routes {
			scoped[p] = true
		}
	}
	doors := doorsOf()
	public := map[string]bool{}
	for _, p := range publicRoutes {
		public[p] = true
	}
	nobody := map[string]bool{}
	for _, p := range serverNobodyRoutes {
		nobody[p] = true
	}
	out := map[string][]authz.Via{}
	for _, p := range recordRoutes(t) {
		switch {
		case public[p]:
			if !wantBrowserOpen[p] {
				out[p] = nil
			}
		case nobody[p]:
			out[p] = []authz.Via{authz.ViaServerPlugin}
		case scoped[p]:
		default:
			browser := false
			for _, v := range doors[p] {
				browser = browser || wantBrowserDoors[v]
			}
			if !browser {
				out[p] = doors[p]
			}
		}
	}
	return out
}

// answer is a response with Date removed: what a caller can compare.
func answer(rec *httptest.ResponseRecorder) string {
	h := rec.Header().Clone()
	h.Del("Date")
	var keys []string
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(http.StatusText(rec.Code))
	for _, k := range keys {
		b.WriteString("\n" + k + ": " + strings.Join(h[k], ", "))
	}
	b.WriteString("\n\n" + rec.Body.String())
	return b.String()
}

func newOracleServer(t *testing.T, cfg AuthConfig) (*Server, http.Handler, *lookupCount, *int) {
	t.Helper()
	c := &lookupCount{}
	s := New(nil, cfg, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Agents: oracleAgents{c: c}, Connectors: principalConnectors{}, APITokens: oracleAPITokens{c: c},
		Flows: oracleFlows{c: c}, Plugins: oraclePlugins{c: c}, MirrorTokens: oracleMirrorTokens{c: c}, Devices: oracleDevices{c: c},
		Pages:         oraclePages{c: c},
		PluginOrigins: []plugins.OriginPattern{{Wildcard: true, Host: "plugin.example.test"}}})
	reached := new(int)
	s.principalProbe = func(*http.Request) { *reached++; panic(errProbeAbort) }
	s.serverNobodyProbe = func(*http.Request) { *reached++; panic(errProbeAbort) }
	// Handler, middleware included: the headers a caller sees are compared.
	return s, s.Handler(), c, reached
}

func runOracleWalk(t *testing.T, cfg AuthConfig) {
	_, main, lookups, reached := newOracleServer(t, cfg)
	browser := BrowserListener(main)
	routes := machineOnlyRoutes(t)
	creds := oracleCreds()
	do := func(h http.Handler, pattern string, c oracleCred) *httptest.ResponseRecorder {
		method, path := concretePath(pattern)
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		c.set(req)
		rec, _ := serveRec(t, h, req)
		return rec
	}
	var names []string
	for p := range routes {
		names = append(names, p)
	}
	sort.Strings(names)
	liveOnMain, mainLookups, browserLookups := 0, 0, 0
	for _, pattern := range names {
		t.Run(pattern, func(t *testing.T) {
			// Positive control: on the main port each live credential this
			// route's door takes reaches the handler through its store's lookup,
			// so "live" below is a credential that works, and the lookup counter
			// can see a lookup.
			for _, c := range creds {
				if c.door == "" {
					continue
				}
				opens := false
				for _, v := range routes[pattern] {
					opens = opens || v == c.door || (c.door == authz.ViaAgent && (v == authz.ViaConnect || v == authz.ViaRelay))
				}
				if !opens {
					continue
				}
				*reached = 0
				n := lookups.n
				do(main, pattern, c)
				mainLookups += lookups.n - n
				if *reached > 0 {
					liveOnMain++
				}
			}
			// The browser listener: one answer, whatever was presented, and no lookup.
			before := lookups.n
			want := answer(do(browser, pattern, creds[0]))
			if !strings.HasPrefix(want, http.StatusText(http.StatusForbidden)) || !strings.Contains(want, `"`+BrowserListenerRefusedField+`":true`) {
				t.Errorf("browser port, %s, no credential: %q; want the browser listener's refusal", pattern, want)
			}
			for _, c := range creds[1:] {
				*reached = 0
				got := answer(do(browser, pattern, c))
				if got != want {
					t.Errorf("browser port, %s: %s answered\n%s\nbut no credential answered\n%s", pattern, c.name, got, want)
				}
				if *reached != 0 {
					t.Errorf("browser port, %s: %s reached the handler", pattern, c.name)
				}
			}
			if n := lookups.n - before; n != 0 {
				browserLookups += n
				t.Errorf("browser port, %s: %d credential lookups before the refusal; want none", pattern, n)
			}
		})
	}
	// Instrument checks: the walk saw the machine routes, and the live
	// credentials it compares are live (they open their doors on the main port).
	if len(routes) < 50 {
		t.Fatalf("instrument check: only %d machine-only routes", len(routes))
	}
	if liveOnMain < 40 || mainLookups < 40 {
		t.Fatalf("instrument check: live credentials reached a handler on the main port %d times through %d lookups; want 40 or more of each",
			liveOnMain, mainLookups)
	}
	t.Logf("%d machine-only routes x %d credentials: %d live admissions through %d lookups on the main port; %d lookups on the browser port",
		len(routes), len(creds), liveOnMain, mainLookups, browserLookups)
}

// TestTheBrowserListenerIsNotALiveTokenOracle walks every machine-only route
// with every credential kind, live and dead, in both auth modes.
func TestTheBrowserListenerIsNotALiveTokenOracle(t *testing.T) {
	runOracleWalk(t, AuthConfig{HookToken: pHookToken, ServiceToken: pServiceToken, UIPassword: pPassword})
}

func TestTheBrowserListenerIsNotALiveTokenOracleInGoTrueMode(t *testing.T) {
	runOracleWalk(t, AuthConfig{Mode: AuthModeGoTrue, HookToken: pHookToken, ServiceToken: pServiceToken})
}

// TestAMachinePrefixIsRefusedOffItsRoutes: a path under a machine prefix that
// matches no route (an unregistered path, a wrong method, a path mux would
// clean and redirect) gets the same refusal as a route there, so a caller
// cannot map the machine surface from the public port either. Controls: the
// same paths on the main port are not the browser refusal, and a browser route
// that shares a prefix's first letters (/agents, /mirror/view) is not refused.
func TestAMachinePrefixIsRefusedOffItsRoutes(t *testing.T) {
	_, main, _, _ := newOracleServer(t, AuthConfig{Mode: AuthModeGoTrue, HookToken: pHookToken, ServiceToken: pServiceToken})
	browser := BrowserListener(main)
	for _, c := range []struct {
		method, path string
		refused      bool
	}{
		{http.MethodGet, "/agent/no-such-route", true},
		{http.MethodDelete, "/runner/flows/claim", true},
		{http.MethodGet, "/plugin/v1/self/", true},
		{http.MethodGet, "/mcp/x", true},
		{http.MethodGet, "/mirror/host/x", true},
		{http.MethodGet, "/agents", false},
		{http.MethodGet, "/mirror/view", false},
		// Paths mux would clean and redirect to a machine route: only the
		// pattern-path half of the gate sees them (the request path is not
		// under a prefix as written), and they must not get the redirect.
		{http.MethodGet, "//agent/task", true},
		{http.MethodGet, "/./agent/task", true},
		{http.MethodGet, "/x/../agent/task", true},
		{http.MethodPost, "//runner/flows/claim", true},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader("{}"))
		req.Header.Set("X-Muster-Token", pAgentToken)
		rec, _ := serveRec(t, browser, req)
		if got := isBrowserRefusal(rec); got != c.refused {
			t.Errorf("browser port, %s %s: browser refusal = %v (status %d %q); want %v", c.method, c.path, got, rec.Code, rec.Body.String(), c.refused)
		}
		rec, _ = serveRec(t, main, httptest.NewRequest(c.method, c.path, strings.NewReader("{}")))
		if isBrowserRefusal(rec) {
			t.Errorf("main port, %s %s: answered the browser listener's refusal", c.method, c.path)
		}
	}
}

// TestTheMachineRouteTableIsEveryMachineOnlyRoute pins the browser listener's
// machine-route refusal to machineOnlyRoutes BOTH WAYS, behaviourally, with no
// credential at all (so no door runs and only the gate can refuse): every
// machine-only route is refused with the browser listener's refusal, and no
// other registered route is. A machine prefix drawn too wide (all of /mirror,
// which holds a signed-in browser's /mirror/view) or a machine route a scoped
// personal token opens (POST /api/agents) turns this red by name.
func TestTheMachineRouteTableIsEveryMachineOnlyRoute(t *testing.T) {
	_, main, _, _ := newOracleServer(t, AuthConfig{Mode: AuthModeGoTrue, HookToken: pHookToken, ServiceToken: pServiceToken})
	browser := BrowserListener(main)
	machine := machineOnlyRoutes(t)
	refused, other := 0, 0
	for _, pattern := range recordRoutes(t) {
		method, path := concretePath(pattern)
		rec, _ := serveRec(t, browser, httptest.NewRequest(method, path, strings.NewReader("{}")))
		_, want := machine[pattern]
		if got := isBrowserRefusal(rec); got != want {
			t.Errorf("browser port, %s with no credential: browser refusal = %v (status %d %q); want %v",
				pattern, got, rec.Code, rec.Body.String(), want)
		}
		if want {
			refused++
		} else {
			other++
		}
	}
	if refused < 50 || other < 300 {
		t.Fatalf("instrument check: %d machine-only and %d other routes", refused, other)
	}
	t.Logf("%d machine-only routes refused, %d other routes not", refused, other)
}
