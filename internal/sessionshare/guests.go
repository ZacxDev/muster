package sessionshare

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// GUEST REMOVAL (migration 0218; docs/auth.md "Full-access links and guest
// accounts"). A guest account exists for the full-access links bound to it,
// and for nothing else: once every one of them has ended, and the grace has
// passed, muster removes it (internal/api RunGuestCleanup).
//
// 🔴 ONLY A GUEST, AND ONLY ONCE EVERY LINK HAS ENDED. Both are guestDue,
// the ONE predicate GuestsDue lists by and RemoveGuest re-checks under the
// row's lock. A member who redeemed a link with their own account
// (/shared/redeem) is kind 'person' and never matches; Postgres refuses to mark
// one removed whatever the code does (0218's users_removed_guest).
// ---------------------------------------------------------------------------

// ActionGuestRemove is the owner's audit row for a guest muster removed.
const ActionGuestRemove = "session.share.guest.remove"

// RemovedGuest is what RemoveGuest removed.
type RemovedGuest struct {
	ID int64
	// Owners are the owners of the links the guest held, each of whom got one
	// audit row.
	Owners []int64
}

// guestEnded is the moment grant g stopped holding its guest: the earliest of
// its revoke, its re-point (its successor row holds the guest from then on)
// and its expiry. It is later than now() exactly when g is live OR
// RE-POINTABLE, so "ended at least grace ago" for every grant includes "none
// is live, and none can be pointed at a window again".
//
// 🔴 NOT ITS RECORDED END (ended_at, its window went away): such a link stays
// on its owner's Share page until it expires, and the owner can point it at
// the session's current window (Repoint) — the SAME link, bound to the SAME
// account, which must still be there to type through it. So a guest whose
// every link ended that way is kept until the last of them expires or is
// revoked (14 days at most), not an hour after the end; revoking the ended
// link (on the Share page) is how its owner lets it go sooner.
const guestEnded = `least(coalesce(g.revoked_at, 'infinity'), coalesce(g.repointed_at, 'infinity'), g.expires_at)`

// guestDue is users row u being a guest due for removal, grace ($1, seconds)
// after the last of its links ended: a GUEST, not yet removed, with no full
// link bound to it that ended later than now() - grace. A guest whose every
// link was deleted (its owner's account went) has none, and is due.
const guestDue = `u.kind = 'guest' AND u.removed_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM session_shares g WHERE g.redeemed_by = u.id
		AND ` + guestEnded + ` > now() - make_interval(secs => $1))`

// GuestsDue lists guests due for removal (see Store).
func (st *PGStore) GuestsDue(ctx context.Context, grace time.Duration, after int64, limit int) ([]int64, error) {
	rows, err := st.pool.Query(sys(ctx), `SELECT u.id FROM users u WHERE `+guestDue+` AND u.id > $2 ORDER BY u.id LIMIT $3`,
		grace.Seconds(), after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// RemoveGuest removes guest id (see Store).
//
// 🔴 THE ROW IS LOCKED BEFORE IT IS RE-CHECKED, IN A SEPARATE STATEMENT. A
// redemption of a new link by this guest (BindTx) takes the row FOR KEY SHARE
// first, so it either committed before the lock — and the re-check, a new
// statement with a new snapshot, sees its live grant — or it waits for this
// transaction and then finds the row removed.
func (st *PGStore) RemoveGuest(ctx context.Context, id int64, grace time.Duration, deleteLogin func(ctx context.Context, sub string) error) (RemovedGuest, error) {
	ctx = sys(ctx)
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return RemovedGuest{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var sub, name string
	err = tx.QueryRow(ctx, `SELECT coalesce(gotrue_sub::text, ''), display_name FROM users
		WHERE id = $1 AND kind = 'guest' AND removed_at IS NULL FOR UPDATE`, id).Scan(&sub, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return RemovedGuest{}, ErrGuestNotDue
	}
	if err != nil {
		return RemovedGuest{}, err
	}
	var due bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users u WHERE u.id = $2 AND `+guestDue+`)`,
		grace.Seconds(), id).Scan(&due); err != nil {
		return RemovedGuest{}, err
	}
	if !due {
		return RemovedGuest{}, ErrGuestNotDue
	}
	// The sign-in goes first: a failure leaves the account as it was, for the
	// next pass. A removal that then fails to commit leaves a guest with no
	// GoTrue user, which the next pass finishes (deleteLogin takes "already
	// gone" as done).
	if err := deleteLogin(ctx, sub); err != nil {
		return RemovedGuest{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET removed_at = clock_timestamp(),
		disabled_at = coalesce(disabled_at, clock_timestamp()), sessions_not_before = clock_timestamp(),
		gotrue_sub = NULL, email = NULL
		WHERE id = $1`, id); err != nil {
		return RemovedGuest{}, err
	}
	out := RemovedGuest{ID: id}
	rows, err := tx.Query(ctx, `SELECT owner_id, array_agg(id ORDER BY id), max(`+guestEnded+`)
		FROM session_shares g WHERE redeemed_by = $1 GROUP BY owner_id ORDER BY owner_id`, id)
	if err != nil {
		return RemovedGuest{}, err
	}
	type owned struct {
		owner int64
		links []int64
		last  time.Time
	}
	var each []owned
	for rows.Next() {
		var o owned
		if err := rows.Scan(&o.owner, &o.links, &o.last); err != nil {
			rows.Close()
			return RemovedGuest{}, err
		}
		each = append(each, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return RemovedGuest{}, err
	}
	for _, o := range each {
		b, err := json.Marshal(map[string]any{"guest": id, "name": name, "links": o.links,
			"last_ended_at": o.last.UTC().Format(time.RFC3339)})
		if err != nil {
			return RemovedGuest{}, err
		}
		// The owner's own row (as auditAs writes one), so the owner reads it.
		if _, err := tx.Exec(ctx, `INSERT INTO audit_log (user_id, via, action, object, detail) VALUES ($1, 'session-link', $2, $3, $4::jsonb)`,
			o.owner, ActionGuestRemove, users.UserObject(id), string(b)); err != nil {
			return RemovedGuest{}, err
		}
		out.Owners = append(out.Owners, o.owner)
	}
	return out, tx.Commit(ctx)
}
