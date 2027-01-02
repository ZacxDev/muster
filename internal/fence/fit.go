package fence

import "unicode/utf8"

// FitPrefix is the longest prefix of raw — cut on a character boundary — for
// which fits holds, "" when none does (fits("") is not checked). It exists for
// a turn that must fit a byte limit AFTER rendering: Sanitize GROWS text (each
// line break becomes " ⏎ "), so the cut has to be measured on the rendered
// turn, which only fits can do. fits must be monotone (a shorter prefix never
// renders longer); a binary search, so about log2(len(raw)) renders.
func FitPrefix(raw string, fits func(prefix string) bool) string {
	if fits(raw) {
		return raw
	}
	lo, hi := 0, len(raw) // fits(raw[:lo]) assumed; raw[:hi] does not fit
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		for mid > lo && !utf8.RuneStart(raw[mid]) {
			mid--
		}
		if mid == lo {
			// No character boundary strictly between lo and hi: try the next.
			next := (lo + hi) / 2
			for next < hi && !utf8.RuneStart(raw[next]) {
				next++
			}
			if next >= hi {
				break
			}
			mid = next
		}
		if fits(raw[:mid]) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return raw[:lo]
}
