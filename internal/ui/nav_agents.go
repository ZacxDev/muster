package ui

import (
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE SIDEBAR IS A LIST OF AGENTS (operator decision: "like channels in a chat
// app"), on every signed-in page that draws the nav (sidebarIn): the chief
// pinned first, then every session waiting on the operator, then the rest by
// recency (navOrder, list_order.go). Each row is one entry — a dispatched
// agent or a mirrored window: its identity colour on the row's left edge, its
// recency dot, its host icon, its whole name (sessionSwitcherLabels, the
// switcher's labels) and its attention count — and opens what the switcher's
// pill for it opens. The page's own session is marked.
//
// Then each team's group (navTeamGroups), and below everything the Superseded
// and Idle groups. 🔴 NO OFFICER IS IN THIS LIST: the officers have a tab of
// their own (nav_tabs.go, nav_officers.go), and every instance of an officer
// with a row there — one waiting on the operator included — is drawn through
// that row, never here (navOfficerRowStandsIn). This list is the sidebar's
// Agents tab; with no other tab to draw it is the sidebar's list alone.
//
// The pages (Tasks, Connectors, Install, Account, Admin) are in ONE collapsed
// "More" disclosure at the bottom of the sidebar (navMore). Asks left it for a
// tab of its own (nav_tabs.go), whose count is on the tab.
//
// 🔴 THE SIDEBAR IS WHERE THE RETIRED AGENTS LIST PAGE'S LIST FEATURES WENT
// (operator decision: the sidebar and the session switcher's bar are how a
// person moves between agents):
//
//   - NO dispatch "+": the chief starts agents (its agent_dispatch tool), and
//     the machine route POST /api/agents (`muster agent create`) does for a
//     deployment without one. docs/design/chief-dispatch.md phase 2 deleted the
//     "+", its "Agent dispatch not set up" hint and the form, with nothing in
//     their place (D8);
//   - the Idle section: entries idle past MUSTER_AGENTS_IDLE_AFTER are drawn
//     last, in a collapsed "Idle (N)" group (navIdleGroup);
//   - a mirrored window whose host is offline says so on its row, and so does
//     the work it has running (navOffline, navWork);
//   - the host tabs became a word: the palette finds an entry by its host's
//     name (switcherItems' Words).
//
// 🔴 THE ROWS ARE A LAZY PARTIAL (GET NavAgentsPath) — EXCEPT WHERE THE PAGE
// ALREADY BUILT THEM. A page that draws the GLOBAL switcher bar
// (switcher_global.go: every sidebar page that is no session's) builds the
// entries server-side for the bar anyway (internal/api navFeatures), and
// draws the list's first rows from that SAME build (Features.NavFirst): its
// slot carries them from the first byte, and the partial is asked for only on
// the list's later refreshes. Every other document — a session page, a page
// that built nothing — gets the partial, so building the list there puts no
// reads in front of its first byte. Either way it is built like the session
// switcher (internal/api's agentsListEntries, no live instance read): names,
// recency and attention, never a pod's status.
//
// 🔴 ITS ROOM IS THE SIDEBAR'S, NOT THE CONTENT'S, so its arrival moves nothing
// on the page: the list slot is the flex-1 middle of a fixed full-height panel
// whose header and More are fixed boxes above and below it — rows filling in
// only fill the slot (e2e/tests/cls.spec.ts measures every page at the desktop
// size, where the rail is on screen).
//
// WHEN IT LOADS (navAgentsTrigger) — ONLY WHILE IT CAN BE SEEN:
//
//   - a page with the rail: on load, but only where the rail is on screen (a
//     desktop: navShownJS's musterNavShown) and only when its rows were not
//     drawn with the page (Features.NavFirst: then no load at all); on a
//     phone, where it is a closed drawer, on the drawer's first and every open
//     (appScript's setOpen fires NavOpenEvent) instead. Then it follows the agents' refresh events
//     (agents:changed, agent.changed, chat.reply, the attention queue,
//     muster:resync — the events the retired Agents list refreshed on; the
//     SSE ones heard only on a document that already holds a stream; the nav
//     opens none, TestTheNavAddsNoStream) and a minute's tick, each skipped while the list
//     is not on screen, the tick also while the tab is hidden.
//   - a page whose sidebar is an overlay at every width (the mirrored
//     Rendered view and the terminal, whose open path is measured): only on
//     each open, so opening one of those pages costs no extra read.
//
// ⚠ WHAT IT DOES COST, SAID OUT LOUD: on a SESSION page with the rail (an
// agent's page on a desktop) the document already built the session
// switcher's entries server-side, and this partial builds the same entries
// again — one more request with the same reads (agents, their last messages,
// pins, focus, latest sessions, mirrored windows, attention), no live instance
// read. A non-session page no longer pays it twice: it draws the list from its
// global bar's build (Features.NavFirst), and its first byte already waited on
// that build for the bar. Every later refresh of either is the partial's.

// NavAgentsPath is the sidebar list's partial.
const NavAgentsPath = "/ui/nav/agents"

// NavAgentsListID is the element the partial is swapped into.
const NavAgentsListID = "sidebar-agents-list"

// navAgentsLabelID names the list (the <ul> is labelled by it).
const navAgentsLabelID = "sidebar-agents-label"

// NavOpenEvent is what appScript's setOpen dispatches on document each time the
// sidebar opens.
const NavOpenEvent = "muster:nav-open"

// navShownJS is the condition each of the rail's triggers is filtered by:
// musterNavShown (appScript) — the rail is on screen, or the drawer is open.
// A document whose script has not defined it yet loads anyway (the old
// behaviour), never not at all.
const navShownJS = "!window.musterNavShown||musterNavShown()"

// navAgentsRailTrigger is the list's refresh on a page with the rail: the
// agents' refresh events (the retired Agents list's), each filtered by
// navShownJS. The SSE ones are debounced as attentionBadgeTrigger is, for its
// reason: one event is dispatched on every element listening for it and heard
// at body once per dispatch.
const navAgentsRailTrigger = "load[" + navShownJS + "], " +
	NavOpenEvent + " from:document, " +
	"agents:changed[" + navShownJS + "] from:body, " +
	"sse:agent.changed[" + navShownJS + "] from:body delay:50ms, " +
	"sse:chat.reply[" + navShownJS + "] from:body delay:50ms, " +
	"sse:attention_queue.changed[" + navShownJS + "] from:body delay:50ms, " +
	"muster:resync[" + navShownJS + "] from:body, " +
	"every 60s [(" + navShownJS + ")&&!document.hidden]"

// navAgentsOverlayTrigger is the list's load on an overlay page: each open.
const navAgentsOverlayTrigger = NavOpenEvent + " from:document"

// navAgentsRailRefreshTrigger is navAgentsRailTrigger without its load: the
// rail's list whose first rows came with the page (Features.NavFirst) keeps
// every later refresh and asks for nothing on load.
var navAgentsRailRefreshTrigger = strings.TrimPrefix(navAgentsRailTrigger, "load["+navShownJS+"], ")

// navAgentsTrigger is the list's hx-trigger for a sidebar drawn as an overlay
// (overlay) or with the desktop rail; drawn: its first rows came with the
// page. (An overlay's list loads on no load either way, only on each open.)
func navAgentsTrigger(overlay, drawn bool) string {
	if overlay {
		return navAgentsOverlayTrigger
	}
	if drawn {
		return navAgentsRailRefreshTrigger
	}
	return navAgentsRailTrigger
}

// navAgentsSlot is the sidebar's list region: its head (navAgentsHead) and the
// element the partial fills. It scrolls inside itself, so thirty agents never
// push More off the panel. built is the page's own build of the lists
// (Features.NavFirst through navBuild), nil when there is none; keys are the
// tabs the sidebar draws (NavTabKeys): with more than one it is the Agents
// tab's panel, whose tab names it (the head is then for a screen reader only,
// still the name its <ul>s are labelled by). 🔴 THE LIST'S REQUEST CARRIES
// keys (NavTabsParam, hx-vals), so the partial builds for the tabs THIS
// sidebar drew, never for the tabs the server would draw now (navDrawnTabs).
func navAgentsSlot(overlay bool, feat Features, built *navLists, keys []string) g.Node {
	tabbed := len(keys) > 1
	first := feat.NavFirst
	// The list's first rows: the page's own build (Features.NavFirst), or the
	// pending line the partial replaces.
	var body g.Node = P(g.Attr("data-nav-agents-pending", ""), Class("px-3 py-2 text-xs text-muted"), g.Text("Loading…"))
	if built != nil {
		body = built.agents
	}
	return Div(
		ID("sidebar-agents"),
		// A vertical swipe scrolls the list. A sideways one is the sidebar's
		// edge-swipe close with no tabs drawn; with tabs it is the tab swipe's
		// (components.go's touch block says when the close still wins).
		Class("flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain px-2 pb-2"),
		navAgentsHead(tabbed),
		Div(
			ID(NavAgentsListID),
			hx("hx-get", NavAgentsPath),
			hx("hx-vals", navTabsVals(keys)),
			hx("hx-trigger", navAgentsTrigger(overlay, first != nil && first.Complete)),
			g.If(first != nil, g.Attr("data-nav-agents-first", "")),
			hx("hx-swap", "innerHTML"),
			// Its own target: the shell's body boost and the list's inherited
			// attributes must not send a row's load anywhere else.
			hx("hx-target", "this"),
			body,
		),
	)
}

// navAgentsHead is the list's head row: the "Agents" label that names the
// list. A fixed 44px row, drawn with the sidebar, so it moves nothing. Under
// the tab bar (tabbed) the Agents tab already says it on screen, so the label
// is drawn for a screen reader only — the <ul>s keep their name, and the panel
// starts with its rows.
func navAgentsHead(tabbed bool) g.Node {
	if tabbed {
		return P(ID(navAgentsLabelID), Class("sr-only"), g.Text("Agents"))
	}
	return Div(
		Class("flex min-h-[44px] shrink-0 items-center gap-2 pl-3 pt-1"),
		P(ID(navAgentsLabelID), Class("flex-1 text-xs font-medium uppercase tracking-wide text-muted"), g.Text("Agents")),
	)
}

// navCurrent is the page the partial was asked for from (htmx's
// HX-Current-URL), as the session it shows: an agent's page or terminal
// (/agents/<name>…) by the agent of that name among list, a mirrored window's
// Rendered view or terminal (/mirror/view, /mirror/terminal) by its address.
// Anything else — or a URL that does not parse — is no session.
func navCurrent(raw string, list []AgentCardView) SwitcherCurrent {
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		return SwitcherCurrent{}
	}
	switch p := u.Path; {
	case strings.HasPrefix(p, "/agents/"):
		seg, _, _ := strings.Cut(strings.TrimPrefix(p, "/agents/"), "/")
		name, err := url.PathUnescape(seg)
		if err != nil || name == "" {
			return SwitcherCurrent{}
		}
		for _, a := range list {
			if a.Name == name {
				return SwitcherCurrent{AgentID: a.ID}
			}
		}
	case p == "/mirror/view" || p == "/mirror/terminal":
		q := u.Query()
		if q.Get("host") == "" {
			return SwitcherCurrent{}
		}
		owner, _ := strconv.ParseInt(q.Get("owner"), 10, 64)
		return SwitcherCurrent{Mirror: MirrorRef{Owner: owner, Host: q.Get("host"), Session: q.Get("session"), Window: q.Get("window")}}
	}
	return SwitcherCurrent{}
}

// NavAgentsList is the Agents tab's rows with no officers: NavAgentsWithOfficers
// with none.
func NavAgentsList(list []AgentCardView, mirrors []MirrorCardView, currentURL string, now time.Time) g.Node {
	return NavAgentsWithOfficers(list, mirrors, nil, currentURL, now)
}

// NavAgentsWithOfficers is the Agents tab's rows (navBuild's agents): the
// entries in navOrder, the page's own session (currentURL, see navCurrent)
// marked, every instance of an officer in officers left out (its officer's
// row in the Officers tab stands in for it).
func NavAgentsWithOfficers(list []AgentCardView, mirrors []MirrorCardView, officers []NavOfficer, currentURL string, now time.Time) g.Node {
	return navBuild(list, mirrors, officers, currentURL, now).agents
}

// navLists is ONE build of the sidebar's lists from one set of entries: the
// Agents tab's rows, the Officers tab's rows, and each tab's count — so the
// two lists and the two counts can never be drawn from different entries.
type navLists struct {
	agents, officers g.Node
	// agentsWaiting is how many rows of the Agents tab wait on the operator
	// (listEntry.waiting, the one waiting predicate); officersWaiting how
	// many officers' rows are marked waiting (navOfficerRow). The tabs'
	// counts (nav_tabs.go).
	agentsWaiting, officersWaiting int
}

// navAgentsEmpty is the Agents tab when it lists nothing: it says so, and
// offers ONE way on — "Start an agent", the onboarding page (HomeFallbackPath,
// RenderAgentsHome), which says how for this viewer: the setup steps for an
// admin, "ask your admin" for anyone else. A link, not an accent button: the
// page beside the sidebar owns the screen's primary action.
func navAgentsEmpty() g.Node {
	return Div(
		g.Attr("data-nav-agents-empty", ""),
		Class("flex flex-col items-start gap-2 px-3 py-2"),
		P(Class("text-xs text-muted"), g.Text(NavAgentsEmptyText)),
		A(
			Href(HomeFallbackPath),
			g.Attr("data-nav-agents-start", ""),
			Class("press inline-flex min-h-[44px] items-center rounded-lg px-3 text-sm font-medium text-accent ring-1 ring-inset ring-line transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
			g.Text(NavAgentsStartText),
		),
	)
}

// The Agents tab's empty state's words (navAgentsEmpty).
const (
	NavAgentsEmptyText = "No agents yet"
	NavAgentsStartText = "Start an agent"
)

// navBuild is the sidebar's lists over the entries (navLists): the Agents
// tab's rows in navOrder — the chief and every own session waiting on the
// operator first (the top rows, NavTopRowsID), then the rest, each team's
// group, Superseded and Idle — and the Officers tab's rows (navOfficersGroup),
// each officer's instances handed to its row.
func navBuild(list []AgentCardView, mirrors []MirrorCardView, officers []NavOfficer, currentURL string, now time.Time) navLists {
	es := navOrder(list, mirrors)
	if len(es) == 0 {
		offs, ow := navOfficersGroup(officers, nil)
		return navLists{
			agents:          navAgentsEmpty(),
			officers:        offs,
			officersWaiting: ow,
		}
	}
	cur := navCurrent(currentURL, list)
	// The switcher's items for the same entries: each row's label, and what
	// the command palette finds it by on a page with no switcher (palette.go).
	items := switcherItems(es, cur, now)
	var top, rows, idle, superseded []g.Node
	var teams []navTeam
	drawn := navOfficerKeys(officers)
	var instances []navOfficerInstance
	waiting := 0
	for i, e := range es {
		// AN OFFICER'S INSTANCE IS DRAWN THROUGH ITS OFFICER'S ROW in the
		// Officers tab — never in this list, a team's group, Idle or
		// Superseded — WAITING OR NOT (nav_officers.go's header: the waiting
		// instance's old place in the top rows was replaced with the tabs).
		// Only an instance whose officer HAS a row is moved: with no Officers
		// tab, nothing changes.
		if k := e.officer(); k != "" && drawn[k] && navOfficerRowStandsIn(e) {
			instances = append(instances, navOfficerInstance{e: e, it: items[i]})
			continue
		}
		if e.waiting() {
			waiting++
		}
		// A TEAM's entry — a team host's session (team sharing 2b.3) or a team
		// agent, its chief included (4.4) — is drawn in its team's ONE group
		// (listEntry.team), below the viewer's own: two entries named alike —
		// the viewer's chief and the team's, the viewer's build-01 and the
		// team's — are never one list. Never in the viewer's Idle or
		// Superseded groups either: those are the viewer's own.
		if owner, name := e.team(); owner != 0 {
			teams = navTeamAdd(teams, owner, name, navAgentRow(e, items[i], now))
			continue
		}
		if e.superseded() && !e.waiting() && !items[i].Current {
			superseded = append(superseded, navAgentRow(e, items[i], now))
			continue
		}
		if navInIdleGroup(e, items[i]) {
			idle = append(idle, navAgentRow(e, items[i], now))
			continue
		}
		// The chief and whoever waits on the operator are the top rows
		// (navTopRow); navOrder has already put them first, so splitting here
		// keeps its order.
		if navTopRow(e) {
			top = append(top, navAgentRow(e, items[i], now))
			continue
		}
		rows = append(rows, navAgentRow(e, items[i], now))
	}
	offs, ow := navOfficersGroup(officers, instances)
	return navLists{
		agents: g.Group{
			g.If(len(top) > 0, Ul(ID(NavTopRowsID), g.Attr("aria-labelledby", navAgentsLabelID), Class("flex flex-col gap-0.5"), g.Group(top))),
			g.If(len(rows) > 0, Ul(g.Attr("aria-labelledby", navAgentsLabelID), Class(navRestRowsClass(len(top) > 0)), g.Group(rows))),
			navTeamGroups(teams),
			navSupersededGroup(superseded),
			navIdleGroup(idle),
		},
		officers:        offs,
		agentsWaiting:   waiting,
		officersWaiting: ow,
	}
}

// NavTopRowsID is the sidebar's top rows: the viewer's chief and every own
// session waiting on the operator (navTopRow). The rest of the list is the
// <ul> after it, labelled by the same "Agents" head (it carries no id of its
// own, so a row drawn there is byte-for-byte the row main drew).
const NavTopRowsID = "sidebar-top-rows"

// navTopRow reports whether an own entry (not a team's, not in Superseded or
// Idle) is drawn in the top rows: the chief, or an entry waiting on the
// operator (listEntry.waiting, the one waiting predicate). It is exactly
// navBefore's first three keys, so the split never reorders.
func navTopRow(e listEntry) bool { return e.chief() || e.waiting() }

// navRestRowsClass is the rest of the list's classes: under the top rows the
// two lists read as one (their gap, gap-0.5); alone it is main's list. (The
// Officers group's rule it carried between them went with the group, to the
// Officers tab.)
func navRestRowsClass(afterTop bool) string {
	if afterTop {
		return "mt-0.5 flex flex-col gap-0.5"
	}
	return "flex flex-col gap-0.5"
}

// navTeam is one team's group of rows in the sidebar.
type navTeam struct {
	owner int64
	name  string
	rows  []g.Node
}

// navTeamAdd adds row to owner's group, opening one (in first-seen order) for
// a team not seen yet.
func navTeamAdd(teams []navTeam, owner int64, name string, row g.Node) []navTeam {
	for i := range teams {
		if teams[i].owner == owner {
			teams[i].rows = append(teams[i].rows, row)
			return teams
		}
	}
	if strings.TrimSpace(name) == "" {
		name = "Team " + strconv.FormatInt(owner, 10)
	}
	return append(teams, navTeam{owner: owner, name: name, rows: []g.Node{row}})
}

// navTeamGroups is each team's group: its name as a heading, then its
// agents and its hosts' sessions, in the sidebar's order (navOrder: its chief
// first). Nothing when the viewer sees nothing of a team.
func navTeamGroups(teams []navTeam) g.Node {
	var out g.Group
	for _, t := range teams {
		id := "sidebar-team-" + strconv.FormatInt(t.owner, 10)
		out = append(out, Div(
			g.Attr("data-nav-team", strconv.FormatInt(t.owner, 10)),
			Class("mt-1 border-t border-line pt-1"),
			P(ID(id), Class("flex min-h-[44px] items-center px-3 text-xs font-medium uppercase tracking-wide text-muted"), g.Text(t.name)),
			Ul(g.Attr("aria-labelledby", id), Class("flex flex-col gap-0.5"), g.Group(t.rows)),
		))
	}
	return out
}

// NavSupersededID is the sidebar's Superseded group (navSupersededGroup).
const NavSupersededID = "sidebar-superseded"

// navSupersededGroup is the sessions a running successor replaced (a
// succession's replace, design 4.4): their rows under a "Superseded (N)"
// disclosure that starts shut, above the Idle group. Collapse only — each is
// still listed, searchable and openable, and its window keeps running. A row
// that waits on the operator, or the page's own, stays in the list above.
// Nothing when none is.
func navSupersededGroup(rows []g.Node) g.Node {
	if len(rows) == 0 {
		return nil
	}
	return Details(
		ID(NavSupersededID),
		g.Attr("data-nav-superseded", ""),
		Class("group/sup mt-1 border-t border-line pt-1"),
		Summary(
			Class("press flex min-h-[44px] cursor-pointer list-none items-center gap-2 rounded-lg px-3 text-xs font-medium uppercase tracking-wide text-muted transition hover:bg-s2 hover:text-fg [&::-webkit-details-marker]:hidden"),
			g.Raw(`<svg class="h-3.5 w-3.5 shrink-0 transition-transform group-open/sup:rotate-90" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M7 5l5 5-5 5"/></svg>`),
			Span(g.Text("Superseded")),
			Span(g.Attr("data-nav-superseded-count", ""), Class("tabular-nums"), g.Text("("+strconv.Itoa(len(rows))+")")),
		),
		Ul(g.Attr("aria-label", "Superseded sessions"), Class("flex flex-col gap-0.5"), g.Group(rows)),
	)
}

// navInIdleGroup is whether a row is drawn in the Idle group: the entry is in
// the Idle section (MarkIdle's InIdleSection — past the threshold, not pinned,
// activity known), and it is neither waiting on the operator nor the chief
// nor the page's own session — each of those is a row the operator is looking
// for, so it stays in the list above.
func navInIdleGroup(e listEntry, it SwitcherItem) bool {
	return e.idle() && !e.waiting() && !e.chief() && !it.Current
}

// NavIdleID is the sidebar's Idle group (navIdleGroup).
const NavIdleID = "sidebar-idle"

// navIdleGroup is the Idle section, in the sidebar: the idle rows, last, under
// a "Idle (N)" disclosure that starts shut — the retired Agents list's
// collapsed Idle section, whose open/closed choice (agentsIdleOpenKey) it
// keeps. Nothing when no row is idle.
//
// 🔴 THE CHOICE IS RE-APPLIED BY THE SCRIPT AFTER IT, ON EVERY SWAP. The list
// is the partial's innerHTML and is swapped on every refresh (a minute's tick,
// each SSE nudge), so a plain <details> would shut under a reader who opened
// it. Storage that throws leaves it shut, and it still opens for the page.
func navIdleGroup(rows []g.Node) g.Node {
	if len(rows) == 0 {
		return nil
	}
	n := strconv.Itoa(len(rows))
	return g.Group{
		Details(
			ID(NavIdleID),
			g.Attr("data-nav-idle", ""),
			Class("group/idle mt-1 border-t border-line pt-1"),
			Summary(
				Class("press flex min-h-[44px] cursor-pointer list-none items-center gap-2 rounded-lg px-3 text-xs font-medium uppercase tracking-wide text-muted transition hover:bg-s2 hover:text-fg [&::-webkit-details-marker]:hidden"),
				g.Raw(`<svg class="h-3.5 w-3.5 shrink-0 transition-transform group-open/idle:rotate-90" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M7 5l5 5-5 5"/></svg>`),
				Span(g.Text("Idle")),
				Span(g.Attr("data-nav-idle-count", ""), Class("tabular-nums"), g.Text("("+n+")")),
			),
			Ul(g.Attr("aria-label", "Idle agents"), Class("flex flex-col gap-0.5"), g.Group(rows)),
		),
		Script(g.Raw(navIdleJS)),
	}
}

// navIdleJS keeps the Idle group's open state across the list's refreshes and
// page loads (agentsIdleOpenKey: "1" open, anything else shut).
var navIdleJS = `(function () {
  var d = document.getElementById('` + NavIdleID + `');
  if (!d) return;
  try { if (localStorage.getItem('` + agentsIdleOpenKey + `') === '1') d.open = true; } catch (e) {}
  d.addEventListener('toggle', function () {
    try { localStorage.setItem('` + agentsIdleOpenKey + `', d.open ? '1' : '0'); } catch (e) {}
  });
})();`

// THE ☰ BUTTON'S WAITING BADGE (operator ask: the button that opens the
// sidebar says when something there waits on the operator).
//
// 🔴 ONE PREDICATE: the count is how many of the sidebar's entries
// listEntry.waiting holds for — the rule the rows' waiting mark
// (navAttentionPill), the sidebar's order and the switcher's Waiting view
// read — over the SAME entries the list is built from (internal/api's
// agentsListEntries). It is never a second count of the attention queue: a
// dispatched agent blocked at a permission prompt waits with no item queued.
//
// 🔴 THE WIRING IS ON THE SLOT, THE ROUTE ANSWERS ONLY ITS CONTENTS — the
// Attention badge's rule (attention.go): a fragment carrying its own `load`
// trigger, swapped in, would fire again on every swap.
//
// WHEN IT LOADS: on load and on the events the sidebar's rows refresh on
// (navAgentsRailTrigger's), each only while the button is on screen (it is
// hidden beside the desktop rail, which shows the rows themselves); on every
// open of the drawer, so the badge and the rows just drawn agree; on the asks
// block's own stream (asks:changed, a session page's AttentionLiveScript —
// which fires on every queue change AND on its own minute's tick); and once a
// minute while the tab is shown, as the Attention badge's is. A page with a
// session switcher (the Rendered view, a Terminal view) draws its first count
// with the page instead, so it has no load-time read; it keeps the minute's
// poll only where nothing else on the page would refresh the badge (a
// Terminal view, a Rendered view with no asks block) — see navWaitingSlot.

// NavWaitingPath is the ☰ button's badge partial.
const NavWaitingPath = "/ui/nav/waiting"

// NavWaitingBadgeID is the badge element (NavWaitingBadgeHTML).
const NavWaitingBadgeID = "nav-waiting-badge"

// navWaitingShownJS is the badge's filter: the ☰ button holding the slot is
// laid out (not display:none beside the desktop rail).
const navWaitingShownJS = "this.parentElement&&this.parentElement.getClientRects().length>0"

// navWaitingTrigger is the badge slot's hx-trigger. The SSE ones are
// debounced for attentionBadgeTrigger's reason.
const navWaitingTrigger = "load[" + navWaitingShownJS + "], " + navWaitingEventsTrigger + ", " +
	"every 60s [(" + navWaitingShownJS + ")&&!document.hidden]"

// NavWaitingCount is how many entries wait on the viewer (listEntry.waiting).
func NavWaitingCount(list []AgentCardView, mirrors []MirrorCardView) int {
	n := 0
	for _, e := range orderList(list, mirrors) {
		if e.waiting() {
			n++
		}
	}
	return n
}

// NavWaitingBadgeHTML is the badge for n waiting entries: hidden at zero. It is
// the slot's CONTENT and carries no htmx wiring of its own. Its text is the
// ☰ button's description (aria-describedby), so a screen reader hears
// "Open menu, 2 waiting on you".
func NavWaitingBadgeHTML(n int) string {
	hidden := ""
	if n <= 0 {
		hidden = " hidden"
	}
	c := strconv.Itoa(n)
	shown := c
	if n > 99 {
		shown = "99+"
	}
	// The words are the button's description: none at zero, so the button
	// is not described as "0 waiting on you".
	words := ""
	if n > 0 {
		words = c + " waiting on you"
	}
	return `<span id="` + NavWaitingBadgeID + `" data-nav-waiting="" data-count="` + c + `"` +
		` class="pointer-events-none absolute right-0 top-0 inline-flex h-[1.125rem] min-w-[1.125rem] items-center justify-center rounded-full bg-accent px-1 text-[11px] font-semibold leading-none text-on-accent ring-2 ring-bg"` +
		hidden + `><span aria-hidden="true">` + shown + `</span><span class="sr-only">` + words + `</span></span>`
}

// navWaitingEventsTrigger is the badge's event refreshes, without the load and
// without the minute's poll (navWaitingSlot adds the poll where it is needed).
const navWaitingEventsTrigger = NavOpenEvent + " from:document, " +
	"agents:changed[" + navWaitingShownJS + "] from:body, " +
	"sse:agent.changed[" + navWaitingShownJS + "] from:body delay:50ms, " +
	"sse:chat.reply[" + navWaitingShownJS + "] from:body delay:50ms, " +
	"sse:attention_queue.changed[" + navWaitingShownJS + "] from:body delay:50ms, " +
	"asks:changed[" + navWaitingShownJS + "] from:document delay:50ms, " +
	"muster:resync[" + navWaitingShownJS + "] from:body"

// navWaitingSlot is the element inside the ☰ button that refreshes the badge.
//
// 🔴 ON A PAGE WITH A SESSION SWITCHER (s: the Rendered view, a Terminal view —
// the overlay pages, whose open path the sidebar's list was built to spare) THE
// FIRST COUNT IS DRAWN WITH THE PAGE, from the switcher's Waiting view: the
// same entries and the same predicate (NewSwitcher's listEntry.waiting), already
// read for the bar — so the page costs no extra read on load. It then refreshes
// on the events and on each open of the drawer (navWaitingEventsTrigger), and —
// with poll — once a minute: poll is for a page where nothing else would
// refresh it (no /events stream, no asks badge: a Terminal view, a Rendered
// view whose window has no asks source). A Rendered view WITH its asks badge
// is refreshed by that badge's asks:changed (AskerAsksLive), which fires on
// every queue change and on the badge's own minute's tick, so it reads /ui/nav/waiting about once
// a minute anyway. Without a switcher, the badge loads its count and polls
// (navWaitingTrigger).
func navWaitingSlot(s *Switcher, poll bool) g.Node {
	n, trigger := 0, navWaitingTrigger
	if s != nil {
		n, trigger = len(s.Waiting), navWaitingEventsTrigger
		if s.MenuCount != nil {
			n = *s.MenuCount
		}
		if poll {
			trigger += ", every 60s [(" + navWaitingShownJS + ")&&!document.hidden]"
		}
	}
	return Span(ID("nav-waiting-slot"), hx("hx-get", NavWaitingPath), hx("hx-trigger", trigger),
		hx("hx-swap", "innerHTML"), hx("hx-target", "this"), g.Raw(NavWaitingBadgeHTML(n)))
}

// RenderNavWaiting writes NavWaitingBadgeHTML for the entries.
func RenderNavWaiting(w io.Writer, list []AgentCardView, mirrors []MirrorCardView) error {
	_, err := io.WriteString(w, NavWaitingBadgeHTML(NavWaitingCount(list, mirrors)))
	return err
}

// RenderNavAgents writes NavAgentsList, its focus ages at now (the server's
// clock).
func RenderNavAgents(w io.Writer, list []AgentCardView, mirrors []MirrorCardView, currentURL string, now time.Time) error {
	return NavAgentsList(list, mirrors, currentURL, now).Render(w)
}

// RenderNavAgentsWithOfficers writes GET NavAgentsPath's answer for a
// sidebar that drew the tabs drawn (its request's NavTabsParam, navDrawnTabs):
// the Agents tab's rows (navBuild), and — with more than one tab — the parts
// of the OTHER tabs this one build owns, out of band (navListsOOB): the
// Officers tab's rows and the Agents and Officers counts. One request, one set
// of entries, every part of it.
//
// 🔴 THE DRAWN SET DECIDES, NOT THE ROSTER NOW. The roster can change after
// the page was drawn (an officer declared or removed). Building for the
// server's current set then broke the page either way: officers that appeared
// were taken out of the Agents list into an Officers tab the page does not
// have (their instances vanished from both), and officers that went left the
// drawn Officers tab stale. So with no Officers tab drawn, officers is ignored
// and every instance is an ordinary Agents row; with one drawn, it is filled
// with the roster as it is now — "No officers" when it has emptied
// (TestThePartialBuildsForTheTabsTheSidebarDrew).
func RenderNavAgentsWithOfficers(w io.Writer, list []AgentCardView, mirrors []MirrorCardView, officers []NavOfficer, drawn []string, currentURL string, now time.Time) error {
	b := navBuild(list, mirrors, navDrawnOfficers(drawn, officers), currentURL, now)
	return g.Group{b.agents, navListsOOB(b, drawn)}.Render(w)
}

// navAgentRow is one row: a real-load link (hx-boost="false", as a switcher
// pill's), 44px tall, the whole row the tap target.
//
// 🔴 THE CURRENT ROW SAYS aria-current="true", NOT "page". The page's own nav
// entry (the Agents link, for a session page — sidebar's currentTab) already
// claims "page", and one document has one current page; the row is the
// current item of the agents set, which is what "true" means
// (TestTheRowOfThePageIsCurrent refuses a row that claims "page"). It is drawn as the active row
// (navRowTone) — never the accent highlight, which marks the nav entry.
func navAgentRow(e listEntry, it SwitcherItem, now time.Time) g.Node {
	label, current := it.Label, it.Current
	// Under its team's heading a team's row is called without its team
	// (SwitcherItem.InTeam): the heading says it.
	shown := label
	if owner, _ := e.team(); owner != 0 && it.InTeam != "" {
		shown = it.InTeam
	}
	var id, href, kind, color, host, icon string
	if e.agent != nil {
		a := e.agent
		id, href, kind = "nav-agent-"+strconv.FormatInt(a.ID, 10), a.PageHref(), "agent"
		host, icon = podHost, clusterIcon.Key
	} else {
		m := e.mirror
		id, href, kind, color = "nav-"+mirrorCardID(*m), MirrorCardHref(*m), "mirror", m.Color
		host, icon = m.Host, m.HostIcon
	}
	// The identity colour on the row's left edge: the global --id-bd that
	// identityAttrs' data-identity resolves for the theme in force
	// (web/css/input.css). No colour: a transparent edge of the same width,
	// so a coloured row and a plain one line up.
	edge := "border-l-transparent"
	if _, ok := identityTint(color); ok {
		edge = "border-l-[rgb(var(--id-bd))]"
	}
	return Li(
		Class("min-w-0"),
		A(
			// 🔴 A STABLE ID, THE ENTRY'S OWN (its agent id, or its window's
			// address hashed, mirrorCardID). A refresh swaps the list's
			// innerHTML, and htmx re-focuses the element of the id that had
			// focus — so a row focused by keyboard keeps it across a refresh,
			// wherever the new order put it.
			ID(id),
			Href(href),
			hx("hx-boost", "false"),
			g.Attr("data-nav-agent", kind),
			// Only the viewer's own chief is data-nav-chief. A team's chief
			// is told apart by the group it is drawn in (its team's).
			g.If(e.chief() && !e.teamChief(), g.Attr("data-nav-chief", "")),
			g.If(e.waiting(), g.Attr("data-nav-wait", "")),
			g.If(current, g.Group([]g.Node{g.Attr("aria-current", "true"), g.Attr("data-nav-current", "")})),
			// A link to a window's Rendered view warms its snapshot, as a
			// switcher pill's does (mirror-snap.js reads a[data-snap-warm]).
			g.If(strings.HasPrefix(href, "/mirror/view?"), g.Attr("data-snap-warm", "")),
			identityAttrs(color),
			g.Attr("title", it.Tip),
			g.Attr("data-switcher-name", label),
			// What the command palette finds the row by (palette.go), as a
			// switcher pill's (switcherEntry).
			g.If(it.Code != "", g.Attr("data-switcher-code", it.Code)),
			g.If(it.Title != "", g.Attr("data-switcher-title", it.Title)),
			g.If(it.Words != "", g.Attr("data-switcher-words", it.Words)),
			g.If(it.Prev != "", g.Attr("data-switcher-prev", it.Prev)),
			// The current focus title's age, which the palette's result
			// draws beside it (switcherEntry's).
			focusAgeAttrs(it),
			// "Show tmux sessions": the place the palette's row draws, as a
			// switcher pill carries it (the one helper).
			entryTmuxAttr(it),
			Class("press flex min-h-[44px] w-full min-w-0 items-center gap-2 rounded-lg border-l-4 px-3 text-left text-sm font-medium transition "+edge+" "+navRowTone(current)),
			// The dot's box is reserved whether or not a time is known, so the
			// names line up.
			Span(Class("inline-flex w-2 shrink-0 justify-center"), recencyDot(now, e.activeAt())),
			hostMarkDecorative(host, icon),
			navRowName(shown, it),
			g.If(e.mirror != nil && !e.mirror.Online, navOffline()),
			navChiefChip(e.mirror),
			navOutcome(e.agent),
			navWork(e.work()),
			navPreviewOf(e),
			entryWaitMark(it),
		),
	)
}

// navOffline is a mirrored window's "offline" on its row: the host's
// muster-mirror is not connected, or the host no longer lists the session —
// the retired list card's "offline" chip (data-mirror-offline there).
func navOffline() g.Node {
	return Span(
		g.Attr("data-nav-offline", ""),
		g.Attr("title", "The host's muster-mirror is not connected, or the host no longer lists this tmux session"),
		Class("shrink-0 text-[11px] font-normal text-muted"),
		g.Text("offline"),
	)
}

// navWork is a row's work: how many subagents and background shells the entry
// has running (workChip's numbers), drawn compact — one count beside a stack
// icon, the whole sentence its accessible name and tooltip. Nothing when
// nothing runs.
func navWork(w mirror.WindowWork) g.Node {
	label := workChipLabel(w)
	if label == "" {
		return nil
	}
	n := w.Subagents
	if w.Shells > 0 || w.ShellsAtLeast {
		n += max(w.Shells, 1)
	}
	count := workCount(n)
	if w.ShellsAtLeast && !strings.HasSuffix(count, "+") {
		count += "+"
	}
	return Span(
		g.Attr("data-nav-work", workChipText(w)),
		g.Attr("role", "img"),
		g.Attr("aria-label", label),
		g.Attr("title", label),
		Class("inline-flex shrink-0 items-center gap-0.5 text-[11px] font-medium tabular-nums text-fg2"),
		g.Raw(`<svg class="h-3 w-3" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M10 3l7 4-7 4-7-4z"/><path d="M3 11l7 4 7-4"/></svg>`),
		Span(Class("sr-only"), g.Text(label)),
		Span(g.Attr("aria-hidden", "true"), g.Text(count)),
	)
}

// navPreviewOf is a mirrored window's preview mark (navPreview); nothing for
// an agent.
func navPreviewOf(e listEntry) g.Node {
	if e.mirror == nil {
		return nil
	}
	return navPreview(e.mirror.Previews)
}

// navPreview is a row's preview mark: the window has a web server to preview
// or a preview open (mirror.WindowPreviews) — the Preview button's own
// browser-window glyph, small and in the accent, the counts in words its
// accessible name and tooltip. NOT a dot: the row's waiting mark is an accent
// dot already (navAttentionPill). Nothing when it has neither: the mark says
// the window's Preview button is there to open — so internal/api's
// handleNavAgents (gatePreviewMarks) zeroes the counts unless the owner has a live viewer plugin,
// the button's own gate.
//
// 🔴 IT COUNTS PREVIEWS ONLY, NOT THE SESSION'S PAGES (the Open button counts
// both): the sidebar's refresh reads the hosts' in-memory counts for every
// row, and a page count would be a pages query per refresh for every window
// — for a mark that says "something is running to look at", which a page made
// an hour ago is not.
func navPreview(p mirror.WindowPreviews) g.Node {
	if p.IsZero() {
		return nil
	}
	label := "Preview: " + openWords(OpenCounts{Previews: p})
	return Span(
		g.Attr("data-nav-preview", strconv.Itoa(p.Total())),
		g.Attr("role", "img"),
		g.Attr("aria-label", label),
		g.Attr("title", label),
		Class("inline-flex shrink-0 items-center text-accent"),
		g.Raw(`<svg class="h-3.5 w-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 9h18"/></svg>`),
	)
}

// navRowTone is a row's colour: the current row raised, every other quiet.
func navRowTone(current bool) string {
	if current {
		return "bg-s2 text-fg ring-1 ring-inset ring-line"
	}
	return "text-fg2 hover:bg-s2 hover:text-fg"
}

// entryWaitMark is an entry's waiting mark, wherever it is drawn: its sidebar
// row (navAgentRow) and the command palette's row for it (palette.go, a copy
// of the one its switcher pill or sidebar row carries) — 🔴 ONE CALL, so the
// two cannot draw it differently or by a different predicate (the item's
// Attention and Waiting, listEntry.waiting). nil when there is nothing to mark.
func entryWaitMark(it SwitcherItem) g.Node {
	return navAttentionPill(it.Attention, it.Waiting)
}

// navAttentionPill is a row's attention: the kind's icon and the count
// (AttentionKindIcons) — NOT a link, the row is one (an anchor cannot nest
// in it) — or, for an entry waiting with no item to count (an agent at a
// permission prompt), the switcher's waiting dot. Nothing otherwise.
func navAttentionPill(a *CardAttention, waiting bool) g.Node {
	if a != nil && a.Count > 0 {
		ic := AttentionKindIcons[a.Kind]
		n := strconv.Itoa(a.Count)
		return Span(
			g.Attr("data-nav-attention", ""),
			g.Attr("data-kind", a.Kind),
			g.Attr("data-count", n),
			g.Attr("role", "img"),
			g.Attr("aria-label", n+" waiting on you; the most urgent is "+ic.Words),
			Class("inline-flex shrink-0 items-center gap-1 text-xs"),
			Span(g.Attr("aria-hidden", "true"), g.Text(ic.Icon)),
			Span(g.Attr("aria-hidden", "true"), Class("inline-flex min-w-[1.25rem] items-center justify-center rounded-full bg-accent px-1.5 text-[11px] font-semibold text-on-accent"), g.Text(n)),
		)
	}
	if waiting {
		return Span(g.Attr("data-nav-wait-dot", ""), g.Attr("role", "img"), g.Attr("aria-label", "Waiting on you"),
			Class("h-2 w-2 shrink-0 rounded-full bg-accent"))
	}
	return nil
}

// navMoreID is the "More" disclosure.
const navMoreID = "sidebar-more"

// navMore is the sidebar's "More": the pages. body is what it holds when open.
//
// 🔴 NO COUNT ON ITS HEADER ANY MORE. The Asks count rode here while the Asks
// link was inside More, so it showed while More was shut; Asks is now a tab of
// the sidebar (nav_tabs.go), and its count is on that tab
// (TestMoreHoldsThePagesAndNoCount). More holds pages only.
//
// 🔴 A PLAIN <details>, SHUT ON EVERY LOAD (operator decision): no stored
// open state, no script. Each page draws it shut; opened, it stays open only
// for the life of that document.
//
// 🔴 THE <details> RESERVES ITS SHUT HEIGHT ITSELF (border + the 44px summary
// + the safe area), NOT ONLY THROUGH ITS <summary>. The parser can yield
// between the two tags; a <details> painted with no summary yet draws the
// browser's default one-line "Details" summary, and the real 44px one then
// grew it upward — a layout shift of More at the rail's foot (CI, desktop,
// throttled; pinned by e2e/tests/cls-long-transcript.spec.ts's stall inside
// More, red without this).
func navMore(body ...g.Node) g.Node {
	return Details(
		ID(navMoreID),
		Class("group shrink-0 border-t border-line pb-[env(safe-area-inset-bottom)] min-h-[calc(2.75rem+1px+env(safe-area-inset-bottom))]"),
		Summary(
			ID(navMoreID+"-summary"),
			Class("press flex min-h-[44px] cursor-pointer list-none items-center gap-3 px-5 text-sm font-medium text-fg2 transition hover:bg-s2 hover:text-fg [&::-webkit-details-marker]:hidden"),
			Span(Class("text-base"), g.Attr("aria-hidden", "true"), g.Text("⋯")),
			Span(g.Text("More")),
			g.Raw(`<svg class="ml-auto h-4 w-4 shrink-0 text-muted transition-transform group-open:rotate-180" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true"><path fill-rule="evenodd" d="M14.77 12.79a.75.75 0 01-1.06-.02L10 8.832 6.29 12.77a.75.75 0 11-1.08-1.04l4.25-4.5a.75.75 0 011.08 0l4.25 4.5a.75.75 0 01-.02 1.06z" clip-rule="evenodd"/></svg>`),
		),
		Div(
			ID(navMoreID+"-body"),
			Class("flex max-h-[60dvh] flex-col gap-1 overflow-y-auto overscroll-contain p-2"),
			g.Group(body),
		),
	)
}

// navRowName is a row's text: the session's NAME, and under it — when it has
// one — its live focus title with its age (FocusAgeSuffix: shown past a day,
// the one focus-age rule), each one line, cut to the row's width. The name is
// stable (internal/sessionname); the line under it is what the session is
// doing now. Two lines of text-sm and text-xs fit the row's 44px.
//
// With "Show tmux sessions" on, a named window's row adds one more muted line
// after those, its place as muster named the window before names
// (SwitcherItem.TmuxAt, "mango:1 @ atlas"; the dock row's third line): the
// second line when there is no focus title. It is text in the link, so part
// of the row's accessible name, and cut to the row's width like the others.
// The row then grows past 44px; with the switch off (no TmuxAt) it is drawn
// exactly as before.
func navRowName(label string, it SwitcherItem) g.Node {
	if it.Focus == "" && it.TmuxAt == "" {
		return Span(Class("min-w-0 flex-1 truncate"), g.Text(label))
	}
	var focusLine g.Node
	if it.Focus != "" {
		age := FocusAgeSuffix(it.FocusAge)
		focusLine = Span(
			g.Attr("data-nav-focus", ""),
			Class("flex min-w-0 items-baseline gap-1 text-xs font-normal text-muted"+classIf(it.FocusAge.Stale, " "+FocusStaleClass)),
			Span(Class("min-w-0 truncate"), g.Text(it.Focus)),
			g.If(age != "", Span(g.Attr("data-focus-age", ""), g.Attr("title", FocusAgeTooltip(it.FocusAge)), Class("shrink-0"), g.Text(strings.TrimPrefix(age, " ")))),
		)
	}
	return Span(
		Class("flex min-w-0 flex-1 flex-col leading-tight"),
		Span(g.Attr("data-nav-name", ""), Class("truncate"), g.Text(label)),
		focusLine,
		g.If(it.TmuxAt != "", Span(g.Attr("data-nav-tmux", ""), Class(navTmuxLineClass), g.Text(it.TmuxAt))),
	)
}

// navTmuxLineClass is the sidebar row's "Show tmux sessions" line: one muted
// text-xs line, cut to the row's width.
const navTmuxLineClass = "min-w-0 truncate text-xs font-normal text-muted"

// navChiefChip is a mirrored window's "chief" chip: an agent the chief started
// there (its window carries a dispatch, docs/design/chief-dispatch.md 3.7).
// The task's number is not on the listing, so the chip names the dispatch in
// its title and says "chief" alone.
func navChiefChip(m *MirrorCardView) g.Node {
	if m == nil || m.ChiefDispatch <= 0 {
		return g.Group(nil)
	}
	return Span(
		g.Attr("data-nav-chief-dispatch", strconv.FormatInt(m.ChiefDispatch, 10)),
		g.Attr("title", "An agent your chief started (dispatch "+strconv.FormatInt(m.ChiefDispatch, 10)+"): close its window to stop it"),
		Class("shrink-0 text-[11px] font-normal text-muted"),
		g.Text("chief"),
	)
}
