package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// The officer full view's pure rules: what the head says of a summary, where
// an item came from in words, the feed's page cut, a schedule's row.

// TestCharterSummaryState: current when written from the current version;
// pending (with or without an earlier one) while one can be written; an
// earlier one shown — never "being written" — when this version failed or
// no key can write one; nothing with no charter or nothing to show.
func TestCharterSummaryState(t *testing.T) {
	cur := builtin.Charter{Text: "Watch the queue.", Version: 3, Summary: "It watches the queue.", SummaryVersion: 3}
	old := builtin.Charter{Text: "Watch the queue.", Version: 3, Summary: "It watched the old queue.", SummaryVersion: 2}
	none := builtin.Charter{Text: "Watch the queue.", Version: 3}
	failedOld := old
	failedOld.SummaryFailed = true
	failedNone := none
	failedNone.SummaryFailed = true
	for _, c := range []struct {
		name     string
		c        builtin.Charter
		canWrite bool
		want     charterSummaryShow
		html     string
	}{
		{"current", cur, true, summaryCurrent, `data-charter-summary="current">It watches the queue.</p>`},
		{"current, no key", cur, false, summaryCurrent, `data-charter-summary="current">It watches the queue.</p>`},
		{"pending, an earlier one", old, true, summaryPending, `data-charter-summary="updating">It watched the old queue.</p><p class="text-xs text-fg2" data-charter-summary-note>Updating it for the latest instructions…</p>`},
		{"pending, none", none, true, summaryPending, `data-charter-summary="pending">Summary is being written…</p>`},
		{"failed, an earlier one", failedOld, true, summaryEarlier, `data-charter-summary="earlier">It watched the old queue.</p>`},
		{"failed, none", failedNone, true, summaryNone, ""},
		{"no key, an earlier one", old, false, summaryEarlier, `data-charter-summary="earlier">It watched the old queue.</p>`},
		{"no key, none", none, false, summaryNone, ""},
		{"no charter", builtin.Charter{Version: 1}, true, summaryNone, ""},
	} {
		got := charterSummaryState(c.c, c.canWrite)
		if got != c.want {
			t.Errorf("%s: state %d, want %d", c.name, got, c.want)
		}
		h := charterHeadHTML(c.c, got)
		if c.html == "" {
			if h != "" {
				t.Errorf("%s: the head draws %q, want nothing", c.name, h)
			}
			continue
		}
		if !strings.Contains(h, c.html) || strings.Contains(h, "rror") || strings.Contains(h, "fail") {
			t.Errorf("%s: the head draws\n%s\nwant it to hold\n%s (and no failure words)", c.name, h, c.html)
		}
	}
}

// TestItemWakeSource pins where each kind of item came from, in words, for
// every enqueue path muster has — and a kind muster never writes is "other
// work", never its raw kind.
func TestItemWakeSource(t *testing.T) {
	for _, c := range []struct {
		kind, origin, runSubject string
		scheduled                bool
		want, words              string
	}{
		{"scheduled.pass", "", "", true, wakeSchedule, "Its schedules"},
		{"digest", "", "", true, wakeSchedule, "Its schedules"},
		{runNowKind, officers.OriginOwner, runNowSubject, false, wakeRunNow, "You pressed Run now"},
		{runNowKind, "", chiefRunNowSubject, false, wakeChiefRun, "Your chief asked it to run"},
		{runNowKind, officers.OriginOwner, "from-the-cli", false, wakeYouQueued, "Work you sent it from one of your sessions or the command line"},
		{"digest", officers.OriginOwner, "", false, wakeYouQueued, "Work you sent it from one of your sessions or the command line"},
		{draftRefusedKind, "", "", false, wakeRefused, "A post it drafted was turned down"},
		{draftRefusedKind, officers.OriginOwner, "", false, wakeRefused, "A post it drafted was turned down"},
		{"plugin.reply", "", "", false, wakeReplies, "Replies to its posts"},
		{builtin.EngagementItemKind, "", "", false, wakeEngagement, "People engaging with its posts"},
		{"plugin.note", "", "", false, wakePlugin, "Messages from an app connected to it"},
		{minderItemKind, "", "", false, wakeSession, "One of your sessions stopped"},
		{"weird.kind", "", "", false, wakeOther, "Other work sent to it"},
	} {
		got := itemWakeSource(c.kind, c.origin, c.runSubject, c.scheduled)
		if got != c.want || wakeLabels[got] != c.words {
			t.Errorf("itemWakeSource(%q, %q, %q, %v) = %q (%q), want %q (%q)", c.kind, c.origin, c.runSubject, c.scheduled, got, wakeLabels[got], c.want, c.words)
		}
	}
	others, scheduled := wakeCounts([]builtin.TriggerGroup{
		{Kind: "scheduled.pass", Scheduled: true, N: 7},
		{Kind: "plugin.reply", N: 2},
		{Kind: "plugin.note", N: 3},
		{Kind: "plugin.poll", N: 1},
	}, 2)
	var got []string
	for _, w := range others {
		got = append(got, w.source+"="+timesWords(w.n))
	}
	if scheduled != 7 || strings.Join(got, " ") != "plugin=4 times chief-message=twice replies=twice" {
		t.Fatalf("wakeCounts: %v, scheduled %d", got, scheduled)
	}
}

// TestCutFeedPage: a page is the first size entries newest first, and every
// further one at the instant of the last kept — so a tie at the boundary is
// never split — with that instant as the next cursor; a short list has none.
func TestCutFeedPage(t *testing.T) {
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	at := func(m int, name string) timelineEntry {
		return timelineEntry{t0.Add(time.Duration(m) * time.Minute), name}
	}
	names := func(p feedPage) string {
		var out []string
		for _, e := range p.entries {
			out = append(out, e.html)
		}
		return strings.Join(out, ",")
	}
	p := cutFeedPage([]timelineEntry{at(1, "a"), at(5, "e"), at(3, "c1"), at(3, "c2"), at(2, "b"), at(4, "d")}, 3)
	if names(p) != "e,d,c1,c2" || !p.next.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("a tie at the boundary: %s next %v; want e,d,c1,c2 next 09:03", names(p), p.next)
	}
	p = cutFeedPage([]timelineEntry{at(1, "a"), at(2, "b")}, 3)
	if names(p) != "b,a" || !p.next.IsZero() {
		t.Fatalf("a short list: %s next %v", names(p), p.next)
	}
	p = cutFeedPage([]timelineEntry{at(1, "a"), at(1, "b"), at(1, "c")}, 2)
	if len(p.entries) != 3 || !p.next.IsZero() {
		t.Fatalf("all tied: %d entries next %v; want all three, no next page", len(p.entries), p.next)
	}
}

// TestScheduleRowSaysItInWords: a schedule's row is its words, next and last
// fire; its cron only behind the ⓘ; a switched-off one says so.
func TestScheduleRowSaysItInWords(t *testing.T) {
	next := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	last := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	row := scheduleRowHTML(officerScope{Owner: 1}, "scout:alpha", builtin.Schedule{Name: "morning", Cron: "0 9 * * 1-5", Kind: "scheduled.pass",
		SubjectKey: "scheduled-morning", Enabled: true, NextFireAt: &next, LastFiredAt: &last}, false)
	top := visibleText(row)
	if !strings.Contains(top, "Weekdays at 09:00 UTC") || !strings.Contains(top, "Next 2026-11-23 09:00 UTC · last ran 2026-11-20 09:00 UTC") || strings.Contains(top, "1-5") {
		t.Fatalf("the row's top layer: %s", top)
	}
	if !strings.Contains(row, "cron 0 9 * * 1-5 (UTC)") || strings.Contains(row, "/delete") {
		t.Fatalf("the row's ⓘ lacks the cron, or a read-only row draws Delete")
	}
	off := visibleText(scheduleRowHTML(officerScope{Owner: 1}, "scout:alpha", builtin.Schedule{Name: "x", Cron: "*/7 * * * *", Enabled: false}, true))
	if !strings.Contains(off, "On a custom timetable (UTC)") || !strings.Contains(off, "Switched off · has not run yet") || !strings.Contains(off, "Delete") {
		t.Fatalf("a switched-off custom schedule: %s", off)
	}
}

// TestSchedulePresetsReadAsTheirScheduleWill: the wizard's and the page's
// preset choices are named by cronspec.Describe — the words How it runs
// shows once the schedule is saved — pinned literally; none reads "custom".
func TestSchedulePresetsReadAsTheirScheduleWill(t *testing.T) {
	want := map[string]string{
		"hourly":   "Every hour, on the hour",
		"daily":    "Every day at 09:00 UTC",
		"weekdays": "Weekdays at 09:00 UTC",
		"weekly":   "Mondays at 09:00 UTC",
	}
	if len(schedulePresets) != len(want) {
		t.Fatalf("%d presets, want %d", len(schedulePresets), len(want))
	}
	for _, p := range schedulePresets {
		if got := presetLabel(p.Cron); got != want[p.Key] {
			t.Errorf("preset %s (%s) reads %q, want %q", p.Key, p.Cron, got, want[p.Key])
		}
	}
}
