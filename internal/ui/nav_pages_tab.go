package ui

import (
	"io"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE SIDEBAR'S PAGES TAB (nav_tabs.go; internal/api nav_pages.go): the pages
// that changed last, each one link to the page's own view, and "All pages" (the
// Pages page) at the foot. Its rows are the Pages list's own (its pages, its
// order, its access rule), cut to the newest few and drawn compact: a row is
// the page's title and, under it, how long ago it changed and what is worth a
// look (pageBadges: Live, "1 waiting").

// NavPagesTabPath is the Pages tab's partial (internal/api nav_pages.go).
const NavPagesTabPath = "/ui/nav/pages"

// NavPagesListID is the Pages tab's list, which its partial fills. Not
// "sidebar-pages": that is the All pages link's id (nav_pages.go).
const NavPagesListID = "sidebar-pages-list"

// NavPagesLimit is the most pages the tab lists: "All pages" has the rest.
const NavPagesLimit = 20

// navPagesTrigger is the Pages list's hx-trigger. 🔴 NO LIVE EVENT: nothing is
// published when a page changes, so a shown list follows the minute's tick
// (and the resync), and is read again each time the tab is shown.
func navPagesTrigger(overlay bool) string { return navTabListTrigger(NavTabPages, overlay) }

// navPagesSlot is the Pages tab's panel content: the list its partial fills,
// and "All pages" at its foot, outside the list's scroll.
func navPagesSlot(overlay bool, feat Features, activeTab, currentTab string) g.Node {
	return g.Group{
		Div(
			ID("sidebar-pages-box"),
			Class("flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain px-2 pb-2"),
			Div(
				ID(NavPagesListID),
				hx("hx-get", NavPagesTabPath),
				hx("hx-trigger", navPagesTrigger(overlay)),
				hx("hx-swap", "innerHTML"),
				// Its own target, as the Agents list's.
				hx("hx-target", "this"),
				P(g.Attr("data-nav-pages-pending", ""), Class("px-3 py-2 text-xs text-muted"), g.Text("Loading…")),
			),
		),
		Div(Class("shrink-0 border-t border-line p-2"), navAllLink(feat, NavPages, "All pages", activeTab, currentTab)),
	}
}

// NavPage is one page's row in the Pages tab.
type NavPage struct {
	ID int64
	// Title is the page's RAW title (plained here: pageCardTitle).
	Title   string
	Updated time.Time
	// Live is whether a live share link exists; Pending how many wait for the
	// owner's approval.
	Live    bool
	Pending int
}

// NavPagesUnreadText is what the Pages tab says when the pages could not be
// read.
const NavPagesUnreadText = "Your pages could not be read."

// NavPagesList is the Pages tab's rows, in the order given, each a 44px link;
// with none, a line saying there are none. 🔴 failed: the read failed, and the
// tab says so — "No pages yet" is NEVER drawn then
// (TestAFailedPagesReadSaysSo).
func NavPagesList(pages []NavPage, now time.Time, failed bool) g.Node {
	if failed {
		return P(g.Attr("data-nav-pages-error", ""), g.Attr("role", "status"), Class("px-3 py-2 text-xs text-st-error-fg"), g.Text(NavPagesUnreadText))
	}
	if len(pages) == 0 {
		return P(g.Attr("data-nav-pages-empty", ""), Class("px-3 py-2 text-xs text-muted"), g.Text("No pages yet"))
	}
	return Ul(
		g.Attr("aria-label", "Recent pages"),
		Class("flex flex-col gap-0.5 pt-1"),
		g.Map(pages, func(p NavPage) g.Node {
			id := strconv.FormatInt(p.ID, 10)
			marks := strings.Join(pageBadges(PageRowView{Live: p.Live, Pending: p.Pending}), " · ")
			return Li(
				Class("min-w-0"),
				A(
					// A stable id: a refresh keeps a focused row's focus, as
					// the Agents list's (navAgentRow).
					ID("nav-page-"+id),
					Href(PageViewPath(p.ID)),
					hx("hx-boost", "false"),
					g.Attr("data-nav-page", id),
					Class("press flex min-h-[44px] w-full min-w-0 flex-col justify-center rounded-lg px-3 py-1 text-left text-sm font-medium leading-tight transition "+navRowTone(false)),
					Span(g.Attr("data-nav-page-title", ""), Class("truncate"), g.Text(pageCardTitle(p.Title))),
					Span(Class(navTmuxLineClass),
						g.If(!p.Updated.IsZero(), g.Raw(RelativeWhenHTML("", p.Updated, now))),
						g.If(marks != "", Span(g.Attr("data-nav-page-marks", ""), Class("font-medium text-fg2"), g.Text(" · "+marks))),
					),
				),
			)
		}),
	)
}

// RenderNavPages writes NavPagesList.
func RenderNavPages(w io.Writer, pages []NavPage, now time.Time, failed bool) error {
	return NavPagesList(pages, now, failed).Render(w)
}
