// Package sessionshare is a mirrored session's SHARE LINKS (migrations 0211,
// 0224; docs/auth.md "Sharing one session"): a link its owner makes to ONE
// mirrored window, which lets whoever holds it watch that window's screen and
// transcript — and, for a full-access link, the one account that redeemed it
// type into it — until the link expires, is revoked, or its window closes. A
// link whose window closed stays its owner's to point at the session's
// current window (Repoint) until it expires.
//
// 🔴 THE TOKEN IS 256 RANDOM BITS AND ONLY ITS SHA-256 IS STORED. It is shown
// once, to the owner who made it (Create's answer), and looked up by its hash
// (ByToken), compared again in constant time — the shape of a page's share
// link (internal/pages), whose token helpers this package uses.
//
// 🔴 A LINK THAT IS NOT LIVE IS NOT FOUND. Unknown, malformed, expired,
// revoked or ended: ByToken answers ErrNotFound for each, so a caller cannot
// tell them apart and neither can whoever holds the link.
package sessionshare

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/pages"
)

// Kind is what a link lets its holder do.
type Kind string

const (
	// KindRead: watch, anonymously, for whoever holds the link.
	KindRead Kind = "read"
	// KindFull: watch and type, for the ONE account that redeemed it first.
	KindFull Kind = "full"
)

// Valid reports whether k is one of the two kinds.
func (k Kind) Valid() bool { return k == KindRead || k == KindFull }

// The lifetimes an owner chooses from when making a link (operator decision:
// 1 hour, 8 hours, 24 hours — the default — 7 days or 14 days, for a read-only
// and a full-access link alike). The set is closed: Create refuses any other,
// and Postgres refuses an expiry more than 14 days and a minute after the
// link was made (migration 0224's session_shares_window).
var Lifetimes = []time.Duration{time.Hour, 8 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour, 14 * 24 * time.Hour}

// DefaultLifetime is the choice a new link's form starts on.
const DefaultLifetime = 24 * time.Hour

// ValidLifetime reports whether d is one of Lifetimes.
func ValidLifetime(d time.Duration) bool {
	for _, l := range Lifetimes {
		if d == l {
			return true
		}
	}
	return false
}

// MaxLivePerWindow bounds the live links one window may have at once, so a
// form held down cannot fill the table.
const MaxLivePerWindow = 20

// Target is the mirrored window a link names. A link follows the window, not
// the conversation in it (a /clear or a Claude Code restart keeps it).
type Target struct {
	Host, Session, Window string
	// TmuxServer is the host's tmux server (mirror.HostView.TmuxServer): with
	// Window, what names the window for good. Required.
	TmuxServer string
}

// Share is one link.
type Share struct {
	ID      int64
	OwnerID int64
	Target
	Kind      Kind
	CreatedBy int64
	CreatedAt time.Time
	ExpiresAt time.Time
	// RevokedAt, EndedAt and RedeemedAt are zero when unset.
	RevokedAt  time.Time
	EndedAt    time.Time
	RedeemedAt time.Time
	// RedeemedBy is the account a full link bound to; 0 for none.
	RedeemedBy int64
	// RepointedAt is when the owner pointed this ended link at another window
	// (Repoint): this row is then retired for good, its successor is the
	// link. Zero when unset.
	RepointedAt time.Time
	// AnonOpenedAt is a full link's first watch without an account
	// (MarkWatched); zero when unset.
	AnonOpenedAt time.Time
	// Token is the link's secret: set only on Create's and ByToken's answers.
	Token string
	// Anonymous is set by ReadOnlyView only: this value is a FULL link as
	// someone holding it without an account may use it.
	Anonymous bool
	// Claimed is set by ReadOnlyView only: the full link is bound to an
	// account (so its join page can no longer bind it to another).
	Claimed bool
}

// LiveAt reports whether the link works at now: not revoked, not ended, and
// not yet expired. The one predicate every reader of a stored row uses.
func (s Share) LiveAt(now time.Time) bool {
	return s.RevokedAt.IsZero() && s.EndedAt.IsZero() && now.Before(s.ExpiresAt)
}

// RepointableAt reports whether the owner may point the link at another
// window at now: it ENDED (muster saw its window go away — End is the one
// writer of ended_at), and is not revoked, not already re-pointed and not yet
// expired. A revoked or expired link never is. The SQL form is
// repointableWhere.
func (s Share) RepointableAt(now time.Time) bool {
	return !s.EndedAt.IsZero() && s.RevokedAt.IsZero() && s.RepointedAt.IsZero() && now.Before(s.ExpiresAt)
}

// ReadOnlyView is s as its holder may use it WITHOUT AN ACCOUNT: kind read,
// bound to nobody, Anonymous set — exactly what a read-only link's holder
// gets (operator decision: watching a full-access link without an account
// is read-only and binds nothing). Every handler behind the link door then
// takes the read link's path: no live keys, the read role on a preview
// hand-off, and the anonymous holder (0) on an audit row. The id, window and
// expiry are the link's own, so its liveness is checked as for any holder.
func (s Share) ReadOnlyView() Share {
	s.Anonymous, s.Claimed = s.Kind == KindFull, s.Kind == KindFull && s.RedeemedBy != 0
	s.Kind, s.RedeemedBy, s.RedeemedAt = KindRead, 0, time.Time{}
	return s
}

// The errors.
var (
	// ErrNotFound: no such live link (ByToken: whatever the reason), or no such
	// link of the caller's (Revoke).
	ErrNotFound = errors.New("sessionshare: no such link")
	// ErrBadLifetime: a lifetime not in Lifetimes.
	ErrBadLifetime = errors.New("sessionshare: a link lasts 1 hour, 8 hours, 24 hours, 7 days or 14 days")
	// ErrTooMany: the window already has MaxLivePerWindow live links.
	ErrTooMany = errors.New("sessionshare: this session has too many live links; revoke one first")
	// ErrNoTmuxServer: the target names no tmux server (an older host).
	ErrNoTmuxServer = errors.New("sessionshare: the host does not report its tmux server")
	// ErrAlreadyRedeemed: a full link another account already redeemed.
	ErrAlreadyRedeemed = errors.New("sessionshare: this link is already in use by someone else")
	// ErrGuestNotDue: RemoveGuest's account is not a guest, is already
	// removed, or holds a link that is live, re-pointable, or ended within the
	// grace.
	ErrGuestNotDue = errors.New("sessionshare: this account is not a guest due for removal")
	// ErrNotRepointable: no such link of the caller's that ended because its
	// window went away and is still within its lifetime (Repoint) — revoked,
	// expired, already re-pointed, still live, or another owner's.
	ErrNotRepointable = errors.New("sessionshare: this link cannot be pointed at another window")
	// ErrBoundAccountRemoved: Repoint's link is bound to an account muster
	// has removed (a guest, migration 0218), which can never type through it
	// again: it is not re-pointed (nor listed as re-pointable). Revoke it and
	// make a new link.
	ErrBoundAccountRemoved = errors.New("sessionshare: the account this link was bound to has been removed; revoke it and make a new link")
	// ErrOtherSession: Repoint's target is not on the link's host and session.
	ErrOtherSession = errors.New("sessionshare: a link is pointed only at a window of the session it was made for")
)

// Store is the session_shares table.
//
// 🔴 EVERY METHOD BUT ByToken RUNS UNDER THE CALLER'S PRINCIPAL: row-level
// security shows the owner only their own links. ByToken reads under the
// system principal, the token's hash being the only key.
type Store interface {
	// Create makes a link of kind to t, lasting ttl, owned by the caller,
	// and writes its audit row in the same transaction. Its answer carries
	// the token.
	Create(ctx context.Context, t Target, kind Kind, ttl time.Duration) (Share, error)
	// Live is every live link the caller owns (at most 1000): what muster
	// checks against the owner's hosts when one of them changes.
	Live(ctx context.Context) ([]Share, error)
	// ListForWindow is the caller's live links to one window, newest first.
	ListForWindow(ctx context.Context, host, session, window string) ([]Share, error)
	// ListRepointable is the caller's RE-POINTABLE links (Share.RepointableAt)
	// on one host and session, whichever window of it they were made for,
	// newest first: what its Share page offers to point at its window now.
	ListRepointable(ctx context.Context, host, session string) ([]Share, error)
	// ListRepointableAll is every re-pointable link of the caller's, on any
	// host and session (at most 100), newest first: what a Share page offers
	// to revoke when the session a link was made on is gone. Neither list
	// names a link bound to a removed account (ErrBoundAccountRemoved).
	ListRepointableAll(ctx context.Context) ([]Share, error)
	// Repoint points the caller's re-pointable link id at t, a window of the
	// SAME host and session (ErrOtherSession otherwise), and writes its audit
	// row (ActionRepoint), in one transaction. 🔴 THE ROW'S WINDOW IS NEVER
	// UPDATED: a new row is written for t — same token hash, owner, kind,
	// created_at, expires_at (re-pointing never extends a link) and bound
	// account — and the old one is retired (repointed_at, its token hash
	// replaced by one nobody holds). The answer is the new row.
	// ErrNotRepointable: not the caller's, never ended, revoked, expired or
	// already re-pointed; ErrBoundAccountRemoved: bound to a removed account;
	// ErrTooMany and ErrNoTmuxServer as Create's.
	Repoint(ctx context.Context, id int64, t Target) (Share, error)
	// Revoke revokes the caller's link id (audited): a live one, or a
	// re-pointable one (it then leaves the Share page). Any other is
	// ErrNotFound.
	Revoke(ctx context.Context, id int64) (Share, error)
	// End marks link id over because its window closed (audited as the
	// owner's), under the system principal. A link already not live is left
	// as it is.
	End(ctx context.Context, id int64) error
	// MarkOpened records a read link's first open (audited once); later
	// opens change nothing.
	MarkOpened(ctx context.Context, id int64) error
	// MarkWatched records a FULL link's first watch without an account
	// (anon_opened_at, audited once as ActionWatch, as the owner's row);
	// later ones change nothing. 🔴 It never binds the link: redeemed_by and
	// redeemed_at are not written.
	MarkWatched(ctx context.Context, id int64) error
	// ByToken is the LIVE link token names, under the system principal.
	ByToken(ctx context.Context, token string) (Share, error)
	// --- full-access links (guest accounts, migration 0212) ---

	// Redeem binds the live FULL link token names to person (its first
	// redemption, audited), or finds it already theirs. ErrAlreadyRedeemed:
	// another account holds it; ErrNotFound: no such live full link. Under the
	// system principal: the redeemer does not own the row.
	Redeem(ctx context.Context, token string, person int64) (Share, error)
	// BindTx is Redeem inside the caller's transaction (the guest account's
	// creation, users.CreateGuest), for a person who did not exist before it.
	BindTx(ctx context.Context, tx pgx.Tx, token string, person int64) (Share, error)
	// MyGrants is the caller's own LIVE full grants (session_shares'
	// guest_read: redeemed_by = the caller), newest first.
	MyGrants(ctx context.Context) ([]Share, error)
	// MyGrantsOn is MyGrants on one owner's sessions.
	MyGrantsOn(ctx context.Context, owner int64) ([]Share, error)
	// LiveOwnedAmong is which of ids are live links of the CALLER's (row-level
	// security: a plugin token acts as its owner) — a preview gateway's pull.
	LiveOwnedAmong(ctx context.Context, ids []int64) (map[int64]Share, error)
	// AuditGuest writes one audit row of what link id's holder did through
	// it — guest, the account a full link bound to, or 0 for a read link's
	// anonymous holder — as the link's OWNER's (so the owner reads it), under
	// the system principal.
	AuditGuest(ctx context.Context, id, guest int64, action string, detail map[string]any) error

	// --- guest removal (migration 0218, guests.go) ---

	// GuestsDue is up to limit GUEST accounts with an id above after, in id
	// order, not yet removed, every one of whose full links ended at least
	// grace ago (guestDue), under the system principal. after pages through
	// them (keyset), so guests whose removal keeps failing never hide the rest.
	GuestsDue(ctx context.Context, grace time.Duration, after int64, limit int) ([]int64, error)
	// RemoveGuest removes guest id if it is still due (the row locked and
	// re-checked first): deleteLogin is handed its GoTrue subject ("" for none)
	// and must succeed before anything is written; then the row becomes a
	// tombstone and each owner of a link it held gets one audit row
	// (ActionGuestRemove), in one transaction. ErrGuestNotDue: not a guest, already
	// removed, or a link of its is live or ended within grace.
	RemoveGuest(ctx context.Context, id int64, grace time.Duration, deleteLogin func(ctx context.Context, sub string) error) (RemovedGuest, error)
}

// NewToken is a fresh link token (256 random bits, base64url): a page link's.
func NewToken() (string, error) { return pages.NewToken() }

// TokenShapeOK reports whether s is shaped like a token.
func TokenShapeOK(s string) bool { return pages.TokenShapeOK(s) }

// TokenHash is a token's lookup key.
func TokenHash(token string) string { return pages.TokenHash(token) }

// Prefix begins every path a link's holder opens. The access log writes it as
// Prefix + "[redacted]".
const Prefix = "/w/"

// Path is the holder's page of token.
func Path(token string) string { return Prefix + token }
