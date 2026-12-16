package ui

import (
	"strings"
	"testing"
	"time"
)

// A DISPATCHED AGENT'S ASKS OF ITS TURN NOT STORED YET (AgentDetailView.
// TurnAsks; internal/api agent_turn_asks.go): drawn in its chat, answerable
// there, and the log re-reads when the queue changes. Literals are pinned,
// never read from the code under test.

var turnAskNow = time.Date(2031, 3, 4, 12, 0, 0, 0, time.UTC)

func turnAskCard(id int64, status string) AskCard {
	c := AskCard{ID: id, Title: "Merge the parser branch?", Source: "fix-login", Asked: turnAskNow.Add(-5 * time.Minute), Now: turnAskNow,
		Status: status, Href: "/asks/open/ask-77"}
	if status == AskCardOpen {
		c.AnswerPath, c.Options = "/asks/77/answer", []string{"Merge", "Wait"}
	} else {
		c.Answer, c.AnsweredBy, c.AnsweredAt = "wait-for-review", "You", turnAskNow.Add(-time.Minute)
	}
	return c
}

func turnAskLog(t *testing.T, cards ...AskCard) string {
	t.Helper()
	body, _, err := ChatLogBody(AgentDetailView{Name: "fix-login", Status: "running", Now: turnAskNow,
		Messages: []ChatLine{{ID: 1, Role: "user", Content: "Fix the parser."}, {ID: 2, Role: "assistant", Content: "On it, the lexer first."}},
		TurnAsks: cards})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TestARunningTurnsOpenAskIsAnswerableInTheChat: the card is drawn after the
// conversation with every way to answer it — its options, a box of the
// owner's own, the ask's answer route — in its own row.
func TestARunningTurnsOpenAskIsAnswerableInTheChat(t *testing.T) {
	html := turnAskLog(t, turnAskCard(77, AskCardOpen))
	for _, want := range []string{`data-ask-card-row="77"`, `id="ask-card-77"`, `data-ask-card="open" data-ask-card-id="77"`,
		`<form id="akf-77" method="post" action="/asks/77/answer"`, `name="option" value="Merge"`, `name="option" value="Wait"`, `name="answer"`} {
		if !strings.Contains(html, want) {
			t.Errorf("the chat lacks %s:\n%s", want, html)
		}
	}
	if i, j := strings.Index(html, "On it, the lexer first."), strings.Index(html, `data-ask-card-row="77"`); i < 0 || j < i {
		t.Errorf("the ask is not after the conversation (%d, %d)", i, j)
	}
	if strings.Contains(html, "data-ask-pin") {
		t.Errorf("a turn's ask is drawn in the chief's pin:\n%s", html)
	}
}

// TestARunningTurnsAnsweredAskShowsItsAnswer: answered, the same card says so,
// with the answer, and offers no control.
func TestARunningTurnsAnsweredAskShowsItsAnswer(t *testing.T) {
	html := turnAskLog(t, turnAskCard(77, AskCardAnswered))
	for _, want := range []string{`data-ask-card="answered" data-ask-card-id="77"`, `>wait-for-review</span>`, `You answered`} {
		if !strings.Contains(html, want) {
			t.Errorf("the chat lacks %s:\n%s", want, html)
		}
	}
	for _, leak := range []string{"<form", `name="option"`, `name="answer"`} {
		if strings.Contains(html, leak) {
			t.Errorf("the answered card draws %s:\n%s", leak, html)
		}
	}
}

// TestTheLogRereadsOnAQueueChangeWhereTurnAsksAreLive: the page's #chat-log
// re-reads on attention_queue.changed (debounced) when its asks are live, and
// does not otherwise (the chief's chat: its pin is re-read by the cards).
func TestTheLogRereadsOnAQueueChangeWhereTurnAsksAreLive(t *testing.T) {
	const arm = "sse:attention_queue.changed from:body delay:500ms"
	for _, live := range []bool{true, false} {
		page := renderString(t, AgentDetailPage(AgentDetailView{ID: 3, Name: "fix-login", Status: "running", TurnAsksLive: live,
			Card: AgentCardView{ID: 3, Name: "fix-login"}}, Features{}))
		if got := strings.Contains(page, arm); got != live {
			t.Errorf("live %v: the page re-reads on a queue change: %v", live, got)
		}
	}
}

// TestAStreamedAskResultDrawsItsCard: the chat script draws a streamed
// attention_ask result as its card, from the cards' live read, after the row
// — the card while the turn runs on this page (the log is not re-read while
// it streams). A preview page draws none.
func TestAStreamedAskResultDrawsItsCard(t *testing.T) {
	js := chatClientJS("fix-login", false)
	for _, want := range []string{
		"function askCard(row, name, ok, output)",
		"askCard(r.details, msg.name, msg.ok, msg.output);",
		`fetch("/ui/ask-cards?id=" + id`,
		`logEl.querySelector('[data-ask-card-id="' + id + '"]')`,
		"anchor.parentNode.insertBefore(card, anchor.nextSibling);",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("the chat script lacks %s", want)
		}
	}
	if p := chatClientJS("fix-login", true); !strings.Contains(p, "function askCard() {}") || strings.Contains(p, "/ui/ask-cards?id=") {
		t.Errorf("a preview's script fetches an ask card")
	}
}
