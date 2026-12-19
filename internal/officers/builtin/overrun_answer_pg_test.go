package builtin_test

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestTheWallTimeCapsAnswersDoWhatTheySay: the cap's escalation
// (officers.OverrunEscalation, as the wake loop completes it) offers "Try
// again" and "Drop it", and each answer has its one effect, decided by the
// label — "Try again" re-opens the item for the officer under the cap's
// question, "Drop it" closes it with nothing done and withdraws the other
// recipient's ask, and an answer in the owner's own words (even one that
// mentions dropping) is sent back to the officer like any other.
func TestTheWallTimeCapsAnswersDoWhatTheySay(t *testing.T) {
	w, b, _ := asksWorld(t)
	addUser2(t)
	if err := w.store.PutDef(ctxOp(), 1, builtin.Def{Officer: backendtest.OfficerA, Enabled: true, EscalateTo: []int64{2}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sys := authz.System(ctx)
	capped := func(subject string, att int64) (int64, *officers.EscalationAsk) {
		t.Helper()
		id := w.AddItem(backendtest.OfficerA, "plugin.reply", subject, officers.TierRoutine, "")
		claimed(t, b, id)
		esc := officers.OverrunEscalation(b.Officer(), officers.Item{ID: id, Kind: "plugin.reply"})
		if _, err := b.Complete(ctx, id, "i1", officers.Completion{Outcome: "escalated", Summary: "stopped at the cap", Escalation: esc}); err != nil {
			t.Fatal(err)
		}
		for r, a := range map[int64]int64{1: att, 2: att + 1} {
			if won, err := w.store.NoticeRaised(sys, 1, mustInt(id), r, a); err != nil || !won {
				t.Fatalf("raise for user %d: %v %v", r, won, err)
			}
		}
		return mustInt(id), esc
	}
	state := func(id int64) (status, outcome, summary string, asks int) {
		t.Helper()
		var o *string
		if err := w.store.Pool().QueryRow(ctxOp(), `SELECT status, outcome, summary, jsonb_array_length(asks) FROM officer_items WHERE id = $1`, id).
			Scan(&status, &o, &summary, &asks); err != nil {
			t.Fatal(err)
		}
		if o != nil {
			outcome = *o
		}
		return
	}
	if q := officers.OverrunEscalation(b.Officer(), officers.Item{Kind: "plugin.reply"}); len(q.Options) != 2 || q.Options[0] != "Try again" || q.Options[1] != "Drop it" {
		t.Fatalf("the cap's options: %q, want Try again and Drop it", q.Options)
	}

	retry, esc := capped("retry", 9001)
	got, withdraw, err := w.store.SettleEscalation(sys, 1, retry, 1, 9001, true, "Try again", "", w.clock())
	if err != nil || got != builtin.EscalationReopened || len(withdraw) != 1 || withdraw[0].Recipient != 2 {
		t.Fatalf("Try again: %q withdraw %+v (%v); want re-opened, user 2's ask withdrawn", got, withdraw, err)
	}
	if st, _, _, _ := state(retry); st != officers.StatusOpen {
		t.Fatalf("Try again left the item %s, want open (back to the officer)", st)
	}
	if a := lastAsk(t, w, retry); a["question"] != esc.Question || a["answer"] != "Try again" {
		t.Fatalf("Try again: the officer reads %v; want the cap's question beside the answer", a)
	}

	drop, _ := capped("drop", 9011)
	got, withdraw, err = w.store.SettleEscalation(sys, 1, drop, 1, 9011, true, "Drop it", "", w.clock())
	if err != nil || got != builtin.EscalationDropped || len(withdraw) != 1 || withdraw[0].Recipient != 2 || withdraw[0].AttentionID != 9012 {
		t.Fatalf("Drop it: %q withdraw %+v (%v); want dropped, user 2's ask withdrawn", got, withdraw, err)
	}
	st, outcome, summary, asks := state(drop)
	if st != officers.StatusDone || outcome != "no_action" || asks != 0 ||
		summary != `Closed with nothing done: "Drop it" was the answer to "Triage officer (Conformance a) ran out of time on a reply to one of your posts. What should happen?".` {
		t.Fatalf("Drop it: %s/%s asks %d summary %q; want done, no_action, nothing sent back", st, outcome, asks, summary)
	}
	if open, _ := w.store.OpenEscalations(sys, 0, 10); len(open) != 0 {
		t.Fatalf("escalation asks still open after Drop it: %+v", open)
	}
	if again, _, err := w.store.SettleEscalation(sys, 1, drop, 2, 9012, true, "Try again", "", w.clock()); err != nil || again != builtin.EscalationRecorded {
		t.Fatalf("a later answer to a dropped item: %q %v, want nothing", again, err)
	}

	words, _ := capped("words", 9021)
	if got, _, err := w.store.SettleEscalation(sys, 1, words, 1, 9021, true, "Drop it, then retry tomorrow", "", w.clock()); err != nil || got != builtin.EscalationReopened {
		t.Fatalf("an answer in the owner's own words: %q %v; want it sent back to the officer, never read as Drop it", got, err)
	}
}
