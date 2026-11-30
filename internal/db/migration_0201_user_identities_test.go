package db_test

import (
	"strings"
	"testing"
)

// TestMigration0201UserIdentities: before 0201 there is no user_identities (the
// control); at 0201 it exists, empty, under forced row-level security whose
// only policy is scope_all. (issuer, subject) is unique — one provider account
// links to one muster user — and so is (user_id, issuer); a link is deleted
// with its user. Then the header's ROLLBACK block runs as written and leaves no
// table, and the file applies again after it.
func TestMigration0201UserIdentities(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0201_identities", 200)
	if _, err := pool.Exec(ctx, `SELECT 1 FROM user_identities`); err == nil || !strings.Contains(err.Error(), "user_identities") {
		t.Fatalf("control: before 0201 user_identities exists: %v", err)
	}
	applyThroughFrom(ctx, t, pool, 201)
	if n := countRows(ctx, t, pool, "user_identities"); n != 0 {
		t.Fatalf("0201 wrote %d row(s); want none", n)
	}
	var rls, forced bool
	if err := pool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = 'user_identities'`).Scan(&rls, &forced); err != nil || !rls || !forced {
		t.Fatalf("row-level security enabled=%v forced=%v err=%v; want both", rls, forced, err)
	}
	rows, err := pool.Query(ctx, `SELECT policyname || ' ' || cmd || ' ' || permissive || ' USING=' || coalesce(qual, '') || ' CHECK=' || coalesce(with_check, '')
		FROM pg_policies WHERE schemaname = 'public' AND tablename = 'user_identities'`)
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

	mustExec(ctx, t, pool, `INSERT INTO users (email, display_name, role) VALUES ('m0201@example.test', 'm', 'member')`)
	mustExec(ctx, t, pool, `INSERT INTO user_identities (user_id, issuer, subject, refresh_sealed) VALUES (1, 'https://idp.example.test', '1001', '\x01')`)
	for name, q := range map[string]string{
		"the same subject for another user": `INSERT INTO user_identities (user_id, issuer, subject, refresh_sealed)
			SELECT id, 'https://idp.example.test', '1001', '\x01' FROM users WHERE email = 'm0201@example.test'`,
		"a second link to one issuer": `INSERT INTO user_identities (user_id, issuer, subject, refresh_sealed) VALUES (1, 'https://idp.example.test', '1002', '\x01')`,
		"an empty subject":            `INSERT INTO user_identities (user_id, issuer, subject, refresh_sealed) VALUES (1, 'https://other.example.test', '', '\x01')`,
		"no refresh token":            `INSERT INTO user_identities (user_id, issuer, subject, refresh_sealed) VALUES (1, 'https://other.example.test', '9', '')`,
		"an unknown user":             `INSERT INTO user_identities (user_id, issuer, subject, refresh_sealed) VALUES (999999, 'https://other.example.test', '9', '\x01')`,
	} {
		if _, err := pool.Exec(ctx, q); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// The positive control: the same subject at ANOTHER issuer is another account.
	mustExec(ctx, t, pool, `INSERT INTO user_identities (user_id, issuer, subject, refresh_sealed)
		SELECT id, 'https://other.example.test', '1001', '\x01' FROM users WHERE email = 'm0201@example.test'`)
	mustExec(ctx, t, pool, `DELETE FROM users WHERE email = 'm0201@example.test'`)
	if n := countRows(ctx, t, pool, "user_identities"); n != 1 {
		t.Fatalf("after deleting the member, %d link(s) remain; want 1 (theirs went with them)", n)
	}

	for _, q := range asksRollbackSQL(t, "0201_user_identities.sql") {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("rollback %q: %v", q, err)
		}
	}
	if _, err := pool.Exec(ctx, `SELECT 1 FROM user_identities`); err == nil {
		t.Error("after the rollback user_identities still exists")
	}
	applyThroughFrom(ctx, t, pool, 201)
	if n := countRows(ctx, t, pool, "user_identities"); n != 0 {
		t.Errorf("re-applied after the rollback: %d row(s)", n)
	}
}
