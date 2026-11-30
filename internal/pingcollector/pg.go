package pingcollector

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/usageping"
)

// Schema is the collector's whole database: one table, created at start
// (EnsureSchema). Its own database, not muster's: it shares no migration.
//
// 🔴 NO COLUMN FOR THE REQUEST: no address, user agent or header. The
// columns are the payload's fields, the day, and when that day's row was
// last written.
const Schema = `CREATE TABLE IF NOT EXISTS usage_pings (
    install_id TEXT        NOT NULL CHECK (install_id ~ '^[0-9a-f]{32}$'),
    kind       TEXT        NOT NULL CHECK (kind IN ('server', 'mirror')),
    day        DATE        NOT NULL,
    version    TEXT        NOT NULL,
    deploy     TEXT        NOT NULL,
    os         TEXT        NOT NULL,
    arch       TEXT        NOT NULL,
    hosts      TEXT        NOT NULL DEFAULT '',
    agents     TEXT        NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (install_id, kind, day)
);
CREATE INDEX IF NOT EXISTS usage_pings_day ON usage_pings (day);`

// PG is Store on Postgres.
type PG struct{ pool *pgxpool.Pool }

// NewPG is Store over pool.
func NewPG(pool *pgxpool.Pool) *PG { return &PG{pool: pool} }

// EnsureSchema creates the table when it is missing.
func (p *PG) EnsureSchema(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, Schema)
	return err
}

// Upsert implements Store.
func (p *PG) Upsert(ctx context.Context, d time.Time, pl usageping.Payload, seen time.Time) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO usage_pings (install_id, kind, day, version, deploy, os, arch, hosts, agents, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (install_id, kind, day) DO UPDATE SET version = EXCLUDED.version, deploy = EXCLUDED.deploy,
			os = EXCLUDED.os, arch = EXCLUDED.arch, hosts = EXCLUDED.hosts, agents = EXCLUDED.agents, updated_at = EXCLUDED.updated_at`,
		pl.InstallID, pl.Kind, d.Format(time.DateOnly), pl.Version, pl.Deploy, pl.OS, pl.Arch, pl.Hosts, pl.Agents, seen)
	return err
}

// Prune implements Store.
func (p *PG) Prune(ctx context.Context, before time.Time) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM usage_pings WHERE day < $1`, before.Format(time.DateOnly))
	return err
}

// Stats implements Store.
func (p *PG) Stats(ctx context.Context, from, to time.Time) (Stats, error) {
	st := Stats{From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Installs: map[string]int{}}
	f, t := st.From, st.To
	rows, err := p.pool.Query(ctx, `SELECT kind, count(DISTINCT install_id) FROM usage_pings WHERE day BETWEEN $1 AND $2 GROUP BY kind`, f, t)
	if err != nil {
		return Stats{}, err
	}
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			rows.Close()
			return Stats{}, err
		}
		st.Installs[kind] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Stats{}, err
	}

	byDay := map[string]*Day{}
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		k := d.Format(time.DateOnly)
		st.Days = append(st.Days, Day{Day: k, ByVersion: map[string]map[string]int{}, ByDeploy: map[string]map[string]int{},
			Hosts: map[string]int{}, Agents: map[string]int{}})
	}
	for i := range st.Days {
		byDay[st.Days[i].Day] = &st.Days[i]
	}
	rows, err = p.pool.Query(ctx, `SELECT to_char(day, 'YYYY-MM-DD'), kind, version, deploy, hosts, agents
		FROM usage_pings WHERE day BETWEEN $1 AND $2`, f, t)
	if err != nil {
		return Stats{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var d, kind, version, deploy, hosts, agents string
		if err := rows.Scan(&d, &kind, &version, &deploy, &hosts, &agents); err != nil {
			return Stats{}, err
		}
		day := byDay[d]
		if day == nil {
			continue
		}
		bump := func(m map[string]map[string]int, k string) {
			if m[kind] == nil {
				m[kind] = map[string]int{}
			}
			m[kind][k]++
		}
		bump(day.ByVersion, version)
		bump(day.ByDeploy, deploy)
		if kind == usageping.KindServer {
			day.Servers++
			day.Hosts[hosts]++
			day.Agents[agents]++
		} else {
			day.Mirrors++
		}
	}
	return st, rows.Err()
}
