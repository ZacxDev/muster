package plugins

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
)

// ReserveWake takes a slot for sleeping agent agentID of ctx's principal: it
// moves the row to `provisioning`, the status the live cap counts, so the wake
// holds its slot from this commit on (agents.PGStore.BeginWake's write, under
// the slots' lock).
//
// 🔴 UNDER THE RESERVATIONS' OWN LOCK (inChiefDispatchLock) AND ON THEIR OWN
// COUNT (laneBudget): a wake and a start cannot both take the last slot. The
// agent counts in the lane of the start that made it, as it does while it runs;
// one nobody's chief started counts nowhere and always gets its wake.
//
// full, with the budget it was decided on, when every slot of its lane is
// taken; nothing is written then. taken false and full nil: it does not sleep
// (another replica woke it, a person started or deleted it).
func (s *PGStore) ReserveWake(ctx context.Context, agentID int64) (taken bool, full *ChiefBudget, err error) {
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return false, nil, errors.New("plugins: waking an agent needs a user principal")
	}
	err = s.inChiefDispatchLock(ctx, p.UserID, func(tx pgx.Tx) error {
		taken, full = false, nil // the lock's wait may run this more than once
		var lane string
		err := tx.QueryRow(ctx, `
			SELECT coalesce((SELECT `+laneSQL("q")+` FROM audit_log q
			                  WHERE q.action = $1 AND q.user_id = $3 AND q.object = l.object AND q.id < l.id
			                  ORDER BY q.id DESC LIMIT 1), '`+LaneChief+`')
			  FROM audit_log l
			 WHERE l.action = $2 AND l.user_id = $3 AND (l.detail->>'agent_id')::bigint = $4
			 ORDER BY l.id DESC LIMIT 1`, ActionChiefDispatch, ActionChiefDispatchAgent, p.UserID, agentID).Scan(&lane)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			b, err := s.laneBudget(ctx, tx, p.UserID, lane)
			if err != nil {
				return err
			}
			if b.LiveFull() {
				full = &b
				return nil
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE agents SET status = 'provisioning', updated_at = now()
			WHERE id = $1 AND owner_id = $2 AND status = 'stopped' AND asleep_at IS NOT NULL`, agentID, p.UserID)
		if err != nil {
			return err
		}
		taken = tag.RowsAffected() == 1
		return nil
	})
	return taken, full, err
}
