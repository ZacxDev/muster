package fence

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestFitPrefixIsTheLongestPrefixThatFitsAfterSanitising: the cut is measured
// on what fits says (here: the SANITISED text within a byte budget, where
// each line break grows to " ⏎ "), lands on a character boundary, and is the
// longest such prefix; a raw byte cut at the same budget would overflow.
func TestFitPrefixIsTheLongestPrefixThatFitsAfterSanitising(t *testing.T) {
	raw := strings.Repeat("é\n", 400) // 1200 raw bytes, 2800 sanitised
	const budget = 1000
	fits := func(p string) bool { return len(Sanitize(p)) <= budget }
	got := FitPrefix(raw, fits)
	if !utf8.ValidString(got) || !strings.HasPrefix(raw, got) {
		t.Fatalf("not a valid prefix: %q", got[len(got)-4:])
	}
	if !fits(got) {
		t.Fatalf("the prefix renders %d bytes, over %d", len(Sanitize(got)), budget)
	}
	// The longest: one more character does not fit.
	next := raw[:len(got)+utf8.RuneLen([]rune(raw[len(got):])[0])]
	if fits(next) {
		t.Fatalf("a longer prefix (%d bytes) also fits: not the longest", len(next))
	}
	// A raw cut at the budget overflows once sanitised (why it is measured).
	if fits(raw[:budget]) {
		t.Fatal("instrument check: a raw cut at the budget fits, so this test cannot tell a raw cut from a rendered one")
	}
	if FitPrefix("short", fits) != "short" {
		t.Fatal("a text that fits whole was cut")
	}
	if FitPrefix("anything", func(string) bool { return false }) != "" {
		t.Fatal("nothing fits, yet a prefix was returned")
	}
}
