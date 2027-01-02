package ui

import (
	"strings"
	"testing"
)

// TestOnlyAnOpenAskShowsTheUnreadDot: the card's dot says "this still waits
// on you", so only an OPEN ask draws it. An ask answered (by the owner, from
// a phone or MCP, or by its no-answer default), expired or withdrawn draws no
// dot at all — the operator read the answered card's dot as "not answered
// yet". The state is still said in words (data-ask-card-state). A state the
// card does not know is drawn as open, dot included.
// RED at main: every state drew a dot (answered in the accent colour).
func TestOnlyAnOpenAskShowsTheUnreadDot(t *testing.T) {
	const openDot = `<span data-ask-card-dot="open" aria-hidden="true" title="open" class="mt-1.5 inline-block h-2 w-2 shrink-0 rounded-full bg-st-warning-fg"></span>`
	for _, c := range []struct {
		status string
		dot    bool
		words  string
	}{
		{AskCardOpen, true, "open"},
		{"bogus", true, "open"},
		{AskCardAnswered, false, "answered"},
		{AskCardExpired, false, "expired"},
		{AskCardCancelled, false, "cancelled"},
	} {
		html, _ := AskCardHTML(AskCard{ID: 7, Title: "Post it today?", Status: c.status, Answer: "Yes", Href: "/asks/open/ask-7", Asked: askCardNow, Now: askCardNow})
		if got := strings.Contains(html, openDot); got != c.dot {
			t.Errorf("%s: open dot drawn %v, want %v\n%s", c.status, got, c.dot, html)
		}
		if !c.dot && strings.Contains(html, "data-ask-card-dot") {
			t.Errorf("%s: a settled card draws a dot\n%s", c.status, html)
		}
		if !strings.Contains(html, `<span data-ask-card-state="">`+c.words+`</span>`) {
			t.Errorf("%s: its state %q is not said in words\n%s", c.status, c.words, html)
		}
	}
}
