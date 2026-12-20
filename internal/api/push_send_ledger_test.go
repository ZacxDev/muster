package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestEveryPushSendIsRecorded is THE LEDGER of push sends: over every
// non-test Go file in the module, each function that calls SendTo (the push
// service's send) must call beginPushLog BEFORE it and settlePushLog AFTER
// it, and the set of such functions is exactly {sendPush}. A new path that
// sends a push without recording it — a second SendTo anywhere — fails here
// by name, so every push kind is in push_log by construction.
func TestEveryPushSendIsRecorded(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	parsed := 0
	senders := map[string]bool{}
	var bad []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata", "web":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		parsed++
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			var sends, begins, settles []token.Pos
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				name := ""
				switch f := call.Fun.(type) {
				case *ast.SelectorExpr:
					name = f.Sel.Name
				case *ast.Ident:
					name = f.Name
				}
				switch name {
				case "SendTo":
					sends = append(sends, call.Pos())
				case "beginPushLog":
					begins = append(begins, call.Pos())
				case "settlePushLog":
					settles = append(settles, call.Pos())
				}
				return true
			})
			if len(sends) == 0 {
				continue
			}
			rel, _ := filepath.Rel(root, path)
			senders[rel+" "+fn.Name.Name] = true
			for _, at := range sends {
				before, after := false, false
				for _, b := range begins {
					before = before || b < at
				}
				for _, a := range settles {
					after = after || a > at
				}
				if !before || !after {
					bad = append(bad, fset.Position(at).String()+" in "+fn.Name.Name+
						": a push sent with no push_log record (beginPushLog before it, settlePushLog after)")
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if parsed < 200 {
		t.Fatalf("the scanner parsed only %d file(s) under %s; it is wired to nothing", parsed, root)
	}
	for _, b := range bad {
		t.Error(b)
	}
	var got []string
	for k := range senders {
		got = append(got, k)
	}
	sort.Strings(got)
	if want := "internal/api/push_routes.go sendPush"; strings.Join(got, ",") != want {
		t.Errorf("the functions that send a push are %v; want exactly [%s] — every push goes through the one recorded send", got, want)
	}
}
