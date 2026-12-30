package plugins

import (
	"context"
	"errors"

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
// ⚠ THE SETTING IS ITS NEWEST AUDIT ROW, not a column: audit_log is append-only,
// is never pruned, and already decides what the chief did and which routes were
// judged (judged_routes.go). No row reads as off.

// The audit actions of the switch: the newest of the two on a plugin is its state.
const (
	ActionChiefJudgesOn  = "plugin.chief_judges.on"
	ActionChiefJudgesOff = "plugin.chief_judges.off"
)

// ErrChiefJudgesDoor: a write of the switch from anything but its owner's
// signed-in browser.
var ErrChiefJudgesDoor = errors.New("plugins: only the owner, signed in, can let the chief choose sessions for a plugin")

// chiefJudgesOf selects whether the chief may judge for plugin $1: a live
// messages plugin of the principal's, a person's, whose newest switch row is on.
const chiefJudgesOf = `SELECT coalesce((SELECT a.action = '` + ActionChiefJudgesOn + `' FROM audit_log a
		WHERE a.user_id = p.owner_id AND a.at >= p.created_at AND a.object = 'plugin:' || p.id
		  AND a.action IN ('` + ActionChiefJudgesOn + `', '` + ActionChiefJudgesOff + `') ORDER BY a.at DESC, a.id DESC LIMIT 1), false)
	FROM plugins p JOIN users u ON u.id = p.owner_id
	WHERE p.id = $1 AND p.revoked_at IS NULL AND u.kind <> 'team' AND '` + string(CapMessages) + `' = ANY (p.capabilities)
	  AND p.` + ownedByPrincipal

// ChiefJudges reports whether the chief may judge the session of plugin
// pluginID's messages, as ctx's principal reads it: false for a plugin that is
// revoked, not the principal's, a team's, without messages, or never switched on.
func (s *PGStore) ChiefJudges(ctx context.Context, pluginID int64) (bool, error) {
	var on bool
	err := s.pool.QueryRow(ctx, chiefJudgesOf, pluginID).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return on, err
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
		var was bool
		err := tx.QueryRow(ctx, chiefJudgesOf+` FOR UPDATE OF p`, pluginID).Scan(&was)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || was == on {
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
