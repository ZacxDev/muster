package db_test

import (
	"strings"
	"testing"
)

// TestMigration0245ChiefForwardRequest: before 0245 send_queue has no
// chief_forward_request (the control); after it a row defaults to false, a
// chief forward may carry it, and a row that is not a chief forward is refused
// it (send_queue_forward_request_is_forward). Then the header's ROLLBACK block
// runs as written and leaves no column.
func TestMigration0245ChiefForwardRequest(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0245_forward_request", 244)
	if _, err := pool.Exec(ctx, `SELECT chief_forward_request FROM send_queue LIMIT 1`); err == nil {
		t.Fatal("control: before 0245 send_queue has chief_forward_request")
	}
	applyThroughFrom(ctx, t, pool, 245)
	ins := `INSERT INTO send_queue (owner_id, mirror_host, mirror_session, mirror_window, stepup_at, after_since, body, chief_forward_dispatch, chief_forward_request)
		VALUES (1, 'host-bravo', 'agents', '', now(), 0, 'hi', $1, $2) RETURNING id`
	plain := scanID(ctx, t, pool, `INSERT INTO send_queue (owner_id, mirror_host, mirror_session, mirror_window, stepup_at, after_since, body)
		VALUES (1, 'host-bravo', 'agents', '', now(), 0, 'hi') RETURNING id`)
	var got bool
	if err := pool.QueryRow(ctx, `SELECT chief_forward_request FROM send_queue WHERE id = $1`, plain).Scan(&got); err != nil || got {
		t.Fatalf("a row written without it reads %v (%v), want false", got, err)
	}
	scanID(ctx, t, pool, ins, 7, true)
	scanID(ctx, t, pool, ins, 7, false)
	if _, err := pool.Exec(ctx, ins, nil, true); err == nil || !strings.Contains(err.Error(), "send_queue_forward_request_is_forward") {
		t.Errorf("a request mark on a row that is no chief forward was not refused: %v", err)
	}
	for _, q := range asksRollbackSQL(t, "0245_send_queue_chief_forward_request.sql") {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("rollback %q: %v", q, err)
		}
	}
	if _, err := pool.Exec(ctx, `SELECT chief_forward_request FROM send_queue LIMIT 1`); err == nil {
		t.Error("after the rollback send_queue still has chief_forward_request")
	}
}
