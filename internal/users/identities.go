package users

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/branding"
)

// --- single sign-on identities (migration 0201; docs/auth.md#single-sign-on) --
//
// A user_identities row links one muster user to one account at an outside
// OpenID Connect provider. internal/api's sign-in looks the provider account
// up HERE, by (issuer, subject), and nowhere else.
//
// 🔴 NOTHING IN THIS FILE MATCHES A PROVIDER ACCOUNT TO A USER BY EMAIL. The
// one email read is CreateMemberWithIdentity's refusal: an email a muster user
// already has is ErrEmailTaken, never a link to that user. A link to an
// existing user is made only by that user, signed in, from Account
// (LinkIdentity).

// Identity is one link.
type Identity struct {
	ID            int64
	UserID        int64
	Issuer        string
	Subject       string
	Username      string
	RefreshSealed []byte
	CreatedUser   bool
	LinkedAt      time.Time
	LastOKAt      time.Time
	LastCheckedAt time.Time
	CheckFailures int
	LastError     string
}

var (
	// ErrIdentityTaken: the provider account is already linked to a muster
	// user (another one, or this one).
	ErrIdentityTaken = errors.New("users: that sign-in is already linked to a muster account")
	// ErrAlreadyLinked: the user already has a link to this provider.
	ErrAlreadyLinked = errors.New("users: this account is already linked to that provider")
)

const identityCols = `id, user_id, issuer, subject, username, refresh_sealed, created_user, linked_at, last_ok_at,
	last_checked_at, check_failures, last_error`

func scanIdentity(row pgx.Row) (Identity, error) {
	var i Identity
	err := row.Scan(&i.ID, &i.UserID, &i.Issuer, &i.Subject, &i.Username, &i.RefreshSealed, &i.CreatedUser,
		&i.LinkedAt, &i.LastOKAt, &i.LastCheckedAt, &i.CheckFailures, &i.LastError)
	if errors.Is(err, pgx.ErrNoRows) {
		return Identity{}, ErrNotFound
	}
	return i, err
}

// IdentityObject is the audit_log object naming an identity row.
func IdentityObject(id int64) string { return fmt.Sprintf("user_identity:%d", id) }

// IdentityBySubject returns the link for (issuer, subject), ErrNotFound when
// there is none.
func (s *PGStore) IdentityBySubject(ctx context.Context, issuer, subject string) (Identity, error) {
	return scanIdentity(s.pool.QueryRow(sys(ctx), `SELECT `+identityCols+` FROM user_identities
		WHERE issuer = $1 AND subject = $2`, issuer, subject))
}

// IdentityOf returns user uid's link to issuer, ErrNotFound when there is none.
func (s *PGStore) IdentityOf(ctx context.Context, uid int64, issuer string) (Identity, error) {
	return scanIdentity(s.pool.QueryRow(sys(ctx), `SELECT `+identityCols+` FROM user_identities
		WHERE user_id = $1 AND issuer = $2`, uid, issuer))
}

// NewIdentity is what a first sign-in hands CreateMemberWithIdentity and a
// link hands LinkIdentity.
type NewIdentity struct {
	Issuer, Subject, Username string
	// Seal encrypts the refresh token for the row's user, which a first
	// sign-in learns only once the users row exists.
	Seal func(uid int64) ([]byte, error)
}

// identityLock serialises everything that writes one (issuer, subject): two
// first sign-ins of one provider account at once make one account, not one
// account and an orphan GoTrue login.
func identityLock(ctx context.Context, tx pgx.Tx, issuer, subject string) error {
	// 🔴 NO NUL SEPARATOR: Postgres refuses a 0x00 byte in any text parameter
	// (SQLSTATE 22021), which failed every first sign-in and every link. A
	// newline cannot occur in an issuer URL; a collision would only serialise
	// two unrelated writers, never mix their rows.
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`, identityLockClass, issuer+"\n"+subject)
	return err
}

// identityLockClass is the first key of identityLock's advisory lock.
const identityLockClass int32 = 0x6d756964 // "muid"

// CreateMemberWithIdentity is a first sign-in's account, in ONE transaction:
// refuse when the provider account is already linked (ErrIdentityTaken) or
// when a muster user already has email (ErrEmailTaken — 🔴 the no-takeover
// rule: see the file doc), create the GoTrue login, insert the users row —
// ALWAYS a member — and the link, write the audit row, commit.
//
// create and undo are RedeemInvite's: create makes the GoTrue login and returns
// its subject; undo deletes it when the muster side is known not to have
// committed (commitDeciding).
func (s *PGStore) CreateMemberWithIdentity(ctx context.Context, email, displayName string, in NewIdentity,
	create func(context.Context) (string, error), undo func(sub string)) (User, Identity, error) {
	ctx = sys(ctx)
	email, displayName = strings.TrimSpace(email), strings.TrimSpace(displayName)
	if email == "" {
		return User{}, Identity{}, errors.New("users: a new account needs an email")
	}
	// A provider's name that muster would refuse is dropped, not an error: the
	// person did not type it, and the account works without one.
	if branding.CheckNameText(displayName) != nil {
		displayName = ""
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return User{}, Identity{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := identityLock(ctx, tx, in.Issuer, in.Subject); err != nil {
		return User{}, Identity{}, err
	}
	var linked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_identities WHERE issuer = $1 AND subject = $2)`,
		in.Issuer, in.Subject).Scan(&linked); err != nil {
		return User{}, Identity{}, err
	}
	if linked {
		return User{}, Identity{}, ErrIdentityTaken
	}
	if taken, err := emailTaken(ctx, tx, email); err != nil {
		return User{}, Identity{}, err
	} else if taken {
		return User{}, Identity{}, ErrEmailTaken
	}
	sub, err := create(ctx)
	if err != nil {
		return User{}, Identity{}, err
	}
	committed := false
	defer func() {
		if !committed && undo != nil {
			undo(sub)
		}
	}()
	u, err := scanUser(tx.QueryRow(ctx, `INSERT INTO users (gotrue_sub, email, display_name, role)
		VALUES ($1::uuid, $2, $3, 'member') RETURNING `+userCols, sub, email, displayName))
	if isUniqueViolation(err, "users_email_lower_key") {
		return User{}, Identity{}, ErrEmailTaken
	}
	if err != nil {
		return User{}, Identity{}, err
	}
	sealed, err := in.Seal(u.ID)
	if err != nil {
		return User{}, Identity{}, err
	}
	idn, err := scanIdentity(tx.QueryRow(ctx, `INSERT INTO user_identities (user_id, issuer, subject, username, refresh_sealed, created_user)
		VALUES ($1, $2, $3, $4, $5, true) RETURNING `+identityCols, u.ID, in.Issuer, in.Subject, clip(in.Username, 255), sealed))
	if err != nil {
		return User{}, Identity{}, err
	}
	if err := auditInsert(ctx, tx, Actor{UserID: u.ID, Via: "oidc"}, "oidc.account_create", UserObject(u.ID),
		map[string]any{"issuer": in.Issuer, "subject": in.Subject, "role": "member"}); err != nil {
		return User{}, Identity{}, err
	}
	committed, err = s.commitDeciding(ctx, tx, sub, func(rctx context.Context) (bool, error) {
		var n int
		err := s.pool.QueryRow(rctx, `SELECT count(*) FROM users WHERE gotrue_sub = $1::uuid`, sub).Scan(&n)
		return n == 1, err
	})
	if err != nil {
		return User{}, Identity{}, err
	}
	return u, idn, nil
}

// LinkIdentity links provider account in to user uid — the user's own act,
// signed in, from Account — and writes the audit row (as by) in the same
// transaction. ErrIdentityTaken when the provider account is linked already
// (to anyone), ErrAlreadyLinked when uid already has a link to this issuer.
func (s *PGStore) LinkIdentity(ctx context.Context, by Actor, uid int64, in NewIdentity) (Identity, error) {
	var idn Identity
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := identityLock(ctx, tx, in.Issuer, in.Subject); err != nil {
			return err
		}
		sealed, err := in.Seal(uid)
		if err != nil {
			return err
		}
		idn, err = scanIdentity(tx.QueryRow(ctx, `INSERT INTO user_identities (user_id, issuer, subject, username, refresh_sealed)
			VALUES ($1, $2, $3, $4, $5) RETURNING `+identityCols, uid, in.Issuer, in.Subject, clip(in.Username, 255), sealed))
		switch {
		case isUniqueViolation(err, "user_identities_issuer_subject_key"):
			return ErrIdentityTaken
		case isUniqueViolation(err, "user_identities_user_issuer_key"):
			return ErrAlreadyLinked
		case err != nil:
			return err
		}
		return auditInsert(ctx, tx, by, "oidc.link", UserObject(uid),
			map[string]any{"issuer": in.Issuer, "subject": in.Subject, "identity": idn.ID})
	})
	return idn, err
}

// UnlinkIdentity removes user uid's link to issuer and writes the audit row
// in the same transaction. It returns the removed row (its refresh token is
// revoked at the provider by the caller). ErrNotFound when there is none.
func (s *PGStore) UnlinkIdentity(ctx context.Context, by Actor, uid int64, issuer string) (Identity, error) {
	var idn Identity
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		idn, err = scanIdentity(tx.QueryRow(ctx, `DELETE FROM user_identities WHERE user_id = $1 AND issuer = $2
			RETURNING `+identityCols, uid, issuer))
		if err != nil {
			return err
		}
		return auditInsert(ctx, tx, by, "oidc.unlink", UserObject(uid),
			map[string]any{"issuer": idn.Issuer, "subject": idn.Subject, "identity": idn.ID})
	})
	return idn, err
}

// IdentitiesPasswordSet records that user uid now has a password of their own
// (a reset link redeemed, or the server recovery): their links stop counting
// as their only way in (created_user false), so a re-check that takes single
// sign-on away cuts it rather than disabling the account.
func (s *PGStore) IdentitiesPasswordSet(ctx context.Context, uid int64) error {
	_, err := s.pool.Exec(sys(ctx), `UPDATE user_identities SET created_user = false WHERE user_id = $1`, uid)
	return err
}

// IdentitySignedIn records a sign-in through link id: the provider confirmed
// the account and its role just now, and its new refresh token (sealed)
// replaces the stored one. Username is refreshed for the Account page.
func (s *PGStore) IdentitySignedIn(ctx context.Context, id int64, username string, sealed []byte) error {
	tag, err := s.pool.Exec(sys(ctx), `UPDATE user_identities SET refresh_sealed = $2, username = $3,
		last_ok_at = clock_timestamp(), last_checked_at = clock_timestamp(), check_failures = 0, last_error = ''
		WHERE id = $1`, id, sealed, clip(username, 255))
	if err == nil && tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return err
}

// IdentitiesDue is up to limit links to issuer whose last re-check attempt is
// at or before before, oldest first, of ENABLED persons only: a disabled user
// is not re-checked (there is nothing left to take away, and an admin's
// re-enable is theirs to make).
func (s *PGStore) IdentitiesDue(ctx context.Context, issuer string, before time.Time, limit int) ([]Identity, error) {
	rows, err := s.pool.Query(sys(ctx), `SELECT `+prefixed("i.", identityCols)+` FROM user_identities i
		JOIN users u ON u.id = i.user_id
		WHERE i.issuer = $1 AND i.last_checked_at <= $2 AND u.kind = 'person' AND u.disabled_at IS NULL
		ORDER BY i.last_checked_at, i.id LIMIT $3`, issuer, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Identity
	for rows.Next() {
		i, err := scanIdentity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// ClaimIdentityCheck claims link id for one re-check: it moves last_checked_at
// to now only if it is still at or before before, so two re-checks of one link
// (two passes of the loop, or two processes) cannot both run — two refreshes of one rotating
// refresh token would spend it twice, and a provider may revoke the whole grant
// for that. It returns the row as claimed, and false when another claim won.
func (s *PGStore) ClaimIdentityCheck(ctx context.Context, id int64, before time.Time) (Identity, bool, error) {
	idn, err := scanIdentity(s.pool.QueryRow(sys(ctx), `UPDATE user_identities SET last_checked_at = clock_timestamp()
		WHERE id = $1 AND last_checked_at <= $2 RETURNING `+identityCols, id, before))
	if errors.Is(err, ErrNotFound) {
		return Identity{}, false, nil
	}
	return idn, err == nil, err
}

// RecordIdentityCheck records a re-check of link id. ok: the provider
// confirmed the account and its role (last_ok_at moves, failures reset). Not
// ok: one more consecutive failure, with reason. sealed, when non-nil,
// replaces the stored refresh token (a provider that rotated it).
func (s *PGStore) RecordIdentityCheck(ctx context.Context, id int64, ok bool, sealed []byte, reason string) error {
	var err error
	if ok {
		_, err = s.pool.Exec(sys(ctx), `UPDATE user_identities SET last_ok_at = clock_timestamp(), check_failures = 0, last_error = '',
			refresh_sealed = COALESCE($2, refresh_sealed) WHERE id = $1`, id, sealed)
	} else {
		_, err = s.pool.Exec(sys(ctx), `UPDATE user_identities SET check_failures = check_failures + 1, last_error = $3,
			refresh_sealed = COALESCE($2, refresh_sealed) WHERE id = $1`, id, sealed, clip(reason, 500))
	}
	return err
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// Whole runes only: the column is TEXT, so a cut mid-rune would not store.
	cut := s[:n]
	for len(cut) > 0 && !utf8ValidTail(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

func utf8ValidTail(s string) bool { return strings.ToValidUTF8(s, "�") == s }

func prefixed(p, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = p + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}
