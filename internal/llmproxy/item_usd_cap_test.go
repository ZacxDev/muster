package llmproxy

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/ZacxDev/muster/internal/metrics"
)

// ---------------------------------------------------------------------------
// max_usd_per_item: the USD a pool may book on ONE item, summed over every
// hold of it this process has seen. A re-claimed item (its lease lapsed, or
// another instance claimed it) carries its spend into the new hold, so a
// re-claim never gets a fresh allowance.
//
// Fixture: every request costs $0.40 and the cap is $1.00, so two requests
// ($0.80) are under it and a third crosses it ($1.20): no total lands on the
// boundary.
// ---------------------------------------------------------------------------

// TestTheItemUSDCapCountsEveryHoldOfTheItem: instance 1 spends $0.80 on
// item-a, its lease lapses (a wake-loop read shows it holding nothing), and
// it claims item-a again (HQ's attempt 2): its first request there is
// admitted ($0.80 < $1.00), its next is refused with refused_item_usd_cap,
// not sent and not booked. Another instance's claim of item-a is refused too;
// item-b, and a turn holding no item, are not.
func TestTheItemUSDCapCountsEveryHoldOfTheItem(t *testing.T) {
	const officer = "items:usd-cap"
	r := newRig(t, officer, streamOK(0.40))
	r.set(func(c *Caller) { c.MaxUSDPerItem = 1.00 })
	post := func(want int, what string) string {
		t.Helper()
		resp, body := r.post(t)
		if resp.StatusCode != want {
			t.Fatalf("%s: %d %s, want %d", what, resp.StatusCode, body, want)
		}
		return body
	}
	r.p.ClaimedAttempt(officer, "routine", 1, "item-a", 1)
	post(http.StatusOK, "hold 1, request 1")
	post(http.StatusOK, "hold 1, request 2")
	// The lease lapsed: HQ shows instance 1 holding nothing; hold 1 ended.
	r.p.Sync(officer, "routine", map[int][]string{}, time.Now())
	r.p.ClaimedAttempt(officer, "routine", 1, "item-a", 2)
	post(http.StatusOK, "hold 2, request 1 ($0.80 booked on the item before it)")
	body := post(http.StatusBadRequest, "hold 2, request 2 ($1.20 booked on the item)")
	for _, want := range []string{"item item-a", "max_usd_per_item", "$1.00", "Stop here"} {
		if !strings.Contains(body, want) {
			t.Errorf("the refusal does not say %q: %s", want, body)
		}
	}
	if got := r.up.count(); got != 3 {
		t.Fatalf("the provider got %d requests, want 3 (the refused one is not sent)", got)
	}
	if got := len(r.store.bookings()); got != 3 {
		t.Fatalf("%d requests booked, want 3 (a refused request books nothing)", got)
	}
	if got := testutil.ToFloat64(metrics.OfficerLLMRequests.WithLabelValues(officer, "r1", "refused_item_usd_cap")); got != 1 {
		t.Errorf("refused_item_usd_cap = %v, want 1", got)
	}
	if got := r.audits(); got[len(got)-1].Result != "refused_item_usd_cap" || got[len(got)-1].Item != "item-a" {
		t.Errorf("the last audit record is %+v, want refused_item_usd_cap on item-a", got[len(got)-1])
	}

	// Another instance of the same pool claims item-a: the item's spend is
	// the pool's, not the instance's.
	r.p.Ended(officer, "routine", 1, "item-a")
	r.p.ClaimedAttempt(officer, "routine", 2, "item-a", 3)
	r.set(func(c *Caller) { c.Instance, c.InstanceLabel = 2, "r2" })
	post(http.StatusBadRequest, "another instance's hold of the capped item")

	// A different item is not refused.
	r.p.ClaimedAttempt(officer, "routine", 2, "item-b", 1)
	post(http.StatusOK, "item-b, request 1")
	// A turn holding no item is not refused by an item's cap.
	r.p.Ended(officer, "routine", 2, "item-b")
	post(http.StatusOK, "a turn holding no item")
}

// TestTheItemUSDCapIsThePoolsOwn: the judgement pool's spend on an item does
// not count against the routine pool's cap on the same item id.
func TestTheItemUSDCapIsThePoolsOwn(t *testing.T) {
	const officer = "items:usd-cap-pools"
	r := newRig(t, officer, streamOK(0.40))
	r.set(func(c *Caller) { c.MaxUSDPerItem = 1.00; c.Pool, c.InstanceLabel = "judgement", "1" })
	r.p.ClaimedAttempt(officer, "judgement", 1, "item-a", 1)
	for i := 0; i < 3; i++ {
		r.post(t)
	}
	r.set(func(c *Caller) { c.Pool, c.InstanceLabel = "routine", "r1" })
	r.p.ClaimedAttempt(officer, "routine", 1, "item-a", 2)
	if resp, body := r.post(t); resp.StatusCode != http.StatusOK {
		t.Fatalf("the routine pool's first request on an item the judgement pool spent $1.20 on: %d %s", resp.StatusCode, body)
	}
}

// TestNoItemUSDCapLeavesAnItemUnbounded is an INVARIANT GUARD (green on the
// base too): with no max_usd_per_item, five requests ($2.00) on one item,
// over two holds, are all sent.
func TestNoItemUSDCapLeavesAnItemUnbounded(t *testing.T) {
	const officer = "items:usd-nocap"
	r := newRig(t, officer, streamOK(0.40))
	r.p.ClaimedAttempt(officer, "routine", 1, "item-a", 1)
	for i := 0; i < 5; i++ {
		if i == 3 {
			r.p.ClaimedAttempt(officer, "routine", 1, "item-a", 2)
		}
		if resp, body := r.post(t); resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d with no per-item USD cap: %d %s", i+1, resp.StatusCode, body)
		}
	}
}

// TestAnItemsUSDIsForgottenAfterTwoDaysUntouched: the per-item USD is kept
// 48 hours after its last charge, then pruned (memory is bounded); one
// charged within that is kept.
func TestAnItemsUSDIsForgottenAfterTwoDaysUntouched(t *testing.T) {
	it := newItems()
	k := instanceKey{"items:prune", "routine", 1}
	t0 := time.Date(2001, 1, 1, 9, 0, 0, 0, time.UTC)
	it.claimed(k, "item-old", t0, 1)
	it.add(k, "item-old", nil, 10, 0.9, false, t0)
	if _, usd, _, f := it.admit(k, t0.Add(47*time.Hour)); usd != 0.9 {
		t.Fatalf("47h after its last charge the item's USD is %v, want 0.9 kept", usd)
	} else {
		it.done(f)
	}
	if _, usd, _, f := it.admit(k, t0.Add(49*time.Hour)); usd != 0 {
		t.Fatalf("49h after its last charge the item's USD is %v, want 0 (forgotten)", usd)
	} else {
		it.done(f)
	}
	// A charge to another item 49h on prunes the old entry from memory.
	it.claimed(k, "item-new", t0.Add(49*time.Hour), 1)
	it.add(k, "item-new", nil, 10, 0.1, false, t0.Add(49*time.Hour))
	it.mu.Lock()
	defer it.mu.Unlock()
	if _, kept := it.itemUSD[itemKey{"items:prune", "routine", "item-old"}]; kept || len(it.itemUSD) != 1 {
		t.Fatalf("after the prune itemUSD holds %d entries (old kept %v), want only item-new", len(it.itemUSD), kept)
	}
}

// TestTheItemUSDCapEscalatesOncePerHold: the escalation hook is called on
// the hold's first refused request, with the item, its USD and the cap; a
// second request of the same hold refused WHILE that escalation is under way
// does not call it again. A failed escalation is tried again on the hold's
// next refusal.
func TestTheItemUSDCapEscalatesOncePerHold(t *testing.T) {
	const officer = "items:usd-cap-escalate"
	r := newRig(t, officer, streamOK(0.40))
	var mu sync.Mutex
	var calls []string
	answer, block := true, true
	// entered is signalled by every call; only the first blocks, until
	// release, which the test closes on any exit, so a regressed guard
	// (a second call) fails the test instead of hanging the server's Close.
	entered, release := make(chan struct{}, 4), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	n := 0
	got := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), calls...) }
	r.set(func(c *Caller) {
		c.MaxUSDPerItem = 1.00
		c.EscalateItem = func(_ context.Context, item string, spent, limit float64) bool {
			mu.Lock()
			calls = append(calls, fmt.Sprintf("%s %.2f/%.2f", item, spent, limit))
			b, a := block, answer
			n++
			first := n == 1
			mu.Unlock()
			if b {
				entered <- struct{}{}
				if first {
					<-release
				}
			}
			return a
		}
	})
	r.p.ClaimedAttempt(officer, "routine", 1, "item-a", 1)
	for i := 0; i < 3; i++ {
		r.post(t)
	}
	first := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, r.srv.URL+"/llm/v1/messages?beta=true", strings.NewReader(clientBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			first <- 0
			return
		}
		resp.Body.Close()
		first <- resp.StatusCode
	}()
	<-entered // the first refusal's escalation is under way
	if resp, _ := r.post(t); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a refusal during the escalation: %d, want 400", resp.StatusCode)
	}
	releaseOnce.Do(func() { close(release) })
	if code := <-first; code != http.StatusBadRequest {
		t.Fatalf("the escalating refusal: %d, want 400", code)
	}
	if fmt.Sprint(got()) != "[item-a 1.20/1.00]" {
		t.Fatalf("escalation calls %v, want exactly one for item-a at $1.20 of $1.00", got())
	}
	// A failed escalation is tried again on the next refusal.
	mu.Lock()
	calls, answer, block = nil, false, false
	mu.Unlock()
	r.p.ClaimedAttempt(officer, "routine", 1, "item-b", 1)
	for i := 0; i < 3; i++ {
		r.post(t)
	}
	r.post(t)
	r.post(t)
	if len(got()) != 2 {
		t.Fatalf("escalation calls %v after failures, want one per refused request", got())
	}
}
