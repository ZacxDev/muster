package api

import (
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
)

// TestTheChatTabListsQuestionsNewestFirst: the Chat tab's questions read
// NEWEST FIRST (operator decision), one entry per item at its newest row,
// inside an entry the question before what came of it. An item's expired or
// withdrawn ask leaves the open view for the closed list (newest first too),
// while an answered one stays; an item with nothing left in the open view
// goes there whole, its work with it. Rows and order pinned literally.
// RED at main: the trail was one list, OLDEST first (sort ...Before).
func TestTheChatTabListsQuestionsNewestFirst(t *testing.T) {
	t0 := time.Date(2000, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	row := func(h int, s string) chatTrailRow { return chatTrailRow{at: at(h), html: s} }
	work := func(h int, s string) *chatTrailRow { r := row(h, s); return &r }
	items := []chatItemRows{
		// the oldest item: answered, then finished
		{cards: []chatTrailRow{row(1, "[A answered]")}, closed: []bool{false}, work: work(2, "[A done]")},
		// the newest: still open
		{cards: []chatTrailRow{row(9, "[B open]")}, closed: []bool{false}},
		// an item whose first ask expired and whose second is answered
		{cards: []chatTrailRow{row(3, "[C expired]"), row(6, "[C answered]")}, closed: []bool{true, false}, work: work(7, "[C working]")},
		// an item nobody answered at all: closed whole
		{cards: []chatTrailRow{row(4, "[D withdrawn]")}, closed: []bool{true}, work: work(5, "[D not picked up]")},
	}
	open, closed := chatQuestionLists(items)
	wantOpen := []string{"[B open]", "[C answered][C working]", "[A answered][A done]"}
	wantClosed := []string{"[D withdrawn][D not picked up]", "[C expired]"}
	check := func(name string, got []chatTrailRow, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %d entries %v, want %q", name, len(got), got, want)
		}
		for i, w := range want {
			if got[i].html != w {
				t.Errorf("%s entry %d = %q, want %q", name, i, got[i].html, w)
			}
		}
	}
	check("open", open, wantOpen)
	check("closed", closed, wantClosed)
}

// TestOnlyAnUnansweredAskLeavesTheOpenView: expired and withdrawn asks
// close; open and answered ones (an answer in a session included) stay.
func TestOnlyAnUnansweredAskLeavesTheOpenView(t *testing.T) {
	for st, want := range map[attention.Status]bool{
		attention.Open: false, attention.Answered: false, attention.AnsweredInSession: false,
		attention.Expired: true, attention.Cancelled: true,
	} {
		if got := chatAskClosed(st); got != want {
			t.Errorf("%s: closed %v, want %v", st, got, want)
		}
	}
}
