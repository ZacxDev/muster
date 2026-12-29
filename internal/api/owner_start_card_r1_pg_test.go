package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
)

// OWNER START CARDS, audit round 1: the phone, the task bound to the card,
// where it runs fixed when raised, the event settled, the officer told.

// ownerDeviceCtx is the owner's paired phone.
func (h *holdFixture) ownerDeviceCtx() context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: h.owner, Role: authz.RoleMember, Via: authz.ViaDevice})
}

// placedTaskEvent is plugin pluginID's one task event, whatever its status:
// its id and its task.
func (h *holdFixture) placedTaskEvent(t *testing.T, pluginID int64) (int64, int64) {
	t.Helper()
	var id, task int64
	if err := h.pool.QueryRow(authz.System(context.Background()), `SELECT id, task_id FROM plugin_messages WHERE plugin_id = $1 AND task_id IS NOT NULL`,
		pluginID).Scan(&id, &task); err != nil {
		t.Fatalf("the plugin's task event: %v", err)
	}
	return id, task
}

// listedOwner opts the fixture's owner in to dispatch (MUSTER_CHIEF_DISPATCH_OWNERS):
// a plugin's card's Start agent is theirs to use.
func (h *holdFixture) listedOwner() { h.tr.DispatchOwners[h.owner] = true }

// TestAnOwnerStartCardIsNeverStartedFromThePhone: the paired phone's answer
// of Start agent (its notification or its app) is refused with the card's
// sentence, the card stays open and nothing starts. CONTROL: the same card
// from the owner's fresh browser starts one.
func TestAnOwnerStartCardIsNeverStartedFromThePhone(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.listedOwner()
	h.chiefSwitch(false)
	n := h.task(t, "a card the phone cannot start")
	ask, err := h.srv.raiseOwnerStartCard(h.asOwner, n, plugins.OwnerStartCard{Source: "plugin:1"}, ownerStartAddendum("A plugin gave you this task."))
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.srv.answerAskFrom(h.ownerDeviceCtx(), ask.ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaDevice})
	if err == nil || !strings.Contains(err.Error(), ownerStartFromPhone) {
		t.Fatalf("the phone's Start agent: %v, want %q", err, ownerStartFromPhone)
	}
	h.nothingStarted(t)
	if a, _ := h.srv.ext.Attention.Get(h.asOwner, ask.ID); a.Status != attention.Open {
		t.Fatalf("a refused phone answer closed the card: %s", a.Status)
	}
	if _, err := h.srv.answerAskFrom(h.ownerCtx(time.Now()), ask.ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaBrowser}); err != nil {
		t.Fatalf("CONTROL: the browser's Start agent: %v", err)
	}
	if got := h.ownersAgents(t); len(got) != 1 {
		t.Fatalf("CONTROL: %d agents, want one", len(got))
	}
}

// TestAnOwnerStartCardIsBoundToItsTask: a task edited after its card was
// raised refuses the card's start in plain words, nothing started; and the
// card fixes where it runs when raised — its row and its text name it.
func TestAnOwnerStartCardIsBoundToItsTask(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.listedOwner()
	h.chiefSwitch(false)
	n := h.task(t, "a card bound to its task")
	ask, err := h.srv.raiseOwnerStartCard(h.asOwner, n, plugins.OwnerStartCard{Source: "plugin:1"}, ownerStartAddendum("A plugin gave you this task."))
	if err != nil {
		t.Fatal(err)
	}
	card, ok, err := plugins.NewPG(h.pool).OwnerStartCardByAsk(h.asOwner, ask.ID)
	if err != nil || !ok || card.Target != "pod/claude-code" || card.TaskHash != handoffTaskHash(n) {
		t.Fatalf("card row %+v %v %v: want the target fixed (pod/claude-code) and the task's hash", card, ok, err)
	}
	if !strings.Contains(ask.Question, "Start agent starts one: Claude Code (in the cloud).") {
		t.Errorf("the card does not say where it runs: %q", ask.Question)
	}
	body := "Something else entirely, edited after the card."
	if _, err := h.notes.UpdateNote(h.asOwner, n.ID, notes.NoteUpdate{Body: &body}); err != nil {
		t.Fatal(err)
	}
	_, err = h.srv.answerAskFrom(h.ownerCtx(time.Now()), ask.ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaBrowser})
	if err == nil || !strings.Contains(err.Error(), "the task changed since this card was raised") {
		t.Fatalf("Start agent on an edited task: %v, want the task-changed refusal", err)
	}
	h.nothingStarted(t)
	if a, _ := h.srv.ext.Attention.Get(h.asOwner, ask.ID); a.Status == attention.Open {
		t.Errorf("a card whose task changed is still open: it can never start")
	}
}

// TestAPluginTaskPlacedWithTheChiefOffLeavesTheQueue: the task event muster
// placed on a card is settled out of the queue (delivered, muster's reason),
// so turning the chief on hands it nothing. A Retry of it with the chief off
// places nothing twice: it is not retryable once settled, and no second card
// is raised.
func TestAPluginTaskPlacedWithTheChiefOffLeavesTheQueue(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.chiefSwitch(false)
	tok, p := h.plugin(t)
	key := "tracker:osq" + strconv.FormatInt(time.Now().UnixNano(), 36)
	h.notice(t, tok, key, noticeAssigned, "assigned to you", true)
	if q := h.taskEvents(t, p.ID); len(q) != 0 {
		t.Fatalf("queued task events %+v after muster placed the task, want none", q)
	}
	evID, taskID := h.placedTaskEvent(t, p.ID)
	var status, reason string
	if err := h.pool.QueryRow(authz.System(context.Background()), `SELECT status, coalesce(settle_reason, '') FROM plugin_messages WHERE id = $1`,
		evID).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status == string(plugins.StatusQueued) || !strings.HasPrefix(reason, plugins.SettledByMuster) {
		t.Fatalf("the placed event: status %q, reason %q; want it out of the queue, settled by muster", status, reason)
	}
	h.chiefSwitch(true)
	if code, _, _, _ := h.srv.retryTaskEventWithoutChief(h.asOwner, evID); code == 202 {
		t.Errorf("a settled event was retried with the chief on")
	}
	h.chiefSwitch(false)
	h.srv.retryTaskEventWithoutChief(h.asOwner, evID)
	if asks := h.openAsksOn(t, taskID); len(asks) != 1 {
		t.Errorf("%d open cards on the task after a retry, want still one", len(asks))
	}
}

// TestAnAutostartFallbackWithTheChiefOffIsTheOwnersCard: an auto-start that
// did not start, with the chief off, puts the task to its owner on the card
// (its row's source names the auto-start) rather than nowhere.
func TestAnAutostartFallbackWithTheChiefOffIsTheOwnersCard(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.chiefSwitch(false)
	_, p := h.plugin(t)
	n := h.task(t, "an auto-start that did not start")
	h.srv.autostartSkipped(h.asOwner, h.plugins, p, n, "its daily limit is reached", autostartRequest{})
	asks := h.openAsksOn(t, n.ID)
	if len(asks) != 1 || !asks[0].Asker.System {
		t.Fatalf("asks on the task %+v, want muster's one card", asks)
	}
	card, ok, err := plugins.NewPG(h.pool).OwnerStartCardByAsk(h.asOwner, asks[0].ID)
	if err != nil || !ok || card.Source != "autostart:"+strconv.FormatInt(p.ID, 10) {
		t.Fatalf("card row %+v %v %v, want the auto-start's", card, ok, err)
	}
}

// TestAHandOffCardTellsItsOfficerWhenNothingStarts: an officer's hand-off card
// whose start does not happen (this world cannot start an agent) queues the
// officer its handoff_not_started item, and so does Dismiss on another.
func TestAHandOffCardTellsItsOfficerWhenNothingStarts(t *testing.T) {
	dispatched := make(chan int64, 8)
	w := officerTaskWorldOf(t, false, outboundFixture{notes: true, provisioner: dispatchSignalProvisioner{dispatched: dispatched}})
	// The world's own officer starts in the background and reads the provisioner
	// this test takes away below: wait until it has.
	select {
	case <-dispatched:
	case <-time.After(10 * time.Second):
		t.Fatal("the world's officer never started")
	}
	w.setAsideChiefs(t)
	w.srv.ext.ChiefDispatch = plugins.NewPG(w.f.pool)
	sys := authz.System(context.Background())
	t.Cleanup(func() { _, _ = w.f.pool.Exec(sys, `DELETE FROM officer_task_handoffs`) })
	notStarted := func(handoff int64) int {
		var c int
		if err := w.f.pool.QueryRow(sys, `SELECT count(*) FROM officer_items WHERE kind = $1 AND subject_key = $2`,
			officers.HandoffNotStartedKind, "handoff:"+strconv.FormatInt(handoff, 10)).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	owner := stepup.WithAuthTime(authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession}), time.Now())
	for _, c := range []struct{ name, answer string }{{"a start that does not happen", ownerStartAgentOption}, {"dismissed", ownerStartDismiss}} {
		task := w.fileTask(w.workItem("officer-handoff-r1-"+c.answer), "officer-task-fixture r1 "+c.name, "no chief").TaskID
		b, _ := json.Marshal(map[string]any{"task_id": task, "why": "needs a shell", "target": "pod/claude-code"})
		if out := w.call("officer_task_handoff", string(b)); isToolErr(out) {
			t.Fatalf("%s: hand-off: %s", c.name, out)
		}
		var askID, handoff int64
		if err := w.f.pool.QueryRow(sys, `SELECT id FROM attention_asks WHERE task_id = $1 AND status = 'open'`, task).Scan(&askID); err != nil {
			t.Fatalf("%s: the card: %v", c.name, err)
		}
		if err := w.f.pool.QueryRow(sys, `SELECT id FROM officer_task_handoffs WHERE task_id = $1`, task).Scan(&handoff); err != nil {
			t.Fatalf("%s: the hand-off: %v", c.name, err)
		}
		if notStarted(handoff) != 0 {
			t.Fatalf("%s: the officer was told before the answer", c.name)
		}
		prov := w.srv.ext.Provisioner
		if c.answer == ownerStartAgentOption {
			// The deployment can no longer start an agent (its provisioner
			// gone since the card): the start does not happen.
			w.srv.ext.Provisioner = nil
		}
		_, aerr := w.srv.answerAskFrom(owner, askID, c.answer, attention.AnswerSource{Via: attention.ViaBrowser})
		w.srv.ext.Provisioner = prov
		if c.answer == ownerStartAgentOption && aerr == nil {
			t.Fatalf("%s: the answer was taken, want the start refused", c.name)
		}
		if notStarted(handoff) != 1 {
			t.Errorf("%s: %d handoff_not_started item(s) for hand-off %d, want one", c.name, notStarted(handoff), handoff)
		}
		// The officer offers the same task again: after the owner's Dismiss the
		// hand-off stays spent (refused); after a start that did not happen it
		// was released (taken), and the old card was withdrawn.
		again := w.call("officer_task_handoff", string(b))
		if c.answer == ownerStartDismiss && !isToolErr(again) {
			t.Errorf("%s: a second hand-off of a dismissed task was taken: %s", c.name, again)
		}
		if c.answer == ownerStartAgentOption {
			if isToolErr(again) {
				t.Errorf("%s: a hand-off released by a failed start was refused: %s", c.name, again)
			}
			var open int
			if err := w.f.pool.QueryRow(sys, `SELECT count(*) FROM attention_asks WHERE task_id = $1 AND status = 'open'`, task).Scan(&open); err != nil || open != 1 {
				t.Errorf("%s: %d open cards on the task after a new hand-off (%v), want one", c.name, open, err)
			}
		}
	}
}
