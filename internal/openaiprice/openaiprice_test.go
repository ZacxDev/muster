package openaiprice

import (
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestAResponseCostsWhatOpenAIChargesForIt(t *testing.T) {
	sol, ok := Lookup("gpt-6.2-sol")
	if !ok {
		t.Fatal("no gpt-6.2-sol")
	}
	for _, c := range []struct {
		name string
		t    Tokens
		want float64
	}{
		// 50,000 fresh at $2, 40,000 cached at $0.10, 10,000 written at $2.50, 1,000 out at $10.
		{"each kind at its own rate", Tokens{100_000, 40_000, 10_000, 1_000}, 0.1 + 0.004 + 0.025 + 0.01},
		{"at the line", Tokens{Input: 272_000}, 0.544},
		{"one token over it, all of it is dearer", Tokens{Input: 272_001, Output: 1_000_000}, 272_001*4/1e6 + 15},
		{"counts that do not add up are never a discount", Tokens{Input: 10, Cached: 20}, 20 * 0.10 / 1e6},
	} {
		if got := sol.USD(c.t); !near(got, c.want) {
			t.Errorf("%s: $%v, want $%v", c.name, got, c.want)
		}
	}
}

func TestTheMostIsNeverLessThanTheCost(t *testing.T) {
	for _, m := range Models {
		for _, in := range []int64{1, 272_000, 272_001, MaxInputTokens} {
			for _, k := range []Tokens{{Input: in, Output: 500}, {Input: in, Cached: in, Output: 500}, {Input: in, CacheWrite: in, Output: 500}} {
				if most := m.MostInputUSD(in) + 500*m.MostOutputUSD(in); m.USD(k) > most+1e-12 {
					t.Errorf("%s: %+v costs $%v, over the most of $%v", m.ID, k, m.USD(k), most)
				}
			}
		}
	}
}

func TestOnlyAModelInTheTableHasAPrice(t *testing.T) {
	for id, want := range map[string]string{
		"gpt-6.2-sol": "gpt-6.2-sol", "gpt-6.2-sol-2026-11-02": "gpt-6.2-sol",
		"gpt-6.2-sol-pro": "", "gpt-6.2-sol-2026": "", "gpt-6.2": "", "": "", "-2026-11-02": "", "gpt-6.2-sol-------2026": "",
	} {
		if m, ok := Served(id); m.ID != want || ok != (want != "") {
			t.Errorf("Served(%q) = %q, %v", id, m.ID, ok)
		}
	}
	if _, ok := Lookup("gpt-6.2-sol-2026-11-02"); ok {
		t.Error("a snapshot can be asked for by name")
	}
	for _, m := range Models {
		if r := m.Short; !(r.Input > 0 && r.Cached > 0 && r.CacheWrite >= r.Input && r.Output > 0) {
			t.Errorf("%s has a rate missing: %+v", m.ID, r)
		}
	}
	if _, ok := Lookup(DefaultModel); !ok {
		t.Error("the default model has no price")
	}
}

// The docs' table is what a person reads before they spend: it is this one.
func TestTheDocsShowThesePrices(t *testing.T) {
	doc, err := os.ReadFile("../../docs/codex-containers.md")
	if err != nil {
		t.Fatal(err)
	}
	usd := func(v float64) string {
		s := fmt.Sprintf("%.3f", v)
		s = strings.TrimSuffix(s, "0")
		return strings.TrimSuffix(s, ".00")
	}
	for _, m := range Models {
		r := m.Short
		if row := "| " + strings.Join([]string{m.Name, usd(r.Input), usd(r.Cached), usd(r.CacheWrite), usd(r.Output)}, " | ") + " |"; !strings.Contains(string(doc), row) {
			t.Errorf("docs/codex-containers.md has no row %q", row)
		}
	}
	if n := strings.Count(string(doc), "\n| GPT-"); n != len(Models) {
		t.Errorf("the docs price %d models, the table %d", n, len(Models))
	}
}
