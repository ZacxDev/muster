package attention

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// A CARD THAT STAYS (docs/attention.md "A task's card stays"). An assigned task
// nobody could place is put in front of its owner on ONE card, and that card has no
// deadline: it used to expire after a day, and the task was then forgotten. It ends
// when it is answered or dismissed, or when the task no longer needs its owner
// (internal/api task_cards.go).
//
// 🔴 NO NEW COLUMN: a staying card is an open ask whose expiry is staysOpenFor away,
// which no other ask can have (MaxTimeout is a week). Every statement that reads
// expires_at, here and in the release before this one, therefore keeps it open.

const (
	// staysOpenFor is a staying card's expiry, from when it is filed or reopened.
	staysOpenFor = 100 * 365 * 24 * time.Hour
	// staysOpenPast is the age no ordinary ask's expiry reaches; staysOpenSQL is the
	// same bound.
	staysOpenPast = 365 * 24 * time.Hour
	staysOpenSQL  = `expires_at > created_at + interval '365 days'`
)

// StaysOpen reports whether a is a card with no deadline (New.StaysOpen).
func (a Ask) StaysOpen() bool { return a.ExpiresAt.Sub(a.CreatedAt) > staysOpenPast }

// StayingCards runs under the system scope: the sweep then judges each as its owner.
func (s *PGStore) StayingCards(ctx context.Context) ([]Ask, error) {
	return collect(s.pool.Query(sys(ctx), `SELECT `+cols+` FROM attention_asks
		WHERE status = 'open' AND kind = 'ask' AND `+staysOpenSQL+` ORDER BY id`))
}

// ReopenTaskCard runs under the caller's principal. One conditional UPDATE: the card
// must still be expired, and its task must have no other open ask.
func (s *PGStore) ReopenTaskCard(ctx context.Context, id int64) (Ask, bool, error) {
	a, err := scan(s.pool.QueryRow(ctx, `UPDATE attention_asks SET status = 'open', resolved_at = NULL,
		  expires_at = now() + make_interval(secs => $2)
		WHERE id = $1 AND status = 'expired' AND kind = 'ask' AND task_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM attention_asks o WHERE o.task_id = attention_asks.task_id AND o.status = 'open' AND o.expires_at > now())
		RETURNING `+cols, id, staysOpenFor.Seconds()))
	if errors.Is(err, pgx.ErrNoRows) {
		return Ask{}, false, nil
	}
	return a, err == nil, err
}
