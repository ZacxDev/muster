package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// QUESTION WATCHES NEVER CROWD PEOPLE'S VIEWS OUT OF A HOST (mirror_ask_slots.go).
//
// slotMirror is a host that, like the real hub (mirror.Hub.WatchWindow),
// serves at most mirror.MaxWatchesPerHost transcript streams at once — the
// views', the scan's and the question watches' alike — and refuses the next
// with ErrTooManyWatches. It lists windows @1..@n of session "main", window @i
// running Claude session sess-i.
// ---------------------------------------------------------------------------

type slotMirror struct {
	*askMirror
	smu sync.Mutex
	// streams is every stream open now; asks those opened by muster's own
	// reads (authz.ViaAsk: the question watches and the scan), maxAsks the
	// most of those at once.
	streams, asks, maxAsks int
	refused                int
	// active is each window's open streams of muster's own now; starts its
	// streams of muster's own so far.
	active, starts map[string]int
	// transcript is each window's backfill; hang the windows whose reads
	// deliver nothing until they end (a slow scan read).
	transcript map[string][]cctranscript.Event
	hang       map[string]bool
}

func newSlotMirror(n int, waiting map[int]bool) *slotMirror {
	am := newAskMirror(true)
	var ws []mirror.Window
	for i := 1; i <= n; i++ {
		w := mirror.Window{Session: "main", ID: fmt.Sprintf("@%d", i), Index: i - 1, Active: i == 1, Claude: true,
			ClaudeSession: fmt.Sprintf("sess-%d", i)}
		if waiting[i] {
			w.Status = mirror.StatusWaiting
		}
		ws = append(ws, w)
	}
	am.fakeMirror.windows = ws
	return &slotMirror{askMirror: am, active: map[string]int{}, starts: map[string]int{},
		transcript: map[string][]cctranscript.Event{}, hang: map[string]bool{}}
}

func (m *slotMirror) WatchWindow(ctx context.Context, host, session, window, gen string, offset int64, out func(mirror.Msg) error) error {
	var i int
	if _, err := fmt.Sscanf(window, "@%d", &i); err != nil || m.fakeMirror.user(ctx) != 1 || host != "ws" || session != "main" {
		return mirror.ErrHostOffline
	}
	m.fakeMirror.mu.Lock()
	online := m.fakeMirror.online
	m.fakeMirror.mu.Unlock()
	if !online {
		return mirror.ErrHostOffline
	}
	p, _ := authz.From(ctx)
	ours := p.Via == authz.ViaAsk
	m.smu.Lock()
	if m.streams >= mirror.MaxWatchesPerHost {
		m.refused++
		m.smu.Unlock()
		return fmt.Errorf("%w (host %q)", mirror.ErrTooManyWatches, host)
	}
	m.streams++
	if ours {
		m.asks++
		m.maxAsks = max(m.maxAsks, m.asks)
		m.active[window]++
		m.starts[window]++
	}
	backfill := append([]cctranscript.Event(nil), m.transcript[window]...)
	hang := m.hang[window]
	m.smu.Unlock()
	defer func() {
		m.smu.Lock()
		m.streams--
		if ours {
			m.asks--
			m.active[window]--
		}
		m.smu.Unlock()
	}()
	if !hang {
		sid := fmt.Sprintf("sess-%d", i)
		if err := out(mirror.Msg{Type: mirror.TypeEvents, Gen: sid, Reset: true, Events: backfill}); err != nil {
			return err
		}
		if err := out(mirror.Msg{Type: mirror.TypeEvents, Gen: sid, PromptIndex: true}); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return nil
}

// ours is the streams of muster's own open now, and the most at once so far.
func (m *slotMirror) ours() (now, most int) {
	m.smu.Lock()
	defer m.smu.Unlock()
	return m.asks, m.maxAsks
}

// waitOurs waits until exactly n of muster's own streams are open.
func (m *slotMirror) waitOurs(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if now, _ := m.ours(); now == n {
			return
		}
		if time.Now().After(deadline) {
			now, most := m.ours()
			t.Fatalf("%d of muster's own streams open (at most %d at once), want %d", now, most, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// slotServer is a muster on a slotMirror of n windows (those in waiting
// listed waiting on the person).
func slotServer(t *testing.T, n int, waiting map[int]bool) (*slotMirror, *Server, *httptest.Server) {
	t.Helper()
	m := newSlotMirror(n, waiting)
	s, ts := mirrorServer(t, m, newFakeTerminal())
	s.askWatch.mu.Lock()
	s.askWatch.retry = 20 * time.Millisecond
	s.askWatch.mu.Unlock()
	fastScanRetry(s)
	t.Cleanup(s.EndStreams)
	return m, s, ts
}

// askIn registers an open AskUserQuestion in window @i's session, as its hook
// does.
func askIn(t *testing.T, ts *httptest.Server, i int) {
	t.Helper()
	if code := openAsk(t, ts, "mmt_ws", fmt.Sprintf("sess-%d", i), manyTool(i), gateInput(t)); code < 200 || code > 299 {
		t.Fatalf("the hook's registration in sess-%d: %d", i, code)
	}
}

// openView opens the owner's rendered view of window @i and reads until its
// first batch; it fails the test with the view's error frame if it is refused.
// The view stays open (holding its slot) until the test ends.
func openView(t *testing.T, s *Server, ts *httptest.Server, i int) {
	t.Helper()
	c, _, err := dialTerm(t, s, ts, ui.MirrorRef{Host: "ws", Session: "main", Window: fmt.Sprintf("@%d", i)}.ViewWSPath())
	if err != nil {
		t.Fatalf("dial the view of @%d: %v", i, err)
	}
	t.Cleanup(func() { c.CloseNow() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("the view of @%d: no batch: %v", i, err)
		}
		if typ != websocket.MessageText {
			continue
		}
		var f map[string]any
		_ = json.Unmarshal(data, &f)
		switch f["type"] {
		case "batch":
			return
		case "error":
			t.Fatalf("the view of @%d was refused: %s", i, strings.TrimSpace(string(data)))
		}
	}
}

// TestManyOpenQuestionsLeaveViewsTheirSlots: a host with more sessions waiting
// on questions than it has watch slots (here 9 of 8) — as right after a muster
// restart. Muster's question watches take at most 4 of the host's slots, so
// the owner can still open 4 views at once (and the questions stay watched in
// turn: TestQuestionWatchesTakeTurns).
func TestManyOpenQuestionsLeaveViewsTheirSlots(t *testing.T) {
	const sessions = 9
	m, s, ts := slotServer(t, sessions, nil) // none listed waiting: no scan reads
	for i := 1; i <= sessions; i++ {
		askIn(t, ts, i)
	}
	if got := len(s.Questions().Pending(1)); got != sessions {
		t.Fatalf("%d open questions, want %d", got, sessions)
	}
	// Let the watches settle on the slots they take.
	time.Sleep(300 * time.Millisecond)
	for i := 1; i <= 4; i++ {
		openView(t, s, ts, i)
	}
	if _, most := m.ours(); most > 4 {
		t.Fatalf("muster's question watches held %d of the host's %d slots at once, want at most 4", most, mirror.MaxWatchesPerHost)
	}
}
