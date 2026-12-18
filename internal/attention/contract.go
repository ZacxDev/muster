package attention

import (
	"fmt"
	"strings"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S ASK CONTRACT, AS AN ASK STORES IT (migration 0247;
// internal/officers ask_contract.go is the validator)
//
// The contract's decision line is the ask's Headline, its why_now the Why's
// text, its option labels the Options and its detail the Question; Contract
// holds the rest. Set ONLY by muster's officer paths (internal/api
// checkOfficerAsk, officerAsker, officerNoticeAsk) after
// officers.CheckAskContract passed: an ask with a Contract met it. A warn-mode
// officer's ask that broke it carries ContractViolations instead. An ask with
// neither — every other ask, and every ask from before 0247 — renders exactly
// as before.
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
	IfNoAnswer   string `json:"if_no_answer"`
	OnExpiry     string `json:"on_expiry,omitempty"`
	// OptionEffects are what picking each option does, aligned to Options.
	OptionEffects []string `json:"option_effects,omitempty"`
}

// ContractViolation is one problem of a warn-mode ask that broke the
// contract (officers.AskProblem).
type ContractViolation struct {
	Code    string `json:"code"`
	Field   string `json:"field"`
	Message string `json:"message"`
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
// the rest of it (the 0247 CHECK's rules, so a refusal names them before the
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
	case len(n.ContractViolations) > 0:
		return bad("and its violations are exclusive")
	case n.Notice:
		return bad("is a question's, never a notice's")
	case c.Kind != ContractDecision && c.Kind != ContractOpinion && c.Kind != ContractInfo:
		return bad("needs a kind")
	case strings.TrimSpace(n.Headline) == "" || n.Why == nil || strings.TrimSpace(n.Why.Text) == "" || strings.TrimSpace(c.IfNoAnswer) == "":
		return bad("needs its decision line, why and no-answer line")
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
	}
	return nil
}
