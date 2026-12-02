package ui

import (
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/pages"
)

// THE PAGE SWITCHER'S CARDS (the owner's page view: the ▾ after "Pages" in
// its header, internal/pages render.go). The view's shell fetches them when
// the switcher is OPENED (internal/api handlePageSwitcher), never on render,
// and puts them in its list as they come. Each card is a page of the Pages
// list — the same pages, in the same order, under the same search — saying
// its title, its number, who made it and how long ago it changed
// (RelativeWhenHTML), and opening the page's own view.
//
// The shell does not load the app's stylesheet: the classes here are the
// shell's own (pages.shellCSS, the psw- rules).

// PageSwitcherListID is the listbox's element id (the search box's
// aria-controls).
const PageSwitcherListID = pages.SwitcherListID

// PageSwitcherCard is one page as the switcher draws it.
type PageSwitcherCard struct {
	ID int64
	// Title is the page's RAW title (plained here: pageCardTitle).
	Title string
	// Maker names who made the page, as its Pages row does; "" draws no "by".
	Maker   string
	Updated time.Time
	// Now is what Updated is told against (RelativeWhen).
	Now time.Time
	// Current is the page the switcher was opened from: aria-current, and
	// where the list is scrolled to on open.
	Current bool
}

// PageSwitcherView is one answer of the switcher's route.
type PageSwitcherView struct {
	Cards []PageSwitcherCard
	// Embed: the view is framed in a session's panel, whose frame may not
	// navigate to another page (its header names the page it opened): a card
	// opens the page's full view in a new tab, as the shell's other links to
	// muster's screens do there (pages.ShellView.Embed).
	Embed bool
	// Before and After are the route's addresses of the cards above and below
	// these, "" when there are none: a sentinel the shell loads as it scrolls
	// near it.
	Before, After string
	// Part: these cards are a further part of a list already drawn (a
	// sentinel's load), so no listbox around them and no "No pages match.".
	Part bool
	// Searched: the answer is a search's (its empty list says so).
	Searched bool
}

// PageSwitcherOptionID is card id's option element id
// (aria-activedescendant).
func PageSwitcherOptionID(id int64) string { return "page-switcher-opt-" + strconv.FormatInt(id, 10) }

// PageSwitcherHTML is v's markup: a listbox of option links, or — with no
// cards at all — a line saying so.
func PageSwitcherHTML(v PageSwitcherView) string {
	esc := html.EscapeString
	var b strings.Builder
	if !v.Part {
		if len(v.Cards) == 0 {
			msg := "No pages yet."
			if v.Searched {
				msg = "No pages match."
			}
			return `<p class="psw-empty" role="status" data-page-switcher-empty>` + msg + `</p>`
		}
		b.WriteString(`<div role="listbox" id="` + PageSwitcherListID + `" class="psw-opts" aria-label="Pages">`)
	}
	more := func(dir, href string) {
		if href != "" {
			b.WriteString(`<div role="none" class="psw-more" data-page-switcher-more="` + dir + `" data-src="` + esc(href) + `"></div>`)
		}
	}
	more("before", v.Before)
	target := ""
	if v.Embed {
		target = ` target="_blank" rel="noopener"`
	}
	for _, c := range v.Cards {
		sid := strconv.FormatInt(c.ID, 10)
		cur := ""
		if c.Current {
			cur = ` aria-current="page"`
		}
		b.WriteString(`<a role="option" id="` + PageSwitcherOptionID(c.ID) + `" class="psw-opt" href="` + esc(PageViewPath(c.ID)) + `"` + target +
			` tabindex="-1" aria-selected="false" data-page-switcher-page="` + sid + `"` + cur + `>`)
		b.WriteString(`<span class="psw-t" data-page-switcher-title>` + esc(pageCardTitle(c.Title)) + `</span>`)
		b.WriteString(`<span class="psw-m" data-page-switcher-meta><span class="psw-n">#` + sid + `</span>`)
		if c.Maker != "" {
			b.WriteString(` · by ` + esc(c.Maker))
		}
		if !c.Updated.IsZero() {
			b.WriteString(` · ` + RelativeWhenHTML(PageUpdatedPrefix, c.Updated, c.Now))
		}
		b.WriteString(`</span></a>`)
	}
	more("after", v.After)
	if !v.Part {
		b.WriteString(`</div>`)
	}
	return b.String()
}

// PageSwitcherPath is the switcher's route for the view of page id: GET,
// ?q= the Pages list's search (internal/api pages_search.go), ?embed=1 when
// the view is framed in a session's panel.
func PageSwitcherPath(id int64) string { return pageBase(id) + "/switcher" }
