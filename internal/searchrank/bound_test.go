package searchrank

import (
	"strings"
	"testing"
)

// boundLabel is a catalogue-shaped label none of boundWords' words is in, so
// every word is tried and fails only on the last.
const boundLabel = "DeepSeek: DeepSeek V4.1 Flash (deepseek/deepseek-v4.1-flash)"

// manyWords is n words that each match boundLabel on their own, then one that
// does not — the worst case for the several-words rule.
func manyWords(n int) string {
	w := make([]string, 0, n+1)
	for i := 0; i < n; i++ {
		w = append(w, "flash")
	}
	return strings.Join(append(w, "zzq"), " ")
}

// TestTheWordsRuleIsBounded: the several-words rule costs a bounded amount
// however long the query (MaxQueryWords, MaxQueryBytes), and folds the label
// ONCE per call, not once per word. Measured as allocations per Tier call —
// deterministic, unlike a time — at a query of MaxQueryWords words (the most
// the rule ever tries) and at 20,000 words (past the cap, so only the
// whole-query tiers run). Both must stay under the same small bound.
//
// The bound is from measurement (go1.26): fold-once allocates 6 at the cap
// and 5 at 20,000 words; folding the label again per word allocates 38 at the
// cap; round 0's code (no cap, a fold per word) allocated 80,010 at 20,000
// words — RED here. The CAP itself is held by literal rows of
// testdata/cases.json (a 9-word and a 203-byte query get no words match): with
// the label folded once a capless 20,000-word query still allocates only 6,
// since each word's small []rune does not escape, so no allocation bound can
// see it; the rows can.
func TestTheWordsRuleIsBounded(t *testing.T) {
	const bound = 12
	for _, c := range []struct {
		name string
		q    string
	}{
		{"at the cap", manyWords(MaxQueryWords - 1)},
		{"20,000 words", manyWords(20000)},
	} {
		if got := Tier(boundLabel, c.q); got != -1 {
			t.Fatalf("%s: tier %d, want -1 (the last word is in no place in the label)", c.name, got)
		}
		n := testing.AllocsPerRun(20, func() { Tier(boundLabel, c.q) })
		if n > bound {
			t.Errorf("%s: %.0f allocations per Tier call, want at most %d", c.name, n, bound)
		}
		if got := Key(boundLabel, c.q); got != -1 {
			t.Fatalf("%s: key %d, want -1", c.name, got)
		}
		n = testing.AllocsPerRun(20, func() { Key(boundLabel, c.q) })
		if n > bound {
			t.Errorf("%s: %.0f allocations per Key call, want at most %d", c.name, n, bound)
		}
	}
	// A MATCH at the cap, so Key's whole-word check runs over every word.
	hit := strings.TrimSuffix(manyWords(MaxQueryWords), " zzq")
	if got := Key(boundLabel, hit); got != 6 {
		t.Fatalf("Key of %d whole words = %d, want 6 (tier 3, each whole)", MaxQueryWords, got)
	}
	if n := testing.AllocsPerRun(20, func() { Key(boundLabel, hit) }); n > bound {
		t.Errorf("a match at the cap: %.0f allocations per Key call, want at most %d", n, bound)
	}
}

// BenchmarkTierLongQuery is the cost of one label against a 20,000-word query:
// the case that cost 25 times main's CPU before the cap.
func BenchmarkTierLongQuery(b *testing.B) {
	q := manyWords(20000)
	for i := 0; i < b.N; i++ {
		Tier(boundLabel, q)
	}
}
