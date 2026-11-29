package db_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/db"
)

// TestMigration0195OutboundMediaTen: at 0194 an outbound post with 5 media
// refs is refused by plugin_reply_drafts_outbound_shape (the control: the
// bound was 4). At 0195 a post with 10 inserts and one with 11 is still
// refused; every other rule of the shape still holds (a like carries no
// media). The header's ROLLBACK runs as written — the draft with 10 media
// is settled, not deleted, and kept through it — and the file applies again
// after it.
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

	// The header's ROLLBACK, as written: settle (here, reject) the drafts with
	// more than 4 media, keep them, re-add 0132's shape NOT VALID.
	mustExec(ctx, t, pool, `UPDATE plugin_reply_drafts SET status = 'rejected', decided_at = now()
		WHERE cardinality(media_refs) > 4 AND status IN ('pending', 'approved')`)
	mustExec(ctx, t, pool, `ALTER TABLE public.plugin_reply_drafts DROP CONSTRAINT IF EXISTS plugin_reply_drafts_outbound_shape`)
	shape := outboundShapeOf(t, "0132_officer_contacts.sql")
	mustExec(ctx, t, pool, strings.TrimSuffix(shape, ";")+" NOT VALID;")
	mustExec(ctx, t, pool, `DELETE FROM schema_migrations WHERE version = 195`)
	if err := post("post", 5); err == nil {
		t.Error("after the rollback a post with 5 media inserts")
	}
	var kept int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM plugin_reply_drafts WHERE cardinality(media_refs) > 4`).Scan(&kept); err != nil || kept == 0 {
		t.Errorf("the rollback lost the settled drafts with more than 4 media: %d kept (%v)", kept, err)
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

// TestRLSOnKeepsTheTenMediaBound: --rls-on re-applies 0132, whose body
// re-creates plugin_reply_drafts_outbound_shape with the bound of 4; it must
// re-apply 0195 after it, or a post with 10 media is refused again after an
// rls-off/rls-on round trip.
func TestRLSOnKeepsTheTenMediaBound(t *testing.T) {
	f := newRLSFixture(t, "ms_0195_rls_on")
	agent := scanID(f.mig, t, f.pool, `INSERT INTO agents (owner_id, name, namespace) VALUES (1, 'media-agent', 'ns-media') RETURNING id`)
	plugin := scanID(f.mig, t, f.pool, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope, capabilities, deliver_to)
		VALUES (1, 'example-relay', 'Relay', 'h-0195-rls', 'example', '{messages,draft_checks}', 'officer:example:main') RETURNING id`)
	post := func(n int) error {
		refs := make([]string, n)
		for i := range refs {
			refs[i] = fmt.Sprintf("img/%d", i+1)
		}
		_, err := f.pool.Exec(f.mig, `INSERT INTO plugin_reply_drafts (owner_id, message_id, agent_id, agent_name, body, expires_at, check_state,
			check_due_at, plugin_id, venue, target_kind, media_refs, officer)
			VALUES (1, NULL, $1, 'media-agent', 'a post', now() + interval '7 days', 'awaiting', now() + interval '7 days', $2, 'instagram', 'post',
			        $3, 'example:main')`, agent, plugin, refs)
		return err
	}
	if err := post(10); err != nil {
		t.Fatalf("control: a post with 10 media after migrating: %v", err)
	}
	if err := db.RLSOff(f.base, f.pool); err != nil {
		t.Fatal(err)
	}
	if err := db.RLSOn(f.base, f.pool); err != nil {
		t.Fatal(err)
	}
	if err := post(10); err != nil {
		t.Fatalf("after --rls-off and --rls-on a post with 10 media is refused: %v", err)
	}
	if err := post(11); err == nil {
		t.Error("after --rls-on a post with 11 media inserts")
	}
}
