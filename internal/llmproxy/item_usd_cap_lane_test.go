package llmproxy

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// TestAChatLaneRequestHoldsNoItem: the instance's primary holds item-a, which
// is over its $1.00 cap. A chat lane's request on the same instance is served,
// is not charged to item-a (the primary's next request is still refused at
// $1.20, not more) and does not escalate it, but it is booked to the pool's
// day and refused, like any request, once the pool's daily budget is spent.
func TestAChatLaneRequestHoldsNoItem(t *testing.T) {
	const officer = "items:usd-cap-chat"
	r := newRig(t, officer, streamOK(0.40))
	var mu sync.Mutex
	calls := 0
	r.set(func(c *Caller) {
		c.MaxUSDPerItem = 1.00
		c.EscalateItem = func(context.Context, string, float64, float64) bool { mu.Lock(); calls++; mu.Unlock(); return false }
	})
	r.p.ClaimedAttempt(officer, "routine", 1, "item-a", 1)
	for i := 0; i < 3; i++ {
		r.post(t)
	}
	r.set(func(c *Caller) { c.ChatLane = true })
	for i := 0; i < 2; i++ {
		if resp, body := r.post(t); resp.StatusCode != http.StatusOK {
			t.Fatalf("chat lane request %d with the primary's item over its cap: %d %s, want served", i+1, resp.StatusCode, body)
		}
	}
	if got := r.audits(); got[len(got)-1].Item != "" {
		t.Errorf("a chat lane request was audited against item %q, want none", got[len(got)-1].Item)
	}
	if got := len(r.store.bookings()); got != 5 {
		t.Fatalf("%d requests booked to the pool's day, want 5 (the chat lane's included)", got)
	}
	r.set(func(c *Caller) { c.ChatLane = false })
	if _, body := r.post(t); !strings.Contains(body, "$1.2000 on item item-a") {
		t.Fatalf("the primary's next request: %s, want refused at $1.20 (the chat lane's $0.80 not charged to the item)", body)
	}
	mu.Lock()
	n := calls
	mu.Unlock()
	if n != 1 {
		t.Fatalf("escalation calls %d, want 1 (the primary's refusal only, none from the chat lane)", n)
	}
	// The daily budget binds a chat lane like any request.
	r.set(func(c *Caller) { c.ChatLane = true; c.DailyBudgetUSD = 1.50 })
	if resp, _ := r.post(t); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a chat lane request over the pool's daily budget: %d, want refused", resp.StatusCode)
	}
}
