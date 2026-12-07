package ui

import (
	"strings"
	"testing"
)

// TestTheTabSwipeTravelIsCappedOnAWideArea: the travel a swipe needs grows
// with its area (18%) only up to TabSwipeMaxPx. Every nav page is wide now, so
// without the cap the Asks page's swipe area (~960px on a 1280px laptop, ~2370px
// on an ultrawide) asked for a 173px and a 426px drag, where the old 640px
// column asked for 115px. Literal expectations, at a phone's area (below the
// floor's crossover and the cap), the old desktop column's, a laptop's and an
// ultrawide's.
//
// The script carries the SAME formula (tabSwipeMinTravelJS) and its touchend
// is the only place the threshold is read: both pinned as whole strings on the
// comment-stripped source, so a touchend that goes back to an uncapped
// Math.max(...) is red here.
func TestTheTabSwipeTravelIsCappedOnAWideArea(t *testing.T) {
	for _, c := range []struct{ w, want float64 }{
		{200, 60},    // the floor: 18% of 200 is 36
		{358, 64.44}, // a phone's area: 18%
		{640, 115.2}, // the old desktop column: 18%
		{960, 120},   // a laptop's wide column: capped (18% is 172.8)
		{2368, 120},  // an ultrawide's: capped (18% is 426.24)
	} {
		if got := TabSwipeMinTravel(c.w); got < c.want-0.001 || got > c.want+0.001 {
			t.Errorf("TabSwipeMinTravel(%v) = %v, want %v", c.w, got, c.want)
		}
	}

	js := mustStripJSComments(t, tabSwipeJS)
	const fn = "function minTravel(w) { return Math.min(Math.max(60, w * 0.18), 120); }"
	if strings.Count(js, fn) != 1 {
		t.Errorf("the script's minTravel is not exactly %q", fn)
	}
	const use = "if (Math.abs(s.dx || 0) < minTravel(s.area.clientWidth || window.innerWidth)) return;"
	if strings.Count(js, use) != 1 {
		t.Errorf("the touchend does not read the threshold through minTravel (%q)", use)
	}
	// The fraction is read in one place: minTravel. A second "* 0.18" is a
	// threshold that skips the cap.
	if n := strings.Count(js, "* 0.18"); n != 1 {
		t.Errorf("the swipe fraction is read %d times in the script, want 1 (minTravel)", n)
	}
}
