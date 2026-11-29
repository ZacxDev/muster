package plugins

import "testing"

// TestBatchSHA256IsTheSetNotTheOrder: a batch's binding is of the SET of its
// decidable ids, whatever order a caller lists them in. Its two sides read
// the entries in DIFFERENT orders — batchOf (the card, plugin_outbound_batch_get)
// in OutreachBatches/OutreachBatch's `ORDER BY created_at, id`, DecideBatch in
// its `ORDER BY id FOR UPDATE` — and those can differ: created_at is the
// filing transaction's now(), id a sequence drawn inside it, so two filings
// in flight can take ids in one order and commit timestamps in the other.
// The sort inside BatchSHA256 is therefore load-bearing, and pinned here:
// the binding is the literal SHA-256 of "1,2,3" for every order of {1, 2, 3},
// and a different set binds differently.
func TestBatchSHA256IsTheSetNotTheOrder(t *testing.T) {
	// sha256("1,2,3"), written out (printf '1,2,3' | sha256sum).
	const want = "8a6ae15122001229edb8866f56e342af12ae8187203c3e3b33931743e7c0c48d"
	for _, ids := range [][]int64{{1, 2, 3}, {3, 1, 2}, {2, 3, 1}, {3, 2, 1}} {
		if got := BatchSHA256(ids); got != want {
			t.Errorf("BatchSHA256(%v) = %s; want %s (the set's, in ascending order)", ids, got, want)
		}
	}
	// CONTROL: the binding tells sets apart.
	if BatchSHA256([]int64{1, 2, 4}) == want {
		t.Error("control: a different set binds the same")
	}
	// The caller's slice is not reordered (the card draws its entries in it).
	in := []int64{3, 1, 2}
	BatchSHA256(in)
	if in[0] != 3 || in[1] != 1 || in[2] != 2 {
		t.Errorf("BatchSHA256 reordered its caller's ids: %v", in)
	}
}
