// Package notifypref stores each user's notification preferences (migration
// 0094, notify_preferences). There are two, independent of each other, both on
// Account → Notifications:
//   - TmuxAddress, "Show tmux sessions", which internal/api's name rule reads
//     when a notification names a mirrored session (names.go there,
//     notifyName; docs/focus.md#show-tmux-sessions);
//   - CodenameFirst (migration 0117), "Start notification titles with the
//     tmux name", which internal/api's push title sink reads (server.go
//     goNotify, the title names.go codenameTitle made;
//     docs/focus.md#tmux-name-first-in-push-titles).
//
// And one that is not a notification but is kept beside them, per user, the
// same way: PagesAgentShare (migration 0135), "Let my agents share pages
// without asking" on Account → Pages, which internal/api's page_share_request
// reads for the PAGE'S OWNER (page_tools.go, pageAgentShareOn); and
// RouteReplyNoConfirm (migration 0222), "Let sessions answer routed requests
// without confirming" on Account → Sessions, which internal/api's step-up gate
// reads for the caller's owner (host_stepup.go, routeReplySpared).
//
// 🔴 THE NOTIFICATION SWITCHES ARE OFF UNLESS THE USER TURNED THEM ON. No row,
// a row the user wrote off, and a read that fails are all off: off is exactly
// the text every user had before the preference existed.
//
// 🔴 PagesAgentShare IS ON UNLESS THE USER TURNED IT OFF (migration 0163): a
// person with no row reads on, and a row written by another switch takes the
// column's default, on. A stored value — off included — is the user's and is
// kept. 🔴 A TEAM owner (users.kind = 'team') ALWAYS reads OFF, whatever is
// stored: nobody signs in as a team, so nobody could turn it off for one, and
// a team's pages are never shared without a person's approval. A read that
// fails is off (the ask flow), as before.
//
// 🔴 RouteReplyNoConfirm IS ON UNLESS THE USER TURNED IT OFF, and a TEAM always
// reads OFF, exactly as PagesAgentShare (migration 0222: NOT NULL DEFAULT
// true, so every existing row reads on too). A read that fails is off: the
// step-up card is filed.
package notifypref

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
)

// Store is the per-user notification preferences.
type Store interface {
	// TmuxAddress reports whether owner turned on "Show tmux session in
	// notifications". No row is false.
	TmuxAddress(ctx context.Context, owner int64) (bool, error)
	// SetTmuxAddress records owner's choice.
	SetTmuxAddress(ctx context.Context, owner int64, on bool) error
	// CodenameFirst reports whether owner turned on "Start notification
	// titles with the tmux name". No row is false.
	CodenameFirst(ctx context.Context, owner int64) (bool, error)
	// SetCodenameFirst records owner's choice, leaving TmuxAddress as it is.
	SetCodenameFirst(ctx context.Context, owner int64, on bool) error
	// PagesAgentShare reports whether owner let their agents share pages
	// without asking. No row is true for a person; a team is always false.
	PagesAgentShare(ctx context.Context, owner int64) (bool, error)
	// SetPagesAgentShare records owner's choice, leaving the others as they are.
	SetPagesAgentShare(ctx context.Context, owner int64, on bool) error
	// RouteReplyNoConfirm reports whether owner lets their sessions answer a
	// request routed to them without a step-up card. No row is true for a
	// person; a team is always false.
	RouteReplyNoConfirm(ctx context.Context, owner int64) (bool, error)
	// SetRouteReplyNoConfirm records owner's choice, leaving the others as
	// they are.
	SetRouteReplyNoConfirm(ctx context.Context, owner int64, on bool) error
}

// ErrNotOwner refuses a read whose ctx can see neither owner's row nor every
// row.
var ErrNotOwner = errors.New("notifypref: a preference is read only as its owner or as the system")

// PG is Store on notify_preferences, under row-level security.
type PG struct{ pool *pgxpool.Pool }

// NewPG is Store over pool.
func NewPG(pool *pgxpool.Pool) *PG { return &PG{pool: pool} }

// TmuxAddress implements Store.
//
// 🔴 IT REFUSES A ctx THAT ROW-LEVEL SECURITY WOULD BLIND. A row of owner's
// is invisible to another user's principal and to a principal-less ctx, and
// would read as "no row" — off — for a user who turned it on: their
// notifications would silently lose the address on that path. So only owner's
// own principal or the system scope may read; anything else is an error (the
// caller reads it as off, and logs it, so the path is found).
func (p *PG) TmuxAddress(ctx context.Context, owner int64) (bool, error) {
	return p.read(ctx, owner, `SELECT tmux_address FROM notify_preferences WHERE owner_id = $1`)
}

// CodenameFirst implements Store, refusing what TmuxAddress refuses.
func (p *PG) CodenameFirst(ctx context.Context, owner int64) (bool, error) {
	return p.read(ctx, owner, `SELECT codename_first FROM notify_preferences WHERE owner_id = $1`)
}

// PagesAgentShare implements Store, refusing what TmuxAddress refuses.
//
// For a person, the stored value when they have a row, and on with none. For
// a TEAM, off — even with a row that says true (muster_owner_is_team, 0131: a
// SECURITY DEFINER read of users.kind, so a principal that cannot see the
// users row still gets the right answer).
func (p *PG) PagesAgentShare(ctx context.Context, owner int64) (bool, error) {
	return p.read(ctx, owner, `SELECT coalesce((SELECT pages_agent_share FROM notify_preferences WHERE owner_id = $1), true)
		AND NOT public.muster_owner_is_team($1)`)
}

// RouteReplyNoConfirm implements Store, refusing what TmuxAddress refuses, and
// read as PagesAgentShare is: the stored value for a person (on with no row),
// and OFF for a team whatever is stored.
func (p *PG) RouteReplyNoConfirm(ctx context.Context, owner int64) (bool, error) {
	return p.read(ctx, owner, `SELECT coalesce((SELECT route_reply_no_confirm FROM notify_preferences WHERE owner_id = $1), true)
		AND NOT public.muster_owner_is_team($1)`)
}

// read is one boolean preference of owner's (q selects it by owner_id), as
// owner's own principal or the system scope only: see TmuxAddress.
func (p *PG) read(ctx context.Context, owner int64, q string) (bool, error) {
	pr, ok := authz.From(ctx)
	if !ok || (!pr.All() && pr.UserID != owner) {
		return false, ErrNotOwner
	}
	var on bool
	err := p.pool.QueryRow(ctx, q, owner).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return on, nil
}

// SetTmuxAddress implements Store: the CALLER's row (row-level security
// refuses another owner's).
func (p *PG) SetTmuxAddress(ctx context.Context, owner int64, on bool) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO notify_preferences (owner_id, tmux_address) VALUES ($1, $2)
		ON CONFLICT (owner_id) DO UPDATE SET tmux_address = EXCLUDED.tmux_address, updated_at = now()`, owner, on)
	return err
}

// SetCodenameFirst implements Store: the CALLER's row (row-level security
// refuses another owner's). A new row's tmux_address is its default, off; an
// existing row's is left as it is.
func (p *PG) SetCodenameFirst(ctx context.Context, owner int64, on bool) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO notify_preferences (owner_id, codename_first) VALUES ($1, $2)
		ON CONFLICT (owner_id) DO UPDATE SET codename_first = EXCLUDED.codename_first, updated_at = now()`, owner, on)
	return err
}

// SetPagesAgentShare implements Store: the CALLER's row (row-level security
// refuses another owner's); an existing row's other choices are left as they
// are.
func (p *PG) SetPagesAgentShare(ctx context.Context, owner int64, on bool) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO notify_preferences (owner_id, pages_agent_share) VALUES ($1, $2)
		ON CONFLICT (owner_id) DO UPDATE SET pages_agent_share = EXCLUDED.pages_agent_share, updated_at = now()`, owner, on)
	return err
}

// SetRouteReplyNoConfirm implements Store: the CALLER's row (row-level
// security refuses another owner's); an existing row's other choices are left
// as they are.
func (p *PG) SetRouteReplyNoConfirm(ctx context.Context, owner int64, on bool) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO notify_preferences (owner_id, route_reply_no_confirm) VALUES ($1, $2)
		ON CONFLICT (owner_id) DO UPDATE SET route_reply_no_confirm = EXCLUDED.route_reply_no_confirm, updated_at = now()`, owner, on)
	return err
}
