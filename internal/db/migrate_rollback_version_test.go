package db_test

import (
	"regexp"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/db"
)

// rollbackVersionRE finds a header's rollback statement that removes a
// schema_migrations row: `DELETE FROM [public.]schema_migrations WHERE version = N`.
var rollbackVersionRE = regexp.MustCompile(`(?i)DELETE\s+FROM\s+(?:public\.)?schema_migrations\s+WHERE\s+version\s*=\s*(\d+)`)

// TestMigrationRollbackDeletesItsOwnVersion: every rollback recipe in a
// migration's header that deletes a schema_migrations row deletes that
// migration's OWN row, the number in its filename.
//
// 🔴 WHY. A migration renumbered at merge (main took its number first) keeps
// the rollback line it was written with. Following that recipe drops the
// schema still in place and deletes the PREVIOUS migration's row, so the
// runner re-applies that previous migration on the next boot and skips the one
// rolled back. Migrations whose header has no such line are not checked.
func TestMigrationRollbackDeletesItsOwnVersion(t *testing.T) {
	ms, err := db.EmbeddedMigrationsForTest()
	if err != nil {
		t.Fatalf("the embedded migrations do not load: %v", err)
	}
	checked := 0
	for _, m := range ms {
		for _, sub := range rollbackVersionRE.FindAllStringSubmatch(m.SQL, -1) {
			n, err := strconv.Atoi(sub[1])
			if err != nil {
				t.Fatalf("migration %q: rollback version %q is not a number: %v", m.Name, sub[1], err)
			}
			checked++
			if n != m.Version {
				t.Errorf("migration %q (version %d): its rollback runs %q, which deletes version %d's row; want version = %d",
					m.Name, m.Version, sub[0], n, m.Version)
			}
		}
	}
	// Instrument check: the pattern must match the recipes the tree has
	// (more than 100 of them when this test was written); a pattern that
	// matched none would pass every migration.
	if checked < 100 {
		t.Fatalf("instrument check: only %d rollback statements matched, want more than 100: the pattern no longer matches the headers", checked)
	}
}
