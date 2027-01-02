package plugins

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
)

// TaskCardReturnWindow is how long after it expired a task's card may still come back
// (LapsedTaskCards). Cards filed before they stayed open expired after a day, so this
// is for those, and for the few filed while the task was with somebody.
//
// A month: work assigned within it is still likely to be wanted, and the owner was
// never told its card had gone. Older than that, a card is more likely noise than
// news; the task itself is still on the board.
const TaskCardReturnWindow = 30 * 24 * time.Hour

// LapsedTaskCard is an assigned task left with only an expired card.
type LapsedTaskCard struct{ Owner, AskID, TaskID int64 }

// assignedEvent is whether task a.task_id was handed over as assigned to a's owner.
const assignedEvent = `EXISTS (SELECT 1 FROM plugin_messages m WHERE m.task_id = a.task_id AND m.owner_id = a.owner_id AND m.subject = 'task assigned')`

// TaskAssigned reports whether a plugin handed the principal's task taskID over as
// assigned to them: the tasks whose card stays open.
func (s *PGStore) TaskAssigned(ctx context.Context, taskID int64) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_messages m WHERE m.task_id = $1
		AND m.owner_id = nullif(current_setting('muster.uid', true), '')::bigint AND m.subject = 'task assigned')`, taskID).Scan(&ok)
	return ok, err
}

// nothingSince is whether card a (owner_id, id, task_id, created_at) was about a task
// assigned to its owner, and nothing has come of it since: no ask about the task is open,
// the owner never dismissed one nor answered one since, and no session or agent has had
// the task since. THE one rule for a task left with nothing (LapsedTaskCards,
// LapsedTaskStarts).
//
// 🔴 A START CARD NAMES ITS TASK ONLY ON ITS HOLD (detail.task_id), never on the ask: an
// ask's task_id makes its answer one agent_dispatch trusts (attention.New.TaskID).
const nothingSince = assignedEvent + `
		  AND NOT EXISTS (SELECT 1 FROM attention_asks o WHERE o.task_id = a.task_id AND o.owner_id = a.owner_id AND (
		        (o.status = 'open' AND o.expires_at > now())
		     OR (o.status = 'cancelled' AND coalesce(o.cancelled_by, 'owner') = 'owner')
		     OR (o.status = 'cancelled' AND o.id > a.id)
		     OR (o.status = 'answered' AND o.system_asker AND o.answer = 'Dismiss')
		     OR (o.status IN ('answered', 'answered_in_session') AND o.resolved_at >= a.created_at)))
		  AND NOT EXISTS (SELECT 1 FROM audit_log l WHERE l.user_id = a.owner_id AND l.action = '` + ActionChiefDispatchAgent + `'
		        AND l.object = 'note:' || a.task_id AND l.at >= a.created_at)
		  AND NOT EXISTS (SELECT 1 FROM agents g WHERE g.note_id = a.task_id AND g.created_at >= a.created_at)
		  AND NOT EXISTS (SELECT 1 FROM host_dispatches h WHERE h.task_id = a.task_id AND h.created_at >= a.created_at)
		  AND NOT EXISTS (SELECT 1 FROM session_routes r WHERE r.task_id = a.task_id AND r.created_at >= a.created_at
		        AND (r.` + openRouteStates + ` OR (r.state = 'relayed' AND r.error = '')))
		  AND NOT EXISTS (SELECT 1 FROM audit_log h JOIN attention_asks o ON o.owner_id = h.user_id AND o.id::text = h.detail->>'ask_id'
		        WHERE h.user_id = a.owner_id AND h.action = '` + ActionDispatchHeld + `' AND h.detail->>'task_id' = a.task_id::text AND o.id > a.id
		          AND ((o.status = 'open' AND o.expires_at > now()) OR (o.status = 'cancelled' AND coalesce(o.cancelled_by, 'owner') = 'owner')
		            OR o.status IN ('answered', 'answered_in_session')))`

// LapsedTaskCards is every owner's assigned, unfinished task whose newest "needs you"
// card expired within TaskCardReturnWindow with nothing having come of it, newest
// first, at most limit. Under the system scope (internal/authz's ledger names it): each
// is then judged, and reopened, as its owner.
//
// 🔴 WHICH ASKS ARE SUCH CARDS is read from the routing row written with each one (the
// link migration 0032 backfilled by), never from the question's words: a mention's ask
// and an auto-start's Stop ask have none.
//
// 🔴 WHAT THE OWNER LET GO STAYS GONE: a task on which they ever dismissed an ask, or
// answered one since this card, is not listed; nor is one a session or an agent has
// had since.
func (s *PGStore) LapsedTaskCards(ctx context.Context, limit int) ([]LapsedTaskCard, error) {
	rows, err := s.pool.Query(authz.System(ctx), `SELECT owner_id, id, task_id FROM (
		SELECT DISTINCT ON (a.task_id) a.owner_id, a.id, a.task_id, a.created_at
		  FROM attention_asks a JOIN notes n ON n.id = a.task_id AND n.owner_id = a.owner_id
		 WHERE a.status = 'expired' AND a.kind = 'ask' AND a.resolved_at > now() - make_interval(secs => $1)
		   AND n.deleted_at IS NULL AND n.status <> 'complete'
		   AND EXISTS (SELECT 1 FROM audit_log l WHERE l.user_id = a.owner_id AND l.action = '`+ActionTaskRouted+`'
		         AND l.object = 'note:' || a.task_id AND l.detail->>'tool' IN ('task_route_attention', 'owner_start_card')
		         AND l.at BETWEEN a.created_at AND a.created_at + interval '5 seconds')
		 ORDER BY a.task_id, a.id DESC) a
		WHERE `+nothingSince+`
		ORDER BY id DESC LIMIT $2`, TaskCardReturnWindow.Seconds(), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (c LapsedTaskCard, err error) {
		return c, row.Scan(&c.Owner, &c.AskID, &c.TaskID)
	})
}

// LapsedTaskStarts is every owner's assigned, unfinished task whose newest card asking
// to approve a start on it lapsed unanswered (CardHoldTTL) within TaskCardReturnWindow
// and left it with nothing, newest first, at most limit; AskID is that card. Each task is
// then put in front of its owner, as that owner.
//
// 🔴 READ FROM THE RECORD, NOT DONE AS THE CARD IS WITHDRAWN: a server that stopped
// between the two, or was down when the card lapsed, still brings the task back.
func (s *PGStore) LapsedTaskStarts(ctx context.Context, limit int) ([]LapsedTaskCard, error) {
	return s.lapsedTaskStarts(ctx, 0, 0, limit)
}

// LapsedStartReturns is whether the principal's task taskID is one LapsedTaskStarts names,
// by its card askID: what the chief and the owner are told as that card is withdrawn.
//
// 🔴 THE SAME QUERY, so nobody is told a task comes back that the sweep then leaves.
func (s *PGStore) LapsedStartReturns(ctx context.Context, askID, taskID int64) (bool, error) {
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 || taskID <= 0 {
		return false, nil
	}
	found, err := s.lapsedTaskStarts(ctx, p.UserID, taskID, 1)
	return err == nil && len(found) == 1 && found[0].AskID == askID, err
}

// lapsedTaskStarts is LapsedTaskStarts, for task taskID of owner alone when it is not 0.
// Under the system scope (internal/authz's ledger names it): ids only.
func (s *PGStore) lapsedTaskStarts(ctx context.Context, owner, taskID int64, limit int) ([]LapsedTaskCard, error) {
	rows, err := s.pool.Query(authz.System(ctx), `SELECT owner_id, id, task_id FROM (
		SELECT DISTINCT ON (n.id) c.owner_id, c.id, n.id AS task_id, c.created_at, c.status, c.cancelled_by, h.object, h.at
		  FROM audit_log h
		  JOIN attention_asks c ON c.owner_id = h.user_id AND c.id::text = h.detail->>'ask_id'
		  JOIN notes n ON n.id::text = h.detail->>'task_id' AND n.owner_id = h.user_id
		 WHERE h.action = '`+ActionDispatchHeld+`' AND h.detail->>'door' = '`+CardHoldDoor+`' AND h.at > now() - make_interval(secs => $1)
		   AND n.deleted_at IS NULL AND n.status <> 'complete'
		   AND ($4::bigint = 0 OR (n.id = $4 AND n.owner_id = $5))
		 ORDER BY n.id, h.id DESC) a
		WHERE a.at + make_interval(secs => $3) <= now()
		  AND (a.status = 'expired' OR (a.status = 'cancelled' AND a.cancelled_by = 'system'))
		  AND NOT EXISTS (SELECT 1 FROM audit_log r WHERE r.user_id = a.owner_id AND r.action = '`+ActionChiefDispatch+`'
		        AND r.detail->>'`+DetailHeld+`' = a.object)
		  AND `+nothingSince+`
		ORDER BY id DESC LIMIT $2`, TaskCardReturnWindow.Seconds(), limit, CardHoldTTL.Seconds(), taskID, owner)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (c LapsedTaskCard, err error) {
		return c, row.Scan(&c.Owner, &c.AskID, &c.TaskID)
	})
}
