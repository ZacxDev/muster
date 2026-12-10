package db_test

import (
	"strings"
	"testing"
)

// TestMigration0229LetsAConnectorGrantExpire: at version 228 the status CHECK
// refuses 'expired' and expires_at does not exist (the controls); 0229 adds
// both columns with NO backfill — an approval from before it reads NULL, i.e.
// "does not expire" — admits 'expired' under ONE status CHECK (the inline one
// 0004 created, replaced, not a second one beside it), and bounds a requested
// time to live to 300 s .. 30 days.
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
	var ttl *int
	if err := pool.QueryRow(ctx, `SELECT expires_at::text, requested_ttl_seconds FROM connector_grants WHERE id = $1`, old).Scan(&exp, &ttl); err != nil || exp != nil || ttl != nil {
		t.Fatalf("an approval from before 0229 reads expires_at=%v requested_ttl_seconds=%v (%v); want both NULL — no backfill", exp, ttl, err)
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
	for _, c := range []struct {
		secs int
		ok   bool
	}{{299, false}, {300, true}, {2592000, true}, {2592001, false}} {
		id, err := grant("pending")
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.Exec(ctx, `UPDATE connector_grants SET requested_ttl_seconds = $2 WHERE id = $1`, id, c.secs)
		switch {
		case c.ok && err != nil:
			t.Errorf("a requested time to live of %d s was refused: %v", c.secs, err)
		case !c.ok && (err == nil || !strings.Contains(err.Error(), "connector_grants_requested_ttl_check")):
			t.Errorf("a requested time to live of %d s was not refused by the bounds CHECK: %v", c.secs, err)
		}
	}
}
