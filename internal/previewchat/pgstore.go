package previewchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore is the chats' Postgres store (migration 0228). Every method but
// TokenByValue and the key's acts as the request's principal, the preview's
// owner: the tables are under forced row-level security.
type PGStore struct{ pool *pgxpool.Pool }

// NewPGStore wraps pool.
func NewPGStore(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

// owner is the request's user: the preview's owner.
func owner(ctx context.Context) (int64, error) {
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return 0, errors.New("previewchat: needs a user principal")
	}
	return p.UserID, nil
}

// MintToken records a new chat token for plugin's owner (ctx's principal)
// and returns it. ErrClosed when the preview was closed.
func (s *PGStore) MintToken(ctx context.Context, pluginID int64, preview, origin, viewer string, now time.Time, ttl time.Duration) (string, Token, error) {
	o, err := owner(ctx)
	if err != nil {
		return "", Token{}, err
	}
	if !ValidPreviewID(preview) || !ValidViewer(viewer) {
		return "", Token{}, fmt.Errorf("previewchat: bad preview or viewer")
	}
	tok, hash, err := NewToken()
	if err != nil {
		return "", Token{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", Token{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var closed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM preview_chat_closed WHERE owner_id = $1 AND preview_id = $2)`,
		o, preview).Scan(&closed); err != nil {
		return "", Token{}, err
	}
	if closed {
		return "", Token{}, ErrClosed
	}
	// Each mint sweeps its owner's tokens that expired a day ago.
	if _, err := tx.Exec(ctx, `DELETE FROM preview_chat_tokens WHERE owner_id = $1 AND expires_at < $2`, o, now.Add(-24*time.Hour)); err != nil {
		return "", Token{}, err
	}
	t := Token{OwnerID: o, PluginID: pluginID, Preview: preview, Origin: origin, Viewer: viewer, Expires: now.Add(ttl)}
	if err := tx.QueryRow(ctx, `INSERT INTO preview_chat_tokens (owner_id, plugin_id, token_hash, preview_id, origin, viewer, minted_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`, o, pluginID, hash, preview, origin, viewer, now, t.Expires).Scan(&t.ID); err != nil {
		return "", Token{}, err
	}
	return tok, t, tx.Commit(ctx)
}

// TokenByValue resolves a live chat token. 🔴 ctx must be authz.System: it is
// how the request's owner is LEARNED (the plugin door's pluginFor does the
// same); the caller acts as the token's owner from then on. ErrNotFound for
// an unknown, expired or revoked token; ErrClosed when its preview closed.
func (s *PGStore) TokenByValue(ctx context.Context, tok string, now time.Time) (Token, error) {
	if !TokenShapeOK(tok) {
		return Token{}, ErrNotFound
	}
	var t Token
	var revoked *time.Time
	var closed bool
	err := s.pool.QueryRow(ctx, `SELECT t.id, t.owner_id, t.plugin_id, t.preview_id, t.origin, t.viewer, t.expires_at, t.revoked_at,
			EXISTS (SELECT 1 FROM preview_chat_closed c WHERE c.owner_id = t.owner_id AND c.preview_id = t.preview_id)
		  FROM preview_chat_tokens t WHERE t.token_hash = $1`, TokenHash(tok)).
		Scan(&t.ID, &t.OwnerID, &t.PluginID, &t.Preview, &t.Origin, &t.Viewer, &t.Expires, &revoked, &closed)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Token{}, ErrNotFound
	case err != nil:
		return Token{}, err
	case closed:
		return t, ErrClosed
	case revoked != nil || !now.Before(t.Expires):
		return Token{}, ErrNotFound
	}
	return t, nil
}

// ClosePreview records preview closed for ctx's owner: its tokens are
// revoked and its chats closed. Idempotent; answers how many chats it closed.
func (s *PGStore) ClosePreview(ctx context.Context, preview string) (int, error) {
	o, err := owner(ctx)
	if err != nil {
		return 0, err
	}
	if !ValidPreviewID(preview) {
		return 0, fmt.Errorf("previewchat: bad preview")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `INSERT INTO preview_chat_closed (owner_id, preview_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, o, preview); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `UPDATE preview_chat_tokens SET revoked_at = now() WHERE owner_id = $1 AND preview_id = $2 AND revoked_at IS NULL`, o, preview); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `UPDATE preview_chats SET closed_at = now() WHERE owner_id = $1 AND preview_id = $2 AND closed_at IS NULL`, o, preview)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), tx.Commit(ctx)
}

// OpenChat is the chat handle names for (preview, viewer) of ctx's owner, or
// a new one when handle is "". ErrNotFound when handle names no chat of that
// preview AND viewer (another viewer's handle is not found, not refused);
// ErrClosed when it is closed.
func (s *PGStore) OpenChat(ctx context.Context, preview, viewer, handle string) (Chat, error) {
	o, err := owner(ctx)
	if err != nil {
		return Chat{}, err
	}
	c := Chat{OwnerID: o, Preview: preview, Viewer: viewer}
	if handle == "" {
		h, err := NewHandle()
		if err != nil {
			return Chat{}, err
		}
		c.Handle = h
		err = s.pool.QueryRow(ctx, `INSERT INTO preview_chats (owner_id, handle, preview_id, viewer) VALUES ($1, $2, $3, $4) RETURNING id`,
			o, h, preview, viewer).Scan(&c.ID)
		return c, err
	}
	var closed *time.Time
	var model *string
	err = s.pool.QueryRow(ctx, `SELECT id, handle, model, closed_at FROM preview_chats
		WHERE owner_id = $1 AND handle = $2 AND preview_id = $3 AND viewer = $4`, o, handle, preview, viewer).Scan(&c.ID, &c.Handle, &model, &closed)
	if model != nil {
		c.Model = *model
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Chat{}, ErrNotFound
	case err != nil:
		return Chat{}, err
	case closed != nil:
		c.Closed = true
		return c, ErrClosed
	}
	return c, nil
}

// SetModel stores the model chat's viewer picked (the caller checked it is
// on the allowlist).
func (s *PGStore) SetModel(ctx context.Context, chatID int64, model string) error {
	o, err := owner(ctx)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE preview_chats SET model = $3 WHERE owner_id = $1 AND id = $2`, o, chatID, model)
	return err
}

// TurnLease is how long a chat's turn holds it at most: a process that died
// mid-turn frees its chat after this.
const TurnLease = 10 * time.Minute

// LockChat takes chat's turn lease (preview_chats.turn_until), so two sends
// to one chat — from any process — never interleave its history. ok false:
// another turn holds it. unlock ends the lease. 🔴 A LEASE, NOT A HELD LOCK:
// a session advisory lock would hold a pool connection for the whole turn,
// so as many concurrent turns as the pool has connections would starve every
// query, theirs included.
func (s *PGStore) LockChat(ctx context.Context, chatID int64) (unlock func(), ok bool, err error) {
	o, err := owner(ctx)
	if err != nil {
		return nil, false, err
	}
	var lease time.Time
	err = s.pool.QueryRow(ctx, `UPDATE preview_chats SET turn_until = now() + make_interval(secs => $3)
		WHERE owner_id = $1 AND id = $2 AND (turn_until IS NULL OR turn_until <= now()) RETURNING turn_until`,
		o, chatID, TurnLease.Seconds()).Scan(&lease)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return func() {
		_, _ = s.pool.Exec(context.WithoutCancel(ctx), `UPDATE preview_chats SET turn_until = NULL
			WHERE owner_id = $1 AND id = $2 AND turn_until = $3`, o, chatID, lease)
	}, true, nil
}

// Messages is chat's messages, oldest first.
func (s *PGStore) Messages(ctx context.Context, chatID int64) ([]Message, error) {
	o, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT id, role, content FROM preview_chat_messages WHERE owner_id = $1 AND chat_id = $2 ORDER BY id`, o, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var raw []byte
		if err := rows.Scan(&m.ID, &m.Role, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &m.Content); err != nil {
			return nil, fmt.Errorf("previewchat: message %d: %w", m.ID, err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Append stores one message of chat.
func (s *PGStore) Append(ctx context.Context, chatID int64, role string, content []Block) error {
	o, err := owner(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO preview_chat_messages (owner_id, chat_id, role, content) VALUES ($1, $2, $3, $4)`, o, chatID, role, raw)
	return err
}

// --- the minted key (a server row, no owner) --------------------------------

// KeyRow is preview_chat_key's one row.
type KeyRow struct {
	Hash     string
	Sealed   []byte
	LimitUSD float64
	// MintTimes are this server's recent mints (the hourly bound).
	MintTimes []time.Time
}

// LoadKey reads the key row; ok false when there is none.
func (s *PGStore) LoadKey(ctx context.Context) (KeyRow, bool, error) {
	var k KeyRow
	err := s.pool.QueryRow(ctx, `SELECT key_hash, sealed, limit_usd::float8, mint_times FROM preview_chat_key WHERE id = 1`).Scan(&k.Hash, &k.Sealed, &k.LimitUSD, &k.MintTimes)
	if errors.Is(err, pgx.ErrNoRows) {
		return KeyRow{}, false, nil
	}
	return k, err == nil, err
}

// SwapKey writes the key row only if the stored key's hash is still old (""
// : only if there is no row), in one statement.
func (s *PGStore) SwapKey(ctx context.Context, old string, k KeyRow) (bool, error) {
	mints := k.MintTimes
	if mints == nil {
		mints = []time.Time{}
	}
	var tag pgconn.CommandTag
	var err error
	if old == "" {
		tag, err = s.pool.Exec(ctx, `INSERT INTO preview_chat_key (id, key_hash, sealed, limit_usd, mint_times) VALUES (1, $1, $2, $3, $4)
			ON CONFLICT (id) DO NOTHING`, k.Hash, k.Sealed, k.LimitUSD, mints)
	} else {
		tag, err = s.pool.Exec(ctx, `UPDATE preview_chat_key SET key_hash = $2, sealed = $3, limit_usd = $4, mint_times = $5,
			minted_at = now(), updated_at = now() WHERE id = 1 AND key_hash = $1`, old, k.Hash, k.Sealed, k.LimitUSD, mints)
	}
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// SaveKey writes the key row (replacing any).
func (s *PGStore) SaveKey(ctx context.Context, k KeyRow) error {
	mints := k.MintTimes
	if mints == nil {
		mints = []time.Time{}
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO preview_chat_key (id, key_hash, sealed, limit_usd, mint_times) VALUES (1, $1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET key_hash = EXCLUDED.key_hash, sealed = EXCLUDED.sealed, limit_usd = EXCLUDED.limit_usd,
		  mint_times = EXCLUDED.mint_times,
		  minted_at = CASE WHEN preview_chat_key.key_hash = EXCLUDED.key_hash THEN preview_chat_key.minted_at ELSE now() END,
		  updated_at = now()`, k.Hash, k.Sealed, k.LimitUSD, mints)
	return err
}
