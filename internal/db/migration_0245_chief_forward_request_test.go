package db_test

import (
	"strings"
	"testing"
)

// TestMigration0245ChiefForwardRequest: before 0245 send_queue has no
// chief_forward_request_message (the control); after it a row written
// without it reads NULL, a chief forward may carry it, and a row that is not
// a chief forward is refused it (send_queue_forward_request_is_forward). One
// owner message has at most one queued, sending or sent forward per dispatch
// (send_queue_one_request_forward): a second is refused, another message or
// another dispatch is not, and a cancelled one frees it. Then the header's
// ROLLBACK block runs as written and leaves no column.
func TestMigration0245ChiefForwardRequest(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0245_forward_request", 244)
	if _, err := pool.Exec(ctx, `SELECT chief_forward_request_message FROM send_queue LIMIT 1`); err == nil {
		t.Fatal("control: before 0245 send_queue has chief_forward_request_message")
	}
	applyThroughFrom(ctx, t, pool, 245)
	ins := `INSERT INTO send_queue (owner_id, mirror_host, mirror_session, mirror_window, stepup_at, after_since, body, chief_forward_dispatch, chief_forward_request_message)
		VALUES (1, 'host-bravo', 'agents', '', now(), 0, 'hi', $1, $2) RETURNING id`
	plain := scanID(ctx, t, pool, `INSERT INTO send_queue (owner_id, mirror_host, mirror_session, mirror_window, stepup_at, after_since, body)
		VALUES (1, 'host-bravo', 'agents', '', now(), 0, 'hi') RETURNING id`)
	var got *int64
	if err := pool.QueryRow(ctx, `SELECT chief_forward_request_message FROM send_queue WHERE id = $1`, plain).Scan(&got); err != nil || got != nil {
		t.Fatalf("a row written without it reads %v (%v), want NULL", got, err)
	}
	first := scanID(ctx, t, pool, ins, 7, 41)
	scanID(ctx, t, pool, ins, 7, nil) // a task forward
	scanID(ctx, t, pool, ins, 7, 42)  // another owner message
	scanID(ctx, t, pool, ins, 8, 41)  // another dispatch
	if _, err := pool.Exec(ctx, ins, nil, 43); err == nil || !strings.Contains(err.Error(), "send_queue_forward_request_is_forward") {
		t.Errorf("a request mark on a row that is no chief forward was not refused: %v", err)
	}
	if _, err := pool.Exec(ctx, ins, 7, 41); err == nil || !strings.Contains(err.Error(), "send_queue_one_request_forward") {
		t.Errorf("a second forward of message 41 to dispatch 7 was not refused: %v", err)
	}
	mustExec(ctx, t, pool, `UPDATE send_queue SET state = 'cancelled', finished_at = now(), detail = 'cancelled' WHERE id = $1`, first)
	scanID(ctx, t, pool, ins, 7, 41) // a cancelled one does not count
	for _, q := range asksRollbackSQL(t, "0245_send_queue_chief_forward_request.sql") {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("rollback %q: %v", q, err)
		}
	}
	if _, err := pool.Exec(ctx, `SELECT chief_forward_request_message FROM send_queue LIMIT 1`); err == nil {
		t.Error("after the rollback send_queue still has chief_forward_request_message")
	}
}
