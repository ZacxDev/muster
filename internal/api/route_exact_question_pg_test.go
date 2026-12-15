package api

import (
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/plugins"
)

// THE OWNER'S ASK ABOUT A MESSAGE NO EXACT IDENTIFIER ROUTES LEADS WITH THE
// MESSAGE (route_exact_target.go unresolvedRouteQuestion), through the real
// server and Postgres: its question's first line, its stored headline and its
// notification's first line are the plugin, the sender and the subject; the
// routing note follows, as information. Most such messages are a person's
// direct message or a status notice no session owns, so the owner must read
// WHO sent WHAT, not muster's routing, first. Every name is invented.

// unresolvedMessage stores one message through a plugin labelled label (made
// on first use) and records it delivered to the chief.
func (f *routeFixture) unresolvedMessage(t *testing.T, name, label string, in plugins.MessageIn) plugins.Message {
	t.Helper()
	ps, err := f.plugins.List(f.asOwner)
	if err != nil {
		t.Fatal(err)
	}
	var p plugins.Plugin
	for _, x := range ps {
		if x.Label == label {
			p = x
		}
	}
	if p.ID == 0 {
		if _, p, err = f.plugins.Create(f.asOwner, name, label, name+"-data"); err != nil {
			t.Fatal(err)
		}
	}
	m, _, err := f.plugins.Submit(f.asOwner, p.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.plugins.BeginDelivery(f.asOwner, m.ID, f.chief.ID); err != nil || !ok {
		t.Fatalf("begin delivery: %v %v", ok, err)
	}
	if ok, err := f.plugins.RecordDelivery(f.asOwner, m.ID, f.chief.ID, plugins.StatusDelivered); err != nil || !ok {
		t.Fatalf("record delivery: %v %v", ok, err)
	}
	return m
}

// TestAnUnroutedMessageAskLeadsWithTheMessage (REGRESSION): it used to begin
// "muster could not tell which session is on a message from …", which the
// owner read as an error, and its notification led with that sentence.
func TestAnUnroutedMessageAskLeadsWithTheMessage(t *testing.T) {
	const note = "\n\nNot routed to a session: no pull request, branch or task link names a live session. " +
		"muster routes a message only to a session a pull request or branch it names points to, or to the one live session on a repository it names.\n\n"
	const settles = "\n\nYour answer settles the message, with your answer as the reason; it sends nothing to the sender. " +
		"To reply, ask your chief to draft one."
	for _, tc := range []struct {
		name, plugin, label string
		in                  plugins.MessageIn
		head                string
		rest                func(id int64) string
	}{
		{
			name: "a verified direct message with no subject", plugin: "chat-relay", label: "Chat relay",
			in: plugins.MessageIn{ExternalID: "unresolved-dm", Sender: "Robin Vale", SenderVerified: true,
				Body: "Are the renders for the spring catalogue done yet?"},
			head: "Chat relay: Robin Vale",
			rest: func(id int64) string {
				return "From: Robin Vale\nSubject: (none)\nMessage: " + strconv.FormatInt(id, 10) +
					"\n\nAre the renders for the spring catalogue done yet?"
			},
		},
		{
			name: "an unverified agent notice with a subject", plugin: "agent-post", label: "Post",
			in: plugins.MessageIn{ExternalID: "unresolved-notice", Sender: "relbot@example.test",
				Subject: "Approve v2.4.0 for release", Body: "Soak passed on canary. Reply approve to promote it."},
			head: "Post: relbot@example.test (unverified sender) — Approve v2.4.0 for release",
			rest: func(id int64) string {
				return "From: relbot@example.test " + plugins.UnverifiedSenderMark + "\nSubject: Approve v2.4.0 for release\n" +
					"Message: " + strconv.FormatInt(id, 10) + "\n\nSoak passed on canary. Reply approve to promote it."
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newExactRouteFixture(t)
			m := f.unresolvedMessage(t, tc.plugin, tc.label, tc.in)
			r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
			if r.Refused != RefusedNoExactTarget || !r.surfaced() {
				t.Fatalf("refusal: %+v", r)
			}
			var id int64
			if err := f.pool.QueryRow(f.asOwner, `SELECT id FROM attention_asks WHERE plugin_message_id = $1 AND status = 'open'`,
				m.ID).Scan(&id); err != nil {
				t.Fatalf("the message's ask: %v", err)
			}
			a, err := f.srv.ext.Attention.Get(f.asOwner, id)
			if err != nil {
				t.Fatal(err)
			}
			if want := tc.head + note + tc.rest(m.ID) + settles; a.Question != want {
				t.Fatalf("the question:\n got %q\nwant %q", a.Question, want)
			}
			if a.Headline != tc.head {
				t.Fatalf("the headline: got %q, want %q", a.Headline, tc.head)
			}
			body := attentionPushBody(askItem(a))
			if first, _, _ := strings.Cut(body, "\n"); first != tc.head {
				t.Fatalf("the notification's first line: got %q, want %q\n(body %q)", first, tc.head, body)
			}
		})
	}
}
