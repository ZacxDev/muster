package db_test

import (
	"strings"
	"testing"
)

// TestMigration0231AllowsANewAskOnceTheLastIsClosed: at version 230 (the
// control) a message whose one ask expired can never have another; after 0231
// it can, while a second OPEN ask for the same message is still refused.
func TestMigration0231AllowsANewAskOnceTheLastIsClosed(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0231_one_open_ask", 230)
	agent := scanID(ctx, t, pool, `INSERT INTO agents (owner_id, name, namespace) VALUES (1, 'open-ask-chief', 'ns-open-ask') RETURNING id`)
	plugin := scanID(ctx, t, pool, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope)
		VALUES (1, 'plugin-open-ask', 'Example inbox', 'pluginhash-open-ask', 'example') RETURNING id`)
	msg := scanID(ctx, t, pool, `INSERT INTO plugin_messages (owner_id, plugin_id, external_id, body, status, agent_id, delivered_at)
		VALUES (1, $1, 'ext-open-ask', 'hello', 'delivered', $2, now()) RETURNING id`, plugin, agent)
	ask := `INSERT INTO attention_asks (owner_id, system_asker, question, expires_at, plugin_message_id)
		VALUES (1, true, 'q', now() + interval '1 hour', $1) RETURNING id`
	first := scanID(ctx, t, pool, ask, msg)
	mustExec(ctx, t, pool, `UPDATE attention_asks SET status = 'expired', resolved_at = now() WHERE id = $1`, first)
	if _, err := pool.Exec(ctx, ask, msg); err == nil || !strings.Contains(err.Error(), "attention_asks_one_per_plugin_message") {
		t.Fatalf("control: at version 230 a new ask for a message whose ask expired was not refused: %v", err)
	}

	applyThroughFrom(ctx, t, pool, 231)

	second := scanID(ctx, t, pool, ask, msg)
	if _, err := pool.Exec(ctx, ask, msg); err == nil || !strings.Contains(err.Error(), "attention_asks_one_open_per_plugin_message") {
		t.Fatalf("after 0231 a second OPEN ask for one message was not refused: %v", err)
	}
	mustExec(ctx, t, pool, `UPDATE attention_asks SET status = 'cancelled', resolved_at = now() WHERE id = $1`, second)
	third := scanID(ctx, t, pool, ask, msg)

	// Idempotent: the body applies a second time over itself.
	mustExec(ctx, t, pool, readMigration(t, "0231_attention_asks_one_open_per_plugin_message.sql"))

	// The rollback, as written: each message keeps its link on its newest ask
	// only, and the all-states index is back.
	mustExec(ctx, t, pool, rollbackBlock(t, "0231_attention_asks_one_open_per_plugin_message.sql"))
	var linked []int64
	rows, err := pool.Query(ctx, `SELECT id FROM attention_asks WHERE plugin_message_id = $1 ORDER BY id`, msg)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		linked = append(linked, id)
	}
	rows.Close()
	if len(linked) != 1 || linked[0] != third {
		t.Fatalf("after the rollback the message is linked to asks %v; want only its newest, %d", linked, third)
	}
	mustExec(ctx, t, pool, `UPDATE attention_asks SET status = 'expired', resolved_at = now() WHERE id = $1`, third)
	if _, err := pool.Exec(ctx, ask, msg); err == nil || !strings.Contains(err.Error(), "attention_asks_one_per_plugin_message") {
		t.Fatalf("after the rollback the all-states index does not refuse a second ask: %v", err)
	}
}

// rollbackBlock is migration name's [rollback-sql] header block, as written.
func rollbackBlock(t *testing.T, name string) string {
	t.Helper()
	_, rest, ok := strings.Cut(readMigration(t, name), "-- [rollback-sql]\n")
	body, _, ok2 := strings.Cut(rest, "-- [/rollback-sql]")
	if !ok || !ok2 {
		t.Fatalf("migration %s's header has no [rollback-sql] block", name)
	}
	var out []string
	for _, l := range strings.Split(body, "\n") {
		if l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "--")); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
