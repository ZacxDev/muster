package ui

import (
	"strings"
	"testing"
	"time"
)

// THE RUNNING TURN'S ASKS SLOT (turn_asks.go) in a dispatched agent's chat:
// drawn at the chat's end with its cards, answerable there, re-read on its own
// on every change of the asks. Literals are pinned, never read from the code
// under test.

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

func turnAskLog(t *testing.T, live bool, cards ...AskCard) string {
	t.Helper()
	body, _, err := ChatLogBody(AgentDetailView{Name: "fix-login", Status: "running", Now: turnAskNow, ActiveSessionID: 7,
		Messages: []ChatLine{{ID: 1, Role: "user", Content: "Fix the parser."}, {ID: 2, Role: "assistant", Content: "On it, the lexer first."}},
		TurnAsks: cards, TurnAsksLive: live})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TestARunningTurnsOpenAskIsAnswerableInItsSlot: the slot is after the
// conversation and before "working…", re-reads its own part on every change
// of the asks into itself, and holds the card with every way to answer it.
func TestARunningTurnsOpenAskIsAnswerableInItsSlot(t *testing.T) {
	html := turnAskLog(t, true, turnAskCard(77, AskCardOpen))
	for _, want := range []string{
		`id="chat-turn-asks"`, `hx-get="/ui/agents/fix-login/chat-log?session=7&amp;part=turn-asks"`,
		`hx-trigger="sse:attention_queue.changed from:body delay:50ms, muster:live-catch-up"`, `hx-target="this"`,
		`data-ask-card-row="77"`, `id="ask-card-77"`, `data-ask-card="open" data-ask-card-id="77"`,
		`<form id="akf-77" method="post" action="/asks/77/answer"`, `name="option" value="Merge"`, `name="option" value="Wait"`, `name="answer"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the chat lacks %s:\n%s", want, html)
		}
	}
	conv, slot, card, working := strings.Index(html, "On it, the lexer first."), strings.Index(html, `id="chat-turn-asks"`),
		strings.Index(html, `data-ask-card-row="77"`), strings.Index(html, `id="chat-working"`)
	if conv < 0 || slot < conv || card < slot || working < card {
		t.Errorf("want conversation < slot < card < working, got %d %d %d %d", conv, slot, card, working)
	}
}

// TestARunningTurnsAnsweredAskShowsItsAnswer: answered (after a reload, or the
// slot's re-read), the same card says so, with the answer, and no control.
func TestARunningTurnsAnsweredAskShowsItsAnswer(t *testing.T) {
	html := turnAskLog(t, true, turnAskCard(77, AskCardAnswered))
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

// TestNoSlotWhereTurnAsksAreNotLive: a chat that does not draw the slot draws
// none (and so no re-read), and the #chat-log itself never re-reads on a
// change of the asks: the slot's cheap part does.
func TestNoSlotWhereTurnAsksAreNotLive(t *testing.T) {
	if html := turnAskLog(t, false); strings.Contains(html, `chat-turn-asks`) {
		t.Errorf("a chat without live turn asks draws the slot:\n%s", html)
	}
	page := renderString(t, AgentDetailPage(AgentDetailView{ID: 3, Name: "fix-login", Status: "running", TurnAsksLive: true,
		Card: AgentCardView{ID: 3, Name: "fix-login"}}, Features{}))
	if n := strings.Count(page, "sse:attention_queue.changed from:body"); n != 1 || !strings.Contains(page, `id="chat-turn-asks"`) {
		t.Errorf("the page re-reads on a change of the asks %d times (want once, the slot):\n%s", n, page)
	}
}
