package fence

import (
	"testing"
	"unicode/utf8"
)

// TestFitPrefixNeverEndsInsideACharacter (fit-rune-start, found by
// scripts/mutation-sweep.py): with a byte budget that falls in the middle of
// a two-byte character, the bisection's first midpoint is a continuation
// byte. FitPrefix must step back to the character's start rather than offer
// fits a split character, which here would fit and be returned as invalid
// UTF-8. The sanitising test beside this one never lands a midpoint there.
func TestFitPrefixNeverEndsInsideACharacter(t *testing.T) {
	raw := "ééééé" // 10 bytes; every character starts at an even offset
	got := FitPrefix(raw, func(p string) bool { return len(p) <= 5 })
	if !utf8.ValidString(got) {
		t.Fatalf("FitPrefix returned %q, which ends inside a character", got)
	}
	if got != "éé" {
		t.Fatalf("FitPrefix = %q, want %q (the longest whole-character prefix within 5 bytes)", got, "éé")
	}
}
