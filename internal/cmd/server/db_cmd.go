package server

import (
	"fmt"
	"io"

	"github.com/ZacxDev/muster/internal/cmd/migrate"
)

// dbCommandUsage is `muster server db`'s help.
const dbCommandUsage = `usage: muster-server db migrate    apply the schema's migrations and exit (the server also does this at every boot)
       muster-server db rls-off    disable row-level security and restore owner_id DEFAULT 1, so an image
                                   older than migration 0007 can run against this schema (docs/schema.md)
       muster-server db rls-on     re-apply migration 0007 (undo rls-off)
Each runs against DATABASE_URL (or DATABASE_URL_FILE). They are muster-migrate's
three jobs, which the image's /muster-migrate also runs (with --rls-off, --rls-on).
`

// dbVerbs maps each `db` verb to muster-migrate's arguments for it.
var dbVerbs = map[string][]string{
	"migrate": nil,
	"rls-off": {"--rls-off"},
	"rls-on":  {"--rls-on"},
}

// migrateRun is internal/cmd/migrate's entry point; a test swaps it for a
// recorder to pin which flags each verb hands it.
var migrateRun = migrate.Run

// runDBCommand is `muster server db …`: muster-migrate's three jobs, run by
// internal/cmd/migrate, one copy for every way to reach them.
func runDBCommand(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 1 {
		switch args[0] {
		case "-h", "-help", "--help", "help":
			fmt.Fprint(stdout, dbCommandUsage)
			return 0
		}
		if flags, ok := dbVerbs[args[0]]; ok {
			return migrateRun(flags, getenv, stdout, stderr)
		}
	}
	fmt.Fprint(stderr, dbCommandUsage)
	return 2
}
