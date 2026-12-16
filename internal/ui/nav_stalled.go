package ui

import (
	"strconv"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// navStalledMark is a sidebar row's STALLED mark: a small amber "Stalled"
// badge with how long ("Stalled · 12m"), its accessible name the same in words
// ("Stalled for 12 minutes"). It replaces the notification a stall the
// classifier judged used to send (docs/attention.md, "Stalled / waiting"): the
// owner sees which sessions are stalled in the list instead of being told
// about each one.
//
// 🔴 THE SERVER DECIDES, THIS ONLY DRAWS: since is the view's StalledSince,
// set by internal/api from session state's open stop through the push rule's
// own predicate (stallMarkOnly: a judged stall, not pushed), never worked out
// here. Zero draws nothing. It is
// drawn apart from the waiting mark (navAttentionPill: an accent dot or
// count): amber, a word, and only on a row that does not wait on you.
func navStalledMark(since, now time.Time) g.Node {
	if since.IsZero() {
		return nil
	}
	d := now.Sub(since)
	if d < 0 {
		d = 0
	}
	short, words := stalledFor(d)
	label := "Stalled for " + words
	return Span(
		g.Attr("data-nav-stalled", ""),
		g.Attr("role", "img"),
		g.Attr("aria-label", label),
		g.Attr("title", label),
		Class("inline-flex shrink-0 items-center gap-0.5 whitespace-nowrap rounded-full bg-st-warning-bg px-1.5 text-[11px] font-semibold leading-4 text-st-warning-fg ring-1 ring-inset ring-st-warning-fg/40"),
		Span(g.Attr("aria-hidden", "true"), g.Text("Stalled")),
		Span(g.Attr("aria-hidden", "true"), Class("tabular-nums"), g.Text("· "+short)),
	)
}

// stalledFor is how long a stall has lasted, short (for the badge: "<1m",
// "12m", "3h", "2d") and in words (for its accessible name: "under a
// minute", "12 minutes", "3 hours", "2 days").
func stalledFor(d time.Duration) (short, words string) {
	unit := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return strconv.Itoa(n) + " " + one + "s"
	}
	switch {
	case d < time.Minute:
		return "<1m", "under a minute"
	case d < time.Hour:
		n := int(d / time.Minute)
		return strconv.Itoa(n) + "m", unit(n, "minute")
	case d < 48*time.Hour:
		n := int(d / time.Hour)
		return strconv.Itoa(n) + "h", unit(n, "hour")
	}
	n := int(d / (24 * time.Hour))
	return strconv.Itoa(n) + "d", unit(n, "day")
}
