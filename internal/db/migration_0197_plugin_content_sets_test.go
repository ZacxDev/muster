package db_test

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/users"
)

// Migration 0197 — approved content sets: the triggers that are the second
// guard behind internal/plugins content_sets.go.

// contentFixture is user 1's plugin, a pending content set of it and one
// entry, written as user 1 (a person's own session).
type contentFixture struct {
	f            *rlsFixture
	one          context.Context
	plugin, set  int64
	entry, draft int64
}

func newContentFixture(t *testing.T, name string) *contentFixture {
	t.Helper()
	f := newRLSFixture(t, name)
	c := &contentFixture{f: f, one: asUser(f.base, 1)}
	c.plugin = scanID(c.one, t, f.pool, `INSERT INTO plugins (name, label, token_hash, data_scope, capabilities, deliver_to)
		VALUES ('example-relay', 'Relay', 'h-0197', 'example', '{messages,draft_checks}', 'officer:marketing:example') RETURNING id`)
	c.set = scanID(c.one, t, f.pool, `INSERT INTO plugin_content_sets (plugin_id, officer, title, set_sha256, expires_at)
		VALUES ($1, 'marketing:example', 'Posts', repeat('a', 64), now() + interval '30 days') RETURNING id`, c.plugin)
	c.entry = scanID(c.one, t, f.pool, `INSERT INTO plugin_content_entries (set_id, key, venue, target_kind, body, body_sha256, post_on, tz)
		VALUES ($1, 'd-001', 'instagram', 'post', 'Hola', encode(sha256(convert_to('Hola', 'UTF8')), 'hex'), '2000-01-15', 'America/Bogota')
		RETURNING id`, c.set)
	agent := scanID(c.one, t, f.pool, `INSERT INTO agents (name, namespace) VALUES ('content-agent', 'ns-content') RETURNING id`)
	c.draft = scanID(c.one, t, f.pool, `INSERT INTO plugin_reply_drafts (message_id, agent_id, agent_name, body, expires_at, check_state, check_due_at,
		plugin_id, venue, target_kind, officer, content_entry_id)
		VALUES (NULL, $1, 'content-agent', 'Hola', now() + interval '7 days', 'awaiting', now() + interval '7 days', $2, 'instagram', 'post',
		        'marketing:example', $3) RETURNING id`, agent, c.plugin, c.entry)
	return c
}

func (c *contentFixture) exec(ctx context.Context, q string, args ...any) error {
	_, err := c.f.pool.Exec(ctx, q, args...)
	return err
}

// TestMigration0197ContentSetRows: the shapes the CHECKs hold (a body's hash
// must be its own, a set lives at most 180 days, a draft names an entry only
// as an outbound post), and who requested a set is the database's word.
func TestMigration0197ContentSetRows(t *testing.T) {
	c := newContentFixture(t, "ms_0197_rows")
	var requested *int64
	if err := c.f.pool.QueryRow(c.one, `SELECT requested_by_user FROM plugin_content_sets WHERE id = $1`, c.set).Scan(&requested); err != nil ||
		requested == nil || *requested != 1 {
		t.Fatalf("requested_by_user = %v (%v); want 1, stamped", requested, err)
	}
	for name, q := range map[string]string{
		"a body hash that is not the body's": `INSERT INTO plugin_content_entries (set_id, key, venue, target_kind, body, body_sha256, post_on, tz)
			VALUES ($1, 'd-002', 'instagram', 'post', 'Hola', repeat('b', 64), '2000-01-15', 'UTC')`,
		"a reply entry": `INSERT INTO plugin_content_entries (set_id, key, venue, target_kind, body, body_sha256, post_on, tz)
			VALUES ($1, 'd-003', 'instagram', 'reply', 'Hola', encode(sha256(convert_to('Hola', 'UTF8')), 'hex'), '2000-01-15', 'UTC')`,
		"a key used twice": `INSERT INTO plugin_content_entries (set_id, key, venue, target_kind, body, body_sha256, post_on, tz)
			VALUES ($1, 'd-001', 'facebook', 'post', 'Hola', encode(sha256(convert_to('Hola', 'UTF8')), 'hex'), '2000-01-15', 'UTC')`,
		"media bound with no hashes": `INSERT INTO plugin_content_entries (set_id, key, venue, target_kind, body, body_sha256, post_on, tz, media, media_bound_at)
			VALUES ($1, 'd-004', 'instagram', 'post', 'Hola', encode(sha256(convert_to('Hola', 'UTF8')), 'hex'), '2000-01-15', 'UTC', '[{}]', now())`,
	} {
		if err := c.exec(c.one, q, c.set); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := c.exec(c.one, `INSERT INTO plugin_content_sets (plugin_id, officer, title, set_sha256, expires_at)
		VALUES ($1, 'marketing:example', 'Long', repeat('a', 64), now() + interval '181 days')`, c.plugin); err == nil {
		t.Error("accepted a set that lives 181 days")
	}
	if err := c.exec(c.one, `UPDATE plugin_reply_drafts SET content_entry_id = NULL WHERE id = $1`, c.draft); err == nil {
		t.Error("a draft's content entry changed after it was filed")
	}
}

// TestMigration0197ContentSetGuard: a set's terms are fixed, its status moves
// only forward, and its binding changes only with its approval.
func TestMigration0197ContentSetGuard(t *testing.T) {
	c := newContentFixture(t, "ms_0197_set_guard")
	for name, q := range map[string]string{
		"its title":            `UPDATE plugin_content_sets SET title = 'Other' WHERE id = $1`,
		"its veto window":      `UPDATE plugin_content_sets SET veto_hours = 0 WHERE id = $1`,
		"its daily cap":        `UPDATE plugin_content_sets SET max_per_day_per_venue = 5 WHERE id = $1`,
		"its expiry":           `UPDATE plugin_content_sets SET expires_at = expires_at + interval '1 day' WHERE id = $1`,
		"its officer":          `UPDATE plugin_content_sets SET officer = 'marketing:other' WHERE id = $1`,
		"pending to suspended": `UPDATE plugin_content_sets SET status = 'suspended', suspended_at = now(), decided_at = now() WHERE id = $1`,
		"its binding, pending": `UPDATE plugin_content_sets SET set_sha256 = repeat('b', 64) WHERE id = $1`,
	} {
		if err := c.exec(c.one, q, c.set); err == nil {
			t.Errorf("changed %s", name)
		}
	}
	if err := c.exec(c.one, `UPDATE plugin_content_sets SET status = 'approved', decided_at = now(), set_sha256 = repeat('b', 64) WHERE id = $1`, c.set); err != nil {
		t.Fatalf("control: the owner approving their own set: %v", err)
	}
	var decided *int64
	if err := c.f.pool.QueryRow(c.one, `SELECT decided_by_user FROM plugin_content_sets WHERE id = $1`, c.set).Scan(&decided); err != nil || decided == nil || *decided != 1 {
		t.Fatalf("decided_by_user = %v (%v); want 1, stamped", decided, err)
	}
	for name, q := range map[string]string{
		"approved back to pending": `UPDATE plugin_content_sets SET status = 'pending', decided_at = NULL WHERE id = $1`,
		"approved to rejected":     `UPDATE plugin_content_sets SET status = 'rejected' WHERE id = $1`,
		// round 0, D2: no status "closed" (expiry ends a set)
		"approved to closed":    `UPDATE plugin_content_sets SET status = 'closed' WHERE id = $1`,
		"its binding, approved": `UPDATE plugin_content_sets SET set_sha256 = repeat('c', 64) WHERE id = $1`,
	} {
		if err := c.exec(c.one, q, c.set); err == nil {
			t.Errorf("moved %s", name)
		}
	}
	if err := c.exec(c.one, `UPDATE plugin_content_sets SET status = 'suspended', suspended_at = now() WHERE id = $1`, c.set); err != nil {
		t.Fatalf("control: suspending an approved set: %v", err)
	}
	if err := c.exec(c.one, `UPDATE plugin_content_sets SET status = 'approved', suspended_at = NULL WHERE id = $1`, c.set); err == nil {
		t.Error("a suspended set was approved again")
	}
}

// TestMigration0197ContentEntryGuard: an entry's post never changes; its
// media change only while it can still go out; a veto and a consumption are
// set once; a consumption needs an approved set and bound media; and who
// bound the media is the database's word.
func TestMigration0197ContentEntryGuard(t *testing.T) {
	c := newContentFixture(t, "ms_0197_entry_guard")
	for name, q := range map[string]string{
		"its body (and hash)": `UPDATE plugin_content_entries SET body = 'Adiós', body_sha256 = encode(sha256(convert_to('Adiós', 'UTF8')), 'hex') WHERE id = $1`,
		"its day":             `UPDATE plugin_content_entries SET post_on = '2000-01-14' WHERE id = $1`,
		"its zone":            `UPDATE plugin_content_entries SET tz = 'UTC' WHERE id = $1`,
		"its venue":           `UPDATE plugin_content_entries SET venue = 'facebook' WHERE id = $1`,
		"its key":             `UPDATE plugin_content_entries SET key = 'd-009' WHERE id = $1`,
	} {
		if err := c.exec(c.one, q, c.entry); err == nil {
			t.Errorf("changed %s", name)
		}
	}
	bind := func(ctx context.Context, sha string) error {
		return c.exec(ctx, `UPDATE plugin_content_entries SET media_sha256 = ARRAY[$2], media = jsonb_build_array(jsonb_build_object('sha256', $2::text)),
			media_bound_at = now() WHERE id = $1`, c.entry, sha)
	}
	consume := func() error {
		return c.exec(c.one, `UPDATE plugin_content_entries SET consumed_draft_id = $2, consumed_at = now() WHERE id = $1`, c.entry, c.draft)
	}
	if err := consume(); err == nil {
		t.Fatal("an entry of a PENDING set with no media was consumed")
	}
	if err := bind(c.one, "ab"); err != nil {
		t.Fatalf("control: binding media to an entry of a pending set: %v", err)
	}
	var by *int64
	if err := c.f.pool.QueryRow(c.one, `SELECT media_bound_by FROM plugin_content_entries WHERE id = $1`, c.entry).Scan(&by); err != nil || by == nil || *by != 1 {
		t.Fatalf("media_bound_by = %v (%v); want 1, stamped", by, err)
	}
	if err := c.exec(c.one, `UPDATE plugin_content_entries SET media_bound_by = 2 WHERE id = $1`, c.entry); err != nil {
		t.Fatalf("an update naming media_bound_by: %v", err)
	}
	if err := c.f.pool.QueryRow(c.one, `SELECT media_bound_by FROM plugin_content_entries WHERE id = $1`, c.entry).Scan(&by); err != nil || *by != 1 {
		t.Errorf("media_bound_by after a statement wrote 2: %v; want 1 (the actor)", *by)
	}
	if err := consume(); err == nil {
		t.Fatal("an entry of a PENDING set was consumed")
	}
	if err := c.exec(c.one, `UPDATE plugin_content_sets SET status = 'approved', decided_at = now() WHERE id = $1`, c.set); err != nil {
		t.Fatal(err)
	}
	if err := bind(c.one, "cd"); err != nil {
		t.Fatalf("control: re-binding media to an entry of an approved set: %v", err)
	}
	if err := consume(); err != nil {
		t.Fatalf("control: consuming an entry of an approved set with media bound: %v", err)
	}
	for name, err := range map[string]error{
		"media re-bound after consumption": bind(c.one, "ef"),
		"consumption cleared":              c.exec(c.one, `UPDATE plugin_content_entries SET consumed_draft_id = NULL, consumed_at = NULL WHERE id = $1`, c.entry),
		"consumed by another draft":        c.exec(c.one, `UPDATE plugin_content_entries SET consumed_draft_id = consumed_draft_id + 1 WHERE id = $1`, c.entry),
	} {
		if err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := c.exec(c.one, `UPDATE plugin_content_entries SET external_ref = 'post-1' WHERE id = $1`, c.entry); err != nil {
		t.Fatalf("control: recording the post's reference: %v", err)
	}
	if err := c.exec(c.one, `UPDATE plugin_content_entries SET external_ref = 'post-2' WHERE id = $1`, c.entry); err == nil {
		t.Error("the post's reference changed")
	}
	// A second entry: vetoed once, never un-vetoed, and its media fixed.
	other := scanID(c.one, t, c.f.pool, `INSERT INTO plugin_content_entries (set_id, key, venue, target_kind, body, body_sha256, post_on, tz)
		VALUES ($1, 'd-002', 'instagram', 'post', 'Hola', encode(sha256(convert_to('Hola', 'UTF8')), 'hex'), '2000-01-16', 'UTC') RETURNING id`, c.set)
	if err := c.exec(c.one, `UPDATE plugin_content_entries SET vetoed_at = now(), veto_reason = 'off-brand' WHERE id = $1`, other); err != nil {
		t.Fatalf("control: a veto: %v", err)
	}
	for name, q := range map[string]string{
		"un-vetoed":         `UPDATE plugin_content_entries SET vetoed_at = NULL, veto_reason = NULL WHERE id = $1`,
		"its reason edited": `UPDATE plugin_content_entries SET veto_reason = 'fine' WHERE id = $1`,
		"media after a veto": `UPDATE plugin_content_entries SET media_sha256 = ARRAY['ab'], media = '[{"sha256":"ab"}]', media_bound_at = now()
			WHERE id = $1`,
	} {
		if err := c.exec(c.one, q, other); err == nil {
			t.Errorf("a vetoed entry was %s", name)
		}
	}
}

// TestMigration0197TeamApproverRule: on a TEAM's set, the team itself never
// approves it, and the manager who requested it does not either (42501, the
// draft-approver hint); another manager does. CONTROL: a person approves
// their own set (TestMigration0197ContentSetGuard).
func TestMigration0197TeamApproverRule(t *testing.T) {
	l := newLendFixture(t, "ms_0197_team_rule")
	f := l.f
	mgr2 := scanID(f.mig, t, f.pool, `INSERT INTO users (role, display_name) VALUES ('member', 'p') RETURNING id`)
	if err := l.store.SetTeamMember(f.base, users.Actor{UserID: 1, Via: authz.ViaSession}, l.team, mgr2, authz.TeamManager); err != nil {
		t.Fatal(err)
	}
	asTeam := teamActing(f, l.team, authz.ViaOfficer)
	plugin := scanID(authz.System(f.base), t, f.pool, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope, capabilities)
		VALUES ($1, 'team-relay', 'Relay', 'h-0197-team', 'example', '{messages,draft_checks}') RETURNING id`, l.team)
	// the first manager requests it (a manager writes a team's rows)
	set := scanID(l.as(t, l.mgr), t, f.pool, `INSERT INTO plugin_content_sets (owner_id, plugin_id, officer, title, set_sha256, expires_at)
		VALUES ($1, $2, 'marketing:example', 'Team posts', repeat('a', 64), now() + interval '30 days') RETURNING id`, l.team, plugin)
	approve := func(ctx context.Context) error {
		_, err := rolledBack(ctx, f, `UPDATE plugin_content_sets SET status = 'approved', decided_at = now() WHERE id = $1`, set)
		return err
	}
	for who, ctx := range map[string]context.Context{"the team itself": asTeam, "the manager who requested it": l.as(t, l.mgr)} {
		code, hint := hintOf(approve(ctx))
		if code != "42501" || hint != "muster:draft-approver" {
			t.Errorf("%s approving the team's set: %s %q; want 42501 muster:draft-approver", who, code, hint)
		}
	}
	if err := approve(l.as(t, mgr2)); err != nil {
		t.Fatalf("control: another manager approving it: %v", err)
	}
}

// TestMigration0197ExpiryIsAbsoluteAcrossDST (round 2): a set's longest life
// is 180×24 hours of ABSOLUTE time, as Go computes the default expiry — also
// in a session whose time zone has DST, across a DST change (spring forward
// between February and July in America/Winnipeg). One second more is refused.
func TestMigration0197ExpiryIsAbsoluteAcrossDST(t *testing.T) {
	c := newContentFixture(t, "ms_0197_dst")
	tx, err := c.f.pool.Begin(c.one)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(c.one) }()
	if _, err := tx.Exec(c.one, `SET LOCAL TIME ZONE 'America/Winnipeg'`); err != nil {
		t.Fatal(err)
	}
	insert := func(extra string) error {
		_, err := tx.Exec(c.one, `SAVEPOINT s`)
		if err != nil {
			return err
		}
		_, err = tx.Exec(c.one, `INSERT INTO plugin_content_sets (plugin_id, officer, title, set_sha256, created_at, expires_at)
			VALUES ($1, 'marketing:example', 'DST', repeat('a', 64), '2000-02-01T12:00:00Z', '2000-02-01T12:00:00Z'::timestamptz + interval '4320 hours'`+extra+`)`, c.plugin)
		if err != nil {
			_, _ = tx.Exec(c.one, `ROLLBACK TO SAVEPOINT s`)
		}
		return err
	}
	if err := insert(""); err != nil {
		t.Fatalf("a set living exactly 180×24 hours across a DST change in a DST session: %v", err)
	}
	if err := insert(" + interval '1 second'"); err == nil {
		t.Error("a set living 180×24 hours and a second inserts")
	}
}
