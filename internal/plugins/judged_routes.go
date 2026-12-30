package plugins

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// JUDGED TASK ROUTES (docs/plugins.md#when-the-chief-judges): a route of a
// TASK whose session the chief judged to be on that work, because no exact
// identifier named one (internal/api task_judged_route.go says when that is
// allowed, and checks the session).
//
// 🔴 THE JUDGEMENT IS RECORDED ON THE ROUTE'S OWN AUDIT ROW
// (session_route.routed, written in the transaction that makes the route:
// insertRouteTx): judged_why, the chief's reason, and task_event, the task
// event it was made on. audit_log is append-only and is already what decides
// "the chief acted on this event" (chiefActedOn) and which routes are a pull
// request's (OlderOpenPRRoutes), so no column repeats it.
//
// 🔴 AT MOST ONE PER TASK EVENT, HELD HERE. CreateTaskRouteFrom locks the event
// before it looks for an earlier judged route of it, so two calls cannot both
// pass: a guess that was declined or not answered is never followed by another.

var (
	// ErrNoTaskEvent: a judged route of a task whose chief was handed no event
	// for it.
	ErrNoTaskEvent = errors.New("plugins: no task event of this task was handed to this chief")
	// ErrJudgedOnce: the task's event already had its one judged route.
	ErrJudgedOnce = errors.New("plugins: this task event already had its one judged route")
)

// MaxJudgedWhyRunes bounds the chief's reason for a judged route.
const MaxJudgedWhyRunes = 300

// RouteDeclinedError is the error of a judged route its session handed back
// (DeclineRoute).
const RouteDeclinedError = "the session said this task is not its work"

// TaskRoute is one route of a task, with the judgement it was made by.
type TaskRoute struct {
	Route
	// Why is the chief's reason for the session it judged, "" for a route an
	// exact identifier decided; EventID the task event the judgement was on.
	Why     string
	EventID int64
}

// Judged reports whether the chief judged r's session.
func (r TaskRoute) Judged() bool { return r.Why != "" }

// Declined reports whether r's session handed the task back.
func (r Route) Declined() bool { return r.State == RouteFailed && r.Error == RouteDeclinedError }

// maxTaskRoutes bounds TaskRoutes.
const maxTaskRoutes = 200

// taskEventOfChief selects the newest task event of task $1 handed to chief $2
// of owner $3: not a notice muster routed around the chief (routed_to).
const taskEventOfChief = `SELECT id FROM plugin_messages WHERE task_id = $1 AND agent_id = $2 AND owner_id = $3
	AND routed_to IS NULL ORDER BY id DESC LIMIT 1`

// TaskRoutes is every route of task taskID the principal can see, newest first.
func (s *PGStore) TaskRoutes(ctx context.Context, taskID int64) ([]TaskRoute, error) {
	if taskID <= 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT r.*, coalesce(a.detail->>'judged_why', ''), coalesce((a.detail->>'task_event')::bigint, 0)
		FROM (SELECT `+routeCols+` FROM session_routes WHERE task_id = $1 ORDER BY id DESC LIMIT $2) r
		LEFT JOIN LATERAL (SELECT detail FROM audit_log WHERE user_id = r.owner_id AND at >= r.created_at
			AND action = 'session_route.routed' AND object = 'session_route:' || r.route_id ORDER BY at LIMIT 1) a ON true
		ORDER BY r.id DESC`, taskID, maxTaskRoutes)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (TaskRoute, error) {
		var t TaskRoute
		var st string
		err := row.Scan(append(routeDest(&t.Route, &st), &t.Why, &t.EventID)...)
		t.State = RouteState(st)
		return t, err
	})
}

// ChiefTaskEvent is the newest event of task taskID handed to chief chiefID of
// owner ownerID, 0 for none: what a judged route is made on.
func (s *PGStore) ChiefTaskEvent(ctx context.Context, chiefID, ownerID, taskID int64) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, taskEventOfChief, taskID, chiefID, ownerID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// lockUnjudgedEvent locks the event a judged route of task taskID is made on
// and returns it, or ErrNoTaskEvent, or ErrJudgedOnce when a judged route was
// already made on it.
func lockUnjudgedEvent(ctx context.Context, tx pgx.Tx, chiefID, ownerID, taskID int64) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, taskEventOfChief+` FOR UPDATE`, taskID, chiefID, ownerID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNoTaskEvent
	}
	if err != nil {
		return 0, err
	}
	var judged bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM session_routes r JOIN audit_log a
			ON a.user_id = r.owner_id AND a.at >= r.created_at AND a.action = 'session_route.routed'
			AND a.object = 'session_route:' || r.route_id
		WHERE r.task_id = $1 AND a.detail->>'task_event' = $2::bigint::text)`, taskID, id).Scan(&judged); err != nil {
		return 0, err
	}
	if judged {
		return 0, ErrJudgedOnce
	}
	return id, nil
}

// DeclineRoute ends task route routeID, still routed, as handed back by its
// session, with why in the session's words: failed (RouteDeclinedError), the
// words kept as its reply, owing the hand-back that puts the task in front of
// the owner (internal/api boardJudgedRoute). The same words again change
// nothing; any other route is ErrRouteClosed. The words stay inside muster, so
// they are screened without the deployment's deny words (answerDenyWords).
func (s *PGStore) DeclineRoute(ctx context.Context, routeID, why string) (Route, error) {
	why, err := ScreenDraft(why, nil)
	if err != nil {
		return Route{}, err
	}
	var r Route
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRoute(ctx, tx, routeID)
		if err != nil {
			return err
		}
		r = cur
		switch {
		case !cur.IsTask():
			return invalid("only a task can be handed back")
		case cur.Declined() && strings.TrimSpace(cur.ReplyBody) == strings.TrimSpace(why):
			return nil
		case cur.State != RouteRouted:
			return ErrRouteClosed
		}
		if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = 'failed', finished_at = now(), answered_at = now(),
			reply_body = $2, error = $3, handback = $3 WHERE route_id = $1 RETURNING `+routeCols, routeID, why, RouteDeclinedError)); err != nil {
			return err
		}
		return audit(ctx, tx, "session_route.declined", RouteObject(routeID), map[string]any{"task_id": cur.TaskID, "bytes": len(why)})
	})
	return r, err
}
