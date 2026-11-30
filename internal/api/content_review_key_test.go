package api

import (
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
)

// TestTheReviewKeySeesABindingThatCommittedLate (round 3, Y2): two bindings
// race; the one that STARTED first (its media_bound_at, the transaction's
// now(), is the earlier) commits last. The push read after the first commit
// sees only entry B; the read after the second sees A as well, with an
// EARLIER binding time. The key must still change, or the second binding's
// push is lost as a repeat. It must also change when one entry is re-bound
// to the same bytes (its time moves) and when its bytes change, and stay put
// for the same state.
//
// (A live race test is not deterministic: which transaction's now() is
// earlier and which commits first are the scheduler's. This pins the key on
// the very state that race produces.)
func TestTheReviewKeySeesABindingThatCommittedLate(t *testing.T) {
	t0 := time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC)
	at := func(d time.Duration) *time.Time { v := t0.Add(d); return &v }
	b := plugins.ContentEntry{ID: 2, MediaBoundAt: at(time.Second), MediaSHA256: []string{"bb"}}
	a := plugins.ContentEntry{ID: 1, MediaBoundAt: at(0), MediaSHA256: []string{"aa"}}
	onlyB := contentReviewKey(9, []plugins.ContentEntry{b})
	both := contentReviewKey(9, []plugins.ContentEntry{a, b})
	if onlyB == both {
		t.Fatal("a binding that committed after a later-started one left the key unchanged: its push would be skipped")
	}
	if contentReviewKey(9, []plugins.ContentEntry{a, b}) != both {
		t.Fatal("the same state gave two keys")
	}
	rebound := a
	rebound.MediaBoundAt = at(2 * time.Second)
	if contentReviewKey(9, []plugins.ContentEntry{rebound, b}) == both {
		t.Error("re-binding an entry (its time moved) left the key unchanged")
	}
	other := a
	other.MediaSHA256 = []string{"cc"}
	if contentReviewKey(9, []plugins.ContentEntry{other, b}) == both {
		t.Error("other bytes on an entry left the key unchanged")
	}
	if contentReviewKey(10, []plugins.ContentEntry{a, b}) == both {
		t.Error("two sets share a key")
	}
}
