package officers

import (
	"testing"
	"time"
)

// TestTheDefaultSnapshotIsTakenAtFiling: a decision filed while its
// officer's defaults are shown only applies its default only if its own
// deadline falls on or after the day they apply; an opinion never; an
// override off at filing never; on at filing always.
func TestTheDefaultSnapshotIsTakenAtFiling(t *testing.T) {
	c, probs := CheckAskContract(validDecisionAsk())
	if len(probs) != 0 {
		t.Fatal(probs)
	}
	first := rolloutDay(1, 9)
	applyDay := first.Add(NoAnswerShowFor)
	on, off := true, false
	for _, tc := range []struct {
		name     string
		c        *AskContract
		override *bool
		deadline time.Time
		applies  bool
		from     *time.Time
	}{
		{"deadline a second before day 14", &c, nil, applyDay.Add(-time.Second), false, &applyDay},
		{"deadline on day 14", &c, nil, applyDay, true, &applyDay},
		{"override off at filing", &c, &off, applyDay.Add(time.Hour), false, nil},
		{"override on at filing", &c, &on, first, true, &time.Time{}},
	} {
		applies, from := DefaultSnapshot(tc.c, tc.override, first, tc.deadline)
		if applies != tc.applies || (from == nil) != (tc.from == nil) || (from != nil && !from.Equal(*tc.from)) {
			t.Errorf("%s: %t %v; want %t %v", tc.name, applies, from, tc.applies, tc.from)
		}
	}
	op, _ := CheckAskContract(validOpinionAsk())
	if applies, _ := DefaultSnapshot(&op, &on, first, applyDay); applies {
		t.Fatal("an opinion's snapshot applies a default")
	}
}

// TestExpiryAppliesOnlyWhatTheSnapshotSaid: the override now can turn a
// filed default OFF, never ON.
func TestExpiryAppliesOnlyWhatTheSnapshotSaid(t *testing.T) {
	on, off := true, false
	for _, tc := range []struct {
		snapshot bool
		override *bool
		want     bool
	}{
		{true, nil, true}, {true, &on, true}, {true, &off, false},
		{false, nil, false}, {false, &on, false}, {false, &off, false},
	} {
		if got := ApplyAtExpiry(tc.snapshot, tc.override); got != tc.want {
			t.Errorf("snapshot %t override %v: %t; want %t", tc.snapshot, tc.override, got, tc.want)
		}
	}
}

// TestNoAnswerNamesAnOptionAsAWholePhrase: with options Yes and No and the
// default Yes, "Nothing happens" and "Knowing you" do not name No (it is
// inside a word), while "otherwise no, it waits" and "NO is worse" do (case
// aside).
func TestNoAnswerNamesAnOptionAsAWholePhrase(t *testing.T) {
	in := AskContractInput{Kind: "decision", Decision: "Post the recap tonight?", WhyNow: "It is due at eight.",
		Options:   []AskOption{{Label: "Yes", Effect: "It goes out at eight."}, {Label: "No", Effect: "It waits for your edit."}},
		Recommend: "Yes", RecommendWhy: "It is ready.", OnExpiry: "Yes"}
	for reason, want := range map[string]string{
		"Nothing happens until you look.": "",
		"Knowing you, it is ready.":       "",
		"Otherwise no, it waits.":         AskCodeNoAnswerConflicts,
		"NO is worse for the slot.":       AskCodeNoAnswerConflicts,
	} {
		in.IfNoAnswer = reason
		_, probs := CheckAskContract(in)
		got := ""
		if len(probs) > 0 {
			got = probs[0].Code
		}
		if got != want || len(probs) > 1 {
			t.Errorf("if_no_answer %q: %+v; want %q", reason, probs, want)
		}
	}
}

// TestAClockReadThatMovesBackNeverEndsTheDay: an ask read with an earlier
// day than the open one neither counts the open day nor resets it.
func TestAClockReadThatMovesBackNeverEndsTheDay(t *testing.T) {
	st := AskContractState{Mode: AskContractWarn, WarnUntil: rolloutDay(28, 0), CleanDays: 2, Day: "2001-02-05"}
	next, m := NextAskContractState(st, rolloutDay(4, 12), false)
	if m != AskContractWarn || next.CleanDays != 2 || next.Day != "2001-02-05" {
		t.Fatalf("a read on the day before: %+v %s; want the open day kept, uncounted", next, m)
	}
}
