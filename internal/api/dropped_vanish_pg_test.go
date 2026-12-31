package api

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
)

// THE WAYS A DROPPED MESSAGE COULD STILL VANISH (dropped_messages.go), each closed: each
// test down to inTurn was red before its fix; the ones after it pin what the fixes added. Every name and text is invented.

// turnsAbout is how many of the chief's turns carried message id.
func (f *judgeFixture) turnsAbout(id int64) (n int) {
	f.turns.mu.Lock()
	defer f.turns.mu.Unlock()
	for _, sent := range f.turns.sent {
		if strings.Contains(sent, "message_id "+strconv.FormatInt(id, 10)+",") {
			n++
		}
	}
	return n
}

func (f *judgeFixture) sql(t *testing.T, q string, args ...any) {
	t.Helper()
	if tag, err := f.pool.Exec(authz.System(context.Background()), q, args...); err != nil || tag.RowsAffected() == 0 {
		t.Fatalf("%s: %v %v", q, tag, err)
	}
}

// want fails unless message id had turns turns and asks asks.
func (f *judgeFixture) want(t *testing.T, when string, id int64, turns, asks int) {
	t.Helper()
	if n, a := f.turnsAbout(id), f.messageAsks(t, id); n != turns || a != asks {
		t.Fatalf("%s: %d turn(s) and %d ask(s), want %d and %d", when, n, a, turns, asks)
	}
}

// about is the question of the one open ask about message id.
func (f *judgeFixture) about(t *testing.T, id int64) string {
	t.Helper()
	open, err := f.srv.ext.Attention.Open(f.asOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range open {
		if a.PluginMessageID == id {
			return a.Question
		}
	}
	t.Fatalf("no open ask about message %d", id)
	return ""
}

// aged makes message id's delivery, and the trail's own rows aside, a day and an hour old.
func (f *judgeFixture) aged(t *testing.T, id int64) {
	t.Helper()
	f.sql(t, `UPDATE plugin_messages SET last_attempt_at = last_attempt_at - interval '25 hours', delivered_at = delivered_at - interval '25 hours' WHERE id = $1`, id)
}

// TestAHandedBackMessageIsTriedUntilTheChiefTakesIt: its chief was busy in the pass that
// handed it back, and nothing else starts the queue.
func TestAHandedBackMessageIsTriedUntilTheChiefTakesIt(t *testing.T) {
	f := newJudgeFixture(t)
	id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	if won, err := f.srv.ext.Agents.ClaimKickoff(f.asOwner, f.chief.ID, "somebody", time.Hour); !won || err != nil {
		t.Fatal(won, err)
	}
	f.dropLater(t, 2)
	if m := f.messageRow(t, id); m.Status != plugins.StatusQueued {
		t.Fatalf("fixture: %s", m.Status)
	}
	f.dropLater(t, 2)
	f.want(t, "with the chief busy", id, 1, 0)
	if err := f.srv.ext.Agents.ReleaseKickoffClaim(f.asOwner, f.chief.ID, "somebody"); err != nil {
		t.Fatal(err)
	}
	f.dropLater(t, 2)
	f.want(t, "with the chief free", id, 2, 0)
}

// TestADroppedMessageOutlastsAFullListOfAsks: its owner's open asks are at the cap for more
// than a day. It is asked about once there is room, handed back before or not, and the
// wait is logged once a pass.
func TestADroppedMessageOutlastsAFullListOfAsks(t *testing.T) {
	for _, refused := range []bool{false, true} {
		f := newJudgeFixture(t)
		logs := &lockedBuffer{}
		f.srv.logger.SetOutput(logs)
		id, id2, turns := f.delivered(t), f.delivered(t), 1
		if refused {
			turns = 0
			f.sql(t, `UPDATE plugin_messages SET status = 'refused' WHERE id = ANY($1)`, []int64{id, id2})
		} else {
			f.dropLater(t, 2)
		}
		var filler []int64
		for i := range attention.MaxOpenPerOwner {
			a, err := f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: attention.Asker{System: true, Label: "muster"}, Question: "Filler " + strconv.Itoa(i)})
			if err != nil {
				t.Fatal(err)
			}
			filler = append(filler, a.ID)
		}
		if _, err := logs.Write([]byte("MARK\n")); err != nil {
			t.Fatal(err)
		}
		f.dropLater(t, 2)
		f.want(t, "with no room", id, turns, 0)
		_, logged, _ := strings.Cut(logs.String(), "MARK\n")
		if n := strings.Count(logged, "owner "+strconv.FormatInt(f.owner, 10)+": 2 message(s) the chief did not deal with wait for an ask"); n != 1 {
			t.Errorf("the wait is logged %d time(s):\n%s", n, logged)
		}
		// Six days pass, twice: longer than a record of the wait lasts.
		for range 2 {
			f.aged(t, id)
			f.aged(t, id2)
			dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE audit_log SET at = at - interval '6 days' WHERE user_id = $1`, f.owner)
			f.dropLater(t, 2)
		}
		for _, a := range filler {
			if _, err := f.srv.ext.Attention.Cancel(f.asOwner, a); err != nil {
				t.Fatal(err)
			}
		}
		f.dropLater(t, 2)
		f.want(t, "days later, with room", id, turns, 1)
		f.want(t, "days later, with room", id2, turns, 1)
	}
}

// TestOneOwnersDropsNeverHideAnothers: the read's bound is each owner's.
func TestOneOwnersDropsNeverHideAnothers(t *testing.T) {
	f, g := newJudgeFixture(t), newJudgeFixture(t)
	first, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	f.chat(t, map[string]any{"body": dropText}, nil)
	other, _, _ := g.chat(t, map[string]any{"body": dropText}, nil)
	due, err := f.plugins.DroppedMessages(context.Background(), time.Now().Add(2*time.Minute), 1)
	if err != nil {
		t.Fatal(err)
	}
	per := map[int64][]int64{}
	for _, d := range due {
		per[d.OwnerID] = append(per[d.OwnerID], d.ID)
	}
	if !slices.Equal(per[f.owner], []int64{first}) || !slices.Equal(per[g.owner], []int64{other}) {
		t.Fatalf("read %v and %v, want the oldest of each", per[f.owner], per[g.owner])
	}
}

// TestAMessageOutlivesTheChiefThatDroppedIt: the chief's row is gone (it was replaced), and
// with it the message's agent.
func TestAMessageOutlivesTheChiefThatDroppedIt(t *testing.T) {
	f := newJudgeFixture(t)
	id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	f.sql(t, `DELETE FROM agents WHERE id = $1`, f.chief.ID)
	if m := f.messageRow(t, id); m.AgentID != nil || m.Status != plugins.StatusDelivered {
		t.Fatalf("fixture: %+v", m)
	}
	f.dropLater(t, 2)
	f.want(t, "with no chief at all", id, 1, 1)
}

// TestADeliveryItsServerDiedInIsRecovered: a message left mid-delivery is settled as cut
// off, and is then like any other, once no delivery can still be running: not while its
// chief's session is claimed, nor while a turn could last. Its chief's row may be gone.
func TestADeliveryItsServerDiedInIsRecovered(t *testing.T) {
	for _, gone := range []bool{false, true} {
		f := newJudgeFixture(t)
		id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
		f.sql(t, `UPDATE plugin_messages SET status = 'delivering', delivered_at = NULL, last_attempt_at = now() - interval '20 minutes' WHERE id = $1`, id)
		if won, err := f.srv.ext.Agents.ClaimKickoff(f.asOwner, f.chief.ID, "the dead server", time.Hour); !won || err != nil {
			t.Fatal(won, err)
		}
		status := func() plugins.Status { return f.messageRow(t, id).Status }
		f.dropLater(t, 60)
		if st := status(); st != plugins.StatusDelivering {
			t.Fatalf("settled %s while the chief's session was claimed", st)
		}
		if err := f.srv.ext.Agents.ReleaseKickoffClaim(f.asOwner, f.chief.ID, "the dead server"); err != nil {
			t.Fatal(err)
		}
		if gone {
			f.sql(t, `DELETE FROM agents WHERE id = $1`, f.chief.ID)
		}
		f.dropLater(t, 0)
		if st := status(); st != plugins.StatusDelivering {
			t.Fatalf("settled %s twenty minutes in, when the turn may be running", st)
		}
		f.dropLater(t, 60)
		if gone {
			f.want(t, "with its chief gone", id, 1, 1)
		} else {
			f.want(t, "once nothing runs", id, 2, 0)
		}
	}
}

// TestOnlyAQuestionAboutTheMessageCounts: a question that names no message may be about
// anything, and a chief may not name a message it was not given.
func TestOnlyAQuestionAboutTheMessageCounts(t *testing.T) {
	ask := map[string]map[string]any{
		askOwnerTool:     {"question": "Is the older one done?", "options": []map[string]any{{"label": "Yes"}}},
		attentionAskTool: {"question": "Is the older one done?", "headline": "The older one"},
	}
	for tool, args := range ask {
		for _, named := range []bool{false, true} {
			f := newJudgeFixture(t)
			other, _, _ := f.chat(t, map[string]any{"body": msgText}, func(id int64) string {
				return f.call(f.chief, pluginMessageSettleToolName, map[string]any{"message_id": id, "reason": "Only a thank-you."})
			})
			id, _, out := f.chat(t, map[string]any{"body": dropText}, func(id int64) string {
				if named {
					args["message_id"] = id
				} else {
					delete(args, "message_id")
				}
				return f.call(f.chief, tool, args)
			})
			if isToolErr(out) {
				t.Fatalf("%s: %s", tool, out)
			}
			f.dropLater(t, 2)
			want := 2
			if named {
				want = 1
			}
			f.want(t, tool+" naming it: "+strconv.FormatBool(named), id, want, 0)
			args["message_id"] = other + 1_000_000
			if out := f.call(f.chief, tool, args); !isToolErr(out) {
				t.Errorf("%s about a message it never had: %s", tool, out)
			}
		}
	}
}

// TestARouteCountsOnlyWhileItAnswers: a route that ended answers a message only when it
// ended the matter, or while the chief still has its hand-back.
func TestARouteCountsOnlyWhileItAnswers(t *testing.T) {
	const ended = `UPDATE session_routes SET finished_at = now() - interval '1 hour', error = 'gone', state = `
	for name, c := range map[string]struct {
		in      map[string]any
		sql     string
		dropped bool
	}{
		"open":                             {nil, ``, false},
		"failed an hour ago":               {nil, ended + `'failed'`, true},
		"timed out an hour ago":            {nil, ended + `'timed_out'`, true},
		"failed, its hand-back still owed": {nil, ended + `'failed', handback = 'the window closed'`, false},
		"failed just now":                  {nil, `UPDATE session_routes SET state = 'failed', error = 'gone', finished_at = now()`, false},
		"a heads-up, relayed":              {nil, ended + `'relayed', one_way = true, heads_up = true, reply_body = 'Noted.', answered_at = now() - interval '1 hour'`, true},
		"one way, nobody to answer":        {map[string]any{"no_reply": true}, ended + `'relayed', one_way = true, reply_body = 'Noted.', answered_at = now() - interval '1 hour'`, false},
		"its owner answered":               {nil, ended + `'owner_answered', owner_replied_at = now()`, false},
	} {
		f := newJudgeFixture(t)
		f.chiefJudges(t, f.p.ID, true)
		in := map[string]any{"body": msgText}
		for k, v := range c.in {
			in[k] = v
		}
		id, _, out := f.chat(t, in, func(id int64) string { return f.judgeMessage(id, routeSID, msgWhy) })
		if toolRefused(out) {
			t.Fatalf("%s: %s", name, out)
		}
		if c.sql != "" {
			f.sql(t, c.sql+` WHERE plugin_message_id = $1`, id)
		}
		f.dropLater(t, 2)
		if got := f.turnsAbout(id) == 2; got != c.dropped {
			t.Errorf("%s: handed back %v, want %v", name, got, c.dropped)
		}
	}
}

// TestARouteThatFailedLateIsStillFound: the day runs from the route's end too.
func TestARouteThatFailedLateIsStillFound(t *testing.T) {
	f := newJudgeFixture(t)
	f.chiefJudges(t, f.p.ID, true)
	id, _, _ := f.chat(t, map[string]any{"body": msgText}, func(id int64) string { return f.judgeMessage(id, routeSID, msgWhy) })
	f.aged(t, id)
	f.dropLater(t, 20)
	f.want(t, "with the route open", id, 1, 0)
	f.sql(t, `UPDATE session_routes SET state = 'timed_out', error = 'gone', finished_at = now() WHERE plugin_message_id = $1`, id)
	f.dropLater(t, 20)
	f.want(t, "with the route over", id, 2, 0)
}

// TestAStaleListRaisesNothing: the chief settles the message after the sweep read its list.
func TestAStaleListRaisesNothing(t *testing.T) {
	f := newJudgeFixture(t)
	id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	f.dropLater(t, 2)
	asOf := time.Now().Add(2 * time.Minute)
	due, err := f.plugins.DroppedMessages(context.Background(), asOf, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if out := f.call(f.chief, pluginMessageSettleToolName, map[string]any{"message_id": id, "reason": "Only a thank-you."}); isToolErr(out) {
		t.Fatal(out)
	}
	at := slices.IndexFunc(due, func(d plugins.DroppedMessage) bool { return d.ID == id })
	if at < 0 {
		t.Fatal("fixture: not dropped")
	}
	f.srv.endDroppedMessage(f.asOwner, due[at])
	f.want(t, "settled since the list was read", id, 2, 0)
}

// TestATurnThatDidSomethingIsNotRunTwice: the chief commented on a task in the message's
// turn, naming no message. Its owner is told, and the message is not given to it again,
// whether the turn ended or was cut off.
func TestATurnThatDidSomethingIsNotRunTwice(t *testing.T) {
	for _, cut := range []bool{false, true} {
		f := newJudgeFixture(t)
		if cut {
			f.turnErr = errors.New("cut off")
		}
		n := f.task(t, "Tidy the shed")
		id, _, out := f.chat(t, map[string]any{"body": dropText}, func(int64) string {
			return f.call(f.chief, taskCommentTool, map[string]any{"id": n.ID, "body": "Asked about the key."})
		})
		if isToolErr(out) {
			t.Fatal(out)
		}
		// A server whose list is from before the comment.
		if ok, err := f.plugins.HandBackDropped(f.asOwner, id, time.Now().Add(6*time.Minute)); ok || err != nil {
			t.Fatalf("the store handed it back: %v %v", ok, err)
		}
		f.dropLater(t, 6)
		f.want(t, "after a turn that commented", id, 1, 1)
		if q := f.about(t, id); !strings.Contains(q, "did do something else in that turn") {
			t.Errorf("the ask:\n%s", q)
		}
	}
}

// onHost makes the chief one that runs on a machine, in a window whose state is st.
func (f *judgeFixture) onHost(t *testing.T, st func() mirror.AgentState) {
	t.Helper()
	f.sql(t, `UPDATE agents SET runs_on_host = 'tower', namespace = '', kind = 'gateway', cc_account = '', worker_pool = '' WHERE id = $1`, f.chief.ID)
	h := chiefpref.NewMemHost()
	rec, err := h.BeginChiefSpawn(f.asOwner, f.owner, "tower", "")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := h.RecordChiefSpawnWindow(f.asOwner, f.owner, rec.SpawnID, "tower", "@9", hostWinSID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if f.srv.ext.ChiefPrefs == nil {
		f.srv.ext.ChiefPrefs = &memChiefPrefs{}
	}
	f.srv.ext.ChiefHost, f.srv.ext.Mirror = h, windowMirror{f.srv.ext.Mirror, st}
}

const hostWinSID = "7c1f0a52-6a57-4c0e-9f39-2f1f0a7d9e11"

type windowMirror struct {
	Mirror
	state func() mirror.AgentState
}

func (m windowMirror) AgentState(context.Context, string, string, string) mirror.AgentState {
	return m.state()
}

// TestAWindowAtWorkIsNeverHandedAnother: a machine's chief seen at work for hours has not
// finished its turn. After half a day its owner is told; idle, or out of sight, the
// message is handed back.
func TestAWindowAtWorkIsNeverHandedAnother(t *testing.T) {
	f := newJudgeFixture(t)
	st := mirror.AgentState{Status: mirror.StatusBusy, Session: hostWinSID, Since: 5}
	f.onHost(t, func() mirror.AgentState { return st })
	id := f.delivered(t)
	f.dropLater(t, 200)
	if m := f.messageRow(t, id); m.Status != plugins.StatusDelivered || f.messageAsks(t, id) != 0 {
		t.Fatalf("at work for hours: %s, %d ask(s)", m.Status, f.messageAsks(t, id))
	}
	st = mirror.AgentState{Status: mirror.StatusIdle, Session: hostWinSID, Since: 6}
	f.dropLater(t, 2)
	if m := f.messageRow(t, id); m.Status != plugins.StatusQueued {
		t.Fatalf("idle: %s, want it handed back", m.Status)
	}
	st = mirror.AgentState{Status: mirror.StatusBusy, Session: hostWinSID, Since: 7}
	id = f.delivered(t)
	f.dropLater(t, 13*60)
	f.want(t, "at work for half a day", id, 0, 1)
	st = mirror.AgentState{Unknown: mirror.ErrHostOffline}
	id = f.delivered(t)
	f.dropLater(t, 20)
	if m := f.messageRow(t, id); m.Status != plugins.StatusDelivered {
		t.Fatalf("out of sight for twenty minutes: %s", m.Status)
	}
	f.dropLater(t, 40)
	if m := f.messageRow(t, id); m.Status != plugins.StatusQueued {
		t.Fatalf("out of sight for forty minutes: %s", m.Status)
	}
}

// delivered is a message that arrived three weeks ago and was delivered now, with no turn
// run for it: as one pasted into a chief's window is.
func (f *judgeFixture) delivered(t *testing.T) (id int64) {
	t.Helper()
	if err := f.pool.QueryRow(f.asOwner, `INSERT INTO plugin_messages (plugin_id, owner_id, external_id, sender, subject, body, received_at, created_at)
		VALUES ($1, $2, $3, 'visitor', 'Shed', $4, now(), now() - interval '21 days') RETURNING id`, f.p.ID, f.owner, "host-"+strconv.FormatInt(time.Now().UnixNano(), 36), dropText).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.plugins.BeginDelivery(f.asOwner, id, f.chief.ID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := f.plugins.RecordDelivery(f.asOwner, id, f.chief.ID, plugins.StatusDelivered); !ok || err != nil {
		t.Fatal(ok, err)
	}
	return id
}

// TestALateCallAfterAHandBackIsAccepted: the turn was not over after all, and the message
// waits in the queue. Its chief's settle is taken, and the message is not given again.
// Another agent's is refused.
func TestALateCallAfterAHandBackIsAccepted(t *testing.T) {
	f := newJudgeFixture(t)
	id, _, _ := f.chat(t, map[string]any{"body": dropText}, nil)
	if ok, err := f.plugins.HandBackDropped(f.asOwner, id, time.Now().Add(2*time.Minute)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	settle := map[string]any{"message_id": id, "reason": "Only a thank-you."}
	stranger := f.worker // another agent of the same owner
	if m, _, err := f.plugins.SettleMessage(f.asOwner, stranger.ID, f.owner, id, "x"); err == nil {
		t.Fatalf("another agent settled it: %+v", m)
	}
	f.srv.takeBackLateCall(f.asOwner, stranger, `{"message_id":`+strconv.FormatInt(id, 10)+`}`)
	if m := f.messageRow(t, id); m.Status != plugins.StatusQueued {
		t.Fatalf("another agent took it back: %+v", m)
	}
	if out := f.call(f.chief, pluginMessageSettleToolName, settle); isToolErr(out) {
		t.Fatalf("the late settle: %s", out)
	}
	f.srv.retryQueuedForOwner(f.asOwner, f.owner)
	f.srv.WaitForPluginDeliveries()
	f.dropLater(t, 20)
	f.want(t, "settled late", id, 1, 0)
}

// attnPushes is the titles of the attention notifications sent, withdrawals aside.
func attnPushes(f *judgeFixture, p *pairPushes) (out []string) {
	f.srv.WaitForPushes()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.sent {
		if s.to == f.owner && s.p.Type != push.TypeResolved && strings.HasPrefix(s.p.Tag, attentionTag("")) {
			out = append(out, s.p.Title)
		}
	}
	return out
}

// TestAnOutageIsOneNotification: three people's messages dropped together are one
// notification that says how many, each with its ask. One dropped soon after waits for the
// window to end, and is then told of once.
func TestAnOutageIsOneNotification(t *testing.T) {
	f := newJudgeFixture(t)
	pushes := newPairPushes()
	f.srv.ext.Push = pushes
	person := map[string]any{"body": dropText, "human_conversation": true}
	var ids []int64
	for range 3 {
		id, _, _ := f.chat(t, person, nil)
		ids = append(ids, id)
	}
	f.dropLater(t, 2)
	f.dropLater(t, 2)
	for _, id := range ids {
		f.want(t, "dropped twice", id, 2, 1)
	}
	if got := attnPushes(f, pushes); len(got) != 1 || !strings.HasPrefix(got[0], "3 messages") {
		t.Fatalf("notifications %q, want one that says 3", got)
	}
	withdrawn := func() int { f.srv.WaitForPushes(); return len(pushes.withdrawnTo(droppedPushTag)) }
	for i, id := range ids {
		if n := withdrawn(); n != 0 {
			t.Fatalf("withdrawn with %d still open", len(ids)-i)
		}
		if out := f.call(f.chief, pluginMessageSettleToolName, map[string]any{"message_id": id, "reason": "Only a thank-you."}); isToolErr(out) {
			t.Fatal(out)
		}
		f.srv.sweepUnroutedMessages(context.Background())
	}
	if n := withdrawn(); n != 1 {
		t.Fatalf("withdrawn %d time(s) once none waits", n)
	}
	late, _, _ := f.chat(t, person, nil)
	f.dropLater(t, 3)
	f.dropLater(t, 3)
	f.want(t, "dropped after the others", late, 2, 1)
	if got := attnPushes(f, pushes); len(got) != 1 {
		t.Fatalf("within the window: %q", got)
	}
	f.dropLater(t, 40)
	f.dropLater(t, 80)
	if got := attnPushes(f, pushes); len(got) != 2 {
		t.Fatalf("after the window: %q, want one more, once", got)
	}
}

// TestOnlyWhatChangedSomethingIsNoted: a call that was refused changed nothing, and one
// that names another message is about that one.
func TestOnlyWhatChangedSomethingIsNoted(t *testing.T) {
	f := newJudgeFixture(t)
	first, _, _ := f.chat(t, map[string]any{"body": msgText}, nil)
	id, _, out := f.chat(t, map[string]any{"body": dropText}, func(int64) string {
		if out := f.call(f.chief, gatedTaskToolName, map[string]any{"message_id": first, "title": "Find it", "body": "b", "gate_reason": "r"}); isToolErr(out) {
			t.Error(out)
		}
		return f.call(f.chief, taskCommentTool, map[string]any{"id": 1 << 40, "body": "Done."})
	})
	if !isToolErr(out) {
		t.Fatalf("fixture: the comment was taken: %s", out)
	}
	f.dropLater(t, 2)
	f.want(t, "after a refused call", id, 2, 0)
	f.want(t, "the one the task cites", first, 1, 0)
}

// inTurn records the chief's turn on message id as chatTurn does, in chat key, for do.
func (f *judgeFixture) inTurn(id int64, key string, do func()) {
	defer f.srv.turnRecords.begin(f.chief.ID, turnRecord{serial: 7, trigger: chiefusage.Trigger{Kind: chiefusage.TriggerPlugin, MessageID: id}})()
	defer f.srv.turnSessions.begin(f.chief.ID, key)()
	do()
}

// TestATaskFiledInTheTurnCountsWhenTheTurnIsKnown: a gated task that names no message deals
// with the message whose turn filed it. When muster cannot tell that the call came from that
// turn (another server runs it, or another of the chief's chats made it), its owner is told.
func TestATaskFiledInTheTurnCountsWhenTheTurnIsKnown(t *testing.T) {
	file := func(f *judgeFixture, ctx context.Context) string {
		return f.srv.dispatchAgentTool(ctx, f.chief, gatedTaskToolName, `{"title":"Find the spare key","body":"b","gate_reason":"r"}`)
	}
	for name, c := range map[string]struct {
		act  func(*judgeFixture, int64) string
		asks int
	}{
		"its own turn, in this process": {func(f *judgeFixture, id int64) string {
			return file(f, withTurnRecord(f.asOwner, turnRecord{serial: 7, trigger: chiefusage.Trigger{Kind: chiefusage.TriggerPlugin, MessageID: id}}))
		}, 0},
		"its own turn, from its CLI": {func(f *judgeFixture, id int64) (out string) {
			f.inTurn(id, "chat-a", func() { out = file(f, withCallLane(f.asOwner, "")) })
			return out
		}, 0},
		"another chat's CLI": {func(f *judgeFixture, id int64) (out string) {
			f.inTurn(id, "chat-a", func() { out = file(f, withCallLane(f.asOwner, "elsewhere")) })
			return out
		}, 1},
		"a turn another server runs": {func(f *judgeFixture, _ int64) string { return file(f, f.asOwner) }, 1},
		"the owner's own turn": {func(f *judgeFixture, _ int64) string {
			return file(f, withTurnRecord(f.asOwner, turnRecord{serial: 7, trigger: chiefusage.Trigger{Kind: chiefusage.TriggerOwnerChat}}))
		}, -1},
	} {
		f := newJudgeFixture(t)
		id, _, out := f.chat(t, map[string]any{"body": dropText}, func(id int64) string { return c.act(f, id) })
		if isToolErr(out) {
			t.Fatalf("%s: %s", name, out)
		}
		f.dropLater(t, 2)
		if c.asks < 0 { // nothing of the message's turn: handed back as any
			f.want(t, name, id, 2, 0)
			continue
		}
		f.want(t, name, id, 1, c.asks)
	}
}

// TestNoNotificationForAMessageDealtWithSince: the ask is filed, and the message settled
// before the notification is claimed.
func TestNoNotificationForAMessageDealtWithSince(t *testing.T) {
	for _, settled := range []bool{false, true} {
		f := newJudgeFixture(t)
		id, _, _ := f.chat(t, map[string]any{"body": dropText, "human_conversation": true}, nil)
		f.dropLater(t, 2)
		due, err := f.plugins.DroppedMessages(context.Background(), time.Now().Add(2*time.Minute), 1000)
		at := slices.IndexFunc(due, func(d plugins.DroppedMessage) bool { return d.ID == id })
		if err != nil || at < 0 {
			t.Fatal(at, err)
		}
		if err := f.srv.endDroppedMessage(f.asOwner, due[at]); err != nil {
			t.Fatal(err)
		}
		if settled {
			if _, _, err := f.plugins.SettleMessage(f.asOwner, f.chief.ID, f.owner, id, "Only a thank-you."); err != nil {
				t.Fatal(err)
			}
		}
		asks, err := f.plugins.ClaimDropPushes(f.asOwner, time.Now(), dropPushWindow)
		if err != nil || (len(asks) == 0) != settled {
			t.Errorf("settled %v: claimed %v, %v", settled, asks, err)
		}
		again, err := f.plugins.ClaimDropPushes(f.asOwner, time.Now().Add(time.Hour), dropPushWindow)
		if err != nil || len(again) != 0 {
			t.Errorf("claimed twice: %v, %v", again, err)
		}
	}
}

// TestAMachinesChiefIsNotedToo: it reaches a comment and attention_ask as a mirrored
// session, not through the agents' door.
func TestAMachinesChiefIsNotedToo(t *testing.T) {
	f := newJudgeFixture(t)
	f.onHost(t, func() mirror.AgentState {
		return mirror.AgentState{Status: mirror.StatusIdle, Session: hostWinSID, Since: 5}
	})
	f.sql(t, `UPDATE agents SET name = $2 WHERE id = $1`, f.chief.ID, agents.ChiefNameFor(f.owner))
	c := chiefCaller("tower", hostWinSID, "@9")
	n := f.task(t, "Tidy the shed")
	if _, _, err := f.notes.LinkSession(f.asOwner, n.ID, notes.SessionLink{SessionID: hostWinSID, Role: notes.RoleCreated}, false); err != nil {
		t.Fatal(err)
	}
	id := f.delivered(t)
	if out, ok := f.srv.dispatchCallerTool(f.asOwner, c, taskCommentTool, toolJSON(map[string]any{"id": n.ID, "body": "Done."})); !ok || isToolErr(out) {
		t.Fatal(out)
	}
	f.dropLater(t, 2)
	f.want(t, "after a comment", id, 0, 1)

	id = f.delivered(t)
	ask := func(c toolCaller) string {
		out, _ := f.srv.dispatchCallerTool(f.asOwner, c, attentionAskTool, toolJSON(map[string]any{"question": "Lend the key?", "headline": "The key", "message_id": id}))
		return out
	}
	if out := ask(chiefCaller("tower", routeSID, "@4")); !isToolErr(out) {
		t.Fatalf("another session asked about the chief's message: %s", out)
	}
	if out := ask(c); isToolErr(out) {
		t.Fatal(out)
	}
	f.dropLater(t, 2)
	if m := f.messageRow(t, id); m.Status != plugins.StatusDelivered || f.messageAsks(t, id) != 0 {
		t.Fatalf("after a question about it: %s", m.Status)
	}
}

// TestEveryChiefToolIsNotedOrSaidQuiet pins which of the chief's tools leave no note on a
// message's turn. A new tool is noted until it is decided here.
func TestEveryChiefToolIsNotedOrSaidQuiet(t *testing.T) {
	noted := []string{"answer_session_question", "call_invite", "route_many", "route_to_session", "routing_rule_propose", "session_rename",
		"task_comment", "task_create_gated", "task_forward", "task_route_attention", "task_set_status"}
	f := newJudgeFixture(t)
	var got []string
	for _, n := range toolNames(f.srv.MCPToolDefsFor(f.asOwner, f.chief)) {
		if !quietInTurn[n] {
			got = append(got, n)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, noted) {
		t.Errorf("noted %v\nwant %v", got, noted)
	}
}
