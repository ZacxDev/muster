package api

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// THE ACTIVITY TAB'S ROWS AND CHIPS, rendered without a database: an item's
// title (its headline, else its schedule's or its kind's words — never "A
// piece of work"), its detail (the report's sections in order, the summary
// behind a closed Full report), the chips (by outcome, a link's old origin
// name mapped) and which chips are drawn.

// rowTitle is an entry's title as its card draws it.
func rowTitle(t *testing.T, row string) string {
	t.Helper()
	m := regexp.MustCompile(`data-timeline-title>([^<]*)</span>`).FindStringSubmatch(row)
	if m == nil {
		t.Fatalf("no title:\n%s", row)
	}
	return m[1]
}

// TestOfficerActivityRowTitleIsNeverAPieceOfWork: with no headline, an item
// a schedule queued is titled by what its schedule does; one of a kind muster
// has words for by those; any other kind by the kind as words. With a
// headline, the headline. Every kind name here is one no table of the code
// spells, so a fallback to ItemKindWords' default cannot pass.
//
// 🔴 RED at origin/main: every row of a schedule-defined kind read "A piece of
// work: done".
func TestOfficerActivityRowTitleIsNeverAPieceOfWork(t *testing.T) {
	at := time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		it   builtin.ActivityItem
		want string
	}{
		{"a schedule's item", builtin.ActivityItem{Kind: "acme.daily-check", Schedule: "morning-sweep", Status: "done", Outcome: "done"}, "Its morning sweep run"},
		{"a schedule's item, no headline, no_action", builtin.ActivityItem{Kind: "acme.daily-check", Schedule: "evening_digest", Status: "done", Outcome: "no_action"}, "Its evening digest run"},
		{"an unknown kind, no schedule", builtin.ActivityItem{Kind: "acme.weekly-plan", Status: "done", Outcome: "done"}, "Acme weekly plan"},
		{"a known kind", builtin.ActivityItem{Kind: "plugin.reply", Status: "done", Outcome: "done"}, "A reply to one of your posts"},
		{"a headline", builtin.ActivityItem{Kind: "acme.daily-check", Schedule: "morning-sweep", Status: "done", Outcome: "done", Headline: "Liked three posts about the fair"}, "Liked three posts about the fair"},
	} {
		c.it.ID, c.it.At, c.it.Event = 4242, at, builtin.EventFinished
		row := itemEntryHTML(c.it, false, at)
		if got := rowTitle(t, row); got != c.want {
			t.Errorf("%s: titled %q, want %q", c.name, got, c.want)
		}
		if strings.Contains(row, "A piece of work") {
			t.Errorf("%s: the row says A piece of work:\n%s", c.name, row)
		}
	}
	// An item it is working on, of an unknown kind: never the default either.
	w := workingEntryHTML(builtin.ActivityItem{ID: 7, Kind: "acme.weekly-plan", Status: "claimed", Event: builtin.EventWorking, At: at}, "", at)
	if got := rowTitle(t, w); got != "Acme weekly plan" || !strings.Contains(w, ">Working…</span>") {
		t.Errorf("a held item's row: %q\n%s", got, w)
	}
}

// TestOfficerActivityDetailLeadsWithTheReport: the detail draws Needs you,
// Proposes, Did, Checked in that order (only those written) above the time,
// then the schedule line, then the summary inside a CLOSED Full report — a
// long summary appears nowhere else, and the card carries no line of it.
// An item with no report (history) is titled by its fallback, shows only the
// summary's first sentence outside Full report, and the whole inside.
//
// 🔴 RED at origin/main: the whole summary was one paragraph of the sheet and
// the card's three clamped lines.
func TestOfficerActivityDetailLeadsWithTheReport(t *testing.T) {
	at := time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)
	long := strings.Repeat("It read the queue and labelled one more item. ", 40) + "THE TAIL ONLY THE FULL REPORT SHOWS."
	row := itemEntryHTML(builtin.ActivityItem{ID: 51, Kind: "acme.daily-check", Schedule: "morning", Status: "done", Outcome: "done", Event: builtin.EventFinished, At: at,
		Summary: long, Headline: "Answered two comments", Checked: "The comments of the day.", Did: "Replied to two people.", Proposes: "Post the photos on Friday."}, false, at)
	idx := func(s string) int { return strings.Index(row, s) }
	pr, did, chk := idx(`data-timeline-section="proposes"`), idx(`data-timeline-section="did"`), idx(`data-timeline-section="checked"`)
	when, sched, full := idx(`<p class="text-xs text-fg2"><time`), idx(`data-timeline-schedule="morning"`), idx(`data-timeline-full-report`)
	if idx(`data-timeline-section="needs_you"`) >= 0 {
		t.Error("an unwritten section is drawn")
	}
	if pr < 0 || !(pr < did && did < chk && chk < when && when < sched && sched < full) {
		t.Fatalf("the detail's order: proposes %d did %d checked %d time %d schedule %d full report %d\n%s", pr, did, chk, when, sched, full, row)
	}
	details := regexp.MustCompile(`(?s)<details [^>]*data-timeline-full-report>(.*?)</details>`).FindStringSubmatch(row)
	if details == nil || strings.Contains(details[0], " open") || !strings.Contains(details[1], "THE TAIL ONLY THE FULL REPORT SHOWS.") {
		t.Fatalf("the summary is not in a closed Full report:\n%s", row)
	}
	if rest := strings.Replace(row, details[0], "", 1); strings.Contains(rest, "It read the queue") {
		t.Errorf("the summary is drawn outside Full report:\n%s", rest)
	}
	if strings.Contains(row, "data-timeline-line") || !strings.Contains(row, `data-timeline-hint>Post the photos on Friday.</span>`) {
		t.Errorf("the card carries the summary, or not the proposes line")
	}

	// History: no headline, no sections.
	old := itemEntryHTML(builtin.ActivityItem{ID: 52, Kind: "acme.daily-check", Schedule: "morning", Status: "done", Outcome: "done", Event: builtin.EventFinished, At: at,
		Summary: "Checked the board. " + long}, false, at)
	if got := rowTitle(t, old); got != "Its morning run" {
		t.Errorf("history's title: %q", got)
	}
	d := regexp.MustCompile(`(?s)<details [^>]*data-timeline-full-report>.*?</details>`).FindString(old)
	rest := strings.Replace(old, d, "", 1)
	if !strings.Contains(rest, `data-timeline-first>Checked the board.</p>`) || strings.Contains(rest, "It read the queue") || !strings.Contains(d, "THE TAIL ONLY") {
		t.Errorf("history's detail: first sentence outside, whole summary inside:\n%s", old)
	}
}

// TestOfficerActivityFeedQueryMapsOldKinds: the outcome chips' names are
// themselves; the origin chips' old names open Posted (sent) or All (the
// rest); anything else is All.
func TestOfficerActivityFeedQueryMapsOldKinds(t *testing.T) {
	for q, want := range map[string]string{
		"needs_you": "needs_you", "did": "did", "nothing": "nothing", "posted": "posted",
		"sent": "posted", "work": "", "schedule": "", "chief": "", "instructions": "", "bogus": "", "": "",
	} {
		if got := feedQueryOf(httptest.NewRequest("GET", "/officers/x?activity_kind="+q, nil)).kind; got != want {
			t.Errorf("activity_kind=%q is %q, want %q", q, got, want)
		}
	}
}

// TestOfficerActivityChipsHideTheEmpty: only the chips with something to show
// are drawn, after All, in their order — plus the one a link chose; none at
// all when only All would be.
func TestOfficerActivityChipsHideTheEmpty(t *testing.T) {
	keys := func(h string) string {
		var out []string
		for _, m := range regexp.MustCompile(`data-feed-chip="([a-z_]*)"`).FindAllStringSubmatch(h, -1) {
			out = append(out, m[1])
		}
		return strings.Join(out, ",")
	}
	sc := officerScope{Owner: 1}
	for _, c := range []struct {
		current string
		shown   map[string]bool
		want    string
	}{
		{"", map[string]bool{feedDid: true}, ",did"},
		{"", map[string]bool{feedPosted: true, feedNeedsYou: true}, ",needs_you,posted"},
		{"", map[string]bool{feedNeedsYou: true, feedDid: true, feedNothing: true, feedPosted: true}, ",needs_you,did,nothing,posted"},
		{"nothing", map[string]bool{feedDid: true}, ",did,nothing"},
		{"", map[string]bool{}, ""},
	} {
		if got := keys(feedChipsHTML(sc, "scout:alpha", c.current, c.shown)); got != c.want {
			t.Errorf("shown %v current %q: chips %q, want %q", c.shown, c.current, got, c.want)
		}
	}
}

// TestOfficerActivityOutcomeChipWords: each row's chip, from its status and
// outcome.
func TestOfficerActivityOutcomeChipWords(t *testing.T) {
	for _, c := range []struct {
		it        builtin.ActivityItem
		key, word string
	}{
		{builtin.ActivityItem{Event: builtin.EventFinished, Status: "done", Outcome: "done"}, feedDid, "Did something"},
		{builtin.ActivityItem{Event: builtin.EventFinished, Status: "done", Outcome: "no_action"}, feedNothing, "Nothing to do"},
		{builtin.ActivityItem{Event: builtin.EventFinished, Status: "escalated", Outcome: "escalated"}, feedNeedsYou, "Needs you"},
		{builtin.ActivityItem{Event: builtin.EventWorking, Status: "waiting"}, feedNeedsYou, "Needs you"},
		{builtin.ActivityItem{Event: builtin.EventWorking, Status: "claimed"}, "working", "Working…"},
	} {
		if k, w := itemOutcomeChip(c.it); k != c.key || w != c.word {
			t.Errorf("%s/%s/%s: %s %q, want %s %q", c.it.Event, c.it.Status, c.it.Outcome, k, w, c.key, c.word)
		}
	}
}
