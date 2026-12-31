package api

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
)

// A MESSAGE THE CHIEF'S TURN DROPPED (dropped_messages.go), through the plugin's own
// door, the real stores and the real deliverer. What the chief does in its turn is
// scripted. Every name and text is invented.

const dropText = "Do you still have the spare key for the shed? No rush."

// dropLater is a pass of the net after minutes, with every delivery it starts waited for.
func (f *judgeFixture) dropLater(t *testing.T, minutes int) {
	t.Helper()
	f.srv.unroutedNow = func() time.Time { return time.Now().Add(time.Duration(minutes) * time.Minute) }
	f.srv.sweepDroppedMessages(context.Background())
	f.srv.WaitForPluginDeliveries()
}

func (f *judgeFixture) messageRow(t *testing.T, id int64) plugins.Message {
	t.Helper()
	m, err := f.plugins.Message(f.asOwner, id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestADroppedMessageGoesBackToTheChiefOnceAndThenToItsOwner (REGRESSION: red before,
// when nothing came of it): the chief's turn ends with nothing recorded. The message is
// handed back once, saying so. That turn drops it too, and its owner gets one ask: who
// wrote, about what, and an excerpt. Nothing more happens after that, and the answer
// settles it.
func TestADroppedMessageGoesBackToTheChiefOnceAndThenToItsOwner(t *testing.T) {
	f := newJudgeFixture(t)
	id, first, _ := f.chat(t, map[string]any{"subject": "Shed", "body": dropText, "sender_verified": true, "human_conversation": true}, nil)
	f.dropLater(t, 0)
	if n := f.turns.count(); n != 1 {
		t.Fatalf("%d turns right after the first; the chief's records may still be on their way", n)
	}
	f.dropLater(t, 2)
	if n := f.turns.count(); n != 2 {
		t.Fatalf("%d turns, want the message handed back once", n)
	}
	again := f.turns.sent[1]
	const said = "muster is giving you this message again, this one time: your earlier turn on it ended and nothing was recorded for it."
	head, _, _ := strings.Cut(strings.TrimSpace(again), "\n")
	if strings.Contains(first, said) || !strings.Contains(head, said) || !strings.Contains(head, "call plugin_message_settle with message_id "+strconv.FormatInt(id, 10)) ||
		!strings.Contains(again, dropText) || strings.Contains(again, "your user retried") {
		t.Fatalf("the second turn:\n%s", again)
	}
	if n := f.messageAsks(t, id); n != 0 {
		t.Fatalf("%d ask(s) after one drop", n)
	}
	f.dropLater(t, 2)
	f.dropLater(t, 20)
	f.srv.sweepUnroutedMessages(context.Background())
	if n, asks := f.turns.count(), f.messageAsks(t, id); n != 2 || asks != 1 {
		t.Fatalf("%d turns and %d ask(s) after the second drop, want 2 and 1", n, asks)
	}
	open, err := f.srv.ext.Attention.Open(f.asOwner)
	if err != nil || len(open) != 1 {
		t.Fatalf("the owner's asks: %+v %v", open, err)
	}
	q := open[0]
	if q.Headline != f.p.Label+": visitor — Shed" || !strings.HasPrefix(q.Question, q.Headline+"\n\nYour chief got this message and did not deal with it") ||
		!strings.Contains(q.Question, "a second time, with the same result") || !strings.Contains(q.Question, dropText) || askPushedWhenFiled(q) {
		t.Errorf("the ask: %q\n%s", q.Headline, q.Question)
	}
	if _, err := f.srv.answerAskFrom(f.signedIn(), q.ID, unroutedNoAction, attention.AnswerSource{}); err != nil {
		t.Fatal(err)
	}
	if m := f.messageRow(t, id); m.SettleReason == nil || *m.SettleReason != unroutedNoAction {
		t.Errorf("after the answer: %+v", m.SettleReason)
	}
}

// TestWhateverTheChiefRecordsEndsIt: each thing a chief can do about a message, done in
// its turn, leaves the message alone, a person's message settled as needing nothing
// among them. The control does something that is no answer to it.
func TestWhateverTheChiefRecordsEndsIt(t *testing.T) {
	call := func(tool string, args map[string]any) func(*judgeFixture) func(int64) string {
		return func(f *judgeFixture) func(int64) string {
			return func(id int64) string {
				if args["message_id"] != nil {
					args["message_id"] = id
				}
				return f.call(f.chief, tool, args)
			}
		}
	}
	for _, c := range []struct {
		name string
		act  func(*judgeFixture) func(int64) string
		then string // SQL about message $1
		ends bool
	}{
		{"settled: nothing needed", call(pluginMessageSettleToolName, map[string]any{"message_id": 1, "reason": "Only a thank-you."}), "", true},
		{"a reply drafted", call(replyDraftToolName, map[string]any{"message_id": 1, "body": "Yes, it is on the hook."}), "", true},
		{"a reply its owner rejected", call(replyDraftToolName, map[string]any{"message_id": 1, "body": "Yes."}),
			`UPDATE plugin_reply_drafts SET status = 'rejected', decided_at = now() WHERE message_id = $1`, true},
		{"a task filed from it", call(gatedTaskToolName, map[string]any{"message_id": 1, "title": "Find the spare key", "body": "b", "gate_reason": "r"}), "", true},
		{"its owner asked", call(askOwnerTool, map[string]any{"question": "Is the spare key still yours to lend?", "options": []map[string]any{{"label": "Yes"}}}), "", true},
		{"sent to a session that then failed", func(f *judgeFixture) func(int64) string {
			f.chiefJudges(t, f.p.ID, true)
			return func(id int64) string { return f.judgeMessage(id, routeSID, msgWhy) }
		}, `UPDATE session_routes SET state = 'failed', error = 'gone', finished_at = now(), handback = NULL WHERE plugin_message_id = $1`, true},
		{"CONTROL: only a look around", call("tasks_list", map[string]any{}), "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newJudgeFixture(t)
			id, _, out := f.chat(t, map[string]any{"body": msgText}, c.act(f))
			if toolRefused(out) || isToolErr(out) {
				t.Fatalf("the chief's call: %s", out)
			}
			if c.then != "" {
				if tag, err := f.pool.Exec(f.asOwner, c.then, id); err != nil || tag.RowsAffected() != 1 {
					t.Fatalf("%v %v", tag, err)
				}
			}
			before := f.messageAsks(t, id)
			f.dropLater(t, 2)
			if got := f.turns.count() == 1 && f.messageAsks(t, id) == before; got != c.ends {
				t.Errorf("%d turns, %d ask(s) about it; left alone %v, want %v", f.turns.count(), f.messageAsks(t, id), got, c.ends)
			}
		})
	}
}

// TestANoticeIsHandedBackOnceAndNeverRaised: a message nobody can reply to, and one its
// plugin calls a status, cost at most one more turn, and then muster settles them.
func TestANoticeIsHandedBackOnceAndNeverRaised(t *testing.T) {
	for _, in := range []map[string]any{{"no_reply": true}, {"class": "status"}} {
		f := newJudgeFixture(t)
		in["body"] = "Build 4812 passed"
		id, _, _ := f.chat(t, in, nil)
		for range 4 {
			f.dropLater(t, 20)
		}
		m := f.messageRow(t, id)
		if f.turns.count() != 2 || f.messageAsks(t, id) != 0 || m.SettleReason == nil || !strings.HasPrefix(*m.SettleReason, plugins.SettledByMuster) {
			t.Errorf("%v: %d turns, %d ask(s), settled %v", in, f.turns.count(), f.messageAsks(t, id), m.SettleReason)
		}
	}
}

// TestNothingFromBeforeIsRaised: a message delivered by a server without this net, and
// one from more than a day ago, are left as they are.
func TestNothingFromBeforeIsRaised(t *testing.T) {
	for name, sql := range map[string]string{
		"delivered before the net": `UPDATE audit_log SET detail = detail - 'watched' WHERE action = 'plugin.delivered' AND object = 'plugin_message:' || $1::bigint`,
		"a day old":                `UPDATE plugin_messages SET last_attempt_at = now() - interval '25 hours', delivered_at = now() - interval '25 hours' WHERE id = $1`,
	} {
		f := newJudgeFixture(t)
		id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
		if name == "delivered before the net" {
			// audit_log is append-only to the app's own role.
			dbtest.OwnerExec(t, dbtest.DSN(t), sql, id)
		} else if _, err := f.pool.Exec(f.asOwner, sql, id); err != nil {
			t.Fatal(err)
		}
		f.dropLater(t, 20)
		if f.turns.count() != 1 || f.messageAsks(t, id) != 0 {
			t.Errorf("%s: %d turns, %d ask(s)", name, f.turns.count(), f.messageAsks(t, id))
		}
	}
}

// TestATurnThatWasCutOffWaitsLonger: an unconfirmed delivery's chief may still be at
// work, so it is handed back after five minutes, not one.
func TestATurnThatWasCutOffWaitsLonger(t *testing.T) {
	f := newJudgeFixture(t)
	f.turnErr = errors.New("cut off")
	id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	f.turnErr = nil
	if m := f.messageRow(t, id); m.Status != plugins.StatusUnconfirmed {
		t.Fatalf("fixture: %s", m.Status)
	}
	f.dropLater(t, 4)
	if n := f.turns.count(); n != 1 {
		t.Fatalf("handed back after 4 minutes")
	}
	f.dropLater(t, 6)
	if n := f.turns.count(); n != 2 || f.messageRow(t, id).Status != plugins.StatusDelivered {
		t.Fatalf("%d turns after 6 minutes, want 2", n)
	}
}

// TestAMessageTheChiefsWindowRefusedGoesToItsOwner: it would be refused again, so it is
// not handed back.
func TestAMessageTheChiefsWindowRefusedGoesToItsOwner(t *testing.T) {
	f := newJudgeFixture(t)
	id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	if _, err := f.pool.Exec(f.asOwner, `UPDATE plugin_messages SET status = 'refused' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.plugins.HandBackDropped(f.asOwner, id, time.Now().Add(2*time.Minute)); ok || err != nil {
		t.Errorf("the store handed it back: %v %v", ok, err)
	}
	f.dropLater(t, 2)
	open, _ := f.srv.ext.Attention.Open(f.asOwner)
	if f.turns.count() != 1 || len(open) != 1 || !strings.Contains(open[0].Question, "could not be put in front of your chief") {
		t.Fatalf("%d turns, asks %+v", f.turns.count(), open)
	}
}

// TestAPersonsDroppedMessageIsPushedOnce: a person's direct message its chief dropped
// twice reaches the owner's phone, once: not again on a later pass, when its ask gets
// suggested replies, when it was dismissed, or from another server that still had it on
// its list. A channel's, a bot's and a status post's never do.
func TestAPersonsDroppedMessageIsPushedOnce(t *testing.T) {
	for _, c := range []struct {
		name string
		in   map[string]any
		want int
	}{
		{"a person", map[string]any{"human_conversation": true}, 1},
		{"a channel, its sender verified", map[string]any{"sender_verified": true}, 0},
		{"a bot nobody can reply to", map[string]any{"human_conversation": true, "no_reply": true}, 0},
		{"a status post", map[string]any{"human_conversation": true, "class": "status"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newJudgeFixture(t)
			pushes := newPairPushes()
			f.srv.ext.Push = pushes
			c.in["body"] = dropText
			id, _, _ := f.chat(t, c.in, nil)
			f.dropLater(t, 2)
			f.srv.WaitForPushes()
			sent := func() int {
				f.srv.WaitForPushes()
				pushes.mu.Lock()
				defer pushes.mu.Unlock()
				n := 0
				for _, p := range pushes.sent {
					if p.p.Type != push.TypeResolved && strings.HasPrefix(p.p.Tag, attentionTag("")) {
						n++
					}
				}
				return n
			}
			if n := sent(); n != 0 {
				t.Fatalf("%d push(es) after one drop", n)
			}
			stale, err := f.plugins.DroppedMessages(context.Background(), time.Now().Add(2*time.Minute), 1000)
			if err != nil {
				t.Fatal(err)
			}
			f.dropLater(t, 2)
			if n := sent(); n != c.want {
				t.Fatalf("%d push(es) after the second drop, want %d", n, c.want)
			}
			if c.want == 0 {
				return
			}
			open, err := f.srv.ext.Attention.Open(f.asOwner)
			if err != nil || len(open) != 1 {
				t.Fatalf("%+v %v", open, err)
			}
			f.srv.repushAsk(open[0])
			if _, err := f.srv.ext.Attention.Cancel(f.asOwner, open[0].ID); err != nil {
				t.Fatal(err)
			}
			f.dropLater(t, 20)
			for _, d := range stale {
				if d.ID == id {
					d.HandedBack = true
					f.srv.endDroppedMessage(f.asOwner, d)
				}
			}
			if n := sent(); n != 1 {
				t.Fatalf("%d push(es) in all, want 1", n)
			}
		})
	}
}

// TestAnAskItsOwnerDismissedIsNotRaisedAgain: one a message, whatever became of it.
func TestAnAskItsOwnerDismissedIsNotRaisedAgain(t *testing.T) {
	f := newJudgeFixture(t)
	id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	f.dropLater(t, 2)
	f.dropLater(t, 2)
	open, err := f.srv.ext.Attention.Open(f.asOwner)
	if err != nil || len(open) != 1 {
		t.Fatalf("fixture: %+v %v", open, err)
	}
	if _, err := f.srv.ext.Attention.Cancel(f.asOwner, open[0].ID); err != nil {
		t.Fatal(err)
	}
	f.dropLater(t, 20)
	if n := f.messageAsks(t, id); n != 1 || f.turns.count() != 2 {
		t.Fatalf("%d ask(s), %d turns after it was dismissed; want 1 and 2", n, f.turns.count())
	}
}

// TestAChiefThatCannotSayNothingIsNeededIsLeftAlone: the Docker Compose chief holds no
// plugin_message_settle.
func TestAChiefThatCannotSayNothingIsNeededIsLeftAlone(t *testing.T) {
	f := newJudgeFixture(t)
	id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	f.srv.ext.ComposeChief = &ComposeChief{}
	f.dropLater(t, 20)
	if f.turns.count() != 1 || f.messageAsks(t, id) != 0 {
		t.Fatalf("%d turns, %d ask(s)", f.turns.count(), f.messageAsks(t, id))
	}
}

// TestAConfirmationInFrontOfTheOwnerIsAnAnswer: a chief that asks before it acts has a
// card open to send the message to a session; once the card is gone, so is the answer.
func TestAConfirmationInFrontOfTheOwnerIsAnAnswer(t *testing.T) {
	f := newJudgeFixture(t)
	id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	card, err := f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: attention.Asker{System: true, Label: "muster"}, Question: "Send it?", Options: []string{"Yes"}})
	if err != nil {
		t.Fatal(err)
	}
	f.srv.hostDecisions.put(card.ID, hostDecision{owner: f.owner, tool: routeToSessionToolName, args: `{"message_id":` + strconv.FormatInt(id, 10) + `}`})
	f.dropLater(t, 2)
	if n := f.turns.count(); n != 1 {
		t.Fatalf("%d turns with the card open", n)
	}
	if _, err := f.srv.ext.Attention.Cancel(f.asOwner, card.ID); err != nil {
		t.Fatal(err)
	}
	f.dropLater(t, 2)
	if n := f.turns.count(); n != 2 {
		t.Fatalf("%d turns with the card gone, want 2", n)
	}
}

// TestHandingBackIsOnceHoweverManyServersTry, and only by the message's owner.
func TestHandingBackIsOnceHoweverManyServersTry(t *testing.T) {
	f := newJudgeFixture(t)
	id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	later := time.Now().Add(2 * time.Minute)
	stranger := authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.newMember(t), Role: authz.RoleMember, Via: authz.ViaAttention})
	if ok, err := f.plugins.HandBackDropped(stranger, id, later); ok || err != nil {
		t.Fatalf("another owner handed it back: %v %v", ok, err)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	won := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := f.plugins.HandBackDropped(f.asOwner, id, later)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
			}
			if ok {
				won++
			}
		}()
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("handed back %d times", won)
	}
	// Delivered again and dropped again: never a third turn.
	f.srv.retryQueuedForOwner(f.asOwner, f.owner)
	f.srv.WaitForPluginDeliveries()
	if ok, err := f.plugins.HandBackDropped(f.asOwner, id, later); ok || err != nil || f.turns.count() != 2 {
		t.Fatalf("handed back again: %v %v, %d turns", ok, err, f.turns.count())
	}
}

// TestWhenAQuestionBelongsToTheTurn: a question the chief asks after its delivery ended
// is about something else for a chief in a container, and is still the turn's for one on
// a machine, whose delivery is only the paste.
func TestWhenAQuestionBelongsToTheTurn(t *testing.T) {
	for _, host := range []string{"", "tower"} {
		f := newJudgeFixture(t)
		id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
		if out := f.call(f.chief, askOwnerTool, map[string]any{"question": "Which one?", "options": []map[string]any{{"label": "A"}}}); isToolErr(out) {
			t.Fatal(out)
		}
		if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE agents SET runs_on_host = $2, namespace = '', kind = 'gateway', cc_account = '', worker_pool = '' WHERE id = $1`, f.chief.ID, host); err != nil {
			t.Fatal(err)
		}
		due, err := f.plugins.DroppedMessages(context.Background(), time.Now().Add(2*time.Minute), 1000)
		if err != nil {
			t.Fatal(err)
		}
		dropped := false
		for _, d := range due {
			dropped = dropped || d.ID == id
		}
		if dropped != (host == "") {
			t.Errorf("host %q: dropped %v", host, dropped)
		}
	}
}
