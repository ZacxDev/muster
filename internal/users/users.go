// Package users is muster's account store: the `users` and `invites` tables
// (migration 0006). It answers a user's ROLE for the request Principal
// (accounts PR 3b) and, for accounts PR 4, reads users by GoTrue subject,
// disables them, and runs the admin bootstrap claim that binds a new GoTrue
// user to users.id = 1. Accounts PR 5 adds general link invites, the admin's
// user management (role, last-admin guard) and the audit log (invites.go).
//
// 🔴 THE ROLE IS READ, NOT ASSUMED, AND IT IS READ IN ONE PLACE: Role, which
// internal/api's roleOf calls for every principal (failure → member). Nothing
// else in this package returns a role — the User row deliberately has no Role
// field, so a second, divergent role read cannot creep in beside roleOf.
//
// 🔴 BOTH TABLES ARE UNDER FORCE ROW-LEVEL SECURITY (migration 0009): a user
// principal may SELECT only its own users row, and invites are reachable only
// at scope 'all'. Every query here except Role therefore runs as authz.System,
// through the one helper sys (ledgered in internal/authz/ledger_test.go): these
// lookups are how a request LEARNS who it is (a token's sub → users row), or
// they run for an anonymous claim-link visitor — there is no principal to run
// as yet. Role takes the caller's context; api.roleOf hands it System for the
// same reason.
package users

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
)

// Store answers a user's role.
type Store interface {
	// Role returns the role of user id. ErrNotFound when there is no such
	// user. An unknown role value is an error, never a guess.
	Role(ctx context.Context, id int64) (authz.Role, error)
	// Account returns everything a request principal is built from, in ONE
	// read: the role, whether the row is a team (which no request may act
	// as), and the person's team memberships. ErrNotFound when there is no
	// such user.
	Account(ctx context.Context, id int64) (Account, error)
	// HoldTeamRole reads person's role in team and holds it — no membership
	// change of the team commits — until release is called (PGStore's doc).
	// THE SEND FENCE's lock (internal/api turnActingContext): every member
	// turn on a team agent is fenced by it, so a store must implement it; a
	// test fake that cannot lock says so in its own code.
	HoldTeamRole(ctx context.Context, team, person int64) (role authz.TeamRole, in bool, release func(), err error)
}

// Account is what a request principal is built from (internal/api
// principalFor): users.role, users.kind and team_members, read together so
// one request has one consistent view of them.
type Account struct {
	Role  authz.Role
	Team  bool
	Teams authz.Memberships
	// Guest is a GUEST account (users.kind 'guest', migration 0212): a person
	// who joined through one full-access session link, who reaches nothing
	// but the sessions shared with them (internal/api guestRoutes).
	Guest bool
}

// User is one muster account, as the session tier needs it. No Role: see the
// package doc.
type User struct {
	ID          int64
	GotrueSub   string // "" until claimed
	Email       string
	DisplayName string
	DisabledAt  *time.Time
	// SessionsNotBefore is the session cutoff (migration 0010): a token issued
	// at or before it is refused. Set by every disable and every password
	// reset, never cleared.
	SessionsNotBefore *time.Time
	// SignedOutAt is the latest "sign out everywhere" (migration 0019), nil
	// for none. The send queue reads it (a message queued under a sign-in at or
	// before it is not sent), and so does the app sign-in (an approval given
	// before it is refused; the known-device cookie is keyed on it). It is NOT
	// a session cutoff — the session
	// tier keeps its own, in memory (internal/api gotrueState.notBefore).
	SignedOutAt *time.Time
}

// Disabled reports whether the account is disabled.
func (u User) Disabled() bool { return u.DisabledAt != nil }

var (
	// ErrNotFound reports that no user has the id (or subject).
	ErrNotFound = errors.New("users: no such user")
	// ErrInvalidInvite: the token names no live claim invite (unknown,
	// expired, revoked, already redeemed, or its user is already claimed).
	// Deliberately ONE error, so the page a visitor sees cannot tell the cases
	// apart.
	ErrInvalidInvite = errors.New("users: invalid or expired invite")
	// ErrAlreadyClaimed: the user already has a GoTrue subject.
	ErrAlreadyClaimed = errors.New("users: this user is already bound to a login")
)

// PGStore is the Postgres store.
type PGStore struct {
	pool *pgxpool.Pool
	// commit commits a redeem transaction. A field so a test can make the
	// COMMIT's outcome ambiguous; nil means tx.Commit.
	commit func(context.Context, pgx.Tx) error
}

// NewPG returns the store over pool.
func NewPG(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

var _ Store = (*PGStore)(nil)

// Role reads users.role. Under row-level security a user principal sees only
// its own row, so the api package reads it under authz.System: it is how a
// request's role is LEARNED, before any principal exists.
func (s *PGStore) Role(ctx context.Context, id int64) (authz.Role, error) {
	var role string
	err := s.pool.QueryRow(ctx, `SELECT role FROM users WHERE id=$1`, id).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	switch r := authz.Role(role); r {
	case authz.RoleAdmin, authz.RoleMember:
		return r, nil
	default:
		return "", fmt.Errorf("users: user %d has unknown role %q", id, role)
	}
}

// FirstAdmin is the lowest-id ENABLED admin PERSON: the owner the server's
// Claude pool keeps its shared account state under — its rate-limit and
// auth-failure marks and the usage poller's readings
// (credentials.Plane.EnvPoolOwner). An admin's own Claude accounts ARE that
// pool, so nothing personal of theirs is ever kept under the same id. It is
// derived rather than fixed at user 1, so a demoted user 1's own accounts are
// not steered by the pool's marks. guardLastAdmin keeps at least one enabled
// admin, so ErrNotFound is a database with none at all.
func (s *PGStore) FirstAdmin(ctx context.Context) (int64, error) {
	var id int64
	err := s.pool.QueryRow(sys(ctx),
		`SELECT id FROM users WHERE kind = 'person' AND role = 'admin' AND disabled_at IS NULL ORDER BY id LIMIT 1`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

// Account reads users.role and users.kind and the person's team_members rows
// in one statement. Like Role, the api package calls it under authz.System:
// it is how a request LEARNS who it is. An unknown role or team role is an
// error, never a guess.
func (s *PGStore) Account(ctx context.Context, id int64) (Account, error) {
	var role, kind string
	var teams []int64
	var roles []string
	err := s.pool.QueryRow(ctx, `SELECT u.role, u.kind,
			COALESCE(array_agg(m.team_id ORDER BY m.team_id) FILTER (WHERE m.team_id IS NOT NULL), '{}'),
			COALESCE(array_agg(m.role ORDER BY m.team_id) FILTER (WHERE m.team_id IS NOT NULL), '{}')
		FROM users u LEFT JOIN team_members m ON m.user_id = u.id
		WHERE u.id = $1 GROUP BY u.id`, id).Scan(&role, &kind, &teams, &roles)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, err
	}
	r := authz.Role(role)
	if r != authz.RoleAdmin && r != authz.RoleMember {
		return Account{}, fmt.Errorf("users: user %d has unknown role %q", id, role)
	}
	var a Account
	a.Role = r
	switch kind {
	case KindPerson:
	case KindTeam:
		a.Team = true
	case KindGuest:
		a.Guest = true
	default:
		return Account{}, fmt.Errorf("users: user %d has unknown kind %q", id, kind)
	}
	ms := make([]authz.Membership, len(teams))
	for i := range teams {
		ms[i] = authz.Membership{Team: teams[i], Role: authz.TeamRole(roles[i])}
	}
	if a.Teams, err = authz.NewMemberships(ms); err != nil {
		return Account{}, fmt.Errorf("users: user %d: %w", id, err)
	}
	return a, nil
}

// PersonIDs is THE "owners who are people" predicate, as a subquery: every
// users-table read outside this package that yields a user to act as, notify,
// look up by name or authenticate a credential for filters through it
// (`<col> IN (` + users.PersonIDs + `)`). A team (users.kind = 'team') owns
// things and is never acted as: a per-owner background loop that met one
// would build a principal for it, and authz.WithPrincipal refuses that.
// TestEveryUsersReadIsLedgered pins every users-table read in the module to a
// class, and requires the person-only class to use this.
const PersonIDs = `SELECT id FROM public.users WHERE kind = 'person'`

// EnabledPersonIDs is PersonIDs narrowed to people who are NOT DISABLED: THE
// predicate for a credential that is honoured on every use without a sign-in
// (a mirror host's token, a flow runner's token) and for a per-owner loop that
// should not act for a disabled account. It is PersonIDs plus one clause, so
// the person rule stays in one place.
//
// 🔴 A DISABLED OWNER IS CHECKED ON EVERY READ, NOT ONLY AT THE DISABLE. A
// disable also revokes the user's mirror tokens (SetDisabledAs), but a
// credential minted in the moment around a disable, or a table no disable
// path revokes, is still refused here (#681). It names PERSONS: when a team
// can own a credential (team sharing phase 2b), that door widens its own
// owner set, and a team is never disabled through this column.
const EnabledPersonIDs = PersonIDs + ` AND disabled_at IS NULL`

// EnabledPersonOrTeamIDs is EnabledPersonIDs WIDENED BY TEAMS: the owner set
// of a credential that a TEAM may own and that is honoured without a sign-in
// — a team host's mirror token (team sharing phase 2b.2;
// internal/mirror PGStore.Authenticate and TokenLive). It is EnabledPersonIDs
// plus a team arm, so the person rule — and its disabled clause (#681) — stays
// in one place: a disabled PERSON is still out. A team has no disabled_at
// (users_team_no_login); a team token held by a person who was disabled or
// left is the rotate mark's case (mirror_tokens.rotate_at), not this filter's.
//
// 🔴 NEVER WIDEN EnabledPersonIDs ITSELF. Its other readers (the focus
// refresher, the flow runner token, plugin tokens and pairing) must not
// yield a team.
const EnabledPersonOrTeamIDs = EnabledPersonIDs + ` UNION ALL SELECT id FROM public.users WHERE kind = 'team'`

// The two kinds of users row (migration 0126).
const (
	KindPerson = "person"
	KindTeam   = "team"
	// KindGuest is a guest account (migration 0212; CreateGuest).
	KindGuest = "guest"
)

// sys is the store's one authz.System call. See the package doc.
func sys(ctx context.Context) context.Context { return authz.System(ctx) }

const userCols = `id, COALESCE(gotrue_sub::text, ''), COALESCE(email, ''), display_name, disabled_at, sessions_not_before, signed_out_at`

func scanUser(row pgx.Row) (User, error) {
	var u User
	if err := row.Scan(&u.ID, &u.GotrueSub, &u.Email, &u.DisplayName, &u.DisabledAt, &u.SessionsNotBefore, &u.SignedOutAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, err
	}
	return u, nil
}

// BySub returns the user bound to GoTrue subject sub.
func (s *PGStore) BySub(ctx context.Context, sub string) (User, error) {
	if !looksLikeUUID(sub) {
		// gotrue_sub is a UUID column; a non-UUID sub would be a cast error,
		// which must read as "no such user", not as a 500.
		return User{}, ErrNotFound
	}
	return scanUser(s.pool.QueryRow(sys(ctx), `SELECT `+userCols+` FROM users WHERE gotrue_sub = $1::uuid AND `+signInKinds, sub))
}

// ByID returns user id, a PERSON or a GUEST (signInKinds): a team row
// (migration 0126) is ErrNotFound here, as it is to BySub and IDByEmail, so no
// sign-in, session or admin action can resolve to one. Teams are read through
// teams.go.
func (s *PGStore) ByID(ctx context.Context, id int64) (User, error) {
	return scanUser(s.pool.QueryRow(sys(ctx), `SELECT `+userCols+` FROM users WHERE id = $1 AND `+signInKinds, id))
}

// signInKinds is the users rows that sign in: a person, and a guest
// (migration 0212), who signs in with their own password and then reaches
// only what internal/api's guestRoutes let them. Never a team.
const signInKinds = `kind IN ('person', 'guest')`

// SetDisabled sets (or clears) disabled_at and returns the updated row.
// Disabling an already-disabled user keeps its original timestamp.
//
// 🔴 DISABLING THE LAST ENABLED ADMIN IS REFUSED (ErrLastAdmin), for the reason
// SetRole refuses demoting it: nobody would be left who can reach /admin to undo
// it. The check runs under guardLastAdmin's lock (accounts PR 5).
//
// 🔴 A DISABLE ALSO MOVES sessions_not_before TO NOW, AND AN ENABLE LEAVES IT.
// A GoTrue unban resurrects every pre-ban session (migration 0010), so the
// session tier's cutoff is what keeps a disable from being undone by an enable.
//
// 🔴 A DISABLE ALSO REVOKES EVERY PERSONAL API TOKEN THE USER HOLDS, in the
// same transaction (SetDisabledAs → revokeAPITokensTx; accounts PR 6).
// Without it, re-enabling the user brought every old token back to life —
// including one that leaked, which is often WHY the user was disabled. An
// enable revokes nothing and restores nothing: the user mints new tokens.
// The user's MIRROR HOST tokens and FLOW RUNNER tokens are revoked the same
// way, in the same transaction (revokeMirrorTokensTx, revokeRunnerTokensTx;
// #681), and their hosts' open mirror connections end at the next token
// recheck (mirror.TokenRecheck).
func (s *PGStore) SetDisabled(ctx context.Context, id int64, disabled bool) (User, error) {
	return s.SetDisabledAs(ctx, nil, id, disabled)
}

// ResetCredentials is a password reset's database half: in ONE transaction it
// moves user id's session cutoff to clock_timestamp() — every GoTrue token
// issued at or before it is refused from now on
// (TestAResetEndsOtherDevicesAccessTokensAtOnce) — and revokes every live
// personal API token the user holds (accounts PR 6;
// TestAPasswordResetRevokesTheUsersAPITokens) and every flow-runner token, as
// the server recovery does (ResetFactors). It returns the cutoff.
//
// ⚠ "SIGN OUT EVERYWHERE" IS NOT THIS: it ends GoTrue sessions only, and the
// /account page says so next to its button.
func (s *PGStore) ResetCredentials(ctx context.Context, id int64) (time.Time, error) {
	ctx = sys(ctx)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The credentials lock FIRST — see LockCredentialsTx for the order rule.
	if err := LockCredentialsTx(ctx, tx, id); err != nil {
		return time.Time{}, err
	}
	var t time.Time
	err = tx.QueryRow(ctx, `UPDATE users SET sessions_not_before = clock_timestamp() WHERE id = $1
		RETURNING sessions_not_before`, id).Scan(&t)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	if err := revokeAPITokensTx(ctx, tx, id); err != nil {
		return time.Time{}, err
	}
	if err := revokeRunnerTokensTx(ctx, tx, id); err != nil {
		return time.Time{}, err
	}
	if _, err := deleteDevicesTx(ctx, tx, id); err != nil {
		return time.Time{}, err
	}
	return t, tx.Commit(ctx)
}

// RecordSignOutEverywhere stamps user id's signed_out_at with
// clock_timestamp() — never lowering it — and returns it: the durable record
// of a "sign out everywhere" that the send queue's delivery checks
// (migration 0019). It moves nothing else: sessions_not_before, the API
// tokens and GoTrue are the session tier's.
//
// 🔴 AND IT DELETES THE USER'S PAIRED PHONES (deleteDevicesTx), in the same
// transaction, under the credentials lock taken first. Every phone that exists
// at this moment was paired by a sign-in at or before it, so the rule the
// device credential is checked by would refuse each one anyway; deleting them
// also stops their pushes, frees the 20-device cap and takes them off
// Account → Devices (docs/decisions.md).
func (s *PGStore) RecordSignOutEverywhere(ctx context.Context, id int64) (time.Time, error) {
	ctx = sys(ctx)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := LockCredentialsTx(ctx, tx, id); err != nil {
		return time.Time{}, err
	}
	var t time.Time
	err = tx.QueryRow(ctx, `UPDATE users SET signed_out_at = greatest(signed_out_at, clock_timestamp())
		WHERE id = $1 RETURNING signed_out_at`, id).Scan(&t)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	if _, err := deleteDevicesTx(ctx, tx, id); err != nil {
		return time.Time{}, err
	}
	return t, tx.Commit(ctx)
}

// SetDisabledAs is SetDisabled that, when by is non-nil, writes the
// user.disable / user.enable audit row in the SAME transaction as the change.
// A disable also revokes the user's pending invites, in that transaction.
func (s *PGStore) SetDisabledAs(ctx context.Context, by *Actor, id int64, disabled bool) (User, error) {
	ctx = sys(ctx)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// FIRST, in both directions — see lockAccountWritersTx.
	if err := lockAccountWritersTx(ctx, tx); err != nil {
		return User{}, err
	}
	q := `UPDATE users SET disabled_at = NULL WHERE id = $1 RETURNING ` + userCols
	action := "user.enable"
	if disabled {
		// The credentials lock FIRST, before guardLastAdmin's row locks and
		// before the cutoff is stamped — see LockCredentialsTx for the order
		// rule (a deadlock and a stale cutoff are what the other order cost).
		if err := LockCredentialsTx(ctx, tx, id); err != nil {
			return User{}, err
		}
		if err := guardLastAdmin(ctx, tx, id); err != nil {
			return User{}, err
		}
		// 🔴 clock_timestamp(), NOT now(): now() is the TRANSACTION's start,
		// taken before guardLastAdmin waited for its lock, so a token minted
		// during that wait would have been issued after the cutoff and
		// survived (TestTheDisableCutoffIsStampedAfterTheLockWait). No extra
		// margin: the session tier already refuses a token stamped with the
		// cutoff's own second (iat is whole seconds), and Postgres and GoTrue
		// share the cluster's NTP time; skew beyond a second is not
		// compensated.
		q = `UPDATE users SET disabled_at = COALESCE(disabled_at, clock_timestamp()), sessions_not_before = clock_timestamp()
			WHERE id = $1 RETURNING ` + userCols
		action = "user.disable"
	}
	u, err := scanUser(tx.QueryRow(ctx, q, id))
	if err != nil {
		return User{}, err
	}
	if disabled {
		actor := Actor{Via: "system"}
		if by != nil {
			actor = *by
		}
		if err := revokePendingInvitesOf(ctx, tx, actor, id, "creator disabled"); err != nil {
			return User{}, err
		}
		// Every paired phone (0039), in THIS transaction.
		if _, err := deleteDevicesTx(ctx, tx, id); err != nil {
			return User{}, err
		}
		// Accounts PR 6: every live personal API token, in THIS transaction.
		if err := revokeAPITokensTx(ctx, tx, id); err != nil {
			return User{}, err
		}
		// #681: every live mirror host token, in THIS transaction.
		if err := revokeMirrorTokensTx(ctx, tx, id); err != nil {
			return User{}, err
		}
		// Team sharing 2b.2: the host tokens of every team this person
		// operates or manages are MARKED ROTATE (never revoked: D-1113 #6),
		// in THIS transaction. A disable does not touch memberships, so
		// without this a disabled operator would leave no mark.
		if err := markRotateForDisableTx(ctx, tx, id); err != nil {
			return User{}, err
		}
		// And every live flow runner token, in THIS transaction.
		if err := revokeRunnerTokensTx(ctx, tx, id); err != nil {
			return User{}, err
		}
	}
	if by != nil {
		if err := auditInsert(ctx, tx, *by, action, UserObject(id), nil); err != nil {
			return User{}, err
		}
	}
	return u, tx.Commit(ctx)
}

// revokeAPITokensTx revokes every live personal API token (accounts PR 6) of
// user id inside tx. EVERY disable path must call it in the disable's own
// transaction — it is one helper so a second disable writer is one call.
//
// 🔴 THE CALLER MUST ALREADY HOLD LockCredentialsTx, TAKEN AS ITS TRANSACTION'S
// FIRST STATEMENT. apitokens.Create takes the same lock and then re-reads the
// user's disabled_at and session cutoff, so a mint racing a disable or a reset
// either commits before this revoke (and is revoked by it) or waits for the
// whole transaction (and is refused). Without the lock a token inserted after
// this UPDATE ran but before the commit survived.
func revokeAPITokensTx(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := tx.Exec(ctx, `UPDATE api_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, id)
	return err
}

// revokeMirrorTokensTx revokes every live mirror host token (internal/mirror,
// migration 0008) user id owns inside tx: a disable's half of #681, so a
// re-enable brings none of them back (the user mints new ones, as for API
// tokens). The other half is mirror's own read, users.EnabledPersonIDs, which
// refuses a disabled owner's token whether or not this ran — and which is
// what ends a host's LIVE connection: its recheck (mirror.Service.watchToken)
// reads TokenLive, which filters through it. Raw SQL for the
// revokeAPITokensTx reason: internal/mirror imports this package.
func revokeMirrorTokensTx(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := tx.Exec(ctx, `UPDATE mirror_tokens SET revoked_at = now() WHERE owner_id = $1 AND revoked_at IS NULL`, id)
	return err
}

// revokeRunnerTokensTx revokes every live flow runner token (internal/flows)
// user id owns inside tx, so a re-enable brings none of them back (the rule
// above SetDisabled). flows.AuthenticateRunner refuses a disabled owner's
// token on its own (users.EnabledPersonIDs); this is what keeps the token dead
// AFTER the enable. Raw SQL for the revokeAPITokensTx reason: internal/flows
// imports this package.
func revokeRunnerTokensTx(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := tx.Exec(ctx, `UPDATE flow_runner_tokens SET revoked_at = now() WHERE owner_id = $1 AND revoked_at IS NULL`, id)
	return err
}

// deleteDevicesTx deletes every paired phone (internal/devices) user id holds
// inside tx: a disable, a password reset and a Sign out everywhere each end
// every phone's credential. The phones' push subscriptions go with them (ON
// DELETE CASCADE).
//
// 🔴 AND EVERY BROWSER PUSH SUBSCRIPTION OF THE USER, in the same statement
// order (devices first, then push rows, as the cascade and the push store's
// writers take them). A browser subscription is bound to no session: one a
// stolen session registered (an attacker's endpoint) kept receiving the
// user's notifications — task titles, ask questions — after Sign out
// everywhere, a password reset or a disable. The person's own browsers ask
// to be turned on again (Account → Notifications). An unspent pairing code is left to expire (a minute): the
// session that minted it signed in at or before the cut, so the redeem's own
// rule refuses it. Raw SQL for the revokeAPITokensTx reason: internal/devices
// imports this package. It returns how many phones went.
//
// 🔴 A DELETED PHONE WITH A STEP-UP KEY MARKS ITS ACCOUNT (had_strong_factor_at)
// in this same statement: migration 0190's trigger on devices, which covers
// every SQL that changes the table, this one included. So a delete-everything
// path reached with the password alone (Sign out everywhere) can never leave
// an account that had a step-up phone unmarked.
func deleteDevicesTx(ctx context.Context, tx pgx.Tx, id int64) (int, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM devices WHERE owner_id = $1`, id)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM push_subscriptions WHERE owner_id = $1 AND kind = 'browser'`, id); err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// accountWritersLockClass is the first key of the ONE advisory lock that
// serialises the admin account writers.
const accountWritersLockClass int32 = 0x6d756163 // "muac"

// lockAccountWritersTx takes the account-writers lock for the rest of tx. It
// is the FIRST statement of every admin writer that locks a row and then
// writes an audit row: SetDisabledAs (disable AND enable), SetRole (demote AND
// promote) and RevokeInvite.
//
// 🔴 WITHOUT IT THOSE WRITERS DEADLOCKED AGAINST EACH OTHER, with no token
// involved (measured, review round 5; Postgres's own report): an enable or a
// promote holds the TARGET's row and then needs FOR KEY SHARE on the ACTING
// admin's row (its audit row's foreign key), while a disable or a demote holds
// FOR UPDATE on every enabled admin — the actor included — and then wants the
// target's row. RevokeInvite had the same shape against a disable's
// pending-invite revoke (invite row then actor row, versus admin rows then
// invite rows; 5 deadlocks in 5 stress runs). They are rare, short, admin-only transactions, so one lock for
// all of them costs nothing that matters and leaves no order to get wrong.
//
// Order, everywhere: this lock → LockCredentialsTx → rows.
// TestCredentialWritersNeverDeadlock runs them all at once.
func lockAccountWritersTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, 0)`, accountWritersLockClass)
	return err
}

// credentialsLockClass is the first key of the per-user advisory lock that
// serialises minting a personal API token against revoking them all. The
// two-int form keeps it out of the migration lock's single-bigint keyspace.
const credentialsLockClass int32 = 0x6d75746b // "mutk"

// LockCredentialsTx takes user id's credentials lock for the rest of tx.
//
// ⚠ AN ADVISORY LOCK, NOT `SELECT … FROM users FOR SHARE`: apitokens.Create
// runs as the USER, and under row-level security a locking read of the user's
// own row returns NO row (0009 gives users no UPDATE policy, and FOR SHARE is
// checked against UPDATE policies — measured: 0 rows). An advisory lock needs
// no row and no policy.
//
// 🔴 ORDER RULE: A TRANSACTION THAT WRITES api_tokens OR devices TAKES THIS
// LOCK FIRST — before any users row lock and before any api_tokens, devices or
// device_pairing_codes row lock. The writers, enumerated
// (TestCredentialWritersNeverDeadlock runs them all against one admin and
// demands zero deadlocks):
//
//   - apitokens.Create      lock → reads users → INSERT api_tokens, audit_log
//   - apitokens.Revoke      lock → token row FOR UPDATE → UPDATE, audit_log
//   - SetDisabledAs (disable) lockAccountWritersTx → lock → guardLastAdmin (FOR
//     UPDATE on every enabled admin) → UPDATE users → invites → DELETE
//     devices → UPDATE api_tokens → audit_log
//   - ResetCredentials      lock → UPDATE users → UPDATE api_tokens → DELETE
//     devices
//   - RecordSignOutEverywhere lock → UPDATE users → DELETE devices
//   - devices.Redeem        an UNLOCKED read of the code's owner → lock →
//     code row FOR UPDATE → reads users → UPDATE code, INSERT devices,
//     audit_log
//   - devices.Remove        lock → DELETE devices → audit_log
//   - push.ClaimNative      lock → the owner's push advisory lock → device row
//     FOR KEY SHARE → DELETE/INSERT push rows (whose foreign keys take KEY
//     SHARE on the device and the users row)
//
// NOT api_tokens writers, and deliberately outside the rule: the
// bring-your-own-credentials writers (internal/credentials Put*/Delete). Each
// writes user_credentials and an audit row, needing only FOR KEY SHARE on the
// owner's users row; nothing else writes user_credentials, so they can wait
// for a disable but hold nothing it wants. They are in the stress test all the
// same (0 deadlocks).
//
// and the one api_tokens writer that deliberately does NOT take it: apitokens.Authenticate's
// last_used_at stamp, a single autocommit UPDATE of one token row that takes
// no users lock (last_used_at is in no foreign key), so it can only ever wait,
// never hold-and-wait.
//
// Why first: Create and Revoke end by inserting rows whose foreign keys need
// FOR KEY SHARE on the user's row, and a disable holds FOR UPDATE on it. A
// disable that locked rows first and THEN waited for this lock deadlocked
// against a mint by an ADMIN — measured: SQLSTATE 40P01, the disable lost, the
// user stayed enabled with the minted token live. Taking it first also keeps
// the session cutoff honest: clock_timestamp() is stamped AFTER the wait for
// this lock (TestTheCutoffIsStampedAfterTheCredentialsLockWait).
func LockCredentialsTx(ctx context.Context, tx pgx.Tx, id int64) error {
	if id <= 0 || id > math.MaxInt32 {
		return fmt.Errorf("users: credentials lock: user id %d out of range", id)
	}
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, $2)`, credentialsLockClass, int32(id))
	return err
}

// IDByEmail returns the id of the user whose email is email (case-folded), and
// whether there is one. The sign-in limiter keys a KNOWN account's ceiling and
// its (account, address) backoff on this id (internal/api/signin_limiter.go).
func (s *PGStore) IDByEmail(ctx context.Context, email string) (int64, bool, error) {
	var id int64
	err := s.pool.QueryRow(sys(ctx), `SELECT id FROM users WHERE lower(email) = lower($1) AND `+signInKinds, strings.TrimSpace(email)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

// SessionState is what the session sweep re-reads for one user: whether it
// is disabled, and its session cutoff (migration 0010; moved by a disable, a
// password reset and the server recovery).
type SessionState struct {
	Disabled          bool
	SessionsNotBefore *time.Time
}

// SessionStateAmong reports, for each of ids that exists, its SessionState,
// in one query. An id with no row is absent from the result.
func (s *PGStore) SessionStateAmong(ctx context.Context, ids []int64) (map[int64]SessionState, error) {
	rows, err := s.pool.Query(sys(ctx), `SELECT id, disabled_at IS NOT NULL, sessions_not_before FROM users WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]SessionState, len(ids))
	for rows.Next() {
		var id int64
		var st SessionState
		if err := rows.Scan(&id, &st.Disabled, &st.SessionsNotBefore); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

// CreateClaimInvite stores a single-use claim invite binding a future GoTrue
// user to claimUserID, and REVOKES every earlier unredeemed claim invite for
// that user — so exactly one claim link is live at a time.
//
// It refuses (ErrAlreadyClaimed) when the user is already bound: re-binding
// the admin to a different login is not what a bootstrap is for.
func (s *PGStore) CreateClaimInvite(ctx context.Context, tokenHash []byte, claimUserID, createdBy int64, expiresAt time.Time) error {
	if len(tokenHash) != 32 {
		return fmt.Errorf("users: token hash must be 32 bytes, got %d", len(tokenHash))
	}
	ctx = sys(ctx)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var unbound bool
	if err := tx.QueryRow(ctx, `SELECT gotrue_sub IS NULL FROM users WHERE id = $1 AND kind = 'person' FOR UPDATE`, claimUserID).Scan(&unbound); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if !unbound {
		return ErrAlreadyClaimed
	}
	if _, err := tx.Exec(ctx, `UPDATE invites SET revoked_at = now()
		WHERE claim_user_id = $1 AND redeemed_at IS NULL AND revoked_at IS NULL`, claimUserID); err != nil {
		return err
	}
	var role string
	if err := tx.QueryRow(ctx, `SELECT role FROM users WHERE id = $1`, claimUserID).Scan(&role); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO invites (token_hash, role, created_by, expires_at, claim_user_id)
		VALUES ($1, $2, $3, $4, $5)`, tokenHash, role, createdBy, expiresAt, claimUserID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ClaimInviteLive reports whether tokenHash names a live claim invite. It is
// for rendering the form; RedeemClaim re-checks under a lock.
func (s *PGStore) ClaimInviteLive(ctx context.Context, tokenHash []byte) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(sys(ctx), `SELECT EXISTS (
		SELECT 1 FROM invites i JOIN users u ON u.id = i.claim_user_id
		WHERE i.token_hash = $1 AND i.redeemed_at IS NULL AND i.revoked_at IS NULL
		  AND i.expires_at > now() AND u.gotrue_sub IS NULL)`, tokenHash).Scan(&ok)
	return ok, err
}

// RedeemClaim redeems a claim invite in ONE transaction.
//
// 🔴 THE INVITE ROW IS LOCKED (FOR UPDATE) BEFORE create RUNS, AND THAT IS WHAT
// MAKES THE LINK SINGLE-USE UNDER CONCURRENCY. Two redemptions of one token
// serialize on the lock; the second sees redeemed_at set and gets
// ErrInvalidInvite, having never called create — so GoTrue gets exactly one
// user (TestTheClaimLinkIsSingleUseUnderConcurrency).
//
// ⚠ THE users ROW IS LOCKED TOO, AND FOR A CLAIM EITHER LOCK ALONE SUFFICES —
// measured by mutation: removing one leaves that test green, removing both
// turns it red. The users lock is what stops two DIFFERENT links bound to one
// user both binding it; the invite lock is what single-use rests on for an
// invite with no claim user (accounts PR 5). Neither is decoration.
//
// create makes the GoTrue user and returns its subject. If anything after it
// fails, undo(sub) is called so a GoTrue user is not left behind with no muster
// row bound to it.
func (s *PGStore) RedeemClaim(ctx context.Context, tokenHash []byte, email string,
	create func(context.Context) (string, error), undo func(sub string)) (User, error) {
	ctx = sys(ctx)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var inviteID, uid int64
	err = tx.QueryRow(ctx, `SELECT id, claim_user_id FROM invites
		WHERE token_hash = $1 AND claim_user_id IS NOT NULL
		  AND redeemed_at IS NULL AND revoked_at IS NULL AND expires_at > now()
		FOR UPDATE`, tokenHash).Scan(&inviteID, &uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrInvalidInvite
	}
	if err != nil {
		return User{}, err
	}
	var unbound bool
	if err := tx.QueryRow(ctx, `SELECT gotrue_sub IS NULL FROM users WHERE id = $1 FOR UPDATE`, uid).Scan(&unbound); err != nil {
		return User{}, err
	}
	if !unbound {
		return User{}, ErrInvalidInvite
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
	u, err := scanUser(tx.QueryRow(ctx, `UPDATE users SET gotrue_sub = $2::uuid, email = $3
		WHERE id = $1 AND gotrue_sub IS NULL RETURNING `+userCols, uid, sub, strings.TrimSpace(email)))
	if err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE invites SET redeemed_at = now(), redeemed_by = $2 WHERE id = $1`, inviteID, uid); err != nil {
		return User{}, err
	}
	committed, err = s.commitDeciding(ctx, tx, sub, func(rctx context.Context) (bool, error) {
		var bound string
		err := s.pool.QueryRow(rctx, `SELECT COALESCE(gotrue_sub::text, '') FROM users WHERE id = $1`, uid).Scan(&bound)
		return bound == sub, err
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}

// commitDeciding commits a redeem transaction that has already created GoTrue
// user sub, and reports whether that user must be KEPT (true) or undone.
//
// 🔴 A FAILED COMMIT IS AN UNKNOWN OUTCOME, NOT A ROLLBACK. The server may have
// committed and the reply been lost; deleting the GoTrue user then would leave
// a muster row bound to a subject that no longer exists — that account locked
// out. So landed re-reads the row and the outcome is decided from what is there
// (TestAnAmbiguousCommitIsDecidedByRereadingTheRow): bound → kept, success;
// not bound → undo, the commit's error; re-read failed → still unknown, so the
// GoTrue user is kept (an orphan login is recoverable, a deleted bound one is
// not) and the error says so. Shared by the admin claim and invite redemption.
func (s *PGStore) commitDeciding(ctx context.Context, tx pgx.Tx, sub string, landed func(context.Context) (bool, error)) (bool, error) {
	commit := s.commit
	if commit == nil {
		commit = func(ctx context.Context, tx pgx.Tx) error { return tx.Commit(ctx) }
	}
	err := commit(ctx, tx)
	if err == nil {
		return true, nil
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	ok, rerr := landed(rctx)
	switch {
	case rerr == nil && ok:
		return true, nil
	case rerr != nil:
		return true, fmt.Errorf("users: commit outcome unknown (%v; re-read failed: %v) — the GoTrue user %s was kept", err, rerr, sub)
	}
	return false, err
}

func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
				return false
			}
		}
	}
	return true
}

// PasskeyVouchingSince is when this server started recording which passkeys
// may approve a step-up card (migration 0188, passkey_rules): a passkey with
// no record counts as added before that only when GoTrue created it earlier
// (internal/api passkey_enrol.go).
func (s *PGStore) PasskeyVouchingSince(ctx context.Context) (time.Time, error) {
	var at time.Time
	err := s.pool.QueryRow(sys(ctx), `SELECT vouching_since FROM passkey_rules WHERE singleton`).Scan(&at)
	return at, err
}

// HadStrongFactor reports whether account id has ever had a passkey or a
// phone with a step-up key (migration 0189, users.had_strong_factor_at): the
// enrolment gate's sticky tier (internal/api passkey_enrol.go).
func (s *PGStore) HadStrongFactor(ctx context.Context, id int64) (bool, error) {
	var at *time.Time
	err := s.pool.QueryRow(sys(ctx), `SELECT had_strong_factor_at FROM users WHERE id = $1`, id).Scan(&at)
	return at != nil, err
}

// HasStepUpPhone reports whether account id has a paired phone with a step-up
// key (internal/devices), read by id whoever asks: internal/api's one rule for
// the gated tier (accountHasStrongFactor) asks it about the acting admin and
// about the account acted on. Raw SQL for the deleteDevicesTx reason.
func (s *PGStore) HasStepUpPhone(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(sys(ctx), `SELECT EXISTS (SELECT 1 FROM devices WHERE owner_id = $1 AND stepup_pubkey IS NOT NULL)`, id).Scan(&ok)
	return ok, err
}

// MarkStrongFactor records that account id has a passkey or a phone with a
// step-up key; a mark already set is kept (its first time).
func (s *PGStore) MarkStrongFactor(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(sys(ctx), `UPDATE users SET had_strong_factor_at = now() WHERE id = $1 AND had_strong_factor_at IS NULL`, id)
	return err
}

// ResetFactors is the server recovery's database half (muster-server user
// reset-factors, internal/api ResetAccountFactors), in ONE transaction under
// the credentials lock: every paired phone of account id is deleted (their
// push subscriptions go with them), every session it has is ended
// (sessions_not_before) and every personal API and flow-runner token revoked
// (mirror host tokens are kept: they bind a host and decide no factor) — its
// mark is cleared, and the audit row
// "user.factors_reset" records by, how many phones went, that the sessions
// ended, and detail (the GoTrue half, done before: passkeys removed, whether
// a password was set). ErrNotFound when there is no such account (nothing
// written).
//
// 🔴 THE PHONES GO BEFORE THE MARK IS CLEARED: deleting a step-up phone marks
// the account (migration 0190's trigger), so the other order would leave it
// marked.
func (s *PGStore) ResetFactors(ctx context.Context, by Actor, id int64, detail map[string]any) (phones int, err error) {
	ctx = sys(ctx)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := LockCredentialsTx(ctx, tx, id); err != nil {
		return 0, err
	}
	var got int64
	err = tx.QueryRow(ctx, `UPDATE users SET sessions_not_before = clock_timestamp() WHERE id = $1 RETURNING id`, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if err := revokeAPITokensTx(ctx, tx, id); err != nil {
		return 0, err
	}
	if err := revokeRunnerTokensTx(ctx, tx, id); err != nil {
		return 0, err
	}
	if phones, err = deleteDevicesTx(ctx, tx, id); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET had_strong_factor_at = NULL WHERE id = $1`, id); err != nil {
		return 0, err
	}
	audit := map[string]any{"phones_removed": phones, "sessions_ended": true}
	for k, v := range detail {
		audit[k] = v
	}
	if err := AuditTx(ctx, tx, by, "user.factors_reset", UserObject(id), audit); err != nil {
		return 0, err
	}
	return phones, tx.Commit(ctx)
}

// ClearStrongFactor clears account id's mark: ONLY a completed password reset
// does (its link proves more than the password).
func (s *PGStore) ClearStrongFactor(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(sys(ctx), `UPDATE users SET had_strong_factor_at = NULL WHERE id = $1`, id)
	return err
}
