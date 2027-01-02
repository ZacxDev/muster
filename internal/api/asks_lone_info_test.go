package api

import (
	"context"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// askSourceRowOf is a card's source row (ask_source.go), "" for none.
var askSourceRowOf = regexp.MustCompile(`(?s)<div class="[^"]*" data-ask-part="source" data-asks-controls>(.*?)</div>\n`)

// TestALoneAsksInfoSitsInTheSourceRowNotARowOfItsOwn: the v0.250.0 phone
// check (F4): an ask card with no context words drew its ⓘ (where the session
// runs) on a 44px row of its own, one icon at the end of an empty line. It
// moved into the footer, right after "View in session"; that link is now the
// first chip of the ask's source row (ask_source.go), and the ⓘ follows it
// there. Red at origin/main, whose card drew the link and the ⓘ in a footer
// and had no source row.
//
// Controls: a card WITH context words keeps the ⓘ at the end of that line
// (the source row is the chip alone), and a card with no chip keeps the ⓘ's
// row (there is nowhere else to put it).
func TestALoneAsksInfoSitsInTheSourceRowNotARowOfItsOwn(t *testing.T) {
	now := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	const view = "/mirror/view?host=atlas&amp;session=fern"
	ask := func(focus, link string) attentionItem {
		return attentionItem{Kind: attentionKindAsk, Key: "ask-7", AskID: 7, Text: "Per API key or per client IP?",
			Options: []string{"Per API key", "Per client IP"}, Since: now.Add(-11 * time.Minute),
			Focus: focus, target: "tmux fern:1 @ atlas", sessionLink: link}
	}
	trigger := `<button type="button" id="place-ask-7-open"`
	viewLink := regexp.MustCompile(`^<a href="` + regexp.QuoteMeta(view) + `" class="[^"]*" data-asks-view-session>View in session</a>` + regexp.QuoteMeta(trigger))

	lone := askFeedCardHTML(ask("", "/mirror/view?host=atlas&session=fern"), now)
	if strings.Contains(lone, `data-asks-place`) {
		t.Errorf("a card with no context words still draws the ⓘ on a row of its own:\n%s", lone)
	}
	row := askSourceRowOf.FindStringSubmatch(lone)
	if row == nil {
		t.Fatalf("no source row:\n%s", lone)
	}
	if !viewLink.MatchString(row[1]) || strings.Count(lone, trigger) != 1 {
		t.Errorf("the source row is not \"View in session\" then the ⓘ:\n%s", row[1])
	}
	if strings.Contains(lone, `data-asks-footer`) {
		t.Errorf("the card still draws a footer of links:\n%s", lone)
	}

	worded := askFeedCardHTML(ask("Adding rate limits to the public API", "/mirror/view?host=atlas&session=fern"), now)
	if !strings.Contains(worded, `data-asks-place`) || strings.Count(worded, trigger) != 1 {
		t.Errorf("CONTROL: a card with context words lost its ⓘ beside them:\n%s", worded)
	}
	if row := askSourceRowOf.FindStringSubmatch(worded); row == nil || strings.Contains(row[1], trigger) {
		t.Errorf("CONTROL: the ⓘ beside the context words is in the source row too:\n%s", worded)
	}

	unlinked := askFeedCardHTML(ask("", ""), now)
	if !strings.Contains(unlinked, `data-asks-place`) || strings.Count(unlinked, trigger) != 1 {
		t.Errorf("CONTROL: a card with no source chip lost its ⓘ:\n%s", unlinked)
	}
}

// TestTheAskPagesLoneInfoSitsInItsSourceRow: the ask page is the feed's card,
// expanded, and puts a lone ⓘ (no context words) after "View in session" the
// same way — in the source row, under who; the page has no footer of links
// any more. The fixture's asks that name a window carry no context words, so
// each one's ⓘ moves. Red at origin/main (no source row).
func TestTheAskPagesLoneInfoSitsInItsSourceRow(t *testing.T) {
	asks := whereAsks()
	s := whereServer(t, asks...)
	moved := 0
	for _, a := range asks {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("GET", askPagePath(a.ID), nil).WithContext(s.attentionPrincipal(context.Background(), 1))
		s.renderAskPage(rec, r, a)
		body := rec.Body.String()
		if strings.Contains(body, `data-asks-footer`) {
			t.Errorf("ask %d: the page still draws a footer of links", a.ID)
		}
		trigger := regexp.MustCompile(`<button type="button" id="place-[^"]*-open"`).FindString(body)
		if trigger == "" {
			continue
		}
		row := askSourceRowOf.FindStringSubmatch(body)
		if row == nil {
			t.Fatalf("ask %d: no source row:\n%s", a.ID, body)
		}
		if strings.Contains(body, `data-asks-place`) || !strings.Contains(row[1], `data-ask-context>View in session</a>`+trigger) {
			t.Errorf("ask %d: the lone ⓘ is not in the source row after its link:\nrow: %s", a.ID, row[1])
		}
		moved++
	}
	if moved == 0 {
		t.Fatal("CONTROL: no ask in the fixture has an ⓘ — the test sees nothing")
	}
}
