package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/hqtest"
)

// ---------------------------------------------------------------------------
// A HOLD ENDED WITH A REQUEST STILL IN FLIGHT: the instance acts on a
// response (completes its item) before the provider has closed that
// request's stream, and the proxy books a request only then. The hold's cost
// is not known whole at its end; its report waits, in the background and
// bounded, for the request to be booked, and then carries it.
// ---------------------------------------------------------------------------

// llmInFlight starts one request through the proxy's route as agent a,
// answered at cost once the provider's stall returns: started is closed when
// the provider has the request (the proxy admitted it: it is in flight on
// a's hold), and the request's status arrives on the returned channel.
func (r *itemCostRig) llmInFlight(a agents.Agent, cost float64, release <-chan struct{}) (started <-chan struct{}, status <-chan int) {
	st, code := make(chan struct{}), make(chan int, 1)
	r.up.stallNext(func() {
		close(st)
		<-release
	})
	r.up.queue(cost)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/llm/v1/messages?beta=true", strings.NewReader(llmClientBody))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.WithValue(req.Context(), agentCtxKey{}, a))
		w := httptest.NewRecorder()
		r.s.serveLLMMessages(w, req)
		code <- w.Code
	}()
	return st, code
}

// toolNow calls tool name as agent a and fails unless it answers within 3 s
// (and without a tool error): a hold-cost report never holds the tool up.
func (r *itemCostRig) toolNow(t *testing.T, a agents.Agent, name, args string) {
	t.Helper()
	out := make(chan string, 1)
	go func() { out <- r.s.dispatchAgentTool(context.Background(), a, name, args) }()
	select {
	case o := <-out:
		if isToolErr(o) {
			t.Fatalf("%s as %s: %s", name, a.Name, o)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("%s as %s did not answer within 3s: the hold-cost report must wait in the background, never on the tool", name, a.Name)
	}
}

// TestAHoldEndedWithARequestInFlightReportsItOnceBooked: r1 claims the item;
// request 1 (0.0107) is booked; request 2 (0.4993) is admitted and still
// streaming when r1 completes the item. The complete answers at once, and so
// does r1's next claim; 50 ms later the provider closes request 2's stream
// and it is booked. HQ then records r1's hold as attempt 1 = 0.51 (both
// requests), and the item costs 0.51 — no omitted line.
//
// Red before the wait: the hold ended "inflight" and was omitted, so HQ
// recorded no hold and the item showed no cost.
func TestAHoldEndedWithARequestInFlightReportsItOnceBooked(t *testing.T) {
	r := newItemCostRig(t)
	r1 := r.agent(t, costRoutine+"1")
	item := r.hq.AddTieredItem(costOff, "web.check", "node-late-book", officers.TierRoutine)
	next := r.hq.AddTieredItem(costOff, "web.check", "node-next", officers.TierRoutine)
	r.claim(t, r1, item)
	r.llm(t, r1, 0.0107)

	release := make(chan struct{})
	started, status := r.llmInFlight(r1, 0.4993, release)
	<-started
	r.toolNow(t, r1, officers.ToolComplete, `{"item_id":"`+item+`","outcome":"done","summary":"checked"}`)
	r.toolNow(t, r1, officers.ToolClaim, `{"item_id":"`+next+`"}`)
	time.Sleep(50 * time.Millisecond)
	close(release)
	if code := <-status; code != http.StatusOK {
		t.Fatalf("request 2: %d", code)
	}
	t0 := time.Now()
	r.s.flushHoldCosts()
	if took := time.Since(t0); took > 2*time.Second {
		t.Errorf("the report was sent %v after the late booking, want at once: the wait must end when the request books, not at its %v deadline",
			took, holdCostInFlightWait)
	}

	if got := holdCostsOf(r.hq, item); len(got) != 1 ||
		got[0] != (hqtest.HoldCostCall{Item: item, Attempt: 1, Instance: r1.Name, USD: 0.51, From: officers.CostFromLLMProxy}) {
		t.Errorf("a hold ended with a request in flight that booked 50ms later: HQ recorded holds %+v, want r1's 0.51 (0.0107 + the late 0.4993) as attempt 1", got)
	}
	wantCost(t, r.hq, item, 0.51)
	if strings.Contains(r.logs.String(), "hold cost omitted officer="+costOff+" instance="+r1.Name+" item="+item+" ") {
		t.Errorf("the hold's cost was reported, yet an omitted line was written; logs:\n%s", r.logs)
	}
}

// TestAHoldWhoseOnlyRequestIsInFlightReportsItOnceBooked: r1 claims the item
// and its first and only request (0.4993) is still streaming when r1
// releases it — claim and release in one model step, so nothing is booked
// yet. 50 ms later the request is booked. HQ records r1's hold as attempt 1
// = 0.4993, and no omitted line is written.
//
// Red when a hold with no BOOKED request is classified no_requests even with
// one in flight: its end keeps no handle, nothing waits, and the late
// booking is lost (HQ records nothing, the log says reason=no_requests).
func TestAHoldWhoseOnlyRequestIsInFlightReportsItOnceBooked(t *testing.T) {
	r := newItemCostRig(t)
	r1 := r.agent(t, costRoutine+"1")
	item := r.hq.AddTieredItem(costOff, "web.check", "node-only-inflight", officers.TierRoutine)
	r.claim(t, r1, item)

	release := make(chan struct{})
	started, status := r.llmInFlight(r1, 0.4993, release)
	<-started
	r.toolNow(t, r1, officers.ToolRelease, `{"item_id":"`+item+`"}`)
	time.Sleep(50 * time.Millisecond)
	close(release)
	if code := <-status; code != http.StatusOK {
		t.Fatalf("the request: %d", code)
	}
	r.s.flushHoldCosts()

	if got := holdCostsOf(r.hq, item); len(got) != 1 ||
		got[0] != (hqtest.HoldCostCall{Item: item, Attempt: 1, Instance: r1.Name, USD: 0.4993, From: officers.CostFromLLMProxy}) {
		t.Errorf("a hold whose only request was in flight at its end and booked 50ms later: HQ recorded holds %+v, want r1's 0.4993 as attempt 1", got)
	}
	if strings.Contains(r.logs.String(), "hold cost omitted officer="+costOff+" instance="+r1.Name+" item="+item+" ") {
		t.Errorf("the hold's cost was reported, yet an omitted line was written; logs:\n%s", r.logs)
	}
}

// TestAHoldWhoseRequestNeverBooksInTimeIsOmittedOnce: as in
// TestAHoldEndedWithARequestInFlightReportsItOnceBooked, but the
// request is still in flight when the wait (200 ms here) runs out. The hold
// is omitted, as before the wait — one line, reason=inflight — HQ records
// nothing, and the report's goroutine has ended (the flush returns, no
// report still counted as running) though the request is still streaming.
// The request then books; nothing more is sent or logged.
func TestAHoldWhoseRequestNeverBooksInTimeIsOmittedOnce(t *testing.T) {
	r := newItemCostRig(t)
	r.s.holdCostSends.wait = 200 * time.Millisecond
	r1 := r.agent(t, costRoutine+"1")
	item := r.hq.AddTieredItem(costOff, "web.check", "node-never-books", officers.TierRoutine)
	r.claim(t, r1, item)
	r.llm(t, r1, 0.0107)

	release := make(chan struct{})
	started, status := r.llmInFlight(r1, 0.4993, release)
	<-started
	r.toolNow(t, r1, officers.ToolComplete, `{"item_id":"`+item+`","outcome":"done","summary":"checked"}`)
	t0 := time.Now()
	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		r.s.flushHoldCosts()
	}()
	select {
	case <-flushed:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the hold-cost report outlived its 200ms wait by 5s: it must give up at the deadline")
	}
	if took := time.Since(t0); took < 150*time.Millisecond {
		t.Errorf("the report gave up after %v, want it to wait about 200ms for the request", took)
	}
	if n := r.s.holdCostSends.n.Load(); n != 0 {
		t.Errorf("after the flush %d hold-cost reports still count as running, want 0", n)
	}
	want := "officers: hold cost omitted officer=" + costOff + " instance=" + r1.Name + " item=" + item + " attempt=1 reason=inflight\n"
	if n := strings.Count(r.logs.String(), want); n != 1 {
		t.Errorf("the omitted line %q appears %d times, want once; logs:\n%s", want, n, r.logs)
	}
	if got := holdCostsOf(r.hq, item); len(got) != 0 {
		t.Errorf("a hold whose request was still in flight at the deadline: HQ recorded %+v, want nothing (never a partial sum)", got)
	}

	close(release)
	if code := <-status; code != http.StatusOK {
		t.Fatalf("request 2: %d", code)
	}
	r.s.flushHoldCosts()
	if got := holdCostsOf(r.hq, item); len(got) != 0 {
		t.Errorf("after the late booking: HQ recorded %+v, want nothing (the hold was already omitted)", got)
	}
	if n := strings.Count(r.logs.String(), want); n != 1 {
		t.Errorf("after the late booking the omitted line appears %d times, want once", n)
	}
}
