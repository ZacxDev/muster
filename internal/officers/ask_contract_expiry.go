package officers

import (
	"strings"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// WHAT AN UNANSWERED ASK DOES AT ITS DEADLINE (docs/officers-builtin.md "The
// ask contract": no answer)
//
//   - an ask from before the contract (no contract): it comes back to the
//     owner as an escalation asking the same question, as it always has;
//   - an OPINION ask: nothing comes back — the item re-opens without the
//     answer, and the officer does what its if_no_answer said;
//   - a DECISION, once its officer's no-answer default APPLIES
//     (NoAnswerDefaultApplies): settled with its on_expiry option — the item
//     re-opens with that option as its answer, marked defaulted. Before then
//     it comes back to the owner as an escalation carrying EVERY contract
//     field, its why_now led by when the deadline passed;
//   - an INFO ask: comes back to the owner the same way (nothing is applied).
//
// The card SHOWS the same option (attention.Contract.OnExpiry) and, while
// the default is not applied yet, the day from which it is: what is shown is
// what is applied.
// ---------------------------------------------------------------------------

// ExpiredAskWhy is the why of an escalation an expired ask from before the
// contract raised: the owner's own question came back to them.
const ExpiredAskWhy = "Your officer asked you this and the deadline passed without an answer, so the item is waiting on you."

// NoAnswerShowFor is how long an officer's no-answer defaults are SHOWN
// only, from its first contract ask, before expiry applies them.
const NoAnswerShowFor = 14 * 24 * time.Hour

// NoAnswerDefaultFrom is when officer's no-answer defaults start to apply:
// override (the PUT …/ask-contract switch, for a rollback) wins — on: from
// any time (zero), off: never; otherwise NoAnswerShowFor after its first
// contract ask was shown (firstShown; zero: none yet, so never yet).
func NoAnswerDefaultFrom(override *bool, firstShown time.Time) (from time.Time, never bool) {
	switch {
	case override != nil && *override:
		return time.Time{}, false
	case override != nil:
		return time.Time{}, true
	case firstShown.IsZero():
		return time.Time{}, true
	}
	return firstShown.Add(NoAnswerShowFor), false
}

// NoAnswerDefaultApplies reports whether a decision expiring at now is
// settled with its no-answer default (NoAnswerDefaultFrom's rule).
func NoAnswerDefaultApplies(override *bool, firstShown, now time.Time) bool {
	from, never := NoAnswerDefaultFrom(override, firstShown)
	return !never && !now.Before(from)
}

// DefaultSnapshot is a decision's no-answer snapshot when it is filed
// (AskContract.DefaultApplies/DefaultFrom): from when its officer's defaults
// apply under the override AS IT IS NOW (NoAnswerDefaultFrom; nil: never),
// and whether that is no later than the ask's deadline — so whether expiry
// will apply its on_expiry option. Not a decision, or no on_expiry: never
// applies (from is still answered, for the card's "applies after").
func DefaultSnapshot(c *AskContract, override *bool, firstShown, deadline time.Time) (applies bool, from *time.Time) {
	f, never := NoAnswerDefaultFrom(override, firstShown)
	if never {
		return false, nil
	}
	return c != nil && c.Kind == AskKindDecision && c.DefaultOption() != "" && !deadline.Before(f), &f
}

// ApplyAtExpiry reports whether an expired decision is settled with its
// no-answer default: ONLY when its filing snapshot said so (snapshotApplies)
// and the override is not off now — a later change may turn a default off
// for an ask already filed, never on.
func ApplyAtExpiry(snapshotApplies bool, overrideNow *bool) bool {
	return snapshotApplies && (overrideNow == nil || *overrideNow)
}

// The actions of an expired ask.
const (
	AskExpiryEscalate = "escalate"
	AskExpiryReopen   = "reopen"
	AskExpiryApply    = "apply"
)

// AskExpiry is what an expired ask does: Action, with the answer applied
// (AskExpiryApply) or the escalation raised (AskExpiryEscalate).
type AskExpiry struct {
	Action     string
	Answer     string
	Escalation *EscalationAsk
}

// PlanAskExpiry is what ask (its contract c, nil for an ask from before the
// contract; its question, option labels and multi as stored on the item)
// does when it expires unanswered at now, apply being whether its default is
// applied (ApplyAtExpiry over its snapshot).
func PlanAskExpiry(c *AskContract, question string, options []string, multi, apply bool, now time.Time) AskExpiry {
	if c == nil {
		return AskExpiry{Action: AskExpiryEscalate, Escalation: &EscalationAsk{Question: question, Why: ExpiredAskWhy, Options: options, Multi: multi}}
	}
	if c.Kind == AskKindOpinion {
		return AskExpiry{Action: AskExpiryReopen}
	}
	if d := c.DefaultOption(); apply && c.Kind == AskKindDecision && d != "" {
		return AskExpiry{Action: AskExpiryApply, Answer: d}
	}
	cc := *c
	cc.Options = append([]AskOption(nil), c.Options...)
	cc.WhyNow = NoAnswerWhy(c.WhyNow, now)
	// the re-ask is a new ask: its own snapshot is taken when it is raised
	cc.DefaultApplies, cc.DefaultFrom = false, nil
	return AskExpiry{Action: AskExpiryEscalate, Escalation: &EscalationAsk{
		Question: cc.Decision, Why: cc.WhyNow, Options: cc.Labels(), Multi: multi && len(cc.Options) > 0, Contract: &cc,
	}}
}

// NoAnswerWhy is the why_now of a re-asked decision: when the deadline
// passed, then the original why, cut to the bound.
func NoAnswerWhy(why string, at time.Time) string {
	s := "No answer by " + at.UTC().Format("2 Jan 15:04") + " UTC. " + strings.TrimSpace(why)
	if utf8.RuneCountInString(s) > MaxAskWhyNowRunes {
		s = string([]rune(s)[:MaxAskWhyNowRunes-1]) + "…"
	}
	return s
}
