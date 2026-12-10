package api

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestEveryAgentStartAsksForAFreshTypedTurn is the CALLER LEDGER of the ONE
// owner_asked predicate, ownerSayFor (ask_answer_authority.go; operator
// decision "Gate dispatch only"), with the ACTION each caller passes: every
// say-so that STARTS AN AGENT — agent_dispatch, its gate release, a host
// dispatch — passes an action that starts one (dispatchAction, or startsAgent:
// true), and only the say-sos that start nothing — a route, route_many, an
// end card — pass one that does not. ownerTurnFor, the typed turn, is asked
// by ownerSayFor alone. It fails when either set GROWS or SHRINKS, or an
// action argument changes: an agent start that stops saying so is a start a
// stale session's typed line could make with no card, and a new action is
// one an answer might authorise.
//
// ⚠ STRUCTURAL: it pins which predicate each function calls, and with what.
// The behaviour is TestAStaleOwnersTypedTurnStartsNoAgent and the
// answer-authority tests (ask_answer_authority_pg_test.go).
func TestEveryAgentStartAsksForAFreshTypedTurn(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "ownerTurnFor" || sel.Sel.Name == "ownerSayFor" ||
					sel.Sel.Name == "dispatchTurnFor") {
					site := f + ":" + fn.Name.Name
					if sel.Sel.Name == "ownerSayFor" && len(c.Args) == 3 {
						var b bytes.Buffer
						_ = printer.Fprint(&b, fset, c.Args[2])
						site += " " + b.String()
					}
					got[sel.Sel.Name] = append(got[sel.Sel.Name], site)
				}
				return true
			})
		}
	}
	want := map[string][]string{
		"dispatchTurnFor": nil,
		"ownerSayFor": {
			// Agent starts: each action says it starts one.
			"agent_dispatch.go:toolAgentDispatch act",
			"agent_dispatch.go:toolAgentDispatch dispatchAction(in)",
			"chief_owner_release.go:verifyGateRelease ownerAction{tool: actGateRelease, startsAgent: true}",
			"host_dispatch.go:toolHostDispatch ownerAction{tool: actHostDispatch, startsAgent: true}",
			"host_dispatch.go:toolHostDispatch ownerAction{tool: actHostDispatch, startsAgent: true}",
			// Say-sos that start nothing.
			"end_session.go:toolEndSessionPropose ownerAction{tool: endSessionProposeTool}",
			"route_many.go:toolRouteMany ownerAction{tool: routeManyToolName}",
			"session_routes.go:toolRouteToSession routeAction(sub)",
		},
		"ownerTurnFor": {
			"ask_answer_authority.go:ownerSayFor",
		},
	}
	for name, w := range want {
		g := got[name]
		sort.Strings(g)
		sort.Strings(w)
		if strings.Join(g, "\n") != strings.Join(w, "\n") {
			t.Errorf("callers of %s:\n got %q\nwant %q\n(every owner_asked site asks ownerSayFor with its action; an agent start's action starts one)", name, g, w)
		}
	}
}
