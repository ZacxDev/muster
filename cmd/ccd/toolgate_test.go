package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/podagent"
)

// askedStart is one question a gate under test put to its fake muster: the
// CLI start it asked about, and where the answer goes.
type askedStart struct {
	start  string
	answer chan toolAnswer
}

// testGate is a gate whose muster is the test: every question is sent on the
// returned channel and waits for its answer.
func testGate(bound time.Duration) (*toolGate, chan askedStart) {
	g := newToolGate("http://muster.invalid", "t")
	asked := make(chan askedStart)
	g.bound, g.retry = bound, time.Millisecond
	g.ask = func(ctx context.Context, start string) toolAnswer {
		q := askedStart{start, make(chan toolAnswer, 1)}
		select {
		case asked <- q:
		case <-ctx.Done():
			return toolAnswer{Err: ctx.Err()}
		}
		select {
		case a := <-q.answer:
			return a
		case <-ctx.Done():
			return toolAnswer{Err: ctx.Err()}
		}
	}
	return g, asked
}

// mustHold waits until turn is held for its tools; a turn that ends instead
// was not held.
func mustHold(t *testing.T, held chan struct{}, turn chan turnAnswer, pane *killablePane, pastes int) {
	t.Helper()
	select {
	case <-held:
	case a := <-turn:
		t.Fatalf("the turn was not held for the CLI's tools: it ended %d %s, %d paste(s)", a.code, a.body, pane.pasted())
	case <-time.After(10 * time.Second):
		t.Fatal("the turn neither ended nor was held")
	}
	if n := pane.pasted(); n != pastes {
		t.Fatalf("%d paste(s) while the turn is held, want %d", n, pastes)
	}
}

// holdSignal makes gate tell the returned channel of every held turn.
func holdSignal(gate *toolGate) chan struct{} {
	held := make(chan struct{}, 16)
	gate.onHold = func() { held <- struct{}{} }
	return held
}

func nextAsk(t *testing.T, asked chan askedStart) askedStart {
	t.Helper()
	select {
	case q := <-asked:
		return q
	case <-time.After(10 * time.Second):
		t.Fatal("ccd never asked muster about the CLI start")
		return askedStart{}
	}
}

// heldTools is an answer whose tools have long settled.
var heldTools = toolAnswer{Listed: true, Age: time.Hour}

// gatedPrimary is a running, started primary on pane whose turns gate holds.
func gatedPrimary(t *testing.T, pane *killablePane, gate *toolGate, pid int) (*server, *supervisor) {
	t.Helper()
	return gatedPrimaryIn(t, pane, gate, pid, t.TempDir())
}

// gatedPrimaryIn is gatedPrimary on a config dir the test prepared.
func gatedPrimaryIn(t *testing.T, pane interface {
	terminal
	cliPane
}, gate *toolGate, pid int, cfg string) (*server, *supervisor) {
	t.Helper()
	s := newServer(serverConfig{Bearer: "b", ConfigDir: cfg, SubmitTimeout: 50 * time.Millisecond}, pane, newAuthTracker())
	sup := newSupervisor(pane, "claude", cfg, "/data/workspace")
	sup.tools = gate
	fastRestarts(sup)
	s.supervisePrimary(sup, func(context.Context, paneRef) (int, error) { return pid, nil })
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() { defer close(ran); _ = sup.run(ctx) }()
	t.Cleanup(func() { cancel(); <-ran })
	waitUntil(t, "the first start", func() bool { _, ok := sup.inputPane(); return ok })
	s.onHook(hookEvent{Event: "SessionStart", SessionID: "11111111-2222-4333-8444-555555555555"})
	return s, sup
}

type turnAnswer struct {
	code int
	body string
}

func goTurn(t *testing.T, s *server) chan turnAnswer {
	out := make(chan turnAnswer, 1)
	go func() { c, b := turnStatus(t, s, ""); out <- turnAnswer{c, b} }()
	return out
}

// 🔴 A CLI AT ITS PROMPT WITHOUT muster's TOOLS IS TYPED INTO BY NOBODY. The
// turn waits while muster has not answered this start its tools, and is typed
// once it has.
func TestAFirstTurnIsTypedOnlyOnceTheCLIHasItsTools(t *testing.T) {
	pane := newKillablePane()
	gate, asked := testGate(time.Minute)
	held := holdSignal(gate)
	s, _ := gatedPrimary(t, pane, gate, 0)
	turn := goTurn(t, s)
	mustHold(t, held, turn, pane, 0)
	nextAsk(t, asked).answer <- toolAnswer{} // not yet
	q := nextAsk(t, asked)                   // so it asks again
	q.answer <- heldTools
	// Typed (and, never submitted by this pane, a 504).
	if a := <-turn; a.code != http.StatusGatewayTimeout || pane.pasted() != 1 {
		t.Fatalf("with the tools there: %d %s, %d paste(s); want the prompt typed once", a.code, a.body, pane.pasted())
	}
	// Once had, never asked for again: the next turn is typed at once.
	if a := <-goTurn(t, s); a.code != http.StatusGatewayTimeout || pane.pasted() != 2 {
		t.Fatalf("the next turn: %d %s, %d paste(s)", a.code, a.body, pane.pasted())
	}
}

// 🔴 THE PROCESS BEFORE A RESTART DOES NOT ANSWER FOR THE ONE AFTER IT: each
// start has a name of its own, in the CLI's environment, and only an answer
// about the running one lets a turn through.
func TestARestartedCLIWaitsForItsOwnTools(t *testing.T) {
	pane := newKillablePane()
	gate, asked := testGate(time.Minute)
	held := holdSignal(gate)
	s, sup := gatedPrimary(t, pane, gate, 0)
	first := nextAsk(t, asked)
	first.answer <- heldTools
	waitUntil(t, "the first CLI's tools", func() bool { ok, _ := gate.wait(context.Background()); return ok })
	for len(held) > 0 {
		<-held
	}
	if a := <-goTurn(t, s); pane.pasted() != 1 {
		t.Fatalf("control: the first CLI's turn: %d %s", a.code, a.body)
	}
	killAndRespawn(t, pane, sup)
	s.onHook(hookEvent{Event: "SessionStart", SessionID: "11111111-2222-4333-8444-555555555555"})
	turn := goTurn(t, s)
	mustHold(t, held, turn, pane, 1)
	second := nextAsk(t, asked)
	if second.start == first.start || !mustBeStartName(second.start) {
		t.Fatalf("the restarted CLI is start %q, the one before it %q; want a new name", second.start, first.start)
	}
	second.answer <- heldTools
	if a := <-turn; pane.pasted() != 2 {
		t.Fatalf("the restarted CLI's turn: %d %s", a.code, a.body)
	}
	for i, start := range []string{first.start, second.start} {
		if want := envCLIStart + "=" + start; !slices.Contains(pane.argvs[i], want) || pane.argvs[i][0] != "env" {
			t.Errorf("start %d ran %q; want %s in its environment", i, pane.argvs[i], want)
		}
	}
}

func mustBeStartName(s string) bool {
	return len(s) == 32 && strings.Trim(s, "0123456789abcdef") == ""
}

// The tools are the CLI's only a moment after muster answered for them
// (toolSettle): the answer's age counts towards it.
func TestTheToolsSettleBeforeATurnIsTyped(t *testing.T) {
	for _, c := range []struct {
		age  time.Duration
		want bool
	}{{0, false}, {time.Hour - time.Minute, false}, {time.Hour, true}} {
		g, asked := testGate(100 * time.Millisecond)
		g.settle = time.Hour
		if _, err := g.begin(context.Background()); err != nil {
			t.Fatal(err)
		}
		nextAsk(t, asked).answer <- toolAnswer{Listed: true, Age: c.age}
		waitUntil(t, "the answer", func() bool { g.mu.Lock(); defer g.mu.Unlock(); return g.ready })
		ok, restart := g.wait(context.Background())
		if ok != c.want || restart {
			t.Errorf("answered %s ago, settling for an hour: ok=%v restart=%v, want ok=%v and no restart", c.age, ok, restart, c.want)
		}
		g.end()
	}
}

// 🔴 A CLI THAT NEVER CONNECTS IS REFUSED IN A BOUNDED TIME, WITH NOTHING
// TYPED, AND STARTED AGAIN — when muster is there to connect to, and nobody is
// using the CLI.
func TestACLIThatNeverConnectsIsRefusedAndRestarted(t *testing.T) {
	for _, c := range []struct {
		name    string
		answer  toolAnswer
		busy    bool
		restart bool
	}{
		{"not listed", toolAnswer{}, false, true},
		{"muster silent", toolAnswer{Err: errors.New("connection refused")}, false, false},
		{"in use", toolAnswer{}, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var killed []int
			old := terminateCLI
			terminateCLI = func(pid int) error { killed = append(killed, pid); return nil }
			t.Cleanup(func() { terminateCLI = old })
			pane := newKillablePane()
			gate, asked := testGate(200 * time.Millisecond)
			stop := make(chan struct{})
			answered := make(chan struct{})
			go func() {
				defer close(answered)
				for {
					select {
					case q := <-asked:
						q.answer <- c.answer
					case <-stop:
						return
					}
				}
			}()
			t.Cleanup(func() { close(stop); <-answered })
			s, _ := gatedPrimary(t, pane, gate, 4321)
			if c.busy {
				s.onHook(hookEvent{Event: "UserPromptSubmit", Prompt: "typed in the terminal", PromptID: "p"})
			}
			a := <-goTurn(t, s)
			if a.code != http.StatusServiceUnavailable || !strings.Contains(a.body, failNotReady) || pane.pasted() != 0 {
				t.Fatalf("%d %s, %d paste(s); want 503 not_ready and nothing typed", a.code, a.body, pane.pasted())
			}
			if !strings.Contains(a.body, podagent.CodeToolsNotConnected) {
				t.Errorf("the refusal does not say why: %s", a.body)
			}
			if got := len(killed) == 1 && killed[0] == 4321; got != c.restart || (!c.restart && len(killed) != 0) {
				t.Errorf("restarted %v; want restart=%v", killed, c.restart)
			}
		})
	}
}

// A muster that predates the route cannot say: its turns are typed as before.
func TestAnOlderMusterHoldsNoTurn(t *testing.T) {
	for status, want := range map[int]toolAnswer{
		http.StatusNotFound: {Unknown: true}, http.StatusMethodNotAllowed: {Unknown: true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		if got := askMusterTools(srv.URL, "t")(context.Background(), "x"); got != want {
			t.Errorf("a %d reads %+v, want %+v", status, got, want)
		}
		srv.Close()
	}
	pane := newKillablePane()
	gate, asked := testGate(time.Minute)
	s, _ := gatedPrimary(t, pane, gate, 0)
	nextAsk(t, asked).answer <- toolAnswer{Unknown: true}
	if a := <-goTurn(t, s); pane.pasted() != 1 {
		t.Fatalf("%d %s, %d paste(s); want the turn typed", a.code, a.body, pane.pasted())
	}
}

// 🔴 A SERVER ITS USER TURNED OFF IS NOT WAITED FOR: `/mcp disable muster`
// leaves it in the CLI's own state for the directory it runs in (the file's
// shape is the pinned CLI's), and no start of that CLI ever connects to it. Its
// turns are typed, as they were; another directory's state changes nothing.
func TestAServerTurnedOffInTheCLIHoldsNoTurn(t *testing.T) {
	for _, c := range []struct {
		dir  string
		held bool
	}{{"/data/workspace", false}, {"/data/elsewhere", true}} {
		pane := newKillablePane()
		gate, _ := testGate(50 * time.Millisecond)
		s, sup := gatedPrimary(t, pane, gate, 0)
		if err := writeJSONAtomic(filepath.Join(sup.configDir, ".claude.json"), map[string]any{"projects": map[string]any{
			c.dir: map[string]any{"disabledMcpServers": []any{"muster"}}}}); err != nil {
			t.Fatal(err)
		}
		a := <-goTurn(t, s)
		if held := a.code == http.StatusServiceUnavailable && pane.pasted() == 0; held != c.held {
			t.Errorf("turned off in %s: %d %s, %d paste(s); want held=%v", c.dir, a.code, a.body, pane.pasted(), c.held)
		}
	}
}

// What ccd asks, and how it reads muster's answers.
func TestAskMusterTools(t *testing.T) {
	var got *http.Request
	status, body := http.StatusOK, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	ask := askMusterTools(srv.URL, "agent-token")
	body = `{"listed":true,"age_ms":1500}`
	if a := ask(context.Background(), "abc"); a != (toolAnswer{Listed: true, Age: 1500 * time.Millisecond}) {
		t.Errorf("listed reads %+v", a)
	}
	if got.URL.Path != "/mcp/ready" || got.URL.Query().Get("start") != "abc" || got.URL.Query().Get("wait") != "20" ||
		got.Header.Get("X-Muster-Token") != "agent-token" {
		t.Errorf("asked %s with token %q", got.URL, got.Header.Get("X-Muster-Token"))
	}
	body = `{"listed":false}`
	if a := ask(context.Background(), "abc"); a != (toolAnswer{}) {
		t.Errorf("not listed reads %+v", a)
	}
	// Neither a failure nor a body that does not say is "has its tools".
	for _, c := range []struct {
		status int
		body   string
	}{{503, `{"listed":true}`}, {200, `{}`}, {200, `<html>`}} {
		status, body = c.status, c.body
		if a := ask(context.Background(), "abc"); a.Err == nil || a.Listed || a.Unknown {
			t.Errorf("%d %s reads %+v, want an error", c.status, c.body, a)
		}
	}
}

// 🔴 EVERY LANE WITH muster's SERVER IS HELD FOR IT, and a check lane, which
// has no MCP server at all, never is (it would wait for ever).
func TestEveryLaneWithMustersToolsIsHeldForThem(t *testing.T) {
	r := newLaneRig(t, 3)
	r.l.newTools = func() *toolGate { g, _ := testGate(time.Minute); return g }
	for _, c := range []struct {
		key  string
		mode laneMode
		held bool
	}{
		{"agent:chief:webchat:1", laneMode{}, true},
		{"primary", laneMode{pinned: true}, true},
		{"check", laneMode{toolless: true, ephemeral: true}, false},
	} {
		ln, f := r.l.acquireIn(context.Background(), c.key, "", "", c.mode)
		if f != nil {
			t.Fatalf("%s: %+v", c.key, f)
		}
		if got := ln.sup.tools != nil; got != c.held {
			t.Errorf("%s (%+v): held for its tools %v, want %v", c.key, c.mode, got, c.held)
		}
		r.l.release(ln)
	}
}

// The start's name reaches muster through the MCP config: the CLI expands the
// reference (measured on the pinned CLI). opencode's config does not carry it:
// opencode would send the reference as it is written.
func TestTheMCPConfigNamesTheCLIStart(t *testing.T) {
	st := map[string]any{}
	seedMCP(st, "http://muster.invalid:8106", "tok")
	h := st["mcpServers"].(map[string]any)["muster"].(map[string]any)["headers"].(map[string]any)
	if h["X-Muster-CC-Start"] != "${CCD_CLI_START:-}" || h["X-Muster-CC-Lane"] != "${CCD_LANE:-}" {
		t.Fatalf("headers %v", h)
	}
	cfg := t.TempDir()
	if err := writeJSONAtomic(filepath.Join(cfg, ".claude.json"), st); err != nil {
		t.Fatal(err)
	}
	oc, err := opencodeMCPServers(cfg, musterStore{"http://muster.invalid:8106", "tok"}, "k")
	if err != nil {
		t.Fatal(err)
	}
	if h := oc["muster"].(map[string]any)["headers"].(map[string]any); h["X-Muster-CC-Start"] != nil || h["X-Muster-CC-Lane"] != nil || h["X-Muster-Token"] != "tok" {
		t.Errorf("opencode's muster headers %v", h)
	}
}
