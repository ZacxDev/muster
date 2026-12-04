package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// AUDIT ROUND 1 of the officer's-task card (officer_card.go,
// officer_task_handoff.go) over real Postgres: who the started agent is told
// wrote its brief, the sweep racing a hand-off's card, and a hand-off whose
// approved start fails.

// The approved-brief prefaces, as the started agent reads them (the
// contract: whole sentences, pinned literally).
const (
	prefaceChiefCard = "muster: your owner's chief wrote the instructions below, and your owner approved them on a card that showed them " +
		"in full (they did not type them). Follow them as your owner's wishes for this work, unless they conflict with " +
		"muster's rules at the end of this message, which win."
	prefaceChiefPhone = "muster: your owner's chief wrote the instructions below. Your owner approved this start from their phone's " +
		"notification, which showed a short summary (the task, where it runs, the repository and the first line of these " +
		"instructions), not these instructions in full, and they did not type them. Follow them as the chief's plan that your " +
		"owner approved, unless they conflict with muster's rules at the end of this message, which win."
	prefaceHandoffCard = "muster: one of your owner's officers (an AI agent of theirs) filed this task and handed it off for an agent to do. " +
		"The brief below is muster's, carrying the officer's reason, and the task that follows is the officer's writing: neither " +
		"is your owner's own words. Your owner approved this start on a card that showed the brief and the task in full. Do the " +
		"task as the officer's request that your owner approved, unless it conflicts with muster's rules at the end of this " +
		"message, which win."
	prefaceHandoffPhone = "muster: one of your owner's officers (an AI agent of theirs) filed this task and handed it off for an agent to do. " +
		"The brief below is muster's, carrying the officer's reason, and the task that follows is the officer's writing: neither " +
		"is your owner's own words. Your owner approved this start from their phone's notification, which showed a short " +
		"summary (the task's title, where it runs, the repository and the officer's reason), not the task in full. Do the " +
		"task as the officer's request that your owner approved, unless it conflicts with muster's rules at the end of this " +
		"message, which win."
)

// TestAnApprovedBriefSaysWhoWroteItAndWhatTheOwnerSaw: the started agent's
// first message names who wrote its instructions and what the owner saw when
// approving — the chief's brief tapped on the card, the chief's brief approved
// from the phone, a hand-off tapped on the card, a hand-off approved from the
// phone — each exactly one preface, none of the others.
func TestAnApprovedBriefSaysWhoWroteItAndWhatTheOwnerSaw(t *testing.T) {
	all := []string{prefaceChiefCard, prefaceChiefPhone, prefaceHandoffCard, prefaceHandoffPhone}
	for _, c := range []struct {
		name           string
		handoff, phone bool
		want           string
	}{
		{"chief's card, tapped", false, false, prefaceChiefCard},
		{"chief's card, from the phone", false, true, prefaceChiefPhone},
		{"hand-off, tapped", true, false, prefaceHandoffCard},
		{"hand-off, from the phone", true, true, prefaceHandoffPhone},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newHandoffWorld(t)
			n := w.officerNote(t, "officer-task-fixture preface "+c.name)
			var card attention.Ask
			call := map[string]any{"target": "host/host-bravo/claude", "repo": apWidgets, "prompt": apBrief, "task_id": n.ID, "request_key": "preface-1"}
			if c.handoff {
				if out := w.handoff(n.ID, map[string]any{"target": "host/host-bravo/claude", "repo": apWidgets}); isToolErr(out) {
					t.Fatalf("the hand-off: %s", out)
				}
			} else {
				w.untypedTurn(t)
				if text := w.callRaw(w.chief, agentDispatchTool, call); !strings.Contains(text, `"blanks":["approve"]`) {
					t.Fatalf("not an approval card: %s", text)
				}
			}
			card = w.newestCard(t)
			if c.phone {
				if _, err := w.srv.answerAskFrom(w.phone(), card.ID, approveLabel, attention.AnswerSource{}); err != nil {
					t.Fatalf("the phone's approval: %v", err)
				}
			} else {
				w.tap(t, card.ID, approveLabel, authz.ViaSession)
			}
			w.srv.WaitForAttentionDeliveries()
			if !c.handoff {
				w.untypedTurn(t)
				w.callRaw(w.chief, agentDispatchTool, call)
			}
			calls := w.m.spawnCalls()
			if len(calls) != 1 {
				t.Fatalf("spawns: %d; want 1", len(calls))
			}
			p := calls[0].req.Prompt
			for _, pre := range all {
				if got, want := strings.Contains(p, pre), pre == c.want; got != want {
					t.Errorf("the prompt carries preface %q: %v; want %v\n%s", pre[:60], got, want, p)
				}
			}
		})
	}
}

// TestASweepBetweenTheRecordAndTheCardNeitherTurnsTheChiefNorDoublesTheCard:
// the attention sweep (putDueHandoffs) runs after a targeted hand-off's row
// is recorded and before its card is filed. The row is never put to the chief,
// the hand-off still files its ONE card, and the task cannot be handed off a
// second time.
func TestASweepBetweenTheRecordAndTheCardNeitherTurnsTheChiefNorDoublesTheCard(t *testing.T) {
	w := newHandoffWorld(t)
	n := w.officerNote(t, "officer-task-fixture sweep race")
	swept := 0
	w.srv.handoffRecordedHook = func(ctx context.Context) {
		swept++
		w.srv.putDueHandoffs(context.Background())
		w.srv.WaitForAttentionDeliveries()
	}
	cards := len(w.cards(t))
	out := w.handoff(n.ID, map[string]any{"target": "pod/claude-code"})
	if swept != 1 {
		t.Fatalf("the sweep ran %d times inside the hand-off; want 1", swept)
	}
	if isToolErr(out) || !strings.Contains(out, `"status":"approval card filed for your owner"`) {
		t.Fatalf("the hand-off with a sweep in between: %s; want its card filed", out)
	}
	if got := w.turns.seen(); len(got) != 0 {
		t.Fatalf("the sweep put the targeted hand-off to the chief: %d turns", len(got))
	}
	if got := w.handoffRows(t, n.ID); got != 1 {
		t.Fatalf("hand-off rows: %d; want 1", got)
	}
	w.srv.handoffRecordedHook = nil
	if again := w.handoff(n.ID, map[string]any{"target": "pod/claude-code"}); !isToolErr(again) || !strings.Contains(again, "already handed") {
		t.Fatalf("a second hand-off of the task: %s; want refused as already handed off", again)
	}
	if got := len(w.cards(t)); got != cards+1 {
		t.Fatalf("cards filed: %d; want exactly 1", got-cards)
	}
}

// handoffNotStartedKind is the officer's item when its hand-off's approved
// start was refused (the contract: a literal).
const handoffNotStartedKind = "task.handoff.not_started"

// notStartedItems is the officer's handoffNotStartedKind items' payloads.
func (w *handoffWorld) notStartedItems(t *testing.T) []map[string]any {
	t.Helper()
	rows, err := w.pool.Query(authz.System(context.Background()),
		`SELECT payload FROM officer_items WHERE owner_id = $1 AND officer = $2 AND kind = $3 ORDER BY id`, w.owner, w.officer.ID, handoffNotStartedKind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

// setHostOnline takes host online or offline in the fixture's mirror.
func (w *handoffWorld) setHostOnline(host string, online bool) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	for i := range w.m.hosts {
		if w.m.hosts[i].Host == host {
			w.m.hosts[i] = spawnableHost(host, online)
		}
	}
}

// TestAHandOffWhoseApprovedStartFailsIsReleasedAndTheOfficerTold: the owner
// approves a hand-off's card, but the start is refused (its host went offline
// after the card was filed). The hand-off is released — the task may be handed
// off again — and the officer is queued an item saying it did not start and
// why. CONTROL: the owner's "Don't start" releases nothing and queues nothing.
func TestAHandOffWhoseApprovedStartFailsIsReleasedAndTheOfficerTold(t *testing.T) {
	w := newHandoffWorld(t)
	ost := builtin.NewStore(w.pool)
	if err := ost.PutType(w.asOwner, w.owner, builtin.Type{Key: "marketing", Name: "Marketing"}); err != nil {
		t.Fatal(err)
	}
	if err := ost.PutDef(w.asOwner, w.owner, builtin.Def{Officer: w.officer.ID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = w.pool.Exec(sys, `DELETE FROM officer_items WHERE owner_id = $1`, w.owner)
		_, _ = w.pool.Exec(sys, `DELETE FROM officer_defs WHERE owner_id = $1`, w.owner)
		_, _ = w.pool.Exec(sys, `DELETE FROM officer_types WHERE owner_id = $1`, w.owner)
	})
	target := map[string]any{"target": "host/host-bravo/claude", "repo": apWidgets}

	// CONTROL: Don't start keeps the task's one hand-off and tells the officer nothing.
	kept := w.officerNote(t, "officer-task-fixture declined kept")
	if out := w.handoff(kept.ID, target); isToolErr(out) {
		t.Fatalf("the hand-off: %s", out)
	}
	w.tap(t, w.newestCard(t).ID, declineLabel, authz.ViaSession)
	w.srv.WaitForAttentionDeliveries()
	if got := w.handoffRows(t, kept.ID); got != 1 {
		t.Fatalf("control: Don't start left %d hand-off rows; want 1", got)
	}
	if got := w.notStartedItems(t); len(got) != 0 {
		t.Fatalf("control: Don't start queued the officer %d items", len(got))
	}

	n := w.officerNote(t, "officer-task-fixture start fails")
	if out := w.handoff(n.ID, target); isToolErr(out) {
		t.Fatalf("the hand-off: %s", out)
	}
	card := w.newestCard(t)
	w.setHostOnline("host-bravo", false)
	w.tap(t, card.ID, approveLabel, authz.ViaSession)
	w.srv.WaitForAttentionDeliveries()
	if len(w.m.spawnCalls()) != 0 || w.startedOn(t, n.ID) != 0 {
		t.Fatal("the start was made on an offline host")
	}
	if a, _ := w.srv.ext.Attention.Get(w.asOwner, card.ID); a.Delivery == attention.DeliveryDelivered {
		t.Fatalf("the refused start's card reads delivered")
	}
	if got := w.handoffRows(t, n.ID); got != 0 {
		t.Fatalf("the refused start left %d hand-off rows; want it released", got)
	}
	items := w.notStartedItems(t)
	if len(items) != 1 {
		t.Fatalf("the officer's %s items: %d; want 1", handoffNotStartedKind, len(items))
	}
	if items[0]["task_id"] != float64(n.ID) || !strings.Contains(items[0]["reason"].(string), "host-bravo") || items[0]["can_hand_off_again"] != true {
		t.Fatalf("the item: %v; want the task, the reason naming the host, and that it can be handed off again", items[0])
	}
	// Released: the officer can hand it off again once the host is back.
	w.setHostOnline("host-bravo", true)
	if out := w.handoff(n.ID, target); isToolErr(out) || !strings.Contains(out, `"status":"approval card filed for your owner"`) {
		t.Fatalf("handing the released task off again: %s", out)
	}
}
