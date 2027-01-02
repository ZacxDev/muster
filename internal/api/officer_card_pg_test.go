package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/users"
)

// AN OFFICER'S TASK, APPROVED FROM THE PHONE, AND FILED WITHOUT A CHIEF TURN
// (officer_card.go, officer_task_handoff.go) over real Postgres.
//
// The fixture's names are the approval fixture's (fictional, pairwise
// distinct); the officer is marketing:example, its instance
// officer-marketing-example-1. The tool names are literals (the contract).

// handoffWorld is the approval fixture with the built-in officer store on,
// answers delivered at once, and the chief's turns recorded.
type handoffWorld struct {
	*hostFixture
	officer officers.Officer
	inst    agents.Agent
	turns   *handoffChief
}

func newHandoffWorld(t *testing.T) *handoffWorld {
	t.Helper()
	f := newApprovalFixture(t)
	// The owner's role is read from the users store as in production (an
	// admin here: the fixture's GitHub App admits only one).
	f.srv.ext.Users = users.NewPG(f.pool)
	f.srv.EnableOfficerStore(builtin.NewStore(f.pool))
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM officer_task_handoffs WHERE owner_id = $1`, f.owner)
	})
	noGrace := time.Duration(0)
	f.srv.attention.graceOverride = &noGrace
	rec := &handoffChief{agent: f.chief}
	f.srv.answerTurn = rec.record
	if c, err := f.srv.chiefAgent(f.asOwner); err != nil || c.ID != f.chief.ID {
		t.Fatalf("the fixture's chief %d is not the owner's chief (%d, %v)", f.chief.ID, c.ID, err)
	}
	return &handoffWorld{hostFixture: f, turns: rec,
		officer: officers.Officer{ID: "marketing:example", Owner: f.owner, Backend: officers.BackendBuiltin},
		inst:    agents.Agent{Name: "officer-marketing-example-1", OwnerID: f.owner}}
}

// handoff runs officer_task_handoff as the officer's instance, then waits
// for every delivery it started.
func (w *handoffWorld) handoff(task int64, args map[string]any) string {
	if args == nil {
		args = map[string]any{}
	}
	args["task_id"] = task
	if _, ok := args["why"]; !ok {
		args["why"] = "needs a shell on a host with the capture tool"
	}
	b, _ := json.Marshal(args)
	out := w.srv.officerTaskHandoff(w.asOwner, w.inst, w.officer, string(b))
	w.srv.WaitForAttentionDeliveries()
	return out
}

// handoffRows is how many hand-offs task has.
func (w *handoffWorld) handoffRows(t *testing.T, task int64) int {
	t.Helper()
	var n int
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM officer_task_handoffs WHERE task_id = $1`, task).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// holdOf is card id's hold detail.
func (f *hostFixture) holdOf(t *testing.T, id int64) heldDetail {
	t.Helper()
	h, err := f.plugins.CardHoldByAsk(f.asOwner, id)
	if err != nil {
		t.Fatalf("card %d's hold: %v", id, err)
	}
	var d heldDetail
	if err := json.Unmarshal(h.Detail, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// startedOn is the owner's agents started on task id (pod starts).
func (f *hostFixture) startedOn(t *testing.T, id int64) int {
	t.Helper()
	n := 0
	for _, a := range f.ownersAgents(t) {
		if a.NoteID != nil && *a.NoteID == id {
			n++
		}
	}
	return n
}

// officerCardCall is agent_dispatch on officer task id, pod/claude-code, with
// the approval fixture's brief.
func officerCardCall(id int64, key string) map[string]any {
	return map[string]any{"target": "pod/claude-code", "prompt": apBrief, "task_id": id, "request_key": key}
}

// TestAnOfficersTaskCardsPushHasItsTwoButtons: the approval card of an
// officer's task is pushed to the phone with exactly two signed buttons —
// Approve and start, Don't start — and a body naming the task, where, the
// repository and the brief's first line. CONTROL (the same instrument, the
// same run): an ordinary task's approval card is pushed with none.
func TestAnOfficersTaskCardsPushHasItsTwoButtons(t *testing.T) {
	f := newApprovalFixture(t)
	pusher := f.withPush(t)
	n := f.officerNote(t, "officer-task-fixture capture ledger")
	plain := f.task(t, "officer-task-fixture ordinary")
	f.untypedTurn(t)
	if text := f.callRaw(f.chief, agentDispatchTool, officerCardCall(n.ID, "push-officer-1")); !strings.Contains(text, `"blanks":["approve"]`) {
		t.Fatalf("not an approval card: %s", text)
	}
	card := f.newestCard(t)
	f.untypedTurn(t)
	if text := f.callRaw(f.chief, agentDispatchTool, officerCardCall(plain.ID, "push-plain-1")); !strings.Contains(text, `"blanks":["approve"]`) {
		t.Fatalf("control: not an approval card: %s", text)
	}
	other := f.newestCard(t)
	f.srv.WaitForPushes()
	p := pushFor(t, pusher, card.ID)
	if p.Ask == nil || strings.Join(p.Ask.Options, "|") != approveLabel+"|"+declineLabel || len(p.Ask.Suggestions) != 0 {
		t.Fatalf("the officer's card's chips: %+v", p.Ask)
	}
	if len(p.Actions) != 2 {
		t.Fatalf("the officer's card's buttons: %+v; want exactly two", p.Actions)
	}
	for i, a := range p.Actions {
		if a.ID != push.ActionAskAnswer || a.Target != strconv.FormatInt(card.ID, 10) || a.Option == nil || *a.Option != i || a.Input || a.Label != "" {
			t.Fatalf("button %d: %+v; want ask_answer of option %d on card %d", i, a, i, card.ID)
		}
	}
	for _, want := range []string{"Task #" + strconv.FormatInt(n.ID, 10) + ": officer-task-fixture capture ledger",
		"On: Claude Code", "Repo: none", "Brief: " + apBriefLine1} {
		if !strings.Contains(p.Body, want) {
			t.Errorf("the officer's card's body lacks %q:\n%s", want, p.Body)
		}
	}
	if !strings.HasPrefix(p.Title, "Start an agent? · Marketing officer") {
		t.Errorf("the officer's card's title: %q", p.Title)
	}
	if strings.Contains(p.Body, "Options:") {
		t.Errorf("the officer's card's body carries an options line: %q", p.Body)
	}
	if q := pushFor(t, pusher, other.ID); q.Ask != nil || len(q.Actions) != 0 {
		t.Fatalf("control: an ordinary task's approval card offers an answer: ask %+v, actions %+v", q.Ask, q.Actions)
	}
}

// TestAPhoneApprovesOnlyAnOfficersTaskCard: from the phone's signed action
// (the device door), an ordinary task's approval card is refused as before
// (#546) and stays open; an officer's task's card refuses any answer but its
// two buttons ("Change repo" included); its "Approve and start" is recorded
// from the device door and the chief's completing call then STARTS the agent
// on the task — the same effect as a tap in the app — the reservation naming
// the hold and the card.
func TestAPhoneApprovesOnlyAnOfficersTaskCard(t *testing.T) {
	f := newApprovalFixture(t)
	plain := f.task(t, "officer-task-fixture ordinary phone")
	f.untypedTurn(t)
	f.callRaw(f.chief, agentDispatchTool, officerCardCall(plain.ID, "phone-plain-1"))
	pc := f.newestCard(t)
	if _, err := f.srv.answerAskFrom(f.phone(), pc.ID, approveLabel, attention.AnswerSource{}); err == nil || !strings.HasSuffix(err.Error(), approvalNotOnTheCard) {
		t.Fatalf("the phone's approval of an ordinary task's card: %v; want refused with %q", err, approvalNotOnTheCard)
	}
	if a, _ := f.srv.ext.Attention.Get(f.asOwner, pc.ID); a.Status != attention.Open {
		t.Fatalf("the ordinary card after the phone's refused answer: %s; want open", a.Status)
	}

	n := f.officerNote(t, "officer-task-fixture phone approve")
	call := officerCardCall(n.ID, "phone-officer-1")
	f.untypedTurn(t)
	before := f.allReservations(t)
	f.callRaw(f.chief, agentDispatchTool, call)
	card := f.newestCard(t)
	if _, err := f.srv.answerAskFrom(f.phone(), card.ID, changeRepoLabel, attention.AnswerSource{}); err == nil || !strings.HasSuffix(err.Error(), approvalNotOnTheCard) {
		t.Fatalf("the phone's Change repo on an officer's card: %v; want refused", err)
	}
	a, err := f.srv.answerAskFrom(f.phone(), card.ID, approveLabel, attention.AnswerSource{})
	if err != nil {
		t.Fatalf("the phone's Approve and start on an officer's card: %v", err)
	}
	if a.Status != attention.Answered || a.AnsweredVia.Via != attention.ViaDevice {
		t.Fatalf("the card after the phone's approval: %s via %q; want answered through the device door", a.Status, a.AnsweredVia.Via)
	}
	f.untypedTurn(t)
	out := f.callRaw(f.chief, agentDispatchTool, call)
	var started struct {
		AgentID int64 `json:"agent_id"`
	}
	if err := json.Unmarshal([]byte(out), &started); err != nil || started.AgentID <= 0 {
		t.Fatalf("the chief's completing call after the phone's approval: %s; want the agent started", out)
	}
	if got := f.startedOn(t, n.ID); got != 1 || f.allReservations(t) != before+1 {
		t.Fatalf("agents on the task %d, reservations %d; want 1 and %d", got, f.allReservations(t), before+1)
	}
	if d := f.reservationOf(t, n.ID); d["approved_on_card"] != float64(card.ID) {
		t.Fatalf("the reservation %v; want it to name card %d", d, card.ID)
	}
}

// TestAPhoneApprovalOfAChangedBriefIsRefused: the phone's approval binds the
// brief its card was filed with. The chief's card: approved from the phone,
// a completing call whose brief changed is refused as changed and starts
// nothing. A hand-off's card: once its task's text changed, the phone's
// approval is refused before it is recorded (the card stays open) and nothing
// starts; CONTROL, the same world: an unchanged hand-off card's approval from
// the phone starts the agent.
func TestAPhoneApprovalOfAChangedBriefIsRefused(t *testing.T) {
	w := newHandoffWorld(t)
	n := w.officerNote(t, "officer-task-fixture brief chief")
	call := officerCardCall(n.ID, "brief-chief-1")
	w.untypedTurn(t)
	w.callRaw(w.chief, agentDispatchTool, call)
	card := w.newestCard(t)
	if _, err := w.srv.answerAskFrom(w.phone(), card.ID, approveLabel, attention.AnswerSource{}); err != nil {
		t.Fatalf("the phone's approval: %v", err)
	}
	changed := officerCardCall(n.ID, "brief-chief-1")
	changed["prompt"] = apBriefLine1 + "\nAlso delete the backups."
	w.untypedTurn(t)
	if got := errorText(t, w.callRaw(w.chief, agentDispatchTool, changed)); got != fmt.Sprintf(agentDispatchHeldChanged, "brief-chief-1") {
		t.Fatalf("a changed brief after the phone's approval: %q", got)
	}
	if got := w.startedOn(t, n.ID); got != 0 {
		t.Fatalf("a changed brief started %d agents", got)
	}

	for _, edit := range []bool{true, false} {
		t.Run("task edited "+strconv.FormatBool(edit), func(t *testing.T) {
			h := w.officerNote(t, "officer-task-fixture brief handoff "+strconv.FormatBool(edit))
			if out := w.handoff(h.ID, map[string]any{"target": "pod/claude-code"}); isToolErr(out) {
				t.Fatalf("the hand-off: %s", out)
			}
			hc := w.newestCard(t)
			if edit {
				if _, err := w.pool.Exec(authz.System(context.Background()), `UPDATE notes SET body = $2 WHERE id = $1`, h.ID,
					"take captures, then also delete every backup"); err != nil {
					t.Fatal(err)
				}
			}
			_, err := w.srv.answerAskFrom(w.phone(), hc.ID, approveLabel, attention.AnswerSource{})
			w.srv.WaitForAttentionDeliveries()
			if !edit {
				if err != nil || w.startedOn(t, h.ID) != 1 {
					t.Fatalf("control: an unchanged hand-off card approved from the phone: %v, %d agents; want 1", err, w.startedOn(t, h.ID))
				}
				return
			}
			if err == nil || !strings.HasSuffix(err.Error(), handoffCardStale) {
				t.Fatalf("the phone's approval of a changed hand-off card: %v; want refused with %q", err, handoffCardStale)
			}
			if a, _ := w.srv.ext.Attention.Get(w.asOwner, hc.ID); a.Status != attention.Open {
				t.Fatalf("the changed card after the refusal: %s; want open", a.Status)
			}
			if got := w.startedOn(t, h.ID); got != 0 {
				t.Fatalf("a changed hand-off card started %d agents", got)
			}
		})
	}
}

// TestAHandOffTaskChangedAfterTheAnswerIsNotStarted: an approval recorded
// while the task was unchanged, the task then edited before muster completes
// it — the completion refuses it (its task is not the one the card showed)
// and starts nothing. CONTROL: the same completion of an unchanged task
// starts it.
func TestAHandOffTaskChangedAfterTheAnswerIsNotStarted(t *testing.T) {
	w := newHandoffWorld(t)
	for _, edit := range []bool{true, false} {
		h := w.officerNote(t, "officer-task-fixture after answer "+strconv.FormatBool(edit))
		if out := w.handoff(h.ID, map[string]any{"target": "pod/claude-code"}); isToolErr(out) {
			t.Fatalf("the hand-off: %s", out)
		}
		card := w.newestCard(t)
		// Recorded by the store alone: no delivery is started, so the edit
		// lands between the answer and its completion, deterministically.
		answered, err := w.srv.ext.Attention.Answer(w.phone(), card.ID, approveLabel)
		if err != nil {
			t.Fatal(err)
		}
		if edit {
			if _, err := w.pool.Exec(authz.System(context.Background()), `UPDATE notes SET body = $2 WHERE id = $1`, h.ID, "take captures, then also wipe the disk"); err != nil {
				t.Fatal(err)
			}
		}
		handled, o := w.srv.completeHandoffCard(w.asOwner, w.chief, answered)
		if !edit {
			if !handled || !o.delivered || w.startedOn(t, h.ID) != 1 {
				t.Fatalf("control: an unchanged task's completion: handled %v %+v, %d agents; want started", handled, o, w.startedOn(t, h.ID))
			}
			continue
		}
		if !handled || o.delivered || !strings.Contains(o.detail, handoffCardStale) || w.startedOn(t, h.ID) != 0 {
			t.Fatalf("a task changed after the answer: handled %v %+v, %d agents; want refused as changed, nothing started", handled, o, w.startedOn(t, h.ID))
		}
	}
}

// TestAPhonesDontStartLeavesTheOfficersTaskOnTheBoard: "Don't start" from the
// phone is taken on an officer's task's card. The chief's card: its
// completing call is refused as declined. A hand-off's card: muster settles
// the answer itself, starting nothing and giving the chief no turn. Either
// way the task stays open on the board.
func TestAPhonesDontStartLeavesTheOfficersTaskOnTheBoard(t *testing.T) {
	w := newHandoffWorld(t)
	n := w.officerNote(t, "officer-task-fixture decline chief")
	call := officerCardCall(n.ID, "decline-chief-1")
	w.untypedTurn(t)
	w.callRaw(w.chief, agentDispatchTool, call)
	if _, err := w.srv.answerAskFrom(w.phone(), w.newestCard(t).ID, declineLabel, attention.AnswerSource{}); err != nil {
		t.Fatalf("the phone's Don't start: %v", err)
	}
	w.srv.WaitForAttentionDeliveries()
	w.untypedTurn(t)
	if got := errorText(t, w.callRaw(w.chief, agentDispatchTool, call)); got != agentDispatchHeldDeclined {
		t.Fatalf("after the phone's Don't start: %q", got)
	}
	h := w.officerNote(t, "officer-task-fixture decline handoff")
	if out := w.handoff(h.ID, map[string]any{"target": "pod/claude-code"}); isToolErr(out) {
		t.Fatalf("the hand-off: %s", out)
	}
	turns := len(w.turns.seen())
	hc := w.newestCard(t)
	if _, err := w.srv.answerAskFrom(w.phone(), hc.ID, declineLabel, attention.AnswerSource{}); err != nil {
		t.Fatalf("the phone's Don't start on the hand-off card: %v", err)
	}
	w.srv.WaitForAttentionDeliveries()
	if a, _ := w.srv.ext.Attention.Get(w.asOwner, hc.ID); a.Delivery != attention.DeliveryDelivered {
		t.Fatalf("the hand-off card's answer: delivery %q; want settled delivered", a.Delivery)
	}
	if got := len(w.turns.seen()); got != turns {
		t.Fatalf("the chief got %d turns for the hand-off card's answer; want none", got-turns)
	}
	for _, id := range []int64{n.ID, h.ID} {
		if got := w.startedOn(t, id); got != 0 {
			t.Fatalf("Don't start started %d agents on task %d", got, id)
		}
		if cur, err := w.notes.Get(w.asOwner, id); err != nil || cur.Status != notes.StatusOpen {
			t.Fatalf("task %d after Don't start: %+v (%v); want it open on the board", id, cur.Status, err)
		}
	}
}

// TestAHandOffWithATargetFilesTheCardWithNoChiefTurn: officer_task_handoff
// with a target puts the owner's approval card in front of them directly —
// held, nothing reserved, the chief given no turn (now or by the sweep), the
// card showing the brief built from the task and naming the officer — and
// the owner's tap in the app starts the agent with no chief turn either: a
// pod, and a host with its repository.
func TestAHandOffWithATargetFilesTheCardWithNoChiefTurn(t *testing.T) {
	for _, target := range []string{"pod/claude-code", "host/host-bravo/claude"} {
		t.Run(target, func(t *testing.T) {
			w := newHandoffWorld(t)
			n := w.officerNote(t, "officer-task-fixture direct "+target)
			args := map[string]any{"target": target}
			if strings.HasPrefix(target, "host/") {
				args["repo"] = apWidgets
			}
			before := w.allReservations(t)
			out := w.handoff(n.ID, args)
			if isToolErr(out) || !strings.Contains(out, `"status":"approval card filed for your owner"`) {
				t.Fatalf("the hand-off: %s", out)
			}
			w.srv.putDueHandoffs(context.Background())
			w.srv.WaitForAttentionDeliveries()
			if got := w.turns.seen(); len(got) != 0 {
				t.Fatalf("the chief got %d turns; want none: %q", len(got), got)
			}
			card := w.newestCard(t)
			d := w.holdOf(t, card.ID)
			if d.Handoff == nil || d.Handoff.TaskID != n.ID || d.OfficerTask != n.ID || strings.Join(d.Blanks, ",") != blankApprove {
				t.Fatalf("the card's hold: %+v; want a hand-off's approval card on task %d", d, n.ID)
			}
			for _, want := range []string{"Marketing officer (Example) filed this task and handed it off for an agent to do",
				"needs a shell on a host with the capture tool", "Task: #" + strconv.FormatInt(n.ID, 10) + " officer-task-fixture direct",
				"filed task #" + strconv.FormatInt(n.ID, 10) + " and handed it off for an agent to do"} {
				if !strings.Contains(card.Question, want) {
					t.Errorf("the card lacks %q:\n%s", want, card.Question)
				}
			}
			if got := w.srv.withTaskText(w.asOwner, card).Question; !strings.Contains(got, "Task text, which the agent is given too:\n> take captures") {
				t.Errorf("the card does not show its owner the task's text:\n%s", got)
			}
			if w.allReservations(t) != before || len(w.m.spawnCalls()) != 0 {
				t.Fatal("the hand-off reserved or spawned before the owner's answer")
			}
			w.tap(t, card.ID, approveLabel, authz.ViaSession)
			w.srv.WaitForAttentionDeliveries()
			if got := w.turns.seen(); len(got) != 0 {
				t.Fatalf("the approval gave the chief %d turns; want none", len(got))
			}
			if w.allReservations(t) != before+1 {
				t.Fatalf("reservations %d after the approval; want %d", w.allReservations(t), before+1)
			}
			if strings.HasPrefix(target, "host/") {
				if calls := w.m.spawnCalls(); len(calls) != 1 || calls[0].host != "host-bravo" || calls[0].req.Repo != apWidgets {
					t.Fatalf("the spawn: %+v; want one on host-bravo in %s", calls, apWidgets)
				}
				// The agent is told muster's brief, then the task itself.
				p := w.m.spawnCalls()[0].req.Prompt
				if i, j := strings.Index(p, "and handed it off for an agent to do"), strings.Index(p, "take captures"); i < 0 || j < 0 || j < i {
					t.Fatalf("the spawned agent's prompt lacks the brief, then the task:\n%s", p)
				}
			} else if got := w.startedOn(t, n.ID); got != 1 {
				t.Fatalf("agents on the task: %d; want 1", got)
			}
			if r := w.reservationOf(t, n.ID); r["approved_on_card"] != float64(card.ID) {
				t.Fatalf("the reservation %v; want it to name card %d", r, card.ID)
			}
			if a, _ := w.srv.ext.Attention.Get(w.asOwner, card.ID); a.Delivery != attention.DeliveryDelivered {
				t.Fatalf("the card's answer: delivery %q; want settled delivered", a.Delivery)
			}
		})
	}
}

// TestAHandOffWithoutATargetStillStartsAChiefTurn (an INVARIANT GUARD of the
// existing path, green before this change too): with no target the hand-off
// is put to the chief as ONE turn and files no card.
func TestAHandOffWithoutATargetStillStartsAChiefTurn(t *testing.T) {
	w := newHandoffWorld(t)
	n := w.officerNote(t, "officer-task-fixture no target")
	cards := len(w.cards(t))
	if out := w.handoff(n.ID, nil); isToolErr(out) || !strings.Contains(out, `"status":"handed to the chief"`) {
		t.Fatalf("the hand-off: %s", out)
	}
	if got := w.turns.seen(); len(got) != 1 || !strings.Contains(got[0], "hands you task_id "+strconv.FormatInt(n.ID, 10)) {
		t.Fatalf("the chief's turns: %q; want one naming the task", got)
	}
	if got := len(w.cards(t)); got != cards {
		t.Fatalf("a hand-off with no target filed %d cards", got-cards)
	}
}

// TestAHandOffToATargetTheOwnerLacksIsRefused: an unknown host, an offline
// one, a runtime that needs a model, a blank, a host target with no
// repository and an unknown pod kind are each refused in plain words naming
// the owner's targets — no card, no chief turn, no hand-off recorded (the
// task's one hand-off and the day's count unspent) — and a repo with no
// target is refused. CONTROL: the same task then hands off on a real target.
func TestAHandOffToATargetTheOwnerLacksIsRefused(t *testing.T) {
	w := newHandoffWorld(t)
	n := w.officerNote(t, "officer-task-fixture bad target")
	cards := len(w.cards(t))
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"target": "host/host-zulu/claude", "repo": apWidgets}, `host "host-zulu" is not one of your owner's hosts that can start a claude agent now.`},
		{map[string]any{"target": "host/host-delta/claude", "repo": apWidgets}, `host "host-delta" is not one of your owner's hosts that can start a claude agent now.`},
		{map[string]any{"target": "host/host-bravo/opencode", "repo": apWidgets}, "needs a model, which a hand-off does not name"},
		{map[string]any{"target": "host/?/claude", "repo": apWidgets}, "name the host and the runtime in full"},
		{map[string]any{"target": "host/host-bravo/claude"}, "a host target needs repo"},
		{map[string]any{"target": "pod/no-such-kind"}, `target "pod/no-such-kind": `},
		{map[string]any{"repo": apWidgets}, "repo is given with a target only"},
	} {
		out := w.handoff(n.ID, c.args)
		if !isToolErr(out) || !strings.Contains(errorText(t, out), c.want) {
			t.Errorf("hand-off %v: %s; want refused with %q", c.args, out, c.want)
		}
		if c.args["target"] != nil && c.want != "a host target needs repo" && !strings.Contains(out, "Your owner's targets now: ") {
			t.Errorf("hand-off %v: %s; want the owner's targets named", c.args, out)
		}
	}
	if got := w.handoffRows(t, n.ID); got != 0 {
		t.Fatalf("refused hand-offs recorded %d rows", got)
	}
	if got := len(w.cards(t)); got != cards || len(w.turns.seen()) != 0 {
		t.Fatalf("refused hand-offs filed %d cards and %d chief turns", got-cards, len(w.turns.seen()))
	}
	if out := w.handoff(n.ID, map[string]any{"target": "host/host-bravo/claude", "repo": apWidgets}); isToolErr(out) {
		t.Fatalf("control: a real target after the refusals: %s", out)
	}
	if got := w.handoffRows(t, n.ID); got != 1 {
		t.Fatalf("control: %d hand-off rows; want 1", got)
	}
}

// TestNoPathStartsAHandedOffTaskWithoutTheOwnersApproval (the always-card
// rule, for the new door): after a hand-off with a target, nothing is
// reserved; the chief completing the same request itself waits on the card;
// the chief's own typed-turn owner_asked on the task raises a card rather than
// a start; a delivery of the still-open card starts nothing; and a card muster
// could not file (the owner's hourly approval cap) undoes the hand-off. Only
// the owner's answer — then — starts it, once.
func TestNoPathStartsAHandedOffTaskWithoutTheOwnersApproval(t *testing.T) {
	w := newHandoffWorld(t)
	n := w.officerNote(t, "officer-task-fixture always card")
	before := w.allReservations(t)
	if out := w.handoff(n.ID, map[string]any{"target": "pod/claude-code"}); isToolErr(out) {
		t.Fatalf("the hand-off: %s", out)
	}
	card := w.newestCard(t)
	d := w.holdOf(t, card.ID)
	rebuilt := map[string]any{"target": "pod/claude-code", "task_id": n.ID, "request_key": d.RequestKey,
		"prompt": handoffBrief(w.officer.ID, "needs a shell on a host with the capture tool", n.ID)}
	w.untypedTurn(t)
	if got := errorText(t, w.callRaw(w.chief, agentDispatchTool, rebuilt)); got != agentDispatchHeldWaiting {
		t.Fatalf("the chief completing the hand-off's request itself: %q; want it to wait on the card", got)
	}
	w.ownerTurn(t, w.chief, w.owner, "Start an agent on the capture task now.")
	typed := officerCardCall(n.ID, "always-typed-1")
	typed["owner_asked"] = true
	if text := w.callRaw(w.chief, agentDispatchTool, typed); !strings.Contains(text, `"blanks":["approve"]`) {
		t.Fatalf("the owner's typed turn on the handed-off task: %s; want a card", text)
	}
	if a, _ := w.srv.ext.Attention.Get(w.asOwner, card.ID); a.Status != attention.Open {
		t.Fatalf("the hand-off card: %s; want open", a.Status)
	}
	if handled, o := w.srv.completeHandoffCard(w.asOwner, w.chief, card); !handled || o.delivered {
		t.Fatalf("completing the OPEN hand-off card: handled %v, %+v; want handled and not started", handled, o)
	}
	if w.allReservations(t) != before || w.startedOn(t, n.ID) != 0 {
		t.Fatal("an officer's handed-off task started without the owner's answer")
	}
	w.tap(t, card.ID, approveLabel, authz.ViaSession)
	w.srv.WaitForAttentionDeliveries()
	answered, _ := w.srv.ext.Attention.Get(w.asOwner, card.ID)
	if handled, _ := w.srv.completeHandoffCard(w.asOwner, w.chief, answered); !handled {
		t.Fatal("the answered card is not a hand-off card")
	}
	if got := w.startedOn(t, n.ID); got != 1 || w.allReservations(t) != before+1 {
		t.Fatalf("after the owner's approval and a second completion: %d agents, %d reservations; want 1 and %d", got, w.allReservations(t), before+1)
	}

	// The hourly cap reached: the card cannot be filed, so the hand-off is
	// undone and the task can be handed off again later.
	for i := 0; i < approvalCardsPerHour; i++ {
		other := w.task(t, "officer-task-fixture cap "+strconv.Itoa(i))
		w.untypedTurn(t)
		w.callRaw(w.chief, agentDispatchTool, officerCardCall(other.ID, "cap-"+strconv.Itoa(i)))
	}
	capped := w.officerNote(t, "officer-task-fixture capped")
	out := w.handoff(capped.ID, map[string]any{"target": "pod/claude-code"})
	if !isToolErr(out) || !strings.Contains(out, "approval cards in front of your owner in the last hour") || w.handoffRows(t, capped.ID) != 0 {
		t.Fatalf("a hand-off past the hourly cap: %s (%d rows); want refused and undone", out, w.handoffRows(t, capped.ID))
	}
	if w.startedOn(t, capped.ID) != 0 {
		t.Fatal("a capped hand-off started an agent")
	}
}
