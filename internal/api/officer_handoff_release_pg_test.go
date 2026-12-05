package api

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// THE RELEASE OF A HAND-OFF THE CHIEF ROUTED TO ITS OWNER (officer_card.go
// releaseRoutedHandoff; builtin.ReleaseRoutedHandoff; migration 0216), over
// real Postgres, through officer_task_handoff and the chief's
// task_route_attention. Expectations are literals (the contract).

// liveHandoffRows is how many hand-offs of task are live (not routed).
func (w *handoffWorld) liveHandoffRows(t *testing.T, task int64) int {
	t.Helper()
	var n int
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM officer_task_handoffs WHERE task_id = $1 AND routed_at IS NULL`, task).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// routeToOwner is the chief's task_route_attention on task id.
func (w *handoffWorld) routeToOwner(t *testing.T, id int64) {
	t.Helper()
	if out := w.callRaw(w.chief, taskRouteAttentionTool, map[string]any{"task_id": id, "note": "unclear which repository"}); isToolErr(out) {
		t.Fatalf("task_route_attention: %s", out)
	}
}

// TestAHandOffTheChiefRoutedToTheOwnerCanBeHandedOffAgain: the chief answers
// an untargeted hand-off with task_route_attention (a question to the owner)
// instead of a start. The hand-off is released for a TARGETED retry only —
// the officer is told so — an untargeted retry is refused saying to name a
// target, and a hand-off with a target then files the owner's card. CONTROL:
// a TARGETED hand-off's task routed to the owner keeps its live row (its card
// is the owner's to answer).
func TestAHandOffTheChiefRoutedToTheOwnerCanBeHandedOffAgain(t *testing.T) {
	w := newHandoffWorld(t)
	w.defineOfficer(t, true)
	n := w.officerNote(t, "officer-lane-fixture routed")
	if out := w.handoff(n.ID, nil); isToolErr(out) || !strings.Contains(out, `"status":"handed to the chief"`) {
		t.Fatalf("the untargeted hand-off: %s", out)
	}
	if got := w.turns.seen(); len(got) != 1 {
		t.Fatalf("the chief's turns: %d; want the hand-off's one", len(got))
	}
	w.routeToOwner(t, n.ID)
	if got := w.liveHandoffRows(t, n.ID); got != 0 {
		t.Fatalf("the routed hand-off left %d live rows; want it released", got)
	}
	items := w.notStartedItems(t)
	if len(items) != 1 || items[0]["can_hand_off_again"] != true ||
		!strings.Contains(items[0]["reason"].(string), "You may hand the task off again only by naming a target") {
		t.Fatalf("the officer's items: %v; want one saying it may hand off again only with a target", items)
	}
	if out := w.handoff(n.ID, nil); !isToolErr(out) || !strings.Contains(out, "hand it off again only with a target") {
		t.Fatalf("an untargeted retry after the routing: %s; want refused, naming a target", out)
	}
	if got := w.turns.seen(); len(got) != 1 {
		t.Fatalf("the chief's turns after the refused retry: %d; want still 1", len(got))
	}
	cards := len(w.cards(t))
	if out := w.handoff(n.ID, map[string]any{"target": "pod/claude-code"}); isToolErr(out) || !strings.Contains(out, `"status":"approval card filed for your owner"`) {
		t.Fatalf("handing the routed task off again with a target: %s", out)
	}
	if got := len(w.cards(t)); got != cards+1 {
		t.Fatalf("cards after the targeted retry: %d new; want 1", got-cards)
	}
	// CONTROL: the targeted hand-off's task, now routed by the chief, keeps it.
	w.routeToOwner(t, n.ID)
	if got := w.liveHandoffRows(t, n.ID); got != 1 {
		t.Fatalf("control: a targeted hand-off routed by the chief: %d live rows; want it kept", got)
	}
}

// TestRoutedHandOffsCannotLoopPastTheDailyCap: the audit's probe. An officer
// hands a task off untargeted and the chief routes it to the owner, six
// times. Before, each routed release deleted and refunded the row, so all
// six were taken: six chief turns and six owner questions. Now the routed
// hand-off stays counted and the task takes only a targeted retry: the loop
// stops after the first round on one task, and across tasks at the 3-a-day
// cap.
func TestRoutedHandOffsCannotLoopPastTheDailyCap(t *testing.T) {
	w := newHandoffWorld(t)
	w.defineOfficer(t, true)
	one := w.officerNote(t, "officer-lane-fixture loop one task")
	taken := 0
	for i := 0; i < 6; i++ {
		if out := w.handoff(one.ID, nil); !isToolErr(out) {
			taken++
			w.routeToOwner(t, one.ID)
		}
	}
	if got := len(w.turns.seen()); taken != 1 || got != 1 {
		t.Fatalf("six untargeted hand-offs of one task, each routed: %d taken, %d chief turns; want 1 and 1", taken, got)
	}
	// Across tasks: the routed one above counts; two more fill the day of 3.
	taken = 0
	for i := 0; i < 5; i++ {
		n := w.officerNote(t, "officer-lane-fixture loop task "+strconv.Itoa(i))
		out := w.handoff(n.ID, nil)
		if isToolErr(out) {
			if !strings.Contains(out, "the most allowed") {
				t.Fatalf("hand-off %d refused for another reason: %s", i, out)
			}
			continue
		}
		taken++
		w.routeToOwner(t, n.ID)
	}
	if got := len(w.turns.seen()); taken != 2 || got != 3 {
		t.Fatalf("five more tasks after one routed hand-off: %d taken, %d chief turns in all; want 2 and 3 (the cap of 3 a day)", taken, got)
	}
}
