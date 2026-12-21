package askdrive

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/askq"
)

// The 2.1.353 layout's own API (Layout353, PlanFor, the fake drawn as
// 2.1.353), against the *-2.1.353 captures (screen353_test.go).

// TestPlanForEachLayout pins the one key the layouts differ in: a
// one-question multi-select ask is submitted by its Submit row's Enter on
// 2.1.353 (no review, no "1" — multi-done-100-2.1.353), and on 2.1.289 ends
// on the review and its "1". Several questions end on the review in both.
func TestPlanForEachLayout(t *testing.T) {
	D, E := KeyDown, KeyEnter
	keys := func(qs []askq.Question, cs []Choice, lay Layout) string {
		t.Helper()
		steps, err := PlanFor(qs, cs, lay)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range steps {
			out = append(out, s.Keys)
		}
		return strings.Join(out, "|")
	}
	one := []Choice{{Picks: []int{0, 2}}}
	if got, want := keys([]askq.Question{pets}, one, Layout353), strings.Join([]string{"1", "3", D, D, D, D, E}, "|"); got != want {
		t.Errorf("2.1.353, one multi-select question: %q, want %q", got, want)
	}
	if got, want := keys([]askq.Question{pets}, one, Layout289), strings.Join([]string{"1", "3", D, D, D, D, E, "1"}, "|"); got != want {
		t.Errorf("2.1.289, one multi-select question: %q, want %q", got, want)
	}
	for _, lay := range []Layout{Layout289, Layout353} {
		if got, want := keys(boxrule3, []Choice{{Picks: []int{1}}, {Picks: []int{1}}, {Picks: []int{1}}}, lay), "2|2|2|1"; got != want {
			t.Errorf("layout %d, three questions: %q, want %q", lay, got, want)
		}
	}
}

// TestDriveAnswersTheFake2_1_353Picker: every shape, end to end through the
// fake drawn and keyed as 2.1.353, submits exactly the answers asked for.
func TestDriveAnswersTheFake2_1_353Picker(t *testing.T) {
	for i, c := range []struct {
		qs []askq.Question
		cs []Choice
	}{
		{[]askq.Question{color}, []Choice{{Picks: []int{2}}}},
		{[]askq.Question{color}, []Choice{{Other: "teal"}}},
		{[]askq.Question{pets}, []Choice{{Picks: []int{0, 2}}}},
		{[]askq.Question{pets}, []Choice{{Other: "a hamster"}}},
		{three, threeChoices},
		{[]askq.Question{name, pets, color4}, []Choice{{Picks: []int{0}}, {Picks: []int{0, 1, 2}}, {Picks: []int{3}}}},
		{long3, long353Choices},
	} {
		fp := &fakePane{p: NewFakePickerLayout(c.qs, Layout353)}
		if s := Parse(fp.p.Screen()); s.Kind != Question || s.Layout != Layout353 {
			t.Fatalf("case %d: the fake's screen parses as %v, layout %d", i, s.Kind, s.Layout)
		}
		if err := Drive(context.Background(), fp, c.qs, c.cs, fast); err != nil {
			t.Fatalf("case %d: %v\nkeys %q\nscreen:\n%s", i, err, fp.sent, fp.p.Screen())
		}
		got, cancelled, done := fp.p.Result()
		if !done || cancelled || !reflect.DeepEqual(sortedPairs(got), sortedPairs(Answers(c.qs, c.cs))) {
			t.Fatalf("case %d: submitted %v (cancelled %v done %v), want %v", i, got, cancelled, done, Answers(c.qs, c.cs))
		}
	}
}

// sortedPairs is m as "key=value" strings in key order.
func sortedPairs(m map[string]string) []string {
	var out []string
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

// TestTheFake2_1_353DrawsWhatTheCLIDraws: the 2.1.353 fake, brought to each
// state a 2.1.353 capture shows, PARSES to the same screen — so a drive that
// passes against the fake would read the real one alike.
func TestTheFake2_1_353DrawsWhatTheCLIDraws(t *testing.T) {
	// The captures' third question's descriptions.
	nameL := name
	nameL.Options = []askq.Option{{Label: "Alpha", Description: "First letter"}, {Label: "Beta", Description: "Second letter"}}
	for _, run := range []struct {
		qs    []askq.Question
		steps [][2]string // a capture, and the keys that reach it from the one before
	}{
		{[]askq.Question{color, pets, nameL}, [][2]string{{"three-q1-100", ""}, {"three-q2-100", "2"}, {"three-q2-toggled-100", "2"},
			{"three-q2-typed-100", KeyDown + KeyDown + KeyDown + "a hamster"}, {"three-q2-next-100", KeyDown}, {"three-q3-100", KeyEnter},
			{"three-review-100", "2"}}},
		{[]askq.Question{pets}, [][2]string{{"multi-q-100", ""}, {"multi-toggled1-100", "1"}, {"multi-toggled-100", "3"}, {"multi-down1-100", KeyDown},
			{"multi-textrow-100", KeyDown + KeyDown}, {"multi-typed-100", "a hamster"}, {"multi-submitrow-100", KeyDown}}},
		{[]askq.Question{color4}, [][2]string{{"single-q-100", ""}, {"single-down-100", KeyDown}, {"single-textrow-100", "5"}, {"single-typed-100", "teal, mostly"}}},
	} {
		fp := NewFakePickerLayout(run.qs, Layout353)
		for _, st := range run.steps {
			fp.Type(st[1])
			real, fake := textOf(Parse(fixture(t, st[0]+"-2.1.353"))), textOf(Parse(fp.Screen()))
			if !reflect.DeepEqual(real, fake) {
				t.Errorf("%s: the fake draws\n %+v\nthe CLI drew\n %+v", st[0], fake, real)
			}
		}
	}
}

// TestCancelOnA2_1_353Picker: one Escape into a 2.1.353 picker — on a
// question, part answered, on the review, and one taller than the pane — and
// none into its permission prompt.
func TestCancelOnA2_1_353Picker(t *testing.T) {
	review := "2" + "2" + KeyDown + KeyDown + KeyDown + KeyDown + KeyEnter + "1"
	for _, setup := range []string{"", "2", review} {
		p := NewFakePickerLayout(three, Layout353)
		p.Type(setup)
		if setup == review && Parse(p.Screen()).Kind != Review {
			t.Fatalf("the setup did not reach the review:\n%s", p.Screen())
		}
		fp := &fakePane{p: p}
		if gone, err := Cancel(context.Background(), fp, fast); err != nil || !gone || !reflect.DeepEqual(fp.sent, []string{KeyEscape}) {
			t.Fatalf("after %q: gone %v, %v, sent %q", setup, gone, err, fp.sent)
		}
	}
	cp := &countPane{Pane: &screenPane{t: t, screen: "clipped-80x20-2.1.353"}}
	if _, err := Cancel(context.Background(), cp, fast); err != nil || cp.count() != 1 {
		t.Fatalf("a clipped 2.1.353 picker: %v, sent %d", err, cp.count())
	}
	cp = &countPane{Pane: &screenPane{t: t, screen: "not-picker-permission-100-2.1.353"}}
	if _, err := Cancel(context.Background(), cp, fast); !errors.Is(err, ErrNoPicker) || cp.count() != 0 {
		t.Fatalf("the 2.1.353 permission prompt: %v, sent %d", err, cp.count())
	}
}
