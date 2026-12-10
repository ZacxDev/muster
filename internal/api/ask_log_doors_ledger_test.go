package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
)

// attentionAssertions reads internal/api's source for every type assertion on
// the server's attention store (`<recv>.ext.Attention.(T)`) and returns, for
// each, where it is and the methods T names. T is an interface declared in
// this package or an interface literal; anything else is a failure, since
// the check below could not see it.
func attentionAssertions(t *testing.T) map[string][]string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	ifaces := map[string]*ast.InterfaceType{}
	type site struct {
		pos string
		typ ast.Expr
	}
	var sites []site
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.TypeSpec:
				if it, ok := n.Type.(*ast.InterfaceType); ok {
					ifaces[n.Name.Name] = it
				}
			case *ast.TypeAssertExpr:
				sel, ok := n.X.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Attention" || n.Type == nil {
					return true
				}
				if ext, ok := sel.X.(*ast.SelectorExpr); ok && ext.Sel.Name == "ext" {
					sites = append(sites, site{fset.Position(n.Pos()).String(), n.Type})
				}
			}
			return true
		})
	}
	out := map[string][]string{}
	for _, s := range sites {
		var it *ast.InterfaceType
		label := s.pos
		switch x := s.typ.(type) {
		case *ast.Ident:
			it = ifaces[x.Name]
			label += " (" + x.Name + ")"
		case *ast.InterfaceType:
			it = x
		}
		if it == nil {
			t.Errorf("%s: s.ext.Attention is asserted to a type this test cannot read; name an interface declared in internal/api", label)
			continue
		}
		for _, m := range it.Methods.List {
			if len(m.Names) == 0 {
				t.Errorf("%s: an embedded interface in an asserted type; list its methods", label)
				continue
			}
			for _, n := range m.Names {
				out[label] = append(out[label], n.Name)
			}
		}
	}
	return out
}

// TestTheAskLogWrapperForwardsEveryOptionalAttentionDoor: with the ask log on
// (UseExtensions), s.ext.Attention is askLoggingAttention, which embeds
// attention.Store and so has only that interface's methods. Every optional
// interface a caller asserts on s.ext.Attention — read from the source, not
// listed here — must be satisfied by the wrapped store whenever the store it
// wraps (attention.PGStore, production's) satisfies it, with the same
// signature: else the assertion fails only when the log is on, which is
// production. Red at origin/main: FollowedAsks, AnswerTeamPageCard and
// CancelTeamPageCard were not forwarded.
func TestTheAskLogWrapperForwardsEveryOptionalAttentionDoor(t *testing.T) {
	sites := attentionAssertions(t)
	// Positive control: the scan finds the assertions known to exist, so an
	// empty or broken scan cannot pass as "nothing to forward".
	seen := map[string]bool{}
	for _, ms := range sites {
		for _, m := range ms {
			seen[m] = true
		}
	}
	for _, m := range []string{"FollowedAsks", "AnswerTeamPageCard", "CancelTeamPageCard"} {
		if !seen[m] {
			t.Errorf("the scan did not find the assertion for %s; the scan is broken (or the assertion moved: update this control)", m)
		}
	}
	inner := reflect.TypeOf(&attention.PGStore{})
	wrapped := reflect.TypeOf(askLoggingAttention{})
	labels := make([]string, 0, len(sites))
	for l := range sites {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	for _, l := range labels {
		for _, name := range sites[l] {
			im, ok := inner.MethodByName(name)
			if !ok {
				t.Errorf("%s asserts %s, which attention.PGStore does not have: the assertion never holds in production", l, name)
				continue
			}
			wm, ok := wrapped.MethodByName(name)
			if !ok {
				t.Errorf("%s asserts %s, which askLoggingAttention does not forward: with the ask log on the assertion fails", l, name)
				continue
			}
			if !sameMethodSig(im.Type, wm.Type) {
				t.Errorf("%s: askLoggingAttention.%s is %v; the store's is %v", l, name, wm.Type, im.Type)
			}
		}
	}
}

// sameMethodSig compares two method types (receiver first) past the receiver.
func sameMethodSig(a, b reflect.Type) bool {
	if a.NumIn() != b.NumIn() || a.NumOut() != b.NumOut() || a.IsVariadic() != b.IsVariadic() {
		return false
	}
	for i := 1; i < a.NumIn(); i++ {
		if a.In(i) != b.In(i) {
			return false
		}
	}
	for i := 0; i < a.NumOut(); i++ {
		if a.Out(i) != b.Out(i) {
			return false
		}
	}
	return true
}
