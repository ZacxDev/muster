//go:build unix

package mirrorhost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// THE REAL RUNNER (execCairn) against a tiny fake client script — no real
// Cairn, no store: what it prints is returned, a non-zero exit is the exit
// (not an error), the session ids are not handed on, and a timeout kills the
// client's CHILDREN too (its own process group).

const fakeClientScript = `#!/bin/sh
case "$1" in
ok)   printf 'out:%s:%s' "$CLAUDE_CODE_SESSION_ID" "$OPENCODE_SESSION_ID"; exit 0 ;;
fail) printf 'ignored'; exit 3 ;;
hang) sleep 30 & echo $! > "$2"; wait ;;
esac
exit 9
`

func fakeClient(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cairn")
	if err := os.WriteFile(p, []byte(fakeClientScript), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTheRealRunnerRunsTheClient(t *testing.T) {
	bin := fakeClient(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "unrelated-session")
	t.Setenv("OPENCODE_SESSION_ID", "ses_unrelated")

	out, code, err := execCairn(context.Background(), bin, []string{"ok"})
	if err != nil || code != 0 || string(out) != "out::" {
		t.Fatalf("success: %q %d %v — want the output, exit 0, and no session ids in the client's environment", out, code, err)
	}
	if _, code, err := execCairn(context.Background(), bin, []string{"fail"}); err != nil || code != 3 {
		t.Fatalf("exit 3: code %d err %v, want the exit and no error", code, err)
	}
}

func TestATimedOutClientTakesItsChildrenWithIt(t *testing.T) {
	bin := fakeClient(t)
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := execCairn(ctx, bin, []string{"hang", pidFile})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a hung client: %v, want the deadline", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the runner waited %v for a killed client", d)
	}
	raw, rerr := os.ReadFile(pidFile)
	pid, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if rerr != nil || perr != nil || pid <= 0 {
		t.Fatalf("the client's child never started (pid file %q: %v %v)", raw, rerr, perr)
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		// A killed child is a zombie until init reaps it; read its state.
		if st, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil && strings.Contains(string(st), ") Z ") {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("the client's child %d outlived the timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
