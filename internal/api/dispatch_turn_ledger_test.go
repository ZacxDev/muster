package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestEveryAgentStartAsksForAFreshTypedTurn is the CALLER LEDGER of the two
// typed-turn predicates (operator decision "Gate dispatch only"): every say-so
// that STARTS AN AGENT — agent_dispatch, its gate release, a host dispatch —
// asks dispatchTurnFor (the owner's turn, typed on a fresh sign-in), and only
// the say-sos that start nothing — a route, an end card, and dispatchTurnFor
// itself — ask ownerTurnFor. It fails when either set GROWS or SHRINKS: an
// agent start switched back to ownerTurnFor (or a new one added on it) is a
// start a stale session's typed line could make with no card.
//
// ⚠ STRUCTURAL: it pins which predicate each function calls. The behaviour is
// TestAStaleOwnersTypedTurnStartsNoAgent.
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
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "ownerTurnFor" || sel.Sel.Name == "dispatchTurnFor") {
					got[sel.Sel.Name] = append(got[sel.Sel.Name], f+":"+fn.Name.Name)
				}
				return true
			})
		}
	}
	want := map[string][]string{
		"dispatchTurnFor": {
			"agent_dispatch.go:toolAgentDispatch",
			"agent_dispatch.go:toolAgentDispatch",
			"chief_owner_release.go:verifyGateRelease",
			"host_dispatch.go:toolHostDispatch",
			"host_dispatch.go:toolHostDispatch",
			// The cluster model card: raised in the owner's typed turn (this
			// predicate, a fresh sign-in), its tap is that start's say-so —
			// as toolHostDispatch's typed-turn hold is.
			"pod_model_card.go:toolPodModelCard",
		},
		"ownerTurnFor": {
			"chief_say_so.go:ownerSaySo",
			"end_session.go:toolEndSessionPropose",
			"route_many.go:toolRouteMany",
			"session_routes.go:toolRouteToSession",
			// Refuses a route before its confirmation card is filed; starts nothing.
			"session_tap.go:chiefHasNoTurnFor",
		},
	}
	for name, w := range want {
		g := got[name]
		sort.Strings(g)
		if strings.Join(g, "\n") != strings.Join(w, "\n") {
			t.Errorf("callers of %s:\n got %q\nwant %q\n(an agent start asks dispatchTurnFor; only a say-so that starts nothing asks ownerTurnFor)", name, g, w)
		}
	}
}
