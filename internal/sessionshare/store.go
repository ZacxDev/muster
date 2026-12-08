package sessionshare

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
)

// PGStore is Store on Postgres.
type PGStore struct{ pool *pgxpool.Pool }

// NewPG is the store on pool.
func NewPG(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

// sys is ctx under the system principal: ByToken's read only
// (the System ledger, internal/authz ledger_test.go).
func sys(ctx context.Context) context.Context { return authz.System(ctx) }

const shareCols = `id, owner_id, host, session, window_id, tmux_server, kind, created_by, created_at, expires_at,
	revoked_at, ended_at, redeemed_at, coalesce(redeemed_by, 0), token_sha256, repointed_at, anon_opened_at`

func scanShare(row pgx.Row) (Share, string, error) {
	var s Share
	var kind, hash string
	var revoked, ended, redeemed, repointed, anon *time.Time
	err := row.Scan(&s.ID, &s.OwnerID, &s.Host, &s.Session, &s.Window, &s.TmuxServer, &kind, &s.CreatedBy, &s.CreatedAt, &s.ExpiresAt,
		&revoked, &ended, &redeemed, &s.RedeemedBy, &hash, &repointed, &anon)
	if errors.Is(err, pgx.ErrNoRows) {
		return Share{}, "", ErrNotFound
	}
	if err != nil {
		return Share{}, "", err
	}
	s.Kind = Kind(kind)
	if revoked != nil {
		s.RevokedAt = *revoked
	}
	if ended != nil {
		s.EndedAt = *ended
	}
	if redeemed != nil {
		s.RedeemedAt = *redeemed
	}
	if repointed != nil {
		s.RepointedAt = *repointed
	}
	if anon != nil {
		s.AnonOpenedAt = *anon
	}
	return s, hash, nil
}

// liveWhere is the SQL form of Share.LiveAt, at the database's clock.
const liveWhere = `revoked_at IS NULL AND ended_at IS NULL AND expires_at > now()`

// repointableWhere is the SQL form of Share.RepointableAt, at the database's
// clock: ended (its window went away), not revoked, not re-pointed, not
// expired.
const repointableWhere = `ended_at IS NOT NULL AND revoked_at IS NULL AND repointed_at IS NULL AND expires_at > now()`

// audit writes one audit row in tx, as the principal on ctx (audit_log's
// self_append policy: user_id is the principal's own).
func audit(ctx context.Context, tx pgx.Tx, action string, s Share, extra map[string]any) error {
	p, _ := authz.From(ctx)
	detail := map[string]any{"host": s.Host, "session": s.Session, "window": s.Window, "kind": string(s.Kind),
		"expires_at": s.ExpiresAt.UTC().Format(time.RFC3339)}
	for k, v := range extra {
		detail[k] = v
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_log (user_id, via, action, object, detail)
		VALUES (nullif(current_setting('muster.uid', true), '')::bigint, $1, $2, $3, $4::jsonb)`,
		string(p.Via), action, Object(s.ID), string(b))
	return err
}

// Object is a link's audit object: "session-share:<id>".
func Object(id int64) string { return "session-share:" + strconv.FormatInt(id, 10) }

// The audit actions.
const (
	ActionCreate = "session.share.create"
	ActionRevoke = "session.share.revoke"
	ActionRedeem = "session.share.redeem"
	ActionEnd    = "session.share.end"
	// ActionRepoint: the owner pointed an ended link at their session's
	// current window (Repoint), written on the NEW row's object, naming the
	// row it replaced and the window it was on.
	ActionRepoint = "session.share.repoint"
	// ActionWatch: a full link's first watch without an account (MarkWatched),
	// the owner's row; its holder is anonymous, and the link stays unbound.
	ActionWatch = "session.share.watch"
	// ActionGuestSend and ActionGuestAnswer: a guest typed into the session,
	// or answered one of its asks (AuditGuest).
	ActionGuestSend   = "session.share.guest.send"
	ActionGuestAnswer = "session.share.guest.answer"
	// ActionGuestPreviewHandoff: muster handed a link's holder a preview
	// hand-off on the owner's viewer plugin (internal/api session_preview.go),
	// written by muster itself when it mints one — never from a plugin's
	// report.
	ActionGuestPreviewHandoff = "session.share.guest.preview.handoff"
)

// Create makes a link (see Store).
func (st *PGStore) Create(ctx context.Context, t Target, kind Kind, ttl time.Duration) (Share, error) {
	if !kind.Valid() {
		return Share{}, fmt.Errorf("sessionshare: unknown kind %q", kind)
	}
	if !ValidLifetime(ttl) {
		return Share{}, ErrBadLifetime
	}
	if t.TmuxServer == "" || mirror.CleanTmuxServer(t.TmuxServer) != t.TmuxServer {
		return Share{}, ErrNoTmuxServer
	}
	token, err := NewToken()
	if err != nil {
		return Share{}, err
	}
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return Share{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM session_shares
		WHERE owner_id = nullif(current_setting('muster.uid', true), '')::bigint
		  AND host = $1 AND session = $2 AND window_id = $3 AND `+liveWhere, t.Host, t.Session, t.Window).Scan(&n); err != nil {
		return Share{}, err
	}
	if n >= MaxLivePerWindow {
		return Share{}, ErrTooMany
	}
	s, _, err := scanShare(tx.QueryRow(ctx, `INSERT INTO session_shares (host, session, window_id, tmux_server, kind, token_sha256, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, now() + make_interval(secs => $7))
		RETURNING `+shareCols, t.Host, t.Session, t.Window, t.TmuxServer, string(kind), TokenHash(token), ttl.Seconds()))
	if err != nil {
		return Share{}, err
	}
	if err := audit(ctx, tx, ActionCreate, s, nil); err != nil {
		return Share{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Share{}, err
	}
	s.Token = token
	return s, nil
}

// Live is every live link of the caller's (see Store).
func (st *PGStore) Live(ctx context.Context) ([]Share, error) {
	rows, err := st.pool.Query(ctx, `SELECT `+shareCols+` FROM session_shares
		WHERE owner_id = nullif(current_setting('muster.uid', true), '')::bigint AND `+liveWhere+`
		ORDER BY id LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Share
	for rows.Next() {
		s, _, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListForWindow lists the caller's live links to one window (see Store).
func (st *PGStore) ListForWindow(ctx context.Context, host, session, window string) ([]Share, error) {
	rows, err := st.pool.Query(ctx, `SELECT `+shareCols+` FROM session_shares
		WHERE owner_id = nullif(current_setting('muster.uid', true), '')::bigint
		  AND host = $1 AND session = $2 AND window_id = $3 AND `+liveWhere+`
		ORDER BY created_at DESC, id DESC LIMIT $4`, host, session, window, MaxLivePerWindow)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Share
	for rows.Next() {
		s, _, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// callerOwner is the id of the person ctx acts as, for the reads and writes
// below that run under the system principal and so name their owner
// explicitly; false for no principal, the system itself, or nobody.
func callerOwner(ctx context.Context) (int64, bool) {
	p, ok := authz.From(ctx)
	if !ok || p.All() || p.UserID <= 0 {
		return 0, false
	}
	return p.UserID, true
}

// boundAccountLive is the SQL that a re-pointable link's bound account, if it
// has one, is not removed (migration 0218): a full link bound to a guest that
// was removed — under the pre-0224 rule, which counted a window's end, or by
// an older replica during a rolling deploy — can bind nobody again, so it is
// neither listed nor re-pointed.
const boundAccountLive = `(redeemed_by IS NULL OR EXISTS (SELECT 1 FROM users u WHERE u.id = redeemed_by AND u.removed_at IS NULL))`

// ListRepointable lists the caller's re-pointable links on one session (see
// Store). It reads under the system principal (users' row-level security
// shows nobody another person's row, and whether the bound account was
// removed is part of the answer), naming the caller as the owner.
func (st *PGStore) ListRepointable(ctx context.Context, host, session string) ([]Share, error) {
	owner, ok := callerOwner(ctx)
	if !ok {
		return nil, nil
	}
	return st.repointable(ctx, owner, `AND host = $2 AND session = $3`, host, session)
}

// ListRepointableAll lists every re-pointable link of the caller's, on any
// host and session (see Store).
func (st *PGStore) ListRepointableAll(ctx context.Context) ([]Share, error) {
	owner, ok := callerOwner(ctx)
	if !ok {
		return nil, nil
	}
	return st.repointable(ctx, owner, ``)
}

func (st *PGStore) repointable(ctx context.Context, owner int64, where string, args ...any) ([]Share, error) {
	rows, err := st.pool.Query(sys(ctx), `SELECT `+shareCols+` FROM session_shares
		WHERE owner_id = $1 `+where+` AND `+repointableWhere+` AND `+boundAccountLive+`
		ORDER BY created_at DESC, id DESC LIMIT 100`, append([]any{owner}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Share
	for rows.Next() {
		s, _, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Repoint points the caller's re-pointable link at t (see Store).
//
// 🔴 IT RUNS UNDER THE SYSTEM PRINCIPAL, NAMING THE OWNER EXPLICITLY, as
// BindTx does: the bound account's users row is another person's, which
// row-level security never shows the owner, and it must be read and held.
// Every statement names owner_id = the caller, so another owner's link is not
// found exactly as under row-level security.
//
// 🔴 THE OLD ROW IS LOCKED AND RE-CHECKED (repointableWhere, FOR UPDATE)
// BEFORE ANYTHING IS WRITTEN, and its bound account is held FOR KEY SHARE and
// must not be removed (ErrBoundAccountRemoved): a removal in progress
// (RemoveGuest, FOR UPDATE) is waited for and its result read, and a removal
// after this commits re-checks and finds the new live link holding the guest.
// The token hash moves to the new row in the same transaction (the old row's
// is replaced first, so the unique index never sees two).
func (st *PGStore) Repoint(ctx context.Context, id int64, t Target) (Share, error) {
	if t.TmuxServer == "" || mirror.CleanTmuxServer(t.TmuxServer) != t.TmuxServer {
		return Share{}, ErrNoTmuxServer
	}
	owner, ok := callerOwner(ctx)
	if !ok {
		return Share{}, ErrNotRepointable
	}
	via := "session"
	if p, ok := authz.From(ctx); ok {
		via = string(p.Via)
	}
	dead, err := NewToken()
	if err != nil {
		return Share{}, err
	}
	ctx = sys(ctx)
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return Share{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, hash, err := scanShare(tx.QueryRow(ctx, `SELECT `+shareCols+` FROM session_shares
		WHERE id = $1 AND owner_id = $2 AND `+repointableWhere+` FOR UPDATE`, id, owner))
	if errors.Is(err, ErrNotFound) {
		return Share{}, ErrNotRepointable
	}
	if err != nil {
		return Share{}, err
	}
	if old.Host != t.Host || old.Session != t.Session {
		return Share{}, ErrOtherSession
	}
	if old.RedeemedBy > 0 {
		var bound int64
		if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 AND removed_at IS NULL FOR KEY SHARE`, old.RedeemedBy).Scan(&bound); errors.Is(err, pgx.ErrNoRows) {
			return Share{}, ErrBoundAccountRemoved
		} else if err != nil {
			return Share{}, err
		}
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM session_shares
		WHERE owner_id = $4 AND host = $1 AND session = $2 AND window_id = $3 AND `+liveWhere, t.Host, t.Session, t.Window, owner).Scan(&n); err != nil {
		return Share{}, err
	}
	if n >= MaxLivePerWindow {
		return Share{}, ErrTooMany
	}
	if _, err := tx.Exec(ctx, `UPDATE session_shares SET repointed_at = now(), token_sha256 = $2 WHERE id = $1`, old.ID, TokenHash(dead)); err != nil {
		return Share{}, err
	}
	var redeemedBy *int64
	if old.RedeemedBy > 0 {
		redeemedBy = &old.RedeemedBy
	}
	var redeemedAt, anonAt *time.Time
	if !old.RedeemedAt.IsZero() {
		redeemedAt = &old.RedeemedAt
	}
	if !old.AnonOpenedAt.IsZero() {
		anonAt = &old.AnonOpenedAt
	}
	// The binding, the expiry and the creation are the old row's: re-pointing
	// never extends a link, and the account it was bound to keeps it.
	s, _, err := scanShare(tx.QueryRow(ctx, `INSERT INTO session_shares
		(owner_id, host, session, window_id, tmux_server, kind, token_sha256, created_by, created_at, expires_at, redeemed_at, redeemed_by, anon_opened_at)
		VALUES ($13, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING `+shareCols, t.Host, t.Session, t.Window, t.TmuxServer, string(old.Kind), hash, old.CreatedBy, old.CreatedAt, old.ExpiresAt,
		redeemedAt, redeemedBy, anonAt, owner))
	if err != nil {
		return Share{}, err
	}
	if err := auditAs(ctx, tx, owner, via, ActionRepoint, s, map[string]any{"repointed_from": old.ID, "from_window": old.Window,
		"from_tmux_server": old.TmuxServer, "tmux_server": s.TmuxServer, "redeemed_by": old.RedeemedBy}); err != nil {
		return Share{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Share{}, err
	}
	return s, nil
}

// Revoke revokes the caller's link (see Store): a live one, or a re-pointable
// one.
func (st *PGStore) Revoke(ctx context.Context, id int64) (Share, error) {
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return Share{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s, _, err := scanShare(tx.QueryRow(ctx, `UPDATE session_shares SET revoked_at = now()
		WHERE id = $1 AND ((`+liveWhere+`) OR (`+repointableWhere+`)) RETURNING `+shareCols, id))
	if err != nil {
		return Share{}, err
	}
	if err := audit(ctx, tx, ActionRevoke, s, nil); err != nil {
		return Share{}, err
	}
	return s, tx.Commit(ctx)
}

// End marks link id over (see Store), under the system principal: muster saw
// its window close, which is no one's write — the link's holder (a grant's
// redeemer) may observe it as well as its owner. The audit row is the owner's.
func (st *PGStore) End(ctx context.Context, id int64) error {
	ctx = sys(ctx)
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s, _, err := scanShare(tx.QueryRow(ctx, `UPDATE session_shares SET ended_at = now()
		WHERE id = $1 AND `+liveWhere+` RETURNING `+shareCols, id))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := auditAs(ctx, tx, s.OwnerID, "session", ActionEnd, s, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// MarkOpened records a read link's first open (see Store).
func (st *PGStore) MarkOpened(ctx context.Context, id int64) error {
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s, _, err := scanShare(tx.QueryRow(ctx, `UPDATE session_shares SET redeemed_at = now()
		WHERE id = $1 AND kind = 'read' AND redeemed_at IS NULL AND `+liveWhere+` RETURNING `+shareCols, id))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := audit(ctx, tx, ActionRedeem, s, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// MarkWatched records a full link's first watch without an account (see
// Store), under the system principal (its holder has no account; the audit
// row is the owner's, as AuditGuest writes one).
func (st *PGStore) MarkWatched(ctx context.Context, id int64) error {
	ctx = sys(ctx)
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s, _, err := scanShare(tx.QueryRow(ctx, `UPDATE session_shares SET anon_opened_at = now()
		WHERE id = $1 AND kind = 'full' AND anon_opened_at IS NULL AND `+liveWhere+` RETURNING `+shareCols, id))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := auditAs(ctx, tx, s.OwnerID, "session-link", ActionWatch, s, map[string]any{"anonymous": true}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ByToken reads one LIVE link by its token's hash (see Store). The token's
// shape is checked first, so a malformed one never reaches the database.
func (st *PGStore) ByToken(ctx context.Context, token string) (Share, error) {
	if !TokenShapeOK(token) {
		return Share{}, ErrNotFound
	}
	want := TokenHash(token)
	s, got, err := scanShare(st.pool.QueryRow(sys(ctx), `SELECT `+shareCols+` FROM session_shares
		WHERE token_sha256 = $1 AND `+liveWhere, want))
	if err != nil {
		return Share{}, err
	}
	// The row's hash is compared again, in constant time: the index found it,
	// and nothing about the comparison's timing depends on how much of the
	// presented token was right.
	if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return Share{}, ErrNotFound
	}
	s.Token = token
	return s, nil
}

// --- full-access links --------------------------------------------------------

// Redeem binds a live full link to person (see Store).
func (st *PGStore) Redeem(ctx context.Context, token string, person int64) (Share, error) {
	tx, err := st.pool.Begin(sys(ctx))
	if err != nil {
		return Share{}, err
	}
	defer func() { _ = tx.Rollback(sys(ctx)) }()
	s, err := st.BindTx(sys(ctx), tx, token, person)
	if err != nil {
		return Share{}, err
	}
	return s, tx.Commit(sys(ctx))
}

// BindTx binds a live full link to person in tx (see Store). ctx must act
// under the system principal (Redeem's, users.CreateGuest's).
func (st *PGStore) BindTx(ctx context.Context, tx pgx.Tx, token string, person int64) (Share, error) {
	if !TokenShapeOK(token) || person <= 0 {
		return Share{}, ErrNotFound
	}
	want := TokenHash(token)
	s, got, err := scanShare(tx.QueryRow(ctx, `SELECT `+shareCols+` FROM session_shares
		WHERE token_sha256 = $1 AND kind = 'full' AND `+liveWhere+` FOR UPDATE`, want))
	if err != nil {
		return Share{}, err
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return Share{}, ErrNotFound
	}
	switch {
	case s.RedeemedBy == person:
		s.Token = token
		return s, nil
	case s.RedeemedBy != 0:
		return Share{}, ErrAlreadyRedeemed
	}
	// 🔴 A REMOVED GUEST BINDS NOTHING (migration 0218). The row is held FOR
	// KEY SHARE, so a removal in progress (RemoveGuest, FOR UPDATE) is waited
	// for and its result read: a link redeemed in that moment is not spent on
	// an account that can no longer sign in.
	var person0 int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 AND removed_at IS NULL FOR KEY SHARE`, person).Scan(&person0); errors.Is(err, pgx.ErrNoRows) {
		return Share{}, ErrNotFound
	} else if err != nil {
		return Share{}, err
	}
	s, _, err = scanShare(tx.QueryRow(ctx, `UPDATE session_shares SET redeemed_by = $2, redeemed_at = now()
		WHERE id = $1 AND redeemed_by IS NULL RETURNING `+shareCols, s.ID, person))
	if errors.Is(err, ErrNotFound) {
		return Share{}, ErrAlreadyRedeemed
	}
	if err != nil {
		return Share{}, err
	}
	if err := auditAs(ctx, tx, s.OwnerID, "session-link", ActionRedeem, s, map[string]any{"redeemed_by": person}); err != nil {
		return Share{}, err
	}
	s.Token = token
	return s, nil
}

// grantWhere is a live full grant redeemed by the caller.
const grantWhere = `kind = 'full' AND redeemed_by = nullif(current_setting('muster.uid', true), '')::bigint AND ` + liveWhere

// MyGrants is the caller's live full grants (see Store).
func (st *PGStore) MyGrants(ctx context.Context) ([]Share, error) {
	return st.grants(ctx, `SELECT `+shareCols+` FROM session_shares WHERE `+grantWhere+` ORDER BY created_at DESC, id DESC LIMIT 100`)
}

// MyGrantsOn is MyGrants on owner's sessions (see Store).
func (st *PGStore) MyGrantsOn(ctx context.Context, owner int64) ([]Share, error) {
	return st.grants(ctx, `SELECT `+shareCols+` FROM session_shares WHERE owner_id = $1 AND `+grantWhere+` ORDER BY id LIMIT 100`, owner)
}

func (st *PGStore) grants(ctx context.Context, q string, args ...any) ([]Share, error) {
	rows, err := st.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Share
	for rows.Next() {
		s, _, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// AuditGuest writes a guest's write's audit row as the link's owner's (see
// Store).
func (st *PGStore) AuditGuest(ctx context.Context, id, guest int64, action string, detail map[string]any) error {
	ctx = sys(ctx)
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s, _, err := scanShare(tx.QueryRow(ctx, `SELECT `+shareCols+` FROM session_shares WHERE id = $1`, id))
	if err != nil {
		return err
	}
	// A full link's guest acts through their own session; a read link's
	// holder (guest 0) has no account, only the link.
	d, via := map[string]any{}, "session-link"
	if guest > 0 {
		d["guest"], via = guest, "session"
	}
	for k, v := range detail {
		d[k] = v
	}
	if err := auditAs(ctx, tx, s.OwnerID, via, action, s, d); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// auditAs writes one audit row in tx naming user (not the principal: the
// system scope writes it, so it lands as that user's own, which they read).
func auditAs(ctx context.Context, tx pgx.Tx, user int64, via, action string, s Share, extra map[string]any) error {
	detail := map[string]any{"host": s.Host, "session": s.Session, "window": s.Window, "kind": string(s.Kind),
		"expires_at": s.ExpiresAt.UTC().Format(time.RFC3339)}
	for k, v := range extra {
		detail[k] = v
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_log (user_id, via, action, object, detail) VALUES ($1, $2, $3, $4, $5::jsonb)`,
		user, via, action, Object(s.ID), string(b))
	return err
}

// LiveOwnedAmong is which of ids are the caller's live links (see Store).
func (st *PGStore) LiveOwnedAmong(ctx context.Context, ids []int64) (map[int64]Share, error) {
	out := make(map[int64]Share, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := st.pool.Query(ctx, `SELECT `+shareCols+` FROM session_shares
		WHERE id = ANY($1) AND owner_id = nullif(current_setting('muster.uid', true), '')::bigint AND `+liveWhere, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		s, _, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out[s.ID] = s
	}
	return out, rows.Err()
}
