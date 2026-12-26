package errlog

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
)

// Store is the error log. The table belongs to the install, not to a user
// (no owner_id; 0258's scope_all policy): every method runs in the system
// scope, and a caller that shows rows to a person checks first that the
// person is an admin (internal/api's requireAdminRole).
type Store interface {
	// Record writes events: each prepared (redacted, capped, fingerprinted;
	// an invalid one is dropped) and counted into its row, or a new row.
	// It returns how many were written.
	Record(ctx context.Context, events []Event) (int, error)
	// Rows is every row last seen at or after since, the most recently
	// seen first, at most limit (0: MaxRows).
	Rows(ctx context.Context, since time.Time, limit int) ([]Row, error)
	// Prune deletes the rows last seen before before, and returns how many.
	Prune(ctx context.Context, before time.Time) (int, error)
}

// Groups is store's rows since since, grouped (GroupRows).
func Groups(ctx context.Context, store Store, since time.Time) ([]Group, error) {
	rows, err := store.Rows(ctx, since, MaxRows)
	if err != nil {
		return nil, err
	}
	return GroupRows(rows), nil
}

func sortRows(rows []Row) {
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].LastSeen.Equal(rows[j].LastSeen) {
			return rows[i].LastSeen.After(rows[j].LastSeen)
		}
		return rows[i].ID > rows[j].ID
	})
}

func sortGroups(gs []Group) {
	sort.SliceStable(gs, func(i, j int) bool {
		if !gs[i].LastSeen.Equal(gs[j].LastSeen) {
			return gs[i].LastSeen.After(gs[j].LastSeen)
		}
		return gs[i].Fingerprint < gs[j].Fingerprint
	})
}

// PG is Store on Postgres.
type PG struct{ pool *pgxpool.Pool }

// NewPG is Store over pool.
func NewPG(pool *pgxpool.Pool) *PG { return &PG{pool: pool} }

// sys is the store's one system-scope helper (internal/authz's systemLedger
// lists it): the table has no owner, so every read and write is the
// system's.
func sys(ctx context.Context) context.Context { return authz.System(ctx) }

const cols = `id, fingerprint, source, kind, location, message, version, mirror_version, claude_version, origin, count, first_seen, last_seen`

func scan(row pgx.Row) (Row, error) {
	var r Row
	err := row.Scan(&r.ID, &r.Fingerprint, &r.Source, &r.Kind, &r.Location, &r.Message, &r.Version, &r.MirrorVersion,
		&r.ClaudeVersion, &r.Origin, &r.Count, &r.FirstSeen, &r.LastSeen)
	return r, err
}

// countSQL counts an event into its row; insertSQL makes the row, only while
// the table holds fewer rows than its bound ($5). A row made by another
// writer between the two is counted into by the insert's ON CONFLICT.
const (
	countSQL = `UPDATE error_events SET count = count + $6, message = $7,
		last_seen = greatest(last_seen, $8), first_seen = least(first_seen, $8)
	 WHERE fingerprint = $1 AND version = $2 AND mirror_version = $3 AND claude_version = $4 AND origin = $5
	RETURNING id`
	insertSQL = `INSERT INTO error_events (fingerprint, source, kind, location, message, version, mirror_version, claude_version, origin, count, first_seen, last_seen)
SELECT $1, $2, $3, $4, $6, $7, $8, $9, $10, $11, $12, $12
 WHERE (SELECT count(*) FROM error_events) < $5
ON CONFLICT (fingerprint, version, mirror_version, claude_version, origin) DO UPDATE
   SET count = error_events.count + EXCLUDED.count, message = EXCLUDED.message,
       last_seen = greatest(error_events.last_seen, EXCLUDED.last_seen)
RETURNING id`
)

// Record implements Store.
func (p *PG) Record(ctx context.Context, events []Event) (int, error) {
	ctx = sys(ctx)
	n := 0
	now := time.Now()
	for _, e := range events {
		row, ok := prepare(e, now)
		if !ok {
			continue
		}
		written, err := p.write(ctx, row, MaxRows)
		if err != nil {
			return n, fmt.Errorf("errlog: record: %w", err)
		}
		if !written {
			// The table is full: counted into the overflow row, which is
			// let past the bound (one more row, ever).
			if _, err := p.write(ctx, overflowRow(row), MaxRows+1); err != nil {
				return n, fmt.Errorf("errlog: record: %w", err)
			}
		}
		n++
	}
	return n, nil
}

// write counts row into its row, or makes it under the table bound limit;
// written is false when there was no row and no room for one.
func (p *PG) write(ctx context.Context, row prepared, limit int) (written bool, err error) {
	var id int64
	err = p.pool.QueryRow(ctx, countSQL, row.Fingerprint, row.Version, row.MirrorVersion, row.ClaudeVersion, row.Origin,
		row.Count, row.Message, row.at).Scan(&id)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	err = p.pool.QueryRow(ctx, insertSQL, row.Fingerprint, row.Source, row.Kind, row.Location, limit, row.Message,
		row.Version, row.MirrorVersion, row.ClaudeVersion, row.Origin, row.Count, row.at).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Rows implements Store.
func (p *PG) Rows(ctx context.Context, since time.Time, limit int) ([]Row, error) {
	if limit <= 0 || limit > MaxRows+1 {
		limit = MaxRows + 1
	}
	rows, err := p.pool.Query(sys(ctx), `SELECT `+cols+` FROM error_events WHERE last_seen >= $1 ORDER BY last_seen DESC, id DESC LIMIT $2`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("errlog: rows: %w", err)
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Prune implements Store.
func (p *PG) Prune(ctx context.Context, before time.Time) (int, error) {
	tag, err := p.pool.Exec(sys(ctx), `DELETE FROM error_events WHERE last_seen < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("errlog: prune: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// Mem is Store in memory: for tests, and the e2e fixture servers that have
// no database. It keeps the same bound and the same keys as PG.
type Mem struct {
	mu   sync.Mutex
	rows []Row
	next int64
	// Now, when set, is the clock an event with no time is stamped with.
	Now func() time.Time
}

type memKey struct{ fp, v, mv, cv, origin string }

func keyOf(r Row) memKey {
	return memKey{r.Fingerprint, r.Version, r.MirrorVersion, r.ClaudeVersion, r.Origin}
}

// Record implements Store.
func (m *Mem) Record(_ context.Context, events []Event) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	n := 0
	for _, e := range events {
		p, ok := prepare(e, now)
		if !ok {
			continue
		}
		if !m.count(p, MaxRows) {
			m.count(overflowRow(p), MaxRows+1)
		}
		n++
	}
	return n, nil
}

// count is PG's upsert. Under m.mu.
func (m *Mem) count(p prepared, limit int) bool {
	k := keyOf(p.Row)
	for i := range m.rows {
		r := &m.rows[i]
		if keyOf(*r) == k {
			r.Count += p.Count
			r.Message = p.Message
			if p.at.After(r.LastSeen) {
				r.LastSeen = p.at
			}
			if p.at.Before(r.FirstSeen) {
				r.FirstSeen = p.at
			}
			return true
		}
	}
	if len(m.rows) >= limit {
		return false
	}
	m.next++
	r := p.Row
	r.ID, r.FirstSeen, r.LastSeen = m.next, p.at, p.at
	m.rows = append(m.rows, r)
	return true
}

// Rows implements Store.
func (m *Mem) Rows(_ context.Context, since time.Time, limit int) ([]Row, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Row
	for _, r := range m.rows {
		if !r.LastSeen.Before(since) {
			out = append(out, r)
		}
	}
	sortRows(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Prune implements Store.
func (m *Mem) Prune(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.rows[:0]
	n := 0
	for _, r := range m.rows {
		if r.LastSeen.Before(before) {
			n++
			continue
		}
		kept = append(kept, r)
	}
	m.rows = kept
	return n, nil
}
