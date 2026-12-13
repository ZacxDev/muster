package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// AN OWNER'S "RAISE CAP FOR TODAY" (officer_cap_raises, 0157)
//
// The owner of a builtin officer held by its daily budget may raise that
// budget for the CURRENT UTC DAY only, from the officer's page. The raise is a
// row keyed by the UTC day; every reader asks for today's row and nothing
// else, so it ends at the next UTC midnight by construction (no cleanup job).
// Readers apply it through officers.Officer.DailyBudget, which only ever
// raises.
//
//   - RaiseCapToday writes it: one more day's worth (the daily limit: the one
//     set on its page, else the declared budget — Officer.RaiseStep) on
//     top of today's cap, at most MaxCapRaisesPerDay times a day, and the
//     audit_log row (who, which officer, old and new cap, until when) in the
//     SAME transaction — a raise without its audit row never commits.
//   - dailyCap (daily_limit.go) is the wake loop's and the claim's read of it
//     with the page's limit (officers.DailyCapBackend), as the officer's
//     owner; DailyCapsOn the pages' batched read.
//
// 🔴 PERSONAL: owner_id is the officer's owner, under owner_isolation, so only
// the owner's own principal reads or writes it. A team's officer is never
// raised here (its owner is a team, no person's principal).
// ---------------------------------------------------------------------------

// MaxCapRaisesPerDay bounds how many raises one officer takes in one UTC day:
// at most that many extra days' worth of budget.
const MaxCapRaisesPerDay = 3

// CapRaiseAuditAction is the audit_log action of a raise.
const CapRaiseAuditAction = "officer.cap_raise"

// ErrNoBudget: the officer has no daily budget, so there is nothing to raise.
var ErrNoBudget = errors.New("builtin: the officer has no daily budget")

// CapRaise is a raise as written: the cap before and after, and when it ends
// (the next UTC midnight).
type CapRaise struct {
	Old, New float64
	Until    time.Time
}

// RaiseCapToday raises o's daily budget for now's UTC day by one more day's
// worth (o's daily limit: Officer.RaiseStep — the limit set on its page, else
// its declared daily_budget_usd), as ctx's principal — who must be o's owner
// (row-level security refuses anyone else's row) — and appends the audit_log
// row naming them (via) in the same transaction. A raise past
// MaxCapRaisesPerDay is ErrInvalid; an officer with no budget ErrNoBudget.
func (s *Store) RaiseCapToday(ctx context.Context, o officers.Officer, via string, now time.Time) (CapRaise, error) {
	return s.RaiseCapTodayBy(ctx, o, via, now, 1)
}

// RaiseCapTodayBy is RaiseCapToday by share of one day's worth: 1 is the
// page's raise, 0.5 the phone's "+50% today" (internal/api
// phone_decisions.go). The bound is the same (MaxCapRaisesPerDay days'
// worth on top of the limit), whatever the share; a share outside (0, 1] is
// ErrInvalid.
func (s *Store) RaiseCapTodayBy(ctx context.Context, o officers.Officer, via string, now time.Time, share float64) (CapRaise, error) {
	if !(share > 0 && share <= 1) {
		return CapRaise{}, fmt.Errorf("%w: a raise is a share of one day's budget, above 0 and at most 1", ErrInvalid)
	}
	until := officers.CapResetAt(now)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CapRaise{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	limit, err := dailyLimit(ctx, tx, o.Owner, o.ID)
	if err != nil {
		return CapRaise{}, err
	}
	step := o.RaiseStep(officers.DailyCap{Limit: limit})
	if step <= 0 {
		return CapRaise{}, ErrNoBudget
	}
	// Atomic under concurrent raises: the upsert adds to whatever is there.
	add := step * share
	var raised float64
	if err := tx.QueryRow(ctx, `INSERT INTO officer_cap_raises (owner_id, officer, day, daily_usd, raised_at) VALUES ($1, $2, $3::date, $4::float8 + $6::float8, $5)
		ON CONFLICT (owner_id, officer, day) DO UPDATE SET daily_usd = greatest(officer_cap_raises.daily_usd, $4::float8) + $6::float8, raised_at = EXCLUDED.raised_at
		RETURNING daily_usd`, o.Owner, o.ID, spendDay(now), step, now, add).Scan(&raised); err != nil {
		return CapRaise{}, classify(err)
	}
	if most := step * float64(1+MaxCapRaisesPerDay); raised > most+1e-9 {
		// In money, not a count of raises: MaxCapRaisesPerDay bounds days'
		// WORTH, and the phone's raise is half of one, so "raised 3 times"
		// would be false after six of them (or two and a half).
		return CapRaise{}, fmt.Errorf("%w: raising it by $%.2f would take today's budget past $%.2f, the most for one day (%d more days' worth on top of $%.2f); it is $%.2f now and resets at %s",
			ErrInvalid, add, most, MaxCapRaisesPerDay, step, raised-add, until.Format("15:04 UTC"))
	}
	r := CapRaise{Old: raised - add, New: raised, Until: until}
	detail, _ := json.Marshal(map[string]any{"officer": o.ID, "officer_owner": o.Owner, "old_daily_usd": r.Old, "new_daily_usd": r.New,
		"declared_daily_usd": step, "day": spendDay(now), "until": until.UTC().Format(time.RFC3339)})
	if _, err := tx.Exec(ctx, `INSERT INTO audit_log (user_id, via, action, object, detail) VALUES ($1, $2, $3, $4, $5::jsonb)`,
		o.Owner, via, CapRaiseAuditAction, "officer_def:"+o.ID, detail); err != nil {
		return CapRaise{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CapRaise{}, err
	}
	return r, nil
}
