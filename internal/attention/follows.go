package attention

import "context"

// ---------------------------------------------------------------------------
// WHICH EARLIER ASK AN OFFICER'S ASK FOLLOWS UP (internal/api ask_source.go,
// the "Follows ask #N" chip). Nothing new is stored: the link is read from
// what every officer ask already carries — the item it was raised from
// (item_context->>'item_id', migration 0129) and the officer items it
// references (refs, migration 0206).
//
// THE RULE. Ask B is the ask that ask A follows when B is the most recent
// ask (the highest id) such that
//
//   - B is older than A (B.id < A.id) and has the same owner;
//   - B is an officer's ask too (it has an item_context) and is not a
//     session's question to the chief;
//   - B's own item is A's own item, or one of the items A references.
//
// So an ask raised again about the same item (its answer sent it back to the
// officer, which asks once more) follows the previous one, and an ask that
// references the item an earlier ask was raised from follows that ask — the
// chain an officer leaves when it raises item 796 after asking about 748.
// Only the newest such ask is named: each ask links one step back, and the
// earlier one links on from its own page.
//
// 🔴 THE SAME OWNER IS THE QUERY'S OWN PREDICATE (b.owner_id = a.owner_id),
// AND IT IS LOAD-BEARING: it is read as the caller, never system scope, but
// attention_asks is TEAM-READABLE (0127), so row-level security alone would
// let a member's own ask "follow" a team's ask that shares an item id — two
// different owners' work, linked. B's owner and to_chief come back with it,
// so a caller checks whether the reader may open B's page (askHasPage) on
// B's own row, not on A's.
// ---------------------------------------------------------------------------

// FollowedAsk is the earlier ask an ask follows: its id, owner and whether
// it is a question to the chief.
type FollowedAsk struct {
	ID, Owner int64
	ToChief   bool
}

// FollowedAsks is, for each of ids that is an officer's ask the caller may
// read, the ask it follows (the rule above); an ask that follows none is
// absent from the map.
func (s *PGStore) FollowedAsks(ctx context.Context, ids []int64) (map[int64]FollowedAsk, error) {
	out := map[int64]FollowedAsk{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT a.id, b.id, b.owner_id, b.to_chief
		FROM attention_asks a
		CROSS JOIN LATERAL (
			SELECT b.id, b.owner_id, b.to_chief FROM attention_asks b
			WHERE b.owner_id = a.owner_id AND b.id < a.id AND NOT b.to_chief
			  AND b.item_context IS NOT NULL
			  AND b.item_context->>'item_id' IN (
				SELECT a.item_context->>'item_id'
				UNION
				SELECT r->>'id' FROM jsonb_array_elements(CASE WHEN jsonb_typeof(a.refs) = 'array' THEN a.refs ELSE '[]'::jsonb END) r
				WHERE r->>'kind' = 'item')
			ORDER BY b.id DESC LIMIT 1) b
		WHERE a.id = ANY($1) AND a.item_context IS NOT NULL`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			a int64
			b FollowedAsk
		)
		if err := rows.Scan(&a, &b.ID, &b.Owner, &b.ToChief); err != nil {
			return nil, err
		}
		out[a] = b
	}
	return out, rows.Err()
}
