package officers

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// rolloutDay is a fixed clock: day d (1-based) of a synthetic month, at hour h UTC.
func rolloutDay(d, h int) time.Time { return time.Date(2001, 2, d, h, 0, 0, 0, time.UTC) }

// runAsks feeds NextAskContractState one ask per (day, violated) and returns
// the modes each was judged under and the final state.
func runAsks(st AskContractState, asks []struct {
	day      int
	violated bool
}) ([]string, AskContractState) {
	var modes []string
	for _, a := range asks {
		var m string
		st, m = NextAskContractState(st, rolloutDay(a.day, 12), a.violated)
		modes = append(modes, m)
	}
	return modes, st
}

type rolloutAsk = struct {
	day      int
	violated bool
}

// TestAskContractFlipsAfterThreeCleanDays: three asking days with no problem
// (several asks on one day included) and the next ask is judged under
// refuse; the officer stays refusing.
func TestAskContractFlipsAfterThreeCleanDays(t *testing.T) {
	st := AskContractState{Mode: AskContractWarn, WarnUntil: rolloutDay(28, 0)}
	modes, end := runAsks(st, []rolloutAsk{{1, false}, {1, false}, {2, false}, {3, false}, {4, true}, {5, false}})
	want := []string{"warn", "warn", "warn", "warn", "refuse", "refuse"}
	if !reflect.DeepEqual(modes, want) || end.Mode != AskContractRefuse {
		t.Fatalf("modes %q (end %+v); want %q", modes, end, want)
	}
}

// TestAskContractAProblemRestartsTheRun: a day with one problem (among clean
// asks) resets the count; days with no ask neither count nor break it.
func TestAskContractAProblemRestartsTheRun(t *testing.T) {
	st := AskContractState{Mode: AskContractWarn, WarnUntil: rolloutDay(28, 0)}
	modes, end := runAsks(st, []rolloutAsk{
		{1, false}, {2, false}, {2, true}, // day 2 dirty: run back to 0
		{3, false}, {6, false}, {9, false}, // three clean asking days, gaps between
		{10, false},
	})
	want := []string{"warn", "warn", "warn", "warn", "warn", "warn", "refuse"}
	if !reflect.DeepEqual(modes, want) {
		t.Fatalf("modes %q (end %+v); want %q", modes, end, want)
	}
	// the state the store keeps after day 9's ask: two finished clean days,
	// day 9 open and clean
	_, mid := runAsks(st, []rolloutAsk{{1, false}, {2, false}, {2, true}, {3, false}, {6, false}, {9, false}})
	if want := (AskContractState{Mode: "warn", WarnUntil: rolloutDay(28, 0), CleanDays: 2, Day: "2001-02-09"}); mid != want {
		t.Fatalf("state %+v; want %+v", mid, want)
	}
}

// TestAskContractRefusesFromWarnUntil: at warn_until exactly the ask is
// judged under refuse, with no clean day at all; one second before, warn.
func TestAskContractRefusesFromWarnUntil(t *testing.T) {
	until := rolloutDay(15, 0)
	st := AskContractState{Mode: AskContractWarn, WarnUntil: until}
	if _, m := NextAskContractState(st, until.Add(-time.Second), true); m != AskContractWarn {
		t.Fatalf("a second before warn_until: %s", m)
	}
	next, m := NextAskContractState(st, until, false)
	if m != AskContractRefuse || next.Mode != AskContractRefuse {
		t.Fatalf("at warn_until: %s, %+v", m, next)
	}
	// refuse is kept whatever comes
	if again, m := NextAskContractState(next, rolloutDay(1, 0), false); m != AskContractRefuse || again != next {
		t.Fatalf("a refusing officer moved: %s %+v", m, again)
	}
}

// TestPlanAskExpiryLegacyAskEscalatesAsBefore: an ask from before the
// contract comes back with its own question, options and multi, and the
// fixed why — exactly as before.
func TestPlanAskExpiryLegacyAskEscalatesAsBefore(t *testing.T) {
	got := PlanAskExpiry(nil, "Which slot for the clip?", []string{"Morning", "Evening"}, true, true, rolloutDay(3, 15))
	want := AskExpiry{Action: "escalate", Escalation: &EscalationAsk{Question: "Which slot for the clip?",
		Why:     "Your officer asked you this and the deadline passed without an answer, so the item is waiting on you.",
		Options: []string{"Morning", "Evening"}, Multi: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PlanAskExpiry = %+v / %+v\nwant %+v / %+v", got, got.Escalation, want, want.Escalation)
	}
}

// TestPlanAskExpiryOpinionIsNeverReasked: an unanswered opinion re-opens its
// item with no escalation, the policy switch on or off.
func TestPlanAskExpiryOpinionIsNeverReasked(t *testing.T) {
	c, _ := CheckAskContract(validOpinionAsk())
	c.OnExpiry = AskOnExpiryWait
	for _, apply := range []bool{false, true} {
		if got := PlanAskExpiry(&c, "ignored", nil, false, apply, rolloutDay(3, 15)); got.Action != AskExpiryReopen || got.Escalation != nil {
			t.Errorf("switch %t: %+v", apply, got)
		}
	}
}

// TestPlanAskExpiryReaskCarriesEveryField: a decision with the switch OFF
// comes back with every contract field — its decision line as the question,
// its labels, effects, recommendation, used_for, no-answer line, on_expiry
// and detail — its why led by when the deadline passed.
func TestPlanAskExpiryReaskCarriesEveryField(t *testing.T) {
	in := validDecisionAsk()
	in.UsedFor = "The post calendar for next week."
	c, probs := CheckAskContract(in)
	if len(probs) != 0 {
		t.Fatal(probs)
	}
	got := PlanAskExpiry(&c, "the stored question", c.Labels(), false, false, rolloutDay(3, 15))
	wantC := AskContract{Kind: "decision", Decision: "Move the launch post to Friday?",
		WhyNow:    "No answer by 3 Feb 15:00 UTC. The venue moved its opening this morning.",
		Options:   []AskOption{{Label: "Move it", Effect: "I reschedule the post for Friday morning."}, {Label: "Keep Thursday", Effect: "It posts Thursday with the old opening."}},
		Recommend: "Move it", RecommendWhy: "The old opening would be wrong in print.", UsedFor: "The post calendar for next week.",
		IfNoAnswer: "It posts Thursday as planned.", OnExpiry: "Keep Thursday", Detail: "The venue wrote at nine.\nTheir new opening is Friday."}
	want := AskExpiry{Action: "escalate", Escalation: &EscalationAsk{Question: "Move the launch post to Friday?",
		Why: "No answer by 3 Feb 15:00 UTC. The venue moved its opening this morning.", Options: []string{"Move it", "Keep Thursday"}, Contract: &wantC}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PlanAskExpiry = %+v\n%+v\nwant %+v\n%+v", got.Escalation, got.Escalation.Contract, want.Escalation, want.Escalation.Contract)
	}
	// the stored contract is not changed by the plan
	if c.WhyNow != "The venue moved its opening this morning." {
		t.Fatalf("the original contract moved: %q", c.WhyNow)
	}
	// the re-ask still meets the contract (it is raised as one)
	re := got.Escalation.Contract
	if _, probs := CheckAskContract(AskContractInput{Kind: re.Kind, Decision: re.Decision, WhyNow: re.WhyNow, Options: re.Options, Recommend: re.Recommend,
		RecommendWhy: re.RecommendWhy, UsedFor: re.UsedFor, IfNoAnswer: re.IfNoAnswer, OnExpiry: re.OnExpiry, Detail: re.Detail}); len(probs) != 0 {
		t.Fatalf("the re-ask breaks the contract: %+v", probs)
	}
}

// TestPlanAskExpiryPolicySwitch: with the no-answer policy switch ON a
// decision whose on_expiry names an option is settled with that option, and
// one whose on_expiry is drop is dropped; wait (or none) still comes back.
// With the switch OFF every one of them comes back to the owner.
func TestPlanAskExpiryPolicySwitch(t *testing.T) {
	at := rolloutDay(3, 15)
	for _, c := range []struct {
		onExpiry string
		apply    bool
		action   string
		answer   string
	}{
		{"Keep Thursday", true, "apply", "Keep Thursday"},
		{"Move it", true, "apply", "Move it"},
		{"drop", true, "drop", ""},
		{"wait", true, "escalate", ""},
		{"", true, "escalate", ""},
		{"Keep Thursday", false, "escalate", ""},
		{"drop", false, "escalate", ""},
	} {
		ac, _ := CheckAskContract(validDecisionAsk())
		ac.OnExpiry = c.onExpiry
		got := PlanAskExpiry(&ac, "q", ac.Labels(), false, c.apply, at)
		if got.Action != c.action || got.Answer != c.answer || (c.action == "escalate") != (got.Escalation != nil) {
			t.Errorf("on_expiry %q switch %t: %+v; want %s %q", c.onExpiry, c.apply, got, c.action, c.answer)
		}
	}
	// an info ask is re-asked too (only an opinion is not)
	info, _ := CheckAskContract(AskContractInput{Kind: "info", Decision: "Which address takes the invoices?", WhyNow: "The first one goes out tomorrow.", IfNoAnswer: "It goes to the main address."})
	if got := PlanAskExpiry(&info, "q", nil, false, false, at); got.Action != AskExpiryEscalate || got.Escalation.Contract.Kind != "info" {
		t.Fatalf("info: %+v", got)
	}
}

// TestNoAnswerWhyIsCutToTheBound: a long why is cut to 200 characters,
// ending in an ellipsis.
func TestNoAnswerWhyIsCutToTheBound(t *testing.T) {
	got := NoAnswerWhy(strings.Repeat("w", 200), rolloutDay(3, 15))
	if n := len([]rune(got)); n != MaxAskWhyNowRunes || !strings.HasPrefix(got, "No answer by 3 Feb 15:00 UTC. www") || !strings.HasSuffix(got, "w…") {
		t.Fatalf("NoAnswerWhy = %q (%d runes)", got, n)
	}
}
