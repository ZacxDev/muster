package askdrive

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/askq"
)

// CLAUDE CODE 2.1.353. The testdata/*-2.1.353 screens are REAL: tmux
// capture-pane -p -J of Claude Code 2.1.353's picker in a scratch session on
// a private tmux server, synthetic text, at the width the name ends in (the
// pane's height where it ends AxB), each the moment after the step its name
// says, cut to the picker (clipped-80x20 is the whole pane; *-done the
// transcript's answer and the prompt). The picker changed in every line: see
// Layout353. These are the screens production's answers were refused on
// ("no-picker"): before this layout was known, every one parsed as no picker.

var (
	// petsCD is the narrow (51-column) ask's second question.
	petsCD = askq.Question{Question: "Which pets do you have?", Header: "Pets", MultiSelect: true,
		Options: []askq.Option{{Label: "Cat", Description: "Feline"}, {Label: "Dog", Description: "Canine"}}}
	two353 = []askq.Question{lcolor, petsCD}
	// The answers the captures' reviews list.
	three353Choices = []Choice{{Picks: []int{1}}, {Picks: []int{1}, Other: "a hamster"}, {Picks: []int{1}}}
	long353Choices  = []Choice{{Picks: []int{0}}, {Other: longerText}, {Picks: []int{0}}}
)

// TestParseReadsThe2_1_353Screens: every 2.1.353 capture reads as the state
// it is in — and, the control, not as its neighbour.
func TestParseReadsThe2_1_353Screens(t *testing.T) {
	q := func(i, cur int, checked []int, text string) Want {
		return Want{Kind: Question, Q: i, Cursor: cur, Checked: checked, Text: text}
	}
	cases := []struct {
		file    string
		qs      []askq.Question
		want    Want
		answers map[string]string
	}{
		{"single-q-80", []askq.Question{color4}, q(0, 1, nil, ""), nil},
		{"single-q-100", []askq.Question{color4}, q(0, 1, nil, ""), nil},
		{"single-q-120", []askq.Question{color4}, q(0, 1, nil, ""), nil},
		{"single-down-100", []askq.Question{color4}, q(0, 2, nil, ""), nil},
		{"single-textrow-100", []askq.Question{color4}, q(0, 5, nil, ""), nil},
		{"single-typed-100", []askq.Question{color4}, q(0, 5, nil, "teal, mostly"), nil},
		{"titled-single-100", []askq.Question{lcolor}, q(0, 1, nil, ""), nil},
		// A titled session's rule at the bottom of an 80x23 pane, blank lines
		// between it and the footer (the liveclaude run's own capture).
		{"titled-q3-80x23", three, q(2, 1, nil, ""), nil},
		{"multi-q-100", []askq.Question{pets}, q(0, 1, nil, ""), nil},
		{"multi-toggled1-100", []askq.Question{pets}, q(0, 1, []int{1}, ""), nil},
		{"multi-toggled-100", []askq.Question{pets}, q(0, 1, []int{1, 3}, ""), nil},
		{"multi-down1-100", []askq.Question{pets}, q(0, 2, []int{1, 3}, ""), nil},
		{"multi-down2-100", []askq.Question{pets}, q(0, 3, []int{1, 3}, ""), nil},
		{"multi-textrow-100", []askq.Question{pets}, q(0, 4, []int{1, 3}, ""), nil},
		{"multi-typed-100", []askq.Question{pets}, q(0, 4, []int{1, 3, 4}, "a hamster"), nil},
		{"multi-submitrow-100", []askq.Question{pets}, q(0, 0, []int{1, 3, 4}, "a hamster"), nil},
		{"three-q1-100", three, q(0, 1, nil, ""), nil},
		{"three-q2-100", three, q(1, 1, nil, ""), nil},
		{"three-q2-toggled-100", three, q(1, 1, []int{2}, ""), nil},
		{"three-q2-typed-100", three, q(1, 4, []int{2, 4}, "a hamster"), nil},
		{"three-q2-next-100", three, q(1, 0, []int{2, 4}, "a hamster"), nil},
		{"three-q3-100", three, q(2, 1, nil, ""), nil},
		{"three-review-100", three, Want{Kind: Review}, Answers(three, three353Choices)},
		{"long-q1-80", long3, q(0, 1, nil, ""), nil},
		{"long-q2-80", long3, q(1, 1, nil, ""), nil},
		{"long-q2-100", long3, q(1, 1, nil, ""), nil},
		{"long-q2-120", long3, q(1, 1, nil, ""), nil},
		{"long-q2-typed-80", long3, q(1, 3, nil, longText), nil},
		{"long-q2-typed-100", long3, q(1, 3, nil, longText), nil},
		{"long-q2-midword-80", long3, q(1, 3, nil, longerText), nil},
		{"long-q2-midword-100", long3, q(1, 3, nil, longerText), nil},
		{"long-q2-midword-120", long3, q(1, 3, nil, longerText), nil},
		{"long-q3-80", long3, q(2, 1, nil, ""), nil},
		{"long-review-80", long3, Want{Kind: Review}, Answers(long3, long353Choices)},
		{"long-review-120", long3, Want{Kind: Review}, Answers(long3, long353Choices)},
		{"multi-longlabel-80", []askq.Question{lfix}, q(0, 1, nil, ""), nil},
		{"multi-longlabel-typed-80", []askq.Question{lfix}, q(0, 3, []int{3}, longText), nil},
		{"boxrule-80-160", boxrule3, q(0, 1, nil, ""), nil},
		{"boxrule-81-160", boxrule3, q(1, 1, nil, ""), nil},
		{"boxrule-114-160", boxrule3, q(2, 1, nil, ""), nil},
		{"boxrule-review-160", boxrule3, Want{Kind: Review}, map[string]string{ob80.Question: "No", ob81.Question: "No", ob114.Question: "Friday"}},
		{"two-q1-51", two353, q(0, 1, nil, ""), nil},
		{"two-q2-51", two353, q(1, 1, nil, ""), nil},
		{"two-q2-text-51", two353, q(1, 3, nil, ""), nil},
		{"two-q2-next-51", two353, q(1, 0, nil, ""), nil},
		{"two-review-51", two353, Want{Kind: Review}, map[string]string{lcolor.Question: "Red", petsCD.Question: "Cat"}},
		{"single-done-100", []askq.Question{color4}, Want{Kind: None}, nil},
		{"single-chosen-done-100", []askq.Question{color4}, Want{Kind: None}, nil},
		{"multi-done-100", []askq.Question{pets}, Want{Kind: None}, nil},
		{"three-done-100", three, Want{Kind: None}, nil},
		{"boxrule-done-160", boxrule3, Want{Kind: None}, nil},
	}
	for _, c := range cases {
		file := c.file + "-2.1.353"
		s := Parse(fixture(t, file))
		if err := Match(s, c.want, c.qs, c.answers); err != nil {
			t.Errorf("%s: %v\n  parsed %+v", file, err, s)
			continue
		}
		if strings.ContainsAny(s.Question, vbars) {
			t.Errorf("%s: the box is still in the question: %q", file, s.Question)
		}
		// The controls: not the neighbouring cursor; a review not with other
		// answers.
		switch c.want.Kind {
		case Question:
			other := c.want
			other.Cursor = (c.want.Cursor + 1) % 5
			if Match(s, other, c.qs, nil) == nil {
				t.Errorf("%s: also matched %s", file, other)
			}
		case Review:
			wrong := map[string]string{}
			for k, v := range c.answers {
				wrong[k] = v
			}
			wrong[c.qs[0].Question] += "x"
			if Match(s, c.want, c.qs, wrong) == nil {
				t.Errorf("%s: also matched the answers %v", file, wrong)
			}
		}
	}
	// The review names each question by its HEADER (not its text): an item
	// headed otherwise is another question's answer, though the tab bar above
	// it is right — and the answer the same.
	real := fixture(t, "three-review-100-2.1.353")
	other := strings.Replace(real, "  Pets:   Dog, a hamster", "  Pest:   Dog, a hamster", 1)
	if other == real {
		t.Fatal("three-review-100-2.1.353 has no Pets item to rename")
	}
	if err := Match(Parse(other), Want{Kind: Review}, three, Answers(three, three353Choices)); err == nil {
		t.Error("a review item headed \"Pest\" matched the question headed \"Pets\"")
	}
}

// TestThe2_1_353ScreensThatAreNotAPickerAreNot: 2.1.353's permission prompt
// (indented one column, " ❯ 1. Yes", its footer " tab to amend · … · esc to
// cancel") is no picker; a picker taller than the pane (its top cut off, the
// CLI's "↑ N more lines" over the footer) is Clipped; a 2.1.353 picker whose
// rows are drawn some other way is Unknown — a picker muster cannot read, not
// "no picker".
func TestThe2_1_353ScreensThatAreNotAPickerAreNot(t *testing.T) {
	if got := Parse(fixture(t, "not-picker-permission-100-2.1.353")).Kind; got != None {
		t.Errorf("the 2.1.353 permission prompt parses as %v, want None", got)
	}
	if got := Parse(fixture(t, "clipped-80x20-2.1.353")).Kind; got != Clipped {
		t.Errorf("the clipped 2.1.353 picker parses as %v, want Clipped", got)
	}
	// The control: numbered rows over the footer, no header — but no "↑ N
	// more lines" either — is not a picker taller than the pane (Cancel would
	// send its Escape into it).
	headless := strings.Replace(fixture(t, "multi-q-100-2.1.353"), "  Ask · Pets\n", "\n", 1)
	if headless == fixture(t, "multi-q-100-2.1.353") {
		t.Fatal("multi-q-100-2.1.353 has no header to take off")
	}
	if got := Parse(headless).Kind; got == Clipped {
		t.Errorf("rows and a footer without the CLI's \"more lines\" parse as Clipped")
	}
	changed := fixture(t, "multi-q-100-2.1.353")
	for _, r := range []string{"1. [ ] Cat", "2. [ ] Dog", "3. [ ] Fish", "4. [ ] Type something else"} {
		if !strings.Contains(changed, r) {
			t.Fatalf("multi-q-100-2.1.353 has no %q", r)
		}
		changed = strings.Replace(changed, r, strings.Replace(r, ". [ ]", ") ( )", 1), 1)
	}
	if got := Parse(changed).Kind; got != Unknown {
		t.Errorf("a 2.1.353 capture with changed rows parses as %v, want Unknown", got)
	}
	sp := &staticPane{screen: changed}
	if err := Drive(context.Background(), sp, []askq.Question{pets}, []Choice{{Picks: []int{0}}}, fast); !errors.Is(err, ErrUnrecognised) || sp.sent != 0 {
		t.Errorf("an unrecognised 2.1.353 picker: %v, sent %d", err, sp.sent)
	}
}

// TestDriveAnswersTheReal2_1_353Screens walks real 2.1.353 asks through
// Drive, screen by screen as the CLI drew them after each key: every key is
// sent, the measured ones, and the last leaves the picker gone. The
// one-question multi-select ask is submitted by its Submit row's Enter — on
// 2.1.353 there is no review screen and no "1" after it.
func TestDriveAnswersTheReal2_1_353Screens(t *testing.T) {
	D, E := KeyDown, KeyEnter
	for _, c := range []struct {
		name    string
		qs      []askq.Question
		cs      []Choice
		screens []string
		keys    []string
	}{
		{"single-select, a digit", []askq.Question{color4}, []Choice{{Picks: []int{1}}},
			[]string{"single-q-100", "single-chosen-done-100"}, []string{"2"}},
		{"single-select, own words", []askq.Question{color4}, []Choice{{Other: "teal, mostly"}},
			[]string{"single-q-100", "single-textrow-100", "single-typed-100", "single-done-100"}, []string{"5", "teal, mostly", E}},
		{"one multi-select question, own words too: no review", []askq.Question{pets}, []Choice{{Picks: []int{0, 2}, Other: "a hamster"}},
			[]string{"multi-q-100", "multi-toggled1-100", "multi-toggled-100", "multi-down1-100", "multi-down2-100", "multi-textrow-100",
				"multi-typed-100", "multi-submitrow-100", "multi-done-100"},
			[]string{"1", "3", D, D, D, "a hamster", D, E}},
		{"three questions, bare, boxed, boxed, and the review", boxrule3, []Choice{{Picks: []int{1}}, {Picks: []int{1}}, {Picks: []int{1}}},
			[]string{"boxrule-80-160", "boxrule-81-160", "boxrule-114-160", "boxrule-review-160", "boxrule-done-160"}, []string{"2", "2", "2", "1"}},
	} {
		var scr []string
		for _, f := range c.screens {
			scr = append(scr, fixture(t, f+"-2.1.353"))
		}
		sp := &scriptPane{screens: scr}
		if err := Drive(context.Background(), sp, c.qs, c.cs, fast); err != nil {
			t.Errorf("%s: %v (sent %q)", c.name, err, sp.sent)
			continue
		}
		if strings.Join(sp.sent, "|") != strings.Join(c.keys, "|") {
			t.Errorf("%s: sent %q, want %q", c.name, sp.sent, c.keys)
		}
	}
}
