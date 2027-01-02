package builtin

import (
	"context"
	"fmt"
	"time"
)

// ---------------------------------------------------------------------------
// WHAT A TRIAL RUN HOLDS BACK, AND WHEN IT EXPIRES
// (docs/officers-builtin.md "What a trial run holds back")
//
// A trial run (mode shadow) records its escalations and asks nobody
// (noticesFor: every notice suppressed, no Attention ask). Such an item never
// lapses (lapseDueWhere wants an ask raised to its owner), so it stayed
// escalated for ever and the pile only grew. Its officer's page now counts
// them (HeldBack), and one nobody touched for HeldBackExpireAfter is closed
// (ExpireHeldBack): silently, with the reason at the head of its summary.
//
// 🔴 ONLY WHILE ITS OFFICER IS ON A TRIAL RUN, AND ONLY WHAT WAS NEVER
// DELIVERED (heldBackWhere). A live officer's item is never touched, whatever
// its notices say: an item it escalated may be waiting for its owner. Nor is
// one asked of anybody or still to be (a notice not suppressed: only one that
// raised no ask ever is), or one escalated by hand (no notices).
// ---------------------------------------------------------------------------

// HeldBackExpireAfter is how long a held-back item stays before it expires:
// the bound of a question nobody answers (AskLapseAfter), so an item is kept
// as long whether or not its officer was allowed to ask.
const HeldBackExpireAfter = AskLapseAfter

// HeldBackExpiredSummary heads the summary of an item that expired held back;
// what its officer had reported follows it.
const HeldBackExpiredSummary = "Expired after 14 days: this officer was on a trial run, so this was recorded and never sent to its owner."

// maxItemSummaryChars is officer_items.summary's bound (migration 0118).
const maxItemSummaryChars = 24576

// heldBackWhere is THE predicate of an item i that its officer's def d holds
// back: the count on the officer's page and the expiry both read it.
const heldBackWhere = `d.mode = 'shadow' AND i.status = 'escalated' AND i.notices <> '[]'::jsonb
	AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(i.notices) n
		WHERE n->'suppressed' <> 'true'::jsonb)`

// HeldBack is how many items owner's officer holds back: 0 for a live one.
// Read under ctx's principal (row-level security).
func (s *Store) HeldBack(ctx context.Context, owner int64, officer string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM officer_items i
		JOIN officer_defs d ON d.owner_id = i.owner_id AND d.officer = i.officer
		WHERE i.owner_id = $1 AND i.officer = $2 AND `+heldBackWhere, owner, officer).Scan(&n)
	return n, err
}

// ExpireHeldBack closes (done, no_action) at most limit items, oldest first,
// that were held back unchanged for HeldBackExpireAfter at now, and returns
// how many. Nothing is re-opened and nobody is told. The officer's own report
// (its headline, then its summary) is kept under HeldBackExpiredSummary, cut
// only at the column's bound. The def is locked with the item, so an officer
// switched to live meanwhile keeps its items. ctx must act for every owner
// (the system scope).
func (s *Store) ExpireHeldBack(ctx context.Context, now time.Time, limit int) (int, error) {
	tag, err := s.pool.Exec(ctx, fmt.Sprintf(`WITH due AS (
			SELECT i.id FROM officer_items i JOIN officer_defs d ON d.owner_id = i.owner_id AND d.officer = i.officer
			WHERE %s AND i.updated_at <= $1 ORDER BY i.id LIMIT $2
			FOR UPDATE OF i SKIP LOCKED FOR SHARE OF d)
		UPDATE officer_items SET status = 'done', outcome = 'no_action', claimed_by = NULL, lease_expires_at = NULL, updated_at = $3,
			summary = left(concat_ws(E'\n\n', $4::text, nullif(headline, ''), nullif(summary, '')), %d), %s
		WHERE id IN (SELECT id FROM due)`, heldBackWhere, maxItemSummaryChars, clearItemReport),
		now.Add(-HeldBackExpireAfter), limit, now, HeldBackExpiredSummary)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
