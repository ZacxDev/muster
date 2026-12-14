package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plainscan"
)

// fleetReportTestView is a report with a session in each of two states, a
// session with no name, an omitted count, and the two technical details the
// page keeps behind an ⓘ: where a session ran, and the report's gaps. Every
// value is an invented placeholder.
func fleetReportTestView() FleetReportView {
	now := time.Date(2000, 1, 3, 12, 0, 0, 0, time.UTC)
	return FleetReportView{Window: "48h", Now: now, Count: 3, Omitted: 2,
		Gaps: []string{"host hostgamma has been offline since 2000-01-01T05:00:00Z: whether its sessions are still running is unknown"},
		Groups: []FleetReportGroup{
			{Key: "waiting", Heading: "Waiting on you", Sessions: []FleetReportSession{
				{Name: "", First: now.Add(-5 * time.Hour), Last: now.Add(-4 * time.Hour)},
			}},
			{Key: "active", Heading: "Working now", Sessions: []FleetReportSession{
				{Name: "Gizmo export", Project: "acme/gizmo", First: now.Add(-3 * time.Hour), Last: now.Add(-10 * time.Minute),
					Worked: []string{"Wiring the gizmo export button", "Testing the gizmo export"},
					PRs:    []string{"Pull request #12 in acme/gizmo"}, Where: "work:1 @ hostalpha"},
			}},
		}}
}

// TestTheWorkReportPageIsPlainInItsTopLayer: what a person reads without
// opening an ⓘ is exactly the page's plain words — the heading, the picker,
// the coverage sentence, each group and card — pinned whole; no jargon scan
// finds anything in it; and where a session ran and the gaps are present in
// the document only inside their ⓘ sheets.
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
		"Work report", "What each of your sessions worked on, and what it is doing now.",
		"Show", "The last day", "The last 12 hours", "The last 2 days", "The last 4 days", "Show report",
		"3 sessions worked in this time. 2 more were left out to keep the report short.",
		"What this report could not see", "What this report could not see",
		"Waiting on you", "Waiting on you", "1", "A session muster no longer lists",
		"Started 5 h ago", "·", "last active 4 h ago",
		"Working now", "Working now", "1", "Gizmo export", "Project: acme/gizmo",
		"Where this session ran", "Where this session ran",
		"Started 3 h ago", "·", "last active 10 min ago",
		"Worked on", "Wiring the gizmo export button", "Testing the gizmo export",
		"Pull request #12 in acme/gizmo",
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
