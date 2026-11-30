package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/router"
)

// ---------------------------------------------------------------------------
// THE APPROVAL RELAY'S OWN GATE (MUSTER_APPROVAL_GATE_URL / _TOKEN), DRIVEN
// THROUGH THE BINARY'S WIRING.
//
// The operator's decision is that muster stays STANDALONE. These tests pin that
// the dedicated gate (a) boots beside MUSTER_STANDALONE, (b) is what the relay
// files through, (c) is reached ONLY on the gate door, never on a router route,
// and (d) when absent leaves the relay answering 503.
// ---------------------------------------------------------------------------

// fakeGateDoor is the permission router as the dedicated gate sees it: it
// records every request and answers the gate door like the real one.
type fakeGateDoor struct {
	mu    sync.Mutex
	paths []string
	token []string
	actor []string
}

func (f *fakeGateDoor) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.Method+" "+r.URL.Path)
		f.token = append(f.token, r.Header.Get("Authorization")+"|"+r.Header.Get(router.DefaultTokenHeader))
		f.actor = append(f.actor, r.Header.Get(router.DefaultActorHeader))
		f.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/gate":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"requestId":"req-gate-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/gate/req-gate-1":
			_, _ = w.Write([]byte(`{"state":"decided","response":"approve"}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/gate/"):
			_, _ = w.Write([]byte(`{"deleted":true}`))
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	})
}

func (f *fakeGateDoor) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

// seedRelayAgent inserts an agent row whose own token the relay will accept.
func seedRelayAgent(t *testing.T, dsn, name, token string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(dbtest.AsOperator(context.Background()), 30*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `DELETE FROM agents WHERE name=$1`, name); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agents (name, namespace, hooks_token) VALUES ($1, $2, $3)`,
		name, "ns-"+name, token); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
}

func relayCall(t *testing.T, method, url, body, token string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("X-Muster-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

const gateTestAgentToken = "gate-test-agent-own-token-0123456789"

// Standalone + the dedicated gate: validates, boots ready, and the relay files
// through THAT gate with THAT credential and muster's actor.
func TestAStandaloneMusterWithAnApprovalGateBootsAndRelaysThroughIt(t *testing.T) {
	door := &fakeGateDoor{}
	gate := httptest.NewServer(door.handler())
	defer gate.Close()

	cfg := dbConfig(t)
	cfg.Standalone = true
	cfg.ApprovalGateURL = gate.URL
	cfg.ApprovalGateToken = "approval-gate-token-0123456789"
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate refused standalone + approval gate: %v", err)
	}
	seedRelayAgent(t, cfg.Database, "gate-test-agent", gateTestAgentToken)
	base := startServer(t, cfg)

	if code, body := readyz(t, base); code != http.StatusOK {
		t.Fatalf("/readyz = %d (%v): standalone + approval gate must be a ready deployment", code, body)
	}
	code, body := relayCall(t, "POST", base+"/agent/approvals", `{"tool":"Bash","command":"rm -rf build"}`, gateTestAgentToken)
	if code != http.StatusCreated || !strings.Contains(body, "req-gate-1") {
		t.Fatalf("POST /agent/approvals = %d %s, want 201 through the dedicated gate", code, body)
	}
	code, body = relayCall(t, "GET", base+"/agent/approvals/req-gate-1", "", gateTestAgentToken)
	if code != http.StatusOK || !strings.Contains(body, `"response":"approve"`) {
		t.Fatalf("GET /agent/approvals/{id} = %d %s", code, body)
	}
	door.mu.Lock()
	defer door.mu.Unlock()
	for i, tok := range door.token {
		if !strings.Contains(tok, cfg.ApprovalGateToken) || door.actor[i] != defaultRouterActor {
			t.Fatalf("request %d reached the gate with credential %q actor %q", i, tok, door.actor[i])
		}
	}
}

// 🔴 THE GATE CONFIG TURNS ON NO ROUTER BEHAVIOUR. With the dedicated gate set
// and a board read, an agent-list read and a relay round-trip performed, the
// fake router sees ONLY the gate door — no session-liveness lookup, no event
// publish, no notification.
func TestTheApprovalGateDoesNotTurnOnRouterBehaviour(t *testing.T) {
	door := &fakeGateDoor{}
	gate := httptest.NewServer(door.handler())
	defer gate.Close()

	cfg := dbConfig(t)
	cfg.Standalone = true
	cfg.ApprovalGateURL = gate.URL
	cfg.ApprovalGateToken = "approval-gate-token-0123456789"

	// The liveness decision itself: still the standalone probe.
	port := router.NewPort(router.Config{BaseURL: cfg.RouterURL, Token: cfg.RouterToken, Actor: cfg.RouterActor})
	if _, ok := buildSessionLiveness(cfg, port, quietLogger()).(standaloneSessionLiveness); !ok {
		t.Fatal("with the approval gate set, session liveness is not the standalone probe")
	}

	// The wiring as the binary itself reports it: buildApp's banner is printed
	// from the router.Port the server was actually given, so a gate config that
	// leaked into the router client shows here as "permission router: CONFIGURED"
	// even though no route the test can drive would call it. (Added after the
	// mutant that built the router client from the gate variables SURVIVED the
	// traffic check below.)
	var buf strings.Builder
	app, err := buildApp(context.Background(), cfg, log.New(&buf, "", 0))
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	app.Close()
	if !strings.Contains(buf.String(), "permission router: NONE, DECLARED") ||
		!strings.Contains(buf.String(), "approval relay gate: DEDICATED") {
		t.Fatalf("with the approval gate set the binary wired a router (or no dedicated gate):\n%s", buf.String())
	}

	seedRelayAgent(t, cfg.Database, "gate-test-agent", gateTestAgentToken)
	base := startServer(t, cfg)
	for _, p := range []string{"/readyz", "/health"} {
		if resp, err := http.Get(base + p); err == nil {
			resp.Body.Close()
		}
	}
	relayCall(t, "POST", base+"/agent/approvals", `{"tool":"Bash","command":"ls"}`, gateTestAgentToken)
	relayCall(t, "GET", base+"/agent/approvals/req-gate-1", "", gateTestAgentToken)
	seen := door.seen()
	if len(seen) == 0 {
		t.Fatal("positive control FAILED: the fake gate saw no request, so this test measures nothing")
	}
	for _, p := range seen {
		if !strings.Contains(p, " /api/gate") {
			t.Fatalf("the router was called on %q: the approval gate switched on router behaviour (all: %v)", p, seen)
		}
	}
}

// Standalone with no gate: the relay answers 503, so the pod's hook defers to
// the terminal prompt.
func TestAStandaloneMusterWithoutAnApprovalGateAnswers503(t *testing.T) {
	cfg := dbConfig(t)
	cfg.Standalone = true
	seedRelayAgent(t, cfg.Database, "gate-test-agent", gateTestAgentToken)
	base := startServer(t, cfg)
	code, body := relayCall(t, "POST", base+"/agent/approvals", `{"tool":"Bash","command":"ls"}`, gateTestAgentToken)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("POST /agent/approvals = %d %s, want 503", code, body)
	}
}

func TestHalfAnApprovalGateIsRefusedAtBoot(t *testing.T) {
	for name, c := range map[string]config{
		"url only":   {Database: "postgres://x/y", HookToken: fixtureHookToken, Standalone: true, ApprovalGateURL: "https://gate.example.invalid"},
		"token only": {Database: "postgres://x/y", HookToken: fixtureHookToken, Standalone: true, ApprovalGateToken: "t"},
	} {
		t.Run(name, func(t *testing.T) {
			err := c.validate()
			if err == nil || !strings.Contains(err.Error(), envApprovalGateURL) || !strings.Contains(err.Error(), envApprovalGateToken) {
				t.Fatalf("validate = %v, want a refusal naming both variables", err)
			}
		})
	}
	// Control: neither, and both, are accepted beside standalone.
	for _, c := range []config{
		{Database: "postgres://x/y", HookToken: fixtureHookToken, Standalone: true},
		{Database: "postgres://x/y", HookToken: fixtureHookToken, Standalone: true, ApprovalGateURL: "https://g.example.invalid", ApprovalGateToken: "t"},
	} {
		if err := c.validate(); err != nil {
			t.Fatalf("validate(%+v) = %v, want accepted", c, err)
		}
	}
}

// The relay's gate exists exactly when the pair is set, and "none" is an untyped
// nil, never an unconfigured client inside the interface.
func TestApprovalGateSelection(t *testing.T) {
	g := approvalGateFor(config{ApprovalGateURL: "https://gate.example.invalid", ApprovalGateToken: "g", RouterActor: "muster"})
	if p, ok := g.(router.Port); !ok || !p.Configured() {
		t.Fatalf("pair set: %#v, want a configured gate client", g)
	}
	if g := approvalGateFor(config{RouterActor: "muster"}); g != nil {
		t.Fatalf("pair unset: %#v, want an untyped nil", g)
	}
}

// 🔴 NO FALLBACK TO THE ROUTER. A router-mode muster with no dedicated gate
// answers 503 on the relay and never files through the router's credential.
// (The fallback existed and was deleted in #48's audit round 0.)
func TestARouterModeMusterWithoutAnApprovalGateDoesNotRelayThroughTheRouter(t *testing.T) {
	door := &fakeGateDoor{}
	rtr := httptest.NewServer(door.handler())
	defer rtr.Close()

	cfg := dbConfig(t)
	cfg.Standalone = false
	cfg.RouterURL, cfg.RouterToken = rtr.URL, "router-token-0123456789"
	seedRelayAgent(t, cfg.Database, "gate-test-agent", gateTestAgentToken)
	base := startServer(t, cfg)
	code, body := relayCall(t, "POST", base+"/agent/approvals", `{"tool":"Bash","command":"ls"}`, gateTestAgentToken)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("POST /agent/approvals = %d %s, want 503 (no dedicated gate)", code, body)
	}
	for _, p := range door.seen() {
		if strings.Contains(p, "/api/gate") {
			t.Fatalf("the relay filed through the router: %v", door.seen())
		}
	}
}

// Both arms of the relay-gate banner line, by STATE word, with a router
// configured in the NONE case so the line cannot be read as "the router's".
func TestTheApprovalGateBannerNamesWhichGateTheRelayUses(t *testing.T) {
	for want, cfg := range map[string]config{
		"approval relay gate: DEDICATED": {Standalone: true, RouterActor: "muster", ApprovalGateURL: "https://g.example.invalid", ApprovalGateToken: "g"},
		"approval relay gate: NONE":      {RouterURL: "https://r.example.invalid", RouterToken: "r", RouterActor: "muster"},
	} {
		out := renderBanner(t, cfg, api.Extensions{})
		if n := strings.Count(out, "approval relay gate:"); n != 1 || !strings.Contains(out, want) {
			t.Errorf("want exactly one relay-gate line, %q; got %d in:\n%s", want, n, out)
		}
	}
}

// A gate config with an actor the router would refuse 403 is refused at boot,
// instead of failing every prompt at run time.
func TestAnApprovalGateWithAnUnacceptableActorIsRefusedAtBoot(t *testing.T) {
	gate := config{Database: "postgres://x/y", HookToken: fixtureHookToken, Standalone: true, ApprovalGateURL: "https://g.example.invalid", ApprovalGateToken: "g"}
	for _, bad := range []string{"Muster", "-muster", "muster agent", "pre-0035-unattributed", strings.Repeat("a", 65)} {
		c := gate
		c.RouterActor = bad
		if err := c.validate(); err == nil || !strings.Contains(err.Error(), envRouterActor) {
			t.Errorf("actor %q with the gate set: validate = %v, want a refusal naming %s", bad, err, envRouterActor)
		}
		c.ApprovalGateURL, c.ApprovalGateToken = "", ""
		if err := c.validate(); err != nil {
			t.Errorf("actor %q WITHOUT the gate: validate = %v, want accepted (nothing uses it)", bad, err)
		}
	}
	for _, ok := range []string{"", "muster", "muster-2.a_b", strings.Repeat("a", 64)} {
		c := gate
		c.RouterActor = ok
		if err := c.validate(); err != nil {
			t.Errorf("actor %q: validate = %v, want accepted", ok, err)
		}
	}
}

// TestTheRouterHeaderNamesComeFromTheEnvironment: MUSTER_ROUTER_ACTOR_HEADER and
// MUSTER_ROUTER_TOKEN_HEADER travel from the environment, through loadConfig and
// the binary's own wiring (approvalGateFor), to the request a router receives;
// and a value that is not a header name is refused at boot.
func TestTheRouterHeaderNamesComeFromTheEnvironment(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"requestId":"x"}`)) //nolint:errcheck
	}))
	defer srv.Close()

	env := map[string]string{
		envDatabase: "postgres://x/y", envHookToken: fixtureHookToken,
		envStandalone:        "1",
		envApprovalGateURL:   srv.URL,
		envApprovalGateToken: "gate-token-0123456789",
		envRouterActorHeader: "X-Peer-Actor",
		envRouterTokenHeader: "X-Peer-Token",
	}
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	gate := approvalGateFor(cfg)
	if gate == nil {
		t.Fatal("no approval gate was built")
	}
	if _, err := gate.MintGate(context.Background(), api.GateSpec{}); err != nil {
		t.Fatalf("MintGate: %v", err)
	}
	if got.Get("X-Peer-Actor") != cfg.RouterActor || got.Get("X-Peer-Token") != "gate-token-0123456789" {
		t.Errorf("the configured header names did not carry the actor and token: %v", got)
	}

	for _, bad := range []string{"X Peer", "X-Peer:", "-X", "X--Y"} {
		c := cfg
		c.RouterActorHeader = bad
		if err := c.validate(); err == nil || !strings.Contains(err.Error(), envRouterActorHeader) {
			t.Errorf("actor header %q: validate = %v, want a refusal naming %s", bad, err, envRouterActorHeader)
		}
		c = cfg
		c.RouterTokenHeader = bad
		if err := c.validate(); err == nil || !strings.Contains(err.Error(), envRouterTokenHeader) {
			t.Errorf("token header %q: validate = %v, want a refusal naming %s", bad, err, envRouterTokenHeader)
		}
	}
}

// TestTheLegacyProvenancePrefixComesFromTheEnvironment: unset means no legacy
// spelling; a valid prefix reaches the config; an invalid one is refused at
// boot, naming the variable. The prefix here is SYNTHETIC.
func TestTheLegacyProvenancePrefixComesFromTheEnvironment(t *testing.T) {
	load := func(prefix string) config {
		env := map[string]string{envDatabase: "postgres://x/y", envHookToken: fixtureHookToken, envStandalone: "1"}
		if prefix != "" {
			env[envLegacyProvenancePrefix] = prefix
		}
		c, err := loadConfig(func(k string) string { return env[k] })
		if err != nil {
			t.Fatalf("loadConfig(%q): %v", prefix, err)
		}
		return c
	}
	if c := load(""); c.LegacyProvenancePrefix != "" || c.validate() != nil {
		t.Errorf("unset: prefix %q, validate %v; want \"\" and accepted", c.LegacyProvenancePrefix, c.validate())
	}
	if c := load(" X-Example "); c.LegacyProvenancePrefix != "X-Example" || c.validate() != nil {
		t.Errorf("set: prefix %q, validate %v; want \"X-Example\" and accepted", c.LegacyProvenancePrefix, c.validate())
	}
	for _, bad := range []string{"X-Example-", "X Example", "X-Example:", "X-Muster"} {
		if err := load(bad).validate(); err == nil || !strings.Contains(err.Error(), envLegacyProvenancePrefix) {
			t.Errorf("%q: validate = %v, want a refusal naming %s", bad, err, envLegacyProvenancePrefix)
		}
	}
}

// TestTheLegacyProvenancePrefixReachesTheServer drives the binary's own wiring
// (buildApp) against real Postgres: a task created with ONLY the legacy source
// header is attributed when the prefix is configured, and is not when it is
// unset. The two servers differ only in that one field. The prefix is SYNTHETIC.
func TestTheLegacyProvenancePrefixReachesTheServer(t *testing.T) {
	const hook = "legacy-prefix-hook-token-0123456789"
	sourceOf := func(prefix string) string {
		t.Helper()
		cfg := dbConfig(t)
		cfg.HookToken = hook
		cfg.LegacyProvenancePrefix = prefix
		base := startServer(t, cfg)
		req, _ := http.NewRequest(http.MethodPost, base+"/api/tasks",
			strings.NewReader(`{"directory":"legacy-prefix","body":"from a stale client"}`))
		req.Header.Set("Authorization", "Bearer "+hook)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Example-Source", "claude-code")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /api/tasks: %v", err)
		}
		defer resp.Body.Close()
		var created struct{ ID int64 }
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&created) != nil || created.ID == 0 {
			t.Fatalf("POST /api/tasks: HTTP %d", resp.StatusCode)
		}
		get, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/tasks/%d", base, created.ID), nil)
		get.Header.Set("Authorization", "Bearer "+hook)
		gresp, err := http.DefaultClient.Do(get)
		if err != nil {
			t.Fatalf("GET task: %v", err)
		}
		defer gresp.Body.Close()
		var task struct {
			SourceType *string `json:"sourceType"`
		}
		if gresp.StatusCode != http.StatusOK || json.NewDecoder(gresp.Body).Decode(&task) != nil {
			t.Fatalf("GET task: HTTP %d", gresp.StatusCode)
		}
		if task.SourceType == nil {
			return ""
		}
		return *task.SourceType
	}
	if got := sourceOf(""); got != "" {
		t.Errorf("prefix unset: the legacy header attributed the task %q, want no source", got)
	}
	if got := sourceOf("X-Example"); got != "claude-code" {
		t.Errorf("prefix set: source %q, want \"claude-code\" — the configured prefix did not reach the server", got)
	}
}
