package db_test

import (
	"strings"
	"testing"
	"time"
)

// TestMigration0253OfficerLapseEpoch: a database at 0252 has no
// officer_lapse_epoch (the control); at 0253 it has exactly ONE row whose
// started_at is the moment the migration ran (between the instants read
// before and after it), under forced row-level security whose only policy is
// scope_all. A second row is refused (the singleton key). Applying the file
// body again keeps the first started_at. Then the header's ROLLBACK block runs
// as written and leaves no table, and the file applies again after it.
func TestMigration0253OfficerLapseEpoch(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0253_lapse_epoch", 252)
	if _, err := pool.Exec(ctx, `SELECT 1 FROM officer_lapse_epoch`); err == nil || !strings.Contains(err.Error(), "officer_lapse_epoch") {
		t.Fatalf("control: before 0253 officer_lapse_epoch exists: %v", err)
	}
	var before, after, started time.Time
	if err := pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	applyThroughFrom(ctx, t, pool, 253)
	if err := pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if n := countRows(ctx, t, pool, "officer_lapse_epoch"); n != 1 {
		t.Fatalf("0253 wrote %d row(s); want exactly one", n)
	}
	if err := pool.QueryRow(ctx, `SELECT started_at FROM officer_lapse_epoch`).Scan(&started); err != nil {
		t.Fatal(err)
	}
	if started.Before(before) || started.After(after) {
		t.Fatalf("started_at = %v, want the moment the migration ran (between %v and %v)", started, before, after)
	}

	var rls, forced bool
	if err := pool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = 'officer_lapse_epoch'`).Scan(&rls, &forced); err != nil || !rls || !forced {
		t.Fatalf("row-level security enabled=%v forced=%v err=%v; want both", rls, forced, err)
	}
	rows, err := pool.Query(ctx, `SELECT policyname || ' ' || cmd || ' ' || permissive || ' USING=' || coalesce(qual, '') || ' CHECK=' || coalesce(with_check, '')
		FROM pg_policies WHERE schemaname = 'public' AND tablename = 'officer_lapse_epoch'`)
	if err != nil {
		t.Fatal(err)
	}
	var policies []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		policies = append(policies, p)
	}
	rows.Close()
	const want = "scope_all ALL PERMISSIVE USING=(current_setting('muster.scope'::text, true) = 'all'::text) CHECK=(current_setting('muster.scope'::text, true) = 'all'::text)"
	if len(policies) != 1 || policies[0] != want {
		t.Fatalf("policies = %q\nwant exactly [%q]", policies, want)
	}
	for name, q := range map[string]string{
		"a second row":       `INSERT INTO officer_lapse_epoch (singleton) VALUES (false)`,
		"the same row again": `INSERT INTO officer_lapse_epoch (singleton) VALUES (true)`,
	} {
		if _, err := pool.Exec(ctx, q); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// the body again (an idempotent re-run) keeps the first moment
	mustExec(ctx, t, pool, `INSERT INTO officer_lapse_epoch (singleton, started_at) VALUES (true, now() + interval '1 day') ON CONFLICT (singleton) DO NOTHING`)
	var again time.Time
	if err := pool.QueryRow(ctx, `SELECT started_at FROM officer_lapse_epoch`).Scan(&again); err != nil || !again.Equal(started) {
		t.Fatalf("after a re-run started_at = %v (%v), want the first %v", again, err, started)
	}

	for _, q := range asksRollbackSQL(t, "0253_officer_lapse_epoch.sql") {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("rollback %q: %v", q, err)
		}
	}
	if _, err := pool.Exec(ctx, `SELECT 1 FROM officer_lapse_epoch`); err == nil {
		t.Error("after the rollback officer_lapse_epoch still exists")
	}
	applyThroughFrom(ctx, t, pool, 253)
	if n := countRows(ctx, t, pool, "officer_lapse_epoch"); n != 1 {
		t.Errorf("re-applied after the rollback: %d row(s), want one", n)
	}
}
