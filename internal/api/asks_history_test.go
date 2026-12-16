package api

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// ONE FEED AND A HISTORY (asks_history.go): the Asks page is one feed — no
// tabs, no filter chips, its search kept — and a History link at its top
// opens Done, the decided drafts, Nudges and the Log. Every old ?tab= link
// still lands: what was waiting on the feed, what is no longer waiting on
// History at its tab, the rest of its query kept. Paths and values are
// literals: these pin the contract a phone's old notification relies on.

// TestEveryOldTabLinkLandsWhereItNowLives: GET /attention with each old
// ?tab= value — the feed's (drawn, 200) or a 302 to the History page on its
// tab with the rest of the query. RED at origin/main: every one drew the
// page on that tab (200).
func TestEveryOldTabLinkLandsWhereItNowLives(t *testing.T) {
	s, ts := attentionServer(t, &fakeMirror{})
	for _, c := range []struct{ query, to string }{
		// What is waiting: the feed itself.
		{"", ""},
		{"?tab=open", ""},
		{"?tab=ask", ""},
		{"?tab=drafts", ""},
		{"?tab=drafts&draft=9", ""},
		{"?tab=junk", ""},
		// What is no longer waiting: History, at its tab, the query kept.
		{"?tab=done", "/attention/history?tab=done"},
		{"?tab=answered", "/attention/history?tab=done"},
		{"?tab=done&before=1797000000000-12", "/attention/history?before=1797000000000-12&tab=done"},
		{"?tab=archived", "/attention/history?tab=archived"},
		{"?tab=archived&draft=9", "/attention/history?draft=9&tab=archived"},
		{"?tab=nudges", "/attention/history?tab=nudges"},
		{"?tab=log", "/attention/history?tab=log"},
		{"?tab=log&kind=attention_ask&since=7d", "/attention/history?kind=attention_ask&since=7d&tab=log"},
	} {
		resp, body := mirrorGet(t, s, ts, "/attention"+c.query)
		if c.to == "" {
			if resp.StatusCode != http.StatusOK || !strings.Contains(body, `data-testid="attention-page"`) {
				t.Errorf("/attention%s: %d, want the feed drawn", c.query, resp.StatusCode)
			}
			continue
		}
		if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != c.to {
			t.Errorf("/attention%s: %d to %q, want 302 to %q", c.query, resp.StatusCode, resp.Header.Get("Location"), c.to)
		}
	}
	// The History page itself: Done selected by default, each tab by name.
	for _, c := range []struct{ query, tab string }{{"", "done"}, {"?tab=done", "done"}, {"?tab=answered", "done"}, {"?tab=junk", "done"}} {
		resp, body := mirrorGet(t, s, ts, "/attention/history"+c.query)
		sel := regexp.MustCompile(`<button[^>]* id="asks-tabs-tab-([a-z]+)"[^>]*aria-selected="true"`).FindStringSubmatch(body)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, `data-testid="asks-history-page"`) || sel == nil || sel[1] != c.tab {
			t.Errorf("/attention/history%s: %d, selected %v, want the History page on %s", c.query, resp.StatusCode, sel, c.tab)
		}
	}
}

// TestTheFeedHasNoTabsNoChipsAndAHistoryLink: the feed draws no tab strip,
// no filter chip row and no tab swipe; it keeps its search box and its open
// count, and its heading ends with History, a link to the History page. RED
// at origin/main: the page was tabs, with chips and a swipe.
func TestTheFeedHasNoTabsNoChipsAndAHistoryLink(t *testing.T) {
	s, ts := attentionServer(t, &fakeMirror{})
	_, page := mirrorGet(t, s, ts, "/attention")
	for _, bad := range []string{`id="asks-tabs"`, `role="tablist" aria-label="Asks"`, "data-asks-chips", "data-asks-chip=", "data-asks-swipe", "data-tab-swipe=\"asks-tabs\"", `id="attention-answered"`} {
		if strings.Contains(page, bad) {
			t.Errorf("the feed draws %q", bad)
		}
	}
	for _, want := range []string{`<a href="/attention/history" class="`, `data-asks-history-link>History</a>`, `data-asks-search`, `data-asks-open-count`, `id="attention-items"`, `id="asks-drafts-pending"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the feed lacks %q", want)
		}
	}
	// The link is in the heading's row, before the search box.
	head := regexp.MustCompile(`(?s)>Asks</h1>.*?</div>`).FindString(page)
	if !strings.Contains(head, "data-asks-history-link") || strings.Index(head, "data-asks-history-link") > strings.Index(head, "data-asks-search") {
		t.Errorf("History is not in the heading before the search box:\n%s", head)
	}
}
