package builtin_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// WHAT A TRIAL RUN HOLDS BACK, AND WHEN IT EXPIRES (held_back.go), through
// the real store, on the world's injected clock.

// heldBackExpired is the sentence an expired item's record opens with, pinned
// literally (not read from builtin.HeldBackExpiredSummary).
const heldBackExpired = "Expired after 14 days: this officer was on a trial run, so this was recorded and never sent to its owner."

// setMode is the officer's Shadow / Live switch.
func setMode(t *testing.T, w *pgWorld, mode string) {
	t.Helper()
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE officer_defs SET mode = $1 WHERE owner_id = 1 AND officer = $2`, mode, backendtest.OfficerA)
}

// escalate is an item of subject its officer escalated at the world's clock,
// with no ask raised.
func escalate(t *testing.T, w *pgWorld, b *builtin.Backend, subject string) int64 {
	t.Helper()
	id := w.AddItem(backendtest.OfficerA, "k", subject, officers.TierJudgement, "")
	claimed(t, b, id)
	if _, err := b.Complete(context.Background(), id, "i1", officers.Completion{Outcome: "escalated", Summary: "what it found: " + subject,
		Report: &officers.ItemReport{Headline: "Headline of " + subject}}); err != nil {
		t.Fatalf("escalate %s: %v", subject, err)
	}
	return mustInt(id)
}

// itemEnd is item id's status, outcome ("" for none) and summary.
func itemEnd(t *testing.T, w *pgWorld, id int64) (status, outcome, summary string) {
	t.Helper()
	if err := w.store.Pool().QueryRow(authz.System(context.Background()), `SELECT status, coalesce(outcome, ''), coalesce(summary, '') FROM officer_items WHERE id = $1`, id).
		Scan(&status, &outcome, &summary); err != nil {
		t.Fatal(err)
	}
	return status, outcome, summary
}

// TestATrialRunsHeldBackItemsExpireAtFourteenDays: an item escalated on a
// trial run is counted as held back, is untouched a second before 14 days and
// is closed at 14 — done, no_action, its record opening with why it ended and
// keeping what the officer had reported — and is counted no more.
// RED at main: nothing closes it (it stayed escalated for ever).
func TestATrialRunsHeldBackItemsExpireAtFourteenDays(t *testing.T) {
	w, b, _ := asksWorld(t)
	setMode(t, w, "shadow")
	sys := authz.System(context.Background())
	id, start := escalate(t, w, b, "s1"), w.clock()
	if n, err := w.store.HeldBack(sys, 1, backendtest.OfficerA); err != nil || n != 1 {
		t.Fatalf("held back: %d %v, want 1", n, err)
	}
	if n, err := w.store.ExpireHeldBack(sys, start.Add(fourteenDays-time.Second), 100); err != nil || n != 0 {
		t.Fatalf("a second before 14 days %d expired (%v), want none", n, err)
	}
	if n, err := w.store.ExpireHeldBack(sys, start.Add(fourteenDays), 100); err != nil || n != 1 {
		t.Fatalf("at 14 days %d expired (%v), want 1", n, err)
	}
	status, outcome, summary := itemEnd(t, w, id)
	if want := heldBackExpired + "\n\nHeadline of s1\n\nwhat it found: s1"; status != "done" || outcome != "no_action" || summary != want {
		t.Fatalf("expired item: %s %s %q, want done no_action %q", status, outcome, summary, want)
	}
	if n, err := w.store.HeldBack(sys, 1, backendtest.OfficerA); err != nil || n != 0 {
		t.Fatalf("held back after it expired: %d %v, want 0", n, err)
	}
}

// TestHeldBackExpiryLeavesWhatMayWaitForItsOwner: 🔴 a year on, none of these
// is counted or touched: any item of a LIVE officer (one whose notice muster
// gave up on and one it held back before it went live included), and, on a
// trial run, one whose question reached its owner, one still to be delivered
// and one its owner escalated by hand. Control: the same officer's held-back
// item expires in the same read.
func TestHeldBackExpiryLeavesWhatMayWaitForItsOwner(t *testing.T) {
	w, b, _ := asksWorld(t)
	sys := authz.System(context.Background())
	expire := func() int {
		t.Helper()
		n, err := w.store.ExpireHeldBack(sys, w.clock().Add(365*24*time.Hour), 100)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	setMode(t, w, "shadow")
	held := escalate(t, w, b, "held")
	setMode(t, w, "live")
	waiting, asked, abandoned := escalate(t, w, b, "waiting"), escalate(t, w, b, "asked"), escalate(t, w, b, "abandoned")
	if won, err := w.store.NoticeRaised(sys, 1, asked, 1, 77); err != nil || !won {
		t.Fatalf("raise: %v %v", won, err)
	}
	if err := w.store.NoticeAbandoned(sys, 1, abandoned, 1); err != nil {
		t.Fatal(err)
	}
	byHand := mustInt(w.AddItem(backendtest.OfficerA, "k", "by-hand", officers.TierJudgement, ""))
	if _, err := w.store.ResolveItem(sys, 1, backendtest.OfficerA, byHand, "escalated", "mine", w.clock()); err != nil {
		t.Fatal(err)
	}
	if n, err := w.store.HeldBack(sys, 1, backendtest.OfficerA); err != nil || n != 0 {
		t.Fatalf("a live officer holds back %d (%v), want 0", n, err)
	}
	if n := expire(); n != 0 {
		t.Fatalf("%d of a live officer's items expired, want none", n)
	}
	setMode(t, w, "shadow")
	if n, err := w.store.HeldBack(sys, 1, backendtest.OfficerA); err != nil || n != 2 {
		t.Fatalf("back on a trial run it holds back %d (%v), want 2 (held, abandoned)", n, err)
	}
	if n := expire(); n != 2 {
		t.Fatalf("%d expired, want 2 (held, abandoned)", n)
	}
	for name, id := range map[string]int64{"held": held, "abandoned": abandoned} {
		if st, _, _ := itemEnd(t, w, id); st != "done" {
			t.Errorf("%s is %s, want done", name, st)
		}
	}
	for name, id := range map[string]int64{"waiting": waiting, "asked": asked, "by hand": byHand} {
		if st, _, sum := itemEnd(t, w, id); st != "escalated" || strings.Contains(sum, "Expired") {
			t.Errorf("%s is %s (%q), want it untouched", name, st, sum)
		}
	}
}

// TestAnExpiredHeldBackRecordFitsItsColumn: a report as long as the column
// allows still expires: the reason stays whole, the report is cut.
func TestAnExpiredHeldBackRecordFitsItsColumn(t *testing.T) {
	w, b, _ := asksWorld(t)
	setMode(t, w, "shadow")
	sys := authz.System(context.Background())
	id := escalate(t, w, b, "long")
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE officer_items SET summary = repeat('é', 24576) WHERE id = $1`, id)
	if n, err := w.store.ExpireHeldBack(sys, w.clock().Add(fourteenDays), 100); err != nil || n != 1 {
		t.Fatalf("%d expired (%v), want 1", n, err)
	}
	if _, _, sum := itemEnd(t, w, id); !strings.HasPrefix(sum, heldBackExpired) || len([]rune(sum)) != 24576 {
		t.Fatalf("its record is %d characters, want 24576 opening with the reason", len([]rune(sum)))
	}
}
