package builtin_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// ---------------------------------------------------------------------------
// AN ITEM'S REPORT (headline and sections, 0234) IS ITS OFFICER'S ACCOUNT OF
// HOW IT ENDED, so every path that moves a finished or waiting item to
// another state without its officer drops it (clearItemReport): an
// escalation the owner answered (re-opened) or dropped, an item its draft
// settled as posted, and a draft's end finishing (quietly) or escalating its
// item. Otherwise the row keeps saying what the officer wrote while its
// outcome chip says something else ("Need a photo" under Nothing to do).
// ---------------------------------------------------------------------------

// reportOf is item id's stored headline and needs-you section ("" for NULL).
func reportOf(t *testing.T, w *pgWorld, id int64) (headline, needsYou string) {
	t.Helper()
	if err := w.store.Pool().QueryRow(ctxOp(), `SELECT coalesce(headline, ''), coalesce(report_needs_you, '') FROM officer_items WHERE id = $1`, id).
		Scan(&headline, &needsYou); err != nil {
		t.Fatal(err)
	}
	return headline, needsYou
}

// statusOf is item id's status and outcome.
func statusOf(t *testing.T, w *pgWorld, id int64) string {
	t.Helper()
	var st, out string
	if err := w.store.Pool().QueryRow(ctxOp(), `SELECT status, coalesce(outcome, '') FROM officer_items WHERE id = $1`, id).Scan(&st, &out); err != nil {
		t.Fatal(err)
	}
	return st + "/" + out
}

const (
	staleHeadline = "Need a photo of the new menu"
	staleNeedsYou = "A photo of the new menu."
)

// escalateWithReport has the officer escalate a new item of subject with a
// headline and a needs-you section, options dropOn among them: the item.
func escalateWithReport(t *testing.T, w *pgWorld, b *builtin.Backend, subject string, dropOn ...string) int64 {
	t.Helper()
	id := w.AddItem(backendtest.OfficerA, "acme.daily-check", subject, officers.TierRoutine, "")
	claimed(t, b, id)
	esc := &officers.EscalationAsk{Question: "Send a photo of the new menu?", Why: "Only you have it.", Options: []string{"Here it is", "Drop it"}, DropOn: dropOn}
	if _, err := b.Complete(context.Background(), id, "i1", officers.Completion{Outcome: "escalated", Summary: "a long account", Escalation: esc,
		Report: &officers.ItemReport{Headline: staleHeadline, NeedsYou: staleNeedsYou}}); err != nil {
		t.Fatal(err)
	}
	n := mustInt(id)
	// CONTROL: the report is stored, so its absence later is the path's doing.
	if h, ny := reportOf(t, w, n); h != staleHeadline || ny != staleNeedsYou {
		t.Fatalf("control: the escalation stored %q / %q", h, ny)
	}
	return n
}

// TestAnEscalationTheOwnerSettlesDropsItsReport: answered in words, the item
// is re-opened with no report; answered with its drop option, it is finished
// no_action with no report.
//
// 🔴 RED before clearItemReport: both kept "Need a photo of the new menu".
func TestAnEscalationTheOwnerSettlesDropsItsReport(t *testing.T) {
	w, b, _ := asksWorld(t)
	sys := authz.System(context.Background())

	reopened := escalateWithReport(t, w, b, "reopen")
	answerEscalation(t, w, reopened, 9101, "Use last year's photo")
	if h, ny := reportOf(t, w, reopened); h != "" || ny != "" {
		t.Errorf("the re-opened item keeps its report %q / %q", h, ny)
	}

	dropped := escalateWithReport(t, w, b, "drop", "Drop it")
	if won, err := w.store.NoticeRaised(sys, 1, dropped, 1, 9102); err != nil || !won {
		t.Fatalf("raise: %v %v", won, err)
	}
	if got, _, err := w.store.SettleEscalation(sys, 1, dropped, 1, 9102, true, "Drop it", "", w.clock()); err != nil || got != builtin.EscalationDropped {
		t.Fatalf("drop: %v %v", got, err)
	}
	if st := statusOf(t, w, dropped); st != "done/no_action" {
		t.Fatalf("the dropped item is %s", st)
	}
	if h, ny := reportOf(t, w, dropped); h != "" || ny != "" {
		t.Errorf("the dropped item keeps its report %q / %q", h, ny)
	}
}

// waitingWithReport is a new item of subject, claimed and waiting on its
// draft, carrying a report (planted: a waiting item's own officer has not
// finished it, so only a stale one could be there — the case guarded).
func waitingWithReport(t *testing.T, w *pgWorld, b *builtin.Backend, subject string) int64 {
	t.Helper()
	id := w.AddItem(backendtest.OfficerA, "acme.daily-check", subject, officers.TierRoutine, "")
	claimed(t, b, id)
	n := mustInt(id)
	if err := w.waitOnDraft(n, "i1"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.Pool().Exec(ctxOp(), `UPDATE officer_items SET headline = $2, report_needs_you = $3 WHERE id = $1`, n, staleHeadline, staleNeedsYou); err != nil {
		t.Fatal(err)
	}
	if h, _ := reportOf(t, w, n); h != staleHeadline {
		t.Fatalf("control: the planted report reads %q", h)
	}
	return n
}

// TestADraftsEndDropsItsItemsReport: an item its draft posted (done/done), an
// item whose draft ended quietly (done/no_action) and one whose draft's end
// escalated it each carry no report.
//
// 🔴 RED before clearItemReport: each kept the report.
func TestADraftsEndDropsItsItemsReport(t *testing.T) {
	w, b, _ := asksWorld(t)
	ctx := ctxOp()

	posted := waitingWithReport(t, w, b, "posted")
	if settled, _, err := w.store.DraftPosted(ctx, 1, backendtest.OfficerA, posted, 501, w.clock(), "Posted it.", w.clock()); err != nil || !settled {
		t.Fatalf("posted: %v %v", settled, err)
	}
	quiet := waitingWithReport(t, w, b, "quiet")
	if res, err := w.store.DraftEnded(ctx, 1, builtin.DraftEnd{Officer: backendtest.OfficerA, Draft: 502, Item: quiet, Max: 3, Quiet: true,
		Ended: "draft 502 was vetoed."}, w.clock()); err != nil || res.Item != officers.StatusDone {
		t.Fatalf("quiet end: %+v %v", res, err)
	}
	escalated := waitingWithReport(t, w, b, "escalated")
	if res, err := w.store.DraftEnded(ctx, 1, builtin.DraftEnd{Officer: backendtest.OfficerA, Draft: 503, Item: escalated, Max: 3,
		Ended: "draft 503 expired, not posted."}, w.clock()); err != nil || res.Item != officers.StatusEscalated {
		t.Fatalf("escalating end: %+v %v", res, err)
	}
	for name, c := range map[string]struct {
		id   int64
		want string
	}{"posted": {posted, "done/done"}, "quiet": {quiet, "done/no_action"}, "escalated": {escalated, "escalated/escalated"}} {
		if st := statusOf(t, w, c.id); st != c.want {
			t.Errorf("%s: the item is %s, want %s", name, st, c.want)
		}
		if h, ny := reportOf(t, w, c.id); h != "" || ny != "" {
			t.Errorf("%s (item %s): it keeps its report %q / %q", name, strconv.FormatInt(c.id, 10), h, ny)
		}
	}
}
