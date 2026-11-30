package api

import (
	"net/url"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/push"
)

// A PAIRING REQUEST'S NOTIFICATION GOES WHEN THE REQUEST STOPS WAITING
// (plugin_pairing.go pairSettled, withdrawExpiredPairs; docs/push.md "When a
// notification is withdrawn"): approved or denied on /plugins, or expired
// undecided — noticed by the Attention sweep, not only when a page reads it,
// and withdrawn once. Which requests are withdrawn, and how often, is decided
// without a database in TestADecidedOrExpiredPairingRequestIsWithdrawnOnce
// (pair_push_withdraw_test.go); this file keeps the re-check through a real
// store.

// pairNotes is user 1's pushes under request id's tag: shown, withdrawn.
func (w *outboundWorld) pairNotes(id int64) (shown, withdrawn int) {
	w.srv.WaitForPushes()
	for _, p := range w.pusher.to(retryEP) {
		if p.Tag != "pair-"+strconv.FormatInt(id, 10) {
			continue
		}
		if p.Type == push.TypeResolved {
			withdrawn++
		} else {
			shown++
		}
	}
	return shown, withdrawn
}

// TestAPairingWithdrawalIsSentAgainAfterOneFanOut: a denied request's
// withdrawal is re-checked one fan-out later and sent again (push_order.go;
// leaving pending is final).
//
// Red at the branch's first commit: nothing was scheduled; one withdrawal.
func TestAPairingWithdrawalIsSentAgainAfterOneFanOut(t *testing.T) {
	w := newOutboundWorldWith(t, true, outboundFixture{pushes: true})
	later := &capturedAfter{}
	w.srv.clearRetry.after = later.after
	c, _ := w.pair(pairBody)
	id := w.pairID(c.RequestID)
	if rec := w.do("POST", "/plugins/pair/"+strconv.FormatInt(id, 10)+"/deny", url.Values{}.Encode(), w.operatorForm); rec.Code != 303 {
		t.Fatalf("deny: %d %s", rec.Code, rec.Body.String())
	}
	if _, gone := w.pairNotes(id); gone != 1 {
		t.Fatalf("CONTROL: %d withdrawals after the deny, want 1", gone)
	}
	if later.runAll() == 0 {
		t.Fatal("no re-check was scheduled after the withdrawal")
	}
	if _, gone := w.pairNotes(id); gone != 2 {
		t.Fatalf("after the re-check: %d withdrawals, want 2", gone)
	}
}
