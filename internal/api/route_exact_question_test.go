package api

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
)

// labelPlugins answers Plugin with one plugin of label; any other call panics
// (stubPlugins).
type labelPlugins struct {
	stubPlugins
	label string
}

func (p labelPlugins) Plugin(_ context.Context, id int64) (plugins.Plugin, error) {
	return plugins.Plugin{ID: id, Label: p.label}, nil
}

// TestTheUnresolvedRouteQuestionLeadsWithTheMessage pins the WHOLE question and
// headline of the owner's ask about a message the chief could not route
// (unresolvedRouteQuestion), for fixtures whose fields are pairwise distinct:
// the plugin, sender and subject first, then the routing note, then the
// message. Every name is invented.
func TestTheUnresolvedRouteQuestionLeadsWithTheMessage(t *testing.T) {
	const settles = "\n\nYour answer settles the message, with your answer as the reason; it sends nothing to the sender. " +
		"To reply, ask your chief to draft one."
	for _, tc := range []struct {
		name, label, why string
		m                plugins.Message
		question, head   string
	}{
		{
			name: "a direct message from a person, no subject", label: "Discord",
			why: "no pull request, branch or task link names a live session",
			m: plugins.Message{ID: 4127, PluginID: 3, Sender: "Robin Vale", SenderVerified: true,
				Body: "Are the renders for the spring catalogue done yet?"},
			question: "Discord: Robin Vale\n\n" +
				"Not routed to a session: no pull request, branch or task link names a live session. " +
				"muster routes a message only to a session a pull request or branch it names points to, or to the one live session on a repository it names.\n\n" +
				"From: Robin Vale\nSubject: (none)\nMessage: 4127\n\n" +
				"Are the renders for the spring catalogue done yet?" + settles,
			head: "Discord: Robin Vale",
		},
		{
			name: "an agent's notice with a subject, two sessions named", label: "Agent mail",
			why: "2 sessions are named: mirror:aaa by example/app#12; mirror:bbb by example/app#13",
			m: plugins.Message{ID: 9310, PluginID: 5, Sender: "soak-watch@agents.example.test",
				Subject: "Soak green: promote build 812 to stable?", Body: "Six hours clean on canary."},
			question: "Agent mail: soak-watch@agents.example.test (unverified sender) — Soak green: promote build 812 to stable?\n\n" +
				"Not routed to a session: 2 sessions are named: mirror:aaa by example/app#12; mirror:bbb by example/app#13. " +
				"muster routes a message only to a session a pull request or branch it names points to, or to the one live session on a repository it names.\n\n" +
				"From: soak-watch@agents.example.test " + plugins.UnverifiedSenderMark + "\n" +
				"Subject: Soak green: promote build 812 to stable?\nMessage: 9310\n\n" +
				"Six hours clean on canary." + settles,
			head: "Agent mail: soak-watch@agents.example.test (unverified sender) — Soak green: promote build 812 to stable?",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{ext: Extensions{Plugins: labelPlugins{label: tc.label}}}
			q, head := s.unresolvedRouteQuestion(context.Background(), tc.m, tc.why)
			if q != tc.question {
				t.Fatalf("the question:\n got %q\nwant %q", q, tc.question)
			}
			if head != tc.head {
				t.Fatalf("the headline: got %q, want %q", head, tc.head)
			}
		})
	}
}

// TestALongUnresolvedRouteHeadlineIsCutAsStored: the headline is stored as
// attention.CleanHeadline makes it, at most attention.MaxHeadlineRunes; the
// question's first line keeps the whole subject.
func TestALongUnresolvedRouteHeadlineIsCutAsStored(t *testing.T) {
	head := messageHeadline("Agent mail", plugins.Message{Sender: "soak-watch@agents.example.test",
		Subject: "Soak green: promote build 812 to stable?"})
	const want = "Agent mail: soak-watch@agents.example.test (unverified sender) — Soak green: pr…"
	if got := attention.CleanHeadline(head); got != want {
		t.Fatalf("stored headline: got %q, want %q", got, want)
	}
}
