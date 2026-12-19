package attention

import (
	"errors"
	"testing"
)

// contractNew is an officer's decision ask that met the contract, as muster
// files it.
func contractNew() New {
	return New{Asker: Asker{System: true, Label: "officer content:main"}, Question: "The longer story.", Headline: "Post the recap tonight?",
		Options: []string{"Post it", "Hold it"}, Why: &AskWhy{Text: "It is due at eight."},
		Contract: &Contract{Kind: ContractDecision, Recommend: "Post it", RecommendWhy: "It is ready.", OnExpiry: "Hold it", IfNoAnswer: "Nothing goes out unseen.",
			OptionEffects: []string{"It goes out at eight.", "It waits for your edit."}}}
}

// TestCleanChecksAContractAgainstItsAsk: a contract ask cleans; each rule the
// 0251 CHECK holds is refused alone, before the database sees it.
func TestCleanChecksAContractAgainstItsAsk(t *testing.T) {
	if _, err := Clean(contractNew()); err != nil {
		t.Fatalf("a contract ask: %v", err)
	}
	for name, edit := range map[string]func(*New){
		"no headline": func(n *New) { n.Headline = " " },
		"no why":      func(n *New) { n.Why = nil },
		"info, no no-answer line": func(n *New) {
			n.Contract.Kind, n.Contract.Recommend, n.Contract.OnExpiry, n.Contract.IfNoAnswer = ContractInfo, "", "", ""
		},
		"info with a default":   func(n *New) { n.Contract.Kind, n.Contract.Recommend = ContractInfo, "" },
		"default not offered":   func(n *New) { n.Contract.OnExpiry = "Skip it" },
		"unknown kind":          func(n *New) { n.Contract.Kind = "poll" },
		"recommend not offered": func(n *New) { n.Contract.Recommend = "Skip it" },
		"effects out of line":   func(n *New) { n.Contract.OptionEffects = n.Contract.OptionEffects[:1] },
		"a notice":              func(n *New) { n.Notice, n.Options, n.Contract.Kind = true, nil, ContractInfo },
	} {
		n := contractNew()
		c := *n.Contract
		n.Contract = &c
		edit(&n)
		if _, err := Clean(n); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Clean = %v; want ErrInvalid", name, err)
		}
	}
	if got := contractNew().Contract.EffectOf([]string{"Post it", "Hold it"}, "Hold it"); got != "It waits for your edit." {
		t.Fatalf("EffectOf = %q", got)
	}
}
