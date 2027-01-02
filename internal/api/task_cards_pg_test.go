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
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
)

// An assigned task's card stays until the task is dealt with (task_cards.go).

const day = 24 * time.Hour

// older moves everything recorded about task id d into the past: its asks, its routing
// rows and its events.
func (f *taskRouteFixture) older(t *testing.T, id int64, d time.Duration) {
	t.Helper()
	sys, by := authz.System(context.Background()), fmt.Sprintf("interval '%d seconds'", int(d.Seconds()))
	for _, q := range []string{
		`UPDATE attention_asks SET created_at = created_at - ` + by + `, resolved_at = resolved_at - ` + by + `, expires_at = expires_at - ` + by + ` WHERE task_id = $1`,
		`UPDATE plugin_messages SET last_attempt_at = last_attempt_at - ` + by + ` WHERE task_id = $1`,
	} {
		if _, err := f.pool.Exec(sys, q, id); err != nil {
			t.Fatal(err)
		}
	}
	f.auditOlder(t, plugins.NoteObject(id), by)
}

// auditOlder moves object's audit rows into the past by the SQL interval by. The trail is
// append-only, so each is written again with its time, and the new row is the one read.
func (f *taskRouteFixture) auditOlder(t *testing.T, object, by string) {
	t.Helper()
	if _, err := f.pool.Exec(f.asOwner, `INSERT INTO audit_log (user_id, action, object, detail, at)
		SELECT user_id, action, object, detail, at - `+by+` FROM audit_log WHERE object = $1`, object); err != nil {
		t.Fatal(err)
	}
}

// taskSweep is the attention sweep's part in a task's card.
func (f *taskRouteFixture) taskSweep() {
	f.srv.expireAsks(context.Background())
	f.srv.sweepUnansweredTasks(context.Background())
	f.srv.closeDoneTaskCards(context.Background())
	f.srv.reopenLapsedTaskCards(context.Background())
}

// pushesSent captures what is sent to the owner's devices from here on. 🔴 CALL IT BEFORE
// THE FIXTURE'S FIRST REQUEST: a push still on its way reads the sender this installs. A
// test that counts from later on takes what was sent until then away.
func (f *taskRouteFixture) pushesSent() func() (asks int) {
	cp := &capturePush{}
	f.srv.ext.Push = autoPush{cp}
	return func() (asks int) {
		f.srv.WaitForPushes()
		cp.mu.Lock()
		defer cp.mu.Unlock()
		for _, p := range cp.got {
			if p.Type != push.TypeResolved && strings.HasPrefix(p.Tag, attentionTag("ask-")) {
				asks++
			}
		}
		return asks
	}
}

// lapse makes ask a the card an earlier release left behind: filed ago, expired a day later.
func (f *taskRouteFixture) lapse(t *testing.T, a attention.Ask, ago time.Duration) {
	t.Helper()
	f.older(t, a.TaskID, ago)
	if _, err := f.pool.Exec(f.asOwner, `UPDATE attention_asks SET status = 'expired', expires_at = created_at + interval '1 day',
		resolved_at = created_at + interval '1 day' WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
}

// unplaced is a new assigned task the chief did nothing with, and its one card.
func (f *judgeFixture) unplaced(t *testing.T) (int64, attention.Ask) {
	t.Helper()
	id, _ := f.assign(t, judTitle, judBody, false, 0)
	asks := f.asksAbout(t, id)
	if len(asks) != 1 {
		t.Fatalf("the task's cards: %+v", asks)
	}
	return id, asks[0]
}

// TestAnAssignedTasksCardHasNoDeadline: weeks on, the same card is still open, after one
// notification in all.
func TestAnAssignedTasksCardHasNoDeadline(t *testing.T) {
	f := newJudgeFixture(t)
	pushed := f.pushesSent()
	id, card := f.unplaced(t)
	for range 3 {
		f.older(t, id, 9*day)
		f.taskSweep()
		f.taskSweep()
		if asks := f.asksAbout(t, id); len(asks) != 1 || asks[0].ID != card.ID {
			t.Fatalf("the task's cards: %+v, want only ask %d", asks, card.ID)
		}
	}
	if n := pushed(); n != 1 {
		t.Fatalf("%d notifications, want the first one only", n)
	}
}

// TestATasksCardClosesWithItsTask: each way a task stops needing its owner closes its
// card, which then does not come back; while nothing happens the card stays.
func TestATasksCardClosesWithItsTask(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(t *testing.T, f *judgeFixture, id int64) error
		open bool
	}{
		{"CONTROL: nothing happens", func(*testing.T, *judgeFixture, int64) error { return nil }, true},
		{"finished", func(_ *testing.T, f *judgeFixture, id int64) error {
			_, err := f.pool.Exec(f.asOwner, `UPDATE notes SET status = 'complete' WHERE id = $1`, id)
			return err
		}, false},
		{"dismissed, or no longer assigned upstream", func(_ *testing.T, f *judgeFixture, id int64) error {
			return f.notes.SoftDelete(f.asOwner, id)
		}, false},
		{"claimed by a session", func(t *testing.T, f *judgeFixture, id int64) error { f.claim(t, id, triSID2); return nil }, false},
		{"an agent works it", func(_ *testing.T, f *judgeFixture, id int64) error {
			_, err := f.pool.Exec(f.asOwner, `UPDATE agents SET note_id = $1, status = 'running', kicked_off = true WHERE id = $2`, id, f.worker.ID)
			return err
		}, false},
		{"an agent on it stopped for good", func(_ *testing.T, f *judgeFixture, id int64) error {
			_, err := f.pool.Exec(f.asOwner, `UPDATE agents SET note_id = $1, status = 'stopped' WHERE id = $2`, id, f.worker.ID)
			return err
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newJudgeFixture(t)
			id, card := f.unplaced(t)
			if err := c.do(t, f, id); err != nil {
				t.Fatal(err)
			}
			f.taskSweep()
			f.taskSweep()
			a, err := f.srv.ext.Attention.Get(f.asOwner, card.ID)
			if err != nil || (a.Status == attention.Open) != c.open {
				t.Fatalf("the card is %s (%v), want open %v", a.Status, err, c.open)
			}
			if !c.open && askClosedState(a) != "No longer needed" {
				t.Errorf("the closed card says %q", askClosedState(a))
			}
		})
	}
}

// TestRoutingATaskClosesItsCardAtOnce: the chief sends the task to a session later.
func TestRoutingATaskClosesItsCardAtOnce(t *testing.T) {
	f := newJudgeFixture(t)
	f.turn = func(string) {
		id, _ := f.lastTask()
		f.call(f.chief, taskRouteAttentionTool, map[string]any{"task_id": id, "note": "Two could be."})
		if out := f.judge(id, routeSID, judWhy); toolRefused(out) {
			t.Errorf("the route: %s", out)
		}
	}
	id, _ := f.assign(t, judTitle, judBody, false, 0)
	if asks := f.asksAbout(t, id); len(asks) != 0 {
		t.Fatalf("still asking about a routed task: %+v", asks)
	}
}

// TestAnExpiredCardComesBackQuietly: an assigned task left with only an expired card gets
// the same card back, with no notification, unless the owner let it go, somebody had it
// since, or it is over the bound.
func TestAnExpiredCardComesBackQuietly(t *testing.T) {
	exec := func(q string) func(*testing.T, *judgeFixture, int64) {
		return func(t *testing.T, f *judgeFixture, id int64) {
			if _, err := f.pool.Exec(f.asOwner, q, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	settled := func(as string) func(*testing.T, *judgeFixture, int64) {
		return exec(`INSERT INTO attention_asks (owner_id, system_asker, asker_label, question, expires_at, task_id, resolved_at, ` + as)
	}
	for _, c := range []struct {
		name  string
		ago   time.Duration
		then  func(t *testing.T, f *judgeFixture, id int64)
		comes bool
	}{
		{"three days old", 3 * day, nil, true},
		{"just inside the month", 30 * day, nil, true},
		{"past the month", 32 * day, nil, false},
		{"the task is finished", 3 * day, exec(`UPDATE notes SET status = 'complete' WHERE id = $1`), false},
		{"the task is dismissed", 3 * day, exec(`UPDATE notes SET deleted_at = now() WHERE id = $1`), false},
		{"the owner dismissed a card about it", 3 * day, settled(`status, cancelled_by) SELECT owner_id, true, 'muster', 'q', now() + interval '1 hour', id, now(), 'cancelled', 'owner' FROM notes WHERE id = $1`), false},
		{"the owner answered since", 3 * day, settled(`status, answer, answered_by) SELECT owner_id, true, 'muster', 'q', now() + interval '1 hour', id, now(), 'answered', 'later', 'operator' FROM notes WHERE id = $1`), false},
		{"an agent was started since", 3 * day, func(t *testing.T, f *judgeFixture, id int64) {
			if _, err := f.pool.Exec(f.asOwner, `INSERT INTO audit_log (user_id, action, object, detail) VALUES ($1, 'task.chief_dispatch_agent', $2, '{}')`,
				f.owner, plugins.NoteObject(id)); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a session has it", 3 * day, func(t *testing.T, f *judgeFixture, id int64) { f.claim(t, id, triSID2) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newJudgeFixture(t)
			pushed := f.pushesSent()
			id, card := f.unplaced(t)
			f.lapse(t, card, c.ago)
			if c.then != nil {
				c.then(t, f, id)
			}
			before := pushed()
			f.taskSweep()
			f.taskSweep()
			a, err := f.srv.ext.Attention.Get(f.asOwner, card.ID)
			if err != nil || (a.Status == attention.Open) != c.comes {
				t.Fatalf("the card is %s (%v), want it back: %v", a.Status, err, c.comes)
			}
			if n := pushed() - before; n != 0 {
				t.Errorf("%d notifications, want none", n)
			}
			if !c.comes {
				return
			}
			// Dismissed now, it is gone for good.
			if _, err := f.srv.cancelAsk(attention.WithCancelActor(f.asOwner, attention.CancelledByOwner), card.ID); err != nil {
				t.Fatal(err)
			}
			f.taskSweep()
			if asks := f.asksAbout(t, id); len(asks) != 0 {
				t.Fatalf("a dismissed card came back: %+v", asks)
			}
		})
	}
}

// TestATaskOnceDismissedDoesNotComeBack: the owner dismissed its card, another notice
// raised a second one, and that one expired.
func TestATaskOnceDismissedDoesNotComeBack(t *testing.T) {
	for name, dismiss := range map[string]string{
		"on the card":             `status = 'cancelled', cancelled_by = 'owner'`,
		"with the card's Dismiss": `status = 'answered', answer = 'Dismiss', answered_by = 'operator', agent_id = NULL, system_asker = true`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newJudgeFixture(t)
			id, first := f.unplaced(t)
			if _, err := f.pool.Exec(f.asOwner, `UPDATE attention_asks SET resolved_at = now(), `+dismiss+` WHERE id = $1`, first.ID); err != nil {
				t.Fatal(err)
			}
			f.renotify(t, id, "upstream: assigned to you again")
			asks := f.asksAbout(t, id)
			if len(asks) != 1 {
				t.Fatalf("CONTROL: the second card: %+v", asks)
			}
			f.lapse(t, asks[0], 3*day)
			f.taskSweep()
			if asks := f.asksAbout(t, id); len(asks) != 0 {
				t.Fatalf("it came back: %+v", asks)
			}
		})
	}
}

// TestOnlyAnAssignedTasksOwnCardStays: a mention's ask, a card about a task nobody
// assigned, and a question asked beside the card keep the ordinary day
// (an invariant guard: they had it before).
func TestOnlyAnAssignedTasksOwnCardStays(t *testing.T) {
	f := newJudgeFixture(t)
	daylong := func(what string, a attention.Ask) {
		t.Helper()
		if d := a.ExpiresAt.Sub(a.CreatedAt); d < 23*time.Hour || d > 25*time.Hour {
			t.Errorf("%s: open for %s, want a day", what, d)
		}
	}
	n := f.task(t, "the owner's own")
	f.call(f.chief, taskRouteAttentionTool, map[string]any{"task_id": n.ID, "note": "n"})
	own := f.asksAbout(t, n.ID)[0]
	daylong("nobody assigned it", own)
	f.lapse(t, own, 3*day)
	f.taskSweep()
	if asks := f.asksAbout(t, n.ID); len(asks) != 0 {
		t.Errorf("a card about a task nobody assigned came back: %+v", asks)
	}

	id, card := f.unplaced(t)
	if out := f.call(f.chief, taskRouteAttentionTool, map[string]any{"task_id": id, "question": "Which region?"}); toolRefused(out) {
		t.Fatal(out)
	}
	asks := f.asksAbout(t, id)
	if len(asks) != 2 || asks[0].ID != card.ID {
		t.Fatalf("the card and the question: %+v", asks)
	}
	daylong("a question beside the card", asks[1])
	if _, err := f.srv.askOwnerAboutTask(f.asOwner, attention.Asker{System: true}, n, taskCard{}, mentionAttentionNote); err != nil {
		t.Fatal(err)
	}
	daylong("a mention", f.asksAbout(t, n.ID)[0])
}

// TestAnAnswerDaysLater: a button still possible is taken, and the chief is told how old
// its question is; one that is no longer possible is refused, saying why, and the card
// stays open for another answer.
func TestAnAnswerDaysLater(t *testing.T) {
	for _, gone := range []bool{false, true} {
		t.Run("gone "+strconv.FormatBool(gone), func(t *testing.T) {
			f := newTriageFixture(t, true)
			f.noSessionToJudge()
			id, _ := f.assign(t, "Ship the gizmo", "Ship it.", false, 0)
			card := f.asksAbout(t, id)[0]
			if len(card.Options) == 0 {
				t.Fatalf("CONTROL: the card offers nothing: %+v", card)
			}
			f.older(t, id, 6*day)
			f.taskSweep()
			if gone {
				f.tr.DispatchOwners = map[int64]bool{f.owner + 1_000_000: true}
			}
			owner := f.asVia(authz.ViaSession)
			a, err := f.srv.answerAskFrom(owner, card.ID, card.Options[0], attention.AnswerSource{})
			if gone {
				if err == nil || !strings.Contains(err.Error(), "Nothing was done: your chief can't do that now ("+withheldNotEnabled+"). "+taskCardPickAgain) {
					t.Fatalf("a button that no longer works: %v", err)
				}
				if asks := f.asksAbout(t, id); len(asks) != 1 {
					t.Fatalf("the refusal closed the card: %+v", asks)
				}
				a, err = f.srv.answerAskFrom(owner, card.ID, "Leave it for next week.", attention.AnswerSource{})
			}
			if err != nil || a.Status != attention.Answered {
				t.Fatalf("the answer: %+v (%v)", a, err)
			}
			if got := renderAttentionAnswer(a); !strings.Contains(got, "You asked this 6d before the answer came, so read the task again first.") {
				t.Errorf("what the chief is told:\n%s", got)
			}
		})
	}
}

// TestAWaitOnACardThatStaysEnds: the chief is told to stop waiting while it is open, and
// what happened once it closed.
func TestAWaitOnACardThatStaysEnds(t *testing.T) {
	f := newJudgeFixture(t)
	id, card := f.unplaced(t)
	wait := func() (v struct{ Status, Note string }) {
		t.Helper()
		out := f.call(f.chief, attentionWaitTool, map[string]any{"id": card.ID, "wait_seconds": 1})
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		return v
	}
	if v := wait(); v.Status != "pending" || !strings.Contains(v.Note, "Stop waiting and end your turn") {
		t.Fatalf("while open: %+v", v)
	}
	if err := f.notes.SoftDelete(f.asOwner, id); err != nil {
		t.Fatal(err)
	}
	f.taskSweep()
	if v := wait(); v.Status != "cancelled" || !strings.Contains(v.Note, "Do nothing more about it") {
		t.Fatalf("once closed: %+v", v)
	}
}

// TestWithTheChiefOffTheStartCardStays: muster's own card outlives the day, is not
// doubled by another notice, and is replaced quietly when the task changed under it.
func TestWithTheChiefOffTheStartCardStays(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.listedOwner()
	h.chiefSwitch(false)
	pushed := h.pushesSent()
	tok, p := h.plugin(t)
	key := "tracker:stay" + strconv.FormatInt(time.Now().UnixNano(), 36)
	h.notice(t, tok, key, noticeAssigned, "assigned to you", true)
	_, id := h.placedTaskEvent(t, p.ID)
	h.older(t, id, 6*day)
	h.taskSweep()
	h.notice(t, tok, key, noticeAssigned, "assigned to you again", false)
	asks := h.openAsksOn(t, id)
	if len(asks) != 1 || pushed() != 1 {
		t.Fatalf("%d notifications and the cards %+v, want one of each", pushed(), asks)
	}
	body := "Something else entirely."
	if _, err := h.notes.UpdateNote(h.asOwner, id, notes.NoteUpdate{Body: &body}); err != nil {
		t.Fatal(err)
	}
	_, err := h.srv.answerAskFrom(h.ownerCtx(time.Now()), asks[0].ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaBrowser})
	if err == nil || !strings.Contains(err.Error(), "A new card shows the task as it is now.") {
		t.Fatalf("Start agent on a changed task: %v", err)
	}
	h.nothingStarted(t)
	fresh := h.openAsksOn(t, id)
	if len(fresh) != 1 || fresh[0].ID == asks[0].ID || pushed() != 1 {
		t.Fatalf("%d notifications and the cards %+v, want one new card, quietly", pushed(), fresh)
	}
	if _, err := h.srv.answerAskFrom(h.ownerCtx(time.Now()), fresh[0].ID, ownerStartAgentOption, attention.AnswerSource{Via: attention.ViaBrowser}); err != nil {
		t.Fatalf("Start agent on the new card: %v", err)
	}
	if on := h.agentsOn(t, id); len(on) != 1 || on[0].Status == agents.StatusError {
		t.Fatalf("the agents on it: %+v", on)
	}
}
