package builtin

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ItemRef is one officer item as an ask's reference card draws it
// (internal/api ask_refs.go): what it is, and where it stands NOW.
type ItemRef struct {
	ID         int64
	Officer    string
	Kind       string
	SubjectKey string
	Status     string
	Outcome    string
	UpdatedAt  time.Time
}

// ItemRefOf is item id as ctx's principal may read it: row-level security
// decides whose, so another owner's item — or one that does not exist — is
// ErrNotFound, never an error the card would show.
func (s *Store) ItemRefOf(ctx context.Context, id int64) (ItemRef, error) {
	var r ItemRef
	err := s.pool.QueryRow(ctx, `SELECT id, officer, kind, subject_key, status, coalesce(outcome, ''), updated_at
		FROM officer_items WHERE id = $1`, id).Scan(&r.ID, &r.Officer, &r.Kind, &r.SubjectKey, &r.Status, &r.Outcome, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ItemRef{}, ErrNotFound
	}
	return r, err
}
