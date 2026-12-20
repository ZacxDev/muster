package push

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
)

// THE PUSH LOG (migration 0255; docs/push.md "What is recorded").
//
// One row per LOGICAL push muster hands to the push service for one person:
// a new notification, a replacement of one already shown under its tag, or a
// withdrawal. Written by internal/api sendPush — the one caller of
// Service.SendTo (TestEveryPushSendIsRecorded) — before the send, settled
// after it. A row says which push it was (tag, event, kind, type, the item
// its tag names), when it went, how many of the owner's devices took it, and
// whether its owner opened it from its tap (opened_at, the first time).
//
// 🔴 NO MESSAGE TEXT: a title, a body, an option or a URL never reaches this
// table. LogEntry has no field that could hold one.

// The push types: what a push did to the notification under its tag. A
// closed set (migration 0255's CHECK, and muster_push_delivery_total's
// `type` label).
const (
	// OpSend is a new notification (it alerts).
	OpSend = "send"
	// OpUpdate replaces the notification shown under the same tag without
	// alerting again (Payload.Update).
	OpUpdate = "update"
	// OpWithdraw closes the notification under its tag and shows nothing
	// (TypeResolved).
	OpWithdraw = "withdraw"
)

// Op is what p does to the notification under its tag: OpWithdraw for a
// "resolved", OpUpdate for a replacement (Update), OpSend otherwise.
func (p Payload) Op() string {
	switch {
	case p.Type == TypeResolved:
		return OpWithdraw
	case p.Update:
		return OpUpdate
	}
	return OpSend
}

// LedgerKind is the kind p is recorded and counted under: KindWithdraw for a
// withdrawal, p's own Kind when it is one of Kinds, and "" when it carries
// none (the account's test push, a security notice: neither is an event's).
// Always a member of Kinds or "", so the label it feeds stays a closed set.
func LedgerKind(p Payload) Kind {
	if p.Type == TypeResolved {
		return KindWithdraw
	}
	if _, ok := SpecOf(p.Kind); ok {
		return p.Kind
	}
	return ""
}

// metricKind is LedgerKind as muster_push_delivery_total's `kind` label
// says it: "none" for no kind.
func metricKind(p Payload) string {
	if k := LedgerKind(p); k != "" {
		return string(k)
	}
	return "none"
}

// LogEntry is one push's record, before it is sent. Every field is an
// identifier or an enumeration: there is nowhere to put the message's text.
type LogEntry struct {
	// Owner is the person the push goes to (sendPush's owner).
	Owner int64
	// Tag is the push's tag (internal/api push_tags.go).
	Tag string
	// Event is the /account switch the push is under (Events), or the name of
	// a push no switch mutes ("test", "security").
	Event string
	// Kind is LedgerKind of the payload.
	Kind Kind
	// Op is the payload's Op.
	Op string
	// ItemType and ItemID name the item the tag is about ("ask", 41); both
	// zero when the tag names none.
	ItemType string
	ItemID   int64
}

// LogStore records pushes (migration 0255).
//
// 🔴 TWO KINDS OF METHOD, as Store's. Begin, Settle and Prune run under
// System through this package's one helper (sys): a push is sent from loops
// and hooks with no request, and the retention sweep acts for everyone; Begin
// and Settle filter on the explicit owner. Opened runs under the CALLER'S
// principal (row-level security) AND filters on that principal's user: a
// person can mark only their own push opened, whatever key a URL carries.
type LogStore interface {
	// Begin stores e and returns the random key its tap URL carries
	// (OpenKeyLen characters of base64url).
	Begin(ctx context.Context, e LogEntry) (key string, err error)
	// Settle records how many of owner's devices the push named by key was
	// tried on and how many accepted it.
	Settle(ctx context.Context, owner int64, key string, devices, delivered int) error
	// Opened stamps the first open of the push named by key, by the caller's
	// own principal. It reports whether this call was that first open.
	Opened(ctx context.Context, key string) (bool, error)
	// Prune deletes every row sent before before, and says how many.
	Prune(ctx context.Context, before time.Time) (int64, error)
}

// OpenKeyLen is the length of a push's open key: 12 random bytes in
// base64url, so a key is not guessable and names no count.
const OpenKeyLen = 16

// NewOpenKey is a fresh open key.
func NewOpenKey() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ValidOpenKey reports whether k has an open key's shape. A URL's marker is
// checked with it before any read.
func ValidOpenKey(k string) bool {
	if len(k) != OpenKeyLen {
		return false
	}
	for _, c := range k {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// LogPG is LogStore over Postgres (migration 0255).
type LogPG struct{ pool *pgxpool.Pool }

// NewLogPG builds the Postgres push log.
func NewLogPG(pool *pgxpool.Pool) *LogPG { return &LogPG{pool: pool} }

// ErrNoOwner refuses a record that names nobody.
var ErrNoOwner = errors.New("push: a push log entry names no owner")

// Begin implements LogStore. System, the owner explicit.
func (l *LogPG) Begin(ctx context.Context, e LogEntry) (string, error) {
	if e.Owner <= 0 {
		return "", ErrNoOwner
	}
	key, err := NewOpenKey()
	if err != nil {
		return "", err
	}
	var itemType, itemID any
	if e.ItemType != "" && e.ItemID > 0 {
		itemType, itemID = e.ItemType, e.ItemID
	}
	if _, err := l.pool.Exec(sys(ctx), `INSERT INTO push_log (owner_id, tag, event, kind, type, item_type, item_id, open_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, e.Owner, e.Tag, e.Event, string(e.Kind), e.Op, itemType, itemID, key); err != nil {
		return "", fmt.Errorf("push: record tag=%s: %w", e.Tag, err)
	}
	return key, nil
}

// Settle implements LogStore. System, filtered by owner and key.
func (l *LogPG) Settle(ctx context.Context, owner int64, key string, devices, delivered int) error {
	_, err := l.pool.Exec(sys(ctx), `UPDATE push_log SET devices = $3, delivered = $4
		WHERE owner_id = $1 AND open_key = $2`, owner, key, devices, delivered)
	return err
}

// Opened implements LogStore: the caller's principal, filtered on its own
// user as well as by row-level security, and only the first open stamps.
func (l *LogPG) Opened(ctx context.Context, key string) (bool, error) {
	p, ok := authz.From(ctx)
	if !ok || p.All() || p.UserID <= 0 || !ValidOpenKey(key) {
		return false, nil
	}
	tag, err := l.pool.Exec(ctx, `UPDATE push_log SET opened_at = now()
		WHERE open_key = $1 AND owner_id = $2 AND opened_at IS NULL`, key, p.UserID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// Prune implements LogStore. System: the retention sweep acts for everyone.
func (l *LogPG) Prune(ctx context.Context, before time.Time) (int64, error) {
	tag, err := l.pool.Exec(sys(ctx), `DELETE FROM push_log WHERE sent_at < $1`, before)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
