package api

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
)

// OWNER START CARDS (owner_start_card.go), over a real Postgres: what a task
// that would wait for a chief that is off becomes.

// ownerCtx is the owner's signed-in browser, signed in at at.
func (h *holdFixture) ownerCtx(at time.Time) context.Context {
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: h.owner, Role: authz.RoleMember, Via: authz.ViaSession})
	return stepup.WithAuthTime(ctx, at)
}

// openAsksOn is the owner's open asks linked to task id.
func (h *holdFixture) openAsksOn(t *testing.T, id int64) []attention.Ask {
	t.Helper()
	rows, err := h.pool.Query(h.asOwner, `SELECT id FROM attention_asks WHERE task_id = $1 AND status = 'open' ORDER BY id`, id)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for rows.Next() {
		var x int64
		if err := rows.Scan(&x); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, x)
	}
	rows.Close()
	var out []attention.Ask
	for _, x := range ids {
		a, err := h.srv.ext.Attention.Get(h.asOwner, x)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// chiefSwitch sets the owner's chief on or off.
func (h *holdFixture) chiefSwitch(on bool) {
	prefs, ok := h.srv.ext.ChiefPrefs.(*memChiefPrefs)
	if !ok {
		prefs = &memChiefPrefs{}
		h.srv.ext.ChiefPrefs = prefs
	}
	_ = prefs.SetEnabled(context.Background(), h.owner, on)
}

// TestAPluginTaskWithTheChiefOffBecomesAnOwnerStartCard: with the owner's
// chief OFF (and the chief's dispatch opt-in off), a plugin's assigned task
// becomes ONE ask muster itself raised, with Start agent and Dismiss, and no
// "Task to route" row. Its Start agent:
//   - from a mirrored session's attention_answer starts nothing;
//   - on a STALE browser sign-in is refused as a step-up (the Asks list draws
//     its form data-step-up-form: cardStepUpWhy), and starts nothing;
//   - on a fresh one starts exactly one agent on the task through the held
//     path (a hold, a reservation naming it, an approval naming the agent, all
//     on the owner-card door), and the card is answered.
func TestAPluginTaskWithTheChiefOffBecomesAnOwnerStartCard(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.chiefSwitch(false)
	tok, p := h.plugin(t)
	key := "tracker:osc" + strconv.FormatInt(time.Now().UnixNano(), 36)
	h.notice(t, tok, key, noticeAssigned, "assigned to you", true)
	evs := h.taskEvents(t, p.ID)
	if len(evs) != 1 || evs[0].TaskID == nil {
		t.Fatalf("task events %+v, want one", evs)
	}
	taskID := *evs[0].TaskID
	asks := h.openAsksOn(t, taskID)
	if len(asks) != 1 || !asks[0].Asker.System || len(asks[0].Options) != 2 ||
		asks[0].Options[0] != ownerStartAgentOption || asks[0].Options[1] != ownerStartDismiss {
		t.Fatalf("asks on the task %+v, want one of muster's with Start agent and Dismiss", asks)
	}
	ask := asks[0]
	items, err := h.srv.unroutedTaskItems(h.asOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Link == canonicalTaskPath(taskID) {
			t.Errorf("the task still has a \"Task to route\" row: %+v", it)
		}
	}

	stale, fresh := time.Now().Add(-stepup.Window()-time.Minute), time.Now()
	if _, err := h.srv.answerAskFrom(h.ownerCtx(fresh), ask.ID, ownerStartAgentOption,
		attention.AnswerSource{Via: attention.ViaMCP, Host: "ws", Session: focusSID}); err == nil {
		t.Fatalf("a session's Start agent was taken")
	}
	if why := h.srv.cardStepUpWhy(h.ownerCtx(stale), ask); why != OwnerStartCardStepUpWhy() {
		t.Errorf("the card's step-up sentence on a stale sign-in = %q, want %q", why, OwnerStartCardStepUpWhy())
	}
	_, err = h.srv.answerAskFrom(h.ownerCtx(stale), ask.ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaBrowser})
	if !isStepUpRefusal(err) {
		t.Fatalf("a stale Start agent: %v, want the step-up refusal", err)
	}
	h.nothingStarted(t)
	if a, _ := h.srv.ext.Attention.Get(h.asOwner, ask.ID); a.Status != attention.Open {
		t.Fatalf("a refused Start agent closed the card: %s", a.Status)
	}

	if _, err := h.srv.answerAskFrom(h.ownerCtx(fresh), ask.ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaBrowser}); err != nil {
		t.Fatalf("a fresh Start agent: %v", err)
	}
	list := h.ownersAgents(t)
	if len(list) != 1 || list[0].NoteID == nil || *list[0].NoteID != taskID {
		t.Fatalf("agents %+v, want exactly one on task %d", list, taskID)
	}
	var holdID string
	if err := h.pool.QueryRow(h.asOwner, `SELECT object FROM audit_log WHERE action = $1 AND user_id = $2`, plugins.ActionDispatchHeld, h.owner).Scan(&holdID); err != nil {
		t.Fatalf("the hold row: %v", err)
	}
	if hd, _ := h.auditDetail(t, plugins.ActionDispatchHeld, holdID); hd["door"] != heldDoorOwnerCard || hd["task_id"] != float64(taskID) {
		t.Errorf("hold row %v: want the owner-card door and the task", hd)
	}
	if rd, _ := h.auditDetail(t, plugins.ActionChiefDispatch, plugins.NoteObject(taskID)); rd[plugins.DetailHeld] != holdID || rd["door"] != heldDoorOwnerCard {
		t.Errorf("reservation %v: want it to name the hold on the owner-card door", rd)
	}
	if ad, _ := h.auditDetail(t, plugins.ActionDispatchApproved, holdID); ad["agent"] != list[0].Name {
		t.Errorf("approval row %v: want the agent", ad)
	}
	if a, _ := h.srv.ext.Attention.Get(h.asOwner, ask.ID); a.Status == attention.Open {
		t.Errorf("the card is still open after its start")
	}
}

// TestOnlyMustersOwnStartCardStarts: an open ask of muster's own on the same
// task with the very same options, but no card row, starts nothing when
// answered Start agent (an ordinary answer is recorded). The control is the
// previous test: the same answer on a card with its row starts one.
func TestOnlyMustersOwnStartCardStarts(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.chiefSwitch(false)
	n := h.task(t, "a lookalike card")
	a, err := h.srv.ext.Attention.Create(h.asOwner, attention.New{Asker: attention.Asker{System: true, Label: attention.SystemAskerLabel},
		Question: "Task needs you", Options: []string{ownerStartAgentOption, ownerStartDismiss}, TaskID: n.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.answerAskFrom(h.ownerCtx(time.Now()), a.ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaBrowser}); err != nil {
		t.Fatalf("the lookalike's answer: %v", err)
	}
	h.nothingStarted(t)
}

// TestAnOfficersHandOffCardStartsItsTask: an owner start card raised for an
// officer's hand-off (its handoff, target and repository on the row) starts
// an agent on the officer's task — an owner's card, the one door such a task
// starts from — on the hand-off's target. CONTROL: the same task from the
// browser's Start agent (no card) is refused.
func TestAnOfficersHandOffCardStartsItsTask(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.chiefSwitch(false)
	n := h.officerNote(t, "an officer's task, handed off")
	if problem, _, _ := h.srv.startTaskAgent(h.ownerCtx(time.Now()), h.owner, n, dispatchRequestIn{Target: "pod/claude-code", TaskID: n.ID}); problem == "" {
		t.Fatalf("CONTROL: the browser started an officer's task with no card")
	}
	ask, err := h.srv.raiseOwnerStartCard(h.asOwner, n, plugins.OwnerStartCard{Source: "officer:marketing", Target: "pod/claude-code",
		Handoff: 7, Officer: "marketing"}, ownerStartAddendum("An officer handed you this task."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.answerAskFrom(h.ownerCtx(time.Now()), ask.ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaBrowser}); err != nil {
		t.Fatalf("Start agent on the hand-off's card: %v", err)
	}
	list := h.ownersAgents(t)
	if len(list) != 1 || list[0].NoteID == nil || *list[0].NoteID != n.ID {
		t.Fatalf("agents %+v, want exactly one on the officer's task %d", list, n.ID)
	}
}

// TestWithTheChiefOnAPluginTaskStillGoesToTheChief: the control — with the
// chief ON, an assigned task raises no owner start card and the event is the
// chief's, as before.
func TestWithTheChiefOnAPluginTaskStillGoesToTheChief(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.chiefSwitch(true)
	tok, p := h.plugin(t)
	key := "tracker:osn" + strconv.FormatInt(time.Now().UnixNano(), 36)
	out := h.notice(t, tok, key, noticeAssigned, "assigned to you", true)
	if out["routed"] != routedChief {
		t.Fatalf("the assignment: %v, want routed to the chief", out)
	}
	if n := h.auditRows(t, plugins.ActionOwnerStartCard); n != 0 {
		t.Fatalf("%d owner start card rows with the chief on, want none", n)
	}
	if _, n := h.lastEvent(t, p.ID); n != 1 {
		t.Fatalf("%d task events, want the chief's one", n)
	}
}
