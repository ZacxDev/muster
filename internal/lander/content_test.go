package lander

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/officership"
)

func noise(rnd *rand.Rand, lines int) []officership.File {
	var b strings.Builder
	b.WriteString("@@ -0,0 +1 @@")
	for range lines {
		b.WriteString("\n+")
		for range 40 {
			b.WriteByte(byte('a' + rnd.IntN(26)))
		}
	}
	return []officership.File{{Path: "x", Patch: b.String()}}
}

// TestAFingerprintStandsForItsText, however long that is, and is never longer
// than the table takes.
func TestAFingerprintStandsForItsText(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 1))
	small, other, large := noise(rnd, 30), noise(rnd, 30), noise(rnd, 15000)
	add := func(a, b []officership.File) []officership.File {
		return []officership.File{{Patch: a[0].Patch + strings.TrimPrefix(b[0].Patch, "@@ -0,0 +1 @@")}}
	}
	half := []officership.File{{Patch: large[0].Patch[:len(large[0].Patch)*6/10]}}
	for name, x := range map[string]struct {
		a, b []officership.File
		want bool
	}{
		"itself":                        {small, small, true},
		"another":                       {small, other, false},
		"in the middle of another":      {small, add(other, small), true},
		"long, and itself":              {large, large, true},
		"long, and most of it":          {large, half, true},
		"long, and another as long":     {large, noise(rnd, 15000), false},
		"long, and with a line changed": {large, add(large, other), true},
	} {
		a, b := contentOf(x.a), contentOf(x.b)
		if len(a) > 4*printMax || len(b) > 4*printMax {
			t.Errorf("%s: %d and %d bytes", name, len(a), len(b))
		}
		if alike(a, b) != x.want || alike(b, a) != x.want {
			t.Errorf("%s: alike %v and %v, want %v", name, alike(a, b), alike(b, a), x.want)
		}
	}
	if contentOf([]officership.File{{Patch: "@@ -1 +1 @@\n-a\n+b"}}) != nil {
		t.Error("a line is a text")
	}
}
