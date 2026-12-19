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

// lapseEpoch sets the server's lapse epoch (migration 0253: the moment the
// lapse was deployed) to at for this test, and puts it back after. The world
// runs on a year-2000 clock, so every lapse test sets it below that.
func lapseEpoch(t *testing.T, w *pgWorld, at time.Time) {
	t.Helper()
	var was time.Time
	if err := w.store.Pool().QueryRow(authz.System(context.Background()), `SELECT started_at FROM officer_lapse_epoch`).Scan(&was); err != nil {
		t.Fatalf("read the lapse epoch: %v", err)
	}
	dsn := dbtest.DSN(t)
	dbtest.OwnerExec(t, dsn, `UPDATE officer_lapse_epoch SET started_at = $1`, at)
	t.Cleanup(func() { dbtest.OwnerExec(t, dsn, `UPDATE officer_lapse_epoch SET started_at = $1`, was) })
}

// longAgo is an epoch before every world clock: no floor.
var longAgo = time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)

// raisedAndExpired raises item's escalation to its owner as attention and
// expires it unanswered (recorded), as the attention sweep does.
func raisedAndExpired(t *testing.T, w *pgWorld, item, attention int64) {
	t.Helper()
	sys := authz.System(context.Background())
	if won, err := w.store.NoticeRaised(sys, 1, item, 1, attention); err != nil || !won {
		t.Fatalf("raise item %d's escalation ask: %v %v", item, won, err)
	}
	if got, _, err := w.store.SettleEscalation(sys, 1, item, 1, attention, false, "", "", w.clock()); err != nil || got != builtin.EscalationRecorded {
		t.Fatalf("expire item %d's escalation ask: %v %v", item, got, err)
	}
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
	lapseEpoch(t, w, longAgo)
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
	raisedAndExpired(t, w, mustInt(other), 7003)
	if got, _, err := w.store.Lapse(sys, 1, mustInt(other), 7003, "", t0.Add(2*fourteenDays)); err != nil || got != builtin.LapseClosed {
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
	lapseEpoch(t, w, longAgo)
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

// TestOnlyAnItemThatAskedItsOwnerLapses: an item the OWNER escalated by hand
// (ResolveItem) asked nobody, so it is never due — nor is one escalated by
// hand after an earlier escalation of it had asked (its old notices are not
// this escalation's). An item whose raised ask is still unsettled (an
// answer may be on its way: the attention sweep carries it back first) is
// not due either, until it settles. CONTROL: an item that raised its ask to
// its owner and expired IS due at 14 days.
// RED at 84197d5a3: every escalated item was due, by its updated_at alone.
func TestOnlyAnItemThatAskedItsOwnerLapses(t *testing.T) {
	w, b, _ := asksWorld(t)
	lapseEpoch(t, w, longAgo)
	ctx := context.Background()
	sys := authz.System(ctx)
	t0 := w.clock()
	asked := escalatedItem(t, w, b, "asked-1", 7201)

	byHand := w.AddItem(backendtest.OfficerA, "k", "by-hand-1", officers.TierJudgement, "")
	if _, err := w.store.ResolveItem(ctxOp(), 1, backendtest.OfficerA, mustInt(byHand), "escalated", "for me", t0); err != nil {
		t.Fatalf("escalate by hand: %v", err)
	}

	// escalated (and asked), back with its officer, then escalated by hand
	again := escalatedItem(t, w, b, "by-hand-2", 7202)
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE officer_items SET status = 'open', outcome = NULL WHERE id = $1`, mustInt(again))
	if _, err := w.store.ResolveItem(ctxOp(), 1, backendtest.OfficerA, mustInt(again), "escalated", "for me again", t0); err != nil {
		t.Fatalf("escalate by hand again: %v", err)
	}

	// raised, and its ask not settled yet
	pending := w.AddItem(backendtest.OfficerA, "k", "pending-1", officers.TierJudgement, "")
	claimed(t, b, pending)
	if _, err := b.Complete(ctx, pending, "i1", officers.Completion{Outcome: "escalated", Summary: "which tone?"}); err != nil {
		t.Fatal(err)
	}
	if won, err := w.store.NoticeRaised(sys, 1, mustInt(pending), 1, 7203); err != nil || !won {
		t.Fatalf("raise: %v %v", won, err)
	}

	due := dueIDs(t, w, t0.Add(fourteenDays))
	if ask, ok := due[mustInt(asked)]; !ok || ask != 7201 {
		t.Fatalf("control: the item that asked its owner is not due at 14 days with its ask (%v)", due)
	}
	for name, id := range map[string]officers.ItemID{"escalated by hand": byHand, "escalated by hand after an earlier ask": again, "its ask unsettled": pending} {
		if _, ok := due[mustInt(id)]; ok {
			t.Errorf("%s: due to lapse at 14 days (%v), want not", name, due)
		}
		if got, _, err := w.store.Lapse(sys, 1, mustInt(id), 0, "", t0.Add(fourteenDays)); err != nil || got != builtin.LapseStale {
			t.Errorf("%s: Lapse did %q (%v), want nothing", name, got, err)
		}
	}
	// settled, the pending one is due
	if got, _, err := w.store.SettleEscalation(sys, 1, mustInt(pending), 1, 7203, false, "", "", t0); err != nil || got != builtin.EscalationRecorded {
		t.Fatalf("settle: %v %v", got, err)
	}
	if _, ok := dueIDs(t, w, t0.Add(fourteenDays))[mustInt(pending)]; !ok {
		t.Error("once its ask settled unanswered the item is not due")
	}
}

// TestAnItemEscalatedBeforeTheReleaseGetsItsFourteenDaysFromIt: the 14 days
// are counted from no earlier than the lapse's deploy (officer_lapse_epoch):
// an item escalated ten days before it is NOT due 14 days after its
// escalation, nor a second before 14 days after the deploy, and IS due at
// 14 days after the deploy. CONTROL: with the epoch before the escalation it
// is due at 14 days from the escalation.
// RED at 84197d5a3: the epoch was not read (due 14 days after escalation).
func TestAnItemEscalatedBeforeTheReleaseGetsItsFourteenDaysFromIt(t *testing.T) {
	w, b, _ := asksWorld(t)
	t0 := w.clock()
	deploy := t0.Add(10 * 24 * time.Hour)
	lapseEpoch(t, w, deploy)
	id := mustInt(escalatedItem(t, w, b, "backlog-1", 7301))
	for _, at := range []time.Time{t0.Add(fourteenDays), deploy.Add(fourteenDays - time.Second)} {
		if _, due := dueIDs(t, w, at)[id]; due {
			t.Errorf("due at %v, before 14 days from the deploy (%v)", at, deploy)
		}
	}
	if _, due := dueIDs(t, w, deploy.Add(fourteenDays))[id]; !due {
		t.Error("not due 14 days after the deploy")
	}
	lapseEpoch(t, w, longAgo)
	if _, due := dueIDs(t, w, t0.Add(fourteenDays))[id]; !due {
		t.Error("control: with no floor, not due 14 days after its escalation")
	}
}

// TestAFirstLapseThatCannotGoBackSaysSo: an item whose FIRST lapse cannot
// re-open it (another live item now holds its subject) is closed with a
// summary that says so — never that it "had already been asked again".
// RED at 84197d5a3: it was closed with the asked-again-once summary.
func TestAFirstLapseThatCannotGoBackSaysSo(t *testing.T) {
	w, b, _ := asksWorld(t)
	lapseEpoch(t, w, longAgo)
	sys := authz.System(context.Background())
	t0 := w.clock()
	id := mustInt(escalatedItem(t, w, b, "held-subject-1", 7401))
	w.AddItem(backendtest.OfficerA, "k", "held-subject-1", officers.TierJudgement, "") // the subject's live item now
	if got, _, err := w.store.Lapse(sys, 1, id, 7401, "", t0.Add(fourteenDays)); err != nil || got != builtin.LapseClosed {
		t.Fatalf("a first lapse that cannot re-open: %q (%v), want closed", got, err)
	}
	st, outcome, summary := w.itemState(id)
	const want = "Closed unanswered: nobody answered this question in 14 days, and it could not go back to its officer to be asked again."
	if st != "done" || outcome != "no_action" || summary != want {
		t.Fatalf("closed: %s/%s %q, want done/no_action %q", st, outcome, summary, want)
	}
}
