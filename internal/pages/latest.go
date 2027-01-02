package pages

import "context"

// Latest is owner's OWN pages (never a team's, which row-level security would
// also let its members list), newest activity first as Pages orders them: the
// first limit of them, with their id, title and times only, and how many there
// are in all. One query, whatever the number.
func (s *PGStore) Latest(ctx context.Context, owner int64, limit int) (list []Page, total int, err error) {
	rows, err := s.pool.Query(ctx, `SELECT p.id, p.owner_id, p.title, p.updated_at, count(*) OVER () FROM pages p
		WHERE p.owner_id = $1 ORDER BY p.updated_at DESC, p.id DESC LIMIT $2`, owner, limit)
	if err != nil {
		return nil, 0, wrap("latest", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p Page
		if err := rows.Scan(&p.ID, &p.OwnerID, &p.Title, &p.UpdatedAt, &total); err != nil {
			return nil, 0, wrap("latest", err)
		}
		list = append(list, p)
	}
	return list, total, wrap("latest", rows.Err())
}
