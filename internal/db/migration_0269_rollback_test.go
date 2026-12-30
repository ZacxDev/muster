package db

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/dbtest"
)

// 🔴 0269'S ROLLBACK DELETES THE CODEX CHATS for a role that row security binds: the
// statements are read from the file's own header and run as an owner of the tables that is
// no superuser. Without the scope they delete nothing, and the older server would hand
// those chats' messages to the chief's primary.
func TestTheRollbackOf0269DeletesTheCodexChats(t *testing.T) {
	ctx := context.Background()
	raw, err := migrationsFS.ReadFile("migrations/0269_codex_containers.sql")
	if err != nil {
		t.Fatal(err)
	}
	var stmts []string
	in := false
	for _, line := range strings.Split(string(raw), "\n") {
		switch s := strings.TrimSpace(strings.TrimPrefix(line, "--")); {
		case s == "BEGIN;":
			in = true
		case s == "COMMIT;":
			in = false
		case in:
			stmts = append(stmts, s)
		}
	}
	if len(stmts) == 0 {
		t.Fatal("the header has no rollback from BEGIN; to COMMIT;")
	}
	conn, err := pgx.Connect(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	run := func(sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	run(`SET LOCAL lock_timeout = '10s'`)
	run(`INSERT INTO users (id, role) OVERRIDING SYSTEM VALUE VALUES (2, 'member') ON CONFLICT (id) DO NOTHING`)
	run(`INSERT INTO agents (id, name, owner_id, kind, namespace) OVERRIDING SYSTEM VALUE VALUES (926901, 'rollback-0269', 2, 'gateway', 'n')`)
	run(`INSERT INTO chat_sessions (id, agent_id, owner_id, session_key, runtime, model) OVERRIDING SYSTEM VALUE VALUES
		(926901, 926901, 2, 'r-codex', 'codex', 'gpt-6.2-sol'), (926902, 926901, 2, 'r-claude', 'claude-code', 'opus')`)
	run(`INSERT INTO chat_messages (agent_id, owner_id, session_id, role, content) VALUES (926901, 2, 926901, 'user', 'a'), (926901, 2, 926902, 'user', 'b')`)
	run(`CREATE ROLE rollback_0269 NOSUPERUSER NOBYPASSRLS`)
	run(`GRANT USAGE, CREATE ON SCHEMA public TO rollback_0269`)
	run(`GRANT ALL ON ALL TABLES IN SCHEMA public TO rollback_0269`)
	run(`ALTER TABLE chat_sessions OWNER TO rollback_0269`)
	run(`ALTER TABLE chat_messages OWNER TO rollback_0269`)
	run(`SET LOCAL ROLE rollback_0269`)
	run(strings.Join(stmts, "\n"))
	run(`RESET ROLE`)
	var codex, claude, messages int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE runtime = 'codex'), count(*) FILTER (WHERE id = 926902),
		(SELECT count(*) FROM chat_messages WHERE agent_id = 926901) FROM chat_sessions`).Scan(&codex, &claude, &messages); err != nil {
		t.Fatal(err)
	}
	if codex != 0 || claude != 1 || messages != 1 {
		t.Errorf("left %d Codex chats, %d of Claude Code and %d messages, want 0, 1 and 1", codex, claude, messages)
	}
	if _, err := tx.Exec(ctx, `UPDATE chat_sessions SET runtime = 'codex', model = 'gpt-6.2-sol' WHERE id = 926902`); err == nil {
		t.Error("a Codex chat can still be written")
	}
}
