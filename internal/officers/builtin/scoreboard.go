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
	kpis, err := s.officerKPIs(ctx, owner, officer)
	if err != nil {
		return metrics.Scoreboard{}, err
	}
	return metrics.Read(ctx, metrics.PGStore{Q: s.pool}, owner, officer, kpis, weeks, now)
}

// Rebaseline is the owner's explicit re-baseline of owner's officer's KPIs
// (metrics.Rebaseline): a NEW baseline row per KPI from the next two
// qualifying weeks after its current one; the old rows stay. Errors as
// Scoreboard's; ctx must act as the owner.
func (s *Store) Rebaseline(ctx context.Context, owner int64, officer string, now time.Time) ([]metrics.Reset, error) {
	kpis, err := s.officerKPIs(ctx, owner, officer)
	if err != nil {
		return nil, err
	}
	return metrics.Rebaseline(ctx, metrics.PGStore{Q: s.pool}, owner, officer, kpis, now)
}

// officerKPIs is owner's officer's type's policy.kpis (metrics.KPIs).
func (s *Store) officerKPIs(ctx context.Context, owner int64, officer string) ([]metrics.Metric, error) {
	var policy json.RawMessage
	err := s.pool.QueryRow(ctx, `SELECT t.policy FROM officer_defs d
		JOIN officer_types t ON t.owner_id = d.owner_id AND t.key = d.type_key
		WHERE d.owner_id = $1 AND d.officer = $2`, owner, officer).Scan(&policy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return metrics.KPIs(policy)
}
