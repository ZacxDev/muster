package db_test

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/db"
)

// TestMigration0277PluginConversations: an existing message and route keep saying nothing
// of a conversation; a message's parts are a list of 1 to 200 and never change; and a
// message may be handled by its conversation, which it could not before, after a later
// --rls-on too. Every agent, old and new, has a mark of its own.
func TestMigration0277PluginConversations(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0277_conversations", 274)
	plugin := scanID(ctx, t, pool, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope)
		VALUES (1, 'chat', 'Chat', repeat('a', 64), 'chat') RETURNING id`)
	old := scanID(ctx, t, pool, `INSERT INTO plugin_messages (owner_id, plugin_id, external_id, body) VALUES (1, $1, 'old', 'b') RETURNING id`, plugin)
	handled := func(msg int64) error {
		_, err := pool.Exec(ctx, `INSERT INTO plugin_message_handling (owner_id, plugin_message_id, handler) VALUES (1, $1, 'conversation')`, msg)
		return err
	}
	if err := handled(old); err == nil || !strings.Contains(err.Error(), "plugin_message_handling_handler_check") {
		t.Fatalf("CONTROL: before 0277: %v", err)
	}
	for _, name := range []string{"one", "two"} {
		scanID(ctx, t, pool, `INSERT INTO agents (owner_id, name, namespace) VALUES (1, $1, 'ns') RETURNING id`, name)
	}
	applyThroughFrom(ctx, t, pool, 277)
	scanID(ctx, t, pool, `INSERT INTO agents (owner_id, name, namespace) VALUES (1, 'three', 'ns') RETURNING id`)
	var marks int
	if err := pool.QueryRow(ctx, `SELECT count(DISTINCT message_mark) FROM agents WHERE name IN ('one', 'two', 'three')`).Scan(&marks); err != nil || marks != 3 {
		t.Errorf("three agents have %d marks (%v)", marks, err)
	}

	var refs *string
	if err := pool.QueryRow(ctx, `SELECT refs::text FROM plugin_messages WHERE id = $1`, old).Scan(&refs); err != nil || refs != nil {
		t.Errorf("an existing message's parts: %v %v", refs, err)
	}
	insert := func(external, refs string) error {
		_, err := pool.Exec(ctx, `INSERT INTO plugin_messages (owner_id, plugin_id, external_id, body, refs) VALUES (1, $1, $2, 'b', $3::jsonb)`, plugin, external, refs)
		return err
	}
	list := func(n int) string {
		return "[" + strings.TrimSuffix(strings.Repeat(`{"external_id":"m"},`, n), ",") + "]"
	}
	for name, bad := range map[string]string{"an object": `{}`, "none": `[]`, "201": list(201)} {
		if err := insert(name, bad); err == nil || !strings.Contains(err.Error(), "plugin_messages_refs_shape") {
			t.Errorf("%s: %v, want it refused", name, err)
		}
	}
	if err := insert("new", list(200)); err != nil {
		t.Fatalf("200 parts: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE plugin_messages SET refs = '[{"external_id":"other"}]' WHERE external_id = 'new'`); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Errorf("a message's parts were changed: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE plugin_messages SET attempts = attempts + 1 WHERE external_id = 'new'`); err != nil {
		t.Errorf("the rest of the row: %v", err)
	}
	if err := handled(old); err != nil {
		t.Errorf("after 0277: %v", err)
	}
	if err := db.RLSOn(ctx, pool); err != nil {
		t.Fatalf("RLSOn: %v", err)
	}
	if err := handled(old + 1); err != nil {
		t.Errorf("after RLSOn: %v", err)
	}
	if _, err := pool.Exec(ctx, readMigration(t, "0277_plugin_conversations.sql")); err != nil {
		t.Fatalf("re-applying 0277: %v", err)
	}
}
