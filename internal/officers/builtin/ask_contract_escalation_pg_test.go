package builtin_test

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestAnExpiredEscalationAppliesItsSnapshotDefault: an escalation ask that
// EXPIRED with a default its snapshot applied (expiredDefault) sends the item
// back answered by that option, marked defaulted; the override off since
// leaves it escalated; no default leaves it escalated, as before.
func TestAnExpiredEscalationAppliesItsSnapshotDefault(t *testing.T) {
	sys := authz.System(context.Background())
	off := builtin.NoAnswerDefaultOff
	for _, c := range []struct {
		name, deflt string
		override    *string
		reopened    bool
	}{
		{"applied", "Keep Thursday", nil, true},
		{"override off since", "Keep Thursday", &off, false},
		{"no default", "", nil, false},
	} {
		w, b, _ := asksWorld(t)
		if err := w.store.PutDef(ctxOp(), 1, builtin.Def{Officer: backendtest.OfficerA, Enabled: true, Mode: "live"}); err != nil {
			t.Fatal(err)
		}
		id := w.AddItem(backendtest.OfficerA, "plugin.reply", "esc-default", officers.TierJudgement, "")
		claimed(t, b, id)
		ac := contractAsk(officers.AskKindDecision)
		if _, err := b.Complete(context.Background(), id, "i1", officers.Completion{Outcome: "escalated", Summary: "s",
			Escalation: &officers.EscalationAsk{Question: ac.Decision, Why: ac.WhyNow, Options: ac.Labels(), Contract: ac}}); err != nil {
			t.Fatal(err)
		}
		if c.override != nil {
			if _, err := w.store.SetAskContractPolicy(ctxOp(), 1, backendtest.OfficerA, nil, c.override); err != nil {
				t.Fatal(err)
			}
		}
		if won, err := w.store.NoticeRaised(sys, 1, mustInt(id), 1, 8800); err != nil || !won {
			t.Fatalf("%s: raise: %v %v", c.name, won, err)
		}
		got, _, err := w.store.SettleEscalation(sys, 1, mustInt(id), 1, 8800, false, "", c.deflt, w.clock())
		if err != nil {
			t.Fatal(err)
		}
		status, asks, _ := w.item(id)
		if c.reopened {
			last := asks[len(asks)-1]
			if got != builtin.EscalationReopened || status != officers.StatusOpen || last["answer"] != "Keep Thursday" || last["defaulted"] != true {
				t.Fatalf("%s: %s %s %v", c.name, got, status, last)
			}
		} else if got != builtin.EscalationRecorded || status != officers.StatusEscalated {
			t.Fatalf("%s: %s %s; want it left escalated", c.name, got, status)
		}
	}
}
