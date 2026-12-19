package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

// settleMethods are the attention store's writes that move an ask out of
// open (attention.Store): each one's caller must withdraw its notification.
var settleMethods = map[string]bool{
	"Answer": true, "AnswerFromSession": true, "DeclineCardFromSession": true, "AnswerByChief": true, "Cancel": true,
	"ExpireDue": true, "WithdrawAbout": true, "AnswerInSession": true,
}

// settleHooks are the calls that reach THE one withdrawal (attentionClear):
// askSettled, and answerRecorded (which calls it).
var settleHooks = map[string]bool{"askSettled": true, "answerRecorded": true}

// settleWithoutHook is every function that settles an ask without calling a
// hook itself, with why its notification is still withdrawn (or never was
// sent). Held EXACTLY: a new settling caller fails until it calls askSettled
// or is named here, and one removed fails until its row goes.
var settleWithoutHook = map[string]string{
	"hostDecisionForAnswer": "returns the recorded answer to answerAskFrom, which calls answerRecorded",
	"orphanWindow":          "cancels a notice it filed a moment ago and lost the race to record; askFiled never ran for it, so nothing was pushed",
}

// TestEveryAttentionSettleReachesTheOneWithdrawal reads internal/api's
// source: every function that calls one of the store's settling writes
// (settleMethods) also calls askSettled or answerRecorded — which send THE
// withdrawal, attentionClear — or is in settleWithoutHook with the reason its
// notification goes anyway. This is the seam a new resolve path would slip
// through: its own write, its own bookkeeping, and the notification left up.
func TestEveryAttentionSettleReachesTheOneWithdrawal(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	settlers := map[string]bool{}
	var missing []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			settles, hooked := false, false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if settleHooks[sel.Sel.Name] {
					hooked = true
				}
				if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "Attention" && settleMethods[sel.Sel.Name] {
					settles = true
				}
				return true
			})
			if !settles {
				continue
			}
			settlers[fn.Name.Name] = true
			if !hooked {
				if _, ok := settleWithoutHook[fn.Name.Name]; !ok {
					missing = append(missing, name+": "+fn.Name.Name)
				}
			}
		}
	}
	// Positive control: the scan found the paths it must (the Attention
	// view's answer, the cancel, the expiry sweep).
	for _, want := range []string{"answerAskFrom", "cancelAsk", "expireAsks"} {
		if !settlers[want] {
			t.Fatalf("CONTROL: the scan did not find %s settling an ask (found %v)", want, settlers)
		}
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("%s settles an ask without askSettled or answerRecorded: its notification stays on the owner's devices", m)
	}
	for fn := range settleWithoutHook {
		if !settlers[fn] {
			t.Errorf("settleWithoutHook names %s, which settles no ask any more: remove its row", fn)
		}
	}
}
