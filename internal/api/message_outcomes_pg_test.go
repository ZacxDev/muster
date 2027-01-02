package api

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/plugins"
)

// TestTheUsagePageSaysWhatCameOfEachMessage counts one of each.
func TestTheUsagePageSaysWhatCameOfEachMessage(t *testing.T) {
	f := newMessageJudgeFixture(t, true)
	f.say(t, "Here is the plan.", f.settle, ours("o1", routeSID, ""))
	f.sayStraight(t, routeSID, "Good.", theirs("m1", "", "o1"))
	ruled, _ := f.sayStraight(t, routeSID, "By a rule.", theirs("m9", "", "o1"))
	f.sql(t, `UPDATE plugin_message_handling SET handler = 'thread' WHERE plugin_message_id = $1`, ruled)
	f.sql(t, `UPDATE session_routes SET by_conversation = false WHERE plugin_message_id = $1`, ruled)
	f.say(t, "How is it going?", func(_ string, id int64) { f.judgeMessage(id, triSID2, "It is on that.") }, theirs("m2", conTheirs, ""))
	dropped, _ := f.say(t, "Hello?", nil, theirs("m3", conOther, ""))
	f.dropLater(t, 2)
	f.dropLater(t, 2)
	f.want(t, "dropped twice", dropped, 2, 1)
	f.say(t, "Hello again?", nil, theirs("m4", conOther, ""))
	f.outcomes(t, map[string]string{"straight": "1", "placed": "1", "chief": "1", "settled": "1", "unhandled": "1", "waiting": "1"})
}

// outcomes checks the usage page's counts.
func (f *judgeFixture) outcomes(t *testing.T, want map[string]string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, usagePath, nil)
	w := httptest.NewRecorder()
	f.srv.handleUsagePage(w, r.WithContext(f.signedIn()))
	page := w.Body.String()
	for key, n := range want {
		if want := `data-outcome="` + key + `" data-count="` + n + `"`; !strings.Contains(page, want) {
			at := strings.Index(page, `data-outcome="`+key)
			t.Errorf("the page lacks %s: %.80s", want, page[max(at, 0):])
		}
	}
}

// TestAMessageCountsForWhoeverEndedUpWithIt: who had it first does not decide, and a
// question muster asks by itself is nobody's work.
func TestAMessageCountsForWhoeverEndedUpWithIt(t *testing.T) {
	straight := func(t *testing.T, f *judgeFixture) (int64, plugins.JudgedRoute) {
		return f.sayStraight(t, routeSID, "The second chapter reads well.", theirs("m1", conTheirs, "o1"))
	}
	chiefDrafts := func(t *testing.T, f *judgeFixture, id int64) {
		f.sql(t, `INSERT INTO plugin_reply_drafts (owner_id, message_id, agent_id, agent_name, body, expires_at)
			SELECT owner_id, id, `+strconv.FormatInt(f.chief.ID, 10)+`, 'chief', 'Thanks.', now() + interval '1 day' FROM plugin_messages WHERE id = $1`, id)
	}
	// answers has the session answer, which files a draft its owner decides, and decides it.
	answers := func(t *testing.T, f *judgeFixture, draft string) int64 {
		id, r := straight(t, f)
		f.pasteSent(t, r)
		if out, isErr := f.reply(t, routeSID, map[string]any{"route_id": r.RouteID, "body": "On Monday."}); isErr {
			t.Fatal(out)
		}
		if rs := f.messageRoutes(t, id); len(rs) != 1 || rs[0].State != plugins.RouteFallback {
			t.Fatalf("CONTROL: the answer does not wait for the owner: %+v", rs)
		}
		sent := ""
		if draft == "sent" {
			sent = ", approved_at = now(), claimed_at = now(), lease_until = now(), finished_at = now()"
		}
		f.sql(t, `UPDATE plugin_reply_drafts SET status = '`+draft+`', decided_at = now()`+sent+` WHERE message_id = $1`, id)
		f.sql(t, `UPDATE plugin_messages SET delivered_at = now() - interval '2 hours' WHERE id = $1`, id)
		return id
	}
	for name, c := range map[string]struct {
		do   func(t *testing.T, f *judgeFixture)
		want string
	}{
		"a review whose session gave no answer": {func(t *testing.T, f *judgeFixture) {
			id, _ := straight(t, f)
			f.sql(t, `UPDATE plugin_message_handling SET handler = 'pr_route' WHERE plugin_message_id = $1`, id)
			f.sql(t, `UPDATE session_routes SET state = 'timed_out', by_conversation = false, finished_at = now() WHERE plugin_message_id = $1`, id)
			f.sql(t, `UPDATE plugin_messages SET settle_reason = '`+plugins.SettledByMuster+`a review of a pull request' WHERE id = $1`, id)
		}, "placed"},
		"a thread's route that failed, then the chief's reply": {func(t *testing.T, f *judgeFixture) {
			id, _ := straight(t, f)
			f.sql(t, `UPDATE plugin_message_handling SET handler = 'thread' WHERE plugin_message_id = $1`, id)
			f.sql(t, `UPDATE session_routes SET state = 'failed', by_conversation = false, finished_at = now() WHERE plugin_message_id = $1`, id)
			chiefDrafts(t, f, id)
		}, "chief"},
		"a dropped message the owner then had the chief answer": {func(t *testing.T, f *judgeFixture) {
			id, _ := f.say(t, "Is the hall free?", nil, theirs("m2", conOther, ""))
			f.dropLater(t, 2)
			f.dropLater(t, 2)
			f.want(t, "dropped twice", id, 2, 1)
			f.outcomes(t, map[string]string{"unhandled": "1", "chief": "0"})
			chiefDrafts(t, f, id)
		}, "chief"},
		"a thread's answer the plugin refused, back with its session": {func(t *testing.T, f *judgeFixture) {
			id, r := straight(t, f)
			f.pasteSent(t, r)
			if out, isErr := f.reply(t, routeSID, map[string]any{"route_id": r.RouteID, "body": "On Monday."}); isErr {
				t.Fatal(out)
			}
			f.refuse(t, id, "too long")
			if rs := f.messageRoutes(t, id); len(rs) != 2 || rs[0].TargetKey != routeSID || rs[0].State != plugins.RouteRouted {
				t.Fatalf("CONTROL: not back with its session: %+v", rs)
			}
			f.outcomes(t, map[string]string{"straight": "1", "chief": "0"})
			f.sql(t, `UPDATE plugin_message_handling SET handler = 'thread' WHERE plugin_message_id = $1`, id)
			f.sql(t, `UPDATE session_routes SET by_conversation = false WHERE plugin_message_id = $1`, id)
		}, "placed"},
		"a rewritten answer that never came, then the chief sent it there again": {func(t *testing.T, f *judgeFixture) {
			f.authoredBy(t, f.asOwner, routeSID) // the message names its session, so the chief may
			id, r := f.sayStraight(t, routeSID, "Is "+triRepo+"#"+strconv.Itoa(triPR)+" still open?", theirs("m1", conTheirs, "o1"))
			f.pasteSent(t, r)
			if out, isErr := f.reply(t, routeSID, map[string]any{"route_id": r.RouteID, "body": "On Monday."}); isErr {
				t.Fatal(out)
			}
			f.refuse(t, id, "too long")
			f.pasteSent(t, f.messageRoutes(t, id)[0])
			f.sql(t, `UPDATE session_routes SET timeout_at = now() - interval '1 minute' WHERE plugin_message_id = $1 AND state = 'routed'`, id)
			f.sweep(t)
			f.srv.WaitForPluginDeliveries()
			if out := f.call(f.chief, routeToSessionToolName, map[string]any{"message_id": id}); toolRefused(out) {
				t.Fatal(out)
			}
			if rs := f.messageRoutes(t, id); len(rs) != 3 || rs[0].TargetKey != routeSID || rs[0].State != plugins.RouteRouted {
				t.Fatalf("CONTROL: the chief did not send it there again: %+v", rs)
			}
		}, "chief"},
		"a session's answer that could not be sent, and nobody did more": {func(t *testing.T, f *judgeFixture) {
			id, r := straight(t, f)
			f.pasteSent(t, r)
			if out, isErr := f.reply(t, routeSID, map[string]any{"route_id": r.RouteID, "body": "On Monday."}); isErr {
				t.Fatal(out)
			}
			f.mirror.set(func(m *routeMirror) { m.claudeSession = msgSpare })
			f.refuse(t, id, "the channel is closed")
			if n := f.turnsAbout(id); n != 1 {
				t.Fatalf("CONTROL: %d chief turn(s) about it, want one", n)
			}
			f.sql(t, `UPDATE plugin_messages SET delivered_at = now() - interval '2 hours' WHERE id = $1`, id)
		}, "unhandled"},
		"a session's answer its owner has not decided": {func(t *testing.T, f *judgeFixture) { answers(t, f, "pending") }, "straight"},
		"a session's answer that was sent":             {func(t *testing.T, f *judgeFixture) { answers(t, f, "sent") }, "straight"},
		"a session's answer its owner declined":        {func(t *testing.T, f *judgeFixture) { answers(t, f, "rejected") }, "straight"},
		"a thread's answer that was sent": {func(t *testing.T, f *judgeFixture) {
			id := answers(t, f, "sent")
			f.sql(t, `UPDATE plugin_message_handling SET handler = 'thread' WHERE plugin_message_id = $1`, id)
			f.sql(t, `UPDATE session_routes SET by_conversation = false WHERE plugin_message_id = $1`, id)
		}, "placed"},
		"a session's answer its owner declined, then the chief's reply": {func(t *testing.T, f *judgeFixture) {
			chiefDrafts(t, f, answers(t, f, "rejected"))
		}, "chief"},
		"a task the chief filed in the message's turn": {func(t *testing.T, f *judgeFixture) {
			id, _ := f.say(t, "The spare key is gone.", func(_ string, id int64) {
				ctx := withTurnRecord(f.asOwner, turnRecord{serial: 7, trigger: chiefusage.Trigger{Kind: chiefusage.TriggerPlugin, MessageID: id}})
				if out := f.srv.dispatchAgentTool(ctx, f.chief, gatedTaskToolName, `{"title":"Find the spare key","body":"b","gate_reason":"r"}`); isToolErr(out) {
					t.Error(out)
				}
			}, theirs("m2", conOther, ""))
			f.sql(t, `UPDATE plugin_messages SET delivered_at = now() - interval '2 hours' WHERE id = $1`, id)
		}, "chief"},
		"a straight message the chief moved": {func(t *testing.T, f *judgeFixture) {
			id, _ := straight(t, f)
			if out := f.judgeMessage(id, triSID2, "It writes that chapter."); toolRefused(out) {
				t.Fatal(out)
			}
		}, "chief"},
		"a straight message that needs no answer": {func(t *testing.T, f *judgeFixture) {
			_, r := straight(t, f)
			f.pasteSent(t, r)
			if out, isErr := f.reply(t, routeSID, map[string]any{"route_id": r.RouteID, "body": "Only thanks.", "no_answer": true}); isErr {
				t.Fatal(out)
			}
		}, "straight"},
		"one the chief ignored, so muster asked the owner": {func(t *testing.T, f *judgeFixture) {
			id, _ := f.say(t, "Is the hall free?", nil, theirs("m2", conOther, ""))
			if err := f.srv.raiseUnroutedAsk(f.asOwner, f.messageRow(t, id)); err != nil {
				t.Fatal(err)
			}
		}, "unhandled"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMessageJudgeFixture(t, true)
			f.say(t, "Here is the plan.", f.settle, ours("o1", routeSID, ""))
			want := map[string]string{"straight": "0", "placed": "0", "chief": "0", "settled": "1", "unhandled": "0", "waiting": "0"}
			f.outcomes(t, want)
			c.do(t, f)
			want = maps.Clone(want)
			want[c.want] = "1"
			f.outcomes(t, want)
		})
	}
}

// TestAReplacedReviewCountsForTheNewerOne: a review that one of a newer head replaced is the
// newer one's to answer for. One replaced on arrival alone is not handled, and what the chief
// did about either is the chief's.
func TestAReplacedReviewCountsForTheNewerOne(t *testing.T) {
	for name, c := range map[string]struct {
		why          func(route string) string
		chiefReplied bool
		want         string
	}{
		"by a newer head":                        {plugins.SupersededByNewerHeadError, false, "placed"},
		"on arrival":                             {plugins.SupersededRouteError, false, "unhandled"},
		"by a newer head, the chief replied":     {plugins.SupersededByNewerHeadError, true, "chief"},
		"on arrival, and then the chief replied": {plugins.SupersededRouteError, true, "chief"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMessageJudgeFixture(t, true)
			f.say(t, "Here is the plan.", f.settle, ours("o1", routeSID, ""))
			id, _ := f.sayStraight(t, routeSID, "Round one.", theirs("m1", conTheirs, "o1"))
			_, newer := f.sayStraight(t, routeSID, "Round two.", theirs("m2", conTheirs, "o1"))
			f.sql(t, `UPDATE plugin_message_handling SET handler = 'pr_route' WHERE plugin_message_id = $1`, id)
			f.sql(t, `UPDATE session_routes SET state = 'failed', by_conversation = false, finished_at = now(),
				error = '`+c.why(newer.RouteID)+`' WHERE plugin_message_id = $1`, id)
			f.sql(t, `UPDATE plugin_messages SET delivered_at = now() - interval '2 hours' WHERE id = $1`, id)
			if c.chiefReplied {
				f.sql(t, `INSERT INTO plugin_reply_drafts (owner_id, message_id, agent_id, agent_name, body, expires_at)
					SELECT owner_id, id, `+strconv.FormatInt(f.chief.ID, 10)+`, 'chief', 'Thanks.', now() + interval '1 day' FROM plugin_messages WHERE id = $1`, id)
			}
			want := map[string]string{"straight": "1", "placed": "0", "chief": "0", "settled": "1", "unhandled": "0", "waiting": "0"}
			want[c.want] = "1"
			f.outcomes(t, want)
		})
	}
}
