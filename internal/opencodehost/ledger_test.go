package opencodehost

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// sourceFiles is this package's non-test Go files, parsed.
func sourceFiles(t *testing.T) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	out := map[string]*ast.File{}
	for _, n := range names {
		if strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, n, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = f
	}
	if len(out) < 4 {
		t.Fatalf("instrument check: %d source files", len(out))
	}
	return fset, out
}

// enclosing is the name of the function each call expression sits in.
func callsIn(f *ast.File, match func(*ast.CallExpr) bool) map[string][]*ast.CallExpr {
	out := map[string][]*ast.CallExpr{}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && match(c) {
				out[fd.Name.Name] = append(out[fd.Name.Name], c)
			}
			return true
		})
	}
	return out
}

func selectorName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.Ident:
		return x.Name
	}
	return ""
}

func exprText(fset *token.FileSet, src []byte, e ast.Expr) string {
	return string(src[fset.Position(e.Pos()).Offset:fset.Position(e.End()).Offset])
}

// TestTheClientMakesOnlyGETsExceptTheMintTheRepliesAndTheSend: the ONE place
// a request is built is Client.request; every call of it names
// http.MethodGet except exactly six: mint's POST to /api/pair, reply's POST
// (an answer to a permission request or a form), prompt's POST (the API send,
// docs/design/opencode-first-class.md), command's POST (a slash command the
// person sent, commands.go), createSession's POST to /api/session
// (the launcher's and the host spawn's) and removeSession's DELETE (the host
// spawn's, of the session it created, docs/design/chief-dispatch.md 3.6); mint
// is called only by Pair and Renew, reply only by ReplyPermission and
// ReplyForm, prompt only by Prompt, command only by RunCommand, createSession only by CreateSession and
// removeSession only by RemoveSession; and no file spells another way to send
// (http.Post, a Client.Post, a raw method string). So muster-mirror cannot
// interrupt, run a shell, write a file or change anything else on the
// opencode server — whatever the rest of the code does. An INVARIANT GUARD;
// mutation-checked in the PRs that added reply and prompt.
func TestTheClientMakesOnlyGETsExceptTheMintTheRepliesAndTheSend(t *testing.T) {
	fset, files := sourceFiles(t)
	var builders, requests, mints, replies, prompts, commands, creates, removes []string
	for name, f := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for fn, calls := range callsIn(f, func(c *ast.CallExpr) bool {
			s := selectorName(c.Fun)
			return strings.HasPrefix(s, "NewRequest") || s == "Post" || s == "PostForm" || s == "Head" || s == "Patch" || s == "Put"
		}) {
			for range calls {
				builders = append(builders, fn)
			}
		}
		for fn, calls := range callsIn(f, func(c *ast.CallExpr) bool { return selectorName(c.Fun) == "request" }) {
			for _, c := range calls {
				if len(c.Args) < 2 {
					t.Fatalf("%s: a request call with %d args", fn, len(c.Args))
				}
				requests = append(requests, fn+" "+exprText(fset, src, c.Args[1])+" "+exprText(fset, src, c.Args[2]))
			}
		}
		for fn, calls := range callsIn(f, func(c *ast.CallExpr) bool { return selectorName(c.Fun) == "mint" }) {
			for range calls {
				mints = append(mints, fn)
			}
		}
		for fn, calls := range callsIn(f, func(c *ast.CallExpr) bool { return selectorName(c.Fun) == "reply" }) {
			for range calls {
				replies = append(replies, fn)
			}
		}
		for fn, calls := range callsIn(f, func(c *ast.CallExpr) bool { return selectorName(c.Fun) == "prompt" }) {
			for range calls {
				prompts = append(prompts, fn)
			}
		}
		for fn, calls := range callsIn(f, func(c *ast.CallExpr) bool { return selectorName(c.Fun) == "command" }) {
			for range calls {
				commands = append(commands, fn)
			}
		}
		for fn, calls := range callsIn(f, func(c *ast.CallExpr) bool { return selectorName(c.Fun) == "createSession" }) {
			for range calls {
				creates = append(creates, fn)
			}
		}
		for fn, calls := range callsIn(f, func(c *ast.CallExpr) bool { return selectorName(c.Fun) == "removeSession" }) {
			for range calls {
				removes = append(removes, fn)
			}
		}
		// No method spelled as a literal anywhere; MethodDelete only in
		// removeSession (counted below, through request).
		for _, m := range []string{`"POST"`, `"PUT"`, `"PATCH"`, `"DELETE"`, "MethodPut", "MethodPatch"} {
			if strings.Contains(string(src), m) {
				t.Errorf("%s spells %s", name, m)
			}
		}
	}
	sort.Strings(requests)
	sort.Strings(mints)
	sort.Strings(replies)
	if len(builders) != 1 || builders[0] != "request" {
		t.Errorf("requests are built in %q, want only Client.request", builders)
	}
	want := []string{
		"Events http.MethodGet \"/api/event\"",
		"command http.MethodPost path",
		"createSession http.MethodPost \"/api/session\"",
		"get http.MethodGet path",
		"mint http.MethodGet \"/auth/connect/\"+url.PathEscape(code.Code)",
		"mint http.MethodPost \"/api/pair\"",
		"prompt http.MethodPost path",
		"removeSession http.MethodDelete path",
		"reply http.MethodPost path",
	}
	if strings.Join(requests, "\n") != strings.Join(want, "\n") {
		t.Errorf("the requests this package sends:\n%s\nwant:\n%s", strings.Join(requests, "\n"), strings.Join(want, "\n"))
	}
	if strings.Join(mints, ",") != "Pair,Renew" {
		t.Errorf("mint is called from %q, want Pair and Renew only", mints)
	}
	if strings.Join(replies, ",") != "ReplyForm,ReplyPermission" {
		t.Errorf("reply is called from %q, want ReplyPermission and ReplyForm only", replies)
	}
	if strings.Join(prompts, ",") != "Prompt" {
		t.Errorf("prompt is called from %q, want Prompt only", prompts)
	}
	if strings.Join(commands, ",") != "RunCommand" {
		t.Errorf("command is called from %q, want RunCommand only", commands)
	}
	if strings.Join(creates, ",") != "CreateSession" {
		t.Errorf("createSession is called from %q, want CreateSession only", creates)
	}
	if strings.Join(removes, ",") != "RemoveSession" {
		t.Errorf("removeSession is called from %q, want RemoveSession only", removes)
	}
}
