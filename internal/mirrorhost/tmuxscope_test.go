package mirrorhost

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestTheScopeIsUsedOnlyUnderSystemdWithAWorkingUserManager: no
// INVOCATION_ID (not a systemd unit), no systemd-run, or a probe that fails
// (no user bus) each run tmux directly; all three present give systemd-run's
// words, ending in `--`.
func TestTheScopeIsUsedOnlyUnderSystemdWithAWorkingUserManager(t *testing.T) {
	env := func(inv string) func(string) string {
		return func(k string) string {
			if k == "INVOCATION_ID" {
				return inv
			}
			return ""
		}
	}
	found := func(string) (string, error) { return "/usr/bin/systemd-run", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	ok := func(string) error { return nil }
	fails := func(string) error { return errors.New("Failed to connect to bus") }
	for _, c := range []struct {
		name  string
		got   []string
		scope bool
	}{
		{"not a systemd unit", detectScope(env(""), found, ok), false},
		{"no systemd-run", detectScope(env("abc123"), missing, ok), false},
		{"no user manager", detectScope(env("abc123"), found, fails), false},
		{"all present (positive control)", detectScope(env("abc123"), found, ok), true},
	} {
		if (c.got != nil) != c.scope {
			t.Errorf("%s: %v, want scope %v", c.name, c.got, c.scope)
		}
	}
	want := []string{"/usr/bin/systemd-run", "--user", "--scope", "--quiet", "--collect", "--"}
	if got := detectScope(env("abc123"), found, ok); !slices.Equal(got, want) {
		t.Errorf("scope words %v, want %v", got, want)
	}
}

// TestAServerStartRunsInTheScopeAndANewWindowDoesNot: with a scope set, a
// command that may start a server (runServerEnv) runs as <scope> <absolute
// tmux> <server flags> <args>; one on a running server (runEnv) runs tmux
// directly. Measured through a fake scope that records its argv and runs the
// rest, and a fake tmux.
func TestAServerStartRunsInTheScopeAndANewWindowDoesNot(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, "scope.argv")
	scope := filepath.Join(dir, "scope")
	tmux := filepath.Join(dir, "tmux")
	if err := os.WriteFile(scope, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+rec+"\nwhile [ \"$1\" != -- ]; do shift; done\nshift\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmux, []byte("#!/bin/sh\necho '@7 %9'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := scopeArgv
	scopeArgv = func() []string { return []string{scope, "--user", "--scope", "--"} }
	defer func() { scopeArgv = old }()
	tx := Tmux{Bin: tmux, Socket: "vup-scope-test"}
	out, err := tx.runServerEnv(context.Background(), tmuxEnv(), "new-session", "-d", "-s", "agents")
	if err != nil || strings.TrimSpace(out) != "@7 %9" {
		t.Fatalf("runServerEnv: %q, %v", out, err)
	}
	b, err := os.ReadFile(rec)
	if err != nil {
		t.Fatalf("the scope did not run: %v", err)
	}
	got := strings.Split(strings.TrimSpace(string(b)), "\n")
	want := []string{"--user", "--scope", "--", tmux, "-L", "vup-scope-test", "new-session", "-d", "-s", "agents"}
	if !slices.Equal(got, want) {
		t.Fatalf("the scope ran %v, want %v", got, want)
	}
	if err := os.Remove(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.runEnv(context.Background(), tmuxEnv(), "new-window", "-d"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rec); !os.IsNotExist(err) {
		t.Fatal("a new-window on a running server went through the scope")
	}
	// No scope: tmux directly.
	scopeArgv = func() []string { return nil }
	if _, err := tx.runServerEnv(context.Background(), tmuxEnv(), "new-session", "-d"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rec); !os.IsNotExist(err) {
		t.Fatal("with no scope, a server start went through it anyway")
	}
}

// TestEveryServerStartGoesThroughTheScope: in the non-test code, a tmux
// `new-session` — the one command that STARTS a server — is sent only through
// runServerEnv, from the spawn's window and a resume's; the viewer's
// new-session (perwindow.go attachViewSession) is the one exception, for it
// runs only beside sessions of a server already running. A new call site is
// red here until it says which it is.
func TestEveryServerStartGoesThroughTheScope(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var plain, scoped []string
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || (sel.Sel.Name != "run" && sel.Sel.Name != "runEnv" && sel.Sel.Name != "runServerEnv") {
					return true
				}
				names := false
				ast.Inspect(call, func(m ast.Node) bool {
					if lit, ok := m.(*ast.BasicLit); ok && lit.Value == `"new-session"` {
						names = true
					}
					return true
				})
				if names {
					site := f + ":" + fd.Name.Name
					if sel.Sel.Name == "runServerEnv" {
						scoped = append(scoped, site)
					} else {
						plain = append(plain, site)
					}
				}
				return true
			})
		}
	}
	slices.Sort(plain)
	slices.Sort(scoped)
	if want := []string{"agentspawn.go:newAgentWindow", "resume.go:NewResumeWindow"}; !slices.Equal(scoped, want) {
		t.Errorf("new-session through the scope at %v, want %v", scoped, want)
	}
	if len(plain) != 1 || !strings.HasPrefix(plain[0], "perwindow.go:") {
		t.Errorf("new-session NOT through the scope at %v, want only the viewer's (perwindow.go)", plain)
	}
}
