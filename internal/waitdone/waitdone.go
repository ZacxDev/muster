// Package waitdone is a waiting window's Done on the Asks page (migration
// 0243): per owner and stored, so a window its owner marked Done stays off
// the page across a restart for as long as it waits the wait it was Done for.
//
// A Done names a mirrored window by its address (host, tmux session, tmux
// window id — the address its card links by) and the wait: Claude Code's own
// time for the window's waiting status (Unix ms on the host's clock). A
// window that waits again reports a new status time, which no Done names, so
// its card comes back (internal/api asks_inline.go compares them).
//
// 🔴 EVERY METHOD RUNS UNDER THE CALLER'S PRINCIPAL. asks_wait_done is under
// FORCE row-level security, so a request reads and writes only its own
// user's rows; there is no system method. The owner of a row is the
// principal's user (owner_id's default), never a parameter.
package waitdone

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/mirror"
)

// Window is a mirrored window's address: host, tmux session, and tmux window
// id ("@12"), "" for a per-session host's entry.
type Window struct {
	Host    string
	Session string
	Window  string
}

// Valid reports whether w is an address the mirror wire can carry.
func (w Window) Valid() error {
	if err := mirror.ValidHost(w.Host); err != nil {
		return err
	}
	if err := mirror.ValidSession(w.Session); err != nil {
		return err
	}
	if w.Window != "" {
		return mirror.ValidWindowID(w.Window)
	}
	return nil
}

// Keep is how long a Done is kept. A Done names one wait, and a window that
// waits again is never hidden by it, so an old row only takes room: each Mark
// drops its owner's rows older than this.
const Keep = 30 * 24 * time.Hour

// Store is the Done persistence.
type Store interface {
	// List is owner's Dones, as the caller may read them: each window's wait
	// it was Done for.
	List(ctx context.Context, owner int64) (map[Window]int64, error)
	// Mark records the caller's Done of window w's wait since, replacing any
	// earlier Done of w.
	Mark(ctx context.Context, w Window, since int64) error
}

// PGStore is Store on Postgres.
type PGStore struct{ pool *pgxpool.Pool }

// NewPG returns a Store on pool.
func NewPG(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

// List is owner's Dones, under the caller's row-level security. The owner is
// named as well as policed: a caller under the system scope reads every
// owner's rows, and one owner's Done must never hide another's window of the
// same address.
func (s *PGStore) List(ctx context.Context, owner int64) (map[Window]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT mirror_host, mirror_session, mirror_window, wait_since FROM asks_wait_done WHERE owner_id = $1`, owner)
	if err != nil {
		return nil, fmt.Errorf("waitdone: list: %w", err)
	}
	defer rows.Close()
	out := map[Window]int64{}
	for rows.Next() {
		var w Window
		var since int64
		if err := rows.Scan(&w.Host, &w.Session, &w.Window, &since); err != nil {
			return nil, fmt.Errorf("waitdone: list: %w", err)
		}
		out[w] = since
	}
	return out, rows.Err()
}

// Mark records the caller's Done of w's wait since, and drops the caller's
// Dones older than Keep, in one transaction.
func (s *PGStore) Mark(ctx context.Context, w Window, since int64) error {
	if err := w.Valid(); err != nil {
		return err
	}
	if since <= 0 {
		return fmt.Errorf("waitdone: no wait time (%d): a Done names a wait by its time", since)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO asks_wait_done (mirror_host, mirror_session, mirror_window, wait_since) VALUES ($1, $2, $3, $4)
			ON CONFLICT (owner_id, mirror_host, mirror_session, mirror_window) DO UPDATE SET wait_since = EXCLUDED.wait_since, done_at = now()`,
			w.Host, w.Session, w.Window, since); err != nil {
			return fmt.Errorf("waitdone: mark: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM asks_wait_done WHERE done_at < now() - make_interval(secs => $1)`, Keep.Seconds()); err != nil {
			return fmt.Errorf("waitdone: prune: %w", err)
		}
		return nil
	})
}
