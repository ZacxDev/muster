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
func builtinRoles() map[string]roleMain {
	return map[string]roleMain{
		roleServer: server.Main,
		roleHost: func(args []string) int {
			// The host reports the binary's own release (`muster host
			// -version`, its hello and its usage ping), as muster-mirror
			// reported the one release-build.sh stamped into it.
			host.SetBuildRevision(buildVersion)
			return host.Main(args)
		},
		roleMigrate: migrate.Main,
	}
}
