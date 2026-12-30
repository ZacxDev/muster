// Package codexspend is the book of what the Codex in muster's containers spends on
// muster's OpenAI key, and the limits kept from it (migration 0269,
// docs/codex-containers.md).
//
// 🔴 THE LIMITS HOLD FOR SEVERAL REQUESTS AT ONCE, IN SEVERAL PROCESSES: the check and the
// hold are one transaction under a lock per owner, so each request sees the ones before
// it. A request holds the most it can cost until it is settled at what it did.
package codexspend

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/llmproxy"
)

// Limits are the owner's: DailyUSD on everything the key spends in a UTC day, and
// SessionUSD on one chat over its life (0: none).
type Limits struct{ DailyUSD, SessionUSD float64 }

// Spent is what counts against them now, requests in flight included.
type Spent struct{ Day, Session float64 }

// Left is what l leaves a chat that has spent s; bySession: its own limit is the nearer.
func (l Limits) Left(s Spent) (usd float64, bySession bool) {
	usd = l.DailyUSD - s.Day
	if l.SessionUSD > 0 && l.SessionUSD-s.Session < usd {
		return l.SessionUSD - s.Session, true
	}
	return usd, false
}

// refusal is what the person is told when there is no room; most is what the request could
// have cost at least, 0 when nothing was asked.
func (l Limits) refusal(s Spent, bySession bool, most float64) string {
	if left, _ := l.Left(s); left > 0 && most > 0 {
		whose, of, next := "for today", l.DailyUSD, "The limit starts again at 00:00 UTC"
		if bySession {
			whose, of, next = "for this chat", l.SessionUSD, "Continue in a new chat, which has less to read again"
		}
		return fmt.Sprintf("this message was not answered: $%.2f is left of the $%.2f %s, and muster first sets aside the most a message "+
			"could cost, here $%.2f. What it does not use is given back when the answer ends. %s", math.Floor(left*100)/100, of, whose, math.Ceil(most*100)/100, next)
	}
	if bySession {
		return fmt.Sprintf("this chat has used $%.2f of the $%.2f a Codex chat may spend, so this message was not answered. Continue in a new chat", s.Session, l.SessionUSD)
	}
	return fmt.Sprintf("Codex has used $%.2f of the $%.2f it may spend today, so this message was not answered. The limit starts again at 00:00 UTC", s.Day, l.DailyUSD)
}

// decide is THE budget decision: what to hold for ask and how long an answer it may
// write, or why it is refused. A request that asks for a longer answer than there is room
// for gets a shorter one, down to llmproxy.ResponsesMinOutput.
func (l Limits) decide(s Spent, ask llmproxy.ResponsesAsk) llmproxy.ResponsesHold {
	left, bySession := l.Left(s)
	out := min(ask.MaxOutput, int64(math.Floor((left-ask.InputUSD)/ask.USDPerOutput)))
	if !(ask.InputUSD > 0 && ask.USDPerOutput > 0) {
		return llmproxy.ResponsesHold{Refusal: "what this message would cost is not known, so it was not answered"}
	}
	if out < llmproxy.ResponsesMinOutput {
		return llmproxy.ResponsesHold{Refusal: l.refusal(s, bySession, ask.InputUSD+llmproxy.ResponsesMinOutput*ask.USDPerOutput)}
	}
	return llmproxy.ResponsesHold{MaxOutput: out, USD: ask.InputUSD + float64(out)*ask.USDPerOutput}
}

// Refusal is why a chat that has spent s may not start a turn, "" when it may.
func (l Limits) Refusal(s Spent) string {
	if left, bySession := l.Left(s); left <= 0 {
		return l.refusal(s, bySession, 0)
	}
	return ""
}

// Store is the book. ctx acts as the owner, whose rows alone it reads and writes.
type Store struct{ pool *pgxpool.Pool }

// New is the book in pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool} }

func owner(ctx context.Context) (int64, error) {
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return 0, errors.New("codexspend: no owner to act for")
	}
	return p.UserID, nil
}

const spentSQL = `SELECT
	coalesce(sum(coalesce(cost_usd, held_usd)) FILTER (WHERE day = $2::date), 0)::float8,
	coalesce(sum(coalesce(cost_usd, held_usd)) FILTER (WHERE session_key = $3), 0)::float8
	FROM codex_llm_requests WHERE owner_id = $1 AND (day = $2::date OR session_key = $3)`

// Spent is what counts against the limits of chat session on day.
func (s *Store) Spent(ctx context.Context, session string, day time.Time) (Spent, error) {
	o, err := owner(ctx)
	if err != nil {
		return Spent{}, err
	}
	var sp Spent
	err = s.pool.QueryRow(ctx, spentSQL, o, day.UTC().Format(time.DateOnly), session).Scan(&sp.Day, &sp.Session)
	return sp, err
}

// Ledger is the book for one chat of one agent, as the proxy asks it.
type Ledger struct {
	Store   *Store
	Limits  Limits
	AgentID int64
	Session string
}

var _ llmproxy.ResponsesLedger = Ledger{}

// Room implements llmproxy.ResponsesLedger.
func (l Ledger) Room(ctx context.Context, ask llmproxy.ResponsesAsk) (string, error) {
	sp, err := l.Store.Spent(ctx, l.Session, ask.Day)
	if err != nil {
		return "", fmt.Errorf("codexspend: room: %w", err)
	}
	return l.Limits.decide(sp, ask).Refusal, nil
}

// Hold implements llmproxy.ResponsesLedger.
func (l Ledger) Hold(ctx context.Context, ask llmproxy.ResponsesAsk) (llmproxy.ResponsesHold, error) {
	o, err := owner(ctx)
	if err != nil {
		return llmproxy.ResponsesHold{}, err
	}
	var h llmproxy.ResponsesHold
	err = pgx.BeginFunc(ctx, l.Store.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "muster.codex-spend:"+strconv.FormatInt(o, 10)); err != nil {
			return err
		}
		day := ask.Day.UTC().Format(time.DateOnly)
		var sp Spent
		if err := tx.QueryRow(ctx, spentSQL, o, day, l.Session).Scan(&sp.Day, &sp.Session); err != nil {
			return err
		}
		if h = l.Limits.decide(sp, ask); h.Refusal != "" {
			return nil
		}
		return tx.QueryRow(ctx, `INSERT INTO codex_llm_requests (owner_id, agent_id, session_key, model, day, held_usd)
			VALUES ($1, $2, $3, $4, $5::date, $6) RETURNING id`, o, l.AgentID, l.Session, ask.Model, day, h.USD).Scan(&h.ID)
	})
	if err != nil {
		return llmproxy.ResponsesHold{}, fmt.Errorf("codexspend: hold: %w", err)
	}
	return h, nil
}

// Settle implements llmproxy.ResponsesLedger.
func (l Ledger) Settle(ctx context.Context, id int64, u llmproxy.ResponsesUsage) error {
	o, err := owner(ctx)
	if err != nil {
		return err
	}
	tag, err := l.Store.pool.Exec(ctx, `UPDATE codex_llm_requests SET cost_usd = $3, estimated = $4, input_tokens = $5,
		cached_tokens = $6, cache_write_tokens = $7, output_tokens = $8, settled_at = now()
		WHERE id = $1 AND owner_id = $2 AND settled_at IS NULL`,
		id, o, u.USD, u.Estimated, u.Tokens.Input, u.Tokens.Cached, u.Tokens.CacheWrite, u.Tokens.Output)
	if err == nil && tag.RowsAffected() != 1 {
		err = fmt.Errorf("codexspend: request %d is not one that waits to be settled", id)
	}
	return err
}
