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
	revoked_at, ended_at, redeemed_at, coalesce(redeemed_by, 0), token_sha256`

func scanShare(row pgx.Row) (Share, string, error) {
	var s Share
	var kind, hash string
	var revoked, ended, redeemed *time.Time
	err := row.Scan(&s.ID, &s.OwnerID, &s.Host, &s.Session, &s.Window, &s.TmuxServer, &kind, &s.CreatedBy, &s.CreatedAt, &s.ExpiresAt,
		&revoked, &ended, &redeemed, &s.RedeemedBy, &hash)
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
	return s, hash, nil
}

// liveWhere is the SQL form of Share.LiveAt, at the database's clock.
const liveWhere = `revoked_at IS NULL AND ended_at IS NULL AND expires_at > now()`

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
		WHERE host = $1 AND session = $2 AND window_id = $3 AND `+liveWhere+`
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

// Revoke revokes the caller's link (see Store).
func (st *PGStore) Revoke(ctx context.Context, id int64) (Share, error) {
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return Share{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s, _, err := scanShare(tx.QueryRow(ctx, `UPDATE session_shares SET revoked_at = now()
		WHERE id = $1 AND `+liveWhere+` RETURNING `+shareCols, id))
	if err != nil {
		return Share{}, err
	}
	if err := audit(ctx, tx, ActionRevoke, s, nil); err != nil {
		return Share{}, err
	}
	return s, tx.Commit(ctx)
}

// End marks the caller's link over (see Store).
func (st *PGStore) End(ctx context.Context, id int64) error {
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
	if err := audit(ctx, tx, ActionEnd, s, nil); err != nil {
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
