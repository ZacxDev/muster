package ui

import (
	"strings"
	"testing"
	"time"
)

// TestThePageSwitcherDrawsItsCards: each card is an option link to the page's
// own view, in the order given, saying its plained title, "#id", "by" its
// maker and how long ago it changed; the current page is the one
// aria-current; the sentinels name the route's further parts; embedded, a card
// opens a new tab; a part has no listbox around it. Literal values throughout.
func TestThePageSwitcherDrawsItsCards(t *testing.T) {
	now := time.Date(2031, 3, 19, 15, 40, 0, 0, time.UTC)
	cards := []PageSwitcherCard{
		{ID: 31, Title: "Budget <review>", Maker: "Fern", Updated: now.Add(-2 * time.Hour), Now: now},
		{ID: 7, Title: "Venue survey", Maker: "", Updated: now.Add(-3 * 24 * time.Hour), Now: now, Current: true},
	}
	got := PageSwitcherHTML(PageSwitcherView{Cards: cards, Before: "/pages/7/switcher?from=0&to=4&dir=before", After: "/pages/7/switcher?from=6&to=9&dir=after"})
	want := `<div role="listbox" id="page-switcher-options" class="psw-opts" aria-label="Pages">` +
		`<div role="none" class="psw-more" data-page-switcher-more="before" data-src="/pages/7/switcher?from=0&amp;to=4&amp;dir=before"></div>` +
		`<a role="option" id="page-switcher-opt-31" class="psw-opt" href="/pages/31/view" tabindex="-1" aria-selected="false" data-page-switcher-page="31">` +
		`<span class="psw-t" data-page-switcher-title>Budget &lt;review&gt;</span><span class="psw-m" data-page-switcher-meta><span class="psw-n">#31</span> · by Fern · ` +
		`<time datetime="2031-03-19T13:40:00Z" data-rel-when="1931694000000" data-rel-when-prefix="Updated ">Updated 2 h ago</time></span></a>` +
		`<a role="option" id="page-switcher-opt-7" class="psw-opt" href="/pages/7/view" tabindex="-1" aria-selected="false" data-page-switcher-page="7" aria-current="page">` +
		`<span class="psw-t" data-page-switcher-title>Venue survey</span><span class="psw-m" data-page-switcher-meta><span class="psw-n">#7</span> · ` +
		`<time datetime="2031-03-16T15:40:00Z" data-rel-when="1931442000000" data-rel-when-prefix="Updated ">Updated 3 days ago</time></span></a>` +
		`<div role="none" class="psw-more" data-page-switcher-more="after" data-src="/pages/7/switcher?from=6&amp;to=9&amp;dir=after"></div></div>`
	if got != want {
		t.Errorf("the switcher's cards:\n got %s\nwant %s", got, want)
	}

	// Embedded: the same cards, each opening a new tab.
	emb := PageSwitcherHTML(PageSwitcherView{Cards: cards, Embed: true})
	if n := strings.Count(emb, ` href="/pages/31/view" target="_blank" rel="noopener" tabindex="-1"`) + strings.Count(emb, ` href="/pages/7/view" target="_blank" rel="noopener" tabindex="-1"`); n != 2 {
		t.Errorf("embedded, %d of 2 cards open a new tab:\n%s", n, emb)
	}
	if strings.Contains(got, `target=`) {
		t.Error("in the view itself a card opens a new tab")
	}

	// A part: the cards alone.
	part := PageSwitcherHTML(PageSwitcherView{Cards: cards[:1], Part: true})
	if strings.Contains(part, `role="listbox"`) || !strings.HasPrefix(part, `<a role="option" id="page-switcher-opt-31"`) {
		t.Errorf("a part: %s", part)
	}

	// Nothing to list: said in words, never an empty listbox.
	if got := PageSwitcherHTML(PageSwitcherView{Searched: true}); got != `<p class="psw-empty" role="status" data-page-switcher-empty>No pages match.</p>` {
		t.Errorf("an empty search: %s", got)
	}
	if got := PageSwitcherHTML(PageSwitcherView{}); got != `<p class="psw-empty" role="status" data-page-switcher-empty>No pages yet.</p>` {
		t.Errorf("no pages: %s", got)
	}
}
