package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
)

// TestOnlyAnApprovingAnswersDeliveryMarksAnAnswerTurn is the SETTER LEDGER of
// the answer-turn marker (agents.answer_turn_*, migration 0229) — what lets an
// owner's answer stand for owner_asked (ask_answer_authority.go). Every call
// of its store writers and of markAnswerTurn, and every string literal naming
// an answer_turn_ column, across the module's non-test source, compared BOTH
// ways: a new writer fails, and so does a listed one that is gone.
//
// ⚠ STRUCTURAL. The behaviour is ask_answer_authority_pg_test.go.
func TestOnlyAnApprovingAnswersDeliveryMarksAnAnswerTurn(t *testing.T) {
	want := []string{
		// The store: set, clear, read — the only SQL naming the columns.
		"internal/agents/pgstore.go (*PGStore).AnswerTurnInFlight → sql answer_turn_",
		"internal/agents/pgstore.go (*PGStore).ClearAnswerTurn → sql answer_turn_",
		"internal/agents/pgstore.go (*PGStore).SetAnswerTurn → sql answer_turn_",
		// Its writers, called from markAnswerTurn only.
		"internal/api/ask_answer_authority.go (*Server).markAnswerTurn → ClearAnswerTurn",
		"internal/api/ask_answer_authority.go (*Server).markAnswerTurn → SetAnswerTurn",
		// The one caller of markAnswerTurn: the delivery of an answer that
		// passed answerGrantRefusal.
		"internal/api/attention_delivery.go (*Server).deliverAnswer → markAnswerTurn",
	}
	got := answerTurnSites(t)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the answer-turn marker's writers changed.\n got:\n  %s\nwant:\n  %s\nOnly the delivery of the owner's approving "+
			"answer may mark an answer turn: it is what lets that answer stand for owner_asked.",
			strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if len(got) < 6 {
		t.Fatalf("scanner found only %d sites; it is not reading the module", len(got))
	}
}

func answerTurnSites(t *testing.T) []string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("not the module root %s: %v", root, err)
	}
	calls := map[string]bool{"SetAnswerTurn": true, "ClearAnswerTurn": true, "markAnswerTurn": true}
	fset := token.NewFileSet()
	seen := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == "node_modules" || (strings.HasPrefix(n, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				switch rt := fn.Recv.List[0].Type.(type) {
				case *ast.StarExpr:
					if id, ok := rt.X.(*ast.Ident); ok {
						name = "(*" + id.Name + ")." + name
					}
				case *ast.Ident:
					name = rt.Name + "." + name
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					if sel, ok := x.Fun.(*ast.SelectorExpr); ok && calls[sel.Sel.Name] {
						seen[rel+" "+name+" → "+sel.Sel.Name] = true
					}
				case *ast.BasicLit:
					if x.Kind == token.STRING && strings.Contains(x.Value, "answer_turn_") {
						seen[rel+" "+name+" → sql answer_turn_"] = true
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// TestAProposalMatchesExactlyItsOwnAction pins proposalMatches with literal
// actions: the proposed one passes; each field changed, a tool no card may
// propose, and a call carrying what a proposal cannot name do not.
func TestAProposalMatchesExactlyItsOwnAction(t *testing.T) {
	route := &attention.Proposal{Approve: "Yes", Tool: "route_to_session", Subject: "mirror:5e55a1d0-0000-4000-8000-00000000a11c"}
	start := &attention.Proposal{Approve: "Yes", Tool: "agent_dispatch", Target: "pod/claude-code", TaskID: 41, Repo: "acme/widgets"}
	for _, c := range []struct {
		name string
		p    *attention.Proposal
		act  ownerAction
		want bool
	}{
		{"the proposed route", route, ownerAction{tool: "route_to_session", subject: "mirror:5e55a1d0-0000-4000-8000-00000000a11c"}, true},
		{"another session", route, ownerAction{tool: "route_to_session", subject: "mirror:0dd5e551-0000-4000-8000-0000000000b2"}, false},
		{"a start on a route's card", route, ownerAction{tool: "agent_dispatch", target: "pod/claude-code", startsAgent: true}, false},
		{"route_many on a route's card", route, ownerAction{tool: "route_many", subject: "mirror:5e55a1d0-0000-4000-8000-00000000a11c"}, false},
		{"the proposed start", start, dispatchAction(agentDispatchIn{Target: "pod/claude-code", TaskID: 41, Repo: "Acme/Widgets"}), true},
		{"another target", start, dispatchAction(agentDispatchIn{Target: "pod/gateway", TaskID: 41, Repo: "acme/widgets"}), false},
		{"another task", start, dispatchAction(agentDispatchIn{Target: "pod/claude-code", TaskID: 42, Repo: "acme/widgets"}), false},
		{"no task", start, dispatchAction(agentDispatchIn{Target: "pod/claude-code", Repo: "acme/widgets"}), false},
		{"another repo", start, dispatchAction(agentDispatchIn{Target: "pod/claude-code", TaskID: 41, Repo: "acme/other"}), false},
		{"a model added", start, dispatchAction(agentDispatchIn{Target: "pod/claude-code", TaskID: 41, Repo: "acme/widgets", Model: "m"}), false},
		{"a worker pool added", start, dispatchAction(agentDispatchIn{Target: "pod/claude-code", TaskID: 41, Repo: "acme/widgets", WorkerPool: "p"}), false},
		{"a gate release", start, ownerAction{tool: actGateRelease, target: "pod/claude-code", taskID: 41, repo: "acme/widgets", startsAgent: true}, false},
		{"a host start", start, ownerAction{tool: actHostDispatch, target: "pod/claude-code", taskID: 41, repo: "acme/widgets", startsAgent: true}, false},
		{"no proposal", nil, ownerAction{tool: "route_to_session", subject: "mirror:5e55a1d0-0000-4000-8000-00000000a11c"}, false},
	} {
		if got := proposalMatches(c.p, c.act); got != c.want {
			t.Errorf("%s: proposalMatches = %v, want %v", c.name, got, c.want)
		}
	}
}
