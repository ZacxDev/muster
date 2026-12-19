package api

import (
	"context"
	"io"
	"log"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// A mirror read (mirrorRead, umWatchFrom) waits for the host's watch
// (Mirror.WatchWindow) in its own goroutine. 🔴 IT MUST RETURN WHEN ITS
// CONTEXT ENDS, WHATEVER THE WATCH DOES. Both reads once left their wait loop
// only when the watch returned, so a watch that never returned — one that
// ignored its context, or one that PANICKED (safeGo recovered it and nothing
// was ever sent on the read's done channel) — hung the caller forever: a
// host officer's attention_ask blocked for the whole CI package timeout on a
// test mirror whose WatchWindow panicked (an unimplemented method of the
// embedded Mirror interface).

// stuckMirror is a host whose watch ignores its context: it blocks until the
// test ends.
type stuckMirror struct {
	Mirror
	release chan struct{}
}

func (m *stuckMirror) WatchWindow(context.Context, string, string, string, string, int64, func(mirror.Msg) error) error {
	<-m.release
	return nil
}

// panickingMirror is a host whose watch panics, as an unimplemented method of
// an embedded nil Mirror does.
type panickingMirror struct{ Mirror }

func (panickingMirror) WatchWindow(context.Context, string, string, string, string, int64, func(mirror.Msg) error) error {
	panic("watch panicked")
}

// mirrorReadBound is how long past its context's deadline a read may take:
// the grace it gives a watch to return, and scheduling slack.
const mirrorReadBound = mirrorWatchGrace + 2*time.Second

// withinBound runs read and fails the test (rather than hanging it) when it
// has not returned within deadline + mirrorReadBound.
func withinBound(t *testing.T, deadline time.Duration, read func(ctx context.Context)) time.Duration {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	start := time.Now()
	ret := make(chan struct{})
	go func() {
		defer close(ret)
		read(ctx)
	}()
	select {
	case <-ret:
		return time.Since(start)
	case <-time.After(deadline + mirrorReadBound):
		t.Fatalf("the read had not returned %v after its context's %v deadline", mirrorReadBound, deadline)
		return 0
	}
}

func TestAMirrorReadReturnsWhenItsWatchIgnoresItsContext(t *testing.T) {
	m := &stuckMirror{release: make(chan struct{})}
	t.Cleanup(func() { close(m.release) })
	s := &Server{logger: log.New(io.Discard, "", 0), ext: Extensions{Mirror: m}}
	e := mirror.SessionView{Host: "host-delta", Session: "work", Window: "@4"}
	const deadline = 300 * time.Millisecond

	t.Run("mirrorRead", func(t *testing.T) {
		var err error
		took := withinBound(t, deadline, func(ctx context.Context) { _, _, err = s.mirrorRead(ctx, e, "sid-one") })
		if err == nil {
			t.Fatalf("mirrorRead over a watch that never returned answered no error (took %v)", took)
		}
		// The read waited for its deadline, not just returned at once.
		if took < deadline {
			t.Fatalf("mirrorRead returned after %v, before its %v deadline", took, deadline)
		}
	})
	t.Run("umWatchFrom", func(t *testing.T) {
		var segs map[int64]*umSegment
		withinBound(t, deadline, func(ctx context.Context) {
			segs = s.umWatchFrom(ctx, e, "sid-one", 64, map[int64]bool{100: true}, 0)
		})
		if len(segs) != 0 {
			t.Fatalf("umWatchFrom over a silent watch read segments: %v", segs)
		}
	})
}

func TestAMirrorReadReturnsWhenItsWatchPanics(t *testing.T) {
	s := &Server{logger: log.New(io.Discard, "", 0), ext: Extensions{Mirror: panickingMirror{}}}
	e := mirror.SessionView{Host: "host-delta", Session: "work", Window: "@4"}
	// A long deadline: a panicked watch is known at once, not at the deadline.
	const deadline = 10 * time.Second

	t.Run("mirrorRead", func(t *testing.T) {
		var err error
		took := withinBound(t, deadline, func(ctx context.Context) { _, _, err = s.mirrorRead(ctx, e, "sid-one") })
		if err == nil || took > time.Second {
			t.Fatalf("mirrorRead over a panicking watch: err %v after %v; want an error at once", err, took)
		}
	})
	t.Run("umWatchFrom", func(t *testing.T) {
		took := withinBound(t, deadline, func(ctx context.Context) {
			s.umWatchFrom(ctx, e, "sid-one", 64, map[int64]bool{100: true}, 0)
		})
		if took > time.Second {
			t.Fatalf("umWatchFrom over a panicking watch took %v; want it at once", took)
		}
	})
}
