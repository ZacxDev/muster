package attention

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// THE OWNER'S SAY-SO AN ASK WAS FILED UNDER (migration 0243; internal/api
// chief_say_so.go). When the chief files a question during a turn that counts
// as its owner's say-so — the owner's own typed message, or an answer of
// theirs chained from one — muster stamps the ask with that typed message and
// how many answers lie between it and the ask. The owner's answer to the ask
// then counts as their say-so in turn, checked again when the chief acts on
// it. Written once, by muster's own check, never from what the chief sends.

// SaySo is the say-so ask was filed under: RootMessageID is the owner's typed
// chat message (0: none — the ask was filed in a turn that did not count),
// Depth the answers between it and the ask.
type SaySo struct {
	RootMessageID int64
	Depth         int
}

// RecordSaySo stamps ask id (the caller's, under row-level security) with so,
// once: an ask already stamped keeps its stamp. A zero so writes nothing.
func (s *PGStore) RecordSaySo(ctx context.Context, id int64, so SaySo) error {
	if id <= 0 || so.RootMessageID <= 0 || so.Depth < 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx, `UPDATE attention_asks SET say_so_message_id = $2, say_so_depth = $3
		WHERE id = $1 AND say_so_message_id IS NULL`, id, so.RootMessageID, so.Depth)
	return err
}

// SaySoOf is ask id's say-so (zero for none); ErrNotFound for an ask the
// caller cannot read.
func (s *PGStore) SaySoOf(ctx context.Context, id int64) (SaySo, error) {
	var so SaySo
	err := s.pool.QueryRow(ctx, `SELECT coalesce(say_so_message_id, 0), coalesce(say_so_depth, 0) FROM attention_asks WHERE id = $1`, id).
		Scan(&so.RootMessageID, &so.Depth)
	if errors.Is(err, pgx.ErrNoRows) {
		return SaySo{}, ErrNotFound
	}
	if err != nil {
		return SaySo{}, err
	}
	if so.RootMessageID <= 0 {
		return SaySo{}, nil
	}
	return so, nil
}
