package plugins

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
)

// MAY THE CHIEF JUDGE FOR THIS PLUGIN'S MESSAGES (docs/plugins.md
// #when-the-chief-judges): the owner's switch on a plugin's /plugins card, OFF
// until they turn it on. On, a message no exact identifier places may go to the
// session the chief judges is already on it (internal/api task_judged_route.go).
//
// 🔴 A PLUGIN CANNOT SWITCH IT ON FOR ITSELF, nor can an agent: a plugin's token
// acts as its owner, so this store takes the write only from the owner's
// signed-in browser, as auto-start does (autostartWriter).
//
// The setting is plugins.chief_judges_since (migration 0271); each change is
// audited too.

// The audit actions of the switch.
const (
	ActionChiefJudgesOn  = "plugin.chief_judges.on"
	ActionChiefJudgesOff = "plugin.chief_judges.off"
)

// ErrChiefJudgesDoor: a write of the switch from anything but its owner's
// signed-in browser.
var ErrChiefJudgesDoor = errors.New("plugins: only the owner, signed in, can let the chief choose sessions for a plugin")

// chiefJudgesOf selects since when the chief may judge for plugin $1, a live
// messages plugin of the principal's, a person's: NULL while it may not.
const chiefJudgesOf = `SELECT p.chief_judges_since FROM plugins p JOIN users u ON u.id = p.owner_id
	WHERE p.id = $1 AND p.revoked_at IS NULL AND u.kind <> 'team' AND '` + string(CapMessages) + `' = ANY (p.capabilities)
	  AND p.` + ownedByPrincipal

// ChiefJudgesSince is since when the chief may judge the session of plugin
// pluginID's messages, as ctx's principal reads it: the zero time, off, for a
// plugin that is revoked, not the principal's, a team's, without messages, or not
// switched on.
func (s *PGStore) ChiefJudgesSince(ctx context.Context, pluginID int64) (time.Time, error) {
	var since *time.Time
	err := s.pool.QueryRow(ctx, chiefJudgesOf, pluginID).Scan(&since)
	if errors.Is(err, pgx.ErrNoRows) || since == nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = nil
		}
		return time.Time{}, err
	}
	return *since, err
}

// SetChiefJudges turns the switch on or off for the principal's live plugin
// pluginID, reporting whether that changed it. ErrNotFound for a plugin that is
// revoked, not the principal's, a team's or without messages;
// ErrChiefJudgesDoor from any door but the owner's signed-in browser.
func (s *PGStore) SetChiefJudges(ctx context.Context, pluginID int64, on bool) (changed bool, err error) {
	if p, ok := authz.From(ctx); !ok || p.UserID <= 0 || p.Via != authz.ViaSession {
		return false, ErrChiefJudgesDoor
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		// The row lock first: what a press that got there before wrote is on the
		// row this one then reads (TestAnOffThatRacesAnOnIsNotLost).
		var since *time.Time
		err := tx.QueryRow(ctx, chiefJudgesOf+` FOR UPDATE OF p`, pluginID).Scan(&since)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || (since != nil) == on {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE plugins SET chief_judges_since = CASE WHEN $2 THEN clock_timestamp() END
			WHERE id = $1 AND `+ownedByPrincipal, pluginID, on); err != nil {
			return err
		}
		changed = true
		action := ActionChiefJudgesOff
		if on {
			action = ActionChiefJudgesOn
		}
		return audit(ctx, tx, action, Object(pluginID), nil)
	})
	return changed, err
}
