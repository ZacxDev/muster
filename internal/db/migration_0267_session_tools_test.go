package db_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/db"
)

// TestMigration0267SessionToolsEveryRuntime: at version 266 each CHECK that
// names the session a decision, an item or a route came from refuses another
// runtime's session BY NAME; after 0267 each stores it, a Claude Code session
// still passes, and what no runtime names is still refused. The other terms of
// the widened CHECKs hold as they did. Each is left validated, and re-applying
// the file is harmless.
func TestMigration0267SessionToolsEveryRuntime(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0267_tools", 266)
	agent := scanID(ctx, t, pool, `INSERT INTO agents (owner_id, name, namespace) VALUES (1, 'tools-agent', 'ns-tools') RETURNING id`)
	mustExec(ctx, t, pool, `INSERT INTO officer_types (owner_id, key, charter) VALUES (1, 'marketing', 'c')`)
	if _, err := pool.Exec(ctx, `INSERT INTO officer_defs (owner_id, officer, type_key) VALUES (1, 'marketing:tools', 'marketing')`); err != nil {
		t.Fatal(err)
	}
	const (
		claude   = "0b2c3d4e-5f60-4718-8a9b-0c1d2e3f4a5b"
		opencode = "opencode:ses_0fixture"
		codex    = "codex:01900000-0000-7000-8000-00000000000a"
	)
	n := 0
	answered := func(askHost, session string) error {
		_, err := pool.Exec(ctx, `INSERT INTO attention_asks (owner_id, mirror_host, mirror_session, question, expires_at, status, answer, answered_by,
			resolved_at, answered_via, answered_via_host, answered_via_session)
			VALUES (1, $1, 'abc', 'which way?', now() + interval '1 hour', 'answered', 'left', 'operator', now(), 'mcp', 'ws', $2)`, askHost, session)
		return err
	}
	checks := []struct {
		check string
		write func(v string) error
	}{
		{"attention_asks_answered_via_check", func(v string) error { return answered("laptop", v) }},
		{"connector_grants_decided_via_check", func(v string) error {
			n++
			_, err := pool.Exec(ctx, `INSERT INTO connector_grants (owner_id, agent_id, connector_name, reason, status, decided_at, decided_via, decided_via_host, decided_via_session)
				VALUES (1, $1, $2, 'r', 'denied', now(), 'mcp', 'ws', $3)`, agent, "conn-"+strconv.Itoa(n), v)
			return err
		}},
		{"officer_items_requested_session_shape", func(v string) error {
			n++
			_, err := pool.Exec(ctx, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, requested_host, requested_session)
				VALUES (1, 'marketing:tools', 'owner.plan', $1, 'ws', $2)`, "s-"+strconv.Itoa(n), v)
			return err
		}},
		{"session_routes_from_session_check", func(v string) error {
			n++
			_, err := pool.Exec(ctx, `INSERT INTO session_routes (owner_id, route_id, target_kind, target_key, target_host, timeout_at, state, finished_at,
				request_text, from_host, from_session)
				VALUES (1, 'rt_' || substr(md5($1), 1, 24), 'mirror', 'abc', 'ws', now() + interval '1 hour', 'failed', now(), 'do it', 'ws', $2)`,
				"tools-"+strconv.Itoa(n), v)
			return err
		}},
	}
	refused := func(when, check, v string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), `"`+check+`"`) {
			t.Errorf("%s 0267, %s did not refuse %q: %v", when, check, v, err)
		}
	}
	for _, c := range checks {
		if err := c.write(claude); err != nil {
			t.Fatalf("CONTROL: before 0267, %s refused a Claude Code session: %v", c.check, err)
		}
		for _, v := range []string{opencode, codex} {
			refused("before", c.check, v, c.write(v))
		}
	}
	applyThroughFrom(ctx, t, pool, 267)
	for _, c := range checks {
		for _, v := range []string{claude, opencode, codex} {
			if err := c.write(v); err != nil {
				t.Errorf("after 0267, %s refused %q: %v", c.check, v, err)
			}
		}
		refused("after", c.check, "gemini:abc", c.write("gemini:abc"))
		var valid bool
		if err := pool.QueryRow(ctx, `SELECT convalidated FROM pg_constraint WHERE conname = $1`, c.check).Scan(&valid); err != nil || !valid {
			t.Errorf("%s is not validated (%v)", c.check, err)
		}
	}
	// A host never answers an ask of its own, whatever the runtime.
	refused("after", "attention_asks_answered_via_check", "the ask's own host", answered("ws", codex))
	// --rls-on re-applies 0043, which wrote one of them for Claude Code only: it runs
	// over the rows above, and leaves the CHECK wide.
	if err := db.RLSOn(ctx, pool); err != nil {
		t.Fatalf("RLSOn: %v", err)
	}
	for _, c := range checks {
		if err := c.write(codex); err != nil {
			t.Errorf("after RLSOn, %s refused a Codex session: %v", c.check, err)
		}
	}
	if _, err := pool.Exec(ctx, readMigration(t, "0267_session_tools_every_runtime.sql")); err != nil {
		t.Fatalf("re-applying 0267: %v", err)
	}
}
