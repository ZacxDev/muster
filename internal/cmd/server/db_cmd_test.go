package server

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestEachDBVerbRunsTheMigratorWithItsFlag pins `muster server db`'s verbs to
// muster-migrate's flags, literally: migrate → none, rls-off → --rls-off,
// rls-on → --rls-on (docs/schema.md's rollback runbook). A verb wired to the
// other flag would answer the same refusal without a database, so the
// end-to-end comparison in cmd/muster cannot see it; this can.
func TestEachDBVerbRunsTheMigratorWithItsFlag(t *testing.T) {
	var got [][]string
	prev := migrateRun
	migrateRun = func(args []string, _ func(string) string, _, _ io.Writer) int {
		got = append(got, slices.Clone(args))
		return 41
	}
	t.Cleanup(func() { migrateRun = prev })

	for _, c := range []struct {
		verb string
		want []string
	}{
		{"migrate", nil},
		{"rls-off", []string{"--rls-off"}},
		{"rls-on", []string{"--rls-on"}},
	} {
		got = nil
		var out, errb bytes.Buffer
		if rc := runDBCommand([]string{c.verb}, func(string) string { return "" }, &out, &errb); rc != 41 {
			t.Errorf("db %s: exit %d, want the migrator's 41 (stderr %q)", c.verb, rc, errb.String())
		}
		if len(got) != 1 || !slices.Equal(got[0], c.want) {
			t.Errorf("db %s ran the migrator with %q, want %q", c.verb, got, c.want)
		}
	}

	// Anything else is the usage, exit 2, and runs nothing.
	for _, args := range [][]string{nil, {"nonsense"}, {"rls-off", "extra"}, {"--rls-off"}} {
		got = nil
		var out, errb bytes.Buffer
		if rc := runDBCommand(args, func(string) string { return "" }, &out, &errb); rc != 2 || len(got) != 0 ||
			!strings.Contains(errb.String(), "db rls-off") {
			t.Errorf("db %q: exit %d, migrator calls %q, stderr %q; want the usage and exit 2", args, rc, got, errb.String())
		}
	}
	var out, errb bytes.Buffer
	if rc := runDBCommand([]string{"--help"}, func(string) string { return "" }, &out, &errb); rc != 0 || !strings.Contains(out.String(), "db rls-on") {
		t.Errorf("db --help: exit %d stdout %q", rc, out.String())
	}
}

// TestDBMigrateMigratesTheServersDatabase: `muster server db migrate` against
// a real database, through the real migrator, reaches the schema's current
// version (the read-only half: the RLS verbs change the package's shared
// database, and their SQL is internal/db's, tested there).
func TestDBMigrateMigratesTheServersDatabase(t *testing.T) {
	dsn := dbtest.DSN(t)
	ctx := context.Background()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	getenv := func(k string) string {
		if k == "DATABASE_URL" {
			return dsn
		}
		return ""
	}
	var out, errb bytes.Buffer
	if rc := runDBCommand([]string{"migrate"}, getenv, &out, &errb); rc != 0 {
		t.Fatalf("db migrate: exit %d stdout %q stderr %q", rc, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "muster: schema is at version") && !strings.Contains(out.String(), "muster: applied migration") {
		t.Fatalf("db migrate printed %q; want the migrator's report", out.String())
	}
	// Run again: nothing left to apply, which proves the first run finished.
	out.Reset()
	if rc := runDBCommand([]string{"migrate"}, getenv, &out, &errb); rc != 0 || !strings.Contains(out.String(), "nothing to apply") {
		t.Fatalf("db migrate, second run: exit %d stdout %q stderr %q", rc, out.String(), errb.String())
	}
}
