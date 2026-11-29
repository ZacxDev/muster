package db_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestMigration0195OfficerTypeManaged: at 0194 officer_types has no
// managed_source and an 'officer-reconcile' token is refused (the controls).
// At 0195 an existing type is untouched and not managed; the lock refuses a
// mark, a managed type's charter, charter_version, name, policy or key change and its delete
// — even to the login role — with MU403 / MU423 (DETAIL the source, HINT the
// key), and passes all of them inside a transaction that set
// muster.officer_type_unlock; identical content and the summary's columns are
// not refused; the three managed columns are set and cleared together; the
// scope is stored. Re-applying the file is harmless, and the header's
// ROLLBACK block runs as written.
func TestMigration0195OfficerTypeManaged(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0195_officer_type_managed", 194)
	if _, err := pool.Exec(ctx, `SELECT managed_source FROM officer_types`); err == nil || !strings.Contains(err.Error(), "managed_source") {
		t.Fatalf("control: before 0195 officer_types.managed_source exists: %v", err)
	}
	// The control's refusal must be the SCOPE check's, not another of the row's.
	_, err := pool.Exec(ctx, `INSERT INTO api_tokens (user_id, name, token_hash, scope) VALUES (1, 'r', sha256('a'::bytea), 'officer-reconcile')`)
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.ConstraintName != "api_tokens_scope_check" {
		t.Fatalf("control: 0194 on an officer-reconcile token: %v; want api_tokens_scope_check's refusal", err)
	}
	mustExec(ctx, t, pool, `INSERT INTO api_tokens (user_id, name, token_hash, scope) VALUES (1, 'f', sha256('c'::bytea), 'full')`)
	mustExec(ctx, t, pool, `INSERT INTO officer_types (owner_id, key, name, charter) VALUES (1, 'scout', 'Scout', 'Old words.')`)
	applyThroughFrom(ctx, t, pool, 195)

	var src *string
	if err := pool.QueryRow(ctx, `SELECT managed_source FROM officer_types WHERE key = 'scout'`).Scan(&src); err != nil || src != nil {
		t.Fatalf("an existing type after 0195: managed_source %v (%v), want NULL", src, err)
	}
	code := func(err error) (string, string, string) {
		var pg *pgconn.PgError
		if !errors.As(err, &pg) {
			return "", "", ""
		}
		return pg.Code, pg.Detail, pg.Hint
	}
	// No unlock: a mark is refused.
	_, err = pool.Exec(ctx, `UPDATE officer_types SET managed_source = 'repo:scout.md', managed_at = now(), managed_by = 1 WHERE key = 'scout'`)
	if c, _, h := code(err); c != "MU403" || h != "scout" {
		t.Fatalf("a mark with no unlock: %v; want MU403 hint scout", err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO officer_types (owner_id, key, managed_source, managed_at, managed_by) VALUES (1, 'born', 'repo:x', now(), 1)`)
	if c, _, _ := code(err); c != "MU403" {
		t.Fatalf("an insert marked managed with no unlock: %v; want MU403", err)
	}
	// With the unlock: the mark lands; a half-set mark and a blank source do not.
	unlocked(ctx, t, pool, `UPDATE officer_types SET managed_source = 'repo:scout.md', managed_at = now(), managed_by = 1 WHERE key = 'scout'`)
	for _, bad := range []string{
		`UPDATE officer_types SET managed_by = NULL WHERE key = 'scout'`,
		`UPDATE officer_types SET managed_source = '   ' WHERE key = 'scout'`,
		`UPDATE officer_types SET managed_source = repeat('x', 501) WHERE key = 'scout'`,
	} {
		if err := unlockedErr(ctx, pool, bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	// No unlock: every change of the locked columns, and the delete, is MU423.
	for _, q := range []string{
		`UPDATE officer_types SET charter = 'A hand edit.' WHERE key = 'scout'`,
		`UPDATE officer_types SET name = 'Renamed' WHERE key = 'scout'`,
		`UPDATE officer_types SET policy = '{"x":1}' WHERE key = 'scout'`,
		`UPDATE officer_types SET key = 'scout-two' WHERE key = 'scout'`,
		`UPDATE officer_types SET charter_version = charter_version + 1 WHERE key = 'scout'`,
		`INSERT INTO officer_types (owner_id, key, charter) VALUES (1, 'scout', 'An upsert.') ON CONFLICT (owner_id, key) DO UPDATE SET charter = EXCLUDED.charter`,
		`DELETE FROM officer_types WHERE key = 'scout'`,
	} {
		_, err := pool.Exec(ctx, q)
		if c, d, h := code(err); c != "MU423" || d != "repo:scout.md" || h != "scout" {
			t.Errorf("%s: %v (detail %q hint %q); want MU423, the source, the key", q, err, d, h)
		}
	}
	// Not refused: identical content, the summary's columns, updated_at.
	mustExec(ctx, t, pool, `UPDATE officer_types SET charter = 'Old words.', name = 'Scout', updated_at = now() WHERE key = 'scout'`)
	mustExec(ctx, t, pool, `UPDATE officer_types SET charter_summary = 'It scouts.', charter_summary_version = 1 WHERE key = 'scout'`)
	// With the unlock: a change and the unmark land.
	unlocked(ctx, t, pool, `UPDATE officer_types SET charter = 'From git.' WHERE key = 'scout'`)
	unlocked(ctx, t, pool, `UPDATE officer_types SET managed_source = NULL, managed_at = NULL, managed_by = NULL WHERE key = 'scout'`)
	mustExec(ctx, t, pool, `UPDATE officer_types SET charter = 'Unmanaged now.' WHERE key = 'scout'`)
	// The unlock is the transaction's only: the next statement is locked again.
	unlocked(ctx, t, pool, `UPDATE officer_types SET managed_source = 'repo:scout.md', managed_at = now(), managed_by = 1 WHERE key = 'scout'`)
	if _, err := pool.Exec(ctx, `UPDATE officer_types SET charter = 'after the unlock''s transaction' WHERE key = 'scout'`); err == nil {
		t.Fatal("a statement after the unlocking transaction was not locked")
	}
	mustExec(ctx, t, pool, `INSERT INTO api_tokens (user_id, name, token_hash, scope) VALUES (1, 'r', sha256('b'::bytea), 'officer-reconcile')`)

	if _, err := pool.Exec(ctx, readMigration(t, "0195_officer_type_managed.sql")); err != nil {
		t.Fatalf("re-applying 0195: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT managed_source FROM officer_types WHERE key = 'scout'`).Scan(&src); err != nil || src == nil || *src != "repo:scout.md" {
		t.Fatalf("re-applying 0195 moved the mark: %v %v", src, err)
	}
	// The rollback with officer-reconcile rows present, one of them REVOKED
	// (a CHECK reads every row): the header's recipe must remove them itself.
	mustExec(ctx, t, pool, `INSERT INTO api_tokens (user_id, name, token_hash, scope, revoked_at) VALUES (1, 'r-revoked', sha256('d'::bytea), 'officer-reconcile', now())`)
	mustExec(ctx, t, pool, `DELETE FROM api_tokens WHERE name = 'f'`)
	for _, q := range asksRollbackSQL(t, "0195_officer_type_managed.sql") {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("rollback %q: %v", q, err)
		}
	}
	if _, err := pool.Exec(ctx, `SELECT managed_source FROM officer_types`); err == nil {
		t.Fatal("after the rollback managed_source still exists")
	}
	if n := countRows(ctx, t, pool, "api_tokens WHERE scope = 'officer-reconcile'"); n != 0 {
		t.Fatalf("after the rollback %d officer-reconcile rows remain", n)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO api_tokens (user_id, name, token_hash, scope) VALUES (1, 'r2', sha256('e'::bytea), 'officer-reconcile')`); err == nil {
		t.Fatal("after the rollback the scope check still allows officer-reconcile")
	}
	mustExec(ctx, t, pool, `DELETE FROM officer_types WHERE key = 'scout'`)
	if _, err := pool.Exec(ctx, readMigration(t, "0195_officer_type_managed.sql")); err != nil {
		t.Fatalf("0195 after its rollback: %v", err)
	}
}

// unlockedErr runs q in a transaction that set 0195's unlock.
func unlockedErr(ctx context.Context, pool *pgxpool.Pool, q string) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('muster.officer_type_unlock', 'on', true)`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func unlocked(ctx context.Context, t *testing.T, pool *pgxpool.Pool, q string) {
	t.Helper()
	if err := unlockedErr(ctx, pool, q); err != nil {
		t.Fatalf("unlocked %s: %v", q, err)
	}
}
