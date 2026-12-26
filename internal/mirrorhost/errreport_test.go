package mirrorhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/mirror"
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
	// The window moving on, and the request ending, are not failures either.
	_ = h.pasteFailed(errNotClaudeNow)
	_ = h.pasteFailed(fmt.Errorf("paste: %w", context.Canceled))
	_ = h.pasteFailed(context.DeadlineExceeded)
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

// hostErrorFrames serves one host connection whose welcome sets errorReport
// as told, and returns how many host-error frames the host sent within wait.
func hostErrorFrames(t *testing.T, errorReport bool, wait time.Duration) int {
	t.Helper()
	var n atomic.Int32
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ws.SetReadLimit(mirror.MaxFrame)
		ctx, cancel := context.WithTimeout(r.Context(), wait)
		defer cancel()
		_, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var hello mirror.Msg
		_ = json.Unmarshal(b, &hello)
		// false: an older muster's welcome, which has no errorReport at all.
		welcome, _ := json.Marshal(mirror.Msg{Type: mirror.TypeWelcome, Version: hello.Version, Host: hello.Host, ErrorReport: errorReport})
		_ = ws.Write(ctx, websocket.MessageText, welcome)
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var m mirror.Msg
			if typ == websocket.MessageText && json.Unmarshal(b, &m) == nil && m.Type == mirror.TypeHostError {
				n.Add(1)
			}
		}
	}))
	defer srv.Close()
	c, err := New(Config{URL: srv.URL, Token: mirror.TokenPrefix + "x", Host: "h", AllowHTTP: true, Backend: listedBackend{[]string{"main"}},
		Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	c.ReportError("tunnel.connect", "mirrorhost.(*Client).Run", errors.New("dial: connection refused"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.RunOnce(ctx) }()
	<-done
	return int(n.Load())
}

// TestAnOlderMusterIsSentNoErrorReport: a welcome without errorReport (every
// muster before it) gets no host-error frame; the CONTROL, a welcome that
// sets it, gets the kept report.
func TestAnOlderMusterIsSentNoErrorReport(t *testing.T) {
	if n := hostErrorFrames(t, false, 700*time.Millisecond); n != 0 {
		t.Errorf("an older muster was sent %d host-error frame(s)", n)
	}
	if n := hostErrorFrames(t, true, 700*time.Millisecond); n != 1 {
		t.Errorf("CONTROL: a muster that takes reports got %d, want 1", n)
	}
}
