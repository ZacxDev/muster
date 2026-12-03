package api

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/ui"
)

// answerFormOf is the answer form of ask 9 in out.
func answerFormOf(t *testing.T, out string) string {
	t.Helper()
	f := regexp.MustCompile(`(?s)<form method="POST" action="/attention/asks/9/answer"[^>]*>.*?</form>`).FindString(out)
	if f == "" {
		t.Fatalf("no answer form:\n%s", out)
	}
	return f
}

// placeFree is an answer form without what its PLACE adds (askFormPlace):
// the form tag's own attributes (the Asks card's htmx post, a session page's
// hx-boost), a return page's return field, a Dismiss in the answer row, and
// the Asks feed's gate on Answer (gated: drawn aria-disabled, turned on by
// its script as the box fills).
func placeFree(form string) string {
	form = strings.Replace(form, " "+ui.AsksSendDisabledClass+`" aria-disabled="true" data-asks-send>`, `">`, 1)
	form = regexp.MustCompile(`^<form [^>]*>`).ReplaceAllString(form, "<form>")
	form = regexp.MustCompile(`<input type="hidden" name="return" value="[^"]*">`).ReplaceAllString(form, "")
	return regexp.MustCompile(`<button type="submit" form="ask-9-dismiss"[^>]*>.*?</button>`).ReplaceAllString(form, "")
}

// TestTheAsksCardAndAReturnListDrawOneAnswerForm (the design review, 7):
// an ask's answer form is THE SAME on the Asks page's card and on a list drawn
// with a return (an officer's page) — options full width first, the one-line growing box with
// Answer ending its row (quiet beside options) — differing only in what each
// place adds (askFormPlace). RED at origin/main: the block drew its own form
// (options as wide as their words, Answer in a row of its own, a wide ↑).
func TestTheAsksCardAndAReturnListDrawOneAnswerForm(t *testing.T) {
	items := []attentionItem{{Key: "ask-9", Kind: attentionKindAsk, AskID: 9, Text: "ship?", Options: []string{"yes", "no"}}}
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	card := answerFormOf(t, attentionItemsHTMLTo(items, now, ""))
	block := answerFormOf(t, attentionItemsHTMLTo(items, now, officersPagePath+"/builtin:triage"))
	if placeFree(card) != placeFree(block) {
		t.Fatalf("the card's and the block's answer forms differ:\ncard:  %s\nblock: %s", placeFree(card), placeFree(block))
	}
	for _, want := range []string{
		`class="` + ui.AsksOptionClass + `" data-attention-option>yes</button>`,
		`<div class="` + ui.AskFormAnswerRowClass + `" data-asks-answer-row><textarea id="answer-9"`,
		`<button type="submit" id="answer-9-submit" class="` + ui.AsksCardSendQuietClass + ` ` + ui.AsksSendDisabledClass + `" aria-disabled="true" data-asks-send>Answer</button>`,
		`rows="1"`, `class="` + ui.AskFormAnswerInputClass + `"`, `<label for="answer-9" class="sr-only">Your answer</label>`,
	} {
		if !strings.Contains(card, want) {
			t.Errorf("the answer form lacks %q:\n%s", want, card)
		}
	}
	if !strings.HasPrefix(ui.AskFormAnswerInputClass, ui.AskFormFitClass+" ") || !strings.Contains(ui.AsksOptionClass, "w-full") {
		t.Errorf("the box does not grow, or an option is not full width: %q / %q", ui.AskFormAnswerInputClass, ui.AsksOptionClass)
	}
}

// TestTheAnswerFormsTwoPostsAreUnchanged: Answer submits the answer form to
// /answer; Dismiss is a button that belongs, by form=, to a SEPARATE form
// posting to /cancel (no formaction, so a dismissal never carries the typed
// answer), with the same return field and boost attribute on a page drawn with a return.
// WHERE Dismiss sits: never the head; the card's footer when the footer has
// links, else the end of the answer row (no footer of a lone ✕: the design
// review) — an ask's View in session is a source chip, never a footer link;
// a list drawn with a return, the answer row.
func TestTheAnswerFormsTwoPostsAreUnchanged(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	linked := attentionItem{Key: "ask-9", Kind: attentionKindAsk, AskID: 9, Text: "ship?", Options: []string{"yes", "no"}, sessionLink: "/agents/a"}
	bare := linked
	bare.sessionLink = ""
	for _, c := range []struct {
		name     string
		it       attentionItem
		returnTo string
		inRow    bool
	}{
		// Its View in session is a source chip (ask_source.go), not a footer
		// link: no footer, so Dismiss ends the answer row.
		{"a card with View in session", linked, "", true},
		{"a card with nothing to link", bare, "", true},
		{"a list drawn with a return", linked, officersPagePath + "/builtin:triage", true},
	} {
		out := attentionItemsHTMLTo([]attentionItem{c.it}, now, c.returnTo)
		answer := answerFormOf(t, out)
		row := regexp.MustCompile(`(?s)<div class="` + regexp.QuoteMeta(ui.AskFormBoxActionsClass) + `" data-asks-answer-actions>.*?</div>`).FindString(answer)
		if got := strings.Contains(row, `form="ask-9-dismiss"`); got != c.inRow {
			t.Errorf("%s: Dismiss in the answer row = %v, want %v:\n%s", c.name, got, c.inRow, out)
		}
		footer := regexp.MustCompile(`(?s)<div class="[^"]*" data-asks-footer>.*?</div>`).FindString(out)
		if inFooter := strings.Contains(footer, `form="ask-9-dismiss"`); c.returnTo == "" && inFooter == c.inRow {
			t.Errorf("%s: Dismiss in the footer = %v, want %v:\n%s", c.name, inFooter, !c.inRow, out)
		}
		if c.returnTo == "" && !c.inRow && footer == "" {
			t.Errorf("%s: no footer", c.name)
		}
		if c.returnTo == "" && c.inRow && footer != "" {
			t.Errorf("%s: a footer of a lone ✕:\n%s", c.name, footer)
		}
		if !regexp.MustCompile(`<button type="submit" form="ask-9-dismiss" aria-label="Dismiss without answering" title="Dismiss without answering"[^>]*>` +
			regexp.QuoteMeta(ui.AsksDismissIcon) + `</button>`).MatchString(out) {
			t.Errorf("%s: no icon Dismiss named \"Dismiss without answering\":\n%s", c.name, out)
		}
		if strings.Contains(answer, "formaction") {
			t.Errorf("%s: the answer form carries a formaction", c.name)
		}
		// The head: the Asks card's top row (an ask's link head and its
		// chevron), its toggle head, or a session page card's head. Found first (the control), then
		// checked to hold no Dismiss.
		head := regexp.MustCompile(`(?s)<div class="[^"]*" data-asks-top>.*?</div>|<button type="button"[^>]*data-asks-head data-asks-toggle>.*?</button>|<a [^>]*data-asks-head[^>]*>.*?</a>` +
			// A session page's card: its head is the link to the session, or
			// (no link) the plain head row.
			`|<a href="[^"]*" class="[^"]*" data-attention-session>.*?</a>|<div class="` + regexp.QuoteMeta(ui.AsksHeadClass) + ` flex-1">.*?</div>`).FindString(out)
		if head == "" {
			t.Fatalf("%s: CONTROL: no head found:\n%s", c.name, out)
		}
		if strings.Contains(head, "ask-9-dismiss") || strings.Contains(head, "data-attention-dismiss") {
			t.Errorf("%s: Dismiss in the head", c.name)
		}
		dismiss := regexp.MustCompile(`<form id="ask-9-dismiss" method="POST" action="/attention/asks/9/cancel" hidden([^>]*)>([^<]*(?:<input[^>]*>)?)</form>`).FindStringSubmatch(out)
		if dismiss == nil {
			t.Fatalf("%s: no dismiss form of that id posting to /cancel:\n%s", c.name, out)
		}
		if c.returnTo != "" && (!strings.Contains(dismiss[1], `hx-boost="false"`) || !strings.Contains(dismiss[2], `name="return" value="`+c.returnTo+`"`)) {
			t.Errorf("%s: the dismiss form lost its boost or its return: %q", c.name, dismiss[0])
		}
		if c.returnTo != "" && (!strings.Contains(answer, `hx-boost="false"`) || !strings.Contains(answer, `name="return" value="`+c.returnTo+`"`)) {
			t.Errorf("%s: the answer form lost its boost or its return:\n%s", c.name, answer)
		}
	}
}
