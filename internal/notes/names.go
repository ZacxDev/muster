package notes

import "context"

// namesBodyRunes is how much of a task's text Names reads: a task with no title
// is called by its first line.
const namesBodyRunes = 2000

// Names is, for each of ids that names a live task ctx's principal can read,
// what the task is called by and where it stands: its id, owner, title, status
// and the start of its text, and NOTHING else of the note. ONE query, as
// LiveIDs, for a caller that lists many.
func (s *PGStore) Names(ctx context.Context, ids []int64) (map[int64]Note, error) {
	out := make(map[int64]Note, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id, owner_id, title, status, left(body, $2) FROM notes WHERE id = ANY($1) AND `+liveOnly, ids, namesBodyRunes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n Note
		if err := rows.Scan(&n.ID, &n.OwnerID, &n.Title, &n.Status, &n.Body); err != nil {
			return nil, err
		}
		out[n.ID] = n
	}
	return out, rows.Err()
}

// Names is store's Names: one read when the store (or the store a
// WithStatusLogging decorator wraps) has it, else one Get per id.
func Names(ctx context.Context, store Store, ids []int64) (map[int64]Note, error) {
	if d, ok := store.(*statusLoggingStore); ok {
		store = d.Store
	}
	if n, ok := store.(interface {
		Names(ctx context.Context, ids []int64) (map[int64]Note, error)
	}); ok {
		return n.Names(ctx, ids)
	}
	out := make(map[int64]Note, len(ids))
	for _, id := range ids {
		if n, err := store.Get(ctx, id); err == nil {
			out[id] = n
		}
	}
	return out, nil
}
