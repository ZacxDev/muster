package api

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// askGateCallersOf are the functions (methods by name) of this package's non-test
// files whose bodies call a function or method named name, sorted, with how
// many calls each makes.
func askGateCallersOf(t *testing.T, name string) map[string]int {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	out := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch f := call.Fun.(type) {
				case *ast.SelectorExpr:
					if f.Sel.Name == name {
						out[fn.Name.Name]++
					}
				case *ast.Ident:
					if f.Name == name {
						out[fn.Name.Name]++
					}
				}
				return true
			})
		}
	}
	return out
}

// TestOfficerAskContractSeamLedger pins the ONE gate's seam: CheckAskContract
// is called by checkOfficerAsk alone, and checkOfficerAsk by exactly the
// three ask paths — officer_ask_person, officer_complete's escalation and
// attention_ask from a builtin officer — each once. A fourth path, or one
// dropped, fails here; and each path's caller in turn is pinned, so a path
// that stops calling its gate fails too.
func TestOfficerAskContractSeamLedger(t *testing.T) {
	if got, want := askGateCallersOf(t, "CheckAskContract"), map[string]int{"checkOfficerAsk": 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("CheckAskContract is called by %v; want %v", got, want)
	}
	want := map[string]int{"askPersonContract": 1, "completeEscalationAsk": 1, "attentionAskContract": 1}
	if got := askGateCallersOf(t, "checkOfficerAsk"); !reflect.DeepEqual(got, want) {
		t.Fatalf("checkOfficerAsk is called by %v; want %v", got, want)
	}
	for gate, caller := range map[string]string{"askPersonContract": "dispatchOfficerTool", "completeEscalationAsk": "dispatchOfficerTool", "attentionAskContract": "toolAttentionAsk"} {
		if got := askGateCallersOf(t, gate); !reflect.DeepEqual(got, map[string]int{caller: 1}) {
			t.Errorf("%s is called by %v; want %s once", gate, got, caller)
		}
	}
	// the escalation's own legacy rules are reached only through its gate
	if got := askGateCallersOf(t, "completeEscalation"); !reflect.DeepEqual(got, map[string]int{"completeEscalationAsk": 2}) {
		t.Errorf("completeEscalation is called by %v; want completeEscalationAsk only", got)
	}
}

// askVerdictFixture is a decision ask missing its why_now (one problem).
func askVerdictFixture() (officers.AskContract, []officers.AskProblem) {
	return officers.CheckAskContract(officers.AskContractInput{Kind: "decision", Decision: "Post the recap tonight?",
		Options:   []officers.AskOption{{Label: "Post it", Effect: "It goes out at eight."}, {Label: "Hold it", Effect: "It waits for your edit."}},
		Recommend: "Post it", RecommendWhy: "It is ready and on time.", IfNoAnswer: "It is held until morning."})
}

// TestAskVerdictWarnAcceptsAndRefuseRefuses: the same ask with a problem is
// filed with its problems and a warning naming the date it is refused from
// (warn), and refused with the structured code, every code and field and the
// full refusal (refuse); with no problem it is a contract ask in either mode.
func TestAskVerdictWarnAcceptsAndRefuseRefuses(t *testing.T) {
	c, probs := askVerdictFixture()
	until := time.Date(2001, 2, 17, 9, 30, 0, 0, time.UTC)
	warn := askVerdict("officer_ask_person", c, probs, officers.AskContractWarn, until)
	if warn.Refusal != "" || warn.Contract != nil || !reflect.DeepEqual(warn.Violations, probs) {
		t.Fatalf("warn: %+v", warn)
	}
	if warn.Warning["refused_from"] != "2001-02-17T09:30:00Z" || !reflect.DeepEqual(warn.Warning["codes"], []string{"ask_missing_fields"}) ||
		!strings.HasPrefix(warn.Warning["fix"].(string), "ask refused (ask_missing_fields)") {
		t.Fatalf("warn's warning: %+v", warn.Warning)
	}
	refuse := askVerdict("officer_ask_person", c, probs, officers.AskContractRefuse, until)
	if refuse.Refusal == "" || refuse.Contract != nil || refuse.Violations != nil {
		t.Fatalf("refuse: %+v", refuse)
	}
	var r struct {
		Error  string   `json:"error"`
		Code   string   `json:"code"`
		Codes  []string `json:"codes"`
		Fields []string `json:"fields"`
	}
	if err := json.Unmarshal([]byte(refuse.Refusal), &r); err != nil {
		t.Fatal(err)
	}
	if r.Code != "ask_contract_refused" || !reflect.DeepEqual(r.Codes, []string{"ask_missing_fields"}) || !reflect.DeepEqual(r.Fields, []string{"why_now"}) ||
		r.Error != officers.AskRefusal("officer_ask_person", "decision", probs) {
		t.Fatalf("refusal: %+v", r)
	}
	ok, none := officers.CheckAskContract(officers.AskContractInput{Kind: "info", Decision: "Which shop sign do you prefer?", WhyNow: "The printer needs it by noon.", IfNoAnswer: "I keep the old sign."})
	for _, mode := range []string{officers.AskContractWarn, officers.AskContractRefuse} {
		if v := askVerdict("attention_ask", ok, none, mode, until); v.Contract == nil || v.Refusal != "" || v.Warning != nil || v.Violations != nil {
			t.Errorf("%s, no problem: %+v", mode, v)
		}
	}
}

// TestAContractEscalationHeadsItsCard: an escalation that met the contract is
// raised with its decision line as the headline, its detail as the question,
// its why_now as the why and the rest as the ask's contract (effects lined up
// with the options); a legacy escalation is raised exactly as before, with
// no contract; a warn-mode one records its problems.
func TestAContractEscalationHeadsItsCard(t *testing.T) {
	c, probs := officers.CheckAskContract(officers.AskContractInput{Kind: "decision", Decision: "Retry the refused recap?", WhyNow: "The venue refused it at noon.",
		Options:   []officers.AskOption{{Label: "Retry", Effect: "I file it again tonight."}, {Label: "Drop", Effect: "Nothing goes out today."}},
		Recommend: "Retry", RecommendWhy: "The refusal was a timeout.", IfNoAnswer: "Nothing goes out today.", OnExpiry: "Drop", Detail: "The refusal named a timeout."})
	if len(probs) != 0 {
		t.Fatal(probs)
	}
	n := builtin.DueNotice{Officer: "content:main", Summary: "the record", Escalation: &officers.EscalationAsk{Question: c.Decision, Why: c.WhyNow, Options: c.Labels(), Contract: &c}}
	got := officerNoticeAsk(n, nil)
	if got.Headline != "Retry the refused recap?" || got.Question != "The refusal named a timeout." || got.Why == nil || got.Why.Text != "The venue refused it at noon." ||
		!reflect.DeepEqual(got.Options, []string{"Retry", "Drop"}) {
		t.Fatalf("contract escalation: %+v", got)
	}
	wantC := &attention.Contract{Kind: "decision", Recommend: "Retry", RecommendWhy: "The refusal was a timeout.", IfNoAnswer: "Nothing goes out today.", OnExpiry: "Drop",
		OptionEffects: []string{"I file it again tonight.", "Nothing goes out today."}}
	if !reflect.DeepEqual(got.Contract, wantC) || got.ContractViolations != nil {
		t.Fatalf("contract %+v violations %+v; want %+v", got.Contract, got.ContractViolations, wantC)
	}
	if _, err := attention.Clean(got); err != nil {
		t.Fatalf("the contract escalation's ask does not clean: %v", err)
	}
	legacy := officerNoticeAsk(builtin.DueNotice{Officer: "content:main", Summary: "the record",
		Escalation: &officers.EscalationAsk{Question: "Post it again?", Why: "It may not have gone out.", Options: []string{"Post", "Leave"}}}, nil)
	if legacy.Headline != "" || legacy.Question != "Post it again?" || legacy.Contract != nil || legacy.ContractViolations != nil {
		t.Fatalf("legacy escalation: %+v", legacy)
	}
	warned := officerNoticeAsk(builtin.DueNotice{Officer: "content:main", Summary: "the record",
		Escalation: &officers.EscalationAsk{Question: "Post it again?", Why: "It may not have gone out.", Violations: []officers.AskProblem{{Code: "ask_missing_fields", Field: "kind", Message: "missing: kind"}}}}, nil)
	if want := []attention.ContractViolation{{Code: "ask_missing_fields", Field: "kind", Message: "missing: kind"}}; !reflect.DeepEqual(warned.ContractViolations, want) || warned.Contract != nil {
		t.Fatalf("warned escalation: %+v", warned)
	}
}

// TestBuiltinOfficerAskToolsOfferTheContract: officer_ask_person requires the
// contract's fields and takes options as {label, effect}; officer_complete
// offers them for an escalation; attention_ask as a builtin officer is
// offered them (plus effects), and the shared definition is left untouched.
func TestBuiltinOfficerAskToolsOfferTheContract(t *testing.T) {
	o := officers.Officer{ID: "content:main", Backend: officers.BackendBuiltin}
	propsOf := func(p map[string]any) map[string]any { return p["properties"].(map[string]any) }
	var ask, complete map[string]any
	for _, d := range officerToolDefs() {
		switch d.Name {
		case officers.ToolAskPerson:
			ask = officerToolDefFor(o, d).Parameters
		case officers.ToolComplete:
			complete = officerToolDefFor(o, d).Parameters
		}
	}
	req, _ := ask["required"].([]string)
	sort.Strings(req)
	if want := []string{"decision", "if_no_answer", "item_id", "kind", "why_now"}; !reflect.DeepEqual(req, want) {
		t.Fatalf("officer_ask_person requires %q; want %q", req, want)
	}
	for _, p := range []map[string]any{propsOf(ask), propsOf(complete)} {
		for _, k := range []string{"kind", "decision", "why_now", "if_no_answer", "recommend", "recommend_why", "used_for", "on_expiry", "detail"} {
			if _, ok := p[k]; !ok {
				t.Errorf("a builtin officer's ask tool lacks %s", k)
			}
		}
		if items := p["options"].(map[string]any)["items"].(map[string]any); items["type"] != "object" {
			t.Errorf("options' items are %v; want {label, effect} objects", items["type"])
		}
	}
	shared := attentionToolDefs(true)[0]
	before, _ := json.Marshal(shared)
	got := withAskContractProps(shared)
	after, _ := json.Marshal(shared)
	if string(before) != string(after) {
		t.Fatal("withAskContractProps changed the shared attention_ask definition")
	}
	for _, k := range []string{"kind", "decision", "why_now", "if_no_answer", "effects", "question", "options"} {
		if _, ok := propsOf(got.Parameters)[k]; !ok {
			t.Errorf("attention_ask for a builtin officer lacks %s", k)
		}
	}
}

// TestWithAskContractWarning: the warning is added to a JSON object answer
// under ask_contract; nil leaves the body byte for byte.
func TestWithAskContractWarning(t *testing.T) {
	body := []byte(`{"ask":{"id":7}}`)
	if got := withAskContractWarning(body, nil); string(got) != string(body) {
		t.Fatalf("nil warning: %s", got)
	}
	got := withAskContractWarning(body, map[string]any{"codes": []string{"ask_bad_kind"}})
	if string(got) != `{"ask":{"id":7},"ask_contract":{"codes":["ask_bad_kind"]}}` {
		t.Fatalf("with a warning: %s", got)
	}
}

// TestAskContractArgsMergeEffects: attention_ask's effects land on the
// options at their positions; an option's own effect is kept.
func TestAskContractArgsMergeEffects(t *testing.T) {
	a := askContractArgs{Options: json.RawMessage(`["Now", {"label":"Later","effect":"Own effect."}, "Never"]`), Effects: []string{"First.", "Ignored.", ""}}
	got, err := a.options()
	want := []officers.AskOption{{Label: "Now", Effect: "First."}, {Label: "Later", Effect: "Own effect."}, {Label: "Never"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("options() = %+v, %v", got, err)
	}
	if !(askContractArgs{Effects: []string{"x"}}).given(nil) || (askContractArgs{}).given([]officers.AskOption{{Label: "x"}}) {
		t.Fatal("given() misreads effects")
	}
}
