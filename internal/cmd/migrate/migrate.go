// Package migrate is muster-migrate: it applies muster's migrations to the
// database named by DATABASE_URL and exits. Three things run it: the
// cmd/muster-migrate shim, `muster server db migrate|rls-off|rls-on`, and the
// muster binary invoked as muster-migrate (the image's /muster-migrate
// symlink, which deployments run as their migrate init container).
//
// 🔴 IT IS A CI AND DEVELOPMENT FIXTURE, NOT A DEPLOY STEP. The server migrates
// itself at boot.
//
// It also carries the ROLLBACK for migration 0007 (row-level security), and the
// image keeps /muster-migrate for exactly that:
//
//	/muster-migrate --rls-off   disable RLS + owner_id DEFAULT 1, so an image
//	                            built before accounts PR 3a can run against
//	                            this schema (internal/db/rollback/rls_off.sql)
//	/muster-migrate --rls-on    re-apply 0007 (undo --rls-off)
//
// (`muster server db rls-off` and `rls-on` are the same two.)
//
// Either flag does ONLY that — no migrations are applied in the same run — and
// then reads the state back and prints it per owned table, failing if any is
// wrong. 🔴 Run them from THIS binary (or newer), BEFORE reverting the image: an
// older /muster-migrate ignores the flag, says "nothing to apply" and exits 0. This exists so the TEMPLATE database that internal/dbtest
// copies can be migrated ONCE, before the test binaries start — otherwise the
// first Postgres-backed package to run pays the whole bootstrap under an
// advisory lock while every other package queues behind it.
package migrate

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/db"
)

const budget = 5 * time.Minute

// Main is muster-migrate's main(), with argv[1:] passed in. It returns the
// process's exit code.
func Main(args []string) int {
	return Run(args, os.Getenv, os.Stdout, os.Stderr)
}

// Run is Main with its environment and streams given: the server role's
// `db` subcommand passes the getenv that has resolved DATABASE_URL_FILE.
func Run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if err := run(args, getenv, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "muster-migrate: %v\n", err)
		return 1
	}
	return 0
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("muster-migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rlsOff := fs.Bool("rls-off", false, "disable row-level security and restore owner_id DEFAULT 1 (rollback below accounts PR 3a), then exit")
	rlsOn := fs.Bool("rls-on", false, "re-apply migration 0007 (undo --rls-off), then exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *rlsOff && *rlsOn {
		return fmt.Errorf("--rls-off and --rls-on are mutually exclusive")
	}
	dsn := getenv("DATABASE_URL")
	if dsn == "" {
		// 🔴 AN EMPTY DSN IS A REFUSAL, NOT A DEFAULT. Falling back to a local
		// server would let a CI step that forgot to set the variable migrate
		// something other than the database the tests will use, and report
		// success for it.
		return fmt.Errorf("DATABASE_URL is unset; refusing to guess a database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()

	switch {
	case *rlsOff:
		if err := db.RLSOff(ctx, pool); err != nil {
			return err
		}
		if err := verifyRLS(ctx, pool, false, stdout); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "muster-migrate: row-level security is OFF and owner_id defaults to 1 (verified above). "+
			"Re-enable with --rls-on once an image carrying migration 0007 is back.")
		return nil
	case *rlsOn:
		if err := db.RLSOn(ctx, pool); err != nil {
			return err
		}
		if err := verifyRLS(ctx, pool, true, stdout); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "muster-migrate: row-level security is ON (migration 0007 re-applied; verified above).")
		return nil
	}
	return db.Migrate(ctx, pool, log.New(stdout, "", 0))
}

// verifyRLS reads the state back and prints it — the same fact as
// `select relrowsecurity from pg_class where relname='notes'` — and FAILS if
// any owned table is not in the wanted state.
//
// 🔴 THE READ-BACK IS THE POINT. An image whose /muster-migrate predates these
// flags IGNORES --rls-off: it logs "schema is at version 7; nothing to apply"
// and exits 0, and RLS stays on (measured on 0.11.0). Run the flag from an
// image that HAS it (accounts PR 3a or newer) and trust this table, never the
// exit code of a binary that may not know the flag.
func verifyRLS(ctx context.Context, pool *pgxpool.Pool, wantOn bool, stdout io.Writer) error {
	states, err := db.RLSStatus(ctx, pool)
	if err != nil {
		return err
	}
	bad := 0
	for _, st := range states {
		ok := st.Enabled == wantOn && st.Forced == wantOn
		if wantOn {
			ok = ok && st.OwnerDefault != "1"
		} else {
			ok = ok && st.OwnerDefault == "1"
		}
		mark := "ok"
		if !ok {
			mark = "WRONG"
			bad++
		}
		fmt.Fprintf(stdout, "  %-18s relrowsecurity=%-5v relforcerowsecurity=%-5v owner_id default=%s  %s\n",
			st.Table, st.Enabled, st.Forced, st.OwnerDefault, mark)
	}
	if bad > 0 {
		return fmt.Errorf("%d owned table(s) are not in the requested state; see above", bad)
	}
	return nil
}
