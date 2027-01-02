package api

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/flows"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/signinreq"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// The step-up gates of stepup_gate.go, end to end through the real routes and
// session wrappers: a session whose sign-in is not fresh — signed in longer
// ago than stepup.Window(), or signed in by another device's approval ("Sign in
// with the muster app") — cannot mint an access key, pair a phone, approve a
// connector request or type into an agent's terminal, and a fresh one can.

// pairCodes is a devices store that mints pairing codes and counts them.
type pairCodes struct {
	devices.Store
	mu sync.Mutex
	n  int
	// runners counts the runner tokens freshGateServer's flows store mints.
	runners int
}

func (p *pairCodes) CreatePairingCode(context.Context, time.Time) (string, time.Time, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	return "pair-code-for-the-test", time.Now().Add(devices.PairingCodeTTL), nil
}

func (p *pairCodes) List(context.Context) ([]devices.Device, error) { return nil, nil }

func (p *pairCodes) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}

// runnerTokens is a flows store that mints runner tokens and counts them.
type runnerTokens struct {
	flows.Store
	n *int
}

func (f runnerTokens) CreateRunnerToken(context.Context, string) (string, flows.RunnerToken, error) {
	*f.n++
	return "mfr_runner-token-for-the-test", flows.RunnerToken{ID: 1}, nil
}
func (runnerTokens) List(context.Context, int) ([]flows.Job, error)                 { return nil, nil }
func (runnerTokens) ListRequests(context.Context, int) ([]flows.FlowRequest, error) { return nil, nil }
func (runnerTokens) ListRunnerTokens(context.Context) ([]flows.RunnerToken, error)  { return nil, nil }

// freshGateServer is a password-mode server with a token store, a devices
// store and a flows store that count what reaches them; connectors and the
// provisioner are off (a request that gets past the gate meets
// ConnectorsUnconfigured or the provisioner's 503, which is how the test sees
// it did).
func freshGateServer(t *testing.T) (*Server, http.Handler, *[]int64, *pairCodes) {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	var minted []int64
	pc := &pairCodes{}
	s.UseExtensions(Extensions{APITokens: iatCapturingTokens{got: &minted}, Devices: pc, Users: stubUsers{},
		Flows: runnerTokens{n: &pc.runners}, MirrorTokens: &fakeHostTokens{}})
	return s, s.Handler(), &minted, pc
}

// passwordCookie is a password-mode session cookie issued at `at`.
func passwordCookie(s *Server, at time.Time) reqOpt {
	return func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: auth.SignSession(s.auth.uiSessionSecret(), at, sessionTTL)})
	}
}

// delegatedCookie is the cookie "Sign in with the muster app" sets in password
// mode, issued now.
func delegatedCookie(s *Server) reqOpt {
	return func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: auth.SignDelegatedSession(s.auth.uiSessionSecret(), time.Now(), sessionTTL)})
	}
}

// TestTheFreshGatesAreExactlyTheseRoutes pins the ledger to a LITERAL set: a
// gate dropped from freshGates (or one added without a test below) fails here.
func TestTheFreshGatesAreExactlyTheseRoutes(t *testing.T) {
	var got []string
	for _, g := range freshGates {
		got = append(got, g.route)
	}
	sort.Strings(got)
	want := []string{
		"POST /account/chief/host",
		"POST /account/devices/pair",
		"POST /account/hosts/add/approve",
		"POST /account/oidc/link",
		"POST /account/tokens",
		"POST /account/update",
		"POST /admin/invites",
		"POST /admin/users/{id}/oidc/unlink",
		"POST /admin/users/{id}/reset-link",
		"POST /agents/{id}/start",
		"POST /flows/runner-tokens",
		"POST /lander/allow",
		"POST /managed-sessions",
		"POST /managed-sessions/{id}/resume",
		"POST /session-shares/{id}/repoint",
		"POST /tasks/{id}/start-agent",
		"POST /ui/connector-requests/{id}/approve",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("freshGates routes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	defer func() {
		if recover() == nil {
			t.Fatal("requireFreshSignIn on a route outside freshGates did not panic at registration")
		}
	}()
	(&Server{}).requireFreshSignIn(func(http.ResponseWriter, *http.Request) {}, freshGate{route: "POST /not/a/listed/gate"})
}

// TestEveryFreshGateRefusesAStaleSession drives each gated route with three
// sessions: STALE (signed in a minute past the window), DELEGATED (signed in
// now by another device's approval) and FRESH (signed in now with the
// password). The first two are refused 403 with X-Muster-Step-Up and the gate's
// own sentence, and nothing reaches the store; the fresh one gets through. Each
// route is its own subtest, so a route that lost its wrapper is named.
func TestEveryFreshGateRefusesAStaleSession(t *testing.T) {
	// The admin pages need GoTrue's account store, so their two gates are
	// TestTheAdminLinksNeedAFreshSignIn's (Postgres); every other route in
	// freshGates is driven here, and a gate driven by neither fails below.
	covered := map[string]bool{adminInviteGate.route: true, adminResetLinkGate.route: true,
		// Single sign-on's two gates need GoTrue and a provider: driven stale and
		// fresh by TestLinkNeedsASessionAndAFreshSignIn and
		// TestAnAdminRemovesALinkWithAFreshSignIn (oidc_signin_test.go).
		oidcLinkGate.route: true, oidcAdminUnlinkGate.route: true,
		// Pointing an ended share link at its session's window needs a real
		// mirror and Postgres: driven stale and fresh by
		// TestARepointNeedsAFreshSignIn (session_share_repoint_pg_test.go).
		sessionShareRepointGate.route: true,
		// Keeping a session going needs a real mirror and Postgres: driven stale
		// and fresh by TestOnlyAFreshSignInTurnsItOn (managed_sessions_pg_test.go).
		managedSaveGate.route: true, managedResumeGate.route: true,
		// Start agent on a task's page needs Postgres (the task, the ledger):
		// driven stale and fresh by TestStartAgentOnATasksPage
		// (task_start_agent_pg_test.go).
		taskStartAgentGate.route: true,
		// The Lander's page needs Postgres (the queue): driven stale and fresh
		// by TestLettingAnythingThroughNeedsAFreshSignIn (lander_pg_test.go).
		landerAllowGate.route: true}
	defer func() {
		for _, g := range freshGates {
			if !covered[g.route] {
				t.Errorf("%s is in freshGates and no test drives it with a stale session", g.route)
			}
		}
	}()
	for _, c := range []struct {
		gate freshGate
		path string
		body url.Values
		// reached reports whether the request got past the gate, from what
		// the handler did (never from the gate's own answer).
		reached func(w *httptest.ResponseRecorder, minted *[]int64, pc *pairCodes) bool
	}{
		{accessKeyMintGate, accountTokensPath, url.Values{"name": {"laptop"}}, func(w *httptest.ResponseRecorder, minted *[]int64, _ *pairCodes) bool {
			return len(*minted) == 1 && w.Code == http.StatusOK && strings.Contains(w.Body.String(), `data-testid="minted-token"`)
		}},
		{devicePairGate, accountDevicesPairPath, url.Values{}, func(w *httptest.ResponseRecorder, _ *[]int64, pc *pairCodes) bool {
			return pc.count() == 1 && w.Code == http.StatusOK && strings.Contains(w.Body.String(), "pair-code-for-the-test")
		}},
		{connectorApproveGate, "/ui/connector-requests/7/approve", url.Values{}, func(w *httptest.ResponseRecorder, _ *[]int64, _ *pairCodes) bool {
			return w.Code == http.StatusServiceUnavailable && strings.Contains(w.Body.String(), ConnectorsUnconfigured)
		}},
		{runnerTokenGate, flowsPath + "/runner-tokens", url.Values{"host": {"laptop"}}, func(w *httptest.ResponseRecorder, _ *[]int64, pc *pairCodes) bool {
			return pc.runners == 1 && w.Code == http.StatusOK && strings.Contains(w.Body.String(), "mfr_runner-token-for-the-test")
		}},
		{agentStartGate, "/agents/7/start", url.Values{}, func(w *httptest.ResponseRecorder, _ *[]int64, _ *pairCodes) bool {
			return w.Code == http.StatusServiceUnavailable && strings.Contains(w.Body.String(), "no agent provisioner wired")
		}},
		// Approving a joining machine (host_join.go): past the gate, a code
		// that names no waiting machine is answered by the handler.
		{hostJoinApproveGate, accountHostsApprove, url.Values{"code": {"AAAA-AAAA-AAAA"}, "host": {"laptop"}}, func(w *httptest.ResponseRecorder, _ *[]int64, _ *pairCodes) bool {
			return w.Code == http.StatusConflict && says(w.Body.String(), HostJoinNoCode)
		}},
		// Choosing the chief's machine (chief_host.go): past the gate, a
		// server without MUSTER_CHIEF_RUNTIME=host is answered by the handler.
		{chiefHostGate, accountChiefHostPath, url.Values{"host": {"laptop"}}, func(w *httptest.ResponseRecorder, _ *[]int64, _ *pairCodes) bool {
			return w.Code == http.StatusConflict && says(w.Body.String(), hostChiefOffRefusal)
		}},
		// Starting an update (updates.go): past the gate, a server whose
		// update check found nothing newer is answered by the handler.
		{updateStartGate, ui.UpdatePagePath, url.Values{"via": {"host"}, "host": {"laptop"}}, func(w *httptest.ResponseRecorder, _ *[]int64, _ *pairCodes) bool {
			return w.Code == http.StatusConflict && says(w.Body.String(), UpdateUpToDate)
		}},
	} {
		covered[c.gate.route] = true
		t.Run(c.gate.route, func(t *testing.T) {
			for _, who := range []string{"stale", "delegated"} {
				s, h, minted, pc := freshGateServer(t)
				cookie := passwordCookie(s, time.Now().Add(-stepup.Window()-time.Minute))
				if who == "delegated" {
					cookie = delegatedCookie(s)
				}
				w := do(h, http.MethodPost, c.path, c.body, cookie)
				if w.Code != http.StatusForbidden || w.Header().Get("X-Muster-Step-Up") == "" {
					t.Fatalf("%s session: %d (X-Muster-Step-Up %q) %s; want 403 with the step-up header", who, w.Code, w.Header().Get("X-Muster-Step-Up"), w.Body)
				}
				if !says(w.Body.String(), c.gate.refusal) {
					t.Errorf("%s session: the refusal does not say %q: %s", who, c.gate.refusal, w.Body)
				}
				if c.reached(w, minted, pc) || len(*minted) != 0 || pc.count() != 0 || pc.runners != 0 {
					t.Errorf("%s session: the request reached the handler (%d keys, %d codes, %d runner tokens)", who, len(*minted), pc.count(), pc.runners)
				}
			}
			s, h, minted, pc := freshGateServer(t)
			w := do(h, http.MethodPost, c.path, c.body, passwordCookie(s, time.Now()))
			if w.Header().Get("X-Muster-Step-Up") != "" || !c.reached(w, minted, pc) {
				t.Fatalf("control: a fresh session did not get through: %d (X-Muster-Step-Up %q) %s", w.Code, w.Header().Get("X-Muster-Step-Up"), w.Body)
			}
		})
	}
}

// TestAStaleAccessKeyMintGetsThePageWithTheConfirm: the access keys page is a
// plain form, so a refused mint answers with the page itself — the refusal,
// the create form marked data-step-up-form and the confirm dialog — never a
// bare JSON body a person would land on.
func TestAStaleAccessKeyMintGetsThePageWithTheConfirm(t *testing.T) {
	s, h, _, _ := freshGateServer(t)
	w := do(h, http.MethodPost, accountTokensPath, url.Values{"name": {"x"}}, passwordCookie(s, time.Now().Add(-stepup.Window()-time.Minute)), asNavigation)
	body := w.Body.String()
	if !says(body, AccessKeyStepUp) {
		t.Errorf("the refused mint's page lacks %q", AccessKeyStepUp)
	}
	for _, want := range []string{`action="` + accountTokensPath + `" class="flex flex-col gap-2" data-step-up-form`, `id="term-confirm"`, "window.musterStepUpForms", AccessKeyStepUpWhy()} {
		if !strings.Contains(body, want) {
			t.Errorf("the refused mint's page lacks %q", want)
		}
	}
	if w.Code != http.StatusForbidden {
		t.Errorf("status %d, want 403", w.Code)
	}
}

// says reports whether body carries msg, as text or HTML-escaped (a page).
func says(body, msg string) bool {
	return strings.Contains(body, msg) || strings.Contains(body, html.EscapeString(msg))
}

// fakeSignIns is a sign-in request store whose every code is approved by user
// 1, who signed in at approverAt: enough to drive POST /login/app/redeem, the
// real handler, to the session it issues.
type fakeSignIns struct {
	signinreq.Store
	approverAt time.Time
}

func (f fakeSignIns) Redeem(context.Context, string, string, bool) (signinreq.Request, error) {
	at := f.approverAt
	return signinreq.Request{ID: 1, State: signinreq.StateApproved, ApprovedBy: 1, ApproverSigninAt: &at}, nil
}

// TestAnAppSignInIsNotAStepUpPasswordMode: the browser "Sign in with the muster
// app" signs in is signed in — and stale for every step-up action until it
// confirms with the password itself. Then it mints.
func TestAnAppSignInIsNotAStepUpPasswordMode(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	var minted []int64
	s.UseExtensions(Extensions{APITokens: iatCapturingTokens{got: &minted}, Users: stubUsers{}, SignInRequests: fakeSignIns{approverAt: time.Now()}})
	h := s.Handler()
	w := do(h, http.MethodPost, appSignInRedeemPath, url.Values{"code": {"any"}})
	ck := setCookies(w)[sessionCookieName]
	if w.Code != http.StatusOK || ck == nil {
		t.Fatalf("fixture: the redeem did not sign the browser in: %d %s", w.Code, w.Body)
	}
	app := func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: ck.Value}) }
	if w := do(h, http.MethodGet, accountTokensPath, nil, app); w.Code != http.StatusOK {
		t.Fatalf("the app-signed-in browser is not signed in: %d", w.Code)
	}
	if w := do(h, http.MethodPost, accountTokensPath, url.Values{"name": {"x"}}, app); w.Code != http.StatusForbidden || len(minted) != 0 {
		t.Fatalf("an app sign-in minted an access key without a step-up: %d, %d minted", w.Code, len(minted))
	}
	cw := do(h, http.MethodPost, stepUpConfirmPath, url.Values{"password": {testUIPassword}}, app, asXHR)
	nck := setCookies(cw)[sessionCookieName]
	if cw.Code != http.StatusOK || nck == nil {
		t.Fatalf("confirm with the password: %d %s", cw.Code, cw.Body)
	}
	confirmed := func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: nck.Value}) }
	if w := do(h, http.MethodPost, accountTokensPath, url.Values{"name": {"x"}}, confirmed); w.Code != http.StatusOK || len(minted) != 1 {
		t.Fatalf("after confirming, the mint: %d, %d minted", w.Code, len(minted))
	}
}

// TestAnAppSignInIsNotAStepUp is the QR gap in gotrue mode, at its worst
// consequence: the session a phone's approval issues (the real redeem handler,
// over the fake GoTrue's magic-link exchange, amr "otp") must NOT attach an
// interactive mirrored terminal — a shell — until the person confirms with
// their own password. Control: a password sign-in of the same user, at the
// same moment, attaches rw.
func TestAnAppSignInIsNotAStepUp(t *testing.T) {
	r := newStepUpRig(t)
	r.s.UseExtensions(Extensions{
		Notes:           stubNotesStore{},
		Agents:          mirrorAgents{},
		SessionLiveness: stubLiveness{},
		Provisioner:     newFakeTerminal(),
		Mirror:          r.mirror,
		SignInRequests:  fakeSignIns{approverAt: time.Now().Add(time.Hour)},
	})
	w := do(r.edge, http.MethodPost, appSignInRedeemPath, url.Values{"code": {"any"}}, asXHR)
	ck := setCookies(w)
	at, rt := ck[accessCookieName], ck[refreshCookieName]
	if w.Code != http.StatusOK || at == nil || rt == nil {
		t.Fatalf("fixture: the redeem did not sign the browser in: %d %s", w.Code, w.Body)
	}
	c, err := r.fake.Verifier().Verify(at.Value)
	if err != nil || c.Subject != r.owner || len(c.AMR) == 0 || c.AMR[0].Method != "otp" {
		t.Fatalf("fixture: the app sign-in's session is %+v (%v); want the owner's, amr otp", c, err)
	}
	r.mustRefuse(t, at.Value, rt.Value, "rw", http.StatusForbidden, "an app sign-in's interactive attach")
	if n := r.rwCalls(); n != 0 {
		t.Fatalf("an app sign-in reached the host interactively (%d rw attaches)", n)
	}
	if got := r.mustAttach(t, at.Value, rt.Value, ""); got != "ro" {
		t.Fatalf("an app sign-in must still WATCH: attached %q", got)
	}

	cw := r.confirm(at.Value, rt.Value, url.Values{"password": {stepUpOwnerPW}})
	nck := setCookies(cw)
	if cw.Code != http.StatusOK || nck[accessCookieName] == nil {
		t.Fatalf("confirm with the password: %d %s", cw.Code, cw.Body)
	}
	if got := r.mustAttach(t, nck[accessCookieName].Value, nck[refreshCookieName].Value, "rw"); got != "rw" {
		t.Fatalf("after confirming, the rw attach = %q", got)
	}

	pat, prt, _ := r.fake.Mint(r.owner)
	if got := r.mustAttach(t, pat, prt, "rw"); got != "rw" {
		t.Fatalf("control: a password sign-in attached %q, want rw", got)
	}
	if u, _ := r.store.ByID(context.Background(), 1); u.Email == "" {
		t.Fatal("fixture: user 1 is missing")
	}
}

// TestTypingIntoAnAgentTerminalNeedsAFreshSignIn: an agent's terminal socket
// attaches INTERACTIVELY only on a fresh sign-in; a stale session is refused
// rw before the upgrade (the provisioner never asked) and still watches; the
// page carries the confirm wiring so the first key asks.
func TestTypingIntoAnAgentTerminalNeedsAFreshSignIn(t *testing.T) {
	ft := newFakeTerminal()
	s, ts := terminalServer(t, ft)
	dial := func(cookieAt time.Time, query string) (int, string) {
		h := http.Header{}
		h.Set("Cookie", sessionCookieName+"="+auth.SignSession(s.auth.uiSessionSecret(), cookieAt, sessionTTL))
		h.Set("Origin", ts.URL)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/agents/keen-wren/terminal/ws"+query, &websocket.DialOptions{HTTPHeader: h})
		if err != nil {
			code := 0
			if resp != nil {
				code = resp.StatusCode
				if resp.Header.Get("X-Muster-Step-Up") == "" {
					t.Errorf("the refused upgrade carries no X-Muster-Step-Up")
				}
			}
			return code, ""
		}
		defer c.CloseNow()
		ready, _ := readUntil(t, c, "ready")
		return http.StatusSwitchingProtocols, ready["mode"]
	}
	stale := time.Now().Add(-stepup.Window() - time.Minute)
	if code, _ := dial(stale, "?mode=rw"); code != http.StatusForbidden {
		t.Fatalf("a stale session's rw attach: %d, want 403", code)
	}
	ft.mu.Lock()
	n := len(ft.calls)
	ft.mu.Unlock()
	if n != 0 {
		t.Fatalf("a stale rw attach reached the provisioner (%d calls)", n)
	}
	if _, mode := dial(stale, ""); mode != "ro" {
		t.Fatalf("a stale session must still watch: attached %q", mode)
	}
	if _, mode := dial(time.Now(), "?mode=rw"); mode != "rw" {
		t.Fatalf("control: a fresh session attached %q, want rw", mode)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/agents/keen-wren/terminal", nil)
	req.Header.Set("Cookie", sessionCookieName+"="+auth.SignSession(s.auth.uiSessionSecret(), stale, sessionTTL))
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{`data-step-up="` + stepUpConfirmPath + `"`, `data-fresh-for="0"`, `id="term-confirm"`} {
		if !strings.Contains(string(page), want) {
			t.Errorf("the agent terminal page lacks %q (status %d)", want, resp.StatusCode)
		}
	}
}

// oneRequestConnectors is a connector store holding connector "gh" and one
// pending request (grant 5) for it: enough to draw the Connectors panel and to
// create a connector from a request.
type oneRequestConnectors struct {
	connectors.Store
}

func (oneRequestConnectors) pending() connectors.Grant {
	return connectors.Grant{ID: 5, AgentID: 9, AgentName: "keen-wren", Connector: "gh", Status: "pending", RequestedAt: time.Now()}
}
func (c oneRequestConnectors) ListPendingGrants(context.Context) ([]connectors.Grant, error) {
	return []connectors.Grant{c.pending()}, nil
}
func (oneRequestConnectors) ListConnectors(context.Context) ([]connectors.Connector, error) {
	return []connectors.Connector{{Name: "gh", Platform: "custom"}}, nil
}
func (oneRequestConnectors) ListGrants(context.Context) ([]connectors.Grant, error) { return nil, nil }
func (oneRequestConnectors) ListStandingGrants(context.Context) ([]connectors.StandingGrant, error) {
	return nil, nil
}
func (oneRequestConnectors) ListAudit(context.Context, int) ([]connectors.AuditEntry, error) {
	return nil, nil
}
func (c oneRequestConnectors) GetGrant(context.Context, int64) (connectors.Grant, error) {
	return c.pending(), nil
}
func (oneRequestConnectors) CreateConnector(_ context.Context, nc connectors.NewConnector) (connectors.Connector, error) {
	return connectors.Connector{Name: nc.Name, Platform: nc.Platform}, nil
}
func (oneRequestConnectors) Audit(context.Context, connectors.AuditEntry) error { return nil }

// TestTheConnectorAndPairConfirmsAreOnTheirPages: the pages of the two
// script-driven gates offer the confirm, so a stale sign-in is asked rather
// than refused into a dead end — the Connectors panel draws the dialog and
// marks a request card's Approve form data-step-up-form (asked on
// htmx:confirm, StepUpFormScript); Account → Devices draws the dialog and its
// Pair script asks on the gate's 403. And a connector created FROM a request
// on a stale sign-in is saved without approving it (the card's Approve then
// asks); a fresh one goes on to the approval.
func TestTheConnectorAndPairConfirmsAreOnTheirPages(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Connectors: oneRequestConnectors{}, Devices: &pairCodes{}, Users: stubUsers{}})
	h := s.Handler()
	stale := passwordCookie(s, time.Now().Add(-stepup.Window()-time.Minute))

	panel := do(h, http.MethodGet, "/ui/connectors", nil, stale).Body.String()
	for _, want := range []string{`id="term-confirm"`, "window.musterStepUpForms", "htmx:confirm", `data-step-up-form="" hx-post="/ui/connector-requests/5/approve"`} {
		if !strings.Contains(panel, want) {
			t.Errorf("the Connectors panel lacks %q", want)
		}
	}
	if n := strings.Count(panel, `data-step-up-form=""`); n != 1 {
		t.Errorf("the panel marks %d forms data-step-up-form, want exactly the one Approve", n)
	}

	r := httptest.NewRequest(http.MethodGet, accountPath, nil)
	devicesSection := s.accountDevicesSection(r)
	for _, want := range []string{`id="term-confirm"`, "X-Muster-Step-Up", "window.musterStepUp.ask("} {
		if !strings.Contains(devicesSection, want) {
			t.Errorf("Account → Devices lacks %q", want)
		}
	}

	create := url.Values{"name": {"gh2"}, "secret": {"s3cret-value"}, "request_id": {"5"}, "hosts": {"api.example.com"}, "scheme": {"bearer"}}
	w := do(h, http.MethodPost, "/connectors", create, stale)
	if !says(w.Body.String(), ConnectorApproveAfterCreateStepUp) || !strings.Contains(w.Body.String(), "Connector gh saved.") {
		t.Errorf("a stale create-from-request: %d, want the connector saved and %q:\n%s", w.Code, ConnectorApproveAfterCreateStepUp, w.Body)
	}
	w = do(h, http.MethodPost, "/connectors", create, passwordCookie(s, time.Now()))
	if says(w.Body.String(), ConnectorApproveAfterCreateStepUp) {
		t.Errorf("control: a fresh create-from-request was refused its approval as stale")
	}
}

// TestAStaleOwnersTypedTurnStartsNoAgent: the owner's turn typed on a STALE
// sign-in (a minute past the window, or with no sign-in time at all) is still
// the owner's turn for everything else (ownerTurnFor: a route, an end card),
// but it does not start an agent on its own word (dispatchTurnFor refuses it
// chiefReleaseStaleSignIn, and the chief falls back to the approval card); the
// same turn typed on a FRESH sign-in does. And the refusal reaches the chief in
// the words of each use.
func TestAStaleOwnersTypedTurnStartsNoAgent(t *testing.T) {
	chief := agents.Agent{ID: 31, Name: "chief", OwnerID: 7}
	msgs := map[int64]agents.ChatMessage{501: {ID: 501, AgentID: 31, Role: "user", Content: "start a worker on it"}}
	for _, c := range []struct {
		name string
		ctx  func() context.Context
		want string
	}{
		{"stale", func() context.Context {
			return stepup.WithAuthTime(context.Background(), time.Now().Add(-stepup.Window()-time.Minute))
		}, chiefReleaseStaleSignIn},
		{"no sign-in time (an app sign-in)", context.Background, chiefReleaseStaleSignIn},
		{"fresh (control)", func() context.Context { return stepup.WithAuthTime(context.Background(), time.Now()) }, ""},
	} {
		s := everyExtensionOn(t)
		st := &turnsStore{turn: agents.OwnerTurn{By: 7, MessageID: 501, Lane: "lane-owner"}, msgs: msgs}
		s.ext.Agents = st
		s.ext.Gateway = lanesGateway{act: clis("lane-owner")}
		tctx, clear := s.markOwnerTurn(c.ctx(), chief, msgs[501], 7)
		agents.MarkTurnAccepted(tctx, agents.TurnAcceptance{Lane: "lane-owner"})
		if got := st.entries(); len(got) != 1 || got[0] != "set 501 lane-owner" {
			t.Fatalf("%s: the owner's turn was not marked: %v (a plain message stays ungated)", c.name, got)
		}
		if _, why := s.ownerTurnFor(context.Background(), chief); why != "" {
			t.Errorf("%s: ownerTurnFor refused %q; a stale owner's turn is still theirs for a route or an end card", c.name, why)
		}
		so, why := s.dispatchTurnFor(context.Background(), chief)
		if why != c.want {
			t.Errorf("%s: dispatchTurnFor = %q, want %q", c.name, why, c.want)
		}
		if c.want == "" && so.msg.ID != 501 {
			t.Errorf("%s: resolved message %d, want 501", c.name, so.msg.ID)
		}
		clear()
	}
	if got := ownerAskedRefusal(chiefReleaseStaleSignIn, ownerAskedNoTask); got != ownerAskedNoTaskStaleSignIn ||
		!strings.Contains(got, "request_key") {
		t.Errorf("no-task words: %q", got)
	}
	if got := ownerTurnWords(chiefReleaseStaleSignIn, sayNoTask, true); strings.Contains(got, "your owner") || !strings.Contains(got, "no recent sign-in") {
		t.Errorf("a team chief's words: %q", got)
	}
}

// approvalHolds is a dispatch store holding, for ask 41, a chief's APPROVAL
// card's hold, and for ask 42 a held card that is not an approval.
type approvalHolds struct {
	plugins.DispatchStore
	hostDispatchStore
}

func (approvalHolds) CardHoldByAsk(_ context.Context, id int64) (plugins.DispatchHold, error) {
	switch id {
	case 41:
		return plugins.DispatchHold{ID: "h41", Detail: json.RawMessage(`{"approval":true}`)}, nil
	case 42:
		return plugins.DispatchHold{ID: "h42", Detail: json.RawMessage(`{}`)}, nil
	}
	return plugins.DispatchHold{}, plugins.ErrHoldNotFound
}

// cardAsks answers Get for asks 41–43: owner cards of user 7 with the approval
// card's "Don't start" option (43 has no hold).
type cardAsks struct{ attention.Store }

func (cardAsks) Get(_ context.Context, id int64) (attention.Ask, error) {
	return attention.Ask{ID: id, Owner: 7, OwnerCard: true, Options: []string{"Start", declineLabel}}, nil
}

// TestApprovingAnAgentStartInTheBrowserNeedsAFreshSignIn: a chief's approval
// card answered from a signed-in browser is refused DispatchCardStepUp on a
// stale sign-in (the card stays open), and taken on a fresh one; a card that
// is not an approval card is never held back; and the Asks list draws the
// approval card's form data-step-up-form with the card's own sentence.
func TestApprovingAnAgentStartInTheBrowserNeedsAFreshSignIn(t *testing.T) {
	s := everyExtensionOn(t)
	s.ext.ChiefDispatch = approvalHolds{}
	s.ext.Attention = cardAsks{}
	as := func(at *time.Time) context.Context {
		ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaSession})
		if at != nil {
			ctx = stepup.WithAuthTime(ctx, *at)
		}
		return ctx
	}
	stale, fresh := time.Now().Add(-stepup.Window()-time.Minute), time.Now()
	for name, ctx := range map[string]context.Context{"stale": as(&stale), "no sign-in time": as(nil)} {
		err := s.approvalSurfaceRefusal(ctx, 41, approveLabel)
		if err == nil || !strings.Contains(err.Error(), DispatchCardStepUp) {
			t.Errorf("%s session, an approval card: %v, want %q", name, err, DispatchCardStepUp)
		}
		for _, other := range []int64{42, 43} {
			if err := s.approvalSurfaceRefusal(ctx, other, approveLabel); err != nil {
				t.Errorf("%s session, ask %d (not an approval card): refused %v", name, other, err)
			}
		}
	}
	if err := s.approvalSurfaceRefusal(as(&fresh), 41, approveLabel); err != nil {
		t.Errorf("control: a fresh session's approval: %v", err)
	}
	ctx := as(&stale)
	if got := s.approvalCardStepUpWhy(ctx, attention.Ask{ID: 41, Owner: 7, OwnerCard: true}); got != DispatchCardStepUpWhy() {
		t.Errorf("the Asks list's sentence for an approval card: %q", got)
	}
	if got := s.approvalCardStepUpWhy(ctx, attention.Ask{ID: 42, Owner: 7, OwnerCard: true}); got != "" {
		t.Errorf("a card that is not an approval card is drawn gated: %q", got)
	}
}

// pageAsks is cardAsks for the operator (user 1, password mode): ask 41 is an
// OPEN approval card of theirs, with the card's question. Answer and the rest
// of the store are not reached by a refused answer.
type pageAsks struct{ attention.Store }

func (pageAsks) Get(_ context.Context, id int64) (attention.Ask, error) {
	return attention.Ask{ID: id, Owner: 1, OwnerCard: true, Status: attention.Open, Question: "Start a worker on the build?",
		Options: []string{"Start", declineLabel}, CreatedAt: time.Now()}, nil
}

// TestTheAskPageConfirmsAnApprovalCardInPlace: the single-ask page — where the
// fleet digest's link and the phone land — draws a chief's approval card's
// answer form data-step-up-form with the card's own sentence, and the dialog;
// and a stale answer refused there comes back with the STEP-UP notice, never
// "Not released: the task changed".
func TestTheAskPageConfirmsAnApprovalCardInPlace(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Attention: pageAsks{}, ChiefDispatch: approvalHolds{}, Users: stubUsers{}})
	h := s.Handler()
	stale := passwordCookie(s, time.Now().Add(-stepup.Window()-time.Minute))
	page := do(h, http.MethodGet, askPagePath(41), nil, stale, asNavigation)
	body := page.Body.String()
	for _, want := range []string{`data-step-up-form data-step-up-why="` + html.EscapeString(DispatchCardStepUpWhy()) + `"`, `id="term-confirm"`, "window.musterStepUpForms"} {
		if !strings.Contains(body, want) {
			t.Errorf("the ask page (%d) lacks %q", page.Code, want)
		}
	}
	// The refusal's own notice, through the one mapping every return page uses.
	r := httptest.NewRequest(http.MethodPost, "/asks/asks/41/answer", strings.NewReader(url.Values{"return": {askPagePath(41)}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_ = r.ParseForm()
	w := httptest.NewRecorder()
	s.attentionFormFailed(w, r, errStepUpRefused(DispatchCardStepUp), attention.Ask{})
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.Contains(loc, "notice="+noticeAskStepUp) {
		t.Fatalf("a step-up refusal on the ask page: %d → %q, want the %s notice", w.Code, loc, noticeAskStepUp)
	}
	shown := do(h, http.MethodGet, askPagePath(41)+"?notice="+noticeAskStepUp, nil, stale, asNavigation).Body.String()
	if !says(shown, AskStepUpNotice) || says(shown, "Not released: the task changed") {
		t.Error("the ask page does not say the step-up notice")
	}
	// The Asks card's htmx post: 403 with the header the form's script retries on.
	hw := httptest.NewRecorder()
	asksCardFailed(hw, errStepUpRefused(DispatchCardStepUp), attention.Ask{})
	if hw.Code != http.StatusForbidden || hw.Header().Get("X-Muster-Step-Up") == "" {
		t.Errorf("an Asks card's step-up refusal: %d (X-Muster-Step-Up %q), want 403 with the header", hw.Code, hw.Header().Get("X-Muster-Step-Up"))
	}
	// Control: a release refusal keeps its own notice.
	w = httptest.NewRecorder()
	s.attentionFormFailed(w, r, errReleaseRefused("x"), attention.Ask{})
	if !strings.Contains(w.Header().Get("Location"), "notice="+noticeAskReleaseRefused) {
		t.Errorf("a release refusal lost its notice: %q", w.Header().Get("Location"))
	}
}

// stepUpCapAt configures the sliding window's hard cap for one test and
// restores the default (no test in this package runs in parallel).
func stepUpCapAt(t *testing.T, d time.Duration) {
	t.Helper()
	if err := stepup.SetMaxAge(d); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stepup.SetMaxAge(0) })
}

// TestLiveKeysEndWithTheStepUpWindow: an INTERACTIVE terminal socket — a
// mirrored host's, on the fake GoTrue's clock, and an agent's, on a password
// cookie — is ended with a step_up frame the moment its session stops being
// fresh (withStepUpLapse), instead of keeping the shell for as long as the
// browser holds it. The first two sessions are opened `margin` before the
// hard cap (set to the window, so cap and sign-in window coincide) and end
// there; the last is opened under the default cap and ends at the sign-in's
// window, because opening a terminal does not slide it. Control: a READ-ONLY
// attach of the same sessions outlives it.
func TestLiveKeysEndWithTheStepUpWindow(t *testing.T) {
	const margin = 2 * time.Second
	expectLapse := func(t *testing.T, what string, c *websocket.Conn) {
		t.Helper()
		m, _ := readUntil(t, c, "step_up")
		if m["message"] != TerminalStepUpLapsed {
			t.Errorf("%s: the step_up frame says %q", what, m["message"])
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Errorf("%s: after step_up the socket ended with %v, want a policy-violation close", what, err)
		}
	}
	stillOpen := func(t *testing.T, what string, c *websocket.Conn) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), margin+time.Second)
		defer cancel()
		for {
			typ, data, err := c.Read(ctx)
			if err != nil {
				if ctx.Err() == nil {
					t.Errorf("%s: the read-only attach ended past the window: %v", what, err)
				}
				return
			}
			if typ == websocket.MessageText && strings.Contains(string(data), `"step_up"`) {
				t.Errorf("%s: a read-only attach was ended with step_up", what)
				return
			}
		}
	}

	t.Run("mirror terminal", func(t *testing.T) {
		stepUpCapAt(t, stepup.Window())
		r := newStepUpRig(t)
		at, rt, _ := r.fake.Mint(r.owner)
		r.fake.Advance(stepup.Window() - margin)
		rw, _, err := r.dial(t, at, rt, "rw")
		if err != nil {
			t.Fatalf("a sign-in still fresh for %v: the rw attach was refused: %v", margin, err)
		}
		defer rw.CloseNow()
		if m, _ := readUntil(t, rw, "ready"); m["mode"] != "rw" {
			t.Fatalf("attached %q, want rw", m["mode"])
		}
		ro, _, err := r.dial(t, at, rt, "")
		if err != nil {
			t.Fatal(err)
		}
		defer ro.CloseNow()
		readUntil(t, ro, "ready")
		expectLapse(t, "mirror terminal", rw)
		stillOpen(t, "mirror terminal", ro)
	})

	t.Run("agent terminal", func(t *testing.T) {
		stepUpCapAt(t, stepup.Window())
		s, ts := terminalServer(t, newFakeTerminal())
		cookie := sessionCookieName + "=" + auth.SignSession(s.auth.uiSessionSecret(), time.Now().Add(-stepup.Window()+margin), sessionTTL)
		dial := func(q string) *websocket.Conn {
			h := http.Header{}
			h.Set("Cookie", cookie)
			h.Set("Origin", ts.URL)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/agents/keen-wren/terminal/ws"+q, &websocket.DialOptions{HTTPHeader: h})
			if err != nil {
				t.Fatalf("dial %q: %v", q, err)
			}
			return c
		}
		rw := dial("?mode=rw")
		defer rw.CloseNow()
		if m, _ := readUntil(t, rw, "ready"); m["mode"] != "rw" {
			t.Fatalf("attached %q, want rw", m["mode"])
		}
		ro := dial("")
		defer ro.CloseNow()
		readUntil(t, ro, "ready")
		expectLapse(t, "agent terminal", rw)
		stillOpen(t, "agent terminal", ro)
	})

	// Under the default cap the same attach `margin` before the sign-in's
	// window ends still lapses at that window's end: opening a terminal is
	// gated, but it does not slide the window (the page re-attaches by itself,
	// audit round 1), so the cap is not what ends it here.
	t.Run("the attach does not slide its own lapse", func(t *testing.T) {
		r := newStepUpRig(t)
		at, rt, _ := r.fake.Mint(r.owner)
		r.fake.Advance(stepup.Window() - margin)
		rw, _, err := r.dial(t, at, rt, "rw")
		if err != nil {
			t.Fatalf("a sign-in still fresh for %v: the rw attach was refused: %v", margin, err)
		}
		defer rw.CloseNow()
		if m, _ := readUntil(t, rw, "ready"); m["mode"] != "rw" {
			t.Fatalf("attached %q, want rw", m["mode"])
		}
		expectLapse(t, "an attach under the default cap", rw)
	})
}
