package mirrorhost

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestTheReconnectLoopNamesWhatFailed: a refused token, a connection that
// never got its welcome and one lost after it are three kinds; repeats are
// one counted report; at most maxKeptErrors different ones are kept.
func TestTheReconnectLoopNamesWhatFailed(t *testing.T) {
	c := &Client{}
	c.reportTunnel(fmt.Errorf("%w (HTTP 401)", ErrUnauthorized), false)
	c.reportTunnel(errors.New("dial: refused"), false)
	c.reportTunnel(errors.New("dial: refused"), false)
	c.reportTunnel(errors.New("read: reset"), true)
	got := c.takeErrors()
	if len(got) != 3 || got[0].Kind != "tunnel.unauthorized" || got[1].Kind != "tunnel.connect" || got[1].Count != 2 || got[2].Kind != "tunnel.lost" {
		t.Fatalf("reports %+v", got)
	}
	if len(c.takeErrors()) != 0 {
		t.Error("takeErrors kept what it took")
	}
	for i := range maxKeptErrors + 5 {
		c.ReportError("tunnel.connect", "x", fmt.Errorf("error %d", i))
	}
	if n := len(c.takeErrors()); n != maxKeptErrors {
		t.Errorf("kept %d, want %d", n, maxKeptErrors)
	}
}

// TestAPasteRefusalIsNotAnError: a guard's refusal (a kind pasteRefusalOf
// names) is policy and is not reported; any other failure is "paste.failed".
func TestAPasteRefusalIsNotAnError(t *testing.T) {
	h := &hostSide{c: &Client{}}
	_ = h.pasteFailed(ErrMultiplexerPane)
	_ = h.pasteFailed(nil)
	if got := h.c.takeErrors(); len(got) != 0 {
		t.Errorf("a refusal was reported: %+v", got)
	}
	_ = h.pasteFailed(errors.New("tmux: paste-buffer: exit status 1"))
	if got := h.c.takeErrors(); len(got) != 1 || got[0].Kind != "paste.failed" {
		t.Errorf("a failure: %+v", got)
	}
}

// TestClaudeVersionIsTheNewestSessionsFiles: the version of the most
// recently updated sessions file; a malformed version is skipped.
func TestClaudeVersionIsTheNewestSessionsFiles(t *testing.T) {
	dir := t.TempDir()
	sessions := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"1.json": `{"version":"2.1.100","updatedAt":10}`,
		"2.json": `{"version":"2.1.300","updatedAt":30}`,
		"3.json": `{"version":"not a version","updatedAt":99}`,
		"4.json": `not json`,
	} {
		if err := os.WriteFile(filepath.Join(sessions, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if v := readClaudeVersion(dir); v != "2.1.300" {
		t.Errorf("version %q, want 2.1.300", v)
	}
	if v := readClaudeVersion(t.TempDir()); v != "" {
		t.Errorf("no sessions: %q", v)
	}
}
