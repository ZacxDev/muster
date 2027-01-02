package builtin_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestCloseHandedBackTouchesOnlyAnEscalatedItem: 🔴 an open, a claimed, a
// waiting and a finished item, and another officer's or owner's escalated one,
// answer ErrNotHandedBack and keep their status and summary: work a running
// officer has is never closed here. Control: the escalated item closes.
func TestCloseHandedBackTouchesOnlyAnEscalatedItem(t *testing.T) {
	w, _, _ := asksWorld(t)
	dsn := dbtest.DSN(t)
	id := mustInt(w.AddItem(backendtest.OfficerA, "k", "s", officers.TierJudgement, ""))
	set := func(status string) {
		t.Helper()
		dbtest.OwnerExec(t, dsn, `UPDATE officer_items SET status = $1, outcome = CASE WHEN $1 = 'done' THEN 'done' WHEN $1 = 'escalated' THEN 'escalated' END,
			claimed_by = CASE WHEN $1 = 'claimed' THEN 'i1' END, lease_expires_at = CASE WHEN $1 = 'claimed' THEN now() END, summary = 'report' WHERE id = $2`, status, id)
	}
	check := func(what, want string) {
		t.Helper()
		var status, summary string
		if err := w.store.Pool().QueryRow(ctxOp(), `SELECT status, summary FROM officer_items WHERE id = $1`, id).Scan(&status, &summary); err != nil {
			t.Fatal(err)
		}
		if status != want || summary != "report" {
			t.Fatalf("%s: the item is %s %q, want %s, untouched", what, status, summary, want)
		}
	}
	for _, status := range []string{"open", "claimed", "waiting", "done"} {
		set(status)
		if _, _, err := w.store.CloseHandedBack(ctxOp(), 1, backendtest.OfficerA, id, "no_action", "why", w.clock()); !errors.Is(err, builtin.ErrNotHandedBack) {
			t.Fatalf("%s: %v, want ErrNotHandedBack", status, err)
		}
		check(status, status)
	}
	set("escalated")
	if _, _, err := w.store.CloseHandedBack(ctxOp(), 1, "other:area", id, "no_action", "why", w.clock()); !errors.Is(err, builtin.ErrNotHandedBack) {
		t.Fatalf("another officer's: %v, want ErrNotHandedBack", err)
	}
	if _, _, err := w.store.CloseHandedBack(ctxOp(), 2, backendtest.OfficerA, id, "no_action", "why", w.clock()); !errors.Is(err, builtin.ErrNotHandedBack) {
		t.Fatalf("another owner's: %v, want ErrNotHandedBack", err)
	}
	check("another's", "escalated")
	dbtest.OwnerExec(t, dsn, `UPDATE officer_items SET summary = repeat('é', 24576) WHERE id = $1`, id)
	dbtest.OwnerExec(t, dsn, `UPDATE officer_items SET headline = 'h', report_checked = 'c', report_did = 'd', report_proposes = 'p', report_needs_you = 'n' WHERE id = $1`, id)
	var before, after, report string
	if err := w.store.Pool().QueryRow(ctxOp(), `SELECT updated_at::text FROM officer_items WHERE id = $1`, id).Scan(&before); err != nil {
		t.Fatal(err)
	}
	raw, withdraw, err := w.store.CloseHandedBack(ctxOp(), 1, backendtest.OfficerA, id, "no_action", "why", w.clock())
	if err != nil || len(withdraw) != 0 || !strings.Contains(string(raw), `: why\n\né`) {
		t.Fatalf("the escalated item: %.120s withdraw %v (%v), want it closed with the reason first", raw, withdraw, err)
	}
	// 🔴 The officer's report stays whole, and the close is no news of the
	// officer's: what "new" and "last finished" are read from does not move.
	if err := w.store.Pool().QueryRow(ctxOp(), `SELECT updated_at::text, concat_ws('|', headline, report_checked, report_did, report_proposes, report_needs_you) FROM officer_items WHERE id = $1`, id).
		Scan(&after, &report); err != nil || after != before || report != "h|c|d|p|n" {
		t.Fatalf("after the close: updated %s (was %s), report %q (%v)", after, before, report, err)
	}
}
