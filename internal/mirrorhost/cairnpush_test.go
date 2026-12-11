package mirrorhost

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE HOST'S ARC PUSH (cairnpush.go) against a fake Cairn client: a window is
// read when it first shows a session and on the timer, one read at a time;
// the whole map is sent only when it changed; the cache outlives the
// connection, so a reconnect re-reads nothing it holds.

const (
	pushSIDA = "bb00000a-0000-4000-8000-00000000000a"
	pushSIDB = "bb00000b-0000-4000-8000-00000000000b"
	pushSIDC = "bb00000c-0000-4000-8000-00000000000c"
)

// pushRig is an arcPusher over a fake client whose reads are counted per
// session, with the most reads ever in flight at once.
type pushRig struct {
	mu        sync.Mutex
	reads     map[string]int
	inFlight  int
	maxFlight int
	sent      []mirror.Msg
	sendErr   error
	clock     int64
}

func (r *pushRig) read(ctx context.Context, sid, cwd string) mirror.CairnArc {
	r.mu.Lock()
	r.reads[sid]++
	r.inFlight++
	r.maxFlight = max(r.maxFlight, r.inFlight)
	r.mu.Unlock()
	time.Sleep(2 * time.Millisecond) // a read takes time, so an overlap would show
	r.mu.Lock()
	r.inFlight--
	r.mu.Unlock()
	if !strings.HasPrefix(cwd, "/work/@") || strings.HasSuffix(cwd, deletedSuffix) {
		return mirror.CairnArc{Status: mirror.CairnError, Detail: "wrong cwd " + cwd}
	}
	if sid == pushSIDB {
		return mirror.CairnArc{Status: mirror.CairnNoArc}
	}
	return mirror.CairnArc{Status: mirror.CairnFound, Arcs: []mirror.CairnArcItem{{Home: "alpha", Slug: "arc-" + sid[:8], Role: "wrote",
		NextSteps: []string{"never pushed"}}, {Home: "alpha", Slug: "second"}}}
}

func (r *pushRig) send(m mirror.Msg) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sendErr != nil {
		return r.sendErr
	}
	r.sent = append(r.sent, m)
	return nil
}

func (r *pushRig) snapshot() (map[string]int, []mirror.Msg, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reads := map[string]int{}
	for k, v := range r.reads {
		reads[k] = v
	}
	return reads, append([]mirror.Msg(nil), r.sent...), r.maxFlight
}

func newPushRig(cache *arcCache, every time.Duration) (*pushRig, *arcPusher) {
	r := &pushRig{reads: map[string]int{}}
	p := &arcPusher{read: r.read, cwd: func(_ context.Context, _, window string) string { return "/work/" + window + deletedSuffix },
		send: r.send, cache: cache, every: every, readTimeout: time.Second,
		now: func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); r.clock += 1000; return time.UnixMilli(r.clock) }}
	return r, p
}

func pushListing() []mirror.Window {
	return mirror.NormalizeWindows([]mirror.Window{
		{Session: "work", ID: "@1", Index: 1, Active: true, Claude: true, ClaudeSession: pushSIDA},
		{Session: "work", ID: "@2", Index: 2, Claude: true, ClaudeSession: pushSIDB},
		{Session: "work", ID: "@3", Index: 3, Command: "zsh"},
	}, 0)
}

// TestTheArcPushReadsNewWindowsAndTheTimerOneAtATime: the first listing's two
// Claude windows are read once each (the shell is not), and ONE message names
// both — the found arc trimmed to a fleet line's fields, its count, the
// no-arc as no-arc; a listing adding a window reads THAT window only; a quiet
// listing reads nothing and sends nothing; the timer reads every window
// again; and no two reads ever overlap.
func TestTheArcPushReadsNewWindowsAndTheTimerOneAtATime(t *testing.T) {
	r, p := newPushRig(&arcCache{}, time.Hour)
	ws := make(chan []mirror.Window, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.run(ctx, pushListing(), ws)

	waitUntil(t, "the first push", func() bool { _, sent, _ := r.snapshot(); return len(sent) == 1 })
	reads, sent, _ := r.snapshot()
	if reads[pushSIDA] != 1 || reads[pushSIDB] != 1 || len(reads) != 2 {
		t.Fatalf("first reads %v, want one each of the two Claude windows", reads)
	}
	m := sent[0]
	if m.Type != mirror.TypeCairnArcs || len(m.CairnArcs) != 2 {
		t.Fatalf("first push %+v", m)
	}
	a := m.CairnArcs["@1"]
	if a.Session != pushSIDA || a.Count != 2 || a.Arc.Status != mirror.CairnFound || len(a.Arc.Arcs) != 1 ||
		len(a.Arc.Arcs[0].NextSteps) != 0 || a.Arc.ReadAt == 0 {
		t.Fatalf("@1 %+v", a)
	}
	if b := m.CairnArcs["@2"]; b.Session != pushSIDB || b.Arc.Status != mirror.CairnNoArc || b.Count != 0 {
		t.Fatalf("@2 %+v", b)
	}

	// A new window: only it is read.
	more := append(pushListing(), mirror.Window{Session: "work", ID: "@4", Index: 4, Claude: true, ClaudeSession: pushSIDC})
	ws <- mirror.NormalizeWindows(more, 0)
	waitUntil(t, "the second push", func() bool { _, sent, _ := r.snapshot(); return len(sent) == 2 })
	reads, sent, _ = r.snapshot()
	if reads[pushSIDA] != 1 || reads[pushSIDB] != 1 || reads[pushSIDC] != 1 || len(sent[1].CairnArcs) != 3 {
		t.Fatalf("after a new window: reads %v, push %+v", reads, sent[1].CairnArcs)
	}

	// The same listing again: no read, no message.
	ws <- mirror.NormalizeWindows(more, 0)
	time.Sleep(50 * time.Millisecond)
	if reads2, sent2, _ := r.snapshot(); len(sent2) != 2 || reads2[pushSIDC] != 1 {
		t.Fatalf("a quiet listing read %v and sent %d", reads2, len(sent2))
	}

	// The timer: every window read again, one at a time.
	cancel()
	r2, p2 := newPushRig(p.cache, 20*time.Millisecond)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go p2.run(ctx2, mirror.NormalizeWindows(more, 0), make(chan []mirror.Window))
	waitUntil(t, "a timed round", func() bool {
		reads, _, _ := r2.snapshot()
		return reads[pushSIDA] >= 1 && reads[pushSIDB] >= 1 && reads[pushSIDC] >= 1
	})
	cancel2()
	_, _, flight := r2.snapshot()
	_, _, flight1 := r.snapshot()
	if flight != 1 || flight1 != 1 {
		t.Fatalf("at most %d / %d reads ran at once, want 1", flight1, flight)
	}
}

// TestAReconnectSendsTheCachedArcsAndReadsNothingItHolds: a second connection
// with the same cache sends the cached map at once — before, and without, any
// read — and a window whose session changed is read again.
func TestAReconnectSendsTheCachedArcsAndReadsNothingItHolds(t *testing.T) {
	cache := &arcCache{}
	r1, p1 := newPushRig(cache, time.Hour)
	ctx1, cancel1 := context.WithCancel(context.Background())
	go p1.run(ctx1, pushListing(), make(chan []mirror.Window))
	waitUntil(t, "the first connection's push", func() bool { _, sent, _ := r1.snapshot(); return len(sent) == 1 })
	cancel1()

	r2, p2 := newPushRig(cache, time.Hour)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go p2.run(ctx2, pushListing(), make(chan []mirror.Window))
	waitUntil(t, "the reconnect's push", func() bool { _, sent, _ := r2.snapshot(); return len(sent) == 1 })
	time.Sleep(30 * time.Millisecond)
	reads, sent, _ := r2.snapshot()
	if len(reads) != 0 || len(sent) != 1 || len(sent[0].CairnArcs) != 2 {
		t.Fatalf("reconnect: reads %v, %d pushes (%+v), want the cache sent and nothing read", reads, len(sent), sent)
	}

	// @1 now runs another session: read again, the rest kept.
	ws := pushListing()
	ws[0].ClaudeSession = pushSIDC
	r3, p3 := newPushRig(cache, time.Hour)
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	go p3.run(ctx3, ws, make(chan []mirror.Window))
	waitUntil(t, "the moved window's push", func() bool {
		_, sent, _ := r3.snapshot()
		return len(sent) == 2
	})
	reads, sent, _ = r3.snapshot()
	if reads[pushSIDC] != 1 || reads[pushSIDB] != 0 || sent[1].CairnArcs["@1"].Session != pushSIDC {
		t.Fatalf("after @1 moved: reads %v, push %+v", reads, sent[1].CairnArcs)
	}
	// The first push of this connection held @2's cached entry only: @1's
	// cached one was read for a session it no longer runs.
	if _, ok := sent[0].CairnArcs["@1"]; ok || len(sent[0].CairnArcs) != 1 {
		t.Fatalf("the moved window's stale entry was sent: %+v", sent[0].CairnArcs)
	}
}

// TestTheArcPushStopsOnAFailedSend: a send that fails ends the pusher (the
// connection is gone), and nothing is read after it.
func TestTheArcPushStopsOnAFailedSend(t *testing.T) {
	r, p := newPushRig(&arcCache{}, time.Millisecond)
	r.sendErr = errors.New("closed")
	done := make(chan struct{})
	go func() { p.run(context.Background(), pushListing(), make(chan []mirror.Window)); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the pusher outlived a failed send")
	}
}

// TestNoClaudeWindowSendsNothing: a host with no Claude Code window reads
// nothing and sends nothing — not even an empty map.
func TestNoClaudeWindowSendsNothing(t *testing.T) {
	r, p := newPushRig(&arcCache{}, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.run(ctx, mirror.NormalizeWindows([]mirror.Window{{Session: "work", ID: "@3", Command: "zsh"}}, 0), make(chan []mirror.Window))
	time.Sleep(50 * time.Millisecond)
	if reads, sent, _ := r.snapshot(); len(reads) != 0 || len(sent) != 0 {
		t.Fatalf("reads %v, sent %v", reads, sent)
	}
}
