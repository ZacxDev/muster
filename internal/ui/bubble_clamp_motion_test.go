package ui

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestACollapsingBubbleSnapsItsHeightAndFadesItsMask (A14): the bubble clamp
// never transitions max-height (layout); what it transitions is the mask's
// edge alpha (--mu-clamp-fade, a registered number), within the motion tokens,
// and not at all under prefers-reduced-motion. The script sets the height once
// and never waits on a max-height transitionend.
func TestACollapsingBubbleSnapsItsHeightAndFadesItsMask(t *testing.T) {
	b, err := os.ReadFile("../../web/css/input.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	block := func(sel string) string {
		i := strings.Index(css, "\n"+sel+" {")
		if i < 0 {
			t.Fatalf("no %s rule", sel)
		}
		j := strings.Index(css[i:], "\n}")
		return css[i : i+j]
	}
	base := block("[data-clamp]")
	if regexp.MustCompile(`transition:[^;]*max-height`).MatchString(base) {
		t.Errorf("[data-clamp] transitions max-height (layout):\n%s", base)
	}
	if !strings.Contains(base, "transition: --mu-clamp-fade var(--mu-dur-") || !strings.Contains(base, "var(--mu-ease-") {
		t.Errorf("[data-clamp] does not fade its mask over the motion tokens:\n%s", base)
	}
	if !strings.Contains(base, "--mu-clamp-fade: 0;") || !strings.Contains(block(`[data-clamp="closed"]`), "--mu-clamp-fade: 1;") {
		t.Error("the fade is not 0 open and 1 closed")
	}
	if !strings.Contains(css, "@property --mu-clamp-fade {") {
		t.Error("--mu-clamp-fade is not registered, so it cannot transition")
	}
	if !regexp.MustCompile(`(?s)@media \(prefers-reduced-motion: reduce\) \{\s*\[data-clamp\] \{\s*transition: none( !important)?;`).MatchString(css) {
		t.Error("reduced motion does not turn the fade off")
	}
	js := renderString(t, bubbleClampScript())
	for _, bad := range []string{"transitionend", "requestAnimationFrame(tick)", "'moving'"} {
		if strings.Contains(js, bad) {
			t.Errorf("the clamp script still animates the height (%s)", bad)
		}
	}
}
