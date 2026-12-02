package officers

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/askref"
)

// TestCheckEscalationAskRefusesAMissingQuestionOrWhyWithTheOneMessage: no
// question, no why, or either blank is refused with EXACTLY the one message
// — the instance retries with what it names.
func TestCheckEscalationAskRefusesAMissingQuestionOrWhyWithTheOneMessage(t *testing.T) {
	for _, c := range []struct{ q, w string }{{"", ""}, {"Post it?", ""}, {"", "It may be a duplicate."}, {" \n\t", "x"}, {"Post it?", "\n"}} {
		if got, bad := CheckEscalationAsk(c.q, c.w, nil, nil); got != nil || bad != EscalationNeedsQuestion {
			t.Errorf("question %q why %q: %+v, %q; want the one refusal", c.q, c.w, got, bad)
		}
	}
	if !strings.Contains(EscalationNeedsQuestion, "question") || !strings.Contains(EscalationNeedsQuestion, "why") || !strings.Contains(EscalationNeedsQuestion, ToolComplete+" again") {
		t.Fatalf("the refusal does not name what to send: %s", EscalationNeedsQuestion)
	}
}

// TestCheckEscalationAskKeepsTheOfficersParts: the question and why on one
// line, the options trimmed (blanks dropped), the refs parsed.
func TestCheckEscalationAskKeepsTheOfficersParts(t *testing.T) {
	got, bad := CheckEscalationAsk("  Post the\nthread again? ", "It may not\thave gone out.", []string{" Post it ", "", "Leave it"},
		json.RawMessage(`[{"kind":"draft","id":576}]`))
	want := &EscalationAsk{Question: "Post the thread again?", Why: "It may not have gone out.", Options: []string{"Post it", "Leave it"},
		Refs: []askref.Ref{{Kind: askref.KindDraft, ID: 576}}}
	if bad != "" || !reflect.DeepEqual(got, want) {
		t.Fatalf("CheckEscalationAsk = %+v, %q; want %+v", got, bad, want)
	}
}

// TestCheckEscalationAskBounds: a question or why over 200 characters, one
// option, five options, a long or duplicate option and a bad ref are each
// refused; 200 characters exactly is kept.
func TestCheckEscalationAskBounds(t *testing.T) {
	at := strings.Repeat("q", MaxEscalationQuestionRunes)
	if _, bad := CheckEscalationAsk(at, strings.Repeat("w", MaxEscalationWhyRunes), nil, nil); bad != "" {
		t.Fatalf("a question and why at the bound were refused: %s", bad)
	}
	for name, c := range map[string]struct {
		q, w string
		o    []string
		r    string
	}{
		"long question":    {at + "q", "w", nil, ""},
		"long why":         {"q", strings.Repeat("w", MaxEscalationWhyRunes+1), nil, ""},
		"one option":       {"q", "w", []string{"a"}, ""},
		"five options":     {"q", "w", []string{"a", "b", "c", "d", "e"}, ""},
		"long option":      {"q", "w", []string{"a", strings.Repeat("o", MaxEscalationOptionRunes+1)}, ""},
		"duplicate option": {"q", "w", []string{"Yes", "yes"}, ""},
		"bad ref":          {"q", "w", nil, `[{"kind":"post","url":"http://x.com"}]`},
	} {
		if got, bad := CheckEscalationAsk(c.q, c.w, c.o, json.RawMessage(c.r)); got != nil || bad == "" || bad == EscalationNeedsQuestion {
			t.Errorf("%s: %+v, %q; want its own refusal", name, got, bad)
		}
	}
}

// TestOverrunEscalationAsksWhatShouldHappen: the wall-time cap's escalation
// names the officer and the item in words (no ids, no kinds) and offers the
// two answers muster can honour, "Drop it" being the one wired to finish the
// item (DropOn) — pinned as literals, never read from the constants.
func TestOverrunEscalationAsksWhatShouldHappen(t *testing.T) {
	o := Officer{ID: "marketing:example", Backend: BackendBuiltin, Tier: TierJudgement, Tiers: &Tiers{Judgement: TierPool{MaxItemMinutes: 45}}}
	got := OverrunEscalation(o, Item{ID: "740", Kind: "plugin.reply", SubjectKey: "x:1865"})
	want := &EscalationAsk{
		Question: "Marketing officer (Example) ran out of time on a reply to one of your posts. What should happen?",
		Why:      "muster stopped it after 45 minutes, before it finished. Try again sends the work back to it; Drop it closes it with nothing done.",
		Options:  []string{"Try again", "Drop it"},
		DropOn:   []string{"Drop it"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("OverrunEscalation = %+v\nwant %+v", got, want)
	}
	if other := OverrunEscalation(o, Item{Kind: "pr.review"}); other.Question != "Marketing officer (Example) ran out of time on a piece of work. What should happen?" {
		t.Fatalf("an item kind with no words: %q", other.Question)
	}
	for answer, drops := range map[string]bool{"Drop it": true, " Drop it ": true, "Try again": false, "drop it": false, "Drop it, then retry": false, "": false} {
		if got.Drops(answer) != drops {
			t.Errorf("Drops(%q) = %v, want %v", answer, !drops, drops)
		}
	}
	var none *EscalationAsk
	if none.Drops("Drop it") || (&EscalationAsk{Options: []string{"Drop it"}}).Drops("Drop it") {
		t.Fatal("an escalation without DropOn (an officer's own) dropped an item")
	}
}

// TestQuestionOrFallback: an escalation with no question of its own (an item
// escalated before 0205: no stored escalation) asks the one fallback.
func TestQuestionOrFallback(t *testing.T) {
	const fallback = "Your officer handed this item to you. What should it do next?"
	var none *EscalationAsk
	for name, e := range map[string]*EscalationAsk{"nil": none, "blank": {Question: "  "}} {
		if got := e.QuestionOrFallback(); got != fallback {
			t.Errorf("%s: %q, want the fallback", name, got)
		}
	}
	if got := (&EscalationAsk{Question: "Post it?"}).QuestionOrFallback(); got != "Post it?" {
		t.Errorf("its own question: %q", got)
	}
}
