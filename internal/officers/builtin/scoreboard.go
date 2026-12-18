package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/officers/metrics"
)

// Scoreboard is owner's officer's progress scoreboard (internal/officers/
// metrics): the KPIs its TYPE's policy declares (policy.kpis), over the last
// weeks weeks. An officer whose type declares none has an empty scoreboard.
// ErrNotFound for an officer the owner does not have; an error wrapping
// metrics.ErrKPIs for a stored policy whose kpis do not pass metrics.KPIs
// (the doors refuse one, so only a fixture or a hand edit stores it).
//
// 🔴 ctx MUST ACT AS THE OFFICER'S OWNER: the posts, their reads and the
// baselines are under the owner's row-level security. The first read that
// finds two measured weeks stores the KPI's baseline (insert-only).
func (s *Store) Scoreboard(ctx context.Context, owner int64, officer string, weeks int, now time.Time) (metrics.Scoreboard, error) {
	var policy json.RawMessage
	err := s.pool.QueryRow(ctx, `SELECT t.policy FROM officer_defs d
		JOIN officer_types t ON t.owner_id = d.owner_id AND t.key = d.type_key
		WHERE d.owner_id = $1 AND d.officer = $2`, owner, officer).Scan(&policy)
	if errors.Is(err, pgx.ErrNoRows) {
		return metrics.Scoreboard{}, ErrNotFound
	}
	if err != nil {
		return metrics.Scoreboard{}, err
	}
	kpis, err := metrics.KPIs(policy)
	if err != nil {
		return metrics.Scoreboard{}, err
	}
	return metrics.Read(ctx, metrics.PGStore{Q: s.pool}, owner, officer, kpis, weeks, now)
}
