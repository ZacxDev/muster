package host

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestAskStampsEachRun: every `muster-mirror ask` run leaves the time it ran at
// $XDG_STATE_HOME/muster-mirror/ask-last-run, else
// ~/.local/state/muster-mirror/ask-last-run — the literal paths `muster doctor`
// reads (cmd/muster TestDoctorAskHookThatWrapsMusterMirrorAsk) to confirm a
// hook that WRAPS this one runs it.
func TestAskStampsEachRun(t *testing.T) {
	read := func(t *testing.T, path string, before, after time.Time) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("no stamp at %s: %v", path, err)
		}
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
		if err != nil {
			t.Fatalf("stamp %q is not RFC 3339: %v", b, err)
		}
		if at.Before(before.Truncate(time.Second)) || at.After(after) {
			t.Fatalf("stamp %s is not this run's (%s..%s)", at, before, after)
		}
	}
	t.Run("under XDG_STATE_HOME", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		xdg := filepath.Join(t.TempDir(), "st")
		var seen []string
		srv := fakeAskMuster(t, nil, &seen)
		var out bytes.Buffer
		before := time.Now()
		code := runAsk(nil, env(map[string]string{envURL: srv.URL, envAllowHTTP: "1", envToken: "mmt_xdg", "XDG_STATE_HOME": xdg}),
			bytes.NewReader(askPayload(t)), &out, &bytes.Buffer{})
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
		registered(t, seen, "mmt_xdg", &out)
		read(t, filepath.Join(xdg, "muster-mirror", "ask-last-run"), before, time.Now())
		if _, err := os.Stat(filepath.Join(home, ".local", "state", "muster-mirror", "ask-last-run")); err == nil {
			t.Fatal("stamped under ~/.local/state although XDG_STATE_HOME was set")
		}
	})
	t.Run("under ~/.local/state", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		var seen []string
		srv := fakeAskMuster(t, nil, &seen)
		var out bytes.Buffer
		before := time.Now()
		runAsk(nil, env(map[string]string{envURL: srv.URL, envAllowHTTP: "1", envToken: "mmt_home"}), bytes.NewReader(askPayload(t)), &out, &bytes.Buffer{})
		registered(t, seen, "mmt_home", &out)
		read(t, filepath.Join(home, ".local", "state", "muster-mirror", "ask-last-run"), before, time.Now())
	})
	// A run that registers nothing still ran: the stamp says the hook is
	// wired, not that muster took the question.
	t.Run("a run with no configuration", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		before := time.Now()
		var out bytes.Buffer
		if code := runAsk(nil, env(nil), bytes.NewReader(askPayload(t)), &out, &bytes.Buffer{}); code != 0 || out.Len() != 0 {
			t.Fatalf("exit %d, stdout %q", code, out.String())
		}
		read(t, filepath.Join(home, ".local", "state", "muster-mirror", "ask-last-run"), before, time.Now())
	})
}

// TestAStampThatCannotBeWrittenChangesNothing: XDG_STATE_HOME is a regular
// file, so the stamp's directory cannot be made. The hook still registers the
// call, exits 0, prints nothing, and says on stderr exactly what a run whose
// stamp was written says.
func TestAStampThatCannotBeWrittenChangesNothing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blocked := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(xdg, token string) (string, []string) {
		var seen []string
		srv := fakeAskMuster(t, nil, &seen)
		var out, errb bytes.Buffer
		code := runAsk(nil, env(map[string]string{envURL: srv.URL, envAllowHTTP: "1", envToken: token, "XDG_STATE_HOME": xdg}),
			bytes.NewReader(askPayload(t)), &out, &errb)
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
		registered(t, seen, token, &out)
		return errb.String(), seen
	}
	blockedErr, _ := run(blocked, "mmt_blocked")
	if _, err := os.Stat(filepath.Join(blocked, "muster-mirror", "ask-last-run")); err == nil {
		t.Fatal("control: the blocked stamp was written")
	}
	okXDG := t.TempDir()
	okErr, _ := run(okXDG, "mmt_ok")
	if _, err := os.Stat(filepath.Join(okXDG, "muster-mirror", "ask-last-run")); err != nil {
		t.Fatalf("control: the writable stamp was not written: %v", err)
	}
	if blockedErr != okErr {
		t.Fatalf("stderr differs when the stamp cannot be written: %q vs %q", blockedErr, okErr)
	}
}
