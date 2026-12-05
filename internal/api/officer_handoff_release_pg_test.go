package api

import (
	"strings"
	"testing"
)

// THE RELEASE OF A HAND-OFF THE CHIEF ROUTED TO ITS OWNER (officer_card.go
// releaseRoutedHandoff; builtin.ReleaseRoutedHandoff; migration 0216), over
// real Postgres, through officer_task_handoff and the chief's
// task_route_attention. Expectations are literals (the contract).

// TestAHandOffTheChiefRoutedToTheOwnerCanBeHandedOffAgain: the chief answers
// an untargeted hand-off with task_route_attention (a question to the owner)
// instead of a start. The hand-off is released — the officer is told it may
// hand the task off again — and a hand-off with a target then files the
// owner's card. CONTROL: a TARGETED hand-off's task routed to the owner keeps
// its row (its card is the owner's to answer).
func TestAHandOffTheChiefRoutedToTheOwnerCanBeHandedOffAgain(t *testing.T) {
	w := newHandoffWorld(t)
	w.defineOfficer(t, true)
	route := func(id int64) {
		t.Helper()
		if out := w.callRaw(w.chief, taskRouteAttentionTool, map[string]any{"task_id": id, "note": "unclear which repository"}); isToolErr(out) {
			t.Fatalf("task_route_attention: %s", out)
		}
	}
	n := w.officerNote(t, "officer-lane-fixture routed")
	if out := w.handoff(n.ID, nil); isToolErr(out) || !strings.Contains(out, `"status":"handed to the chief"`) {
		t.Fatalf("the untargeted hand-off: %s", out)
	}
	if got := w.turns.seen(); len(got) != 1 {
		t.Fatalf("the chief's turns: %d; want the hand-off's one", len(got))
	}
	route(n.ID)
	if got := w.handoffRows(t, n.ID); got != 0 {
		t.Fatalf("the routed hand-off left %d rows; want it released", got)
	}
	items := w.notStartedItems(t)
	if len(items) != 1 || items[0]["can_hand_off_again"] != true ||
		!strings.Contains(items[0]["reason"].(string), "your owner's chief put the task to your owner as a question instead of starting an agent") {
		t.Fatalf("the officer's items: %v; want one saying the chief asked its owner and it may hand off again", items)
	}
	cards := len(w.cards(t))
	if out := w.handoff(n.ID, map[string]any{"target": "pod/claude-code"}); isToolErr(out) || !strings.Contains(out, `"status":"approval card filed for your owner"`) {
		t.Fatalf("handing the routed task off again with a target: %s", out)
	}
	if got := len(w.cards(t)); got != cards+1 {
		t.Fatalf("cards after the second hand-off: %d new; want 1", got-cards)
	}
	// CONTROL: the targeted hand-off's task, now routed by the chief, keeps it.
	route(n.ID)
	if got := w.handoffRows(t, n.ID); got != 1 {
		t.Fatalf("control: a targeted hand-off routed by the chief: %d rows; want it kept", got)
	}
}
