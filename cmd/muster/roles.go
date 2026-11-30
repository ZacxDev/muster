package main

import (
	"fmt"
	"io"
	"runtime"

	"github.com/spf13/cobra"
)

// The binary's two other roles (docs/design/three-components.md, "One binary,
// three roles"). The client is the command tree this package builds; these
// hand their whole argument list to code that has its own parser:
//
//	muster server …   the server (internal/cmd/server; it was muster-server)
//	muster host …     the host daemon (internal/cmd/host; it was muster-mirror)
//
// plus muster-migrate (internal/cmd/migrate), which `muster server db …`
// runs, and which the binary also runs when invoked under that name.
const (
	roleServer  = "server"
	roleHost    = "host"
	roleMigrate = "migrate"
)

// roleMain runs one role with argv[1:] and returns the process's exit code.
type roleMain func(args []string) int

// argv0Roles is argv[0] dispatch: a binary invoked under one of these names
// (a symlink, or a copy named so) runs that role with its arguments
// untouched, exactly as the binary of that name did. It is what keeps every
// unit file, hook setting, `docker exec` line and init container that names
// the old binaries working.
//
// 🔴 ONLY THESE THREE NAMES SWITCH ROLE. Every other name, including any
// private alias a host gives the client (progname.go), runs the client: the
// alias mechanism stays name-agnostic, and this table is the one place a name
// decides behaviour.
var argv0Roles = map[string]string{
	"muster-server":  roleServer,
	"muster-mirror":  roleHost,
	"muster-migrate": roleMigrate,
}

// roleAnnotation marks a command that hands its argv to a role, so the verb
// ledger (tree_test.go) can tell the roles from the API verbs structurally.
const roleAnnotation = "muster-role"

// runRole runs role from roles, or reports that this build does not carry it.
func runRole(roles map[string]roleMain, role, prog string, args []string, stderr io.Writer) int {
	if m, ok := roles[role]; ok {
		return m(args)
	}
	fmt.Fprintf(stderr, "%s: %s\n", prog, roleAbsent(role))
	return exitUsage
}

// roleAbsent is the refusal of a build without the role: the client-only
// build (-tags muster_client_only, the copy muster serves to dispatched agents
// at /agent/muster), and Windows, where the server and the host daemon do not
// build.
func roleAbsent(role string) string {
	what := map[string]string{
		roleServer:  "the server role (muster server)",
		roleHost:    "the host role (muster host)",
		roleMigrate: "the migrator (muster server db)",
	}[role]
	if runtime.GOOS == "windows" {
		return what + " is not available on Windows; this build is the client only"
	}
	return what + " is not in this build: it is the client-only build (-tags muster_client_only). " +
		"Download the muster binary from a release for the server and the host roles"
}

// newRoleCmd is `muster server` or `muster host`: a command that parses
// nothing. DisableFlagParsing hands every argument, flags and `-h` included,
// to the role, so `muster host -url … -interactive` parses exactly as
// `muster-mirror -url … -interactive` does and `muster server show-secret
// ui-password` exactly as `muster-server show-secret ui-password`.
func newRoleCmd(a *app, role, short string) *cobra.Command {
	_, present := a.roles[role]
	return &cobra.Command{
		Use:                role + " [arguments…]",
		Short:              short,
		Annotations:        map[string]string{roleAnnotation: role},
		DisableFlagParsing: true,
		Args:               cobra.ArbitraryArgs,
		// Not offered in a build that does not carry it; it still answers,
		// with roleAbsent, so a script gets a reason instead of "unknown
		// command".
		Hidden: !present,
		RunE: func(_ *cobra.Command, args []string) error {
			code := runRole(a.roles, role, a.progName, args, a.stderr)
			a.roleExit = &code
			return nil
		},
	}
}
