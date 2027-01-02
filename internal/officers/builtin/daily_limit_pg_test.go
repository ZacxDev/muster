package builtin_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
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

// TestAnUnreadableLimitDoesNotHoldTheClaimOfAnOfficerWithNoBudget: the stored
// limit and raise read fails (FaultCapRead). An officer declared with no
// budget, and no limit stored, claims a plugin item at $40 spent — the failed
// read cannot make a budget it never had. Control: the declared $10 officer
// under the same fault holds the plugin item back (fail closed).
func TestAnUnreadableLimitDoesNotHoldTheClaimOfAnOfficerWithNoBudget(t *testing.T) {
	s := budgetStore(t)
	now := time.Date(2000, 3, 4, 12, 0, 0, 0, time.UTC)
	none := budgetOfficerDecl(t)
	none.Budget.DeclaredUSD = 0
	bookSpend(t, s, "2000-03-04", "judgement", 1, 40)
	b := builtin.NewBackend(s, none, func() time.Time { return now }, dbtest.AsOperator)
	b.FaultCapRead()
	want := enqueueAs(t, s, "plugin.reply", "pa", "", now)
	raw, err := b.ClaimNext(context.Background(), "officer-budgetdemo-main-1", 300, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := claimedID(t, raw); got != want {
		t.Fatalf("no budget, the cap unreadable: claim-next took %q, want the plugin item %q", got, want)
	}

	ctl := builtin.NewBackend(s, budgetOfficerDecl(t), func() time.Time { return now }, dbtest.AsOperator)
	ctl.FaultCapRead()
	enqueueAs(t, s, "plugin.reply", "pb", "", now)
	raw, err = ctl.ClaimNext(context.Background(), "officer-budgetdemo-main-2", 300, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := claimedID(t, raw); got != "" {
		t.Fatalf("control: declared $10, the cap unreadable, claim-next took %q (want held)", got)
	}
}

// TestSetDailyLimitIsBoundedAuditedAndTheOwnersOwn: the owner's $6.75 is
// stored with its audit row; another user's principal reaches no def
// (ErrNotFound) and writes nothing; a value outside 0-1000 is ErrInvalid; nil
// clears it.
func TestSetDailyLimitIsBoundedAuditedAndTheOwnersOwn(t *testing.T) {
	s := budgetStore(t)
	dsn := dbtest.DSN(t)
	wipe := func() {
		dbtest.OwnerExec(t, dsn, `DELETE FROM audit_log WHERE action = '`+builtin.DailyLimitAuditAction+`'`)
	}
	wipe()
	t.Cleanup(wipe)
	now := time.Date(2000, 3, 4, 12, 0, 0, 0, time.UTC)
	limitOf := func() *float64 {
		t.Helper()
		c, err := s.DailyCapOf(ctxOp(), 1, budgetOfficer, now)
		if err != nil {
			t.Fatal(err)
		}
		return c.Limit
	}
	other := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 987311, Role: authz.RoleMember, Via: authz.ViaSession})
	v := 6.75
	if err := s.SetDailyLimit(other, 1, budgetOfficer, &v, "session", true); !errors.Is(err, builtin.ErrNotFound) {
		t.Fatalf("another user's principal: %v, want ErrNotFound", err)
	}
	if l := limitOf(); l != nil {
		t.Fatalf("another user's refused write stored %v", *l)
	}
	for _, bad := range []float64{-0.01, 1000.01, math.NaN(), math.Inf(1)} {
		if err := s.SetDailyLimit(ctxOp(), 1, budgetOfficer, &bad, "session", true); !errors.Is(err, builtin.ErrInvalid) {
			t.Errorf("$%v: %v, want ErrInvalid", bad, err)
		}
	}
	if err := s.SetDailyLimit(ctxOp(), 1, budgetOfficer, &v, "session", true); err != nil {
		t.Fatal(err)
	}
	if l := limitOf(); l == nil || *l != 6.75 {
		t.Fatalf("stored %v, want 6.75", l)
	}
	var audits int
	if err := s.Pool().QueryRow(ctxOp(), `SELECT count(*) FROM audit_log WHERE action = $1`, builtin.DailyLimitAuditAction).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("%d audit row(s) (%v), want 1", audits, err)
	}
	if err := s.SetDailyLimit(ctxOp(), 1, budgetOfficer, nil, "session", true); err != nil || limitOf() != nil {
		t.Fatalf("clear: %v, limit %v", err, limitOf())
	}
}
