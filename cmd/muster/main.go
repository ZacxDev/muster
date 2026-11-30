// Command muster is a machine client for muster's JSON API.
//
// It ships with muster so that a deployment of this service is usable from a
// script without any other project's tooling — which is the whole reason it is
// a second binary rather than a shared library.
//
// ⚠ IT ALSO ANSWERS TO ANY OTHER NAME IT IS SYMLINKED UNDER. See progname.go
// for what that is for and why it is name-agnostic.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

func main() {
	os.Exit(run(context.Background(), os.Args[0], os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv, os.Getenv("HOME")))
}

// run is main() with every external dependency injected — including argv[0] —
// so the whole binary is testable end to end.
func run(ctx context.Context, argv0 string, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, homeDir string) int {
	return runWithRoles(ctx, builtinRoles(), argv0, args, stdin, stdout, stderr, getenv, homeDir)
}

// runWithRoles is run with the roles (roles.go) given, so a test can put a
// recorder where the server or the host would run.
func runWithRoles(ctx context.Context, roles map[string]roleMain, argv0 string, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, homeDir string) int {
	name := progName(argv0)
	// argv[0] dispatch (roles.go): invoked as muster-server, muster-mirror or
	// muster-migrate, the binary is that program, arguments untouched.
	if role, ok := argv0Roles[name]; ok {
		return runRole(roles, role, name, args, stderr)
	}
	a := &app{
		roles:     roles,
		stdout:    stdout,
		stderr:    stderr,
		getenv:    getenv,
		homeDir:   homeDir,
		progName:  name,
		newHTTP:   func(timeout time.Duration) *http.Client { return &http.Client{Timeout: timeout} },
		doctorSys: newDoctorSystem(),
	}
	root := newRootCmd(a)
	root.SetArgs(args)
	root.SetIn(stdin)

	err := root.ExecuteContext(ctx)
	// `muster server …` / `muster host …` ran a role: its exit code is the
	// role's own, not this client's table (exit.go).
	if a.roleExit != nil {
		return *a.roleExit
	}
	if err != nil {
		// 🔴 Errors go to stderr, never stdout: a caller piping stdout into jq
		// must see either JSON or nothing.
		//
		// The prefix is the name this process was INVOKED as, not a literal. A
		// caller that aliased the binary is reading its own command's name back.
		fmt.Fprintln(stderr, name+": "+err.Error())
	}
	return exitCodeFor(err)
}
