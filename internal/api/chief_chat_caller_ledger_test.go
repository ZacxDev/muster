package api

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestEveryOwnerTypedChatMessagesCallerIsLedgered is the LEDGER OF CALLERS of
// agents.PGStore.OwnerTypedChatMessages — the read whose rows become quotable
// covering words (quote_source chief_chat) and mark a decision's
// chief_chat_in_view. A line typed from one session's view is about that
// session only (decision 10 as amended, docs/design/session-state.md), so
// every caller of this read must say which session it reads for.
//
// It lists, across the WHOLE module's non-test source, every call of a method
// named OwnerTypedChatMessages (rendered whole, so the session argument is
// pinned, not just the call's presence) and every other reference to one (a
// method value handed elsewhere), and compares BOTH ways: a new caller fails
// until its decision is recorded here, and so does a listed one that is gone
// or whose arguments changed.
//
// ⚠ SCOPE OF THE CLAIM: this read's callers only. Other readers of the
// owner's typed lines (chat_messages rows read through other store methods:
// the proposal binding, the view's chief strip, attribution and display) are
// NOT seen here; their decisions are recorded in the PR that added this test
// (its reader table), not enforced by it.
//
// ⚠ STRUCTURAL: it pins WHICH expression each caller passes as the session,
// not that the expression holds the right key at run time — that is
// chief_chat_scope_pg_test.go's (typed through the view's real door, for a
// Claude Code and an opencode key).
func TestEveryOwnerTypedChatMessagesCallerIsLedgered(t *testing.T) {
	want := map[string]string{
		// The stall check (decideNudge → nudgeChiefChat): the candidate's key,
		// c.Key, arrives as key. Plain Chief-chat lines and the candidate's own
		// view lines only; the filter is in the read's SQL, before its limit.
		`internal/api/chief_chat_quotes.go (*Server).nudgeChiefChat → r.OwnerTypedChatMessages(octx, chief.ID, owner, key, since, chiefnudge.MaxOwnerMessages)`: "scoped: the stall candidate's session key",
	}
	got, decls := ownerTypedCallerSites(t)
	var wantSites []string
	for site := range want {
		wantSites = append(wantSites, site)
	}
	sort.Strings(wantSites)
	if strings.Join(got, "\n") != strings.Join(wantSites, "\n") {
		t.Errorf("LEDGER: the callers of OwnerTypedChatMessages changed.\n got:\n  %s\nwant:\n  %s\n"+
			"Record a decision for every caller: which session's lines it reads (a line typed from a session's view counts "+
			"for that session only; docs/design/session-state.md, decision 10 as amended), or why it is exempt.",
			strings.Join(got, "\n  "), strings.Join(wantSites, "\n  "))
	}
	// Positive control on the scanner: it reached internal/agents and found the
	// one implementation.
	if decls != 1 {
		t.Fatalf("LEDGER/SCANNER: found %d declarations of OwnerTypedChatMessages, want 1; it is not reading the module", decls)
	}
}

// ownerTypedCallerSites scans the module's non-test Go source for calls of and
// references to a method named OwnerTypedChatMessages, and counts the
// function declarations of that name.
func ownerTypedCallerSites(t *testing.T) (sites []string, decls int) {
	t.Helper()
	const name = "OwnerTypedChatMessages"
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("not the module root %s: %v", root, err)
	}
	fset := token.NewFileSet()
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
		rel, _ := filepath.Rel(root, path)
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Contains(src, []byte(name)) {
			return nil
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return err
		}
		render := func(n ast.Node) string {
			var b bytes.Buffer
			_ = printer.Fprint(&b, fset, n)
			return strings.Join(strings.Fields(b.String()), " ")
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Name.Name == name {
				decls++
			}
			at := fn.Name.Name
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				if star, ok := fn.Recv.List[0].Type.(*ast.StarExpr); ok {
					if id, ok := star.X.(*ast.Ident); ok {
						at = "(*" + id.Name + ")." + at
					}
				}
			}
			at = rel + " " + at + " → "
			called := map[*ast.SelectorExpr]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == name {
						called[sel] = true
						sites = append(sites, at+render(c))
					}
				}
				return true
			})
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == name && !called[sel] {
					sites = append(sites, at+"reference "+render(sel))
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(sites)
	return sites, decls
}
