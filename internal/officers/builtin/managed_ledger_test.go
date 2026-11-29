package builtin_test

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
)

// THE LOCK'S LEDGER (managed.go). The lock itself is the database's (0195),
// so a writer added later is refused without anyone remembering it; what
// this pins is the one way THROUGH it, failing when a set grows OR shrinks:
//
//   - the one place the lock is opened (unlockTx and its setting), and its
//     two callers;
//   - every caller of those two in the module: the reconciler's two routes.

// moduleRoot is the repository root (this package is internal/officers/builtin).
func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("no go.mod at %s: %v", root, err)
	}
	return root
}

// site is where something is in the module: its file (from the root) and the
// enclosing function, or "const <name>" / "var <name>" at package level.
func siteOf(rel string, decl ast.Decl) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		return rel + ":" + d.Name.Name
	case *ast.GenDecl:
		for _, sp := range d.Specs {
			if vs, ok := sp.(*ast.ValueSpec); ok && len(vs.Names) > 0 {
				return rel + ":" + d.Tok.String() + " " + vs.Names[0].Name
			}
		}
	}
	return rel + ":?"
}

// walkModule calls fn on every top-level declaration of every non-test Go
// file in the module (vendored and generated web trees left out).
func walkModule(t *testing.T, fn func(rel string, decl ast.Decl)) int {
	t.Helper()
	root := moduleRoot(t)
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "vendor", ".git", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		files++
		rel, _ := filepath.Rel(root, path)
		for _, decl := range f.Decls {
			fn(filepath.ToSlash(rel), decl)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestTheLockIsOpenedInOnePlace: the lock's setting is spelled in Go only in
// managed.go's unlockSetting; unlockTx is called only by ReconcileType and
// UnmanageType; and THOSE are called only by the reconciler's two routes
// (internal/api) — so no other path can write a managed type
// or change whether one is.
func TestTheLockIsOpenedInOnePlace(t *testing.T) {
	var setting, unlockers, callers []string
	files := walkModule(t, func(rel string, decl ast.Decl) {
		ast.Inspect(decl, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind == token.STRING && strings.Contains(x.Value, "officer_type_unlock") {
					setting = append(setting, siteOf(rel, decl))
				}
			case *ast.CallExpr:
				var name string
				switch fn := x.Fun.(type) {
				case *ast.SelectorExpr:
					name = fn.Sel.Name
				case *ast.Ident:
					name = fn.Name
				}
				switch name {
				case "unlockTx":
					unlockers = append(unlockers, siteOf(rel, decl))
				case "ReconcileType", "UnmanageType":
					callers = append(callers, name+" from "+siteOf(rel, decl))
				}
			}
			return true
		})
	})
	if files < 100 {
		t.Fatalf("the walk read %d Go files; the module has hundreds: the walk is broken", files)
	}
	for _, c := range []struct {
		what      string
		got, want []string
	}{
		{"the unlock setting's spellings", setting, []string{"internal/officers/builtin/managed.go:const unlockSetting"}},
		{"unlockTx's callers", unlockers, []string{"internal/officers/builtin/managed.go:ReconcileType", "internal/officers/builtin/managed.go:UnmanageType"}},
		{"the unlocking methods' callers", callers, []string{
			"ReconcileType from internal/api/officer_admin.go:handleOfficerTypePut",
			"UnmanageType from internal/api/officer_admin.go:handleOfficerTypeUnmanage",
		}},
	} {
		sort.Strings(c.got)
		sort.Strings(c.want)
		if strings.Join(c.got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s changed:\ngot:\n%s\nwant:\n%s", c.what, strings.Join(c.got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}
