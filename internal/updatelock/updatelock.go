// Package updatelock is the ONE server-wide lock on updating muster
// (internal/api updates.go; docs/upgrading.md): at most one update runs at a
// time, whichever admin started it and whichever way (an agent on a
// computer, or the chief). Two at once would race — a second `helm upgrade`
// fails with "another operation is in progress", and two installers fight
// over one Compose stack.
//
// 🔴 IT IS KEPT IN THE AUDIT LOG, NOT A TABLE OF ITS OWN. A run is an
// audit_log row (ActionStart, object Object); what happens to it is a later
// row naming it (ActionConfirm: the host dispatch it started; ActionEnd: it
// ended — cancelled, refused, or found expired). Every write takes ONE
// transaction-scoped advisory lock (lockKey) and reads the latest run under
// it, so two starts from two processes or two admins serialise: the second
// finds the first. No migration: the audit log already records every start,
// so the lock and its record cannot disagree.
//
// WHETHER A RUN STILL HOLDS THE LOCK is the caller's (Begin's stale): it
// knows the host dispatch's state and the clock. A run nobody confirmed
// expires quickly, so a start that never answered blocks a retry for minutes,
// not a day.
package updatelock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/users"
)

// The audit_log actions of a run, and the object every one names.
const (
	ActionStart   = "muster.update.start"
	ActionConfirm = "muster.update.confirm"
	ActionEnd     = "muster.update.end"
	Object        = "muster-update"
)

// lockKey is the advisory lock every write takes.
const lockKey = "muster.update.lock"

// The ways a run goes.
const (
	ViaHost  = "host"
	ViaChief = "chief"
)

// Run is one update: who started it, how, to which release, when, until when
// it holds the lock unconfirmed (Until), and — on a computer — the host
// dispatch it started (Dispatch, 0 before the reservation).
type Run struct {
	ID        int64     `json:"-"`
	By        int64     `json:"-"`
	Via       string    `json:"via"`
	Host      string    `json:"host,omitempty"`
	Version   string    `json:"to_version"`
	From      string    `json:"from_version,omitempty"`
	StartedAt time.Time `json:"started_at"`
	Until     time.Time `json:"until"`
	Dispatch  int64     `json:"host_dispatch_id,omitempty"`
}

// ErrRunning is a start refused because Run holds the lock.
type ErrRunning struct{ Run Run }

func (e ErrRunning) Error() string {
	return fmt.Sprintf("an update to %s is running (started by user %d at %s)", e.Run.Version, e.Run.By, e.Run.StartedAt.UTC().Format(time.RFC3339))
}

// Store keeps the lock.
type Store interface {
	// Current is the latest run that has not ended, ok false for none. It may
	// be stale (the caller decides).
	Current(ctx context.Context) (Run, bool, error)
	// Begin starts r as by, under the lock: a current run that stale says
	// still holds it refuses with ErrRunning; one it says is stale is ended
	// ("expired") first. r.StartedAt and r.Until are the caller's.
	Begin(ctx context.Context, by users.Actor, r Run, stale func(Run) bool) (Run, error)
	// Confirm records the host dispatch run id started, and how long it now
	// holds the lock unconfirmed (until).
	Confirm(ctx context.Context, by users.Actor, id, dispatch int64, until time.Time) error
	// End ends run id (why: cancelled, not started, expired …). Ending a run
	// that already ended changes nothing.
	End(ctx context.Context, by users.Actor, id int64, why string) error
}

// --- Postgres ----------------------------------------------------------------

// PG is the lock in audit_log.
type PG struct{ pool *pgxpool.Pool }

// NewPG is the lock over pool.
func NewPG(pool *pgxpool.Pool) *PG { return &PG{pool: pool} }

var _ Store = (*PG)(nil)

// sys is the scope every read and write of the lock runs in: the system
// scope, the package's ONE authz.System site (authz's ledger names it).
//
// 🔴 WHY NOT THE ADMIN'S OWN PRINCIPAL. audit_log's row-level security lets a
// person read only their own rows (0009's self_read), and the lock must see
// EVERY admin's run — admin B's start must find admin A's, or two updates run
// at once. The other way is a policy of its own (admins read the
// muster.update.* rows), which needs a migration; the lock is instance-wide
// state like instance_branding, whose store reads and writes it the same way
// (branding.(*PG).Load and Apply). Only this package's three statements run
// in it: the latest run (Object's rows only), its end, and the appends.
func sys(ctx context.Context) context.Context { return authz.System(ctx) }

func (s *PG) inLock(ctx context.Context, fn func(context.Context, pgx.Tx) error) error {
	ctx = sys(ctx)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return err
	}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// querier is a pool or a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// current is the latest start with no end, with its latest confirm applied.
func current(ctx context.Context, q querier) (Run, bool, error) {
	var (
		r      Run
		raw    []byte
		uid    *int64
		confim []byte
	)
	err := q.QueryRow(ctx, `SELECT s.id, s.user_id, s.detail,
		(SELECT c.detail FROM audit_log c WHERE c.action = $2 AND c.object = $1 AND c.detail->>'run' = s.id::text ORDER BY c.id DESC LIMIT 1)
		FROM audit_log s
		WHERE s.action = $3 AND s.object = $1
		  AND NOT EXISTS (SELECT 1 FROM audit_log e WHERE e.action = $4 AND e.object = $1 AND e.detail->>'run' = s.id::text)
		ORDER BY s.id DESC LIMIT 1`, Object, ActionConfirm, ActionStart, ActionEnd).Scan(&r.ID, &uid, &raw, &confim)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, false, nil
	}
	if err != nil {
		return Run{}, false, err
	}
	if uid != nil {
		r.By = *uid
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return Run{}, false, fmt.Errorf("update run %d: %w", r.ID, err)
	}
	if confim != nil {
		var c struct {
			Dispatch int64     `json:"host_dispatch_id"`
			Until    time.Time `json:"until"`
		}
		if err := json.Unmarshal(confim, &c); err == nil {
			r.Dispatch, r.Until = c.Dispatch, c.Until
		}
	}
	return r, true, nil
}

func (s *PG) Current(ctx context.Context) (Run, bool, error) {
	return current(sys(ctx), s.pool)
}

func (s *PG) Begin(ctx context.Context, by users.Actor, r Run, stale func(Run) bool) (Run, error) {
	err := s.inLock(ctx, func(ctx context.Context, tx pgx.Tx) error {
		cur, ok, err := current(ctx, tx)
		if err != nil {
			return err
		}
		if ok {
			if !stale(cur) {
				return ErrRunning{Run: cur}
			}
			if err := users.AuditTx(ctx, tx, by, ActionEnd, Object, map[string]any{"run": strconv.FormatInt(cur.ID, 10), "why": "expired"}); err != nil {
				return err
			}
		}
		detail, err := toDetail(r)
		if err != nil {
			return err
		}
		if err := users.AuditTx(ctx, tx, by, ActionStart, Object, detail); err != nil {
			return err
		}
		got, ok, err := current(ctx, tx)
		if err != nil || !ok {
			return fmt.Errorf("read the run just started: %v", err)
		}
		r = got
		return nil
	})
	return r, err
}

func (s *PG) Confirm(ctx context.Context, by users.Actor, id, dispatch int64, until time.Time) error {
	return s.inLock(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return users.AuditTx(ctx, tx, by, ActionConfirm, Object, map[string]any{"run": strconv.FormatInt(id, 10), "host_dispatch_id": dispatch, "until": until.UTC()})
	})
}

func (s *PG) End(ctx context.Context, by users.Actor, id int64, why string) error {
	return s.inLock(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = $1 AND object = $2 AND detail->>'run' = $3`,
			ActionEnd, Object, strconv.FormatInt(id, 10)).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		return users.AuditTx(ctx, tx, by, ActionEnd, Object, map[string]any{"run": strconv.FormatInt(id, 10), "why": why})
	})
}

func toDetail(r Run) (map[string]any, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	var d map[string]any
	return d, json.Unmarshal(b, &d)
}

// --- in memory (a server with no database) -------------------------------------

// Mem is the lock in this process's memory: a server with no database runs
// one process, so its lock is whole there.
type Mem struct {
	mu   sync.Mutex
	next int64
	runs map[int64]Run
	cur  int64
}

var _ Store = (*Mem)(nil)

func (m *Mem) Current(context.Context) (Run, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[m.cur]
	return r, ok, nil
}

func (m *Mem) Begin(_ context.Context, by users.Actor, r Run, stale func(Run) bool) (Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.runs[m.cur]; ok && !stale(cur) {
		return Run{}, ErrRunning{Run: cur}
	}
	if m.runs == nil {
		m.runs = map[int64]Run{}
	}
	m.next++
	r.ID, r.By = m.next, by.UserID
	m.runs = map[int64]Run{r.ID: r}
	m.cur = r.ID
	return r, nil
}

func (m *Mem) Confirm(_ context.Context, _ users.Actor, id, dispatch int64, until time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.runs[id]; ok {
		r.Dispatch, r.Until = dispatch, until
		m.runs[id] = r
	}
	return nil
}

func (m *Mem) End(_ context.Context, _ users.Actor, id int64, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.runs, id)
	return nil
}
