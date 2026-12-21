package askdrive

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/askq"
)

// TestAPickerQuotedInThe2_1_353InputBoxIsNoPicker: a picker's lines typed into
// Claude Code 2.1.353's input box (testdata/not-picker-quote-in-box-100: a
// REAL capture, synthetic text — the box's continuation lines are indented two
// columns, as the picker's are, and the quoted footer sits among the screen's
// bottom three lines) are NOT a picker: the box lies between the screen's
// last two rules, and a 2.1.353 picker's header is always below the last one.
// Read as a picker, ccdialog would withhold the prompt's Enter for ever and
// Cancel would send its Escape into Claude Code.
func TestAPickerQuotedInThe2_1_353InputBoxIsNoPicker(t *testing.T) {
	quote := fixture(t, "not-picker-quote-in-box-100-2.1.353")
	if got := Parse(quote).Kind; got != None {
		t.Errorf("a picker quoted in the input box parses as %v, want None", got)
	}
	cp := &countPane{Pane: &rawPane{s: quote}}
	if _, err := Cancel(context.Background(), cp, fast); !errors.Is(err, ErrNoPicker) || cp.count() != 0 {
		t.Errorf("Cancel on a quote in the input box: %v, sent %d", err, cp.count())
	}
	// The control: the same lines as the CLI draws a picker — under the
	// screen's last rule — are one.
	if got := Parse(fixture(t, "single-q-100-2.1.353")).Kind; got != Question {
		t.Errorf("the control: a real picker parses as %v", got)
	}
}

// The four-question ask with long headers (testdata/tabwrap-*-2.1.353, REAL
// captures at the width each name ends in): the tab bar is wider than the pane
// and the CLI wraps it — at a tab's edge, each further line three columns in
// ("   Step 1: DB   Release plan   Submit"); at 30 columns the footer is
// "esc to cancel" alone. "Step 1: DB" holds a colon, which the review draws
// as "  Step 1: DB:    Beta".
var (
	tabwrapOpts = []askq.Option{{Label: "Alpha", Description: "First"}, {Label: "Beta", Description: "Second"}}
	tabwrap4    = []askq.Question{
		{Question: "Which database first?", Header: "Database one", Options: tabwrapOpts},
		{Question: "Which cache?", Header: "Cache layers", Options: tabwrapOpts},
		{Question: "Which step?", Header: "Step 1: DB", Options: tabwrapOpts},
		{Question: "Which plan?", Header: "Release plan", Options: tabwrapOpts},
	}
	tabwrapBeta = []Choice{{Picks: []int{1}}, {Picks: []int{1}}, {Picks: []int{1}}, {Picks: []int{1}}}
)

// TestAWrappedTabBarAndAColonInAHeaderAreRead: every tab-wrapped capture
// reads as its state, the review with the colon-holding header too; and the
// ask is driven on the real screens, the review's "1" last.
func TestAWrappedTabBarAndAColonInAHeaderAreRead(t *testing.T) {
	q := func(i int) Want { return Want{Kind: Question, Q: i, Cursor: 1} }
	answers := Answers(tabwrap4, tabwrapBeta)
	for _, c := range []struct {
		file string
		want Want
	}{
		{"tabwrap-q1-30", q(0)}, {"tabwrap-q1-40", q(0)}, {"tabwrap-q1-45", q(0)}, {"tabwrap-q1-51", q(0)},
		{"tabwrap-q1-60", q(0)}, {"tabwrap-q1-72", q(0)}, {"tabwrap-q2-45", q(1)}, {"tabwrap-q3-45", q(2)},
		{"tabwrap-q4-45", q(3)}, {"tabwrap-review-45", Want{Kind: Review}}, {"colon-review-100", Want{Kind: Review}},
	} {
		s := Parse(fixture(t, c.file+"-2.1.353"))
		if err := Match(s, c.want, tabwrap4, answers); err != nil {
			t.Errorf("%s: %v\n  parsed %+v", c.file, err, s)
		}
		if len(s.Tabs) != 4 || s.Tabs[2].Header != "Step 1: DB" {
			t.Errorf("%s: tabs %+v", c.file, s.Tabs)
		}
		if c.want.Kind == Review && (len(s.Review) != 4 || s.Review[2].Header != "Step 1: DB" || s.Review[2].Answer != "Beta") {
			t.Errorf("%s: review %+v", c.file, s.Review)
		}
	}
	var scr []string
	for _, f := range []string{"tabwrap-q1-45", "tabwrap-q2-45", "tabwrap-q3-45", "tabwrap-q4-45", "tabwrap-review-45", "tabwrap-done-100"} {
		scr = append(scr, fixture(t, f+"-2.1.353"))
	}
	sp := &scriptPane{screens: scr}
	if err := Drive(context.Background(), sp, tabwrap4, tabwrapBeta, fast); err != nil {
		t.Fatalf("the wrapped-tab ask: %v (sent %q)", err, sp.sent)
	}
	if got := strings.Join(sp.sent, "|"); got != "2|2|2|2|1" {
		t.Fatalf("sent %q", got)
	}
}

// TestAChangedFooterIsUnrecognisedNotNoPicker: a picker whose footer the
// parser does not know — but whose header it does, and whose footer still
// starts or ends as the CLI's do — reads Unknown (the card says the CLI may
// have changed), not None (no picker), on either layout.
func TestAChangedFooterIsUnrecognisedNotNoPicker(t *testing.T) {
	for _, c := range []struct{ file, from, to string }{
		{"multi-q", "Enter to select · ↑/↓ to navigate · Esc to cancel", "Enter to select, ↑/↓ to navigate, Esc to cancel"},
		{"multi-q-100-2.1.353", "  ↑/↓ to navigate · space to toggle · esc to cancel", "  ↑/↓ to move · x to tick · esc to cancel"},
		{"single-q-100-2.1.353", "  ↑/↓ to navigate · enter to select · esc to cancel", "  tab to cycle · enter to pick · esc to cancel"},
	} {
		real := fixture(t, c.file)
		changed := strings.Replace(real, c.from, c.to, 1)
		if changed == real {
			t.Fatalf("%s has no %q", c.file, c.from)
		}
		if got := Parse(changed).Kind; got != Unknown {
			t.Errorf("%s with the footer %q parses as %v, want Unknown", c.file, c.to, got)
		}
	}
}
