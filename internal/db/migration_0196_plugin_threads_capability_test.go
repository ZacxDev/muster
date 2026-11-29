package db_test

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/plugins"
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
//
// The review-answering seed: the live messages "agent-mail" gets
// chief_extension and the text core used to paste as its section, APPROVED
// and marked approved_by 'upgrade' (valid by plugins.ValidChiefInstructions);
// an "agent-mail" whose owner already stored a section keeps it exactly; no
// other plugin gets one; the rollback removes the seeded section only.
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
	third := itoa(scanID(ctx, t, pool, `INSERT INTO users (role, display_name) VALUES ('member', 'ms-0195-third') RETURNING id`))
	ids := map[string]string{}
	for _, r := range []struct{ key, owner, name, caps, revoked string }{
		{"mail", "1", "agent-mail", "{messages,draft_checks}", "NULL"},
		{"hub", "1", "clankmail", "{messages}", "NULL"},
		{"mail-revoked", "1", "agent-mail", "{messages}", "now()"},
		{"mail-tasks-only", second, "agent-mail", "{tasks}", "NULL"},
		{"other", "1", "discord-dm", "{messages}", "NULL"},
		{"mail-own-section", third, "agent-mail", "{messages,chief_extension}", "NULL"},
	} {
		ids[r.key] = itoa(scanID(ctx, t, pool, strings.Replace(plugin, "VALUES (1, ", "VALUES ("+r.owner+", ", 1)+
			`'`+r.name+`', 'Example', 'hash-`+r.key+`', 'none', '`+r.caps+`', `+r.revoked+`) RETURNING id`))
	}
	// The third owner's agent-mail already carries a section its owner approved.
	const ownText = "Lapwing reviews: answer them on the lapwing desk."
	mustExec(ctx, t, pool, `INSERT INTO plugin_chief_instructions (owner_id, plugin_id, text, sha, approved_sha, approved_at)
		SELECT `+third+`, `+ids["mail-own-section"]+`, t, encode(sha256(convert_to(t, 'UTF8')), 'hex'),
		       encode(sha256(convert_to(t, 'UTF8')), 'hex'), now() FROM (SELECT '`+ownText+`'::text AS t) x`)
	applyThroughFrom(ctx, t, pool, 195)

	// section is plugin key's section as text, approved sha == sha, and who.
	section := func(key string) (text string, approved bool, by string, ok bool) {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM plugin_chief_instructions WHERE plugin_id = `+ids[key]).Scan(&n); err != nil || n == 0 {
			return "", false, "", false
		}
		if err := pool.QueryRow(ctx, `SELECT text, approved_sha IS NOT DISTINCT FROM sha AND approved_at IS NOT NULL, coalesce(approved_by, '')
			FROM plugin_chief_instructions WHERE plugin_id = `+ids[key]).Scan(&text, &approved, &by); err != nil {
			t.Fatal(err)
		}
		return text, approved, by, true
	}
	checkSections := func(when string) {
		t.Helper()
		text, approved, by, ok := section("mail")
		if !ok || !approved || by != "upgrade" || !strings.Contains(text, "pr_review_why_respond") || !strings.Contains(text, "pr_review_why_set") {
			t.Errorf("%s: agent-mail's section: ok %v approved %v by %q text %.80q; want the review text, approved by the upgrade", when, ok, approved, by, text)
		}
		if err := plugins.ValidChiefInstructions(text); err != nil {
			t.Errorf("%s: the seeded section is not valid chief instructions: %v", when, err)
		}
		if text, approved, by, ok := section("mail-own-section"); !ok || text != ownText || !approved || by != "" {
			t.Errorf("%s: the owner's own section: ok %v %q approved %v by %q; want it untouched", when, ok, text, approved, by)
		}
		for _, key := range []string{"hub", "mail-revoked", "mail-tasks-only", "other"} {
			if _, _, _, ok := section(key); ok {
				t.Errorf("%s: plugin %s got a section", when, key)
			}
		}
	}
	checkSections("after 0195")

	capsOf := func(key string) string {
		t.Helper()
		var caps string
		if err := pool.QueryRow(ctx, `SELECT capabilities::text FROM plugins WHERE id = `+ids[key]).Scan(&caps); err != nil {
			t.Fatal(err)
		}
		return caps
	}
	want := map[string]string{
		"mail":             "{messages,draft_checks,threads,trusted_senders,chief_extension}",
		"hub":              "{messages,threads}",
		"mail-revoked":     "{messages}",
		"mail-tasks-only":  "{tasks}",
		"other":            "{messages}",
		"mail-own-section": "{messages,chief_extension,threads,trusted_senders}",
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
	checkSections("after re-applying 0195")
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM plugin_chief_instructions WHERE approved_by = 'upgrade'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("after re-applying 0195: %d upgrade-approved section(s) (%v); want exactly 1", n, err)
	}
	// The plugin storing other text clears the approval and its marker in one
	// write, as PutChiefInstructions does; a marker beside no approval is refused.
	if _, err := pool.Exec(ctx, `UPDATE plugin_chief_instructions SET approved_sha = NULL, approved_at = NULL WHERE plugin_id = `+ids["mail"]); err == nil {
		t.Error("an approval cleared while approved_by stays 'upgrade' was accepted")
	}
	for _, q := range asksRollbackSQL(t, "0195_plugin_threads_capability.sql") {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("rollback %q: %v", q, err)
		}
	}
	want["mail"], want["hub"] = "{messages,draft_checks,chief_extension}", "{messages}"
	want["mail-own-section"] = "{messages,chief_extension}"
	check("after the rollback")
	if _, _, _, ok := section("mail"); ok {
		t.Error("after the rollback agent-mail keeps the seeded section")
	}
	var own string
	if err := pool.QueryRow(ctx, `SELECT text FROM plugin_chief_instructions WHERE plugin_id = `+ids["mail-own-section"]).Scan(&own); err != nil || own != ownText {
		t.Errorf("after the rollback the owner's own section: %q (%v); want it kept", own, err)
	}
	var cols int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'plugin_chief_instructions' AND column_name = 'approved_by'`).Scan(&cols); err != nil || cols != 0 {
		t.Errorf("after the rollback approved_by is still a column (%d, %v)", cols, err)
	}
	if _, err := pool.Exec(ctx, pair("i", "{messages,threads}")); err == nil {
		t.Error("after the rollback a pairing request accepted the threads capability")
	}
}
