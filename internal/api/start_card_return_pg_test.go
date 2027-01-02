package api

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
)

// A start card that lapses gives its task back to its owner (start_card_return.go).

// assignedTask is a task handed to the chief (kind: how), and what hands it over again.
func (f *hostFixture) assignedTask(t *testing.T, kind string) (int64, func()) {
	t.Helper()
	tok, _ := f.plugin(t)
	name := "tracker:start" + strconv.FormatInt(time.Now().UnixNano(), 36)
	id := f.fileTask(t, tok, name, map[string]any{"create": map[string]any{"title": "Fix the gizmo", "body": "It is broken."}})
	again := func() { t.Helper(); f.notice(t, tok, name, kind, "upstream says so", false) }
	again()
	return id, again
}

// startCardOn is the card asking to approve an agent on task id, filed under key.
func (f *hostFixture) startCardOn(t *testing.T, id int64, key string) attention.Ask {
	t.Helper()
	f.untypedTurn(t)
	args := apCall("host/host-bravo/claude", apRealRepo, key)
	args["task_id"] = id
	if held := f.callRaw(f.chief, agentDispatchTool, args); !strings.Contains(held, `"blanks":["approve"]`) {
		t.Fatalf("not an approval card: %s", held)
	}
	return f.newestCard(t)
}

// taskStartCard is an assignedTask and its startCardOn.
func (f *hostFixture) taskStartCard(t *testing.T, kind, key string) (int64, attention.Ask) {
	t.Helper()
	id, _ := f.assignedTask(t, kind)
	return id, f.startCardOn(t, id, key)
}

// chiefsTaskCard is the card the chief puts task id in front of its owner on.
func (f *hostFixture) chiefsTaskCard(t *testing.T, id int64) attention.Ask {
	t.Helper()
	if out := f.callRaw(f.chief, taskRouteAttentionTool, map[string]any{"task_id": id, "note": "n"}); toolRefused(out) {
		t.Fatal(out)
	}
	asks := f.asksAbout(t, id)
	if len(asks) != 1 {
		t.Fatalf("the task's cards: %+v", asks)
	}
	return asks[0]
}

// sweepOnce is the attention sweep's part in a start card and its task.
func (f *hostFixture) sweepOnce() {
	f.srv.expireAsks(context.Background())
	f.srv.withdrawLapsedHoldCards(context.Background())
	f.taskSweep()
	f.srv.returnLapsedStarts(context.Background())
}

func (f *hostFixture) owners() context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleAdmin, Via: authz.ViaSession})
}

// TestALapsedStartCardGivesItsTaskBack: nobody answered. The offer ends, nothing starts,
// and the task is on one ordinary card that stays, with no second notification.
func TestALapsedStartCardGivesItsTaskBack(t *testing.T) {
	f := newApprovalFixture(t)
	pushed := f.pushesSent()
	id, card := f.taskStartCard(t, noticeAssigned, "back-1")
	f.sweepOnce()
	if asks := f.asksAbout(t, id); len(asks) != 0 || f.askStatus(t, card.ID) != attention.Open {
		t.Fatalf("CONTROL: while the start card is open: it is %s, and %+v", f.askStatus(t, card.ID), asks)
	}
	first := pushed()
	f.ageHold(t, "back-1", "24 hours 1 minute")
	f.sweepOnce()
	f.sweepOnce()
	asks := f.asksAbout(t, id)
	if len(asks) != 1 || asks[0].Asker.AgentID != f.chief.ID || asks[0].ExpiresAt.Before(time.Now().AddDate(1, 0, 0)) ||
		!strings.HasPrefix(asks[0].Question, "Task #"+strconv.FormatInt(id, 10)+" needs you: Fix the gizmo") || !strings.Contains(asks[0].Question, startLapsedNote) {
		t.Fatalf("the task's cards: %+v, want one that stays", asks)
	}
	if st := f.askStatus(t, card.ID); st != attention.Cancelled {
		t.Errorf("the start card is %s", st)
	}
	if first != 1 || pushed() != 1 {
		t.Errorf("%d notifications, then %d; want the start card's one only", first, pushed())
	}
	if n := f.lapseNotes(t, card.ID); len(n) != 1 || !strings.Contains(n[0], "do not ask about it yourself") {
		t.Errorf("the chief's note: %q", n)
	}
	if len(f.m.spawnCalls()) != 0 || f.allReservations(t) != 0 {
		t.Error("something started")
	}
	// Dismissed, it is over.
	if _, err := f.srv.cancelAsk(attention.WithCancelActor(f.asOwner, attention.CancelledByOwner), asks[0].ID); err != nil {
		t.Fatal(err)
	}
	f.sweepOnce()
	if asks := f.asksAbout(t, id); len(asks) != 0 {
		t.Fatalf("a dismissed task came back: %+v", asks)
	}
}

// TestALateTapOnAStartCardGivesItsTaskBack: the tap that finds the offer over starts
// nothing, says the task comes back, and is not taken for the owner's dismissal.
func TestALateTapOnAStartCardGivesItsTaskBack(t *testing.T) {
	f := newApprovalFixture(t)
	id, card := f.taskStartCard(t, noticeAssigned, "late-1")
	f.ageHold(t, "late-1", "24 hours 1 minute")
	_, err := f.srv.answerAsk(f.owners(), card.ID, approveLabel)
	if err == nil || attentionErrText(err, attention.Ask{}) != "This request expired, so nothing was started. Its task comes back as a new card in a moment." {
		t.Fatalf("the late tap: %v", err)
	}
	f.sweepOnce()
	if asks := f.asksAbout(t, id); len(asks) != 1 {
		t.Fatalf("the task's cards: %+v", asks)
	}
	if len(f.m.spawnCalls()) != 0 || f.allReservations(t) != 0 {
		t.Error("something started")
	}
}

// TestAStartCardMissedWhileTheServerWasDown: the card itself expired before any sweep saw
// its hold lapse. The task still comes back.
func TestAStartCardMissedWhileTheServerWasDown(t *testing.T) {
	f := newApprovalFixture(t)
	id, card := f.taskStartCard(t, noticeAssigned, "down-1")
	f.ageHold(t, "down-1", "3 days")
	if _, err := f.pool.Exec(f.asOwner, `UPDATE attention_asks SET created_at = created_at - interval '3 days', expires_at = expires_at - interval '3 days' WHERE id = $1`, card.ID); err != nil {
		t.Fatal(err)
	}
	f.sweepOnce()
	if asks := f.asksAbout(t, id); len(asks) != 1 || f.askStatus(t, card.ID) != attention.Expired {
		t.Fatalf("the start card is %s, the task's cards: %+v", f.askStatus(t, card.ID), asks)
	}
}

// TestATaskThatNeedsNoStartCardBack: what the owner decided, and a task somebody has, or
// that nobody assigned, does not come back.
func TestATaskThatNeedsNoStartCardBack(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		do         func(t *testing.T, f *hostFixture, id int64, card attention.Ask) error
	}{
		{"the owner said no", noticeAssigned, func(t *testing.T, f *hostFixture, _ int64, card attention.Ask) error {
			f.tap(t, card.ID, card.Options[len(card.Options)-1], authz.ViaSession)
			return nil
		}},
		{"the owner dismissed the card", noticeAssigned, func(_ *testing.T, f *hostFixture, _ int64, card attention.Ask) error {
			_, err := f.srv.cancelAsk(attention.WithCancelActor(f.asOwner, attention.CancelledByOwner), card.ID)
			return err
		}},
		{"the task is dismissed", noticeAssigned, func(_ *testing.T, f *hostFixture, id int64, _ attention.Ask) error {
			return f.notes.SoftDelete(f.asOwner, id)
		}},
		{"an agent works it", noticeAssigned, func(_ *testing.T, f *hostFixture, id int64, _ attention.Ask) error {
			_, err := f.pool.Exec(f.asOwner, `UPDATE agents SET note_id = $1, status = 'running', kicked_off = true WHERE id = $2`, id, f.worker.ID)
			return err
		}},
		{"nobody assigned it", noticeUpdate, func(*testing.T, *hostFixture, int64, attention.Ask) error { return nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newApprovalFixture(t)
			id, card := f.taskStartCard(t, c.kind, "none-1")
			if err := c.do(t, f, id, card); err != nil {
				t.Fatal(err)
			}
			f.ageHold(t, "none-1", "24 hours 1 minute")
			f.sweepOnce()
			if asks := f.asksAbout(t, id); len(asks) != 0 {
				t.Fatalf("it came back: %+v", asks)
			}
		})
	}
}

// TestWithTheChiefOffALapsedStartCardIsMustersOwn: muster's start card, with no
// notification.
func TestWithTheChiefOffALapsedStartCardIsMustersOwn(t *testing.T) {
	f := newApprovalFixture(t)
	// Both before the first request: what it started may still read them.
	pushed := f.pushesSent()
	prefs := &memChiefPrefs{}
	f.srv.ext.ChiefPrefs = prefs
	id, _ := f.taskStartCard(t, noticeAssigned, "off-1")
	if err := prefs.SetEnabled(context.Background(), f.owner, false); err != nil {
		t.Fatal(err)
	}
	before := pushed()
	f.ageHold(t, "off-1", "24 hours 1 minute")
	f.sweepOnce()
	asks := f.asksAbout(t, id)
	if len(asks) != 1 || !asks[0].Asker.System || !asks[0].StaysOpen() || pushed() != before {
		t.Fatalf("%d notifications and the cards %+v", pushed()-before, asks)
	}
	if want := "Your chief asked to start an agent on this, and that request expired. Your chief is off, so nothing will route it: Start agent "; !strings.Contains(asks[0].Question, want) {
		t.Errorf("the card reads %q, want %q", asks[0].Question, want)
	}
}

// TestNobodyIsToldATaskComesBackThatDoesNot: whatever keeps the task from coming back, the
// chief is told to ask again and the owner's late tap promises no card, whether the sweep
// or that tap finds the request over. The first case is the control: it comes back, and
// both are told so.
func TestNobodyIsToldATaskComesBackThatDoesNot(t *testing.T) {
	exec := func(q string, args ...any) func(*testing.T, *hostFixture, int64) {
		return func(t *testing.T, f *hostFixture, id int64) {
			t.Helper()
			if _, err := f.pool.Exec(f.asOwner, q, append([]any{id}, args...)...); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name          string
		before, since func(t *testing.T, f *hostFixture, id int64)
		comes         bool
	}{
		{"nothing came of it", nil, nil, true},
		{"the owner dismissed its card before it was assigned again", func(t *testing.T, f *hostFixture, id int64) {
			card := f.chiefsTaskCard(t, id)
			if _, err := f.srv.cancelAsk(attention.WithCancelActor(f.owners(), attention.CancelledByOwner), card.ID); err != nil {
				t.Fatal(err)
			}
		}, nil, false},
		{"the owner answered about it since", nil, func(t *testing.T, f *hostFixture, id int64) {
			card := f.chiefsTaskCard(t, id)
			if _, err := f.srv.answerAsk(f.owners(), card.ID, "Leave it for now."); err != nil {
				t.Fatal(err)
			}
			f.srv.WaitForAttentionDeliveries()
		}, false},
		{"the owner said no to a newer request", nil, func(t *testing.T, f *hostFixture, id int64) {
			newer := f.startCardOn(t, id, "told-2")
			f.tap(t, newer.ID, newer.Options[len(newer.Options)-1], authz.ViaSession)
			f.srv.WaitForAttentionDeliveries()
		}, false},
		{"an agent had it since and is gone", nil, func(t *testing.T, f *hostFixture, id int64) {
			name := "gone" + strconv.FormatInt(time.Now().UnixNano(), 36)
			exec(`INSERT INTO agents (owner_id, note_id, name, namespace, hooks_token, status) VALUES ($2, $1, $3, $3, $3, 'stopped')`, f.owner, name)(t, f, id)
		}, false},
		{"the chief started an agent on it since", nil, func(t *testing.T, f *hostFixture, id int64) {
			exec(`INSERT INTO audit_log (user_id, action, object, detail) VALUES ($2, 'task.chief_dispatch_agent', 'note:' || $1::bigint, '{}')`, f.owner)(t, f, id)
		}, false},
		{"a machine ran it since and is done", nil, func(t *testing.T, f *hostFixture, id int64) {
			exec(`INSERT INTO host_dispatches (owner_id, host, runtime, repo, task_id, reservation_id, status, ended_at)
				VALUES ($2, 'host-bravo', 'claude', $3, $1, $4, 'ended', now())`, f.owner, apRealRepo, time.Now().UnixNano())(t, f, id)
		}, false},
		{"a session had it since and is done", nil, func(t *testing.T, f *hostFixture, id int64) {
			exec(`INSERT INTO session_routes (owner_id, route_id, task_id, target_kind, target_key, timeout_at, state, reply_body, answered_at, finished_at)
				VALUES ($2, $3, $1, 'mirror', 'tower-1', now(), 'relayed', 'Done.', now(), now())`, f.owner, plugins.NewRouteID())(t, f, id)
		}, false},
	} {
		for _, late := range []bool{false, true} {
			t.Run(c.name+map[bool]string{false: "/the sweep", true: "/a late tap"}[late], func(t *testing.T) {
				f := newApprovalFixture(t)
				id, again := f.assignedTask(t, noticeAssigned)
				if c.before != nil {
					c.before(t, f, id)
					again()
				}
				card := f.startCardOn(t, id, "told-1")
				if c.since != nil {
					c.since(t, f, id)
				}
				f.ageHold(t, "told-1", "24 hours 1 minute")
				if late {
					want := "This request expired; ask your chief again."
					if c.comes {
						want = "This request expired, so nothing was started. Its task comes back as a new card in a moment."
					}
					if _, err := f.srv.answerAsk(f.owners(), card.ID, approveLabel); err == nil || attentionErrText(err, attention.Ask{}) != want {
						t.Errorf("the owner reads %v, want %q", err, want)
					}
				}
				f.sweepOnce()
				f.sweepOnce()
				if asks := f.asksAbout(t, id); (len(asks) == 1) != c.comes || len(asks) > 1 {
					t.Errorf("the task's cards: %+v, want one: %v", asks, c.comes)
				}
				said := f.lapseNotes(t, card.ID)
				if len(said) != 1 || strings.Contains(said[0], "muster puts its task in front of your owner again; do not ask about it yourself.") != c.comes ||
					strings.Contains(said[0], "If your owner still wants it, ask them again, with a new request_key.") == c.comes {
					t.Errorf("the chief is told %q, want that it comes back: %v", said, c.comes)
				}
			})
		}
	}
}

// TestATaskComesBackWhenItsChiefIsNoLongerTheChief: another agent is the chief now, so the
// one that raised the request cannot take the answer: the task is on muster's own card, once.
func TestATaskComesBackWhenItsChiefIsNoLongerTheChief(t *testing.T) {
	f := newApprovalFixture(t)
	id, _ := f.taskStartCard(t, noticeAssigned, "was-1")
	if _, err := f.pool.Exec(f.asOwner, `UPDATE agents SET name = CASE id WHEN $1 THEN 'was-' || id ELSE name END,
		display_name = CASE id WHEN $1 THEN 'Was' ELSE 'Chief' END WHERE id IN ($1, $2)`, f.chief.ID, f.worker.ID); err != nil {
		t.Fatal(err)
	}
	f.ageHold(t, "was-1", "24 hours 1 minute")
	f.sweepOnce()
	f.sweepOnce()
	// The chief is on: no card of muster's may say it is off, the one that takes this
	// card's place when the task changes included.
	reads := func(want string) attention.Ask {
		t.Helper()
		asks := f.asksAbout(t, id)
		if len(asks) != 1 || !asks[0].Asker.System || !asks[0].StaysOpen() {
			t.Fatalf("the task's cards: %+v, want muster's own", asks)
		}
		if q := asks[0].Question; !strings.Contains(q, want) || strings.Contains(q, "chief is off") {
			t.Errorf("the card reads %q, want %q", q, want)
		}
		return asks[0]
	}
	card := reads("The chief you had then asked to start an agent on this, and that request expired. Your chief is not handling this one: Start agent ")
	body := "It is broken in another way."
	if _, err := f.notes.UpdateNote(f.asOwner, id, notes.NoteUpdate{Body: &body}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.srv.answerAsk(stepup.WithAuthTime(f.owners(), time.Now()), card.ID, ownerStartAgentOption); err == nil {
		t.Fatal("CONTROL: a card about the task as it was started it")
	}
	if c := reads("This task changed since you were first asked. Your chief is not handling this one: Start agent "); c.ID == card.ID {
		t.Error("CONTROL: the card was not replaced")
	}
}

// TestACardWithNoStartSaysWhetherTheChiefIsOff: for an owner who may not start an agent.
func TestACardWithNoStartSaysWhetherTheChiefIsOff(t *testing.T) {
	const rest = "it stays on your board, where one of your own sessions can pick it up. Dismiss closes this card."
	for off, want := range map[bool]string{
		true:  "Why. Your chief is off, so nothing will route it: " + rest,
		false: "Why. Your chief is not handling this one: " + rest,
	} {
		if got := ownerNoStartAddendum(ownerStartAddendumOf("Why.", off)); got != want {
			t.Errorf("chief off %v: %q, want %q", off, got, want)
		}
	}
}

// unfiledAsks refuses every new ask while down.
type unfiledAsks struct {
	attention.Store
	down bool
}

func (u *unfiledAsks) Create(ctx context.Context, n attention.New) (attention.Ask, error) {
	if u.down {
		return attention.Ask{}, errors.New("no room")
	}
	return u.Store.Create(ctx, n)
}

// TestATaskThatCannotComeBackIsTriedAgainLater: one failure, one line, not one a sweep; and
// the task comes back at the next try that works.
func TestATaskThatCannotComeBackIsTriedAgainLater(t *testing.T) {
	f := newApprovalFixture(t)
	store := &unfiledAsks{Store: f.srv.ext.Attention}
	f.srv.ext.Attention = store
	logs := &lockedBuffer{}
	f.srv.logger = log.New(logs, "", 0)
	var later atomic.Int64
	f.srv.now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	id, _ := f.taskStartCard(t, noticeAssigned, "retry-1")
	f.ageHold(t, "retry-1", "24 hours 1 minute")
	store.down = true
	for range 3 {
		f.sweepOnce()
	}
	for _, line := range []string{"task cards: task " + strconv.FormatInt(id, 10) + ", whose start card", "no room"} {
		if n := strings.Count(logs.String(), line); n != 1 {
			t.Errorf("%q is logged %d times in three sweeps, want once:\n%s", line, n, logs.String())
		}
	}
	waiting := func() (n int) {
		f.srv.startReturnNext.Range(func(any, any) bool { n++; return true })
		return n
	}
	if n := waiting(); n != 1 {
		t.Fatalf("CONTROL: %d tasks wait for another try, want this one", n)
	}
	// Finished meanwhile, the task is not listed any more, and nothing is kept of it.
	status := func(to string) {
		t.Helper()
		if _, err := f.pool.Exec(f.asOwner, `UPDATE notes SET status = $2 WHERE id = $1`, id, to); err != nil {
			t.Fatal(err)
		}
	}
	status(notes.StatusComplete)
	f.sweepOnce()
	if n := waiting(); n != 0 {
		t.Errorf("%d tasks are kept after the only one was finished", n)
	}
	status(notes.StatusOpen)
	f.sweepOnce()
	if n := waiting(); n != 1 {
		t.Fatalf("CONTROL: open again, %d tasks wait, want this one", n)
	}
	store.down = false
	later.Store(int64(11 * time.Minute))
	f.sweepOnce()
	if asks := f.asksAbout(t, id); len(asks) != 1 || waiting() != 0 {
		t.Fatalf("%d still wait, and the task's cards: %+v", waiting(), asks)
	}
}
