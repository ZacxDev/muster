package hostjobs

import (
	"strings"
	"testing"
)

// runsOf is a job's history from a string of statuses, NEWEST FIRST, one
// letter each: o ok, f failed, t timeout, x offline, s skipped, w waiting.
// Each run's ID is its position from the oldest (so LastOK names it).
func runsOf(statuses string) []Run {
	names := map[rune]string{'o': StatusOK, 'f': StatusFailed, 't': StatusTimeout, 'x': StatusOffline, 's': StatusSkipped, 'w': StatusWaiting}
	out := make([]Run, 0, len(statuses))
	for i, c := range statuses {
		out = append(out, Run{ID: int64(len(statuses) - i), Status: names[c]})
	}
	return out
}

// TestSummarizeCountsTheStreakAndTheLastSuccess (a): the streak is the
// failures in a row ending with the run (any failure status: timeout and
// offline count), skipped and waiting runs passed over; the good runs before
// it are counted; the last success is the newest ok run before it.
func TestSummarizeCountsTheStreakAndTheLastSuccess(t *testing.T) {
	for _, c := range []struct {
		hist                 string
		streak, good, lastOK int
		first                bool
	}{
		{"f", 1, 0, 0, true},
		{"fss", 1, 0, 0, true},
		{"fooo", 1, 3, 3, false},
		{"fsooo", 1, 3, 3, false},
		{"fwoof", 1, 2, 3, false},
		{"ffto", 3, 1, 1, false},
		{"fxsfoffo", 3, 1, 4, false},
		{"fff", 3, 0, 0, false},
		{"o", 0, 0, 0, true},
		{"ofo", 0, 0, 1, false},
		{"offo", 0, 0, 1, false},
		{"wwfo", 0, 0, 1, false},
		{"w", 0, 0, 0, true},
	} {
		got := Summarize(runsOf(c.hist))
		lastOK := 0
		if got.LastOK != nil {
			lastOK = int(got.LastOK.ID)
		}
		if got.Streak != c.streak || got.GoodBefore != c.good || lastOK != c.lastOK || got.FirstRun != c.first {
			t.Errorf("%q: streak %d good %d lastOK %d first %v; want %d %d %d %v", c.hist, got.Streak, got.GoodBefore, lastOK, got.FirstRun, c.streak, c.good, c.lastOK, c.first)
		}
	}
	if got := Summarize(nil); got.Streak != 0 || got.LastOK != nil {
		t.Errorf("no history: %+v", got)
	}
}

// TestJobStateIsTheListsWords: the job list's words for paused and failing
// on purpose, each and both.
func TestJobStateIsTheListsWords(t *testing.T) {
	for _, c := range []struct {
		paused, expect bool
		want           string
	}{
		{false, false, ""}, {true, false, "Paused"}, {false, true, "fails on purpose (test)"}, {true, true, "Paused · fails on purpose (test)"},
	} {
		if got := JobState(c.paused, c.expect); got != c.want {
			t.Errorf("JobState(%v, %v) = %q; want %q", c.paused, c.expect, got, c.want)
		}
	}
	if !strings.Contains(StateExpectFailure, "on purpose") {
		t.Fatal("the expected-failure words changed")
	}
}
