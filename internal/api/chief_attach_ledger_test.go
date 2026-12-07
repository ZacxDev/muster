package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"sort"
	"strings"
	"testing"
)

// TestEveryOwnerChatDoorChecksAttachments is the SEAM LEDGER between the
// owner's typed chat doors and the attachment check (chief_attach.go): every
// function in this package that reads who TYPED a line (ownerTypedBy — the
// doors that take a line the chief's owner typed: the chat socket, the
// composer's POST and the view's chief door) calls chiefAttachRefusal, and
// nothing else does. It fails when either set grows or shrinks, so a fourth
// door added without the check is caught here, and so is a check moved off a
// door.
//
// ⚠ STRUCTURAL: it pins that each door CALLS the check, not that it acts on
// the answer; the behaviour is TestOnlyTheChiefsOwnerAttachesItsOwnFiles (the
// POST) and TestTheChiefChatSocketRefusesAForeignAttachment (the socket).
func TestEveryOwnerChatDoorChecksAttachments(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	callers := func(fn string) string {
		seen := map[string]bool{}
		for _, pkg := range pkgs {
			for _, f := range pkg.Files {
				for _, d := range f.Decls {
					fd, ok := d.(*ast.FuncDecl)
					if !ok || fd.Body == nil {
						continue
					}
					ast.Inspect(fd.Body, func(n ast.Node) bool {
						call, ok := n.(*ast.CallExpr)
						if !ok {
							return true
						}
						switch f := call.Fun.(type) {
						case *ast.Ident:
							seen[fd.Name.Name] = seen[fd.Name.Name] || f.Name == fn
						case *ast.SelectorExpr:
							seen[fd.Name.Name] = seen[fd.Name.Name] || f.Sel.Name == fn
						}
						return true
					})
				}
			}
		}
		var out []string
		for k, v := range seen {
			if v {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	const want = "handleAgentSend handleAgentWS handleViewChief"
	if got := callers("ownerTypedBy"); got != want {
		t.Errorf("the owner's typed doors (callers of ownerTypedBy) are %q; want %q — a new door must call chiefAttachRefusal and be listed here", got, want)
	}
	if got := callers("chiefAttachRefusal"); got != want {
		t.Errorf("the callers of chiefAttachRefusal are %q; want the owner's typed doors %q", got, want)
	}
}
