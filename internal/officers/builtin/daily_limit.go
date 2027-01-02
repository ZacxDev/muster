package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S DAILY SPENDING LIMIT, SET ON ITS PAGE (officer_defs.
// daily_limit_usd, 0205)
//
// Its owner — or, for a team's officer, a manager of the team (the def's own
// row-level security and share class decide) — sets a daily limit that takes
// precedence over the declared daily_budget_usd (MUSTER_OFFICERS). NULL is
// none (the declared one applies); 0 is no limit.
//
// 🔴 ONE READ, ONE RULE. dailyCap reads the limit and today's raise
// (officer_cap_raises, 0157) in ONE statement, and every reader applies them
// through officers.Officer.DailyBudget: the claim (budgetGate), the wake loop
// (Backend.DailyCapToday), a raise (RaiseCapToday, through dailyLimit), the
// pages (DailyCapsOn, DailyCapOf). A reader of the declared value alone is a
// reader that a limit set on the page does not reach.
// ---------------------------------------------------------------------------

// DailyLimitAuditAction is the audit_log action of a change of the limit.
const DailyLimitAuditAction = "officer.daily_limit"

// dailyCapSQL is one officer's stored cap for one UTC day: its page's limit
// (NULL: none) and its raise that day (NULL: none). It answers no row when the
// officer has no def the principal can read.
const dailyCapSQL = `SELECT d.daily_limit_usd,
	(SELECT r.daily_usd FROM officer_cap_raises r WHERE r.owner_id = d.owner_id AND r.officer = d.officer AND r.day = $3::date)
	FROM officer_defs d WHERE d.owner_id = $1 AND d.officer = $2`

// dailyCap is owner's officer's stored cap on now's UTC day (dailyCapSQL);
// nothing stored when it has no def.
func dailyCap(ctx context.Context, q rowQuerier, owner int64, officer string, now time.Time) (officers.DailyCap, error) {
	var limit, raise *float64
	err := q.QueryRow(ctx, dailyCapSQL, owner, officer, spendDay(now)).Scan(&limit, &raise)
	if errors.Is(err, pgx.ErrNoRows) {
		return officers.DailyCap{}, nil
	}
	if err != nil {
		return officers.DailyCap{}, err
	}
	c := officers.DailyCap{Limit: limit}
	if raise != nil {
		c.Raise = *raise
	}
	return c, nil
}

// dailyLimit is owner's officer's page limit alone (nil: none, or no def).
func dailyLimit(ctx context.Context, q rowQuerier, owner int64, officer string) (*float64, error) {
	var limit *float64
	err := q.QueryRow(ctx, `SELECT daily_limit_usd FROM officer_defs WHERE owner_id = $1 AND officer = $2`, owner, officer).Scan(&limit)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return limit, err
}

var _ officers.DailyCapBackend = (*Backend)(nil)

// DailyCapToday implements officers.DailyCapBackend: the officer's page limit
// and its raise on now's UTC day, read as its owner.
func (b *Backend) DailyCapToday(ctx context.Context, now time.Time) (officers.DailyCap, error) {
	c, err := dailyCap(b.scope(ctx), b.store.pool, b.officer.Owner, b.officer.ID, now)
	if err != nil {
		return officers.DailyCap{}, outage("daily cap", err)
	}
	return c, nil
}

// DailyCapOf is owner's officer's stored cap on now's UTC day, read under
// ctx's principal (row-level security: its own, or a team's it is in).
func (s *Store) DailyCapOf(ctx context.Context, owner int64, officer string, now time.Time) (officers.DailyCap, error) {
	return dailyCap(ctx, s.pool, owner, officer, now)
}

// DailyCapsOn is, in ONE query, the stored cap on now's UTC day of every
// officer of owners that has a page limit or a raise that day; an officer
// absent from the map has neither. Read under ctx's principal.
func (s *Store) DailyCapsOn(ctx context.Context, owners []int64, now time.Time) (map[OfficerRef]officers.DailyCap, error) {
	out := map[OfficerRef]officers.DailyCap{}
	if len(owners) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT d.owner_id, d.officer, d.daily_limit_usd, r.daily_usd
		FROM officer_defs d LEFT JOIN officer_cap_raises r ON r.owner_id = d.owner_id AND r.officer = d.officer AND r.day = $2::date
		WHERE d.owner_id = ANY($1::bigint[]) AND (d.daily_limit_usd IS NOT NULL OR r.daily_usd IS NOT NULL)`, owners, spendDay(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ref OfficerRef
		var limit, raise *float64
		if err := rows.Scan(&ref.Owner, &ref.Officer, &limit, &raise); err != nil {
			return nil, err
		}
		c := officers.DailyCap{Limit: limit}
		if raise != nil {
			c.Raise = *raise
		}
		out[ref] = c
	}
	return out, rows.Err()
}

// SetDailyLimit sets owner's officer's daily limit to usd (nil: none, so the
// declared daily_budget_usd applies again), as ctx's principal — row-level
// security and the def's share class decide who may (its owner; a manager of
// its team) — and, for a personal officer (audit), appends the audit_log row
// naming via in the same transaction. A value outside [0,
// officers.MaxLLMDailyBudgetUSD] is ErrInvalid; an officer with no def the
// principal may write, ErrNotFound.
func (s *Store) SetDailyLimit(ctx context.Context, owner int64, officer string, usd *float64, via string, audit bool) error {
	if usd != nil && (math.IsNaN(*usd) || math.IsInf(*usd, 0) || *usd < 0 || *usd > officers.MaxLLMDailyBudgetUSD) {
		return fmt.Errorf("%w: a daily limit is between $0 and $%v (0 is no limit)", ErrInvalid, officers.MaxLLMDailyBudgetUSD)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var old *float64
	if err := tx.QueryRow(ctx, `SELECT daily_limit_usd FROM officer_defs WHERE owner_id = $1 AND officer = $2 FOR UPDATE`, owner, officer).Scan(&old); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return classify(err)
	}
	tag, err := tx.Exec(ctx, `UPDATE officer_defs SET daily_limit_usd = $3, updated_at = now() WHERE owner_id = $1 AND officer = $2`, owner, officer, usd)
	if err != nil {
		return classify(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if audit {
		detail, _ := json.Marshal(map[string]any{"officer": officer, "officer_owner": owner, "old_daily_limit_usd": old, "new_daily_limit_usd": usd})
		if _, err := tx.Exec(ctx, `INSERT INTO audit_log (user_id, via, action, object, detail) VALUES ($1, $2, $3, $4, $5::jsonb)`,
			owner, via, DailyLimitAuditAction, "officer_def:"+officer, detail); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
