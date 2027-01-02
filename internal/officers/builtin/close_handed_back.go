package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/officers"
)

// ErrNotHandedBack is CloseHandedBack on an item its officer has not handed
// back (or that is not there): ResolveItem is what finishes, or refuses, it.
var ErrNotHandedBack = errors.New("builtin: the item is not handed back to its owner")

// ClosedByOwnerPrefix opens the record of an item its owner closed after its
// officer handed it back: "Closed by its owner on <day>: <reason>", then what
// the officer had reported. The officer's page reads it as the item's one line
// (ClosedByOwner).
const ClosedByOwnerPrefix = "Closed by its owner on "

// ClosedByOwner is the line a summary opens with when its item's owner closed
// it by hand; "" for any other.
func ClosedByOwner(summary string) string {
	if !strings.HasPrefix(summary, ClosedByOwnerPrefix) {
		return ""
	}
	line, _, _ := strings.Cut(summary, "\n")
	return line
}

// MaxCloseReasonRunes bounds that reason.
const MaxCloseReasonRunes = 2000

// CloseHandedBack is the OWNER closing owner's officer's item id after its
// officer handed it back (escalated): its work is over and nobody holds it,
// but it shows as needing its owner until it is answered — and one whose
// question is settled, or was never sent, can no longer be. outcome is done
// or no_action; reason is required and heads the item's summary, the officer's
// own kept under it, its end cut only when both pass the column's bound. The
// questions it still has open are returned, for the caller to withdraw.
//
// Its headline and sections stay (no clearItemReport): they are what the
// officer found, and they are stored nowhere else. And updated_at is NOT
// moved: the officer finished nothing now, so the item is not "new" work of
// its (UnreadCounts) and a stuck officer does not read as one that just
// finished something (NavState.LastFinished). The day is in the record.
//
// 🔴 ONLY AN ESCALATED ITEM, read under its row lock: one that is open, held
// or waiting — work of a running officer, an item an answer just re-opened
// included — or already finished is ErrNotHandedBack, nothing written.
func (s *Store) CloseHandedBack(ctx context.Context, owner int64, officer string, id int64, outcome, reason string, now time.Time) (json.RawMessage, []OpenEscalation, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM officer_items WHERE owner_id = $1 AND officer = $2 AND id = $3 FOR UPDATE`, owner, officer, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && status != officers.StatusEscalated {
		return nil, nil, ErrNotHandedBack
	}
	if err != nil {
		return nil, nil, err
	}
	reason = strings.TrimSpace(reason)
	switch {
	case outcome != "done" && outcome != "no_action":
		return nil, nil, fmt.Errorf("%w: the item is already handed back to its owner: outcome must be done or no_action", ErrInvalid)
	case reason == "":
		return nil, nil, fmt.Errorf("%w: summary is required: say why you close an item that was handed back to you", ErrInvalid)
	case utf8.RuneCountInString(reason) > MaxCloseReasonRunes:
		return nil, nil, fmt.Errorf("%w: summary is at most %d characters", ErrInvalid, MaxCloseReasonRunes)
	}
	withdraw, err := settleAllNotices(ctx, tx, owner, id, officer)
	if err != nil {
		return nil, nil, err
	}
	it, err := scanItem(tx.QueryRow(ctx, fmt.Sprintf(`UPDATE officer_items SET status = 'done', outcome = $4, claimed_by = NULL, lease_expires_at = NULL,
		summary = left(concat_ws(E'\n\n', $5::text, nullif(summary, '')), %d)
		WHERE owner_id = $1 AND officer = $2 AND id = $3 RETURNING `, maxItemSummaryChars)+itemCols,
		owner, officer, id, outcome, ClosedByOwnerPrefix+now.UTC().Format("January 2, 2006")+": "+reason))
	if err != nil {
		return nil, nil, classify(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(it)
	return raw, withdraw, err
}
