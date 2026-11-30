// Command muster-migrate applies muster's migrations to the database named by
// DATABASE_URL and exits: a thin shim over internal/cmd/migrate, which
// `muster server db` and the image's /muster-migrate symlink run too. It
// stays as the CI and development fixture (`make test-db`,
// scripts/with-test-pg.sh, the CI template database and the flake's
// muster-migrate package). See internal/cmd/migrate for the flags.
package main

import (
	"os"

	"github.com/ZacxDev/muster/internal/cmd/migrate"
)

func main() {
	os.Exit(migrate.Main(os.Args[1:]))
}
