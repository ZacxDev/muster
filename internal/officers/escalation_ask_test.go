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
