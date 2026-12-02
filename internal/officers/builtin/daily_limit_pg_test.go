package builtin_test

import (
	"context"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// THE DAILY LIMIT SET ON AN OFFICER'S PAGE (officer_defs.daily_limit_usd,
// 0205) IS THE ONE THE CLAIM ENFORCES, over its declared daily_budget_usd —
// lower and higher alike, and 0 is no limit. The claim reads it through
// officers.Officer.DailyBudget (budgetGate), so a page that saved it and a
// claim that ignored it cannot both be green.

func setLimit(t *testing.T, s *builtin.Store, v any) {
	t.Helper()
	if _, err := s.Pool().Exec(ctxOp(), `UPDATE officer_defs SET daily_limit_usd = $2 WHERE owner_id = 1 AND officer = $1`, budgetOfficer, v); err != nil {
		t.Fatal(err)
	}
}

// TestTheClaimHoldsAnOfficerToItsPageLimit: declared $10. At $7.30 spent the
// claim takes a plugin item (control). With a $5.25 limit set on the page the
// SAME spend holds it; with a $30.50 limit, $12.40 (over the declared $10) is
// claimable; with 0 (no limit), $500 is; with the limit cleared, $12.40 is
// held again by the declared $10.
func TestTheClaimHoldsAnOfficerToItsPageLimit(t *testing.T) {
	s := budgetStore(t)
	now := time.Date(2000, 3, 4, 12, 0, 0, 0, time.UTC)
	b := builtin.NewBackend(s, budgetOfficerDecl(t), func() time.Time { return now }, dbtest.AsOperator)
	claim := func() bool {
		t.Helper()
		raw, err := b.ClaimNext(context.Background(), "officer-budgetdemo-main-1", 300, "")
		if err != nil {
			t.Fatal(err)
		}
		return claimedID(t, raw) != ""
	}
	n := 0
	next := func() {
		n++
		enqueueAs(t, s, "plugin.reply", "p"+string(rune('a'+n)), "", now)
	}

	next()
	bookSpend(t, s, "2000-03-04", "judgement", 1, 7.30)
	if !claim() {
		t.Fatal("control: $7.30 of the declared $10 held the claim")
	}

	setLimit(t, s, 5.25)
	next()
	if claim() {
		t.Fatal("with a $5.25 limit set on its page, $7.30 spent still claimed: the claim reads the declared $10, not the limit")
	}
	// The item it held is still there; take it out of the way.
	setLimit(t, s, 30.50)
	if !claim() {
		t.Fatal("with a $30.50 limit, $7.30 spent held the claim")
	}
	bookSpend(t, s, "2000-03-04", "judgement", 1, 12.40)
	next()
	if !claim() {
		t.Fatal("with a $30.50 limit, $12.40 (over the declared $10) held the claim")
	}

	setLimit(t, s, 0)
	bookSpend(t, s, "2000-03-04", "judgement", 1, 500)
	next()
	if !claim() {
		t.Fatal("with no limit (0) set on its page, $500 held the claim")
	}

	setLimit(t, s, nil)
	bookSpend(t, s, "2000-03-04", "judgement", 1, 12.40)
	next()
	if claim() {
		t.Fatal("with the page's limit cleared, $12.40 of the declared $10 claimed")
	}
}
