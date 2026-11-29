package mirrorhost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/mirror"
)

// TestTheBrowserListenerMarkerMatchesTheServer pins this package's spelling of
// the refusal marker to the server's.
func TestTheBrowserListenerMarkerMatchesTheServer(t *testing.T) {
	if BrowserListenerRefusedField != api.BrowserListenerRefusedField {
		t.Fatalf("muster-mirror reads %q and the server writes %q: a mirror pointed at the browser port would "+
			"report a bad token instead of the wrong port", BrowserListenerRefusedField, api.BrowserListenerRefusedField)
	}
}

// browserListenerServer is a real muster server's browser listener.
func browserListenerServer(t *testing.T) *httptest.Server {
	t.Helper()
	s := api.New(nil, api.AuthConfig{Mode: api.AuthModeGoTrue, HookToken: "browser-port-test-hook-token-0123456789"}, log.New(io.Discard, "", 0))
	srv := httptest.NewServer(api.BrowserListener(s.Handler()))
	t.Cleanup(srv.Close)
	return srv
}

func newBrowserPortClient(t *testing.T, url string, logger *log.Logger) *Client {
	t.Helper()
	c, err := New(Config{URL: url, Token: mirror.TokenPrefix + "x", Host: "laptop", Backend: &windowsBackend{}, AllowHTTP: true, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestAMirrorPointedAtTheBrowserPortIsToldSo: muster's browser listener
// refuses a mirror host whatever its token, and the mirror reports the wrong
// PORT (ErrBrowserPort), not a bad token. The controls: a plain 403 without
// the marker is still ErrUnauthorized, and the marker is read only from a 403.
func TestAMirrorPointedAtTheBrowserPortIsToldSo(t *testing.T) {
	err := newBrowserPortClient(t, browserListenerServer(t).URL, log.New(io.Discard, "", 0)).RunOnce(context.Background())
	if !errors.Is(err, ErrBrowserPort) || errors.Is(err, ErrUnauthorized) {
		t.Fatalf("against the browser listener: %v; want ErrBrowserPort and not ErrUnauthorized", err)
	}
	for _, c := range []struct {
		name   string
		status int
		body   string
	}{
		{"a 403 without the marker", http.StatusForbidden, `{"error":"forbidden"}`},
		{"the marker false", http.StatusForbidden, `{"error":"x","browser_listener_refused":false}`},
		{"the marker on a 401", http.StatusUnauthorized, `{"error":"x","browser_listener_refused":true}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		}))
		err := newBrowserPortClient(t, srv.URL, log.New(io.Discard, "", 0)).RunOnce(context.Background())
		srv.Close()
		if errors.Is(err, ErrBrowserPort) || !errors.Is(err, ErrUnauthorized) {
			t.Errorf("CONTROL %s: %v; want ErrUnauthorized", c.name, err)
		}
	}
}

// syncBuffer is a log sink Run may write to while the test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestRunBacksOffLongFromTheBrowserPort: Run does not retry the browser port
// on the token backoff (a minute at most); it says why and waits
// browserPortBackoff.
func TestRunBacksOffLongFromTheBrowserPort(t *testing.T) {
	logs := &syncBuffer{}
	c := newBrowserPortClient(t, browserListenerServer(t).URL, log.New(logs, "", 0))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	want := "reconnecting in " + browserPortBackoff.String()
	waitUntil(t, "Run logged its first reconnect", func() bool { return strings.Contains(logs.String(), "reconnecting in") })
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	out := logs.String()
	if !strings.Contains(out, want) || !strings.Contains(out, ErrBrowserPort.Error()) {
		t.Fatalf("Run logged %q; want the browser-port reason and %q", out, want)
	}
	if strings.Count(out, "reconnecting in") != 1 {
		t.Fatalf("Run reconnected more than once before the long wait: %q", out)
	}
}
