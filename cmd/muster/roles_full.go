//go:build !muster_client_only && !windows

package main

import (
	"github.com/ZacxDev/muster/internal/cmd/host"
	"github.com/ZacxDev/muster/internal/cmd/migrate"
	"github.com/ZacxDev/muster/internal/cmd/server"
)

// builtinRoles is every role this build carries: all three.
//
// The client-only build (-tags muster_client_only) leaves this file out, and
// with it the server's and the host's code: it is the copy at
// /agent-cli/muster that every dispatched agent downloads, about 8 MB rather
// than about 100 (docs/design/three-components.md, "Binary size"). Windows
// leaves it out too, because the server and the host daemon do not build
// there (the host's attachment reader opens files with O_NOFOLLOW).
//
// The server role's version is internal/api.BuildVersion, stamped with its
// own -X by every build that ships a server (the Dockerfile, and
// release-build.sh for the muster archives): internal/api forbids assigning
// it at run time (TestNothingAssignsBuildVersion).
func builtinRoles() map[string]roleMain {
	return map[string]roleMain{
		roleServer:  server.Main,
		roleHost:    runHostRole,
		roleMigrate: migrate.Main,
	}
}

// runHostRole is `muster host`, and muster invoked as muster-mirror.
func runHostRole(args []string) int {
	prepareHostRole()
	return host.Main(args)
}

// prepareHostRole tells the host role what binary it is running in:
//
//   - its version (`-version`, its hello, its usage ping): hostRoleVersion;
//   - that a spawned opencode window must run this binary as `<muster> host
//     opencode …`, because this binary's own `opencode` is not the launcher
//     (mirrorhost.AgentSpawnConfig.LauncherArgs).
func prepareHostRole() {
	host.SetBuildRevision(hostRoleVersion())
	host.SetLauncherArgs(roleHost)
}

// hostRoleVersion is the version the host role reports: the release this
// binary was stamped with (release-build.sh stamps main.buildVersion), else the
// revision (the flake stamps only main.buildRevision, the same value its
// muster-mirror reports), else buildVersion's own default. muster-mirror
// reported exactly what its build stamped, so each build's host role reports
// what that build's muster-mirror did.
func hostRoleVersion() string {
	if buildVersion == "dev" && buildRevision != "" {
		return buildRevision
	}
	return buildVersion
}
