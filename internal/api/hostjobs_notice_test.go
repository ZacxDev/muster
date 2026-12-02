package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/hostjobs"
)

// TestAJobNoticesWordsArePlain (a, b): the summary's next run, last success
// and streak words, and the headline's reason line and fallbacks, each
// pinned literally.
func TestAJobNoticesWordsArePlain(t *testing.T) {
	now := time.Date(2030, 5, 6, 7, 8, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { x := now.Add(d); return &x }
	for _, c := range []struct {
		j    hostjobs.Job
		want string
	}{
		{hostjobs.Job{Declared: true, NextFireAt: at(90 * time.Second)}, "in 1 minute"},
		{hostjobs.Job{Declared: true, NextFireAt: at(59 * time.Minute)}, "in 59 minutes"},
		{hostjobs.Job{Declared: true, NextFireAt: at(47 * time.Hour)}, "in 47 hours"},
		{hostjobs.Job{Declared: true, NextFireAt: at(72 * time.Hour)}, "in 3 days"},
		{hostjobs.Job{Declared: true, NextFireAt: at(10 * time.Second)}, "in less than a minute"},
		{hostjobs.Job{Declared: true, NextFireAt: at(-time.Second)}, "any moment now"},
		{hostjobs.Job{Declared: true, Paused: true, NextFireAt: at(time.Hour)}, "Paused: it will not run on its schedule until you resume it."},
		{hostjobs.Job{Declared: false}, "Never: its computer no longer lists this job."},
		{hostjobs.Job{Declared: true}, "Not scheduled."},
	} {
		if got := hostJobNextWords(c.j, now); got != c.want {
			t.Errorf("next run of %+v: %q; want %q", c.j, got, c.want)
		}
	}
	for d, want := range map[time.Duration]string{30 * time.Second: "just now", time.Minute: "1 minute ago", 5 * time.Hour: "5 hours ago", 50 * time.Hour: "2 days ago"} {
		if got := hostJobAgo(d); got != want {
			t.Errorf("ago(%s) = %q; want %q", d, got, want)
		}
	}
	for d, want := range map[time.Duration]string{500 * time.Millisecond: "less than a second", 3 * time.Second: "3 seconds", 61 * time.Second: "1 minute 1 second",
		2 * time.Minute: "2 minutes", 3*time.Hour + 4*time.Minute: "3 hours 4 minutes"} {
		if got := hostJobDuration(d); got != want {
			t.Errorf("duration(%s) = %q; want %q", d, got, want)
		}
	}
	for n, want := range map[int]string{2: "2nd", 3: "3rd", 4: "4th", 11: "11th", 12: "12th", 13: "13th", 21: "21st", 22: "22nd", 101: "101st", 111: "111th"} {
		if got := ordinal(n); got != want {
			t.Errorf("ordinal(%d) = %q; want %q", n, got, want)
		}
	}
	for _, c := range []struct {
		sum  hostjobs.Summary
		want string
	}{
		{hostjobs.Summary{Streak: 1, GoodBefore: 12}, "the first failure after 12 good runs"},
		{hostjobs.Summary{Streak: 1, GoodBefore: 1}, "the first failure after 1 good run"},
		{hostjobs.Summary{Streak: 3}, "the 3rd failure in a row"},
		{hostjobs.Summary{Streak: 1, FirstRun: true}, "its first run"},
		{hostjobs.Summary{}, ""},
	} {
		if got := hostJobStreakWords(c.sum); got != c.want {
			t.Errorf("streak %+v: %q; want %q", c.sum, got, c.want)
		}
	}

	three, seventyfive := 3, 75
	for _, c := range []struct {
		status string
		code   *int
		why    string
		tail   string
		want   string
	}{
		{hostjobs.StatusFailed, &three, "", "boom\n", "It stopped with an error (status 3)."},
		{hostjobs.StatusFailed, &three, "", "muster-reason: one\nmuster-reason: \tthe disk is full \r\nafter\n", "the disk is full"},
		{hostjobs.StatusFailed, &three, "", "muster-reason: real\nmuster-reason:    \n", "real"},
		{hostjobs.StatusFailed, &three, "", "muster-reason: has\x1b[31m colour\n", "has [31m colour"},
		{hostjobs.StatusFailed, &three, "", "  muster-reason: indented is not a reason\n", "It stopped with an error (status 3)."},
		{hostjobs.StatusWaiting, &seventyfive, "", "", "Waiting on setup: something it needs is not ready yet"},
		{hostjobs.StatusWaiting, &seventyfive, "", "muster-reason: log in to the bank first\n", "Waiting on setup: log in to the bank first"},
		{hostjobs.StatusTimeout, nil, "", "", "It ran longer than its 1m0s time limit, so it was stopped."},
		{hostjobs.StatusInvalid, nil, "block 1: no type", "", "It ran, but what it produced is not a valid page, so the page was not changed: block 1: no type."},
		{hostjobs.StatusFailed, nil, "its stdout was larger than 512 KiB", "", "It failed: its stdout was larger than 512 KiB."},
	} {
		if got := hostJobHeadline(c.status, c.code, time.Minute, c.why, c.tail); got != c.want {
			t.Errorf("headline(%s, %q): %q; want %q", c.status, c.tail, got, c.want)
		}
	}
	long := hostJobReason("muster-reason: " + strings.Repeat("é", 500))
	if r := []rune(long); len(r) != hostJobReasonRunes || r[len(r)-1] != '…' {
		t.Errorf("a long reason: %d runes", len(r))
	}
}

// TestTheAttentionCardDrawsAJobNoticesCardNotItsStoredText (Y2): where an
// item is drawn as an Attention card with controls (a session's, an
// officer's or the morning report's list: attentionItemHTML with a return),
// a job's notice is its live card — the headline once, the summary, the raw
// stderr only inside the folded Details — never its stored text (headline,
// summary and stderr as one block) above that card. The Asks feed's card is
// the control: it already draws only the job's card.
func TestTheAttentionCardDrawsAJobNoticesCardNotItsStoredText(t *testing.T) {
	const head, stderr = "the vault is locked", "raw-stderr-marker-77"
	lines := []hostJobLine{{"What it is", "vaulted"}, {"Computer", "build-07"}, {"Next run", "in 3 hours"}}
	stored := hostJobNoticeText(head, lines, stderr)
	it := attentionItem{Key: attentionAskKey(41), Kind: attentionKindNotice, AskID: 41, Source: "job vaulted on build-07", Text: stored,
		hostJob: &hostJobCard{ask: 41, headline: head, lines: lines, tail: stderr, declared: true}}
	now := time.Date(2030, 5, 6, 7, 8, 0, 0, time.UTC)
	for place, card := range map[string]string{
		"a list with a return (morning report)": attentionItemHTML(it, now, "/morning/2030-05-06"),
		"the Asks feed (control)":               attentionItemHTML(it, now, ""),
	} {
		det := strings.Index(card, "data-hostjob-details")
		if det < 0 {
			t.Errorf("%s: no folded Details", place)
			continue
		}
		before := card[:det]
		for what, n := range map[string]int{
			head:                    1,
			stderr:                  0,
			"Computer: build-07":    0, // the stored text's summary line
			hostJobDetailsHeading:   0, // the stored text's Details heading
			"data-hostjob-headline": 1,
			"data-hostjob-summary":  1,
		} {
			if got := strings.Count(before, what); got != n {
				t.Errorf("%s: %q appears %d time(s) above the Details; want %d", place, what, got, n)
			}
		}
		if !strings.Contains(card[det:], stderr) {
			t.Errorf("%s: the raw stderr is not inside the Details", place)
		}
	}
}
