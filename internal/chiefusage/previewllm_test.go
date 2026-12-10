package chiefusage

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestOneReservationLedgerKeepsEachBudgetToItsOwn: a chief session's and a
// preview chat's requests in flight are held in the ONE reservations table
// (chief_session_llm_reservations), and each budget reads only its own: a
// preview's reservation is not in the owner's chief-session day, a session's
// is not in the preview's. Settling a preview's books its own day and drops
// its reservation; a row naming both budgets, or neither, is refused.
func TestOneReservationLedgerKeepsEachBudgetToItsOwn(t *testing.T) {
	s, _ := pgUsage(t)
	dsn := dbtest.DSN(t)
	dbtest.OwnerExec(t, dsn, `TRUNCATE chief_session_llm_usage, chief_session_llm_reservations, preview_chat_llm_usage`)
	const preview = "cccccccccccccccccccccccccc"
	day := time.Date(2031, 4, 2, 0, 0, 0, 0, time.UTC)
	pid, err := s.ReservePreview(as(2), preview, "owner", day, time.Minute, func(PreviewSpend) float64 { return 0.5 })
	if err != nil || pid <= 0 {
		t.Fatalf("ReservePreview: %d %v", pid, err)
	}
	sp, err := s.Spend(as(2), 901, day)
	if err != nil || sp.DayReserved != 0 || sp.SessionReserved != 0 {
		t.Fatalf("the chief's day %+v (%v): a preview's reservation counted against the chief sessions' cap", sp, err)
	}
	sid, _, err := s.Reserve(as(2), 901, day, time.Minute, func(SessionSpend) float64 { return 0.25 })
	if err != nil || sid <= 0 {
		t.Fatalf("Reserve: %d %v", sid, err)
	}
	ps, err := s.PreviewSpendOf(as(2), preview, "owner", day)
	if err != nil || math.Abs(ps.Reserved-0.5) > 1e-9 || ps.Spent != 0 || math.Abs(ps.ViewerReserved-0.5) > 1e-9 || ps.WatchersReserved != 0 {
		t.Fatalf("the preview's day %+v (%v), want reserved 0.5: a session's reservation counted against the preview", ps, err)
	}
	if sp, _ := s.Spend(as(2), 901, day); math.Abs(sp.DayReserved-0.25) > 1e-9 {
		t.Fatalf("CONTROL: the chief's own reservation reads %v, want 0.25", sp.DayReserved)
	}
	if err := s.SettlePreview(as(2), pid, PreviewUsage{Preview: preview, Viewer: "owner", Day: day, Input: 10, Output: 3, CostUSD: 0.125}); err != nil {
		t.Fatal(err)
	}
	if ps, _ := s.PreviewSpendOf(as(2), preview, "owner", day); math.Abs(ps.Spent-0.125) > 1e-9 || ps.Reserved != 0 {
		t.Fatalf("after settling, the preview's day %+v, want spent 0.125 and nothing held", ps)
	}
	if ps, _ := s.PreviewSpendOf(as(3), preview, "owner", day); ps.Spent != 0 || ps.Reserved != 0 {
		t.Fatalf("owner 3 reads owner 2's preview as %+v", ps)
	}
	if err := s.Release(as(2), sid); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO chief_session_llm_reservations (owner_id, session_id, preview_id, preview_viewer, amount_usd, expires_at) VALUES (2, 5, '` + preview + `', 'owner', 1, now() + interval '1 minute')`,
		`INSERT INTO chief_session_llm_reservations (owner_id, amount_usd, expires_at) VALUES (2, 1, now() + interval '1 minute')`,
	} {
		ctx := authz.System(context.Background())
		if _, err := s.pool.Exec(ctx, q); err == nil {
			t.Errorf("a reservation of both budgets, or of neither, was accepted: %s", q)
		}
	}
}
