package plugins

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// PlacedWork is one piece of work the chief put in a session and that is not
// over, as PlacedWork lists it.
type PlacedWork struct {
	RouteID int64
	// TaskID is the task, 0 for a request of the owner's the chief passed on.
	TaskID                int64
	TargetKind, TargetKey string
	// Unsent: the session has not been given it yet (its paste is still queued).
	Unsent bool
	// Answered: the session answered, so the task is its own now
	// (internal/api sessionsThatTook).
	Answered bool
	// Since is when it was put there, or answered.
	Since time.Time
}

// PlacedWork is ownerID's tasks and requests their chief put in a session and
// that are not over:
//
//   - a live task, not at review or complete, by its LATEST route: open, or
//     answered by a session that has not let the task go since (the claim rule of
//     internal/api's taskLinkDropped). A route that failed, was handed back or
//     ran out put the task back with its owner;
//   - a request of the owner's (Route.IsRequest) still waiting for its answer.
//
// A plugin message is never one (it is no task), nor a call invite, nor a
// request one of the owner's own sessions sent. No text of a route is read. One
// query, whatever the number.
func (s *PGStore) PlacedWork(ctx context.Context, ownerID int64) ([]PlacedWork, error) {
	rows, err := s.pool.Query(ctx, `
		WITH latest AS (
			SELECT DISTINCT ON (task_id) id, task_id, target_kind, target_key, send_queue_id, state, created_at, answered_at
			  FROM session_routes WHERE owner_id = $1 AND task_id IS NOT NULL ORDER BY task_id, id DESC
		), placed AS (
			SELECT l.* FROM latest l JOIN notes n ON n.id = l.task_id AND n.owner_id = $1
			  LEFT JOIN task_sessions ts ON ts.note_id = l.task_id AND ts.session_id = l.target_key
			 WHERE n.deleted_at IS NULL AND n.status NOT IN ('ready_for_review', 'complete')
			   AND (l.state = 'routed' OR (l.state IN ('answered', 'relayed') AND NOT coalesce(ts.claimed_at IS NULL
			        AND (ts.upstream_released_rev <> '' OR (ts.claim_host <> '' AND ts.claimed_by = '')), false)))
			UNION ALL
			SELECT id, NULL, target_kind, target_key, send_queue_id, state, created_at, answered_at FROM session_routes
			 WHERE owner_id = $1 AND state = 'routed' AND request_message_id IS NOT NULL AND call_invite_id IS NULL
		)
		SELECT p.id, coalesce(p.task_id, 0), p.target_kind, p.target_key, coalesce(q.state IN ('queued', 'sending'), false),
		       p.state <> 'routed', coalesce(p.answered_at, p.created_at)
		  FROM placed p LEFT JOIN send_queue q ON q.id = p.send_queue_id ORDER BY p.id`, ownerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PlacedWork, error) {
		var p PlacedWork
		err := row.Scan(&p.RouteID, &p.TaskID, &p.TargetKind, &p.TargetKey, &p.Unsent, &p.Answered, &p.Since)
		return p, err
	})
}
