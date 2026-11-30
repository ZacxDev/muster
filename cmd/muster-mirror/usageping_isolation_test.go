package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirrorpath"
)

// TestTheDaemonStartupTouchesNoRealConfig is the regression for a test run
// that wrote the operator's REAL ~/.config/muster-mirror/usage-ping.json: the
// daemon's startup (runWith with a cancelled context, as the tenant tests
// drive it) started the usage ping, whose loop read — and so created — the
// default state file under os.UserConfigDir(), which the getenv the tests
// inject does not reach. Here the process's config dir is a temp dir (so a
// regression cannot touch the real one), and the file must not appear, both
// with the default collector and with a stub URL.
func TestTheDaemonStartupTouchesNoRealConfig(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("HOME", tmp)
	t.Setenv("TMUX_TMPDIR", tmp)
	t.Setenv("TMUX", "")
	state := mirrorpath.DefaultUsagePingFile()
	if !strings.HasPrefix(state, tmp) {
		t.Fatalf("instrument check FAILED: the default state file %q is not under the test's temp dir", state)
	}
	prevC := runContext
	t.Cleanup(func() { runContext = prevC })
	runContext = func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, cancel
	}
	for _, url := range []string{"", "http://127.0.0.1:9/v1/ping"} {
		rc, _, errs := runWith(t, map[string]string{envURL: "https://m.example", envToken: "mmt_" + strings.Repeat("A", 43), envHost: "laptop",
			envSocket: "teamq", envUsagePingURL: url, "HOME": tmp, "XDG_CONFIG_HOME": filepath.Join(tmp, "config"),
			"XDG_RUNTIME_DIR": filepath.Join(tmp, "run"), "XDG_DATA_HOME": filepath.Join(tmp, "data"), "XDG_STATE_HOME": filepath.Join(tmp, "state")})
		// Positive control: the daemon really started, with the ping ON.
		if rc != 0 || !strings.Contains(errs, "usage ping ON") {
			t.Fatalf("url %q: rc %d; the daemon did not start with the usage ping on:\n%s", url, rc, errs)
		}
		// Room for the loop goroutine to run its first step.
		for range 50 {
			if _, err := os.Stat(state); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, err := os.Stat(state); err == nil {
			t.Fatalf("url %q: a test run created the default usage ping state file %s", url, state)
		}
	}
}
