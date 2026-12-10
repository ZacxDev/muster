package chiefusage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// WHAT A PREVIEW'S CHAT SPENDS (migration 0228; internal/previewchat ledger.go).
//
// The SAME reservation ledger as the chief's OpenRouter sessions
// (chief_session_llm_reservations, reserve/settle/Release above): a preview's
// reservation carries preview_id (and the viewer it is for) where a chief
// session's carries session_id, and each budget reads only its own (the
// chief's sums are over session_id, a preview's over its preview_id). What a
// preview booked is its own per-(viewer, day) row, preview_chat_llm_usage,
// because its cap is per preview and day — and shared out among its viewers —
// not per owner.
// ---------------------------------------------------------------------------

// PreviewSpend is a preview's day as its cap reads it: booked and held, in
// all, by the viewer asking, and by every viewer but the owner (the
// watchers).
type PreviewSpend struct {
	Spent, Reserved                 float64
	ViewerSpent, ViewerReserved     float64
	WatchersSpent, WatchersReserved float64
}

// PreviewUsage is one request of a preview's chat, booked to its (owner,
// preview, viewer, day) row.
type PreviewUsage struct {
	Preview   string
	Viewer    string
	Day       time.Time
	Input     int64
	Output    int64
	CostUSD   float64
	Estimated bool
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func previewSpend(ctx context.Context, q querier, o int64, preview, viewer string, day time.Time) (PreviewSpend, error) {
	var sp PreviewSpend
	err := q.QueryRow(ctx, `SELECT
		COALESCE((SELECT sum(cost_usd)::float8 FROM preview_chat_llm_usage WHERE owner_id = $1 AND preview_id = $2 AND day = $3::date), 0),
		COALESCE((SELECT sum(amount_usd)::float8 FROM chief_session_llm_reservations
			WHERE owner_id = $1 AND preview_id = $2 AND expires_at > now()), 0),
		COALESCE((SELECT sum(cost_usd)::float8 FROM preview_chat_llm_usage
			WHERE owner_id = $1 AND preview_id = $2 AND day = $3::date AND viewer = $4), 0),
		COALESCE((SELECT sum(amount_usd)::float8 FROM chief_session_llm_reservations
			WHERE owner_id = $1 AND preview_id = $2 AND preview_viewer = $4 AND expires_at > now()), 0),
		COALESCE((SELECT sum(cost_usd)::float8 FROM preview_chat_llm_usage
			WHERE owner_id = $1 AND preview_id = $2 AND day = $3::date AND viewer <> 'owner'), 0),
		COALESCE((SELECT sum(amount_usd)::float8 FROM chief_session_llm_reservations
			WHERE owner_id = $1 AND preview_id = $2 AND preview_viewer <> 'owner' AND expires_at > now()), 0)`,
		o, preview, day.UTC().Format("2006-01-02"), viewer).Scan(&sp.Spent, &sp.Reserved, &sp.ViewerSpent, &sp.ViewerReserved,
		&sp.WatchersSpent, &sp.WatchersReserved)
	return sp, err
}

// PreviewSpendOf reads preview's day for viewer, as ctx's owner.
func (s *PGStore) PreviewSpendOf(ctx context.Context, preview, viewer string, day time.Time) (PreviewSpend, error) {
	o, err := owner(ctx)
	if err != nil {
		return PreviewSpend{}, err
	}
	return previewSpend(ctx, s.pool, o, preview, viewer, day)
}

// ReservePreview holds the amount decide answers for viewer's request on
// preview's day (0 or less: nothing, id 0), under a per-preview lock, in the
// one reservation ledger.
func (s *PGStore) ReservePreview(ctx context.Context, preview, viewer string, day time.Time, ttl time.Duration,
	decide func(PreviewSpend) float64) (int64, error) {
	o, err := owner(ctx)
	if err != nil {
		return 0, err
	}
	return s.reserve(ctx, o, "muster.preview-chat-llm:"+preview, ttl, func(tx pgx.Tx) (float64, error) {
		sp, err := previewSpend(ctx, tx, o, preview, viewer, day)
		if err != nil {
			return 0, err
		}
		return decide(sp), nil
	}, "preview_id", preview, viewer)
}

// SettlePreview books u and drops reservation id (0: none), in one
// transaction.
func (s *PGStore) SettlePreview(ctx context.Context, id int64, u PreviewUsage) error {
	return s.settle(ctx, id, func(tx pgx.Tx) error {
		o, err := owner(ctx)
		if err != nil {
			return err
		}
		est := int64(0)
		if u.Estimated {
			est = 1
		}
		_, err = tx.Exec(ctx, `INSERT INTO preview_chat_llm_usage (owner_id, preview_id, viewer, day, requests, input_tokens, output_tokens, cost_usd, estimated_requests)
			VALUES ($1, $2, $3, $4::date, 1, $5, $6, $7, $8)
			ON CONFLICT (owner_id, preview_id, viewer, day) DO UPDATE SET requests = preview_chat_llm_usage.requests + 1,
			  input_tokens = preview_chat_llm_usage.input_tokens + EXCLUDED.input_tokens,
			  output_tokens = preview_chat_llm_usage.output_tokens + EXCLUDED.output_tokens,
			  cost_usd = preview_chat_llm_usage.cost_usd + EXCLUDED.cost_usd,
			  estimated_requests = preview_chat_llm_usage.estimated_requests + EXCLUDED.estimated_requests,
			  updated_at = now()`, o, u.Preview, u.Viewer, u.Day.UTC().Format("2006-01-02"), max(u.Input, 0), max(u.Output, 0),
			max(u.CostUSD, 0), est)
		return err
	})
}
