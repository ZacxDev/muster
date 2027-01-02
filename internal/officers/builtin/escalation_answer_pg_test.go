package builtin_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// ---------------------------------------------------------------------------
// AN ESCALATION'S ANSWER REACHES THE OFFICER UNDER THE QUESTION IT ANSWERS.
//
// The case behind it: SettleEscalation appended the owner's answer to the
// item's asks[] under the fixed question "escalation", so the officer read
// "escalation / Leave it" — the answer without what was asked. Every
// escalation's own question is pinned here: an officer's, an item escalated
// before 0206 (the fallback), and muster's own (an expired ask, an
// unconfirmed draft).
// ---------------------------------------------------------------------------

// lastAsk is item id's last asks[] entry.
func lastAsk(t *testing.T, w *pgWorld, id int64) map[string]any {
	t.Helper()
	_, asks, _ := w.item(officers.ItemID(strconv.FormatInt(id, 10)))
	if len(asks) == 0 {
		t.Fatalf("item %d carries no asks", id)
	}
	return asks[len(asks)-1]
}

// answerEscalation raises item id's owner notice as Attention ask att and
// answers it with answer.
func answerEscalation(t *testing.T, w *pgWorld, id, att int64, answer string) {
	t.Helper()
	sys := authz.System(context.Background())
	if won, err := w.store.NoticeRaised(sys, 1, id, 1, att); err != nil || !won {
		t.Fatalf("raise item %d's notice: %v %v", id, won, err)
	}
	if _, _, err := w.store.SettleEscalation(sys, 1, id, 1, att, true, answer, "", w.clock()); err != nil {
		t.Fatalf("settle item %d: %v", id, err)
	}
	if st, _, _ := w.item(officers.ItemID(strconv.FormatInt(id, 10))); st != officers.StatusOpen {
		t.Fatalf("item %d after its escalation was answered %q: %s, want re-opened", id, answer, st)
	}
}

func TestAnAnsweredEscalationReachesTheOfficerUnderItsQuestion(t *testing.T) {
	w, b, _ := asksWorld(t)
	ctx := context.Background()
	escalate := func(subject string, esc *officers.EscalationAsk) int64 {
		t.Helper()
		id := w.AddItem(backendtest.OfficerA, "plugin.reply", subject, officers.TierRoutine, "")
		claimed(t, b, id)
		if _, err := b.Complete(ctx, id, "i1", officers.Completion{Outcome: "escalated", Summary: "a long account", Escalation: esc}); err != nil {
			t.Fatal(err)
		}
		return mustInt(id)
	}

	// The officer's own question, with its options.
	own := escalate("own", &officers.EscalationAsk{Question: "Post the launch thread again?", Why: "It may not have gone out.",
		Options: []string{"Post it again", "Leave it"}})
	answerEscalation(t, w, own, 8001, "Leave it")
	got := lastAsk(t, w, own)
	if got["question"] != "Post the launch thread again?" || got["answer"] != "Leave it" || got["status"] != "answered" {
		t.Fatalf("the officer reads %v; want Q: Post the launch thread again? / A: Leave it", got)
	}
	if opts, _ := json.Marshal(got["options"]); string(opts) != `["Post it again","Leave it"]` {
		t.Fatalf("the answered escalation's options: %s, want the officer's", opts)
	}

	// An item escalated before 0206 (no stored question): the fallback, the
	// question its ask asked.
	old := escalate("old", nil)
	answerEscalation(t, w, old, 8002, "Do it next week")
	if got := lastAsk(t, w, old); got["question"] != "Your officer handed this item to you. What should it do next?" || got["answer"] != "Do it next week" {
		t.Fatalf("an item escalated without a question: the officer reads %v; want the fallback question beside the answer", got)
	}

	// muster's own: an expired ask re-asks its question — multi-select kept —
	// and the answer comes back under it.
	asked := w.AddItem(backendtest.OfficerA, "plugin.reply", "expired", officers.TierRoutine, "")
	claimed(t, b, asked)
	raw, err := b.CreateAsk(ctx, asked, "i1", officers.Ask{Question: "Which banners?", Options: []string{"Blue", "Red", "Green"}, Multi: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := w.store.ResolveAsk(authz.System(ctx), 1, mustInt(asked), askID(t, raw), builtin.AskExpired, "", w.clock()); err != nil || got != builtin.Escalated {
		t.Fatalf("the expiry: %v %v, want escalated", got, err)
	}
	var esc []byte
	if err := w.store.Pool().QueryRow(ctxOp(), `SELECT escalation FROM officer_items WHERE id = $1`, string(asked)).Scan(&esc); err != nil {
		t.Fatal(err)
	}
	var e struct {
		Question string   `json:"question"`
		Options  []string `json:"options"`
		Multi    bool     `json:"multi"`
	}
	if err := json.Unmarshal(esc, &e); err != nil || e.Question != "Which banners?" || len(e.Options) != 3 || !e.Multi {
		t.Fatalf("the expired multi-select ask's escalation: %s (%v); want its question, its three options, multi kept", esc, err)
	}
	answerEscalation(t, w, mustInt(asked), 8003, "Blue; Red")
	if got := lastAsk(t, w, mustInt(asked)); got["question"] != "Which banners?" || got["answer"] != "Blue; Red" || got["multi"] != true {
		t.Fatalf("the expired ask's escalation answered: the officer reads %v; want its question, the picks, multi", got)
	}

	// muster's own: an unconfirmed draft asks whether the post went out,
	// with the draft as its reference.
	unconfirmed := w.AddItem(backendtest.OfficerA, "plugin.reply", "unconfirmed", "", "")
	if _, err := b.Claim(ctxOp(), unconfirmed, "inst-1", 600, ""); err != nil {
		t.Fatal(err)
	}
	if err := w.waitOnDraft(mustInt(unconfirmed), "inst-1"); err != nil {
		t.Fatal(err)
	}
	if res, err := w.store.DraftEnded(ctxOp(), 1, builtin.DraftEnd{Officer: backendtest.OfficerA, Draft: 77, Item: mustInt(unconfirmed), Max: 3,
		Ended: "draft 77 expired, not posted."}, w.clock()); err != nil || res.Item != officers.StatusEscalated {
		t.Fatalf("the unconfirmed end: %+v %v, want escalated", res, err)
	}
	if err := w.store.Pool().QueryRow(ctxOp(), `SELECT escalation FROM officer_items WHERE id = $1`, string(unconfirmed)).Scan(&esc); err != nil {
		t.Fatal(err)
	}
	var d officers.EscalationAsk
	if err := json.Unmarshal(esc, &d); err != nil {
		t.Fatal(err)
	}
	if d.Question != "Did this post go out? Check the venue and tell your officer." ||
		d.Why != "Its plugin picked the post up but never said whether it went out, so muster cannot tell if it is live." ||
		len(d.Options) != 2 || d.Options[0] != "It went out" || d.Options[1] != "It did not go out" ||
		len(d.Refs) != 1 || d.Refs[0].Kind != "draft" || d.Refs[0].ID != 77 {
		t.Fatalf("the unconfirmed draft's escalation: %s; want Did this post go out?, a fixed why, two options and the draft as its ref", esc)
	}
	answerEscalation(t, w, mustInt(unconfirmed), 8004, "It went out")
	if got := lastAsk(t, w, mustInt(unconfirmed)); got["question"] != "Did this post go out? Check the venue and tell your officer." || got["answer"] != "It went out" {
		t.Fatalf("the unconfirmed draft's escalation answered: the officer reads %v", got)
	}
}
