// Command muster-server is the server under its old name: a thin shim over the
// server role (internal/cmd/server), which `muster server` runs too. Every
// subcommand and environment variable is the role's, unchanged.
//
// It stays so existing builds keep working: `go build ./cmd/muster-server`,
// `make dev`, CI's chart boot check and the browser suite's tagged server
// build. The image runs the muster binary, whose /muster-server symlink
// reaches the same role (docs/design/three-components.md, "argv[0] dispatch").
package main

import (
	"os"

	"github.com/ZacxDev/muster/internal/cmd/server"
)

func main() {
	os.Exit(server.Main(os.Args[1:]))
}
