package builtin

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ItemRef is one officer item as an ask's reference card draws it
// (internal/api ask_refs.go): what it is, and where it stands NOW.
type ItemRef struct {
	ID         int64
	OwnerID    int64
	Officer    string
	Kind       string
	SubjectKey string
	Status     string
	Outcome    string
	UpdatedAt  time.Time
	// ActivityAt is the time the officer's Activity timeline files the item
	// under (activity.go's two reads: a claimed or waiting item at
	// coalesce(claimed_at, updated_at), a finished one at updated_at — or,
	// for one a sent draft finished, which the timeline draws AS that draft
	// (internal/api officerFeed), its newest such draft's time) — what a link
	// to it pages on (activity_before); zero for an open item, which the
	// timeline does not list.
	ActivityAt time.Time
	// FirstLine is the first line of what the work actually is, "" for
	// none: for an item a plugin message became, that message's subject, else
	// its body's first non-blank line; for any other item, the first
	// non-blank line of the officer's own summary. UNTRUSTED (an outside
	// sender's or an agent's words): a caller bounds and escapes it.
	FirstLine string
}

// ItemRefOf is item id as ctx's principal may read it: row-level security
// decides whose, so another owner's item — or one that does not exist — is
// ErrNotFound, never an error the card would show. The plugin message is read
// under the same principal and only when it names this item back
// (officer_item_id), as the ask's own context reads it.
func (s *Store) ItemRefOf(ctx context.Context, id int64) (ItemRef, error) {
	var (
		r                      ItemRef
		subject, body, summary string
	)
	var activityAt *time.Time
	err := s.pool.QueryRow(ctx, `SELECT i.id, i.owner_id, i.officer, i.kind, i.subject_key, i.status, coalesce(i.outcome, ''), i.updated_at,
			CASE WHEN i.status IN ('claimed', 'waiting') THEN coalesce(i.claimed_at, i.updated_at)
			     WHEN i.status IN ('done', 'escalated') THEN coalesce(
			         (SELECT max(coalesce(d.finished_at, d.created_at)) FROM plugin_reply_drafts d
			           WHERE d.officer_item_id = i.id AND d.status IN ('sent', 'shadow')), i.updated_at) END,
			coalesce(m.subject, ''), coalesce(m.body, ''), coalesce(i.summary, '')
		FROM officer_items i
		LEFT JOIN plugin_messages m ON m.officer_item_id = i.id
			AND m.id = CASE WHEN i.payload->>'message_id' ~ '^[0-9]{1,18}$' THEN (i.payload->>'message_id')::bigint END
		WHERE i.id = $1`, id).Scan(&r.ID, &r.OwnerID, &r.Officer, &r.Kind, &r.SubjectKey, &r.Status, &r.Outcome, &r.UpdatedAt,
		&activityAt, &subject, &body, &summary)
	if activityAt != nil {
		r.ActivityAt = *activityAt
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ItemRef{}, ErrNotFound
	}
	r.FirstLine = firstLineOf(subject, body, summary)
	return r, err
}

// firstLineOf is the first non-blank line of the first of texts that has
// one, trimmed; "" for none.
func firstLineOf(texts ...string) string {
	for _, t := range texts {
		for _, l := range strings.Split(t, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				return l
			}
		}
	}
	return ""
}
