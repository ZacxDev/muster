package plugins

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// JUDGED ROUTES (docs/plugins.md#when-the-chief-judges): a route of a TASK, or
// of a MESSAGE of a plugin whose owner allowed it (chief_judges.go), whose
// session the chief judged to be on that work, because no exact identifier
// named one (internal/api task_judged_route.go says when that is allowed, and
// checks the session).
//
// 🔴 THE JUDGEMENT IS RECORDED ON THE ROUTE'S OWN AUDIT ROW
// (session_route.routed, written in the transaction that makes the route:
// insertRouteTx): judged_why, the chief's reason, and, for a task, task_event,
// the task event it was made on (a message is its own event). audit_log is append-only and is already what decides
// "the chief acted on this event" (chiefActedOn) and which routes are a pull
// request's (OlderOpenPRRoutes), so no column repeats it.
//
// 🔴 AT MOST ONE PER TASK EVENT, AND ONE PER MESSAGE, HELD HERE.
// CreateTaskRouteFrom and CreateRouteFrom lock the event or message before they
// look for an earlier judged route of it, so two calls cannot both pass: a guess
// that was declined or not answered is never followed by another.

var (
	// ErrNoTaskEvent: a judged route of a task whose chief was handed no event
	// for it.
	ErrNoTaskEvent = errors.New("plugins: no task event of this task was handed to this chief")
	// ErrJudgedOnce: the task's event, or the message, already had its one
	// judged route.
	ErrJudgedOnce = errors.New("plugins: this task event or message already had its one judged route")
)

// MaxJudgedWhyRunes bounds the chief's reason for a judged route.
const MaxJudgedWhyRunes = 300

// RouteDeclinedError and RouteMessageDeclinedError are the error of a task's and
// of a judged message's route its session handed back (DeclineRoute).
const (
	RouteDeclinedError        = "the session said this task is not its work"
	RouteMessageDeclinedError = "the session said this message is not about its work"
)

// JudgedRoute is one route of a task or a message, with the judgement it was
// made by.
type JudgedRoute struct {
	Route
	// Why is the chief's reason for the session it judged, "" for a route an
	// exact identifier decided; EventID the task event the judgement was on (0
	// for a message's).
	Why     string
	EventID int64
}

// Judged reports whether the chief judged r's session.
func (r JudgedRoute) Judged() bool { return r.Why != "" }

// Declined reports whether r's session handed its task or message back.
func (r Route) Declined() bool {
	return r.State == RouteFailed && (r.Error == RouteDeclinedError || r.Error == RouteMessageDeclinedError)
}

// maxItemRoutes bounds TaskRoutes and MessageRoutes.
const maxItemRoutes = 200

// routedAudit joins route r's own session_route.routed audit row as a.
const routedAudit = `audit_log WHERE user_id = r.owner_id AND at >= r.created_at
			AND action = 'session_route.routed' AND object = 'session_route:' || r.route_id`

// taskEventOfChief selects the newest task event of task $1 handed to chief $2
// of owner $3: not a notice muster routed around the chief (routed_to).
const taskEventOfChief = `SELECT id FROM plugin_messages WHERE task_id = $1 AND agent_id = $2 AND owner_id = $3
	AND routed_to IS NULL ORDER BY id DESC LIMIT 1`

// TaskRoutes is every route of task taskID the principal can see, newest first.
func (s *PGStore) TaskRoutes(ctx context.Context, taskID int64) ([]JudgedRoute, error) {
	return s.itemRoutes(ctx, "task_id", taskID)
}

// MessageRoutes is TaskRoutes for plugin message messageID.
func (s *PGStore) MessageRoutes(ctx context.Context, messageID int64) ([]JudgedRoute, error) {
	return s.itemRoutes(ctx, "plugin_message_id", messageID)
}

// itemRoutes is the routes whose column col is id, newest first.
func (s *PGStore) itemRoutes(ctx context.Context, col string, id int64) ([]JudgedRoute, error) {
	if id <= 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT r.*, coalesce(a.detail->>'judged_why', ''), coalesce((a.detail->>'task_event')::bigint, 0)
		FROM (SELECT `+routeCols+` FROM session_routes WHERE `+col+` = $1 ORDER BY id DESC LIMIT $2) r
		LEFT JOIN LATERAL (SELECT detail FROM `+routedAudit+` ORDER BY at LIMIT 1) a ON true
		ORDER BY r.id DESC`, id, maxItemRoutes)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (JudgedRoute, error) {
		var t JudgedRoute
		var st string
		err := row.Scan(append(routeDest(&t.Route, &st), &t.Why, &t.EventID)...)
		if t.State = RouteState(st); t.ByConversation {
			t.Why = "" // StraightJudgedWhy
		}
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

// unjudgedMessage is ErrJudgedOnce when message messageID, which the caller
// holds locked, already had its one judged route.
func unjudgedMessage(ctx context.Context, tx pgx.Tx, messageID int64) error {
	var judged bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM session_routes r
		WHERE r.plugin_message_id = $1 AND `+routeJudged+`)`, messageID).Scan(&judged); err != nil {
		return err
	}
	if judged {
		return ErrJudgedOnce
	}
	return nil
}

// StraightJudgedWhy is the judged_why a straight route's audit row carries (Route.ByConversation).
// 🔴 FOR A SERVER FROM BEFORE 0277, WHICH KNOWS NO SUCH ROUTE: after a rollback it takes the
// session for a judged one, and so holds its answer for the owner, an allowlisted sender's too,
// and lets the session hand the message back. This server never reads it as a judgement.
const StraightJudgedWhy = "muster: the message continues a conversation this session has"

// routeJudged is whether the chief judged the session of session_routes row r.
const routeJudged = `NOT r.by_conversation AND EXISTS (SELECT 1 FROM ` + routedAudit + ` AND detail->>'judged_why' <> '')`

// NoAnswerSettle, after SettledByMuster, opens the settle reason of a message its session says needs no answer.
const NoAnswerSettle = "the session it was with says it needs no answer: "

// MayNeedNoAnswer reports whether r's session may end it as needing no answer
// (FinishWithoutAnswer): r carries a message whose sender its answer would reach.
func (r Route) MayNeedNoAnswer() bool {
	return r.MessageID != 0 && !r.AnswersToChief() && !r.IsPRReview()
}

// FinishWithoutAnswer ends the route routeID of a message whose session says it needs no
// answer ("thanks"), still routed, with why in the session's words: the message is settled
// with that reason, nothing is sent and nobody is handed anything. The route ends relayed,
// so the conversation stays that session's. The same words again change nothing; any other
// ended route is ErrRouteClosed. Not for a route whose answer goes to the chief, nor a
// review.
func (s *PGStore) FinishWithoutAnswer(ctx context.Context, routeID, why string) (Route, error) {
	why, err := ScreenDraft(why, nil)
	if err != nil {
		return Route{}, err
	}
	var r Route
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRouteMessageFirst(ctx, tx, routeID)
		if err != nil {
			return err
		}
		r = cur
		switch {
		case !cur.MayNeedNoAnswer():
			return invalid("only a message whose sender could be answered can need no answer")
		case cur.State == RouteRelayed && cur.DraftID == nil && strings.TrimSpace(cur.ReplyBody) == strings.TrimSpace(why):
			return nil
		case cur.State != RouteRouted:
			return ErrRouteClosed
		}
		if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = 'relayed', finished_at = now(), answered_at = now(),
			reply_body = $2 WHERE route_id = $1 RETURNING `+routeCols, routeID, why)); err != nil {
			return err
		}
		if err := audit(ctx, tx, "session_route.no_answer", RouteObject(routeID), map[string]any{"message_id": cur.MessageID, "bytes": len(why)}); err != nil {
			return err
		}
		return settleByMusterTx(ctx, tx, cur.MessageID, SettledByMuster+NoAnswerSettle+why, map[string]any{"route_id": routeID})
	})
	return r, err
}

// DeclineRoute ends the route routeID of a task, or of a message the chief
// JUDGED to be the session's or that went there by its conversation, still routed, as handed back by its session, with
// why in the session's words: failed (RouteDeclinedError,
// RouteMessageDeclinedError), the words kept as its reply, owing the hand-back
// that puts a task in front of the owner (internal/api boardJudgedRoute) and
// gives a message back to the chief. The same words again change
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
		declined, item, id := RouteDeclinedError, "task_id", cur.TaskID
		if !cur.IsTask() {
			judged := false
			if cur.MessageID > 0 {
				if err := tx.QueryRow(ctx, `SELECT r.by_conversation OR (`+routeJudged+`) FROM session_routes r WHERE r.route_id = $1`, routeID).Scan(&judged); err != nil {
					return err
				}
			}
			if !judged {
				return invalid("only a task, or a message whose block says how, can be handed back")
			}
			declined, item, id = RouteMessageDeclinedError, "message_id", cur.MessageID
		}
		switch {
		case cur.Declined() && strings.TrimSpace(cur.ReplyBody) == strings.TrimSpace(why):
			return nil
		case cur.State != RouteRouted:
			return ErrRouteClosed
		}
		if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = 'failed', finished_at = now(), answered_at = now(),
			reply_body = $2, error = $3, handback = $3 WHERE route_id = $1 RETURNING `+routeCols, routeID, why, declined)); err != nil {
			return err
		}
		return audit(ctx, tx, "session_route.declined", RouteObject(routeID), map[string]any{item: id, "bytes": len(why)})
	})
	return r, err
}
