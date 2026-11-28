package db_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestMigration0195OutboundMediaTen: at 0194 an outbound post with 5 media
// refs is refused by plugin_reply_drafts_outbound_shape (the control: the
// bound was 4). At 0195 a post with 10 inserts and one with 11 is still
// refused; every other rule of the shape still holds (a like carries no
// media). The header's ROLLBACK runs as written once no draft carries more
// than 4, and the file applies again after it.
func TestMigration0195OutboundMediaTen(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0195_media_ten", 194)
	agent := scanID(ctx, t, pool, `INSERT INTO agents (owner_id, name, namespace) VALUES (1, 'media-agent', 'ns-media') RETURNING id`)
	plugin := scanID(ctx, t, pool, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope, capabilities, deliver_to)
		VALUES (1, 'example-relay', 'Relay', 'h-0195', 'example', '{messages,draft_checks}', 'officer:example:main') RETURNING id`)
	refs := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("img/%d", i+1)
		}
		return out
	}
	post := func(kind string, n int) error {
		_, err := pool.Exec(ctx, `INSERT INTO plugin_reply_drafts (owner_id, message_id, agent_id, agent_name, body, expires_at, check_state,
			check_due_at, plugin_id, venue, target_kind, target_ref, media_refs, officer)
			VALUES (1, NULL, $1, 'media-agent', 'a post', now() + interval '7 days', 'awaiting', now() + interval '7 days', $2, 'instagram', $3,
			        CASE WHEN $3 = 'post' THEN NULL ELSE 'ref-1' END, $4, 'example:main')`, agent, plugin, kind, refs(n))
		return err
	}
	if err := post("post", 4); err != nil {
		t.Fatalf("control: 0194 refused a post with 4 media: %v", err)
	}
	if err := post("post", 5); err == nil {
		t.Fatal("control: 0194 accepted a post with 5 media")
	}

	applyThroughFrom(ctx, t, pool, 195)

	if err := post("post", 10); err != nil {
		t.Fatalf("0195 refused a post with 10 media: %v", err)
	}
	if err := post("post", 11); err == nil {
		t.Error("0195 accepted a post with 11 media")
	}
	if err := post("reply", 10); err != nil {
		t.Errorf("0195 refused a reply with 10 media (the venue rules, not the schema, bound a reply): %v", err)
	}
	if err := post("like", 1); err == nil {
		t.Error("0195 dropped a rule it should have kept: a like with a medium inserts")
	}

	// The header's ROLLBACK, as written, once no draft carries more than 4.
	mustExec(ctx, t, pool, `DELETE FROM plugin_reply_drafts WHERE cardinality(media_refs) > 4`)
	mustExec(ctx, t, pool, `ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_outbound_shape`)
	mustExec(ctx, t, pool, outboundShapeOf(t, "0132_officer_contacts.sql"))
	mustExec(ctx, t, pool, `DELETE FROM schema_migrations WHERE version = 195`)
	if err := post("post", 5); err == nil {
		t.Error("after the rollback a post with 5 media inserts")
	}
	mustExec(ctx, t, pool, readMigration(t, "0195_outbound_media_ten.sql"))
	if err := post("post", 10); err != nil {
		t.Fatalf("0195 applied again after its rollback, and refused a post with 10 media: %v", err)
	}
}

// outboundShapeOf is migration file's ADD CONSTRAINT
// plugin_reply_drafts_outbound_shape statement, whole.
func outboundShapeOf(t *testing.T, file string) string {
	t.Helper()
	src := readMigration(t, file)
	const head = "ALTER TABLE public.plugin_reply_drafts ADD CONSTRAINT plugin_reply_drafts_outbound_shape CHECK ("
	i := strings.Index(src, head)
	if i < 0 {
		t.Fatalf("%s has no outbound shape constraint", file)
	}
	j := strings.Index(src[i:], "false));")
	if j < 0 {
		t.Fatalf("%s: the outbound shape constraint does not end", file)
	}
	return src[i : i+j+len("false));")]
}
