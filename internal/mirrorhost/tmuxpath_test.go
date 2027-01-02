package mirrorhost

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// slowPathTmux is a shell-script tmux whose `show-environment -g PATH` answers
// PATH=<a dir holding an executable claude>. Its first `slow` calls first run
// `slowCmd` (a sleep); when fail is set, every call after them exits 1 as tmux
// does when it ANSWERS with an error. It returns the tmux and claude's path.
func slowPathTmux(t *testing.T, slow int, slowCmd string, fail bool) (Tmux, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(bin, "claude")
	if err := os.WriteFile(claude, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	after := "echo 'PATH=" + bin + "'"
	if fail {
		after = "echo 'no server running' >&2; exit 1"
	}
	count := filepath.Join(dir, "count")
	script := "#!/bin/sh\ncase \"$*\" in\n*show-environment*)\n" +
		"  n=$(cat '" + count + "' 2>/dev/null || echo 0); n=$((n+1)); echo $n > '" + count + "'\n" +
		"  if [ \"$n\" -le " + strconv.Itoa(slow) + " ]; then " + slowCmd + "; echo 'PATH=" + bin + "'; exit 0; fi\n" +
		"  " + after + " ;;\nesac\n"
	p := filepath.Join(dir, "tmux")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Tmux{Bin: p}, claude
}

// TestASlowTmuxPathReadStillFindsClaude: the tmux server takes 5.5 s to answer
// the PATH read once (a busy server, measured in the field as "context deadline
// exceeded"). The readiness still finds claude.
//
// Regression: origin/main read the PATH inside the readiness check's whole
// 5 s budget (claudeAuthTimeout), so one slow answer said claude was missing —
// the "-agent-spawn: claude is not offered: the tmux server's PATH cannot be
// read" line — and withdrew the offer.
func TestASlowTmuxPathReadStillFindsClaude(t *testing.T) {
	tm, claude := slowPathTmux(t, 1, "sleep 5.5", false)
	h := &hostSide{c: &Client{log: log.New(io.Discard, "", 0), cfg: Config{Interactive: true, Backend: tm}},
		version: 2, ctx: context.Background()}
	r := h.spawnReadiness()
	if r == nil || r.Claude != mirror.ClaudeFound {
		t.Fatalf("readiness %+v; want claude found at %s", r, claude)
	}
}

// TestTheTmuxPathReadRetriesOnceAndKeepsTheLastGoodValue: each attempt is
// bounded and a timed-out one is retried once; when every attempt times out,
// the PATH last read is used rather than reporting claude missing; and a read
// that never succeeded, or one tmux ANSWERED with an error, is still a failure
// (an old value never overrides a definite answer).
func TestTheTmuxPathReadRetriesOnceAndKeepsTheLastGoodValue(t *testing.T) {
	newClient := func(tm Tmux) *Client {
		return &Client{log: log.New(io.Discard, "", 0), cfg: Config{Backend: tm}, tmuxPathTimeout: 300 * time.Millisecond}
	}
	ctx := context.Background()

	t.Run("slow once: the retry answers", func(t *testing.T) {
		tm, claude := slowPathTmux(t, 1, "exec sleep 3", false)
		c := newClient(tm)
		if got, err := c.claudeBinary(ctx); err != nil || got != claude {
			t.Fatalf("got %q %v; want %s", got, err, claude)
		}
	})
	t.Run("slow twice with no value read yet: a failure", func(t *testing.T) {
		tm, _ := slowPathTmux(t, 2, "exec sleep 3", false)
		if got, err := newClient(tm).claudeBinary(ctx); err == nil || !strings.Contains(err.Error(), "PATH cannot be read") {
			t.Fatalf("got %q %v; want the PATH read to fail", got, err)
		}
	})
	t.Run("read once, then slow twice: the last value", func(t *testing.T) {
		tm, claude := slowPathTmux(t, 0, "true", false)
		c := newClient(tm)
		if got, err := c.claudeBinary(ctx); err != nil || got != claude {
			t.Fatalf("first read: %q %v", got, err)
		}
		// The same tmux, now slow on every call.
		slow, _ := slowPathTmux(t, 9, "exec sleep 3", false)
		c.cfg.Backend = slow
		start := time.Now()
		if got, err := c.claudeBinary(ctx); err != nil || got != claude {
			t.Fatalf("slow read: %q %v; want the last value's %s", got, err, claude)
		}
		if el := time.Since(start); el > 2*time.Second {
			t.Fatalf("the slow read took %s: the attempts are not bounded", el)
		}
	})
	t.Run("read once, then tmux answers an error: a failure", func(t *testing.T) {
		tm, claude := slowPathTmux(t, 0, "true", false)
		c := newClient(tm)
		if got, err := c.claudeBinary(ctx); err != nil || got != claude {
			t.Fatalf("first read: %q %v", got, err)
		}
		failing, _ := slowPathTmux(t, 0, "true", true)
		c.cfg.Backend = failing
		if got, err := c.claudeBinary(ctx); err == nil {
			t.Fatalf("got %q; want tmux's own error, not the last value", got)
		}
	})
}
