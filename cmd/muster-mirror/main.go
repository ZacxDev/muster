// Command muster-mirror is the host daemon under its old name: a thin shim
// over the host role (internal/cmd/host), which `muster host` runs too. Every
// flag, subcommand and environment variable is the role's, unchanged.
//
// It stays so existing builds keep working: `go build ./cmd/muster-mirror`,
// the release's muster-mirror archives, the flake's muster-mirror attribute
// and the browser suite's e2emirror build. A muster binary invoked as
// muster-mirror (a symlink) runs the same role (docs/design/three-components.md,
// "argv[0] dispatch").
package main

import (
	"os"

	"github.com/ZacxDev/muster/internal/cmd/host"
)

// buildRevision is stamped by the build (-X main.buildRevision=…), as it was
// before the role moved: release-build.sh and the flake set it here.
var buildRevision = "dev"

func main() {
	host.SetBuildRevision(buildRevision)
	os.Exit(host.Main(os.Args[1:]))
}
