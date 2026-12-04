package main

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A chat lane's model-request headers (ANTHROPIC_CUSTOM_HEADERS: its session
// key and lane secret) reach its CLI through the pane's ENVIRONMENT, never
// argv, which the supervisor logs on every start and restart; and only on a
// pod on muster's LLM route (CCD_LLM_ROUTE=muster), since anywhere else the
// CLI's model base URL is the provider's.

// lanesLLMSecret is a distinctive fixture secret: any appearance of it in the
// log is the leak.
const lanesLLMSecret = "fixture-lane-secret-ZQX7-never-logged-41c9"

// envPane is a killablePane that is an envStarter: it records the extra
// environment of every start and respawn.
type envPane struct {
	*killablePane
	emu  sync.Mutex
	envs [][]string
}

func (p *envPane) StartEnv(ctx context.Context, dir string, argv, env []string) (paneRef, error) {
	p.emu.Lock()
	p.envs = append(p.envs, append([]string(nil), env...))
	p.emu.Unlock()
	return p.killablePane.Start(ctx, dir, argv)
}

func (p *envPane) RespawnEnv(ctx context.Context, ref paneRef, dir string, argv, env []string) error {
	p.emu.Lock()
	p.envs = append(p.envs, append([]string(nil), env...))
	p.emu.Unlock()
	return p.killablePane.Respawn(ctx, ref, dir, argv)
}

func (p *envPane) envAt(i int) []string {
	p.emu.Lock()
	defer p.emu.Unlock()
	if i >= len(p.envs) {
		return nil
	}
	return p.envs[i]
}

// syncLog is a log destination safe to read while the supervisor writes.
type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncLog) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncLog) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// startChatLane starts one chat lane (key officer-chat:c-9, secret
// lanesLLMSecret) on a pod whose route is routed, over pane.
func startChatLane(t *testing.T, routed bool, mode laneMode) (*lanes, *lane, *envPane) {
	t.Helper()
	pane := &envPane{killablePane: newKillablePane()}
	l := testLanes(t, 1)
	l.startTimeout = 300 * time.Millisecond
	l.llmRouted = routed
	l.newTerm = func(string) laneTerminal { return pane }
	l.tweak = fastRestarts
	// A chat lane needs muster's MCP server registered (its MCP config).
	cfg := `{"mcpServers":{"muster":{"type":"http","url":"http://muster.example/mcp"}}}`
	if err := os.WriteFile(filepath.Join(l.configDir, ".claude.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, f := l.acquireIn(context.Background(), "officer-chat:c-9", "", "", mode)
	if f != nil {
		t.Fatal(f)
	}
	t.Cleanup(ln.stop)
	ln.srv.onHook(hookEvent{Event: "SessionStart", SessionID: laneUUID("officer-chat:c-9")})
	if f := ln.waitStarted(context.Background(), 5*time.Second); f != nil {
		t.Fatalf("the lane's CLI never became ready: %+v", f)
	}
	return l, ln, pane
}

// TestAChatLanesSecretIsNeverLogged: the lane's CLI is started and then
// restarted (killed, respawned). Both get the lane headers in their
// environment, and neither the start line nor the restart line ccd logs
// carries the secret — while both lines ARE logged (the positive control).
func TestAChatLanesSecretIsNeverLogged(t *testing.T) {
	out := &syncLog{}
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(out)
	t.Cleanup(func() { log.SetOutput(prev); log.SetFlags(flags) })

	l, ln, pane := startChatLane(t, true, laneMode{mcpSession: true, mcpSecret: lanesLLMSecret})
	l.release(ln)
	killAndRespawn(t, pane.killablePane, ln.sup)
	waitUntil(t, "the restart logged", func() bool { return strings.Contains(out.String(), "ccd: restarted ") })

	logged := out.String()
	for _, line := range []string{"ccd: started ", "ccd: restarted "} {
		if !strings.Contains(logged, line) {
			t.Fatalf("control: the log has no %q line, so it cannot show the secret absent:\n%s", line, logged)
		}
	}
	if strings.Contains(logged, lanesLLMSecret) {
		t.Fatalf("the lane secret is in ccd's log:\n%s", logged)
	}
	want := envAnthropicCustomHeaders + "=" + headerCCSession + ": officer-chat:c-9\n" + headerCCLaneSecret + ": " + lanesLLMSecret
	for i, what := range []string{"start", "restart"} {
		if env := pane.envAt(i); len(env) != 1 || env[0] != want {
			t.Fatalf("the lane CLI's %s environment is %q, want exactly %q", what, env, want)
		}
	}
}

// TestLaneHeadersOnlyOnMusterLLMRoute: on a pod on muster's LLM route a chat
// lane's CLI gets the headers; on one that is not (the route unset or any
// other value: newLaneSet reads CCD_LLM_ROUTE) it gets no extra environment,
// and neither does a lane that is not a chat lane on a routed pod.
func TestLaneHeadersOnlyOnMusterLLMRoute(t *testing.T) {
	for _, tc := range []struct {
		route string
		want  bool
	}{{"muster", true}, {"", false}, {"other", false}, {"MUSTER", false}} {
		set, err := newLaneSet(func(k string) string {
			if k == "CCD_LLM_ROUTE" {
				return tc.route
			}
			return ""
		}, 1, nil, nil, "claude", t.TempDir(), "/data/workspace")
		if err != nil {
			t.Fatal(err)
		}
		if set.llmRouted != tc.want {
			t.Errorf("CCD_LLM_ROUTE=%q: llmRouted %v, want %v", tc.route, set.llmRouted, tc.want)
		}
	}
	chat := laneMode{mcpSession: true, mcpSecret: lanesLLMSecret}
	if _, _, pane := startChatLane(t, true, chat); len(pane.envAt(0)) != 1 {
		t.Fatalf("a chat lane on the muster route started with env %q, want its lane headers", pane.envAt(0))
	}
	if _, _, pane := startChatLane(t, false, chat); len(pane.envAt(0)) != 0 {
		t.Fatalf("a chat lane on a pod NOT on the muster route started with env %q, want none (the provider would see the secret)", pane.envAt(0))
	}
	if _, _, pane := startChatLane(t, true, laneMode{}); len(pane.envAt(0)) != 0 {
		t.Fatalf("a lane that is not a chat lane started with env %q, want none", pane.envAt(0))
	}
}

// TestLaneHeadersKeepThePodsOwn: the pod's own ANTHROPIC_CUSTOM_HEADERS come
// first, then the lane's two.
func TestLaneHeadersKeepThePodsOwn(t *testing.T) {
	got := laneLLMHeaders("X-Pod-Header: kept", "officer-chat:c-9", "s3cr3t")
	if want := "X-Pod-Header: kept\n" + headerCCSession + ": officer-chat:c-9\n" + headerCCLaneSecret + ": s3cr3t"; got != want {
		t.Fatalf("laneLLMHeaders = %q, want %q", got, want)
	}
}
