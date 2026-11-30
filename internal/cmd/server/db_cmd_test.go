package server

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"
)

// TestEachDBVerbRunsTheMigratorWithItsFlag pins `muster server db`'s verbs to
// muster-migrate's flags, literally: rls-off → --rls-off, rls-on → --rls-on
// (docs/schema.md's rollback runbook). A verb wired to the other flag would
// answer the same refusal without a database, so the end-to-end comparison in
// cmd/muster cannot see it; this can. There is no `db migrate`: the server
// migrates at boot, and /muster-migrate is the on-demand path.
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

	// Anything else is the usage, exit 2, and runs nothing — `migrate`
	// included.
	for _, args := range [][]string{nil, {"migrate"}, {"nonsense"}, {"rls-off", "extra"}, {"--rls-off"}} {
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
