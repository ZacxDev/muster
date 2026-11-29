package builtin_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// THE LOCK'S LEDGERS (managed.go). The lock itself is the database's (0195),
// so a writer added later is refused without anyone remembering it; these
// pin the RELATIONSHIPS around it, each failing when its set grows OR
// shrinks:
//
//   - every Go statement that writes officer_types, by file and function —
//     a new one is a decision to read against the lock (does it change a
//     managed type? then it is refused, and its caller must say so);
//   - the one place the lock is opened (unlockTx and its setting), and its
//     two callers;
//   - every caller of those two in the module: the reconciler's routes and
//     the owner's page.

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

// typeWrite matches a statement that writes officer_types.
var typeWrite = regexp.MustCompile(`(?i)\b(INSERT\s+INTO|UPDATE|DELETE\s+FROM)\s+(public\.)?officer_types\b`)

// TestTheTypeWriteMatcherCanMatch is the matcher's own controls: a write in
// each shape it must see matches, and text that only NAMES the table (a
// constraint, a read, a comment's "officer_types_x") does not.
func TestTheTypeWriteMatcherCanMatch(t *testing.T) {
	for _, s := range []string{"INSERT INTO officer_types (owner_id)", "update  public.officer_types set", "DELETE FROM officer_types t WHERE", "UPDATE officer_types\n\tSET"} {
		if !typeWrite.MatchString(s) {
			t.Errorf("the matcher misses %q", s)
		}
	}
	for _, s := range []string{"SELECT key FROM officer_types", "officer_types_one_key", "UPDATE officer_types_x SET", "JOIN officer_types t"} {
		if typeWrite.MatchString(s) {
			t.Errorf("the matcher matches %q", s)
		}
	}
}

// TestEveryWriterOfOfficerTypesIsInTheLedger: the module's non-test Go
// statements that write officer_types are EXACTLY these sites. A new one
// fails here: read it against the lock (0195 refuses its change of a managed
// type — say so to its caller, as classify does), then add it.
func TestEveryWriterOfOfficerTypesIsInTheLedger(t *testing.T) {
	want := []string{
		"internal/officers/builtin/admin.go:DeleteType",                          // DELETE /api/officers/types/{key}: refused while managed
		"internal/officers/builtin/charter.go:SetCharter",                        // the page's Save: refused while managed
		"internal/officers/builtin/charter_summary.go:ClaimCharterSummary",       // summary columns only: not locked
		"internal/officers/builtin/charter_summary.go:RecordCharterSummary",      // summary columns only: not locked
		"internal/officers/builtin/charter_summary.go:RecordCharterSummaryError", // summary columns only: not locked
		"internal/officers/builtin/declared.go:CreateDeclared",                   // INSERT of a NEW key only (a taken key is passed over)
		"internal/officers/builtin/declared.go:DeleteDeclared",                   // skips a managed type
		"internal/officers/builtin/declared.go:putTypeTx",                        // a declared officer's edit: refused while managed
		"internal/officers/builtin/managed.go:ReconcileType",                     // the reconciler, inside unlockTx
		"internal/officers/builtin/managed.go:UnmanageType",                      // the unmark, inside unlockTx
		"internal/officers/builtin/store.go:const putTypeSQL",                    // PutType and ReconcileType's write
	}
	var got []string
	seen := map[string]bool{}
	files := walkModule(t, func(rel string, decl ast.Decl) {
		ast.Inspect(decl, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				s = lit.Value
			}
			if typeWrite.MatchString(s) {
				if site := siteOf(rel, decl); !seen[site] {
					seen[site] = true
					got = append(got, site)
				}
			}
			return true
		})
	})
	sort.Strings(got)
	sort.Strings(want)
	if files < 100 {
		t.Fatalf("the walk read %d Go files; the module has hundreds: the walk is broken", files)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the writers of officer_types changed (read each new one against the lock, then update this ledger):\ngot:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestTheLockIsOpenedInOnePlace: the lock's setting is spelled in Go only in
// managed.go's unlockSetting; unlockTx is called only by ReconcileType and
// UnmanageType; and THOSE are called only by the reconciler's two routes and
// the owner's page (internal/api) — so no other path can write a managed type
// or change whether one is.
func TestTheLockIsOpenedInOnePlace(t *testing.T) {
	var setting, unlockers, callers []string
	walkModule(t, func(rel string, decl ast.Decl) {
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
	for _, c := range []struct {
		what      string
		got, want []string
	}{
		{"the unlock setting's spellings", setting, []string{"internal/officers/builtin/managed.go:const unlockSetting"}},
		{"unlockTx's callers", unlockers, []string{"internal/officers/builtin/managed.go:ReconcileType", "internal/officers/builtin/managed.go:UnmanageType"}},
		{"the unlocking methods' callers", callers, []string{
			"ReconcileType from internal/api/officer_admin.go:handleOfficerTypePut",
			"UnmanageType from internal/api/officer_admin.go:handleOfficerTypeUnmanage",
			"UnmanageType from internal/api/officer_page_charter.go:handleOfficerCharterUnmanage",
		}},
	} {
		sort.Strings(c.got)
		sort.Strings(c.want)
		if strings.Join(c.got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s changed:\ngot:\n%s\nwant:\n%s", c.what, strings.Join(c.got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}
