package api

import (
	"context"
	"io"
	"log"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
)

// A MESSAGE THAT NEEDS NO ANSWER IS NOTED, NOT ASKED (unrouted.go noteMessage,
// messageNeedsNoAnswer), through the real server and Postgres: a message its
// plugin marked no_reply, which the chief tried to route and no exact
// identifier names a session for, is recorded for the owner as a NOTICE FILED
// CLOSED — on the Done tab, never open, never pushed — and settled; a message
// that can be answered still raises today's open ask and its push. And the
// first line of either names the sender by the plugin's display name
// (sender_name), else the raw sender, with no id or UNVERIFIED mark (the From
// line keeps both). Every sender, channel and subject is invented.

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

// TestAMessageNobodyCanAnswerIsNotedNotAsked (REGRESSION): a no_reply channel
// message the chief tried to route used to raise an OPEN ask offering only
// "No action needed", which the owner had to dismiss. Now: no open ask and no
// push; one notice, closed, on the Done tab, its state "No action needed",
// its first line the channel's name; the message settled, so a second route
// raises nothing more.
func TestAMessageNobodyCanAnswerIsNotedNotAsked(t *testing.T) {
	f, pusher := notedPushFixture(t, "noted")
	m := f.unresolvedMessage(t, "chat-relay", "Discord", plugins.MessageIn{ExternalID: "noted-channel-1",
		Sender: "#build-chat (Discord channel 700100)", SenderName: "#build-chat", NoReply: true,
		Body: "Nightly build 512 finished green."})

	r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
	const noted = "muster recorded it for your owner as a notice, not a question: its plugin marked it no_reply, so " +
		"there is nothing to answer, and it is now settled. If your owner must act on it, file a task (task_create_gated) " +
		"or ask them (ask_owner); otherwise nothing more to do."
	const refusalHead = "no exact identifier names exactly one live session for this message (no pull request, branch or " +
		"task link names a live session), so muster routes it nowhere: focus titles, repo names and other words are never a target. "
	if r.Refused != RefusedNoExactTarget || r.Error != refusalHead+noted {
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
	const head = "Discord: #build-chat"
	want := head + "\n\nNo action needed: its plugin marked it as a message nobody can answer, so muster recorded it here " +
		"and asked you nothing. Not routed to a session: no pull request, branch or task link names a live session.\n\n" +
		"From: #build-chat (Discord channel 700100) " + plugins.UnverifiedSenderMark + "\nSubject: (none)\n" +
		"Message: " + strconv.FormatInt(m.ID, 10) + "\n\nNightly build 512 finished green."
	if a.Question != want {
		t.Fatalf("the notice's question:\n got %q\nwant %q", a.Question, want)
	}
	if a.Headline != head {
		t.Fatalf("the headline: got %q, want %q", a.Headline, head)
	}

	// Not open: not in the owner's open asks, so not counted and no Dismiss.
	open, err := f.srv.ext.Attention.Open(f.asOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range open {
		if o.ID == a.ID {
			t.Fatalf("the notice is open: %+v", o)
		}
	}
	// On the Done tab, worded as what it is.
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
	// Settled as muster, naming the notice.
	if got, want := settleReason(t, f.gatedFixture, m.ID), "muster: no answer is possible (its plugin marked it no_reply); "+
		"recorded for the owner as notice "+strconv.FormatInt(a.ID, 10); got != want {
		t.Fatalf("settle reason: got %q, want %q", got, want)
	}
	f.srv.WaitForPushes()
	if got := pusher.to(ep("noted")); len(got) != 0 {
		t.Fatalf("%d push(es) for a noted message; want none: %+v", len(got), got)
	}

	// A second route of it raises nothing more: the message is settled.
	r = parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
	if r.Refused != RefusedNoExactTarget || r.Error != refusalHead+unresolvedSettled {
		t.Fatalf("second refusal: %+v", r)
	}
	if n := len(f.messageRows(t, m.ID)); n != 1 {
		t.Fatalf("%d rows after a second route; want still 1", n)
	}
}

// TestAMessageThatCanBeAnsweredIsStillAsked: the control. A repliable message
// (no no_reply) the chief could not route raises today's OPEN ask, offering
// "No action needed", and pushes it once. Its first line names the sender by
// the plugin's display name (a direct message) or the raw sender (agent mail),
// with no id and no UNVERIFIED mark, which stay on the From line.
func TestAMessageThatCanBeAnsweredIsStillAsked(t *testing.T) {
	for _, tc := range []struct {
		name, plugin, label, endpoint string
		in                            plugins.MessageIn
		head, from                    string
	}{
		{
			name: "a direct message, named by the plugin", plugin: "chat-relay", label: "Discord", endpoint: "dm",
			in: plugins.MessageIn{ExternalID: "asked-dm-1", Sender: "Robin Vale (Discord DM 800200)", SenderName: "Robin Vale",
				HumanConversation: true, Body: "Can you look at the staging logs today?"},
			head: "Discord: Robin Vale",
			from: "Robin Vale (Discord DM 800200) " + plugins.UnverifiedSenderMark,
		},
		{
			name: "agent mail with no display name", plugin: "agent-mail", label: "Agent mail", endpoint: "mail",
			in: plugins.MessageIn{ExternalID: "asked-mail-1", Sender: "release-desk@agents.example.test",
				Subject: "Promote build 512 to stable?", Body: "Canary has been clean for six hours."},
			head: "Agent mail: release-desk@agents.example.test — Promote build 512 to stable?",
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
				"muster routes a message only to a session a pull request or branch it names points to.\n\n" +
				"From: " + tc.from + "\nSubject: " + subject + "\nMessage: " + strconv.FormatInt(m.ID, 10) + "\n\n" + tc.in.Body +
				"\n\nYour answer settles the message, with your answer as the reason; it sends nothing to the sender. " +
				"To reply, ask your chief to draft one."
			if a.Question != want {
				t.Fatalf("the question:\n got %q\nwant %q", a.Question, want)
			}
			if got := settleReason(t, f.gatedFixture, m.ID); got != "" {
				t.Fatalf("the message was settled (%q); want it waiting on the owner's answer", got)
			}
			f.srv.WaitForPushes()
			if got := pusher.to(ep(tc.endpoint)); len(got) != 1 || got[0].Type != "attention" {
				t.Fatalf("pushes %+v; want the ask's one attention push", got)
			}
		})
	}
}
