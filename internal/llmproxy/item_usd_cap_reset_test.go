package llmproxy

import (
	"context"
	"net/http"
	"sync"
	"testing"
)

// TestALandedUSDCapEscalationResetsTheItemsFigure: once the escalation of
// item-a lands, a person has it; sent back (a new hold), its first request is
// admitted, not refused and escalated again. A FAILED escalation resets
// nothing: the hold's next request is still refused.
func TestALandedUSDCapEscalationResetsTheItemsFigure(t *testing.T) {
	const officer = "items:usd-cap-reset"
	r := newRig(t, officer, streamOK(0.40))
	var mu sync.Mutex
	answer := false
	r.set(func(c *Caller) {
		c.MaxUSDPerItem = 1.00
		c.EscalateItem = func(context.Context, string, float64, float64) bool { mu.Lock(); defer mu.Unlock(); return answer }
	})
	r.p.ClaimedAttempt(officer, "routine", 1, "item-a", 1)
	for i := 0; i < 3; i++ {
		r.post(t)
	}
	if resp, _ := r.post(t); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("at the cap: %d, want refused", resp.StatusCode)
	}
	if resp, _ := r.post(t); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("after a FAILED escalation: %d, want still refused (the figure is kept)", resp.StatusCode)
	}
	mu.Lock()
	answer = true
	mu.Unlock()
	if resp, _ := r.post(t); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("the refusal whose escalation lands: %d, want 400", resp.StatusCode)
	}
	r.p.Ended(officer, "routine", 1, "item-a")
	r.p.ClaimedAttempt(officer, "routine", 1, "item-a", 2) // a person sent it back
	if resp, body := r.post(t); resp.StatusCode != http.StatusOK {
		t.Fatalf("the first request of the item's next hold after its escalation landed: %d %s, want admitted", resp.StatusCode, body)
	}
}
