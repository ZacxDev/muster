package mirror

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestACallerLeavingMidWriteLeavesTheSocketOpenAndFree: every request on a
// host shares its one socket, so the context of ONE request ending while its
// write is in progress must end that request only — not close the socket under
// every other terminal, watch and paste on the host, and not leave it locked
// (writeFrame).
//
// 🔴 "IN PROGRESS" IS A SIGNAL, AND THERE IS NO NETWORK: the socket is a
// heldSocket, which holds the write it was armed for until the test releases
// it, and plays coder/websocket's two rules that make the hazard — one writer
// at a time (a lock taken on the write's context), and a write whose context
// ends while it holds the socket closes the socket. The caller leaves only
// once the write has reported that it holds the socket. The one timer is a
// failure backstop (backstop), never what orders a step.
//
// Real coder/websocket over a real socket is
// TestATerminalClosedMidKeystrokeDoesNotHangUpTheHost's, below.
func TestACallerLeavingMidWriteLeavesTheSocketOpenAndFree(t *testing.T) {
	ws := newHeldSocket()
	ws.holdNext()
	caller, leave := context.WithCancel(context.Background())
	defer leave()
	wrote := make(chan error, 1)
	go func() { wrote <- writeFrame(caller, ws, websocket.MessageBinary, []byte("first")) }()

	select {
	case <-ws.entered:
	case err := <-wrote:
		t.Fatalf("instrument: the write finished (%v) before it held the socket", err)
	case <-backstop(t):
		t.Fatal("instrument: the write never reached the socket")
	}
	leave() // the caller leaves mid-write
	ws.release()

	select {
	case err := <-wrote:
		if err != nil {
			t.Fatalf("the write = %v, want it finished: its caller leaving must not end it", err)
		}
	case <-backstop(t):
		t.Fatal("the write never returned once the socket let it through")
	}
	if ws.wasClosed() {
		t.Fatal("the socket was closed when one caller left mid-write")
	}
	if !ws.free() {
		t.Fatal("the socket is still locked after the cancelled write returned")
	}

	// The next request still gets through.
	next := make(chan error, 1)
	go func() { next <- writeJSON(context.Background(), ws, Msg{Type: TypePaste, ID: 7}) }()
	select {
	case err := <-next:
		if err != nil {
			t.Fatalf("the next write on the socket: %v", err)
		}
	case <-backstop(t):
		t.Fatal("the next message never got through: the socket is still held by the caller that left")
	}
	got := ws.messages()
	if len(got) != 2 || string(got[0]) != "first" || !bytes.Contains(got[1], []byte(`"paste"`)) {
		t.Fatalf("the socket carried %q, want the held write then the paste", got)
	}

	// A caller that has already left sends nothing at all.
	if err := writeJSON(caller, ws, Msg{Type: TypePaste, ID: 8}); err == nil {
		t.Fatal("a caller whose context had ended still wrote")
	}
	if n := len(ws.messages()); n != 2 {
		t.Fatalf("the socket carried %d messages after a caller that had left wrote, want 2", n)
	}
}

// backstop is a failure deadline only: a step that never happens fails the
// test instead of hanging it. Nothing waits on it to order a step.
func backstop(t *testing.T) <-chan time.Time {
	t.Helper()
	tm := time.NewTimer(10 * time.Second)
	t.Cleanup(func() { tm.Stop() })
	return tm.C
}

// heldSocket is a host's socket as writeFrame sees it, in memory. Like
// coder/websocket it lets one write in at a time (lock, taken on the write's
// context) and closes when the context of a write that holds it ends. Armed
// (holdNext), the next write closes entered once it holds the socket and then
// waits for release.
type heldSocket struct {
	lock     chan struct{}
	mu       sync.Mutex
	armed    bool
	closed   bool
	got      [][]byte
	entered  chan struct{}
	released chan struct{}
	once     sync.Once
}

func newHeldSocket() *heldSocket {
	return &heldSocket{lock: make(chan struct{}, 1), entered: make(chan struct{}), released: make(chan struct{})}
}

func (s *heldSocket) holdNext() { s.mu.Lock(); s.armed = true; s.mu.Unlock() }
func (s *heldSocket) release()  { s.once.Do(func() { close(s.released) }) }

func (s *heldSocket) Write(ctx context.Context, _ websocket.MessageType, p []byte) error {
	select {
	case s.lock <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("failed to acquire lock: %w", ctx.Err())
	}
	defer func() { <-s.lock }()
	s.mu.Lock()
	held, closed := s.armed, s.closed
	s.armed = false
	s.mu.Unlock()
	if closed {
		return net.ErrClosed
	}
	if held {
		close(s.entered)
		<-s.released
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		// coder/websocket's setupWriteTimeout: the write's context ending
		// while the write holds the socket closes the connection.
		s.closed = true
		return fmt.Errorf("failed to write frame: %w", err)
	}
	s.got = append(s.got, append([]byte(nil), p...))
	return nil
}

func (s *heldSocket) wasClosed() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.closed }

func (s *heldSocket) messages() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte(nil), s.got...)
}

// free reports whether no write holds the socket now.
func (s *heldSocket) free() bool {
	select {
	case s.lock <- struct{}{}:
		<-s.lock
		return true
	default:
		return false
	}
}

// TestATerminalClosedMidKeystrokeDoesNotHangUpTheHost is the terminal's own
// path to writeFrame: AttachWindow types stdin on the attach's context, so the
// browser leaving while a keystroke frame is in progress cancels that write.
// It must end the terminal only — the host's connection stays, and the next
// caller (another attach) still reaches it.
//
// 🔴 "IN PROGRESS" IS A SIGNAL HERE, NEVER A WAIT. The hub's side of the
// socket is a gatedConn: armed once the host has read the terminal's open, the
// next write the hub makes — the keystroke frame, there being no other writer
// — reports that it has entered the socket and then blocks there. Only after
// that report does the browser leave, so the keystroke write is in progress
// when its context is cancelled on every run, whatever the load. (The first
// version waited 300ms for the write to get stuck behind a full socket; on a
// loaded two-core runner no keystroke had been written by then, and its own
// instrument check failed. Its sleep is gone with it.)
func TestATerminalClosedMidKeystrokeDoesNotHangUpTheHost(t *testing.T) {
	h := NewHub(log.New(io.Discard, "", 0))
	gate := newWriteGate()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_ = h.ServeConn(r.Context(), 1, "alpha", ws)
	}))
	srv.Listener = gatedListener{srv.Listener, gate}
	srv.Start()
	t.Cleanup(srv.Close)
	t.Cleanup(gate.open)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	host, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.CloseNow() })
	hello, _ := json.Marshal(Msg{Type: TypeHello, Version: ProtocolVersion, Host: "alpha", Sessions: []string{"main"}, Interactive: true})
	if err := host.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	if _, data, err := host.Read(ctx); err != nil || !bytes.Contains(data, []byte(TypeWelcome)) {
		t.Fatalf("welcome = %q, %v", data, err)
	}
	eventuallyInternal(t, "the host online", func() bool { return h.Online(1, "alpha", "main") })

	// An interactive terminal; the host reads its open.
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close(); _ = pr.Close() })
	actx, leave := context.WithCancel(ctx)
	attached := make(chan error, 1)
	go func() { attached <- h.AttachWindow(actx, 1, "alpha", "main", "", false, pr, io.Discard, nil) }()
	if m := readText(ctx, t, host); m.Type != TypeOpen {
		t.Fatalf("instrument: the host's first message after the welcome is %q, want the terminal's open", m.Type)
	}

	// The browser types a key; its frame enters the hub's socket and is held
	// there. Then the browser leaves, then the socket lets the frame through.
	gate.arm()
	go func() { _, _ = pw.Write([]byte("k")) }()
	select {
	case <-gate.entered:
	case err := <-attached:
		t.Fatalf("instrument: the attach ended before its keystroke reached the socket: %v", err)
	case <-ctx.Done():
		t.Fatal("instrument: the keystroke never reached the hub's socket")
	}
	leave() // the browser closes the terminal mid-keystroke
	gate.open()

	// The host reads the keystroke and the terminal's close, on a connection
	// that is still there.
	var got []byte
	for closed := false; !closed; {
		typ, data, err := host.Read(ctx)
		if err != nil {
			t.Fatalf("the host lost its connection when a terminal closed mid-keystroke (after %q): %v", got, err)
		}
		if typ == websocket.MessageBinary {
			_, p, derr := DecodeData(data)
			if derr != nil {
				t.Fatal(derr)
			}
			got = append(got, p...)
			continue
		}
		var m Msg
		_ = json.Unmarshal(data, &m)
		closed = m.Type == TypeClose
	}
	if string(got) != "k" {
		t.Fatalf("instrument: the host read keystrokes %q, want the one held mid-write (\"k\")", got)
	}
	if err := <-attached; err != nil {
		t.Fatalf("the attach = %v, want nil (the browser left)", err)
	}

	// The next caller still reaches the host.
	if !h.Online(1, "alpha", "main") {
		t.Fatal("the host is offline after one of its terminals closed")
	}
	nctx, ncancel := context.WithCancel(ctx)
	defer ncancel()
	go func() { _ = h.AttachWindow(nctx, 1, "alpha", "main", "", true, strings.NewReader(""), io.Discard, nil) }()
	for {
		m, err := readMsg(ctx, host)
		if err != nil {
			t.Fatalf("the next attach never reached the host: %v", err)
		}
		if m.Type == TypeOpen {
			break
		}
	}
	if gate.wasClosed() {
		t.Fatal("the hub closed the host's socket when a terminal closed mid-keystroke")
	}
}

// readMsg reads the host's next text message (binary frames are skipped).
func readMsg(ctx context.Context, ws *websocket.Conn) (Msg, error) {
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			return Msg{}, err
		}
		if typ != websocket.MessageText {
			continue
		}
		var m Msg
		_ = json.Unmarshal(data, &m)
		return m, nil
	}
}

func readText(ctx context.Context, t *testing.T, ws *websocket.Conn) Msg {
	t.Helper()
	m, err := readMsg(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// writeGate holds the hub's next socket write once armed: entered is closed
// when that write reaches the socket, which then blocks until open — or until
// the socket is closed, as a real one stuck mid-write would be.
type writeGate struct {
	mu       sync.Mutex
	armed    bool
	entered  chan struct{}
	release  chan struct{}
	closed   chan struct{}
	opened   sync.Once
	shutDown sync.Once
}

func newWriteGate() *writeGate {
	return &writeGate{entered: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
}

func (g *writeGate) arm()  { g.mu.Lock(); g.armed = true; g.mu.Unlock() }
func (g *writeGate) open() { g.opened.Do(func() { close(g.release) }) }
func (g *writeGate) wasClosed() bool {
	select {
	case <-g.closed:
		return true
	default:
		return false
	}
}

type gatedListener struct {
	net.Listener
	g *writeGate
}

func (l gatedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &gatedConn{Conn: c, g: l.g}, nil
}

type gatedConn struct {
	net.Conn
	g *writeGate
}

func (c *gatedConn) Write(p []byte) (int, error) {
	c.g.mu.Lock()
	held := c.g.armed
	c.g.armed = false
	c.g.mu.Unlock()
	if held {
		close(c.g.entered)
		select {
		case <-c.g.release:
		case <-c.g.closed:
			return 0, net.ErrClosed
		}
	}
	return c.Conn.Write(p)
}

func (c *gatedConn) Close() error {
	c.g.shutDown.Do(func() { close(c.g.closed) })
	return c.Conn.Close()
}
