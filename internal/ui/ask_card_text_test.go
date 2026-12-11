package ui

import (
	"strings"
	"testing"
)

// TestTheCardFlagsHiddenCharactersInTheAskersWords: a right-to-left override
// (U+202E) in the question's title, its body and the answer is drawn as its
// visible flag (HiddenFlagHTML, the ask text's own flag), never written raw —
// what the owner reads is what was asked. RED with the words drawn as plain
// text (g.Text).
func TestTheCardFlagsHiddenCharactersInTheAskersWords(t *testing.T) {
	c := openAsk()
	c.Title, c.Body = "Pay invoice ‮fdp.exe‬ now?", "Second line ‮esrever"
	open, _ := AskCardHTML(c)
	c.Status, c.Body, c.Answer = AskCardAnswered, "", "yes ‮on"
	answered, _ := AskCardHTML(c)
	for name, h := range map[string]string{"open": open, "answered": answered} {
		if strings.ContainsRune(h, '‮') || strings.ContainsRune(h, '‬') {
			t.Errorf("%s: a raw bidi control reached the page:\n%s", name, h)
		}
	}
	if n := strings.Count(open, `data-stepup-hidden="U+202E"`); n != 2 {
		t.Errorf("open: %d U+202E flags, want 2 (title and body):\n%s", n, open)
	}
	if !strings.Contains(open, `data-stepup-hidden="U+202C"`) {
		t.Errorf("open: no U+202C flag:\n%s", open)
	}
	if n := strings.Count(answered, `data-stepup-hidden="U+202E"`); n != 2 {
		t.Errorf("answered: %d U+202E flags, want 2 (title and answer):\n%s", n, answered)
	}
}

// TestAClosedCardSaysWhyAndAnAnsweredOneWhen: an expired card and a withdrawn
// one each say so in a sentence (the officer chat card's words, generalised);
// an answered one says when.
func TestAClosedCardSaysWhyAndAnAnsweredOneWhen(t *testing.T) {
	c := openAsk()
	c.AnswerPath = ""
	c.Status = AskCardExpired
	if h, _ := AskCardHTML(c); !strings.Contains(h, `<span data-ask-card-settled="" class="text-sm text-fg2">No answer came in time.</span>`) {
		t.Errorf("expired:\n%s", h)
	}
	c.Status = AskCardCancelled
	if h, _ := AskCardHTML(c); !strings.Contains(h, `<span data-ask-card-settled="" class="text-sm text-fg2">This question was withdrawn.</span>`) {
		t.Errorf("withdrawn:\n%s", h)
	}
	c.Status, c.Answer, c.AnsweredBy, c.AnsweredAt = AskCardAnswered, "Hold", "You", askCardNow.Add(-2*60e9)
	if h, _ := AskCardHTML(c); !strings.Contains(h, `>You answered · <time`) || !strings.Contains(h, `>2 min ago</time>`) {
		t.Errorf("answered, when:\n%s", h)
	}
}
