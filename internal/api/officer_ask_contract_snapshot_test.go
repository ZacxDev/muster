package api

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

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
	if got, host, ok := s.askingOfficer(withAskOfficer(context.Background(), o), toolCaller{}); !ok || !host || got.ID != o.ID {
		t.Fatalf("a host instance's session: %+v %t %t", got, host, ok)
	}
	if _, _, ok := s.askingOfficer(context.Background(), toolCaller{}); ok {
		t.Fatal("a caller that is no officer's found one")
	}
}

// TestADecisionOnAttentionAskIsAProblem: kind decision on attention_ask is
// a contract problem with its own code (its default is applied only on an
// officer's item asks): in warn mode the ask is filed with it and the
// officer told; in refuse mode it is refused.
func TestADecisionOnAttentionAskIsAProblem(t *testing.T) {
	s := &Server{}
	o := officers.Officer{ID: "content:main", Backend: officers.BackendBuiltin}
	args := askContractArgs{Kind: "decision", Decision: "Post the recap tonight?", WhyNow: "It is due at eight.",
		Options:   json.RawMessage(`[{"label":"Post it","effect":"It goes out at eight."},{"label":"Hold it","effect":"It waits for your edit."}]`),
		Recommend: "Post it", RecommendWhy: "It is ready.", OnExpiry: "Hold it"}
	opts, _ := args.options()
	n, w, refusal := s.attentionAskContract(context.Background(), o, false, attention.New{Question: "q"}, "", args, opts)
	if refusal != "" || w == nil || !reflect.DeepEqual(w["codes"], []string{"ask_decision_not_on_attention_ask"}) || n.Contract != nil {
		t.Fatalf("warn mode: refusal %s, warning %v, contract %+v", refusal, w, n.Contract)
	}
	c, probs := officers.CheckAskContract(args.input(opts, "", "", ""))
	probs = append(probs, officers.AskProblem{Code: officers.AskCodeDecisionNotOnAttention, Field: "kind", Message: "m"})
	if v := judgeAsk("attention_ask", c, probs, officers.AskContractRefuse, time.Time{}, false); v.Refusal == "" || !strings.Contains(v.Refusal, "ask_decision_not_on_attention_ask") {
		t.Fatalf("refuse mode: %+v", v)
	}
}

// TestAHostOfficersMirroredAskIsNeverRefused: a host officer's mirrored
// session (warnOnly: its attention_ask schema offers no contract) is judged
// under warn even when its officer refuses — filed with its problems, told
// to put decisions through its officer tools — while the same ask from a
// path that offers the contract is refused.
func TestAHostOfficersMirroredAskIsNeverRefused(t *testing.T) {
	c, probs := officers.CheckAskContract(officers.AskContractInput{Decision: "Post it?"})
	if v := judgeAsk("attention_ask", c, probs, officers.AskContractRefuse, time.Time{}, true); v.Refusal != "" || v.Warning == nil ||
		!strings.Contains(v.Warning["note"].(string), "never refused") || !strings.Contains(v.Warning["note"].(string), "officer_ask_person") {
		t.Fatalf("host session: %+v", v)
	}
	if v := judgeAsk("attention_ask", c, probs, officers.AskContractRefuse, time.Time{}, false); v.Refusal == "" {
		t.Fatalf("an officer path in refuse mode: %+v", v)
	}
}

// TestOnlyTheOwnersExpiredAskAppliesTheDefault: an escalation's no-answer
// default is applied when the OWNER's own ask expires — never another
// recipient's — and only for an expired decision whose snapshot applied.
func TestOnlyTheOwnersExpiredAskAppliesTheDefault(t *testing.T) {
	a := attention.Ask{Status: attention.Expired, Contract: &attention.Contract{Kind: "decision", OnExpiry: "Hold it", DefaultApplies: true}}
	if got := escalationDefault(a, 1, 1); got != "Hold it" {
		t.Fatalf("the owner's expired ask: %q", got)
	}
	if got := escalationDefault(a, 2, 1); got != "" {
		t.Fatalf("another recipient's expired ask applied %q", got)
	}
	for name, edit := range map[string]func(*attention.Ask){
		"answered":     func(a *attention.Ask) { a.Status = attention.Answered },
		"snapshot not": func(a *attention.Ask) { a.Contract.DefaultApplies = false },
		"an info ask":  func(a *attention.Ask) { a.Contract.Kind = "info" },
		"no contract":  func(a *attention.Ask) { a.Contract = nil },
	} {
		b := a
		cc := *a.Contract
		b.Contract = &cc
		edit(&b)
		if got := escalationDefault(b, 1, 1); got != "" {
			t.Errorf("%s: applied %q", name, got)
		}
	}
}

// callOffsets are the source offsets, in fn (a function of this package's
// non-test files), of every call to a function or method named name.
func callOffsets(t *testing.T, fn, name string) []int {
	t.Helper()
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	var out []int
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || fd.Name.Name != fn {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == name {
						out = append(out, fset.Position(call.Pos()).Offset)
					}
				}
				return true
			})
		}
	}
	return out
}

// TestTheClockStartsOnlyOnceAnAskIsFiled: an officer's 14-day clock starts
// (markContractShown) only AFTER its contract ask is filed, on each path
// that files one — after officer_ask_person's CreateAsk, after attention_ask's
// Create, after an escalation notice's Create — so a refused ask never starts
// it; the snapshot itself only reads (snapshotDefault never records).
func TestTheClockStartsOnlyOnceAnAskIsFiled(t *testing.T) {
	want := map[string]int{"officerAskPerson": 1, "toolAttentionAsk": 1, "raiseOfficerNotice": 1}
	if got := askGateCallersOf(t, "markContractShown"); !reflect.DeepEqual(got, want) {
		t.Fatalf("markContractShown is called by %v; want %v", got, want)
	}
	for fn, create := range map[string]string{"officerAskPerson": "CreateAsk", "toolAttentionAsk": "Create", "raiseOfficerNotice": "Create"} {
		marks, creates := callOffsets(t, fn, "markContractShown"), callOffsets(t, fn, create)
		if len(marks) != 1 || len(creates) == 0 || marks[0] < creates[0] {
			t.Errorf("%s: markContractShown at %v, %s at %v: want it after the filing", fn, marks, create, creates)
		}
	}
	if got := askGateCallersOf(t, "ContractShown"); !reflect.DeepEqual(got, map[string]int{"markContractShown": 1}) {
		t.Fatalf("ContractShown (which starts the clock) is called by %v; want markContractShown only", got)
	}
}

// TestNoDefaultAppliesUntilTheServerDrawsContracts: this tree draws contract
// asks (ask_contract_render.go), so askContractRendered is set; and a
// snapshot with no store to read still never applies a default, whatever the
// ask carried.
func TestNoDefaultAppliesUntilTheServerDrawsContracts(t *testing.T) {
	if !askContractRendered {
		t.Fatal("askContractRendered is off in the tree that draws contract asks")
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
	// a detail sent beside it: both kept, the detail first
	args.Detail = "The refusal came from the venue's side."
	esc, _, refusal = s.completeEscalationAsk(context.Background(), o, officers.StatusEscalated, long, "", args, nil)
	if refusal != "" || esc == nil || esc.Contract.Detail != "The refusal came from the venue's side.\n\n"+long {
		t.Fatalf("detail and question: %+v (refusal %s)", esc, refusal)
	}
}
