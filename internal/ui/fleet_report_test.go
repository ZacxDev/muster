package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plainscan"
)

// fleetReportTestView is a report with a session in each of two
// repositories and one with none, a session with no name, an omitted count,
// and the two technical details the page keeps behind an ⓘ: where a session
// ran, and the report's gaps. Every value is an invented placeholder.
func fleetReportTestView() FleetReportView {
	now := time.Date(2000, 1, 3, 12, 0, 0, 0, time.UTC)
	return FleetReportView{Window: "48h", Now: now, Count: 3, Omitted: 2,
		Gaps: []string{"host hostgamma has been offline since 2000-01-01T05:00:00Z: whether its sessions are still running is unknown"},
		Repos: FleetReportRepos([]FleetReportSession{
			{Name: "Gizmo export", RepoKey: "acme/gizmo", RepoName: "acme/gizmo", State: "active",
				First: now.Add(-3 * time.Hour), Last: now.Add(-10 * time.Minute),
				Current: &FleetReportFocus{Title: "Testing the gizmo export", Description: "Running the export tests against a sample file.",
					At: now.Add(-20 * time.Minute)},
				Worked: []string{"Wiring the gizmo export button", "Testing the gizmo export"},
				PRs:    []string{"Pull request #12 in acme/gizmo"}, Where: "work:1 @ hostalpha"},
			{Name: "", State: "waiting", First: now.Add(-5 * time.Hour), Last: now.Add(-4 * time.Hour)},
		})}
}

// TestTheWorkReportPageIsPlainInItsTopLayer: what a person reads without
// opening an ⓘ is exactly the page's plain words — the heading, the picker,
// the coverage sentence, each repository's section and card — pinned whole;
// no jargon scan finds anything in it; and where a session ran and the gaps
// are present in the document only inside their ⓘ sheets.
func TestTheWorkReportPageIsPlainInItsTopLayer(t *testing.T) {
	var b strings.Builder
	if err := RenderFleetReport(&b, fleetReportTestView()); err != nil {
		t.Fatal(err)
	}
	page := b.String()
	texts, err := plainscan.TopLayerTexts(page)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range texts {
		if m := plainscan.Jargon(s); m != "" {
			t.Errorf("the top layer says %q (%q)", s, m)
		}
	}
	want := strings.Join([]string{
		"Work report", "What each of your sessions worked on, and what it is doing now, by repository.",
		"Show", "The last day", "The last 12 hours", "The last 2 days", "The last 4 days", "Show report",
		"3 sessions worked in this time. 2 more were left out to keep the report short.",
		"What this report could not see", "What this report could not see",
		"acme/gizmo", "acme/gizmo", "1 session: 1 working now",
		"Gizmo export", "Working now",
		"Where this session ran", "Where this session ran",
		"Testing the gizmo export", "Running the export tests against a sample file.",
		"Started 3 h ago", "·", "last active 10 min ago",
		"Earlier in this window", "Wiring the gizmo export button",
		"Pull request #12 in acme/gizmo",
		"Other", "Other", "1 session: 1 waiting on you",
		"A session muster no longer lists", "Waiting on you",
		"Started 5 h ago", "·", "last active 4 h ago",
	}, " | ")
	if got := strings.Join(texts, " | "); got != want {
		t.Errorf("the top layer reads\n  %q\nwant\n  %q", got, want)
	}
	// The details are in the document — behind their ⓘ, not dropped.
	for _, detail := range []string{"work:1 @ hostalpha", "hostgamma has been offline"} {
		if !strings.Contains(page, detail) {
			t.Errorf("the page lacks %q behind its ⓘ", detail)
		}
	}
	// The picked window is the selected choice.
	if !strings.Contains(page, `<option value="48h" selected>`) {
		t.Errorf("the picker does not select 48h:\n%s", page)
	}
}

// frSession is a card for the grouping tests: name, repository key (its
// name is the key spelled upper-case, so a heading drawn from the key rather
// than the name is visible), state and how many minutes ago it was last
// active.
func frSession(name, key, state string, minsAgo int) FleetReportSession {
	now := time.Date(2000, 1, 3, 12, 0, 0, 0, time.UTC)
	return FleetReportSession{Name: name, RepoKey: key, RepoName: strings.ToUpper(key), State: state,
		Last: now.Add(-time.Duration(minsAgo) * time.Minute)}
}

// TestFleetReportReposOrdersWaitingFirstThenRecentOtherLast: one section per
// repository; a section with something waiting on the owner comes before a
// more recently active one with nothing waiting; the rest by most recent
// activity; the sessions with no repository last, under "Other", even when
// they are the most recent and waiting. Within a section: waiting, working,
// finished, each most recently active first. Each section's counts say how
// many sessions it holds and how many wait, work or finished.
func TestFleetReportReposOrdersWaitingFirstThenRecentOtherLast(t *testing.T) {
	repos := FleetReportRepos([]FleetReportSession{
		frSession("tern", "acme/tern", "active", 1),
		frSession("heron-old", "acme/heron", "ended", 50),
		frSession("loose", "", "waiting", 0),
		frSession("heron-new", "acme/heron", "ended", 5),
		frSession("plover", "acme/plover", "active", 30),
		frSession("heron-ask", "acme/heron", "waiting", 90),
		frSession("heron-busy", "acme/heron", "active", 70),
	})
	var got []string
	for _, r := range repos {
		var names []string
		for _, s := range r.Sessions {
			names = append(names, s.Name)
		}
		got = append(got, r.Name+" ("+FleetReportRepoCounts(r.Sessions)+"): "+strings.Join(names, ","))
	}
	want := strings.Join([]string{
		"ACME/HERON (4 sessions: 1 waiting on you, 1 working now, 2 finished): heron-ask,heron-busy,heron-new,heron-old",
		"ACME/TERN (1 session: 1 working now): tern",
		"ACME/PLOVER (1 session: 1 working now): plover",
		"Other (1 session: 1 waiting on you): loose",
	}, " | ")
	if g := strings.Join(got, " | "); g != want {
		t.Errorf("sections\n  %s\nwant\n  %s", g, want)
	}
}

// fleetReportCardPage renders one card in a one-section report.
func fleetReportCardPage(t *testing.T, s FleetReportSession, now time.Time) string {
	t.Helper()
	var b strings.Builder
	if err := RenderFleetReport(&b, FleetReportView{Window: "24h", Now: now, Count: 1,
		Repos: FleetReportRepos([]FleetReportSession{s})}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestTheWorkReportCardLeadsWithItsCurrentFocus: a card's current focus —
// title, description, and its age through FocusAgeOf (none under a day, "2d"
// at two days, "5d" and stale at five) — sits at the top of the card, above
// the times; the window's other titles are inside a closed <details>, the
// current one not repeated there; a session with no focus draws no focus
// block and no placeholder; focus text is escaped, never markup.
func TestTheWorkReportCardLeadsWithItsCurrentFocus(t *testing.T) {
	now := time.Date(2000, 1, 3, 12, 0, 0, 0, time.UTC)
	card := func(at time.Time) FleetReportSession {
		return FleetReportSession{Name: "Kestrel", RepoKey: "acme/kestrel", RepoName: "acme/kestrel", State: "active",
			First: now.Add(-6 * time.Hour), Last: now.Add(-time.Hour),
			Current: &FleetReportFocus{Title: "Tuning the kestrel cache", Description: "Measuring hits & misses where x < y.", At: at},
			Worked:  []string{"Sketching the kestrel layout", "Tuning the kestrel cache"}}
	}
	for _, c := range []struct {
		name  string
		at    time.Time
		age   string
		stale bool
	}{
		{"an hour old", now.Add(-time.Hour), "", false},
		{"two days old", now.Add(-50 * time.Hour), "2d", false},
		{"five days old", now.Add(-5*24*time.Hour - time.Hour), "5d", true},
	} {
		page := fleetReportCardPage(t, card(c.at), now)
		focusAt := strings.Index(page, FleetReportFocusAttr)
		timesAt := strings.Index(page, "Started ")
		if focusAt < 0 || timesAt < 0 || focusAt > timesAt {
			t.Errorf("%s: the focus block is not above the times (%d, %d):\n%s", c.name, focusAt, timesAt, page)
		}
		block := page[strings.LastIndex(page[:focusAt], "<div"):timesAt] // from the block's own tag
		if !strings.Contains(block, ">Tuning the kestrel cache<") || !strings.Contains(block, "Measuring hits &amp; misses where x &lt; y.") {
			t.Errorf("%s: the focus block lacks its title or escaped description: %s", c.name, block)
		}
		gotAge := ""
		if i := strings.Index(block, `data-focus-age=""`); i >= 0 {
			rest := block[i:]
			rest = rest[strings.Index(rest, ">")+1:]
			gotAge = rest[:strings.Index(rest, "<")]
		}
		wantAge := ""
		if c.age != "" {
			wantAge = "· " + c.age
		}
		if gotAge != wantAge {
			t.Errorf("%s: age %q; want %q", c.name, gotAge, wantAge)
		}
		if got := strings.Contains(block, `data-focus-stale`) && strings.Contains(block, FocusStaleClass); got != c.stale {
			t.Errorf("%s: stale %v; want %v: %s", c.name, got, c.stale, block)
		}
		// The earlier titles: a closed <details>, the current title not in it.
		d := strings.Index(page, "<details "+FleetReportEarlierAttr)
		if d < 0 {
			t.Fatalf("%s: no earlier titles <details>:\n%s", c.name, page)
		}
		earlier := page[d : d+strings.Index(page[d:], "</details>")]
		if strings.Contains(earlier, " open") || !strings.Contains(earlier, "Earlier in this window") ||
			!strings.Contains(earlier, "Sketching the kestrel layout") || strings.Contains(earlier, "Tuning the kestrel cache") {
			t.Errorf("%s: earlier titles %s", c.name, earlier)
		}
		if strings.Count(page, "Tuning the kestrel cache") != 1 {
			t.Errorf("%s: the current title is drawn %d times", c.name, strings.Count(page, "Tuning the kestrel cache"))
		}
	}

	// No focus: no block, no placeholder; the window's titles still under
	// the closed <details>.
	s := card(time.Time{})
	s.Current = nil
	page := fleetReportCardPage(t, s, now)
	texts, err := plainscan.TopLayerTexts(page)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page, FleetReportFocusAttr) {
		t.Errorf("a session with no focus draws a focus block:\n%s", page)
	}
	want := "Kestrel | Working now | Started 6 h ago | · | last active 1 h ago | Earlier in this window | " +
		"Sketching the kestrel layout | Tuning the kestrel cache"
	if got := strings.Join(texts, " | "); !strings.HasSuffix(got, want) {
		t.Errorf("a card with no focus reads\n  %q\nwant it to end\n  %q", got, want)
	}
}

// TestTheWorkReportPageSaysWhenNothingWorked: no session is one plain
// sentence, and an unreadable report is its own sentence with no coverage.
func TestTheWorkReportPageSaysWhenNothingWorked(t *testing.T) {
	for _, c := range []struct {
		v    FleetReportView
		want string
		not  string
	}{
		{FleetReportView{Window: "24h"}, "No session worked in this time.", FleetReportCoverageTestID},
		{FleetReportView{Window: "24h", Unavailable: "The report could not be read just now. Try again in a minute."},
			"The report could not be read just now. Try again in a minute.", FleetReportEmptyTestID},
	} {
		var b strings.Builder
		if err := RenderFleetReport(&b, c.v); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(b.String(), c.want) || strings.Contains(b.String(), c.not) {
			t.Errorf("%+v: the page lacks %q or carries %q:\n%s", c.v, c.want, c.not, b.String())
		}
	}
}

// TestFleetReportWindowForReadsOnlyThePickersChoices: the picker's values
// and "" (the default, the last day) are read; anything else is not.
func TestFleetReportWindowForReadsOnlyThePickersChoices(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 24 * time.Hour, "24h": 24 * time.Hour, "12h": 12 * time.Hour, "48h": 48 * time.Hour, "96h": 96 * time.Hour} {
		if w, ok := FleetReportWindowFor(v); !ok || w.Span != want {
			t.Errorf("%q: %+v %v; want %v", v, w, ok, want)
		}
	}
	for _, v := range []string{"97h", "1h", "5d", "24H"} {
		if _, ok := FleetReportWindowFor(v); ok {
			t.Errorf("%q was read as a choice", v)
		}
	}
}

// TestTheWorkReportCardDrawsFocusTextPlain: the current focus title, its
// description and the earlier titles are summarizer markdown drawn through
// the title rule (textplain.Title) — what a reader of the rendered markdown
// would see, no emphasis, code or link markers — and the current title is
// still not repeated among the earlier ones (compared as stored).
func TestTheWorkReportCardDrawsFocusTextPlain(t *testing.T) {
	now := time.Date(2000, 1, 3, 12, 0, 0, 0, time.UTC)
	page := fleetReportCardPage(t, FleetReportSession{Name: "Marten", RepoKey: "acme/marten", RepoName: "acme/marten", State: "active",
		First: now.Add(-2 * time.Hour), Last: now.Add(-time.Hour),
		Current: &FleetReportFocus{Title: "**Fixing** the `export`", Description: "See [the notes](notes.md) for *why*.", At: now.Add(-time.Hour)},
		Worked:  []string{"Reading the `marten` code", "**Fixing** the `export`"}}, now)
	texts, err := plainscan.TopLayerTexts(page)
	if err != nil {
		t.Fatal(err)
	}
	want := "Marten | Working now | Fixing the export | See the notes for why. | Started 2 h ago | · | last active 1 h ago | " +
		"Earlier in this window | Reading the marten code"
	if got := strings.Join(texts, " | "); !strings.HasSuffix(got, want) {
		t.Errorf("the card reads\n  %q\nwant it to end\n  %q", got, want)
	}
	for _, never := range []string{"**", "`", "](", "*why*"} {
		if strings.Contains(page, never) {
			t.Errorf("the card carries the markdown %q", never)
		}
	}
}

// TestTheWorkReportCardDoesNotRepeatItsName: a session whose name is still
// its current focus title (the name froze from its first title) draws that
// text ONCE, as its heading — compared after the title rule and
// case-insensitively, so "**Fixing** the `EXPORT`" is the name "Fixing the
// export" — and keeps the focus's age and description. CONTROL: a name that
// differs from the title draws both, name first.
//
// Red before: the card read "Fixing the export | Working now | Fixing the
// EXPORT | … · 2d | …", the same words twice in a row.
func TestTheWorkReportCardDoesNotRepeatItsName(t *testing.T) {
	now := time.Date(2000, 1, 3, 12, 0, 0, 0, time.UTC)
	card := func(name string) FleetReportSession {
		return FleetReportSession{Name: name, RepoKey: "acme/osprey", RepoName: "acme/osprey", State: "active",
			First: now.Add(-50 * time.Hour), Last: now.Add(-time.Hour),
			Current: &FleetReportFocus{Title: "**Fixing** the `EXPORT`", Description: "Two sentences. About the export.",
				At: now.Add(-49 * time.Hour)}}
	}
	// The age as the top layer reads it: its tooltip and label, then its text.
	const age = "Summary from 2 days ago | Summary from 2 days ago | · 2d"
	for _, c := range []struct {
		name, want string
	}{
		{"Fixing the export", "Fixing the export | Working now | " + age + " | Two sentences. About the export. | Started 2 days ago"},
		{"Osprey importer", "Osprey importer | Working now | Fixing the EXPORT | " + age + " | Two sentences. About the export. | Started 2 days ago"},
	} {
		texts, err := plainscan.TopLayerTexts(fleetReportCardPage(t, card(c.name), now))
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Join(texts, " | ")
		i := strings.Index(got, c.name)
		if i < 0 || !strings.HasPrefix(got[i:], c.want) {
			t.Errorf("name %q: the card reads\n  %q\nwant from its name\n  %q", c.name, got, c.want)
		}
	}
}
