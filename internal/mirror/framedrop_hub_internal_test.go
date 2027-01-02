package mirror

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
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/ZacxDev/muster/internal/metrics"
)

// lockedLog is a log destination the hub's goroutines and the test may share.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// frameDropMarker is written inside a frame the hub cannot use; it must never
// reach the log (a frame's content is terminal output or keystrokes).
const frameDropMarker = "FRAME-CONTENT-MUST-NOT-BE-LOGGED"

// TestTheHubCountsAndLogsEveryHostFrameItCannotUse is the invariant
// mirror.frame_usable on the server's side of the tunnel (framedrop.go): a
// REAL hub read loop, fed by a hand-driven host, gets a too-short data frame,
// two text frames that are not JSON and one of a type it does not handle. Each
// is counted under its own reason, the link stays up (a later sessions
// message still lands), and the log carries exactly ONE line per reason —
// naming the host, never the frame's content.
//
// Before the guard, each of these hit a bare `continue` in hub.go: nothing
// was counted and nothing logged.
func TestTheHubCountsAndLogsEveryHostFrameItCannotUse(t *testing.T) {
	logs := &lockedLog{}
	h := NewHub(log.New(logs, "", 0))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_ = h.ServeConn(r.Context(), 7, "frames", ws)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	write := func(typ websocket.MessageType, b []byte) {
		if err := ws.Write(ctx, typ, b); err != nil {
			t.Fatal(err)
		}
	}
	writeMsg := func(m Msg) {
		b, _ := json.Marshal(m)
		write(websocket.MessageText, b)
	}
	writeMsg(Msg{Type: TypeHello, Version: ProtocolVersion, Host: "frames", Sessions: []string{"main"}})
	if _, _, err := ws.Read(ctx); err != nil { // the welcome
		t.Fatal(err)
	}
	ws.CloseRead(ctx)
	eventuallyInternal(t, "the host online", func() bool { return h.Online(7, "frames", "main") })

	count := func(r FrameDrop) float64 {
		return testutil.ToFloat64(metrics.MirrorFramesDropped.WithLabelValues(string(r)))
	}
	short0, notJSON0, unknown0 := count(DropShortData), count(DropNotJSON), count(DropUnknownType)

	write(websocket.MessageBinary, []byte{0x01, 0x02}) // shorter than the stream-id header
	write(websocket.MessageText, []byte("{not json "+frameDropMarker))
	write(websocket.MessageText, []byte("also not json "+frameDropMarker))
	writeMsg(Msg{Type: "from-a-newer-host\x1b[2J", Sessions: []string{frameDropMarker}})
	// The read loop handles frames in order, so once this listing has landed
	// every frame above has been read — and the link survived them.
	writeMsg(Msg{Type: TypeSessions, Sessions: []string{"main", "second"}})
	eventuallyInternal(t, "the listing sent after the bad frames", func() bool { return h.Online(7, "frames", "second") })

	if got := count(DropShortData) - short0; got != 1 {
		t.Errorf("short_data counted %v, want 1", got)
	}
	if got := count(DropNotJSON) - notJSON0; got != 2 {
		t.Errorf("not_json counted %v, want 2 (every drop is counted, not just the first)", got)
	}
	if got := count(DropUnknownType) - unknown0; got != 1 {
		t.Errorf("unknown_type counted %v, want 1", got)
	}

	out := logs.String()
	for _, r := range []FrameDrop{DropShortData, DropNotJSON, DropUnknownType} {
		line := "invariant mirror.frame_usable violated: dropped a frame from host frames (owner 7) (" + string(r) + ":"
		if n := strings.Count(out, line); n != 1 {
			t.Errorf("%s: %d log lines naming the link and reason, want exactly 1 (the first drop is logged, the rest counted)\nlog:\n%s", r, n, out)
		}
	}
	if !strings.Contains(out, `type "from-a-newer-host?[2J"`) {
		t.Errorf("the unknown type is not logged, sanitised, beside its reason\nlog:\n%s", out)
	}
	if strings.Contains(out, frameDropMarker) || strings.Contains(out, "\x1b") {
		t.Errorf("a dropped frame's content (or a raw control character) reached the log:\n%s", out)
	}
}

// TestASameVersionHostSendsNoFrameTheHubDrops is the valid-traffic control:
// an ordinary listing produces no drop and no invariant line.
func TestASameVersionHostSendsNoFrameTheHubDrops(t *testing.T) {
	logs := &lockedLog{}
	h := NewHub(log.New(logs, "", 0))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_ = h.ServeConn(r.Context(), 8, "clean", ws)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	writeMsg := func(m Msg) {
		b, _ := json.Marshal(m)
		if err := ws.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}
	writeMsg(Msg{Type: TypeHello, Version: ProtocolVersion, Host: "clean", Sessions: []string{"main"}})
	if _, _, err := ws.Read(ctx); err != nil {
		t.Fatal(err)
	}
	ws.CloseRead(ctx)
	writeMsg(Msg{Type: TypeSessions, Sessions: []string{"main", "second"}})
	eventuallyInternal(t, "the listing", func() bool { return h.Online(8, "clean", "second") })
	if out := logs.String(); strings.Contains(out, "mirror.frame_usable") {
		t.Errorf("valid traffic logged a frame drop:\n%s", out)
	}
}

// TestSafeTypeCapsAndScrubsAPeersType pins the one peer-chosen field the drop
// log carries: printable only, at most maxLoggedType characters.
func TestSafeTypeCapsAndScrubsAPeersType(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"sessions", "sessions"},
		{"a\nb\x00c", "a?b?c"},
		{strings.Repeat("x", 40), strings.Repeat("x", maxLoggedType)},
		{"", ""},
	} {
		if got := safeType(c.in); got != c.want {
			t.Errorf("safeType(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
