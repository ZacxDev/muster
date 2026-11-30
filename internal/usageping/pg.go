package usageping

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
)

// PG is muster-server's Store: the one usage_ping row (migration 0200).
//
// It reads and writes as authz.System: the row is the server's, owned by no
// user, under forced row-level security that admits the system scope only.
type PG struct{ pool *pgxpool.Pool }

// NewPG is Store over pool.
func NewPG(pool *pgxpool.Pool) *PG { return &PG{pool: pool} }

// Load implements Store. The first call on a database writes its install id;
// two servers starting at once on one database keep the same one (the
// INSERT's ON CONFLICT, then one read).
func (p *PG) Load(ctx context.Context) (State, error) {
	sctx := authz.System(ctx)
	if _, err := p.pool.Exec(sctx, `INSERT INTO usage_ping (singleton, install_id) VALUES (true, $1) ON CONFLICT DO NOTHING`,
		NewInstallID()); err != nil {
		return State{}, err
	}
	var st State
	var last *time.Time
	if err := p.pool.QueryRow(sctx, `SELECT install_id, last_sent_at FROM usage_ping WHERE singleton`).Scan(&st.InstallID, &last); err != nil {
		return State{}, err
	}
	if last != nil {
		st.LastSent = *last
	}
	return st, nil
}

// MarkSent implements Store.
func (p *PG) MarkSent(ctx context.Context, t time.Time) error {
	_, err := p.pool.Exec(authz.System(ctx), `UPDATE usage_ping SET last_sent_at = $1 WHERE singleton`, t)
	return err
}
