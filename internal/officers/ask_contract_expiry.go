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
//   - a decision or info ask, with the officer's no-answer policy switch ON
//     (officer_defs.apply_no_answer_default): on_expiry naming an option
//     settles the ask with that option (the item re-opens with it as the
//     answer); on_expiry "drop" closes the item with nothing done;
//   - otherwise (the switch off, which is the default, or on_expiry "wait"
//     or none): it comes back to the owner as an escalation carrying EVERY
//     contract field, its why_now led by when the deadline passed.
// ---------------------------------------------------------------------------

// ExpiredAskWhy is the why of an escalation an expired ask from before the
// contract raised: the owner's own question came back to them.
const ExpiredAskWhy = "Your officer asked you this and the deadline passed without an answer, so the item is waiting on you."

// The actions of an expired ask.
const (
	AskExpiryEscalate = "escalate"
	AskExpiryReopen   = "reopen"
	AskExpiryApply    = "apply"
	AskExpiryDrop     = "drop"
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
// does when it expires unanswered at now, with the officer's no-answer
// policy switch applyDefault.
func PlanAskExpiry(c *AskContract, question string, options []string, multi, applyDefault bool, now time.Time) AskExpiry {
	if c == nil {
		return AskExpiry{Action: AskExpiryEscalate, Escalation: &EscalationAsk{Question: question, Why: ExpiredAskWhy, Options: options, Multi: multi}}
	}
	if c.Kind == AskKindOpinion {
		return AskExpiry{Action: AskExpiryReopen}
	}
	if applyDefault {
		if d := c.DefaultOption(); d != "" {
			return AskExpiry{Action: AskExpiryApply, Answer: d}
		}
		if c.OnExpiry == AskOnExpiryDrop {
			return AskExpiry{Action: AskExpiryDrop}
		}
	}
	cc := *c
	cc.Options = append([]AskOption(nil), c.Options...)
	cc.WhyNow = NoAnswerWhy(c.WhyNow, now)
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
