package db_test

import (
	"strings"
	"testing"
)

// TestMigration0229LetsAConnectorGrantExpire: at version 228 the status CHECK
// refuses 'expired' and expires_at does not exist (the controls); 0229 adds
// the column with NO backfill — an approval from before it reads NULL, i.e.
// "does not expire" — and admits 'expired' under ONE status CHECK (the inline
// one 0004 created, replaced, not a second one beside it).
func TestMigration0229LetsAConnectorGrantExpire(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0229_grant_expiry", 228)
	agent := scanID(ctx, t, pool, `INSERT INTO agents (owner_id, name, namespace) VALUES (1, 'expiry-agent', 'ns-expiry') RETURNING id`)
	n := 0
	grant := func(status string) (int64, error) {
		n++ // one live grant per (agent, connector): a fresh connector name each time
		var id int64
		err := pool.QueryRow(ctx, `INSERT INTO connector_grants (owner_id, agent_id, connector_name, status) VALUES (1, $1, $2, $3) RETURNING id`,
			agent, "c"+strings.Repeat("x", n), status).Scan(&id)
		return id, err
	}
	old, err := grant("approved")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := grant("expired"); err == nil || !strings.Contains(err.Error(), "connector_grants_status_check") {
		t.Fatalf("control: at version 228 an 'expired' grant was not refused by the status CHECK: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE connector_grants SET expires_at = now() WHERE id = $1`, old); err == nil || !strings.Contains(err.Error(), "expires_at") {
		t.Fatalf("control: at version 228 the expires_at column already exists: %v", err)
	}

	applyThroughFrom(ctx, t, pool, 229)

	var exp *string
	if err := pool.QueryRow(ctx, `SELECT expires_at::text FROM connector_grants WHERE id = $1`, old).Scan(&exp); err != nil || exp != nil {
		t.Fatalf("an approval from before 0229 reads expires_at=%v (%v); want NULL — no backfill", exp, err)
	}
	if _, err := grant("expired"); err != nil {
		t.Fatalf("after 0229 an 'expired' grant was refused: %v", err)
	}
	if _, err := grant("bogus"); err == nil || !strings.Contains(err.Error(), "connector_grants_status_check") {
		t.Fatalf("after 0229 an unknown status was not refused by the status CHECK: %v", err)
	}
	var checks int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_constraint
		WHERE conrelid = 'public.connector_grants'::regclass AND contype = 'c'
		  AND pg_get_constraintdef(oid) LIKE '%status%' AND pg_get_constraintdef(oid) LIKE '%revoked%'`).Scan(&checks); err != nil || checks != 1 {
		t.Fatalf("connector_grants has %d status CHECKs (%v); want exactly 1 — 0229 must REPLACE 0004's, not add one beside it", checks, err)
	}
}

// rollback0229 is migration 0229's [rollback-sql] header block, as written.
func rollback0229(t *testing.T) string {
	t.Helper()
	src := readMigration(t, "0229_connector_grant_expiry.sql")
	_, rest, ok := strings.Cut(src, "-- [rollback-sql]\n")
	body, _, ok2 := strings.Cut(rest, "-- [/rollback-sql]")
	if !ok || !ok2 {
		t.Fatal("migration 0229's header has no [rollback-sql] block")
	}
	var out []string
	for _, l := range strings.Split(body, "\n") {
		if l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "--")); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// TestMigration0229RollbackRunsAsWritten runs the header's rollback verbatim:
// an expiring approval goes back to PENDING with no expiry and no decision
// (not 'revoked', which a standing grant would read as the owner's "no"); an
// expired row is deleted; an approval with no expiry, a denial and a
// revocation are untouched; and the restored CHECK refuses 'expired' again.
func TestMigration0229RollbackRunsAsWritten(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0229_grant_expiry_rb", 229)
	agent := scanID(ctx, t, pool, `INSERT INTO agents (owner_id, name, namespace) VALUES (1, 'rb-agent', 'ns-rb') RETURNING id`)
	row := func(connector, status, expires string) int64 {
		return scanID(ctx, t, pool, `INSERT INTO connector_grants (owner_id, agent_id, connector_name, status, decided_by, decided_at, expires_at)
			VALUES (1, $1, $2, $3, 'operator', now(), $4::timestamptz) RETURNING id`, agent, connector, status, nilIfEmpty(expires))
	}
	expiring := row("ca", "approved", "2001-01-01T00:00:00Z")
	expired := row("cb", "expired", "2001-01-01T00:00:00Z")
	plain := row("cc", "approved", "")
	denied := row("cd", "denied", "")
	revoked := row("ce", "revoked", "")

	mustExec(ctx, t, pool, rollback0229(t))

	read := func(id int64) (status, by string, decided, exp bool, found bool) {
		err := pool.QueryRow(ctx, `SELECT status, decided_by, decided_at IS NOT NULL, expires_at IS NOT NULL FROM connector_grants WHERE id = $1`, id).
			Scan(&status, &by, &decided, &exp)
		return status, by, decided, exp, err == nil
	}
	if st, by, dec, exp, ok := read(expiring); !ok || st != "pending" || by != "" || dec || exp {
		t.Errorf("the expiring approval after the rollback: status=%q by=%q decided=%v expires=%v (found %v); want pending, undecided, no expiry", st, by, dec, exp, ok)
	}
	if _, _, _, _, ok := read(expired); ok {
		t.Error("an expired row survived the rollback; want it deleted")
	}
	for id, want := range map[int64]string{plain: "approved", denied: "denied", revoked: "revoked"} {
		if st, by, _, _, ok := read(id); !ok || st != want || by != "operator" {
			t.Errorf("grant %d after the rollback: %q by %q (found %v); want %s, untouched", id, st, by, ok, want)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE connector_grants SET status = 'expired' WHERE id = $1`, plain); err == nil || !strings.Contains(err.Error(), "connector_grants_status_check") {
		t.Fatalf("after the rollback 'expired' was not refused by the restored CHECK: %v", err)
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
