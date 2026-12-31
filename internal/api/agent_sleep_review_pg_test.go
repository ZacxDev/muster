package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/jobs"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/podstate"
	"github.com/ZacxDev/muster/internal/push"
)

// Sleeping agents, the second half (agent_sleep_pg_test.go has the fixture):
// what is refused, given up, taken back or carried over.

// TestAMessageRefusedForGoodIsSettled: a message the runtime will never take is
// said in its chat once, not sent again, and holds back nothing after it.
func TestAMessageRefusedForGoodIsSettled(t *testing.T) {
	for name, refusal := range map[string]*agents.RuntimeError{
		"invalid input": {Status: http.StatusBadRequest, Type: "invalid_input"},
		"bad request":   {Status: http.StatusBadRequest, Type: "bad_request"},
		"unauthorized":  {Status: http.StatusUnauthorized, Type: "unauthorized"},
	} {
		f := newSleepFixture(t)
		a := f.agent(t, 3*time.Hour, nil, "")
		f.srv.putToSleep(f.sys, a, "test")
		f.pod.err = refusal
		f.say(t, a, "poison")
		for range 3 {
			f.wake()
		}
		f.pod.err = nil
		if left, err := f.store.WaitingWakes(f.asOwner); err != nil || len(left) != 0 {
			t.Errorf("%s: the message still waits: %+v %v", name, left, err)
		}
		if !strings.Contains(f.lastReply(t, a), wakeRefusedText) {
			t.Errorf("%s: its chat does not say it was refused: %q", name, f.lastReply(t, a))
		}
		if rec := f.say(t, a, "next"); rec.Code != http.StatusNoContent {
			t.Errorf("%s: the next message: HTTP %d", name, rec.Code)
		}
		f.srv.WaitForWakeDeliveries()
		waitForWake(t, func() bool { return strings.Join(f.pod.sent(a.ID), ",") == "next" }, name+": the next message reached the agent")
	}
}

func waitForWake(t *testing.T, ok func() bool, what string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// TestAMessageIsNotTriedForEver: one the agent keeps refusing for now is tried
// for wakeSendWithin, then said not to have arrived.
func TestAMessageIsNotTriedForEver(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, a, "test")
	f.pod.err = &agents.RuntimeError{Status: http.StatusServiceUnavailable, Type: "not_ready"}
	f.say(t, a, "hello")
	f.wake()
	f.wake()
	if left, _ := f.store.WaitingWakes(f.asOwner); len(left) != 1 || left[0].Tries == 0 {
		t.Fatalf("control: the message does not wait: %+v", left)
	}
	f.exec(t, `UPDATE agent_wake_queue SET first_try=now()-make_interval(secs => $2) WHERE owner_id=$1`, f.owner, (wakeSendWithin + time.Minute).Seconds())
	f.wake()
	if left, _ := f.store.WaitingWakes(f.asOwner); len(left) != 0 {
		t.Fatalf("after %s it is still tried: %+v", wakeSendWithin, left)
	}
	if !strings.Contains(f.lastReply(t, a), wakeTooLongText) {
		t.Errorf("the chat does not say it did not arrive: %q", f.lastReply(t, a))
	}
}

// TestOneChatsMessageDoesNotHoldAnothers: order is kept inside a chat only.
func TestOneChatsMessageDoesNotHoldAnothers(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	one, err := f.store.CreateSession(f.asOwner, a.ID, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	two, err := f.store.CreateSession(f.asOwner, a.ID, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	f.srv.putToSleep(f.sys, a, "test")
	f.sayIn(t, a, one, "first")
	f.wake()
	f.wake()
	// Its first chat's next message is being handed over by a process that died.
	f.exec(t, `INSERT INTO agent_wake_queue (owner_id, kind, agent_id, message_id, session_id, dedupe, state, claimed_at)
		SELECT owner_id, 'message', agent_id, id, session_id, 'stuck', 'sending', now() FROM chat_messages WHERE agent_id=$1 AND content='first'`, a.ID)
	if awake, err := f.store.NoteMessage(f.asOwner, a.ID, two.ID); err != nil || !awake {
		t.Fatalf("a message in another chat must wait: %v %v", awake, err)
	}
	f.exec(t, `UPDATE agent_wake_queue SET state='waiting' WHERE dedupe='stuck'`)
	if awake, err := f.store.NoteMessage(f.asOwner, a.ID, one.ID); err != nil || awake {
		t.Fatalf("a message passes an older one of its own chat: %v %v", awake, err)
	}
	if awake, err := f.store.NoteMessage(f.asOwner, a.ID, two.ID); err != nil || !awake {
		t.Fatalf("a message waits for another chat's: %v %v", awake, err)
	}
}

// TestFilesOutsideTheVolumeAreBackBeforeTheMessage: what the container held is
// kept before the Stop, and is back when the message that woke it arrives. A
// restore that fails holds the message; after a while the agent goes on, and
// the chat says where the files are.
func TestFilesOutsideTheVolumeAreBackBeforeTheMessage(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.prov.in(a.ID, func(p *podFake) { p.outside = "a clone in /tmp" })
	if !f.srv.putToSleep(f.sys, a, "test") {
		t.Fatal("not asleep")
	}
	f.prov.in(a.ID, func(p *podFake) {
		if p.outside != "" || len(p.kept) != 1 {
			t.Fatalf("asleep, its files are %+v; want them kept on the volume", p)
		}
		p.restoreErr = errors.New("not now")
	})
	f.say(t, a, "go-on")
	f.wake()
	f.wake()
	if got := f.pod.sent(a.ID); len(got) != 0 {
		t.Fatalf("the message arrived before the files were back: %q", got)
	}
	f.prov.in(a.ID, func(p *podFake) { p.restoreErr = nil })
	f.wake()
	f.wake()
	f.prov.in(a.ID, func(p *podFake) {
		if p.outside != "a clone in /tmp" || len(p.kept) != 0 {
			t.Errorf("awake, its files are %+v; want them back", p)
		}
	})
	if got := f.pod.sent(a.ID); len(got) != 1 {
		t.Fatalf("sent %q, want the message once", got)
	}

	b := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, b, "test")
	f.prov.in(b.ID, func(p *podFake) { p.restoreErr = errors.New("never") })
	f.say(t, b, "hello")
	f.wake()
	f.wake()
	f.restoringFor(t, b, wakeRestoreWithin+podstate.RestoreTimeout)
	f.wake()
	f.wake()
	if got := f.pod.sent(b.ID); len(got) != 1 {
		t.Fatalf("an agent whose files cannot be put back never goes on: %q", got)
	}
	var said int
	if err := f.pool.QueryRow(f.sys, `SELECT count(*) FROM chat_messages WHERE agent_id=$1 AND content=$2`, b.ID, wakeKeptText).Scan(&said); err != nil || said != 1 {
		t.Errorf("the chat says %d times where the files are (%v), want once", said, err)
	}
}

// TestAPersonsStartOfASleepingAgentPutsItsFilesBack: Start on its menu is a wake
// too, and so is one after a Stop that ended its sleep.
func TestAPersonsStartOfASleepingAgentPutsItsFilesBack(t *testing.T) {
	for _, stoppedFirst := range []bool{false, true} {
		t.Run("stopped first "+strconv.FormatBool(stoppedFirst), func(t *testing.T) { startPutsFilesBack(t, stoppedFirst) })
	}
}

func startPutsFilesBack(t *testing.T, stoppedFirst bool) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.prov.in(a.ID, func(p *podFake) { p.outside = "notes" })
	f.srv.putToSleep(f.sys, a, "test")
	if stoppedFirst {
		f.stop(t, a)
	}
	if err := f.srv.runLifecycleStep(f.asOwner, a.ID, lifecycleStart); err != nil {
		t.Fatal(err)
	}
	if awake, _ := f.store.NoteMessage(f.asOwner, a.ID, 0); awake {
		t.Error("a message may reach the agent before its files are back")
	}
	f.wake()
	f.prov.in(a.ID, func(p *podFake) {
		if p.outside != "notes" {
			t.Errorf("after a person's Start its files are %+v", p)
		}
	})
	if got := f.get(t, a.ID); got.AwaitsWake() || got.Status != agents.StatusRunning {
		t.Errorf("after a person's Start the agent is %s, waking %v", got.Status, got.Waking())
	}
}

// TestAnAgentWhoseFilesCannotBeKeptIsNoCandidate: at the cap the next one makes
// room, and it is not asked again at every pass.
func TestAnAgentWhoseFilesCannotBeKeptIsNoCandidate(t *testing.T) {
	f := newSleepFixture(t)
	held := f.fill(t, 20*time.Minute, 10*time.Minute)
	f.prov.in(held[0].ID, func(p *podFake) { p.keepErr = errors.New("too much") })
	out := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "one more").ID})
	if !strings.Contains(out, `"agent_id"`) || f.get(t, held[0].ID).AsleepAt != nil || !f.get(t, held[1].ID).Asleep() {
		t.Fatalf("the start answered %s; want the second agent to have made room", out)
	}
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "and another").ID})
	f.prov.in(held[0].ID, func(p *podFake) {
		if p.asked != 1 {
			t.Errorf("an agent whose files could not be kept was asked %d times in a row, want once", p.asked)
		}
	})
}

// TestALeftoverProcessIsToldOnce: an agent only a leftover keeps awake is told
// to its chief after a day, once, and nothing is killed.
func TestALeftoverProcessIsToldOnce(t *testing.T) {
	f := newSleepFixture(t)
	told := func() (n int) {
		if err := f.pool.QueryRow(f.sys, `SELECT count(*) FROM chat_messages WHERE agent_id=$1 AND content LIKE '%a program it started is still running%make (9)%'`,
			f.chief.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	by := "dispatched_by=" + strconv.FormatInt(f.chief.ID, 10)
	left := func(p *podFake) { p.left = []podstate.Proc{{PID: 9, Comm: "make", Args: []string{"make", "SECRET=x"}}} }
	early, late := f.agent(t, 23*time.Hour, nil, by), f.agent(t, 25*time.Hour, nil, by)
	f.prov.in(early.ID, left)
	f.srv.putToSleep(f.sys, early, "test")
	if n := told(); n != 0 {
		t.Fatalf("told %d times before a day", n)
	}
	f.prov.in(late.ID, left)
	for range 2 {
		f.srv.putToSleep(f.sys, f.get(t, late.ID), "test")
	}
	if n := told(); n != 1 {
		t.Errorf("told %d times, want once", n)
	}
	var leak int
	if err := f.pool.QueryRow(f.sys, `SELECT count(*) FROM chat_messages WHERE agent_id=$1 AND content LIKE '%SECRET%'`, f.chief.ID).Scan(&leak); err != nil || leak != 0 {
		t.Errorf("the note shows the program's arguments (%v)", err)
	}
	if f.prov.count(&f.prov.stops, late.ID) != 0 || f.get(t, late.ID).AsleepAt != nil {
		t.Error("the agent was stopped")
	}
}

// TestAPersonsStopAlwaysWins: on a sleeping agent, on one whose wake waits for a
// slot, between a sleep's mark and its Stop, and while a wake starts it. Each
// ends stopped by a person: nothing starts it, and a message is refused.
func TestAPersonsStopAlwaysWins(t *testing.T) {
	f := newSleepFixture(t)
	check := func(name string, a agents.Agent) {
		t.Helper()
		starts := f.prov.count(&f.prov.starts, a.ID)
		for range 3 {
			f.wake()
		}
		got := f.get(t, a.ID)
		if got.Status != agents.StatusStopped || got.AsleepAt != nil || got.Waking() || f.prov.count(&f.prov.starts, a.ID) != starts {
			t.Errorf("%s: %s, asleep %v, waking %v, started again %v; want stopped by a person", name, got.Status, got.AsleepAt != nil,
				got.Waking(), f.prov.count(&f.prov.starts, a.ID) != starts)
		}
		if up := f.prov.upNow(a); up {
			t.Errorf("%s: its container runs", name)
		}
		if rec := f.say(t, a, "hello"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), AgentNotRunningNotice) {
			t.Errorf("%s: a message to it: HTTP %d %q, want 409 and that it is not running", name, rec.Code, rec.Body)
		}
	}

	asleep := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, asleep, "test")
	f.stop(t, asleep)
	check("asleep", asleep)

	waits := f.slot(t, 3*time.Hour)
	f.srv.putToSleep(f.sys, waits, "test")
	held := f.fill(t)
	f.say(t, waits, "wake-up")
	f.wake()
	f.stop(t, waits)
	if err := f.prov.Stop(f.sys, held[0].ID); err != nil { // a slot frees
		t.Fatal(err)
	}
	check("its wake waited for a slot", waits)

	falling := f.agent(t, 3*time.Hour, nil, "")
	f.srv.sleepMarked = func(a agents.Agent) { f.stop(t, a) }
	f.srv.putToSleep(f.sys, falling, "test")
	f.srv.sleepMarked = nil
	check("falling asleep", falling)

	// Its wake is wanted: nothing may start it while the Stop runs.
	waking := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, waking, "test")
	f.say(t, waking, "wake-up")
	f.prov.onStop = func(int64) {
		if f.get(t, waking.ID).Waking() {
			t.Error("a wake may start the agent while a person's Stop runs")
		}
	}
	f.stop(t, waking)
	f.prov.onStop = nil
	check("its wake was wanted", waking)

	// A sleep marks it while the Stop runs.
	marked := f.agent(t, 3*time.Hour, nil, "")
	f.prov.onStop = func(int64) {
		if ok, err := f.store.BeginSleep(f.asOwner, marked, "test", agentSleepQuiet, agentSleepClaimTTL); err != nil || !ok {
			t.Errorf("control: the sleep's mark: %v %v", ok, err)
		}
	}
	f.stop(t, marked)
	f.prov.onStop = nil
	check("marked during the Stop", marked)

	starting := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, starting, "test")
	f.prov.onStart = func(id int64) {
		f.prov.onStart = nil
		f.stop(t, starting)
	}
	f.say(t, starting, "wake-up")
	f.wake()
	check("its wake was starting it", starting)
}

func (p *sleepProv) upNow(a agents.Agent) bool {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	return p.up[a.Name]
}

// TestTheOwnerIsToldOncePerBusySpell: a card they dismiss does not come back
// until slots were free and are full again.
func TestTheOwnerIsToldOncePerBusySpell(t *testing.T) {
	f := newSleepFixture(t)
	a := f.slot(t, 3*time.Hour)
	f.srv.putToSleep(f.sys, a, "test")
	held := f.fill(t)
	raised := func() (n int) {
		if err := f.pool.QueryRow(f.sys, `SELECT count(*) FROM attention_asks WHERE owner_id=$1 AND chief_slots`, f.owner).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "waits").ID})
	card := f.cards(t)
	if len(card) != 1 {
		t.Fatalf("%d cards at the cap, want 1", len(card))
	}
	if _, err := f.srv.cancelAsk(f.asOwner, card[0].ID); err != nil {
		t.Fatal(err)
	}
	f.say(t, a, "wake-up") // waits for a slot too
	for range 3 {
		f.wake()
	}
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "waits too").ID})
	f.call(f.chief, chiefSlotsCardTool, map[string]any{})
	if n := raised(); n != 1 {
		t.Fatalf("a dismissed card came back while every slot was still busy: %d raised", n)
	}
	// Free, then full again: a new spell.
	f.exec(t, `DELETE FROM agent_wake_queue WHERE owner_id=$1 AND kind='dispatch'`, f.owner)
	f.stop(t, a)
	f.exec(t, `UPDATE agents SET status='stopped' WHERE id=$1`, held[0].ID)
	f.wake()
	f.exec(t, `UPDATE agents SET status='running' WHERE id=$1`, held[0].ID)
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "waits again").ID})
	if n := raised(); n != 2 {
		t.Errorf("a new busy spell: %d cards raised in all, want 2", n)
	}
}

// waitsOne has the chief ask for a start that must wait, and returns its row.
func (f *sleepFixture) waitsOne(t *testing.T) (notes.Note, agents.Waiting) {
	t.Helper()
	n := f.task(t, "waits for a slot")
	if out := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": n.ID}); !startWaitsText(out) {
		t.Fatalf("at the cap: %s", out)
	}
	list, err := f.store.WaitingWakes(f.asOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range list {
		if w.Kind == agents.WaitingDispatch {
			return n, w
		}
	}
	t.Fatal("nothing waits")
	return n, agents.Waiting{}
}

// TestAWaitingStartIsTakenBack: by the chief that asked for it, and by its
// owner on the page that shows it; by nobody else. It never starts then.
func TestAWaitingStartIsTakenBack(t *testing.T) {
	f := newSleepFixture(t)
	held := f.fill(t)
	starts := func(n notes.Note) int {
		list, err := f.srv.liveOnTask(f.asOwner, f.owner, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}

	one, _ := f.waitsOne(t)
	if out := f.call(f.chief, chiefSlotsCardTool, map[string]any{"withdraw": map[string]any{"task_id": one.ID + 1000}}); !strings.Contains(out, `"error"`) {
		t.Errorf("withdrawing a start nobody asked for: %s", out)
	}
	if out := f.call(f.chief, chiefSlotsCardTool, map[string]any{"withdraw": map[string]any{"task_id": one.ID}}); !strings.Contains(out, `"withdrawn":true`) {
		t.Fatalf("the chief takes its start back: %s", out)
	}

	two, row := f.waitsOne(t)
	card := f.srv.agentPageCard(f.asOwner, f.chief, nil)
	if len(card.WaitingStarts) != 1 || card.WaitingStarts[0].ID != row.ID || !strings.Contains(card.WaitingStarts[0].What, "#"+strconv.FormatInt(two.ID, 10)) {
		t.Fatalf("the chief's page shows %+v; want the start for task %d", card.WaitingStarts, two.ID)
	}
	if c := f.cards(t); len(c) != 1 || !strings.Contains(chiefSlotsCardHTML(f.srv.chiefSlotsViewFor(f.asOwner, c[0], chiefSlotsBackFeed)), "data-waiting-start-cancel") {
		t.Error("the slots card does not offer to cancel what waits")
	}
	cancel := func(ctx context.Context) int {
		req := httptest.NewRequest(http.MethodPost, "/agents/waiting-starts/"+strconv.FormatInt(row.ID, 10)+"/cancel",
			strings.NewReader(url.Values{"return": {"/agents/" + f.chief.Name}}.Encode())).WithContext(ctx)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("id", strconv.FormatInt(row.ID, 10))
		rec := httptest.NewRecorder()
		f.srv.handleWaitingStartCancel(rec, req)
		return rec.Code
	}
	if code := cancel(f.as(f.newMember(t))); code != http.StatusNotFound {
		t.Errorf("another person's Cancel: HTTP %d, want 404", code)
	}
	if code := cancel(f.asOwner); code != http.StatusSeeOther {
		t.Errorf("the owner's Cancel: HTTP %d, want 303", code)
	}
	if err := f.prov.Stop(f.sys, held[0].ID); err != nil {
		t.Fatal(err)
	}
	f.wake()
	f.wake()
	if starts(one)+starts(two) != 0 {
		t.Fatal("a start that was taken back was made")
	}
}

// TestAWaitingStartIsDroppedAfterFourHours: counted from when it was last asked
// for, so asking again keeps it.
func TestAWaitingStartIsDroppedAfterFourHours(t *testing.T) {
	f := newSleepFixture(t)
	f.fill(t)
	n, row := f.waitsOne(t)
	waits := func() bool {
		list, err := f.store.WaitingWakes(f.asOwner)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range list {
			if w.ID == row.ID {
				return true
			}
		}
		return false
	}
	old := func(d time.Duration) {
		f.exec(t, `UPDATE agent_wake_queue SET asked_at=now()-make_interval(secs => $2), created_at=now()-make_interval(secs => $2) WHERE id=$1`, row.ID, d.Seconds())
	}
	old(startWaitsFor - time.Minute)
	if f.wake(); !waits() {
		t.Fatal("dropped before its time")
	}
	old(startWaitsFor + time.Minute)
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": n.ID}) // asked for again
	if f.wake(); !waits() {
		t.Fatal("dropped though it was asked for again")
	}
	old(startWaitsFor + time.Minute)
	if f.wake(); waits() {
		t.Fatalf("still waiting after %s", startWaitsFor)
	}
}

// TestAWaitingStartReleasesNoGate: a gate put on the task while its start waits
// stays, whatever say-so the start carries.
func TestAWaitingStartReleasesNoGate(t *testing.T) {
	f := newSleepFixture(t)
	ctx := context.WithValue(f.asOwner, startRetryKey{}, &startRetry{so: saySo{msg: agents.ChatMessage{ID: 7, AgentID: f.chief.ID, TypedBy: f.owner, CreatedAt: time.Now()}}})
	if _, why := f.srv.dispatchTurnFor(ctx, f.chief); why != "" {
		t.Fatalf("control: the carried say-so does not count at all: %q", why)
	}
	n := f.task(t, "gated meanwhile", "gate:needs-owner")
	if rel, why := f.srv.verifyGateRelease(ctx, f.chief, n); rel != nil || why != chiefReleaseNoOwnerTurn {
		t.Fatalf("a start that waited may release a gate: %+v %q", rel, why)
	}
}

// TestACarriedSaySoEndsWithASignOut: signing out everywhere ends it.
func TestACarriedSaySoEndsWithASignOut(t *testing.T) {
	f := newSleepFixture(t)
	ctx := context.WithValue(f.asOwner, startRetryKey{}, &startRetry{so: saySo{msg: agents.ChatMessage{ID: 7, AgentID: f.chief.ID, TypedBy: f.owner,
		CreatedAt: time.Now().Add(-time.Minute)}}})
	if _, why := f.srv.dispatchTurnFor(ctx, f.chief); why != "" {
		t.Fatalf("control: refused before the sign-out: %q", why)
	}
	f.exec(t, `UPDATE users SET signed_out_at=now() WHERE id=$1`, f.owner)
	if _, why := f.srv.dispatchTurnFor(ctx, f.chief); why == "" {
		t.Error("a say-so given before its owner signed out everywhere still starts an agent")
	}
}

// TestAWakeIsGivenUpOncePerCause: the answer that asked for it does not ask
// again after it was given up, its owner is told once, and a new message does.
func TestAWakeIsGivenUpOncePerCause(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	ask, err := f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: attention.Asker{AgentID: a.ID, Label: a.Name}, Question: "Which one?"})
	if err != nil {
		t.Fatal(err)
	}
	f.srv.putToSleep(f.sys, a, "test")
	if _, err := f.srv.ext.Attention.Answer(f.asOwner, ask.ID, "the first"); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE attention_asks SET resolved_at=now()-interval '1 minute' WHERE id=$1`, ask.ID)
	f.prov.startErr = errors.New("no image")
	for range 40 {
		f.srv.deliverAnswer(f.sys, f.owner, ask.ID)
		f.wake()
		f.exec(t, `UPDATE agents SET wake_tried_at=now()-interval '1 hour' WHERE id=$1`, a.ID)
	}
	if got := f.prov.count(&f.prov.starts, a.ID); got != wakeMaxTries {
		t.Fatalf("one answer started the agent %d times in 40 passes, want %d", got, wakeMaxTries)
	}
	got, err := f.srv.ext.Attention.Get(f.asOwner, ask.ID)
	if err != nil || got.DeliveryDetail != deliveryWaitWakeFailed || deliveryWaitStuckText(got.DeliveryDetail, "it") == "" {
		t.Errorf("the answer's delivery says %q (%v), want why it waits", got.DeliveryDetail, err)
	}
	f.prov.startErr = nil
	f.say(t, a, "try-again")
	for range 3 {
		f.wake()
	}
	if st := f.get(t, a.ID); st.Status != agents.StatusRunning || st.WakeFailedAt != nil {
		t.Fatalf("a new message does not wake it again: %s", st.Status)
	}
}

// TestAWakesTriesComeFurtherApart: the pause before each start doubles.
func TestAWakesTriesComeFurtherApart(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, a, "test")
	f.prov.startErr = errors.New("no image")
	f.say(t, a, "hello")
	f.wake()
	f.exec(t, `UPDATE agents SET wake_tries=3, wake_tried_at=now()-interval '3 minutes', status='stopped', asleep_at=now() WHERE id=$1`, a.ID)
	before := f.prov.count(&f.prov.starts, a.ID)
	if f.wake(); f.prov.count(&f.prov.starts, a.ID) != before {
		t.Error("the fourth start came 3 minutes after the third, want 4")
	}
	f.exec(t, `UPDATE agents SET wake_tried_at=now()-interval '5 minutes' WHERE id=$1`, a.ID)
	if f.wake(); f.prov.count(&f.prov.starts, a.ID) != before+1 {
		t.Error("the fourth start did not come after 4 minutes")
	}
}

// TestAnOfficersInstanceNeverSleeps: the wake loop is what stops and starts it.
func TestAnOfficersInstanceNeverSleeps(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 9*24*time.Hour, nil, "")
	o := officers.Officer{ID: "example", Owner: f.owner, MaxInstances: 1}
	f.exec(t, `UPDATE agents SET name=$2 WHERE id=$1`, a.ID, o.InstanceName(1))
	f.srv.officerRT = &officerRuntime{reg: officers.NewRegistry([]officers.Officer{o})}
	if f.srv.officerKeyOf(f.get(t, a.ID)) == "" {
		t.Fatal("control: the row is not the officer's")
	}
	f.srv.AgentSleepPass(f.sys)
	if got := f.get(t, a.ID); got.AsleepAt != nil || got.Status != agents.StatusRunning {
		t.Error("an officer's instance was put to sleep")
	}
}

// TestAJobWakesItsAgent: a machine job queued on a sleeping agent waits, wakes
// it, and is not run on it before it is up.
func TestAJobWakesItsAgent(t *testing.T) {
	f := newSleepFixture(t)
	js := jobs.NewPG(f.pool)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, a, "test")
	f.srv.ext.Jobs = js
	j, _, err := js.Create(f.asOwner, jobs.NewJob{AgentID: a.ID, Agent: a.Name, Prompt: "x", TimeoutSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	f.srv.drainJobsOnce(a.ID)
	if got, err := js.Get(f.asOwner, j.ID); err != nil || got.Status != jobs.StatusQueued {
		t.Fatalf("the job on a sleeping agent is %s (%v), want queued", got.Status, err)
	}
	if !f.get(t, a.ID).Waking() {
		t.Fatal("the job did not ask for its agent")
	}
	f.srv.jobsStopping.Store(true) // the job's own run is another test's
	f.wake()
	f.wake()
	if got := f.get(t, a.ID); got.Status != agents.StatusRunning || got.AwaitsWake() {
		t.Fatalf("the job did not wake its agent: %s", got.Status)
	}
}

// TestTheMachineDoorHoldsAMessageForASleepingAgent: POST
// /api/agents/{name}/messages answers 202, and the agent gets it once awake.
func TestTheMachineDoorHoldsAMessageForASleepingAgent(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, a, "test")
	req := httptest.NewRequest(http.MethodPost, "/api/agents/"+a.Name+"/messages", strings.NewReader(`{"message":"from-a-script"}`)).WithContext(f.asOwner)
	req.SetPathValue("name", a.Name)
	rec := httptest.NewRecorder()
	f.srv.handleAPIAgentSendMessage(rec, req)
	var got struct {
		Waking bool `json:"waking"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusAccepted || !got.Waking {
		t.Fatalf("HTTP %d %s; want 202 and that it is waking", rec.Code, rec.Body)
	}
	if n := len(f.pod.sent(a.ID)); n != 0 {
		t.Fatal("it was sent to a sleeping agent")
	}
	f.wake()
	f.wake()
	if sent := f.pod.sent(a.ID); len(sent) != 1 || sent[0] != "from-a-script" {
		t.Fatalf("sent %q, want the message once", sent)
	}
}

// TestTheChatSocketHoldsAMessageForASleepingAgent: the page's socket keeps the
// message, says the agent is waking, and the agent gets it once awake.
func TestTheChatSocketHoldsAMessageForASleepingAgent(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, a, "test")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(f.asOwner)
		r.SetPathValue("name", a.Name)
		f.srv.handleAgentWS(w, r)
	}))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"message","text":"from-the-page"}`)); err != nil {
		t.Fatal(err)
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("the socket never said the agent is waking: %v", err)
		}
		if strings.Contains(string(data), AgentWakingNotice) {
			break
		}
	}
	f.wake()
	f.wake()
	if sent := f.pod.sent(a.ID); len(sent) != 1 || sent[0] != "from-the-page" {
		t.Fatalf("sent %q, want the message once", sent)
	}
}

// TestAKeptMessageIsWholeOrNotAtAll: the chat's row and the queue's are one
// transaction.
func TestAKeptMessageIsWholeOrNotAtAll(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	sess, err := f.store.LatestOrCreateSession(f.asOwner, a.ID, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	f.srv.putToSleep(f.sys, a, "test")
	f.srv.ext.Agents = noQueueStore{f.store}
	if held, err := f.srv.holdForWake(f.asOwner, a, sess, "half", f.owner); !held || err == nil {
		t.Fatalf("a message that could not be queued: held %v, %v; want the sender told", held, err)
	}
	var rows int
	if err := f.pool.QueryRow(f.sys, `SELECT count(*) FROM chat_messages WHERE agent_id=$1`, a.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("the chat shows a message nothing will send: %d rows (%v)", rows, err)
	}
}

type noQueueStore struct{ *agents.PGStore }

func (noQueueStore) EnqueueWake(context.Context, agents.Waiting) (bool, error) {
	return false, errors.New("the process died here")
}

// TestASlowStartDelaysNobodyElse: one owner's agent whose start hangs, and
// another agent wakes meanwhile.
func TestASlowStartDelaysNobodyElse(t *testing.T) {
	f := newSleepFixture(t)
	slow, quick := f.agent(t, 3*time.Hour, nil, ""), f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, slow, "test")
	f.srv.putToSleep(f.sys, quick, "test")
	hang := make(chan struct{})
	f.prov.onStart = func(id int64) {
		if id == slow.ID {
			<-hang
		}
	}
	f.say(t, slow, "one")
	f.say(t, quick, "two")
	pass := make(chan struct{})
	go func() { f.srv.AgentWakePass(f.sys); close(pass) }()
	select {
	case <-pass:
	case <-time.After(20 * time.Second):
		close(hang)
		t.Fatal("a pass waits for a start that hangs")
	}
	waitForWake(t, func() bool { return f.get(t, quick.ID).Status == agents.StatusRunning }, "the other agent woke while one start hung")
	close(hang)
	f.srv.WaitForWakeDeliveries()
}

// TestAMessageIsTriedAgainAfterAPause: each try waits longer than the one
// before, so two hours are not spent in ten minutes.
func TestAMessageIsTriedAgainAfterAPause(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, a, "test")
	f.pod.err = &agents.RuntimeError{Status: http.StatusServiceUnavailable, Type: "not_ready"}
	f.say(t, a, "hello")
	f.wake()
	tries := func() int {
		list, err := f.store.WaitingWakes(f.asOwner)
		if err != nil || len(list) != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		return list[0].Tries
	}
	f.wake()
	before := tries()
	if before == 0 {
		t.Fatal("control: it was not tried")
	}
	for range 5 {
		f.srv.AgentWakePass(f.sys)
		f.srv.WaitForWakeDeliveries()
	}
	if n := tries(); n != before {
		t.Errorf("tried %d more times at once", n-before)
	}
}

// TestALookupThatFailsIsTriedAgain: the agent's address could not be read for a
// moment, which is no refusal of the message.
func TestALookupThatFailsIsTriedAgain(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.srv.putToSleep(f.sys, a, "test")
	f.pod.err = &agentgateway.NotSent{Reason: agentgateway.UnsentUnresolved, Why: "the database did not answer"}
	f.say(t, a, "hello")
	f.wake()
	f.wake()
	f.pod.err = nil
	f.wake()
	if got := f.pod.sent(a.ID); len(got) != 1 {
		t.Fatalf("sent %q, want the message once the lookup works; its chat says %q", got, f.lastReply(t, a))
	}
}

// TestAnyStopBeforeTheFilesAreBackKeepsThem: muster's own stop of a waking agent
// (its task was completed) ends the wake; the next start, by anyone, puts its
// files back.
func TestAnyStopBeforeTheFilesAreBackKeepsThem(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	f.prov.in(a.ID, func(p *podFake) { p.outside = "notes" })
	f.srv.putToSleep(f.sys, a, "test")
	f.prov.in(a.ID, func(p *podFake) { p.restoreErr = errors.New("not yet") })
	f.say(t, a, "hello")
	f.wake()
	if err := f.prov.Stop(f.sys, a.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, a.ID); got.Waking() || got.Asleep() {
		t.Fatalf("control: the stop did not end the wake: %+v", got)
	}
	f.prov.in(a.ID, func(p *podFake) { p.restoreErr = nil })
	if err := f.prov.Start(f.sys, a.ID); err != nil {
		t.Fatal(err)
	}
	f.wake()
	f.prov.in(a.ID, func(p *podFake) {
		if p.outside != "notes" {
			t.Errorf("after the next start its files are %+v", p)
		}
	})
}

// TestTheChatSaysWhatARestoreCouldNotDo: files beside a newer version, and an
// archive set aside, are each said once and hold nothing back.
func TestTheChatSaysWhatARestoreCouldNotDo(t *testing.T) {
	for text, r := range map[string]podstate.Restored{wakeBesideText: {Beside: 2}, wakeKeptText: {Aside: 1},
		wakeOlderText + podstate.KeepDir + "/older-1-2x01234567.": {Older: []string{"older-1-2x01234567"}}} {
		f := newSleepFixture(t)
		a := f.agent(t, 3*time.Hour, nil, "")
		f.srv.putToSleep(f.sys, a, "test")
		f.prov.in(a.ID, func(p *podFake) { p.restored = r })
		f.say(t, a, "hello")
		for range 3 {
			f.wake()
		}
		var said int
		if err := f.pool.QueryRow(f.sys, `SELECT count(*) FROM chat_messages WHERE agent_id=$1 AND content=$2`, a.ID, text).Scan(&said); err != nil || said != 1 {
			t.Errorf("%+v is said %d times (%v), want once", r, said, err)
		}
		if got := f.pod.sent(a.ID); len(got) != 1 {
			t.Errorf("%+v: sent %q, want the message", r, got)
		}
	}
}

// TestFilesThatCannotBeKeptAreTold: the chief is told once, with the size and
// the folder, and whatever else it was told; the owner is not, on a phone or in
// a browser, though a start waits. A container that did not answer is no news.
func TestFilesThatCannotBeKeptAreTold(t *testing.T) {
	f := newSleepFixture(t)
	pushed := f.pushes()
	by := "dispatched_by=" + strconv.FormatInt(f.chief.ID, 10)
	a := f.agent(t, 25*time.Hour, nil, by)
	f.fill(t)
	f.waitsOne(t)
	left := func(p *podFake) { p.left = []podstate.Proc{{PID: 9, Comm: "make"}} }
	big := func(p *podFake) {
		p.left, p.outside, p.keepErr = nil, "work", &podstate.Refused{Why: "too much to keep", Files: 7, Bytes: 700 << 20, Folder: "/tmp/big"}
	}
	for range 2 {
		for _, set := range []func(*podFake){left, big} {
			f.prov.in(a.ID, set)
			f.srv.putToSleep(f.sys, f.get(t, a.ID), "test")
		}
	}
	if n, m := f.chatHas(t, f.chief, "700 MB, most of it in /tmp/big"), f.chatHas(t, f.chief, "is still running"); n != 1 || m != 1 {
		t.Errorf("the chief was told %d times of the files and %d times of the program, want once each", n, m)
	}
	mute := f.agent(t, 3*time.Hour, nil, by)
	f.prov.in(mute.ID, func(p *podFake) { p.outside, p.keepErr = "work", errors.New("no answer") })
	f.srv.putToSleep(f.sys, mute, "test")
	if f.get(t, mute.ID).UnkeptToldAt != nil {
		t.Error("a container that did not answer was told about")
	}
	if p := pushed(); len(p) != 0 {
		t.Errorf("the owner was pushed %+v", p)
	}
}

// TestANoticeThatWasNotWrittenIsNotCountedAsTold: the chief's chat could not be
// written; it is told at the next look.
func TestANoticeThatWasNotWrittenIsNotCountedAsTold(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "dispatched_by="+strconv.FormatInt(f.chief.ID, 10))
	f.prov.in(a.ID, func(p *podFake) { p.outside, p.keepErr = "work", &podstate.Refused{Why: "too much to keep"} })
	f.srv.ext.Agents = noChatStore{f.store}
	f.srv.putToSleep(f.sys, a, "test")
	f.srv.ext.Agents = f.store
	if f.get(t, a.ID).UnkeptToldAt != nil {
		t.Error("it is recorded as told")
	}
	f.srv.putToSleep(f.sys, f.get(t, a.ID), "test")
	if n := f.chatHas(t, f.chief, "too much to keep"); n != 1 {
		t.Errorf("then the chief was told %d times, want once", n)
	}
}

type noChatStore struct{ *agents.PGStore }

func (noChatStore) AddChatMessage(context.Context, agents.ChatMessage) (agents.ChatMessage, error) {
	return agents.ChatMessage{}, errors.New("the database did not answer")
}

// pushes records every push from now on, and returns what reads them.
func (f *sleepFixture) pushes() func() []push.Payload {
	cp := &capturePush{}
	f.srv.ext.Push = autoPush{cp}
	return func() []push.Payload {
		f.srv.WaitForPushes()
		cp.mu.Lock()
		defer cp.mu.Unlock()
		return append([]push.Payload(nil), cp.got...)
	}
}

// TestOnlyAPersonsLostMessageIsPushed: a wake that is given up is pushed once
// when it loses messages a person typed, and otherwise told to the chief only.
// The slots card is pushed to nobody.
func TestOnlyAPersonsLostMessageIsPushed(t *testing.T) {
	giveUp := func(f *sleepFixture, a agents.Agent) {
		f.prov.startErr = errors.New("no image")
		for range 3 * wakeMaxTries {
			f.wake()
			f.exec(t, `UPDATE agents SET wake_tried_at=now()-interval '1 hour' WHERE id=$1`, a.ID)
		}
		if f.get(t, a.ID).WakeFailedAt == nil {
			t.Fatal("control: it was not given up")
		}
	}
	for _, typed := range []bool{true, false} {
		f := newSleepFixture(t)
		pushed := f.pushes()
		a := f.agent(t, 3*time.Hour, nil, "dispatched_by="+strconv.FormatInt(f.chief.ID, 10))
		f.srv.putToSleep(f.sys, a, "test")
		by := int64(0) // the chief's, by task_forward
		if typed {
			by = f.owner
		}
		sess, err := f.store.LatestOrCreateSession(f.asOwner, a.ID, a.Name)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if held, err := f.srv.holdForWake(f.asOwner, a, sess, "hello", by); !held || err != nil {
				t.Fatal(held, err)
			}
		}
		giveUp(f, a)
		p := pushed()
		if typed && (len(p) != 1 || !strings.Contains(p[0].Title, "did not get your message")) || !typed && len(p) != 0 {
			t.Errorf("typed by a person %v: pushed %+v", typed, p)
		}
		if n := f.chatHas(t, f.chief, "could not be woken up"); n != 1 {
			t.Errorf("the chief was told %d times, want once", n)
		}
	}
	f := newSleepFixture(t)
	pushed := f.pushes()
	f.fill(t)
	f.waitsOne(t)
	if len(f.cards(t)) != 1 {
		t.Fatal("control: no slots card")
	}
	if p := pushed(); len(p) != 0 {
		t.Errorf("the slots card was pushed: %+v", p)
	}
}

// TestAllOfAStartsWaitForRoomIsBounded: however many times a slot is taken from
// it, a start waits roomWithin in all.
func TestAllOfAStartsWaitForRoomIsBounded(t *testing.T) {
	f := newSleepFixture(t)
	held := f.fill(t, 60*time.Minute, 50*time.Minute, 40*time.Minute, 30*time.Minute)
	b := f.srv.chiefBudgetNow(f.asOwner)
	hang := make(chan struct{})
	defer func() { close(hang); f.srv.WaitForWakeDeliveries() }()
	for _, a := range held[:4] {
		f.prov.in(a.ID, func(p *podFake) { p.look = hang })
	}
	start := time.Now()
	if f.srv.makeRoom(f.asOwner, f.owner, b, start.Add(200*time.Millisecond)) || time.Since(start) > 5*time.Second {
		t.Errorf("a call given 200 ms waited %s", time.Since(start))
	}
}

// TestASlowAgentDoesNotHoldUpRoom: agents are asked side by side; the longest
// idle that answers sleeps, exactly one does, and a tool call waits roomWithin at
// most.
func TestASlowAgentDoesNotHoldUpRoom(t *testing.T) {
	f := newSleepFixture(t)
	held := f.fill(t, 60*time.Minute, 50*time.Minute, 40*time.Minute, 30*time.Minute)
	hang := make(chan struct{})
	f.prov.in(held[0].ID, func(p *podFake) { p.look = hang })
	start := time.Now()
	out := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "one more").ID})
	if took := time.Since(start); took > roomWithin {
		t.Errorf("the call took %s", took)
	}
	if !strings.Contains(out, `"agent_id"`) {
		t.Errorf("the start answered %s", out)
	}
	close(hang)
	f.srv.WaitForWakeDeliveries()
	for i, want := range []bool{false, true, false, false} {
		got := f.get(t, held[i].ID)
		if got.Asleep() != want || !want && got.AsleepAt != nil {
			t.Errorf("agent %d: asleep %v, want %v (marked %v)", i, got.Asleep(), want, got.AsleepAt != nil)
		}
	}
}

// TestTheNextOneIsAskedOnceItIsLetGo: the longest idle answers first and cannot
// keep its files, while the next is still being looked at: that one makes room.
func TestTheNextOneIsAskedOnceItIsLetGo(t *testing.T) {
	f := newSleepFixture(t)
	held := f.fill(t, 60*time.Minute, 50*time.Minute)
	f.prov.in(held[0].ID, func(p *podFake) { p.keepErr = &podstate.Refused{Why: "too much to keep"} })
	slow := make(chan struct{})
	f.prov.in(held[1].ID, func(p *podFake) { p.look = slow })
	time.AfterFunc(300*time.Millisecond, func() { close(slow) })
	if !f.srv.makeRoom(f.asOwner, f.owner, f.srv.chiefBudgetNow(f.asOwner), time.Now().Add(roomWithin)) || !f.get(t, held[1].ID).Asleep() {
		t.Error("no room was made though the second agent is free")
	}
}

// TestRoomIsMadeOncePerOwner: two callers at once put one agent to sleep.
func TestRoomIsMadeOncePerOwner(t *testing.T) {
	f := newSleepFixture(t)
	held := f.fill(t, 60*time.Minute, 50*time.Minute)
	gate := make(chan struct{})
	for _, a := range held[:2] {
		f.prov.in(a.ID, func(p *podFake) { p.look = gate })
	}
	b := f.srv.chiefBudgetNow(f.asOwner)
	got := make(chan bool, 2)
	for range 2 {
		go func() { got <- f.srv.makeRoom(f.asOwner, f.owner, b, time.Now().Add(roomWithin)) }()
	}
	time.Sleep(200 * time.Millisecond)
	close(gate)
	if a, b := <-got, <-got; !a || !b {
		t.Errorf("made room: %v, %v", a, b)
	}
	f.srv.WaitForWakeDeliveries()
	if !f.get(t, held[0].ID).Asleep() || f.get(t, held[1].ID).AsleepAt != nil {
		t.Error("want the longest idle asleep and the other awake")
	}
}

// TestInterruptedSleepsAreSettledSideBySide: one whose instance does not answer
// holds up neither the pass nor another owner's.
func TestInterruptedSleepsAreSettledSideBySide(t *testing.T) {
	f := newSleepFixture(t)
	slow, quick := f.agent(t, 3*time.Hour, nil, ""), f.agent(t, 3*time.Hour, nil, "")
	hang := make(chan struct{})
	for _, a := range []agents.Agent{slow, quick} {
		f.exec(t, `UPDATE agents SET asleep_at=now() WHERE id=$1`, a.ID)
		f.prov.pmu.Lock()
		delete(f.prov.up, a.Name)
		f.prov.pmu.Unlock()
	}
	f.prov.onStop = func(id int64) {
		if id == slow.ID {
			<-hang
		}
	}
	pass := make(chan struct{})
	go func() { f.srv.startSleepPass(f.sys); close(pass) }()
	select {
	case <-pass:
	case <-time.After(20 * time.Second):
		close(hang)
		t.Fatal("the pass waits for an interrupted sleep that hangs")
	}
	waitForWake(t, func() bool { return f.get(t, quick.ID).Asleep() }, "the other one was settled")
	close(hang)
	f.srv.sleepWork.wg.Wait()
}

// TestAWaitingStartIsWithdrawnInOneWrite: one that is being made is not taken
// back, and stays as it was.
func TestAWaitingStartIsWithdrawnInOneWrite(t *testing.T) {
	f := newSleepFixture(t)
	f.fill(t)
	_, row := f.waitsOne(t)
	if ok, err := f.store.ClaimWaiting(f.asOwner, row.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := f.store.WithdrawWaiting(f.asOwner, row.ID, "x"); err != nil || ok {
		t.Fatalf("a start that is being made was taken back: %v %v", ok, err)
	}
	if f.srv.withdrawStart(f.asOwner, f.store, row.ID) {
		t.Fatal("a start that is being made was said to be taken back")
	}
	if err := f.store.ReturnWaiting(f.asOwner, row.ID); err != nil {
		t.Fatal(err)
	}
	if !f.srv.withdrawStart(f.asOwner, f.store, row.ID) {
		t.Fatal("a waiting start was not taken back")
	}
	var tries int
	var state string
	if err := f.pool.QueryRow(f.sys, `SELECT tries, state FROM agent_wake_queue WHERE id=$1`, row.ID).Scan(&tries, &state); err != nil || tries != 1 || state != "failed" {
		t.Errorf("the row is %s after %d claims (%v), want failed after the one above: the withdrawal claims nothing", state, tries, err)
	}
}

// TestKeyedWorkIsBounded: one at a time per key, and an owner never takes it all.
func TestKeyedWorkIsBounded(t *testing.T) {
	var k keyedWork
	for i := range keyedWorkPerOwner {
		if !k.enter("a"+strconv.Itoa(i), 1) {
			t.Fatalf("owner 1's work %d was refused", i)
		}
	}
	if k.enter("a9", 1) {
		t.Error("one owner may take more than its share")
	}
	if !k.enter("b", 2) || k.enter("b", 2) {
		t.Error("another owner's work: want once per key")
	}
	k.leave("b", 2)
	if !k.enter("b", 2) {
		t.Error("work that ended cannot be done again")
	}
}

// passStore counts the passes of the wake loop: each reads the wakes asked for
// once. read, when set, is the error of a read of one message.
type passStore struct {
	*agents.PGStore
	passes atomic.Int32
	read   error
	get    error
}

func (s *passStore) WakesWanted(ctx context.Context) ([]agents.Agent, error) {
	s.passes.Add(1)
	return s.PGStore.WakesWanted(ctx)
}

func (s *passStore) ChatMessage(ctx context.Context, id int64) (agents.ChatMessage, error) {
	if s.read != nil {
		return agents.ChatMessage{}, s.read
	}
	return s.PGStore.ChatMessage(ctx, id)
}

func (s *passStore) Get(ctx context.Context, id int64) (agents.Agent, error) {
	if s.get != nil {
		return agents.Agent{}, s.get
	}
	return s.PGStore.Get(ctx, id)
}

// TestAFullBudgetIsLookedAtOnceAnInterval: the loop itself, with a start that
// waits and no room to be made for it. One nudge is one pass; the next is the
// ticker's.
func TestAFullBudgetIsLookedAtOnceAnInterval(t *testing.T) {
	for name, set := range map[string]func(*sleepFixture, []agents.Agent){
		"every agent works": func(*sleepFixture, []agents.Agent) {},
		"sleeping is off":   func(f *sleepFixture, _ []agents.Agent) { f.srv.ext.AgentSleep = AgentSleepAfter{} },
		"idle agents that must stay awake": func(f *sleepFixture, held []agents.Agent) {
			for _, a := range held[:3] {
				f.idleAgain(t, a)
				f.prov.in(a.ID, func(p *podFake) { p.left = []podstate.Proc{{PID: 9, Comm: "make"}} })
			}
		},
		"an idle agent whose files cannot be kept": func(f *sleepFixture, held []agents.Agent) {
			f.idleAgain(t, held[0])
			f.prov.in(held[0].ID, func(p *podFake) { p.keepErr = &podstate.Refused{Why: "too much to keep"} })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSleepFixture(t)
			held := f.fill(t)
			f.waitsOne(t)
			set(f, held)
			st := &passStore{PGStore: f.store}
			f.srv.ext.Agents = st
			for len(f.srv.wakeNudge) > 0 { // left by the set-up
				<-f.srv.wakeNudge
			}
			ctx, cancel := context.WithCancel(context.Background())
			ended := make(chan struct{})
			go func() { f.srv.RunAgentSleep(ctx); close(ended) }()
			f.srv.nudgeWake()
			time.Sleep(1500 * time.Millisecond)
			n := st.passes.Load()
			cancel()
			<-ended
			f.srv.WaitForWakeDeliveries()
			if n != 1 {
				t.Errorf("%d passes in 1.5 s for one nudge, want 1 (the interval is %s)", n, AgentWakeInterval)
			}
		})
	}
}

// TestAStartWaitsThroughAReadThatFailed: only what is definitely gone ends it.
func TestAStartWaitsThroughAReadThatFailed(t *testing.T) {
	down := errors.New("the database did not answer")
	for name, tc := range map[string]struct {
		set  func(*passStore)
		ends bool
	}{
		"its message cannot be read": {set: func(s *passStore) { s.read = down }},
		"its chief cannot be read":   {set: func(s *passStore) { s.get = down }},
		"its message is gone":        {set: func(s *passStore) { s.read = pgx.ErrNoRows }, ends: true},
		"its chief is gone":          {set: func(s *passStore) { s.get = pgx.ErrNoRows }, ends: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSleepFixture(t)
			held := f.fill(t)
			_, row := f.waitsOne(t)
			f.exec(t, `UPDATE agent_wake_queue SET payload=payload || '{"owner_message": 7}' WHERE id=$1`, row.ID)
			if err := f.prov.Stop(f.sys, held[0].ID); err != nil { // a slot is free
				t.Fatal(err)
			}
			st := &passStore{PGStore: f.store}
			tc.set(st)
			f.srv.ext.Agents = st
			f.wake()
			f.srv.ext.Agents = f.store
			var state string
			if err := f.pool.QueryRow(f.sys, `SELECT state FROM agent_wake_queue WHERE id=$1`, row.ID).Scan(&state); err != nil {
				t.Fatal(err)
			}
			if want := map[bool]string{true: "failed", false: "waiting"}[tc.ends]; state != want {
				t.Errorf("the start is %s, want %s", state, want)
			}
		})
	}
}

// flakyDispatch is the chief's ledger whose reservations fail with err while it
// is set.
type flakyDispatch struct {
	*plugins.PGStore
	err error
}

func (d *flakyDispatch) ReserveChiefDispatch(ctx context.Context, object string, detail map[string]any, check func() error) (plugins.ChiefDispatch, error) {
	if d.err != nil {
		return plugins.ChiefDispatch{}, d.err
	}
	return d.PGStore.ReserveChiefDispatch(ctx, object, detail, check)
}

// flakyAnswers is the attention store whose answers cannot be read while err is
// set.
type flakyAnswers struct {
	attention.Store
	err error
}

func (s *flakyAnswers) AnswersForTask(ctx context.Context, task int64) ([]attention.Ask, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.Store.AnswersForTask(ctx, task)
}

// TestAStartWaitsThroughAFailureInsideTheCall: the retried agent_dispatch could
// not reserve, or read, just then. The start waits on, and is made once it can.
func TestAStartWaitsThroughAFailureInsideTheCall(t *testing.T) {
	down := errors.New("the database did not answer")
	busy := plugins.ErrChiefDispatchBusy
	if !reservationBusy(busy) {
		t.Fatal("control: that is not how a busy reservation reads")
	}
	for name, set := range map[string]func(*flakyDispatch, *flakyAnswers, error){
		"the reservation fails":      func(d *flakyDispatch, _ *flakyAnswers, on error) { d.err = on },
		"the reservation is busy":    func(d *flakyDispatch, _ *flakyAnswers, on error) { d.err = map[bool]error{true: busy}[on != nil] },
		"the answers cannot be read": func(_ *flakyDispatch, a *flakyAnswers, on error) { a.err = on },
	} {
		t.Run(name, func(t *testing.T) {
			f := newSleepFixture(t)
			held := f.fill(t)
			n, row := f.waitsOne(t)
			if err := f.prov.Stop(f.sys, held[0].ID); err != nil {
				t.Fatal(err)
			}
			d, a := &flakyDispatch{PGStore: f.plugins}, &flakyAnswers{Store: f.srv.ext.Attention}
			f.srv.ext.ChiefDispatch, f.srv.ext.Attention = d, a
			set(d, a, down)
			f.wake()
			var state string
			if err := f.pool.QueryRow(f.sys, `SELECT state FROM agent_wake_queue WHERE id=$1`, row.ID).Scan(&state); err != nil || state != "waiting" {
				t.Fatalf("the start is %s (%v), want waiting", state, err)
			}
			set(d, a, nil)
			f.wake()
			if on, err := f.srv.liveOnTask(f.asOwner, f.owner, n.ID); err != nil || len(on) != 1 {
				t.Errorf("then %d agents are on its task (%v), want 1", len(on), err)
			}
		})
	}
}

// TestOneStartThatCannotBeReadHoldsUpNoOther: of the same owner, in the same
// pass.
func TestOneStartThatCannotBeReadHoldsUpNoOther(t *testing.T) {
	f := newSleepFixture(t)
	held := f.fill(t)
	_, row := f.waitsOne(t)
	f.exec(t, `UPDATE agent_wake_queue SET payload=payload || '{"owner_message": 7}' WHERE id=$1`, row.ID)
	n := f.task(t, "the next one")
	if out := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": n.ID}); !startWaitsText(out) {
		t.Fatal(out)
	}
	if err := f.prov.Stop(f.sys, held[0].ID); err != nil {
		t.Fatal(err)
	}
	f.srv.ext.Agents = &passStore{PGStore: f.store, read: errors.New("the database did not answer")}
	f.wake()
	if on, err := f.srv.liveOnTask(f.asOwner, f.owner, n.ID); err != nil || len(on) != 1 {
		t.Errorf("%d agents are on the next one's task (%v), want 1", len(on), err)
	}
}
