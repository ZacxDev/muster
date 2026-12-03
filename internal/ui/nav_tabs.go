package ui

import (
	"io"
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
//   - Agents: the agent list (nav_agents.go), with no officer in it;
//   - Officers: one row per officer (nav_officers.go), a waiting one marked;
//   - Asks: the open asks, compact, each opening its ask, and "All asks" at
//     the foot (the Asks page). The Asks link left "More" for it.
//
// 🔴 A TAB NOT IN USE IS NOT DRAWN (NavTabKeys): Asks without the attention
// queue (Features.Attention), Officers without officers (Features.Officers) or
// when the viewer can see none (Features.OfficerRows). With one tab left there
// is NO tab bar at all: the Agents list is drawn as it always was, head and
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
// tab only when that tab is drawn, so a remembered tab that is now hidden
// (its feature turned off) falls back to Agents with nothing to clean up.
//
// THE COUNTS ON THE TABS, each hidden at zero, each kept live by what already
// refreshes its list:
//
//   - Agents: its rows waiting on the operator; Officers: its officers marked
//     waiting. Both come from the ONE build the Agents list is drawn from
//     (navBuild), so a count and its list cannot disagree — drawn with the
//     page (Features.NavFirst), then with every refresh of the list's partial
//     (NavAgentsPath), out of band (navListsOOB).
//   - Asks: THE ONE OPEN COUNT (internal/api asks_count.go), the slot that
//     sat on More's header before (attentionBadgeSlot), moved to the tab: the
//     same route, the same triggers.
//
// 🔴 WHEN EACH LIST LOADS — NO READ IS ADDED IN FRONT OF A PAGE'S FIRST BYTE:
//
//   - Agents and Officers: ONE request, the one the Agents list always made
//     (navAgentsTrigger: only while the rail or the drawer can be seen). Its
//     answer fills the Agents tab and, out of band, the Officers tab — so the
//     Officers list loads with the Agents list's own refresh, shown or not:
//     its roster is read by that request anyway (internal/api navListExtras),
//     and a second request for it would read the same entries again. A page
//     that draws the lists from its own build (Features.NavFirst) draws both.
//   - Asks: its OWN request (NavAsksPath), made only once its tab is shown and
//     the sidebar can be seen (navAsksTrigger) — on load when it is the tab
//     restored, else when it is first chosen — then refreshed on the queue's
//     events while it stays shown. A sidebar whose Asks tab is never opened
//     never reads the asks list: it is a read of the hub and the queue that
//     no other part of the sidebar needs.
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
// move nothing (e2e/tests/cls.spec.ts). Every tab is a 44px target, and the
// three labels with their counts fit the rail's 18rem (w-72) and a phone's
// 85vw at 360px: the tabs share the bar's width equally with tighter padding
// than a page's tabs (navTabBarClass).

// NavTabsID names the sidebar's tablist: its tabs are NavTabsID+"-tab-<key>",
// its panels NavTabsID+"-panel-<key>" (tabs.go).
const NavTabsID = "sidebar-tabs"

// navTabsKey is what the sidebar's chosen tab is stored under (tabs.go:
// "muster:tabs:sidebar").
const navTabsKey = "sidebar"

// The sidebar's tabs, in their order.
const (
	NavTabAgents   = "agents"
	NavTabOfficers = "officers"
	NavTabAsks     = "asks"
)

// NavTabsAreaID is the panels' swipe area (TabSwipeAttr).
const NavTabsAreaID = "sidebar-tabs-area"

// NavOfficersListID is the Officers tab's list: filled from the page's build
// or, out of band, by the Agents list's partial (navListsOOB).
const NavOfficersListID = "sidebar-officers-list"

// NavOfficersPanelID is the Officers tab's scroll box around that list. Not
// "sidebar-officers": that is the Officers link's id (nav_pages.go), and both
// are on every page that draws the tab.
const NavOfficersPanelID = "sidebar-officers-panel"

// NavAsksListID is the Asks tab's list, which its partial (NavAsksPath) fills.
const NavAsksListID = "sidebar-asks-list"

// NavAsksPath is the Asks tab's partial (internal/api nav_asks.go).
const NavAsksPath = "/ui/nav/asks"

// NavTabKeys is the sidebar's tabs, in order, for a server that serves the
// attention queue (attention) and a viewer who can see an officer (officers).
// 🔴 THE ONE RULE for which tabs exist: the sidebar draws these, and the
// Agents list's partial (internal/api handleNavAgents) sends the other tabs'
// parts out of band only to a sidebar that has them.
func NavTabKeys(attention, officers bool) []string {
	keys := []string{NavTabAgents}
	if officers {
		keys = append(keys, NavTabOfficers)
	}
	if attention {
		keys = append(keys, NavTabAsks)
	}
	return keys
}

// NavTabsParam is the query parameter the Agents list's request names the
// tabs its sidebar drew by (hx-vals on the list, navTabsVals): a
// comma-separated list of tab keys.
const NavTabsParam = "tabs"

// navTabsVals is the Agents list's hx-vals for the drawn tabs keys.
func navTabsVals(keys []string) string {
	return `{"` + NavTabsParam + `":"` + strings.Join(keys, ",") + `"}`
}

// NavDrawnTabs reads a NavTabsParam value back into the tabs a sidebar drew,
// in their order, known keys only — Agents always among them. ok is false
// for an absent value (a request from no sidebar, or a document drawn before
// the parameter): the caller then takes the server's own set (NavTabKeys).
func NavDrawnTabs(v string) (keys []string, ok bool) {
	if strings.TrimSpace(v) == "" {
		return nil, false
	}
	seen := map[string]bool{}
	for _, k := range strings.Split(v, ",") {
		seen[strings.TrimSpace(k)] = true
	}
	keys = []string{NavTabAgents}
	for _, k := range []string{NavTabOfficers, NavTabAsks} {
		if seen[k] {
			keys = append(keys, k)
		}
	}
	return keys, true
}

// navDrawnOfficers is officers when the drawn tabs hold an Officers tab, else
// none — so with no Officers tab every officer instance stays an Agents row
// (RenderNavAgentsWithOfficers' header). The ONE rule the page's first build
// (navMiddle) and the partial (RenderNavAgentsWithOfficers) take it by.
func navDrawnOfficers(drawn []string, officers []NavOfficer) []NavOfficer {
	for _, k := range drawn {
		if k == NavTabOfficers {
			return officers
		}
	}
	return nil
}

// navTabKeys is NavTabKeys for a document's features.
func navTabKeys(feat Features) []string {
	return NavTabKeys(feat.Attention, feat.Officers && feat.OfficerRows)
}

// navTabPanelID is tab key's panel (tabs.go's id scheme).
func navTabPanelID(key string) string { return NavTabsID + "-panel-" + key }

// navTabCountID is the Agents or Officers tab's count element.
func navTabCountID(key string) string { return "sidebar-tab-count-" + key }

// navTabBarClass is the tab bar's row: fixed height (the tabs' 44px and the
// rule under them), drawn with the sidebar. 🔴 ITS TABS SHARE THE WIDTH
// EQUALLY AND TAKE px-1.5, NOT THE COMPONENT'S px-3: three labels and three
// counts must fit 18rem, the rail's width and the drawer's at a 360px phone
// (85vw is wider there). The tabs are the bar's only buttons, so the
// descendant variant reaches exactly them.
const navTabBarClass = "flex shrink-0 border-b border-line px-1 [&_button]:flex-1 [&_button]:justify-center [&_button]:px-1.5"

// navMiddle is the sidebar's middle: the Agents list alone when it is the only
// tab, else the tab bar over the lists' panels. activeTab and currentTab are
// sidebarIn's (the "All asks" link is the Asks page's nav entry).
func navMiddle(overlay bool, feat Features, activeTab, currentTab string) g.Node {
	keys := navTabKeys(feat)
	var built *navLists
	if first := feat.NavFirst; first != nil {
		b := navBuild(first.List, first.Mirrors, navDrawnOfficers(keys, first.Officers), first.CurrentURL, first.Now)
		built = &b
	}
	if len(keys) < 2 {
		return navAgentsSlot(overlay, feat, built, keys)
	}
	var tabs []Tab
	for _, k := range keys {
		switch k {
		case NavTabAgents:
			n := 0
			if built != nil {
				n = built.agentsWaiting
			}
			tabs = append(tabs, Tab{ID: k, Label: "Agents", Count: navTabCount(k, n, false), Panel: navAgentsSlot(overlay, feat, built, keys)})
		case NavTabOfficers:
			n := 0
			if built != nil {
				n = built.officersWaiting
			}
			tabs = append(tabs, Tab{ID: k, Label: "Officers", Count: navTabCount(k, n, false), Panel: navOfficersSlot(built)})
		case NavTabAsks:
			tabs = append(tabs, Tab{ID: k, Label: "Asks", Count: attentionBadgeSlotIn("ml-1 inline-flex"), Panel: navAsksSlot(overlay, feat, activeTab, currentTab)})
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

// navTabCount is the Agents or Officers tab's count: n, hidden at zero, its
// words for a screen reader ("2 waiting on you"). oob marks it for an
// out-of-band swap (navListsOOB). It carries no htmx wiring: the Agents list's
// partial replaces it whole.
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
// tabs keys (NavDrawnTabs): the Agents count, and with an Officers tab its
// list and count — each swapped by id, out of band, so the one request refreshes them
// all. Nothing for a sidebar with no tab bar: there is nothing to fill, and an
// out-of-band part with no element to land in is an htmx error.
func navListsOOB(b navLists, keys []string) g.Node {
	if len(keys) < 2 {
		return nil
	}
	out := g.Group{navTabCount(NavTabAgents, b.agentsWaiting, true)}
	for _, k := range keys {
		if k == NavTabOfficers {
			// A drawn Officers tab whose roster has emptied since says so,
			// rather than keeping rows of officers that are gone.
			var rows g.Node = b.officers
			if rows == nil {
				rows = P(g.Attr("data-nav-officers-empty", ""), Class("px-3 py-2 text-xs text-muted"), g.Text("No officers"))
			}
			out = append(out,
				Div(ID(NavOfficersListID), hx("hx-swap-oob", "innerHTML"), rows),
				navTabCount(NavTabOfficers, b.officersWaiting, true))
		}
	}
	return out
}

// navOfficersSlot is the Officers tab's panel content: its list, filled from
// the page's build (built) or by the Agents list's next answer (navListsOOB).
// It scrolls inside itself, as the Agents list does.
func navOfficersSlot(built *navLists) g.Node {
	var body g.Node = P(g.Attr("data-nav-officers-pending", ""), Class("px-3 py-2 text-xs text-muted"), g.Text("Loading…"))
	if built != nil && built.officers != nil {
		body = built.officers
	}
	return Div(
		ID(NavOfficersPanelID),
		Class("flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain px-2 pb-2"),
		Div(ID(NavOfficersListID), body),
	)
}

// navAsksShownJS is the Asks list's filter: its panel is shown (no [hidden]
// ancestor) and the sidebar can be seen (navShownJS).
const navAsksShownJS = "!this.closest('[hidden]')&&(" + navShownJS + ")"

// navAsksTrigger is the Asks list's hx-trigger (the header's "when each list
// loads"): on load, on its panel being shown (TabShownEvent) and on each open
// of the drawer — each only while its panel is shown and the sidebar can be
// seen — then, on a page with the rail, the queue's refresh events and a
// minute's tick, each filtered the same way. An overlay page's sidebar (the
// Rendered view, the terminal) reads it on being opened or chosen only, as its
// Agents list does (navAgentsOverlayTrigger).
func navAsksTrigger(overlay bool) string {
	f := "[" + navAsksShownJS + "]"
	t := "load" + f + ", " +
		TabShownEvent + f + " from:#" + navTabPanelID(NavTabAsks) + ", " +
		NavOpenEvent + "[!this.closest('[hidden]')] from:document"
	if overlay {
		return t
	}
	return t + ", " +
		"sse:attention_queue.changed" + f + " from:body delay:50ms, " +
		"asks:changed" + f + " from:document delay:50ms, " +
		"muster:resync" + f + " from:body, " +
		"every 60s [(" + navAsksShownJS + ")&&!document.hidden]"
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
		Div(Class("shrink-0 border-t border-line p-2"), navAllAsks(feat, activeTab, currentTab)),
	}
}

// navAllAsks is the Asks tab's "All asks": the Asks page's own nav entry
// (navPages' Asks, so the palette and the sidebar keep ONE list of pages), its
// link worded for where it sits.
func navAllAsks(feat Features, activeTab, currentTab string) g.Node {
	for _, p := range navPages(feat) {
		if p.Kind == navAsks {
			p.Label = "All asks"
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
