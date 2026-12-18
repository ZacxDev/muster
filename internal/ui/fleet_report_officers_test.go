package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plainscan"
)

// frOfficerCard is an officer's card on one project's section, its current
// focus restating its role (the summarizer's poor title for an officer),
// written at focusAt. Every value is an invented placeholder.
func frOfficerCard(now, focusAt time.Time, o *FleetReportOfficer) FleetReportSession {
	return FleetReportSession{Name: "officer inbox:wobble #1", RepoKey: FleetReportOfficersKey + "wobble", RepoName: "wobble officers",
		State: "active", First: now.Add(-6 * time.Hour), Last: now.Add(-time.Hour), Officer: o,
		Current: &FleetReportFocus{Title: "Inbox Wobble Queue Work", Description: "Reading the new mail and drafting replies.", At: focusAt}}
}

// TestAnOfficerCardLeadsWithWhatItIsOn: the top layer of an officer's card,
// pinned whole — it leads with the item its instance holds ("Working on: …",
// when it was picked up), else its officer's last finished item ("Last: …",
// when it finished), else its focus title as any card does. With an item
// leading, the focus title (a restated role) is not drawn, its description
// is, and the focus age rule still holds (FocusAgeOf: "5d", muted when
// stale). Plain words throughout (no jargon scan finds anything).
func TestAnOfficerCardLeadsWithWhatItIsOn(t *testing.T) {
	now := time.Date(2000, 1, 3, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-30 * time.Minute)
	stale := now.Add(-5*24*time.Hour - time.Hour)
	nowItem := &FleetReportItem{Title: "Answering the **wobble** inbox", At: now.Add(-20 * time.Minute)}
	lastItem := &FleetReportItem{Title: "Filed the wobble digest", At: now.Add(-3 * time.Hour)}
	tail := "Started 6 h ago | · | last active 1 h ago"
	for _, c := range []struct {
		name    string
		o       *FleetReportOfficer
		focusAt time.Time
		want    string
		lead    string
		stale   bool
	}{
		{"claimed", &FleetReportOfficer{Now: nowItem, Last: lastItem}, fresh,
			"officer inbox:wobble #1 | Working now | Working on: Answering the wobble inbox | Picked up 20 min ago | " +
				"Reading the new mail and drafting replies. | " + tail, "now", false},
		{"claimed, an old focus", &FleetReportOfficer{Now: nowItem}, stale,
			"officer inbox:wobble #1 | Working now | Working on: Answering the wobble inbox | Picked up 20 min ago | " +
				"Summary from 5 days ago, out of date | Summary from 5 days ago, out of date | · 5d | " +
				"Reading the new mail and drafting replies. | " + tail, "now", true},
		{"nothing claimed", &FleetReportOfficer{Last: lastItem}, fresh,
			"officer inbox:wobble #1 | Working now | Last: Filed the wobble digest | Finished 3 h ago | " +
				"Reading the new mail and drafting replies. | " + tail, "last", false},
		{"a claim with no title", &FleetReportOfficer{Now: &FleetReportItem{Title: " \n ", At: now}, Last: lastItem}, fresh,
			"officer inbox:wobble #1 | Working now | Last: Filed the wobble digest | Finished 3 h ago | " +
				"Reading the new mail and drafting replies. | " + tail, "last", false},
		{"no item at all", &FleetReportOfficer{}, fresh,
			"officer inbox:wobble #1 | Working now | Inbox Wobble Queue Work | Reading the new mail and drafting replies. | " + tail, "", false},
		{"not an officer", nil, fresh,
			"officer inbox:wobble #1 | Working now | Inbox Wobble Queue Work | Reading the new mail and drafting replies. | " + tail, "", false},
	} {
		page := fleetReportCardPage(t, frOfficerCard(now, c.focusAt, c.o), now)
		texts, err := plainscan.TopLayerTexts(page)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range texts {
			if m := plainscan.Jargon(s); m != "" {
				t.Errorf("%s: the top layer says %q (%q)", c.name, s, m)
			}
		}
		got := strings.Join(texts, " | ")
		if !strings.HasSuffix(got, c.want) {
			t.Errorf("%s: the card reads\n  %q\nwant it to end\n  %q", c.name, got, c.want)
		}
		if gotLead := strings.Contains(page, FleetReportOfficerAttr+`="`+c.lead+`"`); c.lead != "" && !gotLead {
			t.Errorf("%s: no %s lead marked:\n%s", c.name, c.lead, page)
		}
		if c.lead == "" && strings.Contains(page, FleetReportOfficerAttr) {
			t.Errorf("%s: an officer lead is drawn:\n%s", c.name, page)
		}
		if got := strings.Contains(page, `data-focus-stale`); got != c.stale {
			t.Errorf("%s: stale %v; want %v", c.name, got, c.stale)
		}
		// The lead sits above the focus block, which sits above the times.
		if c.lead != "" {
			l, f, tm := strings.Index(page, FleetReportOfficerAttr), strings.Index(page, FleetReportFocusAttr), strings.Index(page, "Started ")
			if l < 0 || f < 0 || tm < 0 || l > f || f > tm {
				t.Errorf("%s: lead %d, focus %d, times %d: not in that order", c.name, l, f, tm)
			}
		}
	}
}

// TestTheOfficersSectionComesAfterRepositoriesAndBeforeOther: FleetReportRepos
// places a project's officers section among the repositories (by its own
// waiting and activity, like any), the "Officers" section after every one of
// them — even waiting and the most recently active — and Other last, with
// each heading its own.
func TestTheOfficersSectionComesAfterRepositoriesAndBeforeOther(t *testing.T) {
	now := time.Date(2000, 1, 3, 12, 0, 0, 0, time.UTC)
	got := FleetReportRepos([]FleetReportSession{
		{Name: "Loose", State: "waiting", Last: now},
		{Name: "Stray officer", RepoKey: FleetReportOfficersKey, State: "waiting", Last: now.Add(-time.Minute)},
		{Name: "Wobble officer", RepoKey: FleetReportOfficersKey + "wobble", RepoName: "wobble officers", State: "active", Last: now.Add(-2 * time.Hour)},
		{Name: "Gizmo", RepoKey: "acme/gizmo", RepoName: "acme/gizmo", State: "active", Last: now.Add(-time.Hour)},
	})
	var parts []string
	for _, r := range got {
		parts = append(parts, r.Name)
	}
	if strings.Join(parts, " | ") != "acme/gizmo | wobble officers | Officers | Other" {
		t.Fatalf("sections %q", strings.Join(parts, " | "))
	}
}
