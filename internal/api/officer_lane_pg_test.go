package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
)

// THE OFFICER LANE (officer_lane.go) and the release of a hand-off the chief
// routed to its owner (officer_card.go releaseRoutedHandoff), over real
// Postgres, through the paths the owner and the officer use: officer_task_
// handoff, the owner's tap on its card, and the chief's agent_dispatch and
// task_route_attention. Expectations are literals (the contract).

// seedStarts writes n reservations of the fixture owner's straight into the
// ledger, each its own start with no task, `ago` old: in the officer lane
// when officer, else the chief's. live false also records a (non-existent,
// so never live) agent for each, so it counts for the day only. Written
// directly, not through ReserveChiefDispatch, so a seed may fill a lane past
// what the caps the test is about would let through.
func (w *handoffWorld) seedStarts(t *testing.T, n int, officer, live bool, ago time.Duration) {
	t.Helper()
	detail := `{"target": "pod/claude-code"}`
	if officer {
		detail = `{"target": "pod/claude-code", "lane": "officer"}`
	}
	sys := authz.System(context.Background())
	for i := 0; i < n; i++ {
		obj, err := plugins.NewDispatchObject()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.pool.Exec(sys, `INSERT INTO audit_log (user_id, action, object, detail, at) VALUES ($1, $2, $3, $4::jsonb, now() - make_interval(secs => $5))`,
			w.owner, plugins.ActionChiefDispatch, obj, detail, ago.Seconds()); err != nil {
			t.Fatal(err)
		}
		if !live {
			if _, err := w.pool.Exec(sys, `INSERT INTO audit_log (user_id, action, object, detail, at) VALUES ($1, $2, $3, '{"agent_id": 0}', now() - make_interval(secs => $4))`,
				w.owner, plugins.ActionChiefDispatchAgent, obj, ago.Seconds()); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// defineOfficer stores the fixture officer in the built-in store, switched
// on or off (its kill switch); its items can then be queued.
func (w *handoffWorld) defineOfficer(t *testing.T, on bool) {
	t.Helper()
	ost := builtin.NewStore(w.pool)
	if err := ost.PutType(w.asOwner, w.owner, builtin.Type{Key: "marketing", Name: "Marketing"}); err != nil {
		t.Fatal(err)
	}
	if err := ost.PutDef(w.asOwner, w.owner, builtin.Def{Officer: w.officer.ID, Enabled: on}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = w.pool.Exec(sys, `DELETE FROM officer_items WHERE owner_id = $1`, w.owner)
		_, _ = w.pool.Exec(sys, `DELETE FROM officer_defs WHERE owner_id = $1`, w.owner)
		_, _ = w.pool.Exec(sys, `DELETE FROM officer_types WHERE owner_id = $1`, w.owner)
	})
}

// approveHandoff hands task id off to pod/claude-code, then taps Approve and
// start on its card, and waits for the completion.
func (w *handoffWorld) approveHandoff(t *testing.T, id int64) attention.Ask {
	t.Helper()
	if out := w.handoff(id, map[string]any{"target": "pod/claude-code"}); isToolErr(out) {
		t.Fatalf("the hand-off: %s", out)
	}
	card := w.newestCard(t)
	w.tap(t, card.ID, approveLabel, authz.ViaSession)
	w.srv.WaitForAttentionDeliveries()
	return card
}

// TestAnOfficerStartIsNotBlockedByTheChiefsSpentCaps: with the chief's live
// AND daily caps spent (the owner's own starts), the owner's approval of an
// officer's hand-off card starts the agent — in the officer lane, recorded so
// in its reservation — and the chief's budget is not moved by it.
func TestAnOfficerStartIsNotBlockedByTheChiefsSpentCaps(t *testing.T) {
	w := newHandoffWorld(t)
	w.seedStarts(t, plugins.MaxChiefDispatchesPerDay, false, true, time.Minute)
	b, err := w.plugins.ChiefDispatchBudget(w.asOwner)
	if err != nil || !b.LiveFull() || !b.DailyFull() {
		t.Fatalf("control: the seeded chief's budget %+v (%v); want both caps full", b, err)
	}
	n := w.officerNote(t, "officer-lane-fixture chief spent")
	w.approveHandoff(t, n.ID)
	if got := w.startedOn(t, n.ID); got != 1 {
		t.Fatalf("agents on the officer's task with the chief's caps spent: %d; want 1", got)
	}
	if d := w.reservationOf(t, n.ID); d["lane"] != "officer" {
		t.Fatalf("the start's reservation %v; want it in the officer lane", d)
	}
	after, err := w.plugins.ChiefDispatchBudget(w.asOwner)
	if err != nil || after.Today != b.Today || after.Live != b.Live {
		t.Fatalf("the chief's budget moved: %+v -> %+v (%v)", b, after, err)
	}
}

// TestTheOfficerLaneRefusesItsThirdLiveAndSixthDailyStart: the officer lane's
// own caps (2 live, 5 a day by default). Two officer starts live refuse the
// third, and five in the day refuse the sixth: nothing starts, the card's
// answer is not delivered, the hand-off is released and the officer is told,
// in words naming which cap is full and when it frees. CONTROL: one live
// officer start lets the next through.
func TestTheOfficerLaneRefusesItsThirdLiveAndSixthDailyStart(t *testing.T) {
	for _, c := range []struct {
		name      string
		live, day int
		want      string // "" for a start
	}{
		{name: "control", live: 1},
		{name: "live", live: 2, want: "the officer lane is full: 2 of the 2 agents officers' tasks may run at once are live " +
			"(officers' tasks have their own allowance, separate from the chief's). A slot frees when one of them ends; nothing was started"},
		{name: "daily", day: 5, want: "the officer lane's daily allowance is used: 5 of the 5 officer task starts allowed in 24 hours " +
			"(officers' tasks have their own allowance, separate from the chief's). The next start frees at "},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newHandoffWorld(t)
			w.defineOfficer(t, true)
			w.seedStarts(t, c.live, true, true, time.Minute)
			w.seedStarts(t, c.day, true, false, 2*time.Hour)
			n := w.officerNote(t, "officer-lane-fixture "+c.name)
			card := w.approveHandoff(t, n.ID)
			if c.want == "" {
				if got := w.startedOn(t, n.ID); got != 1 {
					t.Fatalf("control: one live officer start, then an approval: %d agents; want 1", got)
				}
				return
			}
			if got := w.startedOn(t, n.ID); got != 0 {
				t.Fatalf("a full officer lane started %d agents", got)
			}
			if a, _ := w.srv.ext.Attention.Get(w.asOwner, card.ID); a.Delivery == attention.DeliveryDelivered {
				t.Fatal("the refused start's card reads delivered")
			}
			if got := w.handoffRows(t, n.ID); got != 0 {
				t.Fatalf("the refused start left %d hand-off rows; want it released", got)
			}
			items := w.notStartedItems(t)
			if len(items) != 1 || items[0]["can_hand_off_again"] != true {
				t.Fatalf("the officer's %s items: %v; want one it can hand off again after", handoffNotStartedKind, items)
			}
			reason, _ := items[0]["reason"].(string)
			if !strings.Contains(reason, c.want) {
				t.Fatalf("the reason:\n %q\nwant it to contain\n %q", reason, c.want)
			}
			if c.name == "daily" {
				// When it frees: the oldest seeded start, two hours old, plus a day.
				_, rest, _ := strings.Cut(reason, "frees at ")
				stamp, _, _ := strings.Cut(rest, ";")
				at, err := time.Parse(time.RFC3339, stamp)
				if err != nil {
					t.Fatalf("the reason names no time it frees: %q", reason)
				}
				if want := time.Now().Add(22 * time.Hour); at.Before(want.Add(-time.Minute)) || at.After(want.Add(time.Minute)) {
					t.Fatalf("it frees at %s; want about %s (two hours old, plus a day)", at, want)
				}
			}
		})
	}
}

// TestOfficerStartsDoNotSpendTheChiefsCaps: the other direction. With the
// officer lane past even the chief's live cap (seeded), the chief's own
// start on an ordinary task — raised as a card, approved, then completed by
// the chief — still starts: officer starts are not counted in the chief's
// budget.
func TestOfficerStartsDoNotSpendTheChiefsCaps(t *testing.T) {
	w := newHandoffWorld(t)
	w.seedStarts(t, plugins.MaxChiefLiveAgents, true, true, time.Minute)
	n := w.task(t, "officer-lane-fixture chief's own")
	call := officerCardCall(n.ID, "officer-lane-chief-1")
	w.untypedTurn(t)
	if text := w.callRaw(w.chief, agentDispatchTool, call); !strings.Contains(text, `"blanks":["approve"]`) {
		t.Fatalf("the chief's dispatch: %s; want its approval card", text)
	}
	w.tap(t, w.newestCard(t).ID, approveLabel, authz.ViaSession)
	w.untypedTurn(t)
	out := w.callRaw(w.chief, agentDispatchTool, call)
	if isToolErr(out) || w.startedOn(t, n.ID) != 1 {
		t.Fatalf("the chief's start beside a full officer lane: %s; want started", out)
	}
	if d := w.reservationOf(t, n.ID); d["lane"] != nil {
		t.Fatalf("the chief's start's reservation %v; want it in the chief's lane (no lane)", d)
	}
}

// TestAHandOffStartsWithoutTheChiefsOptIn: with no owner opted in to the
// chief starting agents (MUSTER_CHIEF_DISPATCH_OWNERS empty), a hand-off
// with a target still files the owner's card, starts NOTHING until the owner
// approves it (the always-card rule), and starts on the approval. CONTROL:
// the chief's own agent_dispatch is still off.
func TestAHandOffStartsWithoutTheChiefsOptIn(t *testing.T) {
	w := newHandoffWorld(t)
	w.srv.ext.TaskRouting = &TaskRouting{DispatchModels: w.srv.ext.TaskRouting.DispatchModels}
	plain := w.task(t, "officer-lane-fixture no opt-in chief")
	w.untypedTurn(t)
	if got := errorText(t, w.callRaw(w.chief, agentDispatchTool, officerCardCall(plain.ID, "officer-lane-optout-1"))); got != chiefDispatchOffText {
		t.Fatalf("control: the chief's own dispatch with no opt-in: %q", got)
	}
	n := w.officerNote(t, "officer-lane-fixture no opt-in")
	before := w.allReservations(t)
	if out := w.handoff(n.ID, map[string]any{"target": "pod/claude-code"}); isToolErr(out) {
		t.Fatalf("the hand-off with no opt-in: %s", out)
	}
	card := w.newestCard(t)
	if d := w.holdOf(t, card.ID); d.Handoff == nil || d.Handoff.TaskID != n.ID {
		t.Fatalf("the card's hold %+v; want the hand-off's", d)
	}
	if w.allReservations(t) != before || w.startedOn(t, n.ID) != 0 {
		t.Fatal("the hand-off started or reserved before the owner's approval")
	}
	w.tap(t, card.ID, approveLabel, authz.ViaSession)
	w.srv.WaitForAttentionDeliveries()
	if got := w.startedOn(t, n.ID); got != 1 {
		t.Fatalf("agents after the owner's approval with no opt-in: %d; want 1", got)
	}
}

// TestASwitchedOffOfficersHandOffStartsNothing: the officer's kill switch
// holds in the lane. The owner approves the card of an officer switched off
// since it handed the task off: nothing starts, and the officer is told why.
// CONTROL: the same officer switched on starts.
func TestASwitchedOffOfficersHandOffStartsNothing(t *testing.T) {
	for _, on := range []bool{true, false} {
		name := "on"
		if !on {
			name = "off"
		}
		t.Run(name, func(t *testing.T) {
			w := newHandoffWorld(t)
			w.defineOfficer(t, true)
			n := w.officerNote(t, "officer-lane-fixture switch "+name)
			if out := w.handoff(n.ID, map[string]any{"target": "pod/claude-code"}); isToolErr(out) {
				t.Fatalf("the hand-off: %s", out)
			}
			if !on {
				if err := builtin.NewStore(w.pool).SetEnabled(w.asOwner, w.owner, w.officer.ID, false); err != nil {
					t.Fatal(err)
				}
			}
			w.tap(t, w.newestCard(t).ID, approveLabel, authz.ViaSession)
			w.srv.WaitForAttentionDeliveries()
			if on {
				if got := w.startedOn(t, n.ID); got != 1 {
					t.Fatalf("control: a switched-on officer's approved hand-off: %d agents; want 1", got)
				}
				return
			}
			if got := w.startedOn(t, n.ID); got != 0 {
				t.Fatalf("a switched-off officer's hand-off started %d agents", got)
			}
			items := w.notStartedItems(t)
			if len(items) != 1 || !strings.Contains(items[0]["reason"].(string), "Marketing officer (Example) is switched off, so nothing it handed off starts") {
				t.Fatalf("the officer's items: %v; want one saying it is switched off", items)
			}
		})
	}
}
