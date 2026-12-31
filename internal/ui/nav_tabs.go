package ui

import (
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE SIDEBAR'S TABS (operator decisions): the middle of the sidebar — between
// its header (the server switcher, search, close) and the collapsed "More" at
// its foot — is three lists, one at a time, under a tab bar:
//
//   - Agents: the Officers section (nav_officers.go: one row per officer, a
//     waiting one marked) and, under it, the agent list (nav_agents.go), with
//     no officer in it;
//   - Asks: the open asks, compact, each opening its ask, and "All asks" at
//     the foot (the Asks page). The Asks link left "More" for it;
//   - Pages: the viewer's newest pages (nav_pages_tab.go), each opening its
//     page, and "All pages" at the foot (the Pages page). The Pages link left
//     "More" for it.
//
// Officers had a tab of their own before; Pages took its place, because three
// tabs are what the bar's width holds.
//
// 🔴 A TAB NOT IN USE IS NOT DRAWN (NavTabKeys): Asks without the attention
// queue (Features.Attention), Pages without shareable pages (Features.Pages).
// With one tab left there is NO tab bar at all: the Agents list (and the
// Officers section, when there is one) is drawn as it always was, head and
// all, and no tab script is loaded (TestTheSidebarsTabsAreTheFeaturesInUse).
//
// 🔴 IT IS THE APP'S ONE TABS COMPONENT (tabs.go's Tabs), NOT A NEW ONE: a real
// tablist — roving tabindex, the arrow keys, Home and End — so the keyboard
// contract it states is the one its script keeps. The More links below stay
// plain links with no tab roles (sidebarIn's long comment says why): they go
// to other pages, these switch lists of one panel.
//
// THE CHOICE IS REMEMBERED PER BROWSER (tabs.go's "muster:tabs:" + navTabsKey,
// every storage access in try/catch, so storage that throws leaves the first
// tab). The server always draws Agents selected; the script restores a stored
// tab only when that tab is drawn, so a remembered tab that is not drawn — its
// feature turned off, or "officers", the tab that is gone — falls back to
// Agents with nothing to clean up.
//
// THE COUNTS ON THE TABS, each hidden at zero, each kept live by what already
// refreshes its list:
//
//   - Agents: its rows waiting on the operator AND what its Officers section
//     says waits (navLists.waiting), so a waiting officer shows on the tab
//     whether the section is open or shut. It comes from the ONE build the
//     lists are drawn from (navBuild), so a count and its list cannot
//     disagree — drawn with the page (Features.NavFirst), then with every
//     refresh of the list's partial (NavAgentsPath), out of band
//     (navListsOOB).
//   - Asks: THE ONE OPEN COUNT (internal/api asks_count.go), the slot that
//     sat on More's header before (attentionBadgeSlot), moved to the tab: the
//     same route, the same triggers.
//   - Pages: none. A page waits on nobody; a share link that waits for an
//     approval is an ask, and counted there.
//
// 🔴 WHEN EACH LIST LOADS — NO READ IS ADDED IN FRONT OF A PAGE'S FIRST BYTE:
//
//   - Agents and the Officers section: ONE request, the one the Agents list
//     always made (navAgentsTrigger: only while the rail or the drawer can be
//     seen). Its answer fills the Agents list and, out of band, the section:
//     its roster is read by that request anyway (internal/api navListExtras).
//     A page that draws the lists from its own build (Features.NavFirst) draws
//     both.
//   - Asks and Pages: each its OWN request (NavAsksPath, NavPagesTabPath),
//     made only once its tab is shown and the sidebar can be seen
//     (navTabListTrigger) — on load when it is the tab restored, else when it
//     is first chosen — then refreshed while it stays shown. A sidebar whose
//     tab is never opened never reads that list.
//
// 🔴 OLD DOCUMENTS (NavDrawn): a page drawn before the Officers tab went keeps
// asking with "officers" among its tabs until it is reloaded. It is answered
// as it always was — the Officers list and both counts, the officers not in
// the Agents count — and never with a part it has no element for.
//
// 🔴 THE SWIPE: on a phone a sideways swipe inside the tab panels moves to the
// next or previous tab (tab_swipe.go, the app's one tab swipe, locked to an
// axis so a vertical scroll never switches a tab). It shares that area with
// the drawer's close swipe (components.go's touch block), so the precedence is
// stated once there: inside the panels the swipe is the tab's whenever it can
// move a tab — a left swipe on the LAST tab cannot, and closes the drawer as
// it does anywhere else in the sidebar; a swipe from the header, the tab bar
// or More is the close swipe as before.
//
// 🔴 LAYOUT: the tab bar is a fixed-height row drawn with the sidebar, and the
// panels share the flex-1 middle the list had — so rows arriving in any panel
// move nothing (e2e/tests/cls.spec.ts); the Officers section reserves its
// rows' height before they arrive (navOfficersPending). Every tab is a 44px
// target, and the three labels with their counts fit the rail's 18rem (w-72)
// and a phone's 85vw at 360px: the tabs share the bar's width equally with
// tighter padding than a page's tabs (navTabBarClass).

// NavTabsID names the sidebar's tablist: its tabs are NavTabsID+"-tab-<key>",
// its panels NavTabsID+"-panel-<key>" (tabs.go).
const NavTabsID = "sidebar-tabs"

// navTabsKey is what the sidebar's chosen tab is stored under (tabs.go:
// "muster:tabs:sidebar").
const navTabsKey = "sidebar"

// The sidebar's tabs, in their order.
const (
	NavTabAgents = "agents"
	NavTabAsks   = "asks"
	NavTabPages  = "pages"
)

// NavTabOfficersOld is the tab officers had before they became a section of
// the Agents tab. Nothing draws it; a document drawn before still names it
// (NavDrawn).
const NavTabOfficersOld = "officers"

// navOfficersPart is what a sidebar that drew the Officers SECTION adds to its
// NavTabsParam: not a tab, and never the old tab's key, so the partial can
// tell the two documents apart.
const navOfficersPart = "officers-section"

// NavTabsAreaID is the panels' swipe area (TabSwipeAttr).
const NavTabsAreaID = "sidebar-tabs-area"

// NavAsksListID is the Asks tab's list, which its partial (NavAsksPath) fills.
const NavAsksListID = "sidebar-asks-list"

// NavAsksPath is the Asks tab's partial (internal/api nav_asks.go).
const NavAsksPath = "/ui/nav/asks"

// NavTabKeys is the sidebar's tabs, in order, for a server that serves the
// attention queue (attention) and shareable pages (pages). 🔴 THE ONE RULE for
// which tabs exist.
func NavTabKeys(attention, pages bool) []string {
	keys := []string{NavTabAgents}
	if attention {
		keys = append(keys, NavTabAsks)
	}
	if pages {
		keys = append(keys, NavTabPages)
	}
	return keys
}

// NavTabsParam is the query parameter the Agents list's request names what
// its sidebar drew by (hx-vals on the list, navTabsVals): a comma-separated
// list of tab keys, and navOfficersPart.
const NavTabsParam = "tabs"

// NavDrawn is what a sidebar drew: its tabs, and where its officers are. The
// Agents list's partial is built for it (RenderNavAgentsWithOfficers).
type NavDrawn struct {
	// Tabs are the drawn tabs' keys, in order, Agents always first. An old
	// document's hold NavTabOfficersOld.
	Tabs []string
	// Officers: it drew the Officers section.
	Officers bool
}

// oldOfficersTab is whether the sidebar is an old document's, with an
// Officers tab.
func (d NavDrawn) oldOfficersTab() bool { return slices.Contains(d.Tabs, NavTabOfficersOld) }

// navTabsVals is the Agents list's hx-vals for a sidebar that drew d.
func navTabsVals(d NavDrawn) string {
	parts := slices.Clone(d.Tabs)
	if d.Officers {
		parts = append(parts, navOfficersPart)
	}
	return `{"` + NavTabsParam + `":"` + strings.Join(parts, ",") + `"}`
}

// NavDrawnTabs reads a NavTabsParam value back into what a sidebar drew:
// known names only, Agents always among the tabs. ok is false for an absent
// value (a request from no sidebar): the caller then takes the server's own
// set (NavTabKeys).
func NavDrawnTabs(v string) (d NavDrawn, ok bool) {
	if strings.TrimSpace(v) == "" {
		return NavDrawn{}, false
	}
	seen := map[string]bool{}
	for _, k := range strings.Split(v, ",") {
		seen[strings.TrimSpace(k)] = true
	}
	d.Tabs = []string{NavTabAgents}
	for _, k := range []string{NavTabOfficersOld, NavTabAsks, NavTabPages} {
		if seen[k] {
			d.Tabs = append(d.Tabs, k)
		}
	}
	d.Officers = seen[navOfficersPart] && !seen[NavTabOfficersOld]
	return d, true
}

// drawnOfficers is officers when the sidebar has a place for their rows (the
// section, or an old document's tab), else none — so without one every
// officer instance stays an Agents row (RenderNavAgentsWithOfficers' header).
// The ONE rule the page's first build (navMiddle) and the partial take it by.
func (d NavDrawn) drawnOfficers(officers []NavOfficer) []NavOfficer {
	if d.Officers || d.oldOfficersTab() {
		return officers
	}
	return nil
}

// navDrawn is what a document with these features draws.
func navDrawn(feat Features) NavDrawn {
	return NavDrawn{Tabs: NavTabKeys(feat.Attention, feat.Pages), Officers: feat.Officers && feat.OfficerRows}
}

// navTabPanelID is tab key's panel (tabs.go's id scheme).
func navTabPanelID(key string) string { return NavTabsID + "-panel-" + key }

// navTabCountID is the Agents tab's count element (and, on an old document, the
// Officers tab's).
func navTabCountID(key string) string { return "sidebar-tab-count-" + key }

// navTabBarClass is the tab bar's row: fixed height (the tabs' 44px and the
// rule under them), drawn with the sidebar. 🔴 ITS TABS SHARE THE WIDTH
// EQUALLY AND TAKE px-1.5, NOT THE COMPONENT'S px-3: three labels and three
// counts must fit 18rem, the rail's width and the drawer's at a 360px phone
// (85vw is wider there). The tabs are the bar's only buttons, so the
// descendant variant reaches exactly them.
const navTabBarClass = "flex shrink-0 border-b border-line px-1 [&_button]:flex-1 [&_button]:justify-center [&_button]:px-1.5"

// navMiddle is the sidebar's middle: the Agents panel alone when it is the only
// tab, else the tab bar over the lists' panels. activeTab and currentTab are
// sidebarIn's (the "All asks" and "All pages" links are those pages' nav
// entries).
func navMiddle(overlay bool, feat Features, activeTab, currentTab string) g.Node {
	d := navDrawn(feat)
	var built *navLists
	if first := feat.NavFirst; first != nil {
		b := navBuild(first.List, first.Mirrors, d.drawnOfficers(first.Officers), first.CurrentURL, first.Now)
		built = &b
	}
	if len(d.Tabs) < 2 {
		if !d.Officers {
			return navAgentsSlot(overlay, feat, built, d)
		}
		// The section over the list, in the middle's own box: what the
		// section's share of the height is measured against.
		return Div(Class("flex min-h-0 flex-1 flex-col"), navAgentsPanel(overlay, feat, built, d))
	}
	var tabs []Tab
	for _, k := range d.Tabs {
		switch k {
		case NavTabAgents:
			n := 0
			if built != nil {
				n = built.waiting()
			}
			tabs = append(tabs, Tab{ID: k, Label: "Agents", Count: navTabCount(k, n, false), Panel: navAgentsPanel(overlay, feat, built, d)})
		case NavTabAsks:
			tabs = append(tabs, Tab{ID: k, Label: "Asks", Count: attentionBadgeSlotIn("ml-1 inline-flex"), Panel: navAsksSlot(overlay, feat, activeTab, currentTab)})
		case NavTabPages:
			tabs = append(tabs, Tab{ID: k, Label: "Pages", Panel: navPagesSlot(overlay, feat, activeTab, currentTab)})
		}
	}
	set := Tabs(NavTabsID, navTabsKey, "Sidebar lists", tabs...)
	return g.Group{
		Div(ID("sidebar-tabbar"), Class(navTabBarClass), set.List),
		Div(ID(NavTabsAreaID), g.Attr(TabSwipeAttr, NavTabsID), Class("flex min-h-0 flex-1 flex-col"), set.Panels),
		tabsScript(),
		tabSwipeScript(),
	}
}

// navAgentsPanel is the Agents tab's content: the Officers section, when the
// viewer can see an officer, then the agent list's own scroll box beside it.
func navAgentsPanel(overlay bool, feat Features, built *navLists, d NavDrawn) g.Node {
	if !d.Officers {
		return navAgentsSlot(overlay, feat, built, d)
	}
	return g.Group{navOfficersSection(built, feat.OfficerCount), navAgentsSlot(overlay, feat, built, d)}
}

// navTabCount is a tab's count: n, hidden at zero, its words for a screen
// reader ("2 waiting on you"). oob marks it for an out-of-band swap
// (navListsOOB). It carries no htmx wiring: the Agents list's partial replaces
// it whole.
func navTabCount(key string, n int, oob bool) g.Node {
	c := strconv.Itoa(n)
	shown := c
	if n > 99 {
		shown = "99+"
	}
	return Span(
		ID(navTabCountID(key)),
		g.Attr("data-nav-tab-count", key),
		g.Attr("data-count", c),
		g.If(oob, hx("hx-swap-oob", "outerHTML")),
		g.If(n <= 0, g.Attr("hidden", "")),
		Class("ml-1 inline-flex h-[1.125rem] min-w-[1.125rem] items-center justify-center rounded-full bg-accent px-1 text-[11px] font-semibold leading-none text-on-accent"),
		Span(g.Attr("aria-hidden", "true"), g.Text(shown)),
		g.If(n > 0, Span(Class("sr-only"), g.Text(", "+c+" waiting on you"))),
	)
}

// navListsOOB is what the Agents list's partial adds for a sidebar that drew
// d (NavDrawnTabs): with a tab bar the Agents count, and with officers their
// rows and what is said of them — each swapped by id, out of band, so the one
// request refreshes them all. 🔴 Only parts d has an element for: an
// out-of-band part with nowhere to land is an htmx error.
func navListsOOB(b navLists, d NavDrawn) g.Node {
	var out g.Group
	old := d.oldOfficersTab()
	if len(d.Tabs) > 1 {
		n := b.waiting()
		if old {
			// Its Officers tab counts the officers itself.
			n = b.agentsWaiting
		}
		out = append(out, navTabCount(NavTabAgents, n, true))
	}
	if !old && !d.Officers {
		return out
	}
	// A roster that has emptied since says so, rather than keeping rows of
	// officers that are gone. (The section then hides: navOfficersSection.)
	var rows g.Node = b.officers
	if rows == nil {
		rows = P(g.Attr("data-nav-officers-empty", ""), Class("px-3 py-2 text-xs text-muted"), g.Text("No officers"))
	}
	out = append(out, Div(ID(NavOfficersListID), hx("hx-swap-oob", "innerHTML"), rows))
	if old {
		return append(out, navTabCount(NavTabOfficersOld, b.officersWaiting, true))
	}
	return append(out, navOfficersCount(b.officerCount, true), navOfficersNeed(b.officersWaiting, true))
}

// navTabListShownJS is a lazy tab list's filter: its panel is shown (no
// [hidden] ancestor) and the sidebar can be seen (navShownJS).
const navTabListShownJS = "!this.closest('[hidden]')&&(" + navShownJS + ")"

// navTabListTrigger is the hx-trigger of the list in tab key that loads on its
// own (Asks, Pages; the header's "when each list loads"): on load, on its panel
// being shown (TabShownEvent) and on each open of the drawer — each only while
// its panel is shown and the sidebar can be seen — then, on a page with the
// rail, live (the list's own refresh events, as "name[f] from:… delay:…" with
// f standing for the filter), the resync and a minute's tick, each filtered
// the same way. An overlay page's sidebar (the Rendered view, the terminal)
// reads it on being opened or chosen only, as its Agents list does
// (navAgentsOverlayTrigger).
func navTabListTrigger(key string, overlay bool, live ...string) string {
	f := "[" + navTabListShownJS + "]"
	parts := []string{
		"load" + f,
		TabShownEvent + f + " from:#" + navTabPanelID(key),
		NavOpenEvent + "[!this.closest('[hidden]')] from:document",
	}
	if !overlay {
		for _, l := range live {
			parts = append(parts, strings.Replace(l, "[f]", f, 1))
		}
		parts = append(parts, "muster:resync"+f+" from:body", "every 60s [("+navTabListShownJS+")&&!document.hidden]")
	}
	return strings.Join(parts, ", ")
}

// navAsksTrigger is the Asks list's: refreshed on the queue's events.
func navAsksTrigger(overlay bool) string {
	return navTabListTrigger(NavTabAsks, overlay,
		"sse:attention_queue.changed[f] from:body delay:50ms",
		"asks:changed[f] from:document delay:50ms")
}

// navAsksSlot is the Asks tab's panel content: the list its partial fills, and
// "All asks" — the Asks page — at its foot, outside the list's scroll, so it is
// always one tap away.
func navAsksSlot(overlay bool, feat Features, activeTab, currentTab string) g.Node {
	return g.Group{
		Div(
			ID("sidebar-asks"),
			Class("flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain px-2 pb-2"),
			Div(
				ID(NavAsksListID),
				hx("hx-get", NavAsksPath),
				hx("hx-trigger", navAsksTrigger(overlay)),
				hx("hx-swap", "innerHTML"),
				// Its own target, as the Agents list's.
				hx("hx-target", "this"),
				P(g.Attr("data-nav-asks-pending", ""), Class("px-3 py-2 text-xs text-muted"), g.Text("Loading…")),
			),
		),
		Div(Class("shrink-0 border-t border-line p-2"), navAllLink(feat, NavAttention, "All asks", activeTab, currentTab)),
	}
}

// navAllLink is a tab's "All …" link at its foot: the page's own nav entry
// (navPages' entry, so the palette and the sidebar keep ONE list of pages),
// worded for where it sits.
func navAllLink(feat Features, entry, label, activeTab, currentTab string) g.Node {
	for _, p := range navPages(feat) {
		if p.Kind == navTabFoot && p.Entry == entry {
			p.Label = label
			return navPageLink(p, activeTab, currentTab, false)
		}
	}
	return nil
}

// NavAsk is one open ask's row in the sidebar's Asks tab, composed by
// internal/api's nav asks (the ONE open set the Asks count counts).
type NavAsk struct {
	// Key is the item's key (its row's id is "nav-ask-"+Key).
	Key string
	// Who is who asks, as the Asks page's card heads it.
	Who string
	// Text is the question (or what the session waits on), cut to one line
	// here (navAskLine).
	Text string
	// Href is where a tap opens it: where the Asks page links the item.
	Href string
	// Since is when it started waiting, Age that in the Asks page's words.
	Since time.Time
	Age   string
}

// navAskLineMax bounds a row's line in runes: the row shows one line, cut to
// its width by CSS; this only keeps a long question from being sent whole.
const navAskLineMax = 160

// navAskLine is a question cut to one line: its first line that has text, its
// runs of space made one, and at most navAskLineMax runes (with "…" when cut).
func navAskLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.Join(strings.Fields(l), " ")
		if l == "" {
			continue
		}
		if utf8.RuneCountInString(l) > navAskLineMax {
			r := []rune(l)
			l = strings.TrimSpace(string(r[:navAskLineMax])) + "…"
		}
		return l
	}
	return ""
}

// NavAsksUnreadText is what the Asks tab says when part of the queue could
// not be read: the Asks page's own sentence for it.
const NavAsksUnreadText = "Part of the queue could not be read."

// NavAsksList is the Asks tab's rows: one per open ask, newest first as given
// — who asks, the question cut to one line, its age — each one link, 44px
// tall; or, with none, a line saying nothing waits. 🔴 failed: part of the
// read failed — the rows are what could be read, under a line saying so, and
// "Nothing is waiting on you" is NEVER drawn then: an empty list from a failed
// read is not an empty queue (TestAFailedAsksReadSaysSo).
func NavAsksList(asks []NavAsk, failed bool) g.Node {
	var unread g.Node
	if failed {
		unread = P(g.Attr("data-nav-asks-error", ""), g.Attr("role", "status"), Class("px-3 py-2 text-xs text-st-error-fg"), g.Text(NavAsksUnreadText))
	}
	if len(asks) == 0 {
		if failed {
			return unread
		}
		return P(g.Attr("data-nav-asks-empty", ""), Class("px-3 py-2 text-xs text-muted"), g.Text("Nothing is waiting on you"))
	}
	return g.Group{unread, Ul(
		g.Attr("aria-label", "Open asks"),
		Class("flex flex-col gap-0.5 pt-1"),
		g.Map(asks, func(a NavAsk) g.Node {
			return Li(
				Class("min-w-0"),
				A(
					ID("nav-ask-"+a.Key),
					Href(a.Href),
					hx("hx-boost", "false"),
					g.Attr("data-nav-ask", a.Key),
					Class("press flex min-h-[44px] w-full min-w-0 items-center gap-2 rounded-lg px-3 py-1 text-left text-sm font-medium transition "+navRowTone(false)),
					Span(
						Class("flex min-w-0 flex-1 flex-col leading-tight"),
						Span(g.Attr("data-nav-ask-who", ""), Class("truncate"), g.Text(a.Who)),
						g.If(a.Text != "", Span(g.Attr("data-nav-ask-text", ""), Class(navTmuxLineClass), g.Text(navAskLine(a.Text)))),
					),
					g.If(a.Age != "", Time(g.Attr("data-nav-ask-age", ""), g.Attr("datetime", a.Since.UTC().Format(time.RFC3339)),
						Class("shrink-0 self-start pt-1 text-[11px] font-normal tabular-nums text-muted"), g.Text(a.Age))),
				),
			)
		}),
	)}
}

// RenderNavAsks writes NavAsksList.
func RenderNavAsks(w io.Writer, asks []NavAsk, failed bool) error {
	return NavAsksList(asks, failed).Render(w)
}
