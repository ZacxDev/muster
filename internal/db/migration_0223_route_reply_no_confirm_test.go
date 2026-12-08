package db_test

import (
	"fmt"
	"testing"
)

// routeReplyNoConfirmVersion is 0223_route_reply_no_confirm's number:
// renumber the file and this together.
const routeReplyNoConfirmVersion = 223

// TestMigration0223RouteReplyNoConfirmIsOnForEveryOwner: a database just
// before 0223 holds two owners' rows, written by other switches (one with
// every other switch off, one with them on). After 0223 both read
// route_reply_no_confirm TRUE (the operator's decision: on by default, for
// existing owners too), and a row written afterwards with no value for it
// reads true as well. Then the header's ROLLBACK block, run as written,
// removes the column and the version row.
func TestMigration0223RouteReplyNoConfirmIsOnForEveryOwner(t *testing.T) {
	v := routeReplyNoConfirmVersion
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0223_route_reply_no_confirm", predecessorOf(t, v))
	mustExec(ctx, t, pool, `INSERT INTO users (id, role) OVERRIDING SYSTEM VALUE VALUES (2, 'member'), (3, 'member'), (4, 'member') ON CONFLICT (id) DO NOTHING`)
	mustExec(ctx, t, pool, `INSERT INTO notify_preferences (owner_id, tmux_address, pages_agent_share) VALUES (2, false, false), (3, true, true)`)
	// Control: before 0223 there is no such column.
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'notify_preferences' AND column_name = 'route_reply_no_confirm'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("control: before 0223 the column exists (%d, %v)", n, err)
	}

	applyThroughFrom(ctx, t, pool, v)
	read := func(owner int) bool {
		t.Helper()
		var on bool
		if err := pool.QueryRow(ctx, `SELECT route_reply_no_confirm FROM notify_preferences WHERE owner_id = $1`, owner).Scan(&on); err != nil {
			t.Fatalf("read user %d: %v", owner, err)
		}
		return on
	}
	if !read(2) || !read(3) {
		t.Fatalf("after 0223 the existing rows read user 2 %v, user 3 %v; want both true", read(2), read(3))
	}
	mustExec(ctx, t, pool, `INSERT INTO notify_preferences (owner_id, tmux_address) VALUES (4, true)`)
	if !read(4) {
		t.Fatal("after 0223 a row written by another switch reads it off, want on")
	}
	// A stored false is kept (the owner's own choice).
	mustExec(ctx, t, pool, `UPDATE notify_preferences SET route_reply_no_confirm = false WHERE owner_id = 3`)
	if read(3) {
		t.Fatal("a stored false reads true")
	}

	// session_routes.answered_unconfirmed: NOT NULL, false unless an answer
	// sets it (every existing route reads false).
	var def, nullable string
	if err := pool.QueryRow(ctx, `SELECT column_default, is_nullable FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'session_routes' AND column_name = 'answered_unconfirmed'`).Scan(&def, &nullable); err != nil ||
		def != "false" || nullable != "NO" {
		t.Fatalf("session_routes.answered_unconfirmed: default %q nullable %q err %v; want false, NO", def, nullable, err)
	}

	rb := asksRollbackSQL(t, fmt.Sprintf("%04d_route_reply_no_confirm.sql", v))
	if len(rb) != 3 {
		t.Fatalf("the ROLLBACK block has %d statement(s), want 3: %q", len(rb), rb)
	}
	for _, q := range rb {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("rollback %q: %v", q, err)
		}
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'notify_preferences' AND column_name = 'route_reply_no_confirm'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("after the rollback the column is still there (%d, %v)", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'session_routes' AND column_name = 'answered_unconfirmed'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("after the rollback session_routes.answered_unconfirmed is still there (%d, %v)", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE version = $1`, v).Scan(&n); err != nil || n != 0 {
		t.Errorf("after the rollback schema_migrations still records %d (%d row(s), err %v)", v, n, err)
	}
}
