package api

import (
	"context"
	"errors"
	"io"
	"log"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
)

// A STATUS MESSAGE IS NOTED, NOT ASKED (unrouted.go noteMessage,
// messageNeedsNoAnswer), through the real server and Postgres: a message its
// plugin declared class "status", which the chief tried to route and no exact
// identifier names a session for — or, from a threads plugin, nobody acted
// on — is recorded for the owner as a NOTICE FILED CLOSED (on the Done tab,
// never open, never pushed) and settled, once however many routes race. Any
// other message, a no_reply one included, still raises its open ask, listed
// and not pushed (push_quiet.go).
// The first line of either names the sender by the plugin's display name
// (sender_name), else the raw sender, with no id; an unverified sender keeps
// a short "(unverified)" mark there. Every sender, channel and subject is
// invented.

// notedPushFixture is newExactRouteFixture whose owner has one push endpoint
// (endpoint), recorded by the returned pusher.
func notedPushFixture(t *testing.T, endpoint string) (*routeFixture, *payloadPusher) {
	t.Helper()
	f := newExactRouteFixture(t)
	store, pusher := &memPush{}, &payloadPusher{}
	claim(t, store, f.owner, ep(endpoint))
	f.srv.ext.Push = push.NewService(store, pusher, push.VAPIDConfig{PublicKey: "k"}, log.New(io.Discard, "", 0))
	return f, pusher
}

// wantControlPush is the POSITIVE CONTROL behind every "pushes nothing" below:
// an ordinary ask (muster's own, about no plugin message) filed through the
// same askFiled on the same server must reach endpoint exactly once, so a zero
// for the routing ask is a measurement and not a dead capture.
func wantControlPush(t *testing.T, srv *Server, pusher *payloadPusher, owner int64, endpoint string) {
	t.Helper()
	a := attention.Ask{ID: 990001, Owner: owner, Kind: attention.KindAsk, Status: attention.Open,
		Asker: attention.Asker{System: true, Label: attention.SystemAskerLabel}, Question: "Control: an ordinary ask."}
	srv.askFiled(a)
	srv.WaitForPushes()
	n := 0
	for _, p := range pusher.to(ep(endpoint)) {
		if p.ID == attentionAskKey(a.ID) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("CONTROL: an ordinary ask pushed %d time(s) to %s; want exactly 1 (the capture is dead otherwise)", n, endpoint)
	}
}

// messageRows is every attention_asks row about message id, oldest first.
func (f *routeFixture) messageRows(t *testing.T, id int64) []attention.Ask {
	t.Helper()
	rows, err := f.pool.Query(authz.System(context.Background()), `SELECT id FROM attention_asks WHERE plugin_message_id = $1 ORDER BY id`, id)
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
	out := make([]attention.Ask, 0, len(ids))
	for _, x := range ids {
		a, err := f.srv.ext.Attention.Get(f.asOwner, x)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// noExactTargetHead opens every no_exact_target refusal of a message no
// identifier names.
const noExactTargetHead = "no exact identifier names exactly one live session for this message (no pull request, branch or " +
	"task link names a live session), so muster routes it nowhere: focus titles, folder names and other words are never a target. "

// statusNoted ends the refusal of a route whose status message was noted and
// settled.
const statusNoted = "muster recorded it for your owner as a notice, not a question: its plugin marked it a status message, " +
	"which asks nothing of your owner, and it is now settled. If your owner must act on it, file a task (task_create_gated) " +
	"or ask them (ask_owner); otherwise nothing more to do."

// TestAStatusMessageTheChiefCannotRouteIsNoted: no open ask and no push; one
// notice, closed, on the Done tab, its state "No action needed", its first
// line the channel's name with the unverified mark; the message settled, so
// a second route raises nothing more. RED on main: the class is unknown
// there, and the message raised an open ask with a push.
func TestAStatusMessageTheChiefCannotRouteIsNoted(t *testing.T) {
	f, pusher := notedPushFixture(t, "noted")
	m := f.unresolvedMessage(t, "chat-relay", "Discord", plugins.MessageIn{ExternalID: "noted-channel-1",
		Sender: "#build-chat (Discord channel 700100)", SenderName: "#build-chat", NoReply: true, Class: plugins.MessageClassStatus,
		Body: "Nightly build 512 finished green."})

	r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
	if r.Refused != RefusedNoExactTarget || r.Error != noExactTargetHead+statusNoted {
		t.Fatalf("refusal: %+v", r)
	}
	rows := f.messageRows(t, m.ID)
	if len(rows) != 1 {
		t.Fatalf("%d rows about the message; want exactly 1", len(rows))
	}
	a := rows[0]
	if a.Kind != attention.KindNotice || a.Status != attention.Cancelled || !a.Asker.System || len(a.Options) != 0 || a.ResolvedAt.IsZero() {
		t.Fatalf("the row %+v; want a system notice filed closed, no options", a)
	}
	const head = "Discord: #build-chat (unverified)"
	want := head + "\n\nNo action needed: its plugin marked it a status message, which asks nothing of you, so muster " +
		"recorded it here and asked you nothing. Not routed to a session: no pull request, branch or task link names a live session.\n\n" +
		"From: #build-chat (Discord channel 700100) " + plugins.UnverifiedSenderMark + "\nSubject: (none)\n" +
		"Message: " + strconv.FormatInt(m.ID, 10) + "\n\nNightly build 512 finished green."
	if a.Question != want {
		t.Fatalf("the notice's question:\n got %q\nwant %q", a.Question, want)
	}
	if a.Headline != head {
		t.Fatalf("the headline: got %q, want %q", a.Headline, head)
	}
	open, err := f.srv.ext.Attention.Open(f.asOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range open {
		if o.ID == a.ID {
			t.Fatalf("the notice is open: %+v", o)
		}
	}
	closed, err := f.srv.ext.Attention.Closed(f.asOwner, attention.ClosedPage{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range closed {
		if c.ID == a.ID {
			found = true
			if got := closedState(c); got != "No action needed" {
				t.Fatalf("its Done state: got %q, want %q", got, "No action needed")
			}
		}
	}
	if !found {
		t.Fatalf("the notice %d is not on the Done tab", a.ID)
	}
	if got, want := settleReason(t, f.gatedFixture, m.ID), "muster: a status message that asks nothing of the owner (its "+
		"plugin declared class status); recorded for the owner as notice "+strconv.FormatInt(a.ID, 10); got != want {
		t.Fatalf("settle reason: got %q, want %q", got, want)
	}
	f.srv.WaitForPushes()
	if got := pusher.to(ep("noted")); len(got) != 0 {
		t.Fatalf("%d push(es) for a noted message; want none: %+v", len(got), got)
	}
	wantControlPush(t, f.srv, pusher, f.owner, "noted")

	r = parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
	if r.Refused != RefusedNoExactTarget || r.Error != noExactTargetHead+unresolvedSettled {
		t.Fatalf("second refusal: %+v", r)
	}
	if n := len(f.messageRows(t, m.ID)); n != 1 {
		t.Fatalf("%d rows after a second route; want still 1", n)
	}
}

// TestANoReplyMessageWithoutTheStatusMarkIsStillAsked (REGRESSION, the audit's
// 🟡1): no_reply says nobody may reply, not that nobody needs to act — a
// release approval arrives no_reply. Without the status mark it raises an
// OPEN ask, listed (not pushed: push_quiet.go). RED at 20747a3c, which noted every
// no_reply message silently.
func TestANoReplyMessageWithoutTheStatusMarkIsStillAsked(t *testing.T) {
	f, pusher := notedPushFixture(t, "noreply")
	m := f.unresolvedMessage(t, "agent-mail", "Agent mail", plugins.MessageIn{ExternalID: "noreply-approval-1",
		Sender: "release-desk@agents.example.test", NoReply: true, Subject: "Approve build 512?",
		Body: "Approve or hold the promotion of build 512."})
	r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
	if r.Refused != RefusedNoExactTarget || r.Error != noExactTargetHead+unresolvedSurfaced {
		t.Fatalf("refusal: %+v", r)
	}
	rows := f.messageRows(t, m.ID)
	if len(rows) != 1 || rows[0].Kind != attention.KindAsk || rows[0].Status != attention.Open {
		t.Fatalf("rows %+v; want one open question", rows)
	}
	const head = "Agent mail: release-desk@agents.example.test (unverified) — Approve build 512?"
	if rows[0].Headline != head {
		t.Fatalf("the headline: got %q, want %q", rows[0].Headline, head)
	}
	if got := settleReason(t, f.gatedFixture, m.ID); got != "" {
		t.Fatalf("settled %q; want it waiting on the owner", got)
	}
	// Listed, never pushed: muster's routing ask decides nothing anybody
	// waits on (push_quiet.go).
	f.srv.WaitForPushes()
	if got := pusher.to(ep("noreply")); len(got) != 0 {
		t.Fatalf("pushes %+v; want none (muster's routing ask is listed, not pushed)", got)
	}
	wantControlPush(t, f.srv, pusher, f.owner, "noreply")
}

// TestAMessageThatCanBeAnsweredIsStillAsked: a message with no status mark
// raises the open ask, offering "No action needed", listed and not pushed. Its
// first line names the sender by the plugin's display name, or the raw
// sender, with no id; an unverified sender carries "(unverified)" there — a
// display name included, so its text cannot pass as the person it names — and
// a verified one carries none. The From line keeps the raw sender and mark.
func TestAMessageThatCanBeAnsweredIsStillAsked(t *testing.T) {
	for _, tc := range []struct {
		name, plugin, label, endpoint string
		in                            plugins.MessageIn
		head, from                    string
	}{
		{
			name: "an unverified direct message, named by the plugin", plugin: "chat-relay", label: "Discord", endpoint: "dm",
			in: plugins.MessageIn{ExternalID: "asked-dm-1", Sender: "Robin Vale (Discord DM 800200)", SenderName: "Robin Vale",
				HumanConversation: true, Body: "Can you look at the staging logs today?"},
			head: "Discord: Robin Vale (unverified)",
			from: "Robin Vale (Discord DM 800200) " + plugins.UnverifiedSenderMark,
		},
		{
			name: "a verified direct message, named by the plugin", plugin: "chat-relay", label: "Discord", endpoint: "dm-verified",
			in: plugins.MessageIn{ExternalID: "asked-dm-2", Sender: "Robin Vale (Discord DM 800200)", SenderName: "Robin Vale",
				SenderVerified: true, HumanConversation: true, Body: "Can you look at the staging logs today?"},
			head: "Discord: Robin Vale",
			from: "Robin Vale (Discord DM 800200)",
		},
		{
			name: "agent mail with no display name", plugin: "agent-mail", label: "Agent mail", endpoint: "mail",
			in: plugins.MessageIn{ExternalID: "asked-mail-1", Sender: "release-desk@agents.example.test",
				Subject: "Promote build 512?", Body: "Canary has been clean for six hours."},
			head: "Agent mail: release-desk@agents.example.test (unverified) — Promote build 512?",
			from: "release-desk@agents.example.test " + plugins.UnverifiedSenderMark,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, pusher := notedPushFixture(t, tc.endpoint)
			m := f.unresolvedMessage(t, tc.plugin, tc.label, tc.in)
			r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
			if r.Refused != RefusedNoExactTarget || !r.surfaced() {
				t.Fatalf("refusal: %+v", r)
			}
			rows := f.messageRows(t, m.ID)
			if len(rows) != 1 {
				t.Fatalf("%d rows about the message; want exactly 1", len(rows))
			}
			a := rows[0]
			if a.Kind != attention.KindAsk || a.Status != attention.Open || len(a.Options) != 1 || a.Options[0] != unroutedNoAction {
				t.Fatalf("the ask %+v; want an open question offering %q", a, unroutedNoAction)
			}
			if a.Headline != tc.head {
				t.Fatalf("the headline: got %q, want %q", a.Headline, tc.head)
			}
			subject := tc.in.Subject
			if subject == "" {
				subject = "(none)"
			}
			want := tc.head + "\n\nNot routed to a session: no pull request, branch or task link names a live session. " +
				"muster routes a message only to a session a pull request or branch it names points to, or to the one live session on a repository it names.\n\n" +
				"From: " + tc.from + "\nSubject: " + subject + "\nMessage: " + strconv.FormatInt(m.ID, 10) + "\n\n" + tc.in.Body +
				"\n\nYour answer settles the message, with your answer as the reason; it sends nothing to the sender. " +
				"To reply, ask your chief to draft one."
			if a.Question != want {
				t.Fatalf("the question:\n got %q\nwant %q", a.Question, want)
			}
			f.srv.WaitForPushes()
			if got := pusher.to(ep(tc.endpoint)); len(got) != 0 {
				t.Fatalf("pushes %+v; want none (muster's routing ask is listed, not pushed)", got)
			}
			wantControlPush(t, f.srv, pusher, f.owner, tc.endpoint)
			if body := attentionPushBody(askItem(a)); !strings.HasPrefix(body, tc.head) {
				t.Fatalf("the ask's notification text leads with %q; want %q", body, tc.head)
			}
		})
	}
}

// TestTwoRacingRoutesOfAStatusMessageNoteItOnce (the audit's 🟢3): two routes
// of one status message at once file ONE notice
// (attention_asks_one_notice_per_plugin_message); the loser is told it was
// already recorded, or that the message is settled.
func TestTwoRacingRoutesOfAStatusMessageNoteItOnce(t *testing.T) {
	f, _ := notedPushFixture(t, "race")
	m := f.unresolvedMessage(t, "agent-mail", "Agent mail", plugins.MessageIn{ExternalID: "noted-race-1",
		Sender: "soak-watch@agents.example.test", Subject: "Soak clean", Class: plugins.MessageClassStatus, Body: "Six hours clean."})
	const already = "muster already recorded it for your owner as a notice (its plugin marked it a status message); nothing more to do."
	for round := 0; round < 4; round++ {
		var wg sync.WaitGroup
		out := make([]string, 2)
		for i := range out {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				out[i] = f.srv.AgentToolDispatch(f.asOwner, f.chief)("route_to_session", routeArgs(m, ""))
			}(i)
		}
		wg.Wait()
		for _, o := range out {
			r := parseRefusal(t, o)
			switch r.Error {
			case noExactTargetHead + statusNoted, noExactTargetHead + already, noExactTargetHead + unresolvedSettled:
			default:
				t.Fatalf("round %d: refusal %+v", round, r)
			}
		}
		if n := len(f.messageRows(t, m.ID)); n != 1 {
			t.Fatalf("round %d: %d rows about the message; want exactly 1", round, n)
		}
	}
}

// failingSettler is the plugin store whose SettleAsMuster fails.
type failingSettler struct{ *plugins.PGStore }

func (failingSettler) SettleAsMuster(context.Context, int64, string, string) error {
	return errors.New("settle refused by the test")
}

// TestANotedMessageWhoseSettleFailsIsNotCalledSettled (the audit's 🟢3): the
// notice is filed, but when the settle fails the chief is told so, never
// "it is now settled".
func TestANotedMessageWhoseSettleFailsIsNotCalledSettled(t *testing.T) {
	f, _ := notedPushFixture(t, "unsettled")
	m := f.unresolvedMessage(t, "agent-mail", "Agent mail", plugins.MessageIn{ExternalID: "noted-unsettled-1",
		Sender: "soak-watch@agents.example.test", Subject: "Soak clean", Class: plugins.MessageClassStatus, Body: "Six hours clean."})
	f.srv.ext.Plugins = failingSettler{f.plugins}
	r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
	const want = "muster recorded it for your owner as a notice, not a question: its plugin marked it a status message, " +
		"which asks nothing of your owner. It could not be marked settled, so it may still show as awaiting you; do not " +
		"route it again. If your owner must act on it, file a task (task_create_gated) or ask them (ask_owner); otherwise nothing more to do."
	if r.Error != noExactTargetHead+want {
		t.Fatalf("refusal: %+v", r)
	}
	if rows := f.messageRows(t, m.ID); len(rows) != 1 || rows[0].Kind != attention.KindNotice {
		t.Fatalf("rows %+v; want the one notice", rows)
	}
	if got := settleReason(t, f.gatedFixture, m.ID); got != "" {
		t.Fatalf("settled %q; want unsettled", got)
	}
}

// TestAStatusMessageNobodyActedOnIsNotedBySweep: a threads plugin's status
// message nobody acted on within plugins.UnroutedAskAfter is noted by the
// sweep; a second sweep files nothing more. The control, the same plugin's
// message without the mark, gets its open ask (listed, not pushed) in the same
// sweep.
func TestAStatusMessageNobodyActedOnIsNotedBySweep(t *testing.T) {
	g := newUnroutedFixture(t)
	store, pusher := &memPush{}, &payloadPusher{}
	claim(t, store, g.owner, ep("status-sweep"))
	g.srv.ext.Push = push.NewService(store, pusher, push.VAPIDConfig{PublicKey: "k"}, log.New(io.Discard, "", 0))
	ps, err := g.plugins.List(g.asOwner)
	if err != nil || len(ps) != 1 {
		t.Fatalf("the threads plugin: %v %v", ps, err)
	}
	deliver := func(in plugins.MessageIn) plugins.Message {
		m, _, err := g.plugins.Submit(g.asOwner, ps[0].ID, in)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := g.plugins.BeginDelivery(g.asOwner, m.ID, g.chief.ID); err != nil || !ok {
			t.Fatalf("begin delivery: %v %v", ok, err)
		}
		if ok, err := g.plugins.RecordDelivery(g.asOwner, m.ID, g.chief.ID, plugins.StatusDelivered); err != nil || !ok {
			t.Fatalf("record delivery: %v %v", ok, err)
		}
		return m
	}
	status := deliver(plugins.MessageIn{ExternalID: "status-sweep-1", Sender: "release-desk@agents.example.test",
		Subject: "Build 512 promoted", Class: plugins.MessageClassStatus, Body: "Promotion finished at the scheduled window."})
	control := deliver(plugins.MessageIn{ExternalID: "status-sweep-control", Sender: "release-desk@agents.example.test",
		Subject: "Promote build 513?", Body: "Canary has been clean for six hours."})

	unroutedSweep(t, g, plugins.UnroutedAskAfter+time.Minute)

	asks := unroutedAsks(t, g, status.ID)
	if len(asks) != 1 {
		t.Fatalf("%d rows about the status message; want exactly 1", len(asks))
	}
	a := asks[0]
	if a.Kind != attention.KindNotice || a.Status != attention.Cancelled || closedState(a) != "No action needed" {
		t.Fatalf("the row %+v; want a notice filed closed", a)
	}
	const head = "Agent mail: release-desk@agents.example.test (unverified) — Build 512 promoted"
	want := head + "\n\nNo action needed: its plugin marked it a status message, which asks nothing of you, so muster " +
		"recorded it here and asked you nothing. 15 minutes after it reached your chief, it is not routed to a session, has " +
		"no reply draft, and was not settled.\n\n" +
		"From: release-desk@agents.example.test " + plugins.UnverifiedSenderMark + "\nSubject: Build 512 promoted\n" +
		"Message: " + strconv.FormatInt(status.ID, 10) + "\n\nPromotion finished at the scheduled window."
	if a.Question != want || a.Headline != head {
		t.Fatalf("the notice:\n got %q / %q\nwant %q / %q", a.Question, a.Headline, want, head)
	}
	if got := settleReason(t, g, status.ID); got != "muster: a status message that asks nothing of the owner (its plugin "+
		"declared class status); recorded for the owner as notice "+strconv.FormatInt(a.ID, 10) {
		t.Fatalf("settle reason: %q", got)
	}
	c := unroutedAsks(t, g, control.ID)
	if len(c) != 1 || c[0].Kind != attention.KindAsk || c[0].Status != attention.Open {
		t.Fatalf("the control's asks %+v; want one open question", c)
	}
	// Neither pushes: the notice is filed closed, and the control's routing
	// ask is listed, not pushed (push_quiet.go).
	g.srv.WaitForPushes()
	if got := pusher.to(ep("status-sweep")); len(got) != 0 {
		t.Fatalf("pushes %+v; want none", got)
	}
	wantControlPush(t, g.srv, pusher, g.owner, "status-sweep")
	unroutedSweep(t, g, 2*plugins.UnroutedAskAfter)
	if n := len(unroutedAsks(t, g, status.ID)); n != 1 {
		t.Fatalf("%d rows after a second sweep; want still 1", n)
	}
}

// TestABlankSenderNameIsStoredAsNone (the audit's 🟢5): a sender_name of
// spaces is stored NULL, so the headline falls back to the raw sender.
func TestABlankSenderNameIsStoredAsNone(t *testing.T) {
	f, _ := notedPushFixture(t, "blank")
	m := f.unresolvedMessage(t, "agent-mail", "Agent mail", plugins.MessageIn{ExternalID: "blank-name-1",
		Sender: "soak-watch@agents.example.test", SenderName: "   ", Body: "Six hours clean."})
	var stored *string
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT sender_name FROM plugin_messages WHERE id = $1`, m.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != nil || m.SenderName != nil {
		t.Fatalf("sender_name stored %v (returned %v); want NULL", stored, m.SenderName)
	}
	if got := messageHeadline("Agent mail", m); got != "Agent mail: soak-watch@agents.example.test (unverified)" {
		t.Fatalf("headline %q", got)
	}
}
