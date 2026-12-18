package api

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/officers"
)

// TestAHostOfficersAttentionAskIsGated: a host officer instance's
// attention_ask is made by its mirrored session (no agent row), so the
// officer is carried on the call (withAskOfficer, set by
// toolHostOfficerInstance) and attention_ask finds it there (askingOfficer)
// — pinned both as a ledger of who sets and reads it and by the lookup
// itself.
func TestAHostOfficersAttentionAskIsGated(t *testing.T) {
	if got := askGateCallersOf(t, "withAskOfficer"); !reflect.DeepEqual(got, map[string]int{"toolHostOfficerInstance": 1}) {
		t.Fatalf("withAskOfficer is called by %v; want toolHostOfficerInstance once", got)
	}
	if got := askGateCallersOf(t, "askingOfficer"); !reflect.DeepEqual(got, map[string]int{"toolAttentionAsk": 1}) {
		t.Fatalf("askingOfficer is called by %v; want toolAttentionAsk once", got)
	}
	s := &Server{}
	o := officers.Officer{ID: "content:main", Backend: officers.BackendBuiltin}
	if got, ok := s.askingOfficer(withAskOfficer(context.Background(), o), toolCaller{}); !ok || got.ID != o.ID {
		t.Fatalf("a host instance's session: %+v %t", got, ok)
	}
	if _, ok := s.askingOfficer(context.Background(), toolCaller{}); ok {
		t.Fatal("a caller that is no officer's found one")
	}
}

// TestADecisionIsRefusedOnAttentionAsk: kind decision on attention_ask is
// refused with its own code, before anything is checked or filed (its
// default is applied only on an officer's item asks).
func TestADecisionIsRefusedOnAttentionAsk(t *testing.T) {
	s := &Server{}
	o := officers.Officer{ID: "content:main", Backend: officers.BackendBuiltin}
	_, w, refusal := s.attentionAskContract(context.Background(), o, attention.New{Question: "q"}, "", askContractArgs{Kind: "decision"}, nil)
	var r struct {
		Code  string   `json:"code"`
		Codes []string `json:"codes"`
	}
	if w != nil || json.Unmarshal([]byte(refusal), &r) != nil || r.Code != "ask_contract_refused" || !reflect.DeepEqual(r.Codes, []string{"ask_decision_not_on_attention_ask"}) {
		t.Fatalf("refusal %s (warning %v)", refusal, w)
	}
}

// TestNoDefaultAppliesUntilTheServerDrawsContracts: until the rendering
// ships (askContractRendered), a snapshot never applies a default — whatever
// the ask carried — and the officer's clock is never started.
func TestNoDefaultAppliesUntilTheServerDrawsContracts(t *testing.T) {
	if askContractRendered {
		t.Fatal("askContractRendered is set without the rendering in this tree")
	}
	c, _ := officers.CheckAskContract(officers.AskContractInput{Kind: "decision", Decision: "Post the recap tonight?", WhyNow: "It is due at eight.",
		Options:   []officers.AskOption{{Label: "Post it", Effect: "It goes out at eight."}, {Label: "Hold it", Effect: "It waits for your edit."}},
		Recommend: "Post it", RecommendWhy: "It is ready.", OnExpiry: "Hold it"})
	c.DefaultApplies = true
	(&Server{}).snapshotDefault(context.Background(), 1, "content:main", &c, 0)
	if c.DefaultApplies || c.DefaultFrom != nil {
		t.Fatalf("snapshot %t %v; want not applied", c.DefaultApplies, c.DefaultFrom)
	}
}

// TestAnEscalationKeepsItsLongQuestion: an escalation sent with a decision
// line AND the older question keeps the question as its detail, never
// dropped.
func TestAnEscalationKeepsItsLongQuestion(t *testing.T) {
	s := &Server{}
	o := officers.Officer{ID: "content:main", Backend: officers.BackendBuiltin}
	long := "The venue refused the recap at noon, naming a timeout on their side; the text itself was accepted earlier in the week."
	args := askContractArgs{Kind: "decision", Decision: "Retry the refused recap?", WhyNow: "Today's slot closes at nine.",
		Options:   json.RawMessage(`[{"label":"Retry","effect":"I file it again at eight."},{"label":"Drop it","effect":"Nothing goes out today."}]`),
		Recommend: "Retry", RecommendWhy: "The refusal was a timeout.", OnExpiry: "Drop it"}
	esc, _, refusal := s.completeEscalationAsk(context.Background(), o, officers.StatusEscalated, long, "", args, nil)
	if refusal != "" || esc == nil || esc.Contract == nil || esc.Contract.Detail != long || !strings.HasPrefix(esc.Question, "Retry") {
		t.Fatalf("escalation %+v (refusal %s)", esc, refusal)
	}
}
