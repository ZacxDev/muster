package ui

import (
	"strings"
	"testing"
	"time"
)

// TestRelativeWhenAtItsBoundaries: the server's fallback words on each side of
// every step (a minute, an hour, a day, RelativeWhenDays), against a fixed
// now; past a week the day words, with the year when it is not now's. Each
// expected value is a literal, never derived from the helper.
func TestRelativeWhenAtItsBoundaries(t *testing.T) {
	now := time.Date(2031, 3, 19, 15, 40, 0, 0, time.UTC)
	for _, c := range []struct {
		ago  time.Duration
		want string
	}{
		{0, "just now"},
		{-5 * time.Minute, "just now"}, // a clock a little ahead
		{59 * time.Second, "just now"},
		{time.Minute, "1 min ago"},
		{59 * time.Minute, "59 min ago"},
		{59*time.Minute + 59*time.Second, "59 min ago"},
		{60 * time.Minute, "1 h ago"},
		{23 * time.Hour, "23 h ago"},
		{23*time.Hour + 59*time.Minute, "23 h ago"},
		{24 * time.Hour, "1 day ago"},
		{47 * time.Hour, "1 day ago"},
		{48 * time.Hour, "2 days ago"},
		{6 * 24 * time.Hour, "6 days ago"},
		{6*24*time.Hour + 23*time.Hour, "6 days ago"},
		{7 * 24 * time.Hour, "on Mar 12"},
		{8 * 24 * time.Hour, "on Mar 11"},
		{100 * 24 * time.Hour, "on Dec 9, 2030"},
	} {
		if got := RelativeWhen(now.Add(-c.ago), now); got != c.want {
			t.Errorf("RelativeWhen(now - %v) = %q, want %q", c.ago, got, c.want)
		}
	}
}

// TestRelativeWhenHTMLIsTheFallbackAndTheInstant: the server writes the
// fallback words after the prefix, and the instant (datetime and Unix
// milliseconds) the script redraws them from; no clock, no zone, and no
// title of its own (the script writes the exact time, in the reader's zone).
func TestRelativeWhenHTMLIsTheFallbackAndTheInstant(t *testing.T) {
	now := time.Date(2031, 3, 19, 15, 40, 0, 0, time.UTC)
	at := now.Add(-3*time.Hour - 20*time.Minute)
	got := RelativeWhenHTML("Updated ", at, now)
	want := `<time datetime="2031-03-19T12:20:00Z" data-rel-when="1931689200000" data-rel-when-prefix="Updated ">Updated 3 h ago</time>`
	if got != want {
		t.Errorf("RelativeWhenHTML:\n got %s\nwant %s", got, want)
	}
	// The prefix is escaped, as every value in it.
	if got := RelativeWhenHTML(`<b>"`, now, now); !strings.Contains(got, `data-rel-when-prefix="&lt;b&gt;&#34;">&lt;b&gt;&#34;just now</time>`) {
		t.Errorf("the prefix is not escaped: %s", got)
	}
}

// TestThePagesRowSaysHowLongAgo: a Pages row's time is RelativeWhenHTML's
// (data-rel-when, "Updated 5 min ago"), not PlainWhen's day words — while
// PlainWhenHTML itself, which every other screen draws, is unchanged.
func TestThePagesRowSaysHowLongAgo(t *testing.T) {
	now := time.Date(2031, 3, 19, 15, 40, 0, 0, time.UTC)
	row := renderString(t, PageRow(PageRowView{ID: 12, Title: "Venue survey", Maker: "Fern", Updated: now.Add(-5 * time.Minute), Now: now}))
	if want := `#12</span> · by Fern · <time datetime="2031-03-19T15:35:00Z" data-rel-when="1931700900000" data-rel-when-prefix="Updated ">Updated 5 min ago</time>`; !strings.Contains(row, want) {
		t.Errorf("the row's meta lacks %q:\n%s", want, row)
	}
	if strings.Contains(row, "data-plain-when") {
		t.Errorf("the row still draws PlainWhen's day words:\n%s", row)
	}
	if got := PlainWhenHTML("Sent ", now.Add(-5*time.Minute), now); !strings.HasSuffix(got, `data-plain-when-prefix="Sent ">Sent today</time>`) {
		t.Errorf("PlainWhenHTML changed for the other screens: %s", got)
	}
}
