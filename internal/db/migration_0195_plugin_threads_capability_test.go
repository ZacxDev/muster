package db_test

import (
	"strings"
	"testing"
)

// TestMigration0195PluginThreadsCapability: at 0194 plugins refuses threads and
// trusted_senders, and a pairing request may not name threads (the controls).
// At 0195 every existing install keeps what its plugin's NAME gave it before:
// the live messages plugin named "agent-mail" gets threads AND
// trusted_senders, the one named "clankmail" threads only; a revoked plugin, a
// plugin without messages and a plugin of any other name are untouched. A
// pairing request takes threads, never trusted_senders. Re-applying the body
// changes nothing (no capability twice), and the header's ROLLBACK block runs
// as written: both capabilities gone, the rows otherwise as they were.
func TestMigration0195PluginThreadsCapability(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0195_plugin_threads", 194)
	const plugin = `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope, capabilities, revoked_at) VALUES (1, `
	pair := func(id, caps string) string {
		return `INSERT INTO plugin_pair_requests (owner_id, public_id, name, label, data_scope, capabilities, code_hash, poll_secret_hash, expires_at)
			VALUES (1, '` + strings.Repeat(id, 22) + `', 'example-pair', 'Example', 'example-pair', '` + caps + `', repeat('a', 64), repeat('b', 64), now() + interval '1 hour')`
	}
	if _, err := pool.Exec(ctx, plugin+`'example-early', 'Example', 'hash-early', 'none', '{messages,threads}', NULL)`); err == nil {
		t.Fatal("control: before 0195 plugins accepted the threads capability")
	}
	if _, err := pool.Exec(ctx, pair("e", "{messages,threads}")); err == nil {
		t.Fatal("control: before 0195 a pairing request accepted the threads capability")
	}
	// A second owner, so a live tasks-only "agent-mail" can sit beside owner
	// 1's (one live plugin per owner and name, plugins_owner_name_live).
	second := itoa(scanID(ctx, t, pool, `INSERT INTO users (role, display_name) VALUES ('member', 'ms-0195-second') RETURNING id`))
	ids := map[string]string{}
	for _, r := range []struct{ key, owner, name, caps, revoked string }{
		{"mail", "1", "agent-mail", "{messages,draft_checks}", "NULL"},
		{"hub", "1", "clankmail", "{messages}", "NULL"},
		{"mail-revoked", "1", "agent-mail", "{messages}", "now()"},
		{"mail-tasks-only", second, "agent-mail", "{tasks}", "NULL"},
		{"other", "1", "discord-dm", "{messages}", "NULL"},
	} {
		ids[r.key] = itoa(scanID(ctx, t, pool, strings.Replace(plugin, "VALUES (1, ", "VALUES ("+r.owner+", ", 1)+
			`'`+r.name+`', 'Example', 'hash-`+r.key+`', 'none', '`+r.caps+`', `+r.revoked+`) RETURNING id`))
	}
	applyThroughFrom(ctx, t, pool, 195)

	capsOf := func(key string) string {
		t.Helper()
		var caps string
		if err := pool.QueryRow(ctx, `SELECT capabilities::text FROM plugins WHERE id = `+ids[key]).Scan(&caps); err != nil {
			t.Fatal(err)
		}
		return caps
	}
	want := map[string]string{
		"mail":            "{messages,draft_checks,threads,trusted_senders}",
		"hub":             "{messages,threads}",
		"mail-revoked":    "{messages}",
		"mail-tasks-only": "{tasks}",
		"other":           "{messages}",
	}
	check := func(when string) {
		t.Helper()
		for key, w := range want {
			if got := capsOf(key); got != w {
				t.Errorf("%s: plugin %s has %s; want %s", when, key, got, w)
			}
		}
	}
	check("after 0195")
	mustExec(ctx, t, pool, pair("a", "{messages,threads}"))
	for _, bad := range []struct{ why, sql string }{
		{"a pairing request naming trusted_senders", pair("f", "{messages,threads,trusted_senders}")},
		{"an unknown plugin capability", plugin + `'example-bad', 'Example', 'hash-bad', 'none', '{messages,threadz}', NULL)`},
	} {
		if _, err := pool.Exec(ctx, bad.sql); err == nil {
			t.Errorf("accepted %s", bad.why)
		}
	}
	if _, err := pool.Exec(ctx, readMigration(t, "0195_plugin_threads_capability.sql")); err != nil {
		t.Fatalf("re-applying 0195: %v", err)
	}
	check("after re-applying 0195")
	for _, q := range asksRollbackSQL(t, "0195_plugin_threads_capability.sql") {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("rollback %q: %v", q, err)
		}
	}
	want["mail"], want["hub"] = "{messages,draft_checks}", "{messages}"
	check("after the rollback")
	if _, err := pool.Exec(ctx, pair("i", "{messages,threads}")); err == nil {
		t.Error("after the rollback a pairing request accepted the threads capability")
	}
}
