package main

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// roleRecorder stands in for the server, host and migrate roles: it records
// the arguments each was handed and answers an exit code no client path uses,
// so a test can tell "the role ran and its code came back" from anything the
// client's own table (exit.go) could produce.
type roleRecorder struct {
	calls []roleCall
}

type roleCall struct {
	role string
	args []string
}

const recordedRoleExit = 37

func (r *roleRecorder) roles() map[string]roleMain {
	m := map[string]roleMain{}
	for _, role := range []string{roleServer, roleHost, roleMigrate} {
		m[role] = func(args []string) int {
			r.calls = append(r.calls, roleCall{role: role, args: slices.Clone(args)})
			return recordedRoleExit
		}
	}
	return m
}

func runRoles(t *testing.T, roles map[string]roleMain, argv0 string, args ...string) result {
	t.Helper()
	var out, errOut strings.Builder
	code := runWithRoles(context.Background(), roles, argv0, args, strings.NewReader(""), &out, &errOut,
		func(string) string { return "" }, t.TempDir())
	return result{code: code, stdout: out.String(), stderr: errOut.String()}
}

// TestARoleCommandHandsItsArgumentsUntouched: `muster server …` and `muster
// host …` hand the role every argument after their own name, byte for byte —
// flags in both dash styles, `-h`, `--help`, `--version`, `--` and a flag that
// is also one of the client's own persistent flags — and the process exits
// with the role's code. Anything cobra parsed on the way would change the
// list (or answer `--help` itself with exit 0).
func TestARoleCommandHandsItsArgumentsUntouched(t *testing.T) {
	cases := []struct {
		role string
		args []string
	}{
		{roleServer, nil},
		{roleServer, []string{"show-secret", "ui-password"}},
		{roleServer, []string{"--help"}},
		{roleServer, []string{"-h"}},
		{roleServer, []string{"mirror", "token", "create", "box", "--team", "3"}},
		{roleServer, []string{"db", "rls-off"}},
		{roleHost, nil},
		{roleHost, []string{"-url", "https://muster.example.com", "-interactive", "-token-file", "/tmp/t"}},
		{roleHost, []string{"--url=https://muster.example.com", "--interactive=false", "--version"}},
		{roleHost, []string{"-version"}},
		{roleHost, []string{"ask"}},
		{roleHost, []string{"opencode", "--", "--model", "x"}},
		{roleHost, []string{"--api-url", "x", "--token", "y", "--timeout", "1s"}},
	}
	for _, c := range cases {
		rec := &roleRecorder{}
		cmdline := append([]string{c.role}, c.args...)
		got := runRoles(t, rec.roles(), defaultProgName, cmdline...)
		if got.code != recordedRoleExit {
			t.Errorf("muster %v: exit %d, want the role's %d (stderr %q)", cmdline, got.code, recordedRoleExit, got.stderr)
		}
		if len(rec.calls) != 1 || rec.calls[0].role != c.role {
			t.Fatalf("muster %v: roles called %+v, want exactly %s once", cmdline, rec.calls, c.role)
		}
		want := c.args
		if want == nil {
			want = []string{}
		}
		if gotArgs := rec.calls[0].args; !slices.Equal(gotArgs, want) && !(len(gotArgs) == 0 && len(want) == 0) {
			t.Errorf("muster %v: the %s role got %q, want %q", cmdline, c.role, gotArgs, want)
		}
		if got.stdout != "" || got.stderr != "" {
			t.Errorf("muster %v: the client wrote around the role: stdout %q stderr %q", cmdline, got.stdout, got.stderr)
		}
	}
}

// TestArgv0SelectsTheRole: invoked as muster-server, muster-mirror or
// muster-migrate (a symlink: any directory, `.exe` or not), the binary runs
// that role with its arguments untouched; under any other name, including a
// near miss, it is the client.
func TestArgv0SelectsTheRole(t *testing.T) {
	roleCases := []struct {
		argv0, role string
		args        []string
	}{
		{"/usr/local/bin/muster-server", roleServer, []string{"show-secret", "hook-token"}},
		{"muster-server", roleServer, nil},
		{"/opt/muster/bin/muster-mirror", roleHost, []string{"ask"}},
		{"muster-mirror.exe", roleHost, []string{"-url", "https://muster.example.com", "-version"}},
		{"/muster-migrate", roleMigrate, []string{"--rls-off"}},
		{"muster-migrate", roleMigrate, nil},
	}
	for _, c := range roleCases {
		rec := &roleRecorder{}
		got := runRoles(t, rec.roles(), c.argv0, c.args...)
		if got.code != recordedRoleExit || len(rec.calls) != 1 || rec.calls[0].role != c.role {
			t.Fatalf("argv0 %q: exit %d, roles called %+v; want the %s role once (stderr %q)", c.argv0, got.code, rec.calls, c.role, got.stderr)
		}
		if !slices.Equal(rec.calls[0].args, c.args) && !(len(rec.calls[0].args) == 0 && len(c.args) == 0) {
			t.Errorf("argv0 %q: the %s role got %q, want %q", c.argv0, c.role, rec.calls[0].args, c.args)
		}
	}
	// The client: its own name, a private alias, and names that only look
	// like a role's. Each must answer --version itself and call no role.
	for _, argv0 := range []string{"muster", "/usr/bin/muster", "legacy-alias-probe", "muster-server-old", "muster-mirrors", "xmuster-migrate", "muster-host", "server"} {
		rec := &roleRecorder{}
		got := runRoles(t, rec.roles(), argv0, "--version")
		if len(rec.calls) != 0 || got.code != exitOK || !strings.Contains(got.stdout, "version") {
			t.Errorf("argv0 %q: exit %d, roles called %+v, stdout %q; want the client's --version", argv0, got.code, rec.calls, got.stdout)
		}
	}
}

// TestARoleThisBuildDoesNotCarryIsRefused: with no roles (the client-only
// build, Windows), `muster server`, `muster host` and the argv[0] names
// refuse with a reason and exitUsage, instead of cobra's "unknown command".
func TestARoleThisBuildDoesNotCarryIsRefused(t *testing.T) {
	want := "not in this build"
	if runtime.GOOS == "windows" {
		want = "not available on Windows"
	}
	for _, c := range []struct {
		argv0 string
		args  []string
		names string
	}{
		{defaultProgName, []string{"server", "healthcheck"}, "the server role"},
		{defaultProgName, []string{"host", "-version"}, "the host role"},
		{"muster-server", []string{"healthcheck"}, "the server role"},
		{"muster-mirror", []string{"ask"}, "the host role"},
		{"muster-migrate", nil, "the migrator"},
	} {
		got := runRoles(t, nil, c.argv0, c.args...)
		if got.code != exitUsage || !strings.Contains(got.stderr, want) || !strings.Contains(got.stderr, c.names) {
			t.Errorf("%s %v with no roles: exit %d stderr %q; want %d and a refusal naming %s (%q)",
				c.argv0, c.args, got.code, got.stderr, exitUsage, c.names, want)
		}
	}
}

// TestTheRolesAreExactlyServerAndHost is the roles' ledger (the verb ledger,
// tree_test.go, leaves them out): the tree has exactly two role commands,
// `server` and `host`, at the top, each hands its flags on unparsed, and each
// is listed only in a build that carries it.
func TestTheRolesAreExactlyServerAndHost(t *testing.T) {
	for _, carried := range []bool{true, false} {
		a := inspectApp()
		if carried {
			a.roles = (&roleRecorder{}).roles()
		}
		root := newRootCmd(a)
		found := map[string]*cobra.Command{}
		var walk func(c *cobra.Command, depth int)
		walk = func(c *cobra.Command, depth int) {
			if r := c.Annotations[roleAnnotation]; r != "" {
				if depth != 1 {
					t.Errorf("role command %q is at depth %d, want 1 (a top-level command)", c.CommandPath(), depth)
				}
				found[r] = c
			}
			for _, sub := range c.Commands() {
				walk(sub, depth+1)
			}
		}
		walk(root, 0)
		var names []string
		for r, c := range found {
			names = append(names, r)
			if c.Name() != r {
				t.Errorf("role %s is registered as %q", r, c.Name())
			}
			if !c.DisableFlagParsing {
				t.Errorf("`%s` parses flags: the role's own parser would never see them", r)
			}
			if c.Hidden == carried {
				t.Errorf("`%s` hidden=%v in a build that carries it=%v; want it listed exactly when carried", r, c.Hidden, carried)
			}
		}
		slices.Sort(names)
		if !slices.Equal(names, []string{roleHost, roleServer}) {
			t.Fatalf("the role commands are %v, want exactly [host server] (docs/design/three-components.md)", names)
		}
	}
	// And argv[0] dispatch names exactly the three programs the binary
	// replaces.
	var names []string
	for n, r := range argv0Roles {
		names = append(names, n+"="+r)
	}
	slices.Sort(names)
	if want := []string{"muster-migrate=migrate", "muster-mirror=host", "muster-server=server"}; !slices.Equal(names, want) {
		t.Fatalf("argv[0] dispatch is %v, want %v", names, want)
	}
}
