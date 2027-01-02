package searchrank

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"testing"
)

// TestOrdersMatchTheSharedTable holds Key to the "orders" rows of
// testdata/cases.json (e2e/tests/pickers.spec.ts holds window.musterKey to
// them too): each row's labels, the matching ones stably sorted by Key, are
// its literal want.
func TestOrdersMatchTheSharedTable(t *testing.T) {
	b, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Orders []struct {
			Q, Why       string
			Labels, Want []string
		}
	}
	if err := json.Unmarshal(b, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Orders) < 4 {
		t.Fatalf("the table has %d order rows", len(table.Orders))
	}
	for _, o := range table.Orders {
		got := []string{}
		for _, l := range o.Labels {
			if Key(l, o.Q) >= 0 {
				got = append(got, l)
			}
		}
		sort.SliceStable(got, func(i, j int) bool { return Key(got[i], o.Q) < Key(got[j], o.Q) })
		if !reflect.DeepEqual(got, o.Want) {
			t.Errorf("%q sorts %q, want %q (%s)", o.Q, got, o.Want, o.Why)
		}
	}
}

// TestTiersMatchTheSharedTable holds Tier to testdata/cases.json — the table
// the browser's copy (window.musterRank) is held to as well, by
// e2e/tests/pickers.spec.ts. Every tier, -1 included, has a row.
func TestTiersMatchTheSharedTable(t *testing.T) {
	b, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct {
			Label, Q, Why string
			Tier          int
		}
	}
	if err := json.Unmarshal(b, &table); err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for _, c := range table.Cases {
		seen[c.Tier] = true
		if got := Tier(c.Label, c.Q); got != c.Tier {
			t.Errorf("Tier(%q, %q) = %d, want %d (%s)", c.Label, c.Q, got, c.Tier, c.Why)
		}
	}
	for _, tier := range []int{-1, 0, 1, 2, 3} {
		if !seen[tier] {
			t.Errorf("the table has no row for tier %d", tier)
		}
	}
}
