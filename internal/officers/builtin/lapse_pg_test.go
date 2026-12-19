package builtin_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// AN ASK NOBODY ANSWERS EXPIRES AT 14 DAYS, AND MAY BE ASKED AGAIN ONCE
// (lapse.go), through the real store, on the world's injected clock.

// fourteenDays is the operator's bound, pinned literally (not read from
// builtin.AskLapseAfter).
const fourteenDays = 14 * 24 * time.Hour

// escalatedItem is an item of subject the officer escalated at the world's
// clock, its owner's escalation ask raised as attention (and expired, as a
// day-long escalation ask does).
func escalatedItem(t *testing.T, w *pgWorld, b *builtin.Backend, subject string, attention int64) officers.ItemID {
	t.Helper()
	ctx := context.Background()
	id := w.AddItem(backendtest.OfficerA, "k", subject, officers.TierJudgement, "")
	claimed(t, b, id)
	if _, err := b.Complete(ctx, id, "i1", officers.Completion{Outcome: "escalated", Summary: "which tone?"}); err != nil {
		t.Fatalf("escalate %s: %v", subject, err)
	}
	sys := authz.System(ctx)
	if won, err := w.store.NoticeRaised(sys, 1, mustInt(id), 1, attention); err != nil || !won {
		t.Fatalf("raise %s's escalation ask: %v %v", subject, won, err)
	}
	if got, _, err := w.store.SettleEscalation(sys, 1, mustInt(id), 1, attention, false, "", "", w.clock()); err != nil || got != builtin.EscalationRecorded {
		t.Fatalf("expire %s's escalation ask: %v %v", subject, got, err)
	}
	return id
}

// refusalCode is the code of a refusal's JSON body ("" for none).
func refusalCode(err error) string {
	var dec *officers.HQError
	if !errors.As(err, &dec) {
		return ""
	}
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(dec.Body, &body)
	return body.Code
}

// dueIDs is the items LapseDue names at now.
func dueIDs(t *testing.T, w *pgWorld, now time.Time) map[int64]int64 {
	t.Helper()
	due, err := w.store.LapseDue(authz.System(context.Background()), now, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]int64{}
	for _, d := range due {
		out[d.Item] = d.OwnerAsk
	}
	return out
}

// TestAnUnansweredItemLapsesAtFourteenDaysAndMayBeAskedAgainOnce: an item
// escalated and unanswered is NOT due a second before 14 days and IS due at
// 14 (with its owner's escalation ask). Lapsed, it goes back to its officer —
// open, judgement tier — with its question on its asks[] marked expired and
// lapsed and the note telling it what it may do. Its ONE re-ask is allowed;
// withdrawn unanswered, a SECOND ask is refused asked_again, and so is an
// escalation. A lapsed item escalated again and unanswered for 14 more days
// is closed for good (done, no_action), never re-opened.
// RED at main: LapseDue and Lapse do not exist (the item stayed escalated).
func TestAnUnansweredItemLapsesAtFourteenDaysAndMayBeAskedAgainOnce(t *testing.T) {
	w, b, _ := asksWorld(t)
	ctx := context.Background()
	sys := authz.System(ctx)
	t0 := w.clock()
	id := escalatedItem(t, w, b, "lapse-1", 7001)
	item := mustInt(id)
	if _, due := dueIDs(t, w, t0.Add(fourteenDays-time.Second))[item]; due {
		t.Fatal("the item is due to lapse a second before 14 days")
	}
	if ask, due := dueIDs(t, w, t0.Add(fourteenDays))[item]; !due || ask != 7001 {
		t.Fatalf("at 14 days: due %v with owner ask %d, want due with 7001", due, ask)
	}
	got, withdraw, err := w.store.Lapse(sys, 1, item, 7001, "", t0.Add(fourteenDays))
	if err != nil || got != builtin.LapseReopened || len(withdraw) != 0 {
		t.Fatalf("the first lapse: %q withdraw %+v (%v), want reopened, nothing to withdraw", got, withdraw, err)
	}
	status, asks, _ := w.item(id)
	if status != officers.StatusOpen || len(asks) != 1 {
		t.Fatalf("after the first lapse: %s with asks %v, want open with the lapsed question", status, asks)
	}
	a := asks[0]
	if a["ask_id"] != float64(7001) || a["status"] != "expired" || a["lapsed"] != true || a["note"] != builtin.LapseNote || a["question"] != officers.FallbackEscalationQuestion {
		t.Fatalf("the lapsed question on the item: %v", a)
	}
	if again, _, err := w.store.Lapse(sys, 1, item, 7001, "", t0.Add(fourteenDays)); err != nil || again != builtin.LapseStale {
		t.Fatalf("a second lapse of the same item: %q (%v), want nothing", again, err)
	}

	// the ONE re-ask, then withdrawn unanswered
	claimed(t, b, id)
	reask := askID(t, must(b.CreateAsk(ctx, id, "i1", officers.Ask{Question: "Still: which tone?"})))
	if got, err := w.store.ResolveAsk(ctxOp(), 1, item, reask, builtin.AskWithdrawn, "", w.clock()); err != nil || got != builtin.Reopened {
		t.Fatalf("the re-ask withdrawn: %v %v, want the item re-opened", got, err)
	}
	claimed(t, b, id)
	if _, err := b.CreateAsk(ctx, id, "i1", officers.Ask{Question: "Third time: which tone?"}); !isStatus(err, 409) || refusalCode(err) != builtin.AskedAgainCode {
		t.Fatalf("a second re-ask: %v, want 409 %s", err, builtin.AskedAgainCode)
	}
	if _, err := b.Complete(ctx, id, "i1", officers.Completion{Outcome: "escalated", Summary: "which tone, again?"}); !isStatus(err, 409) || refusalCode(err) != builtin.AskedAgainCode {
		t.Fatalf("an escalation after the re-ask: %v, want 409 %s", err, builtin.AskedAgainCode)
	}

	// a lapsed item escalated again (its one re-file) and unanswered: closed
	other := escalatedItem(t, w, b, "lapse-2", 7002)
	if got, _, err := w.store.Lapse(sys, 1, mustInt(other), 7002, "", t0.Add(fourteenDays)); err != nil || got != builtin.LapseReopened {
		t.Fatalf("lapse-2's first lapse: %q (%v)", got, err)
	}
	claimed(t, b, other)
	if _, err := b.Complete(ctx, other, "i1", officers.Completion{Outcome: "escalated", Summary: "asking again"}); err != nil {
		t.Fatalf("the one re-file as an escalation: %v", err)
	}
	if got, _, err := w.store.Lapse(sys, 1, mustInt(other), 0, "", t0.Add(2*fourteenDays)); err != nil || got != builtin.LapseClosed {
		t.Fatalf("the second lapse: %q (%v), want closed", got, err)
	}
	var st, outcome, summary string
	if err := w.store.Pool().QueryRow(ctxOp(), `SELECT status, outcome, summary FROM officer_items WHERE id = $1`, mustInt(other)).Scan(&st, &outcome, &summary); err != nil {
		t.Fatal(err)
	}
	if st != "done" || outcome != "no_action" || summary != builtin.LapseClosedSummary {
		t.Fatalf("closed for good: %s/%s %q, want done/no_action with the closed summary", st, outcome, summary)
	}
}

// TestAContractDefaultResolvesTheItemInsteadOfALapse: an item still escalated
// at 14 days whose own escalation ask applies its no-answer default is
// settled BY that default — re-opened with it as its answer, marked defaulted
// — never lapsed; with the officer's override switched off it lapses.
// RED at main: Lapse does not exist.
func TestAContractDefaultResolvesTheItemInsteadOfALapse(t *testing.T) {
	w, b, _ := asksWorld(t)
	sys := authz.System(context.Background())
	t0 := w.clock()
	id := escalatedItem(t, w, b, "default-1", 7101)
	if got, _, err := w.store.Lapse(sys, 1, mustInt(id), 7101, "Keep it held", t0.Add(fourteenDays)); err != nil || got != builtin.LapseDefaulted {
		t.Fatalf("a default that applies: %q (%v), want defaulted", got, err)
	}
	status, asks, _ := w.item(id)
	if status != officers.StatusOpen || len(asks) != 1 || asks[0]["answer"] != "Keep it held" || asks[0]["defaulted"] != true || asks[0]["lapsed"] != nil {
		t.Fatalf("settled by its default: %s asks %v, want open with the default as a defaulted answer, not lapsed", status, asks)
	}

	off := escalatedItem(t, w, b, "default-2", 7102)
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE officer_defs SET apply_no_answer_default = false WHERE owner_id = 1`)
	if got, _, err := w.store.Lapse(sys, 1, mustInt(off), 7102, "Keep it held", t0.Add(fourteenDays)); err != nil || got != builtin.LapseReopened {
		t.Fatalf("a default switched off: %q (%v), want an ordinary lapse", got, err)
	}
}
