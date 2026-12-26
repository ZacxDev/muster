package api

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestASlowFeedReadNeverHandsOutAnOlderSnapshot: a read that takes longer
// than the debounce, overlapped by the next wake's read, never leaves its
// stream on the OLDER snapshot, and a recheck made during a read is on the
// snapshot that read produces.
//
// 🔴 REGRESSION TEST (audit round 2, #1556 🟡2): two reads could run at once,
// the slow first one landing last (data going backwards), and each took
// the generation before reading (a recheck during it lost).
func TestASlowFeedReadNeverHandsOutAnOlderSnapshot(t *testing.T) {
	old := pageLiveDebounce
	pageLiveDebounce = 20 * time.Millisecond
	t.Cleanup(func() { pageLiveDebounce = old })
	var calls atomic.Int32
	release := make(chan struct{})
	read := func() liveSnap {
		n := calls.Add(1)
		if n == 1 {
			<-release // the first read is slow
		}
		return liveSnap{version: int(n), ok: true}
	}
	var p pageLive
	snaps, leave, ok := p.subscribe(7, []string{"k"}, []int{5}, read)
	if !ok {
		t.Fatal("subscribe refused")
	}
	defer leave()
	p.wake(7)
	time.Sleep(5 * pageLiveDebounce) // the first read has started, and waits
	p.recheck(7)                     // a link revoked during it; and the next read
	time.Sleep(5 * pageLiveDebounce)
	close(release)
	var last, first liveSnap
	deadline := time.After(2 * time.Second)
	for last.version != 2 {
		select {
		case last = <-snaps:
			if first.version == 0 {
				first = last
			}
		case <-deadline:
			t.Fatalf("the newest snapshot never arrived (last %+v)", last)
		}
	}
	// Nothing older follows it.
	select {
	case s := <-snaps:
		t.Fatalf("an older snapshot after the newest: %+v", s)
	case <-time.After(10 * pageLiveDebounce):
	}
	if first.version == 1 && first.gen != 1 {
		t.Errorf("the slow read's snapshot misses the recheck made during it: gen %d", first.gen)
	}
	if last.gen != 1 {
		t.Errorf("the recheck made during a read is not on the snapshots after it: gen %d", last.gen)
	}
}
