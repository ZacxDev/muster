package api

import (
	"net/http/httptest"
	"regexp"
	"testing"
	"time"
)

// TestEverySurfaceGatesAnswerByOneRule (UI audit B3): the queue's card drawn
// on the Asks feed, on the ask page and on the surfaces that draw it with a
// return (the morning report, an officer's Needs you) draws a single-select
// or free-text ask's Answer OFF while its box is empty — aria-disabled with
// the gate's marker — and a multi-select ask's one Send never gated. Red
// before: the morning report's and an officer's card drew Answer on.
func TestEverySurfaceGatesAnswerByOneRule(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	gated := regexp.MustCompile(`<button type="submit" id="[a-z0-9-]+" class="[^"]*" aria-disabled="true" data-asks-send>Answer</button>`)
	send := regexp.MustCompile(`<button type="submit" id="[a-z0-9-]+" class="[^"]*"[^>]*>(Answer|Send answer)</button>`)
	single := attentionItem{Key: "ask-9", Kind: attentionKindAsk, AskID: 9, Text: "ship?", Options: []string{"yes", "no"}}
	free := attentionItem{Key: "ask-9", Kind: attentionKindAsk, AskID: 9, Text: "why?"}
	multi := attentionItem{Key: "ask-9", Kind: attentionKindAsk, AskID: 9, Text: "which?", Options: []string{"a", "b"}, multi: true}
	surfaces := map[string]func(attentionItem) string{
		"the Asks feed": func(it attentionItem) string { return askFeedCardHTML(it, now) },
		"the ask page": func(it attentionItem) string {
			return askPageAnswerHTML(httptest.NewRequest("GET", askPagePath(9), nil), it, "", "", "")
		},
		"the morning report": func(it attentionItem) string { return attentionItemHTML(it, now, morningDatePath("2026-03-01")) },
		"an officer's needs": func(it attentionItem) string {
			return attentionItemsHTMLTo([]attentionItem{it}, now, officersPagePath+"/builtin:triage")
		},
	}
	for name, draw := range surfaces {
		for kind, it := range map[string]attentionItem{"single-select": single, "free text": free} {
			if out := draw(it); !gated.MatchString(out) {
				t.Errorf("%s, a %s ask: Answer is not drawn off while its box is empty:\n%s", name, kind, out)
			}
		}
		out := draw(multi)
		if !send.MatchString(out) {
			t.Fatalf("%s: CONTROL: no Send on a multi-select ask:\n%s", name, out)
		}
		if regexp.MustCompile(`data-asks-send|aria-disabled="true"[^>]*>(Answer|Send answer)<`).MatchString(out) {
			t.Errorf("%s: a multi-select ask's Send is gated:\n%s", name, out)
		}
	}
}
