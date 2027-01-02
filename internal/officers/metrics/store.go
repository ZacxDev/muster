package metrics

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Querier is the database a PGStore reads (a *pgxpool.Pool). ctx must act as
// the officer's owner: every table read here is under the owner's row-level
// security.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// PGStore is Store over the database.
type PGStore struct{ Q Querier }

var _ Store = PGStore{}

// Units is Store.Units (snapshotUnitsSQLV1).
func (s PGStore) Units(ctx context.Context, owner int64, officer string, from, to time.Time) ([]Unit, error) {
	rows, err := s.Q.Query(ctx, snapshotUnitsSQLV1, owner, officer, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Unit, error) {
		var u Unit
		err := r.Scan(&u.DraftID, &u.Venue, &u.SentAt, &u.Measurable)
		return u, err
	})
}

// Observations is Store.Observations (snapshotObservationsSQLV1).
func (s PGStore) Observations(ctx context.Context, owner int64, from, to time.Time) ([]Snapshot, error) {
	rows, err := s.Q.Query(ctx, snapshotObservationsSQLV1, owner, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Snapshot, error) {
		var sn Snapshot
		var raw []byte
		if err := r.Scan(&sn.DraftID, &sn.Venue, &sn.ObservedAt, &raw); err != nil {
			return Snapshot{}, err
		}
		if err := json.Unmarshal(raw, &sn.Counters); err != nil {
			return Snapshot{}, err
		}
		return sn, nil
	})
}

// FirstAnswered is Store.FirstAnswered.
func (s PGStore) FirstAnswered(ctx context.Context, owner int64, officer string) (time.Time, bool, error) {
	var at *time.Time
	err := s.Q.QueryRow(ctx, `SELECT min(m.sent_at) FROM plugin_post_metrics m
		 WHERE m.owner_id = $1 AND m.officer = $2 AND m.state = 'answered'`, owner, officer).Scan(&at)
	if err != nil || at == nil {
		return time.Time{}, false, err
	}
	return *at, true, nil
}

// Baseline is Store.Baseline: the NEWEST row stored for the metric.
func (s PGStore) Baseline(ctx context.Context, owner int64, officer, metric string) (Baseline, bool, error) {
	b := Baseline{Metric: metric}
	err := s.Q.QueryRow(ctx, `SELECT value, n, week_a, week_b, computed_at FROM officer_kpi_baselines
		 WHERE owner_id = $1 AND officer = $2 AND metric = $3 ORDER BY computed_at DESC, id DESC LIMIT 1`,
		owner, officer, metric).Scan(&b.Value, &b.N, &b.WeekA, &b.WeekB, &b.ComputedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Baseline{}, false, nil
	}
	if err != nil {
		return Baseline{}, false, err
	}
	return b, true, nil
}

// FreezeBaseline is Store.FreezeBaseline: an INSERT only when the officer
// has no baseline of the metric yet (officer_kpi_baselines is insert-only),
// then the newest stored row.
func (s PGStore) FreezeBaseline(ctx context.Context, owner int64, officer string, b Baseline) (Baseline, error) {
	if _, err := s.Q.Exec(ctx, `INSERT INTO officer_kpi_baselines (owner_id, officer, metric, week_a, week_b, value, n)
		SELECT $1, $2, $3, $4::date, $5::date, $6, $7
		 WHERE NOT EXISTS (SELECT 1 FROM officer_kpi_baselines WHERE owner_id = $1 AND officer = $2 AND metric = $3)
		ON CONFLICT (owner_id, officer, metric, week_a, week_b) DO NOTHING`, owner, officer, b.Metric, b.WeekA, b.WeekB, b.Value, b.N); err != nil {
		return Baseline{}, err
	}
	got, ok, err := s.Baseline(ctx, owner, officer, b.Metric)
	if err == nil && !ok {
		err = errors.New("the baseline was not stored")
	}
	return got, err
}

// InsertBaseline is Store.InsertBaseline: a NEW row (the re-baseline); the
// rows before it stay. A row of the same two weeks already stored (a
// concurrent or repeated reset) is kept as it is: ON CONFLICT DO NOTHING on
// officer_kpi_baselines_one_per_window, then the newest row is answered.
func (s PGStore) InsertBaseline(ctx context.Context, owner int64, officer string, b Baseline) (Baseline, error) {
	if _, err := s.Q.Exec(ctx, `INSERT INTO officer_kpi_baselines (owner_id, officer, metric, week_a, week_b, value, n)
		VALUES ($1, $2, $3, $4::date, $5::date, $6, $7)
		ON CONFLICT (owner_id, officer, metric, week_a, week_b) DO NOTHING`,
		owner, officer, b.Metric, b.WeekA, b.WeekB, b.Value, b.N); err != nil {
		return Baseline{}, err
	}
	got, ok, err := s.Baseline(ctx, owner, officer, b.Metric)
	if err == nil && !ok {
		err = errors.New("the baseline was not stored")
	}
	return got, err
}
