//go:build unix

package mirrorhost

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE WHOLE HOST, end to end, with a FAKE cairn BINARY (a shell script that
// logs each call): with MUSTER_MIRROR_CAIRN on, a per-window host reads its
// Claude Code window's arc through the real runner and pushes it after its
// window list; off, the binary is never run and no cairn-arcs message is ever
// sent — the connection is what it was.

const fakePushClient = `#!/bin/sh
echo "$@" >> "$CALLS"
case "$1" in
arc-memberships)
  printf '{"schema":1,"status":"member-of","damaged":false,"arcs":[{"home":"alpha","slug":"pushed-arc","status":"open","role":"originated","summary":{"committed_at":"2000-01-02T00:00:00Z","state_now":["the push works"],"state_now_count":1,"next_steps":["not pushed"],"next_steps_count":1}}]}'
  exit 0 ;;
esac
exit 9
`

// cwdWindows is a windows backend whose every window works in dir.
type cwdWindows struct {
	*windowsBackend
	dir string
}

func (c cwdWindows) WindowCwd(context.Context, string, string) (string, error) { return c.dir, nil }

func runPushHost(t *testing.T, on bool) (*drivenMuster, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "cairn")
	if err := os.WriteFile(bin, []byte(fakePushClient), 0o755); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(dir, "calls")
	t.Setenv("CALLS", calls)
	d := newDrivenMuster(t)
	b := cwdWindows{windowsBackend: &windowsBackend{windows: []WindowInfo{
		{Session: "work", ID: "@7", Index: 1, Active: true, Pane: "%21", PanePID: 2, Command: "claude", Claude: &ClaudePane{Pane: "%21", Gen: "g7"}},
		{Session: "work", ID: "@8", Index: 2, Pane: "%22", PanePID: 3, Command: "zsh"},
	}}, dir: dir}
	c, err := New(Config{URL: d.srv.URL, Token: mirror.TokenPrefix + "t", Host: "laptop", Backend: NoShrink(b),
		AllowHTTP: true, Refresh: 10 * time.Millisecond, Logger: log.New(io.Discard, "", 0),
		Cairn: &CairnReader{On: on, Bin: bin}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = c.RunOnce(ctx) }()
	waitUntil(t, "the hello", func() bool { return len(d.of(mirror.TypeHello)) == 1 })
	return d, calls
}

func TestAHostWithCairnOnPushesItsWindowsArcs(t *testing.T) {
	d, calls := runPushHost(t, true)
	waitUntil(t, "the cairn-arcs message", func() bool { return len(d.of(mirror.TypeCairnArcs)) == 1 })
	got := d.of(mirror.TypeCairnArcs)[0].CairnArcs
	a, ok := got["@7"]
	if len(got) != 1 || !ok || a.Session != "g7" || a.Count != 1 || a.Arc.Status != mirror.CairnFound ||
		a.Arc.Arcs[0].Slug != "pushed-arc" || a.Arc.Arcs[0].StateNow[0] != "the push works" || len(a.Arc.Arcs[0].NextSteps) != 0 {
		t.Fatalf("pushed %+v", got)
	}
	raw, _ := os.ReadFile(calls)
	if n := strings.Count(string(raw), "arc-memberships --session g7"); n != 1 {
		t.Fatalf("the client ran %d memberships reads for g7, want 1:\n%s", n, raw)
	}
	// The window list came first (muster must already list the window).
	d.mu.Lock()
	order := ""
	for _, m := range d.msgs {
		if m.Type == mirror.TypeHello || m.Type == mirror.TypeCairnArcs {
			order += m.Type + ","
		}
	}
	d.mu.Unlock()
	if order != "hello,cairn-arcs," {
		t.Fatalf("message order %q", order)
	}
}

// fakeNoArcClient answers a session in NO arc, and a listing of the repo's
// arcs if asked — which the push must never do.
const fakeNoArcClient = `#!/bin/sh
echo "$@" >> "$CALLS"
case "$1" in
arc-memberships) printf '{"schema":1,"status":"no-membership","damaged":false,"arcs":[]}'; exit 0 ;;
arcs) printf '{"schema":1,"status":"arcs-listed","damaged":false,"arcs":[{"home":"alpha","slug":"not-this-sessions","registered_at":"2000-01-01T00:00:00Z"}]}'; exit 0 ;;
esac
exit 9
`

// TestThePushNeverReadsTheRepoArcsFallback: a session in no arc is pushed as
// no-arc after ONE client call (its memberships); the repo-arcs listing
// Phase 1's session_arc reads for such a session is never run by the push,
// since no fleet line shows it. Control: the same client, read the way
// session_arc reads, DOES run it.
func TestThePushNeverReadsTheRepoArcsFallback(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "cairn")
	if err := os.WriteFile(bin, []byte(fakeNoArcClient), 0o755); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(dir, "calls")
	t.Setenv("CALLS", calls)
	d := newDrivenMuster(t)
	b := cwdWindows{windowsBackend: &windowsBackend{windows: []WindowInfo{
		{Session: "work", ID: "@7", Index: 1, Active: true, Pane: "%21", PanePID: 2, Command: "claude", Claude: &ClaudePane{Pane: "%21", Gen: "g7"}},
	}}, dir: dir}
	c, err := New(Config{URL: d.srv.URL, Token: mirror.TokenPrefix + "t", Host: "laptop", Backend: NoShrink(b),
		AllowHTTP: true, Refresh: 10 * time.Millisecond, Logger: log.New(io.Discard, "", 0),
		Cairn: &CairnReader{On: true, Bin: bin}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = c.RunOnce(ctx) }()
	waitUntil(t, "the cairn-arcs message", func() bool { return len(d.of(mirror.TypeCairnArcs)) == 1 })
	if a := d.of(mirror.TypeCairnArcs)[0].CairnArcs["@7"]; a.Arc.Status != mirror.CairnNoArc {
		t.Fatalf("pushed %+v, want no-arc", a)
	}
	time.Sleep(50 * time.Millisecond)
	raw, _ := os.ReadFile(calls)
	if n := strings.Count(string(raw), "arcs --repo"); n != 0 {
		t.Fatalf("the push ran the repo-arcs fallback %d time(s):\n%s", n, raw)
	}
	if n := strings.Count(string(raw), "arc-memberships --session g7"); n != 1 {
		t.Fatalf("instrument check: %d memberships reads, want 1:\n%s", n, raw)
	}
	// Control: session_arc's read of the same session runs the fallback.
	if err := os.WriteFile(calls, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	full := (&CairnReader{On: true, Bin: bin}).Read(context.Background(), "g7", dir)
	raw, _ = os.ReadFile(calls)
	if full.Status != mirror.CairnNoArc || len(full.Recent) != 1 || strings.Count(string(raw), "arcs --repo") != 1 {
		t.Fatalf("control: session_arc's read %+v, calls:\n%s", full, raw)
	}
}

func TestAHostWithCairnOffNeverRunsTheClientOrPushes(t *testing.T) {
	d, calls := runPushHost(t, false)
	// Long enough for many refreshes and an on-host's first push (the test
	// above sees it in well under this).
	time.Sleep(300 * time.Millisecond)
	if n := len(d.of(mirror.TypeCairnArcs)); n != 0 {
		t.Fatalf("%d cairn-arcs messages with the reader off", n)
	}
	if raw, err := os.ReadFile(calls); err == nil && len(raw) > 0 {
		t.Fatalf("the client ran with the reader off:\n%s", raw)
	}
	if len(d.of(mirror.TypeSessions))+len(d.of(mirror.TypeHello)) == 0 {
		t.Fatal("instrument check: the host sent nothing at all")
	}
}
