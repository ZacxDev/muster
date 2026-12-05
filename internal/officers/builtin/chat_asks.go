package builtin

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// WHAT A PERSON'S CHAT WITH AN OFFICER SHOWS OF ITS QUEUE WORK (internal/api
// officer_chat_asks.go; docs/officers-builtin.md "Chat with it"): the items
// that carry an ask to its owner (officer_items.asks, migration 0120), each
// with its asks in the order they were asked and the item's state now — so
// the chat draws each ask as a card where it was asked, and what the officer
// did after the answer.
//
// The read is the caller's (its principal, under the items' row-level
// security): nothing here widens who reads an item. Whether a person sees an
// ask at all is the Attention ask's own read, made by the caller.
// ---------------------------------------------------------------------------

// ItemAsk is one ask on an item (an element of officer_items.asks).
type ItemAsk struct {
	AskID    int64
	Question string
	Options  []string
	Multi    bool
	AskedAt  time.Time
	// Status is the item's record of it (AskOpen until the sweep settles it:
	// the Attention ask is the truth of whether it is answered).
	Status string
}

// ChatAskItem is one of an officer's items that carries asks.
type ChatAskItem struct {
	ID                                                    int64
	Kind, SubjectKey, Status, Outcome, Summary, ClaimedBy string
	ClaimedAt, LeaseExpiresAt                             *time.Time
	UpdatedAt                                             time.Time
	Asks                                                  []ItemAsk
}

// Live reports whether an instance holds it under a lease live at now: THE
// liveness of a claim (leaseLive, the rule claim-next and every holder check
// read). A lapsed claim stays `claimed` until something takes it again —
// which a spent budget can hold off — so `claimed` alone is not "being worked".
func (it ChatAskItem) Live(now time.Time) bool {
	return leaseLive(it.Status, it.LeaseExpiresAt, now)
}

// ChatAskItems is owner's officer's newest items (by their last change, at
// most limit) that carry at least one ask, newest first — by 0215's partial index
// officer_items_asked, whose predicate this read repeats.
func (s *Store) ChatAskItems(ctx context.Context, owner int64, officer string, limit int) ([]ChatAskItem, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `SELECT id, kind, subject_key, status, coalesce(outcome, ''), coalesce(summary, ''), coalesce(claimed_by, ''),
			claimed_at, lease_expires_at, updated_at, asks
		FROM officer_items WHERE owner_id = $1 AND officer = $2 AND asks <> '[]'::jsonb
		ORDER BY updated_at DESC, id DESC LIMIT $3`, owner, officer, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ChatAskItem, error) {
		var it ChatAskItem
		var raw []byte
		if err := r.Scan(&it.ID, &it.Kind, &it.SubjectKey, &it.Status, &it.Outcome, &it.Summary, &it.ClaimedBy, &it.ClaimedAt, &it.LeaseExpiresAt, &it.UpdatedAt, &raw); err != nil {
			return it, err
		}
		var asks []askEntry
		// An entry that does not read is left out, never the item's whole
		// read: the item's other asks still draw.
		_ = json.Unmarshal(raw, &asks)
		for _, a := range asks {
			if a.AskID <= 0 {
				continue
			}
			it.Asks = append(it.Asks, ItemAsk{AskID: a.AskID, Question: a.Question, Options: a.Options, Multi: a.Multi, AskedAt: a.AskedAt, Status: a.Status})
		}
		return it, nil
	})
}
