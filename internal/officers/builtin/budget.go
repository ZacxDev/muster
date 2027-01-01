package builtin

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// THE BUILT-IN SIDE OF A BUILTIN OFFICER'S DAILY BUDGET AND ROUTINE BATCHING
// (internal/officers budget.go has the rules):
//
//   - SpentToday is the spend the cap is measured against: the officer's
//     officer_llm_usage rows for the UTC day, every pool and instance summed —
//     what PutUsage books from the instances' transcripts and the LLM proxy
//     books from the provider. It is the wake loop's read (officers.
//     BudgetBackend) and the claim's.
//   - Claim and ClaimNext refuse an officer over its budget any item that does
//     not bypass it, so an instance woken for its owner's item cannot drain
//     the rest of the queue on the same spent day.
//   - The store gives a routine item its not_before at enqueue (deferRoutine).
// ---------------------------------------------------------------------------

var _ officers.BudgetBackend = (*Backend)(nil)

// rowQuerier is what spentToday reads through: the pool or a transaction.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// spendSum is THE sum the daily budget is measured against: an officer's
// officer_llm_usage cost for one UTC day, every pool and instance summed.
// spentTodaySQL (one officer) and spentOnSQL (the sidebar's batch) both read
// it, so the two cannot disagree on what "spent" means.
const spendSum = `coalesce(sum(cost_usd), 0)::float8 FROM officer_llm_usage`

// spentTodaySQL is spendSum for one officer.
const spentTodaySQL = `SELECT ` + spendSum + `
	WHERE owner_id = $1 AND officer = $2 AND day = $3::date`

// spentOnSQL is spendSum for every officer of the owners $1, one row each that
// booked anything on the day $2.
const spentOnSQL = `SELECT owner_id, officer, ` + spendSum + `
	WHERE owner_id = ANY($1::bigint[]) AND day = $2::date GROUP BY owner_id, officer`

// spendDay is the UTC day now falls on, as the usage rows key it.
func spendDay(now time.Time) string { return now.UTC().Format("2006-01-02") }

func (b *Backend) spentToday(ctx context.Context, q rowQuerier, now time.Time) (float64, error) {
	var spent float64
	err := q.QueryRow(ctx, spentTodaySQL, b.officer.Owner, b.officer.ID, spendDay(now)).Scan(&spent)
	return spent, err
}

// OfficerRef names one officer: its owner and its id.
type OfficerRef struct {
	Owner   int64
	Officer string
}

// SpentOn is, in ONE query, the spend on now's UTC day of every officer of
// owners that booked any (spendSum, the budget's own sum); an officer absent
// from the map spent nothing that day. Read under ctx's principal (row-level
// security), as the sidebar's Officers section reads it. An error is the read
// failing — the caller draws no figure, never a zero.
func (s *Store) SpentOn(ctx context.Context, owners []int64, now time.Time) (map[OfficerRef]float64, error) {
	out := map[OfficerRef]float64{}
	if len(owners) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, spentOnSQL, owners, spendDay(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r OfficerRef
		var v float64
		if err := rows.Scan(&r.Owner, &r.Officer, &v); err != nil {
			return nil, err
		}
		out[r] = v
	}
	return out, rows.Err()
}

// SpentToday implements officers.BudgetBackend: the officer's spend on now's
// UTC day, in USD, read as its owner.
func (b *Backend) SpentToday(ctx context.Context, now time.Time) (float64, error) {
	spent, err := b.spentToday(b.scope(ctx), b.store.pool, now)
	if err != nil {
		return 0, outage("usage", err)
	}
	return spent, nil
}

// budgetGate is what a claim at now may take under the officer's daily
// budget: held is true when the budget is spent OR the spend — or the cap
// stored over the declared one (the page's limit, today's raise) — cannot be
// read (unreadable); then only an item that bypasses the budget (its owner's,
// non-routine) is claimable, so an instance woken for its owner's item can
// still take it while nothing else is handed out (fail closed for everything
// the cap holds back, never for the owner). An officer with no budget reads
// no spend and holds nothing — and an unreadable stored cap holds only an
// officer DECLARED with a budget (officers.Officer.UnreadableCapHolds).
//
// 🔴 THE CAP IS officers.Officer.DailyBudget over what is stored (dailyCap),
// never the declared daily_budget_usd read alone: a limit set on the page
// lower than the declared one is the one the claim holds it to.
//
// 🔴 READ BEFORE THE CLAIM'S TRANSACTION, NEVER IN IT: a failed statement
// aborts a Postgres transaction, so a spend read that failed inside it would
// fail the claim itself instead of narrowing it.
func (b *Backend) budgetGate(ctx context.Context, now time.Time) budgetHold {
	o := b.officer
	c, err := dailyCap(b.scope(ctx), b.store.pool, o.Owner, o.ID, now)
	if err == nil && b.faultCapRead {
		err = errors.New("fault: the stored cap read failed")
	}
	if err != nil {
		// Held only when it is declared with a budget
		// (officers.Officer.UnreadableCapHolds, the wake loop's rule too).
		if !o.UnreadableCapHolds() {
			return budgetHold{}
		}
		return budgetHold{held: true, unreadable: true, budget: o.DailyBudget(officers.DailyCap{})}
	}
	budget := o.DailyBudget(c)
	if budget <= 0 {
		return budgetHold{}
	}
	spent, err := b.spentToday(b.scope(ctx), b.store.pool, now)
	if err != nil || b.faultSpendRead {
		return budgetHold{held: true, unreadable: true, budget: budget}
	}
	return budgetHold{held: o.OverBudget(c, spent), spent: spent, budget: budget}
}

// budgetHold is budgetGate's answer: whether the claim is held, whether
// because something could not be read, the spend read and the cap.
type budgetHold struct {
	held, unreadable bool
	spent, budget    float64
}

// overBudgetClaimable narrows claim-next's `claimable` for an officer over
// its daily budget: Officer.BypassesBudget in SQL — the owner enqueued it,
// and its kind is not one of $7 (the officer's routine_kinds).
const overBudgetClaimable = ` AND origin = '` + officers.OriginOwner + `' AND NOT (kind = ANY($7::text[]))`

// overBudgetRefusal is the claim's 409 for an item a spent (or unreadable)
// budget holds back.
func overBudgetRefusal(h budgetHold, now time.Time) error {
	if h.unreadable {
		return refuse(409, "over_budget", "the officer's spend for its daily budget cannot be read: only its owner's own non-routine items are claimable until it can",
			map[string]any{"daily_budget_usd": h.budget, "spend_unreadable": true})
	}
	return refuse(409, "over_budget", "the officer's daily budget is spent: only its owner's own non-routine items are claimable until it resets",
		map[string]any{"spent_usd": h.spent, "daily_budget_usd": h.budget, "resets_at": officers.CapResetAt(now)})
}

// asItem is the part of it the budget rules read.
func (it itemRow) asItem() officers.Item {
	return officers.Item{Kind: it.Kind, Origin: it.Origin}
}

// RoutinePolicy answers which officer (its Budget) an item for owner's
// officer id is enqueued for; ok false for an officer the roster does not
// declare (then nothing is deferred). internal/api sets it to the live
// registry (officers.Registry.ForOwner).
type RoutinePolicy func(owner int64, officer string) (officers.Officer, bool)

// SetRoutinePolicy installs p: from then on, an item of one of its officer's
// routine_kinds enqueued with no not_before of its own is given the next
// routine_wake_at (officers.Officer.RoutineDue). Safe to call while the
// store is in use.
func (s *Store) SetRoutinePolicy(p RoutinePolicy) {
	s.routine.Store(&p)
}

// deferRoutine is n with its routine not_before, when n's officer batches
// n's kind and n names no not_before of its own (an explicit one is the
// caller's to choose).
func (s *Store) deferRoutine(owner int64, n NewItem, now time.Time) NewItem {
	p := s.routine.Load()
	if p == nil || *p == nil || n.NotBefore != nil {
		return n
	}
	o, ok := (*p)(owner, n.Officer)
	if !ok {
		return n
	}
	n.NotBefore = o.RoutineDue(n.Kind, now)
	return n
}

// routinePolicyHolder is the Store's field type for its RoutinePolicy.
type routinePolicyHolder = atomic.Pointer[RoutinePolicy]
