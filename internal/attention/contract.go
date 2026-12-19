package attention

import (
	"fmt"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S ASK CONTRACT, AS AN ASK STORES IT (migration 0251;
// internal/officers ask_contract.go is the validator)
//
// The contract's decision line is the ask's Headline, its why_now the Why's
// text, its option labels the Options and its detail the Question; Contract
// holds the rest. Set ONLY by muster's officer paths (internal/api
// checkOfficerAsk, officerAsker, officerNoticeAsk) after
// officers.CheckAskContract passed: an ask with a Contract met it. An ask
// without one — every other ask, a warn-mode officer's ask that broke it (its
// problems went back to the officer in its tool's answer) and every ask from
// before the contract — renders exactly as before.
// ---------------------------------------------------------------------------

// The kinds of a contract ask (officers.AskKind*).
const (
	ContractDecision = "decision"
	ContractOpinion  = "opinion"
	ContractInfo     = "info"
)

// Contract is an ask's contract fields beyond its headline, why, options and
// question.
type Contract struct {
	Kind         string `json:"kind"`
	Recommend    string `json:"recommend,omitempty"`
	RecommendWhy string `json:"recommend_why,omitempty"`
	UsedFor      string `json:"used_for,omitempty"`
	IfNoAnswer   string `json:"if_no_answer,omitempty"`
	// OnExpiry is a decision's no-answer default: the option taken when
	// nobody answers (officers.PlanAskExpiry), "" on any other kind.
	OnExpiry string `json:"on_expiry,omitempty"`
	// DefaultApplies, DefaultFrom and DefaultNever are THIS ASK'S SNAPSHOT
	// of its no-answer default, taken when it was filed
	// (officers.DefaultSnapshot): whether OnExpiry is applied at its
	// deadline — what expiry acts on (officers.ApplyAtExpiry), so the card,
	// which shows the same fields, shows what happens — from when its
	// officer's defaults apply, and DefaultNever: they do not (switched off,
	// or not shown by this server).
	DefaultApplies bool      `json:"default_applies,omitempty"`
	DefaultFrom    time.Time `json:"default_from,omitzero"`
	DefaultNever   bool      `json:"default_never,omitempty"`
	// OptionEffects are what picking each option does, aligned to Options.
	OptionEffects []string `json:"option_effects,omitempty"`
}

// EffectOf is the effect of option label ("" for none).
func (c *Contract) EffectOf(options []string, label string) string {
	if c == nil {
		return ""
	}
	for i, o := range options {
		if o == label && i < len(c.OptionEffects) {
			return c.OptionEffects[i]
		}
	}
	return ""
}

// cleanContract checks n's contract against the parts of the ask that hold
// the rest of it (the 0251 CHECK's rules, so a refusal names them before the
// database does): a question ask with a headline, a why and a no-answer line;
// a decision's recommendation one of its options; effects aligned to the
// options; never both a contract and violations.
func cleanContract(n New) error {
	c := n.Contract
	if c == nil {
		return nil
	}
	bad := func(what string) error { return fmt.Errorf("%w: an ask's contract %s", ErrInvalid, what) }
	switch {
	case n.Notice:
		return bad("is a question's, never a notice's")
	case c.Kind != ContractDecision && c.Kind != ContractOpinion && c.Kind != ContractInfo:
		return bad("needs a kind")
	case strings.TrimSpace(n.Headline) == "" || n.Why == nil || strings.TrimSpace(n.Why.Text) == "":
		return bad("needs its decision line and why")
	case c.Kind != ContractDecision && strings.TrimSpace(c.IfNoAnswer) == "":
		return bad("needs its no-answer line")
	case c.Kind != ContractDecision && c.OnExpiry != "":
		return bad("takes a no-answer default on a decision only")
	case len(c.OptionEffects) > 0 && len(c.OptionEffects) != len(n.Options):
		return bad("has effects that do not line up with its options")
	}
	if c.Kind == ContractDecision {
		found := false
		for _, o := range n.Options {
			found = found || o == c.Recommend
		}
		if !found {
			return bad("recommends something that is not one of its options")
		}
		taken := false
		for _, o := range n.Options {
			taken = taken || o == c.OnExpiry
		}
		if !taken {
			return bad("takes a no-answer default that is not one of its options")
		}
	}
	return nil
}
