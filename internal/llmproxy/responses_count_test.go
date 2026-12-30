package llmproxy

import (
	"net/http"
	"sync"
	"testing"
	"time"
)

func (r *responsesRig) counted() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.counts)
}

// 🔴 AT A LIMIT NOTHING IS SENT, not even to be counted.
func TestARequestOverTheLimitIsNotEvenCounted(t *testing.T) {
	r := newResponsesRig(t, 0.0001, func(w http.ResponseWriter, _ *http.Request) { writeEvents(w, ended("completed", "")) })
	r.count = 10
	if st, out := r.post(t, hello); st != 400 {
		t.Fatalf("%d %s", st, out)
	}
	if r.counted() != 0 || len(r.bodies) != 0 {
		t.Errorf("sent %d to be counted and %d to be answered", r.counted(), len(r.bodies))
	}
}

// A count that keeps failing is not asked for on every request, and is tried again later.
func TestCountingIsPausedWhenItKeepsFailing(t *testing.T) {
	r := newResponsesRig(t, 1000, func(w http.ResponseWriter, _ *http.Request) { writeEvents(w, ended("completed", "")) })
	post := func(n int) {
		t.Helper()
		for range n {
			if st, out := r.post(t, hello); st != 200 {
				t.Fatalf("%d %s", st, out)
			}
		}
	}
	post(6)
	if got := r.counted(); got != 3 {
		t.Fatalf("with no count to be had, 6 requests asked for %d, want 3", got)
	}
	r.passes(4 * time.Minute)
	post(2)
	if got := r.counted(); got != 3 {
		t.Fatalf("during the pause %d were asked for, want 3", got)
	}
	r.passes(2 * time.Minute)
	post(3)
	if got := r.counted(); got != 4 {
		t.Fatalf("after the pause %d were asked for, want one more, 4", got)
	}
	r.passes(6 * time.Minute)
	r.count = 10
	post(3)
	if got := r.counted(); got != 7 {
		t.Errorf("once it works again %d were asked for, want 7", got)
	}
}

func TestOneAgentsCountsAreBounded(t *testing.T) {
	r := newResponsesRig(t, 1000, func(w http.ResponseWriter, _ *http.Request) { writeEvents(w, ended("completed", "")) })
	r.count = 10
	for range 63 {
		if st, out := r.post(t, hello); st != 200 {
			t.Fatalf("%d %s", st, out)
		}
	}
	if got := r.counted(); got != 60 {
		t.Errorf("63 requests in a minute had %d counted, want 60", got)
	}
	r.passes(time.Minute)
	r.post(t, hello)
	if got := r.counted(); got != 61 {
		t.Errorf("the next minute: %d, want 61", got)
	}

	r = newResponsesRig(t, 1000, func(w http.ResponseWriter, _ *http.Request) { writeEvents(w, ended("completed", "")) })
	r.count, r.countHold = 10, make(chan struct{})
	var wg sync.WaitGroup
	for range 9 {
		wg.Go(func() { r.post(t, hello) })
	}
	// The five over the bound are answered while the four are still being counted.
	for end := time.Now().Add(5 * time.Second); r.answered() < 5 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	if c, a := r.counted(), r.answered(); c != 4 || a != 5 {
		t.Errorf("9 at once: %d being counted and %d answered, want 4 and 5", c, a)
	}
	close(r.countHold)
	wg.Wait()
}

func TestACountItsCallerLeftIsNoFailure(t *testing.T) {
	var g countGate
	now := time.Date(2031, 3, 14, 9, 0, 0, 0, time.UTC)
	for range 5 {
		if err := g.enter(7, now); err != nil {
			t.Fatal(err)
		}
		g.done(7, now, countLeft)
	}
	for range 3 {
		if err := g.enter(7, now); err != nil {
			t.Fatal(err)
		}
		g.done(7, now, countFailed)
	}
	if g.enter(7, now) != errCountsPaused || g.enter(8, now) != nil {
		t.Error("the pause is not the one agent's")
	}
}
