package users

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/branding"
)

// CreateGuest makes a GUEST account (users.kind 'guest', migration 0212) the
// way an invite makes a member (RedeemInvite): the name checked first, then in
// ONE transaction the email checked free, the GoTrue user created (create, a
// confirmed login), the users row inserted, the link it came through bound to
// it (bind, given the transaction and the new id: a full-access session
// link's first redemption), and an audit row — with undo deleting the GoTrue
// user again when the muster side is known not to have committed.
//
// bind's error is returned as it is, nothing committed: a link that another
// account redeemed first, or that stopped working, creates no account.
func (s *PGStore) CreateGuest(ctx context.Context, email, displayName string,
	create func(context.Context) (string, error), undo func(sub string),
	bind func(ctx context.Context, tx pgx.Tx, uid int64) error) (User, error) {
	ctx = sys(ctx)
	email, displayName = strings.TrimSpace(email), strings.TrimSpace(displayName)
	if err := branding.CheckNameText(displayName); err != nil {
		return User{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if taken, err := emailTaken(ctx, tx, email); err != nil {
		return User{}, err
	} else if taken {
		return User{}, ErrEmailTaken
	}
	sub, err := create(ctx)
	if err != nil {
		return User{}, err
	}
	committed := false
	defer func() {
		if !committed && undo != nil {
			undo(sub)
		}
	}()
	u, err := scanUser(tx.QueryRow(ctx, `INSERT INTO users (gotrue_sub, email, display_name, role, kind)
		VALUES ($1::uuid, $2, $3, 'member', 'guest') RETURNING `+userCols, sub, email, displayName))
	if err != nil {
		return User{}, err
	}
	if err := bind(ctx, tx, u.ID); err != nil {
		return User{}, err
	}
	if err := auditInsert(ctx, tx, Actor{UserID: u.ID, Via: "session-link"}, "user.guest.create", UserObject(u.ID),
		map[string]any{"user_id": u.ID}); err != nil {
		return User{}, err
	}
	committed, err = s.commitDeciding(ctx, tx, sub, func(rctx context.Context) (bool, error) {
		var n int
		err := s.pool.QueryRow(rctx, `SELECT count(*) FROM users WHERE gotrue_sub = $1::uuid`, sub).Scan(&n)
		return n == 1, err
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}
