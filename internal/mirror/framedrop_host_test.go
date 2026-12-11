package mirror_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/mirrorhost"
)

// hostLog is muster-mirror's log output, shared between its goroutines and
// the test.
type hostLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *hostLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *hostLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// driveFrames runs a REAL muster-mirror client against a hand-driven muster
// that sends the welcome, then bad (the frames under test), then an `open` of
// a listed session, and waits for the terminal's first screen bytes: the host
// handles muster's frames in order, so by then every frame in bad was read —
// and the link survived them. It returns the host's log.
func driveFrames(t *testing.T, bad func(write func(websocket.MessageType, []byte))) string {
	t.Helper()
	backend := &fakeBackend{}
	backend.set("main")
	screened := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if _, _, err := ws.Read(ctx); err != nil { // hello
			return
		}
		write := func(typ websocket.MessageType, b []byte) { _ = ws.Write(ctx, typ, b) }
		writeMsg := func(m mirror.Msg) {
			b, _ := json.Marshal(m)
			write(websocket.MessageText, b)
		}
		writeMsg(mirror.Msg{Type: mirror.TypeWelcome, Version: mirror.ProtocolVersion, Host: "laptop"})
		bad(write)
		writeMsg(mirror.Msg{Type: mirror.TypeOpen, ID: 1, Session: "main", ReadOnly: true, Cols: 80, Rows: 24})
		for {
			typ, _, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				close(screened)
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	logs := &hostLog{}
	c, err := mirrorhost.New(mirrorhost.Config{URL: srv.URL, Token: mirror.TokenPrefix + "x", Host: "laptop",
		Backend: backend, AllowHTTP: true, Logger: log.New(logs, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = c.RunOnce(ctx) }()
	select {
	case <-screened:
	case <-time.After(8 * time.Second):
		t.Fatal("the open sent after the frames under test never drew a screen: the link did not survive them")
	}
	return logs.String()
}

// TestTheHostLogsEachFrameItCannotUseOncePerReason is the invariant
// mirror.frame_usable on muster-mirror's side of the tunnel: a frame from
// muster that the host's read loop cannot use — a too-short data frame, text
// that is not JSON, a type it does not handle — is logged, ONCE per reason,
// naming the link and never the frame's content; the link stays up.
//
// Before the guard, each of these hit a bare `continue` (or an `if err ==
// nil` with no else) in mirrorhost/client.go and left no trace on the host.
func TestTheHostLogsEachFrameItCannotUseOncePerReason(t *testing.T) {
	const marker = "FRAME-CONTENT-MUST-NOT-BE-LOGGED"
	out := driveFrames(t, func(write func(websocket.MessageType, []byte)) {
		write(websocket.MessageBinary, []byte{0x09})
		write(websocket.MessageText, []byte("{not json "+marker))
		write(websocket.MessageText, []byte("{still not json "+marker))
		b, _ := json.Marshal(mirror.Msg{Type: "from-a-newer-muster", Session: marker})
		write(websocket.MessageText, b)
	})
	for _, r := range []mirror.FrameDrop{mirror.DropShortData, mirror.DropNotJSON, mirror.DropUnknownType} {
		line := "invariant mirror.frame_usable violated: dropped a frame from muster ("
		n := 0
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, line) && strings.Contains(l, ") ("+string(r)+":") {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s: %d log lines, want exactly 1\nlog:\n%s", r, n, out)
		}
	}
	if !strings.Contains(out, `type "from-a-newer-muster"`) {
		t.Errorf("the unknown type is not named in the log\nlog:\n%s", out)
	}
	if strings.Contains(out, marker) {
		t.Errorf("a dropped frame's content reached the host's log:\n%s", out)
	}
}

// TestTheHostLogsNoFrameDropForValidTraffic is the control: the same exchange
// with no bad frame logs no invariant line.
func TestTheHostLogsNoFrameDropForValidTraffic(t *testing.T) {
	out := driveFrames(t, func(func(websocket.MessageType, []byte)) {})
	if strings.Contains(out, "mirror.frame_usable") {
		t.Errorf("valid traffic logged a frame drop:\n%s", out)
	}
}
