package ui

import (
	"github.com/ZacxDev/muster/internal/sessionname"

	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
)

// THE SESSION SWITCHER: a bar BELOW the message input of a session's page — a
// mirrored window's Rendered view, a dispatched agent's chat page, and the
// Terminal view of either (AgentTerminalPage) — that hot-swaps to another
// session in one tap (operator asks: "add another bar component below the
// message input bar where I can hot swap between active sessions"; "include
// the bottom bar in the agent terminal view as well … so that I can easily
// switch agents from the terminal view"). A Terminal view draws it whether or
// not its composer can send, or is drawn at all: switching sessions does not
// depend on sending.
//
// FOUR VIEWS, picked from a menu the button on the bar's left opens (it
// animates open UPWARD, the bar being at the screen's bottom — switcherViewMenu).
// The button draws only the shown view's ICON (the operator asked for icons
// in place of the views' text labels) — a clock, a bell, a pin, a grid —
// named for a screen reader and on hover by its aria-label and title; the menu
// lists each view's icon beside its words:
//
//   - Recent: the sessions the viewer last OPENED — the server-side,
//     cross-device list internal/recents keeps (recents.go), newest first.
//     It keeps pinned entries: the pins are a view of their own. The page's
//     own session is left out (it is always the newest: the page recorded the
//     visit before it was drawn).
//   - Waiting: every entry waiting on the viewer, in orderList's order, by the
//     predicate the sidebar marks its waiting rows by (listEntry.waiting,
//     list_order.go).
//   - Pins: the viewer's pins (internal/pins), in orderList's order.
//   - All: every entry, in orderList's order (the sidebar lists the same
//     entries, in navOrder's).
//
// In Waiting, Pins and All the page's own session is drawn as "current"
// (aria-current, not a link), so the bar says where the viewer is.
//
// Every entry is labelled by its WHOLE name (sessionSwitcherLabels: a window's
// codename WITH its ":<index>", an agent's whole name — qualified only when
// another entry of the same view reads the same; plained through
// textplain.Title there, once) and opens what its sidebar row opens
// (MirrorCardHref, the agent's PageHref) with a real load.
//
// 🔴 A PILL IS ALWAYS AS WIDE AS ITS WHOLE LABEL (operator ask: the pills were
// "often cut off … ensure that it's always wide enough to show the full
// title"). There is no width cap and no ellipsis: a long title makes a long
// pill, and the row scrolls sideways (below). This replaced #276's 26rem cap.
// 🔴 AND THE LABEL IS THE WHOLE NAME: the pill used to drop a codename's
// ":<index>" ("mango:8" read "mango") whenever no other entry of its view
// shared the rest — a cut made on the SERVER, which no CSS fix could see
// (operator report: "it's missing the number after the colon").
//
// A SEARCH (the magnifier on the bar's right, the sidebar's, or "/" outside a
// text field) opens the command palette (palette.go): the same box from either
// button, finding any session the All view holds.
//
// ON A SESSION'S PAGE THE BAR ALSO HAS A ⋯ MENU (switcherMoreButton, at its
// right end, after the search) holding Pin / Unpin (SwitcherPinToggle): it
// pins or unpins the page's own session — an agent, or the mirrored window —
// in the viewer's pins (internal/pins), the set the Pins view shows. A bar
// with no page session draws no ⋯ (the pin is all it holds).
//
// 🔴 THE BAR IS TIGHT (switcherIconButtonClass, switcherPinnedPad,
// switcherPillClass): icon buttons keep their 44×44 targets, but the bar has
// no inset of its own beyond the safe area, no gaps between its controls, and
// small pill padding — so the row of pills, what the bar is for, gets the
// width.
//
// The bar draws no "+": the chief starts agents (the dispatch sheet and its "+"
// were deleted, docs/design/chief-dispatch.md phase 2).
//
// 🔴 THE MENUS AND THE PALETTE ARE POPOVERS (the top layer), so opening any
// moves nothing on the page: no layout shift, and no clipping by the
// composer's box.
//
// 🔴 SERVER-RENDERED, EVERY VIEW, AT A FIXED HEIGHT — THAT IS THE
// NO-LAYOUT-SHIFT CONTRACT. The bar paints with the page (never empty, then
// filled), its row is h-11 whatever it holds (an entry, an empty-state line),
// and a view switch only toggles which row is shown. The viewer's choice of
// view is a per-device convenience kept in localStorage; the inline script
// right after the bar applies it — the row, and the view button's icon —
// before the bar is painted, so a page that loads in "All" never shows
// "Recent" (or its clock) first.
//
// 🔴 IT SCROLLS SIDEWAYS INSIDE ITSELF (each row is overflow-x-auto, min-w-0),
// so thirty long names never widen the page.
//
// EVERY SIGNED-IN SIDEBAR PAGE DRAWS IT, ONCE (operator ask: "I want that to
// show on every page … it should be like a global thing"). A session page (the
// four above) draws it below its message input, with its page session; every
// other sidebar page — the shell's tabs, Asks, Officers, Pages, Account,
// Features, Admin, a task's page, an app tab — draws the same bar with no page
// session, pinned to the bottom of the window, its content padded clear of it
// (switcher_global.go: at the end of each such document, from
// Features.Switcher). The
// retired Agents list page drew it docked like that too, and refreshed its rows
// out of band on every list render; out of band they now arrive only with the
// pin toggle's answer (switcherRefresh, RenderSwitcherPin) — otherwise each
// page load draws them afresh.

// SwitcherID is the bar's element id.
const SwitcherID = "session-switcher"

// switcherViewKey is where the viewer's chosen view is kept (localStorage).
const switcherViewKey = "muster.switcher.view"

// The switcher's views, as data-switcher-view and the storage value spell
// them, in the order the view menu lists them.
const (
	SwitcherRecent  = "recent"
	SwitcherWaiting = "waiting"
	SwitcherPins    = "pins"
	SwitcherAll     = "all"
)

// switcherViews is the menu's views, in order: each view's key, its short name
// (what the view button's accessible name and title say, and its icon's
// label — the button draws only the icon), its icon (switcherIcon*), its
// menu item's words, and what its row says when it holds nothing.
var switcherViews = []struct{ key, name, icon, menu, empty string }{
	{SwitcherRecent, "Recent", switcherIconClock, "Recent", "No other recent sessions"},
	{SwitcherWaiting, "Waiting", switcherIconBell, "Waiting on you", "Nothing is waiting on you"},
	{SwitcherPins, "Pins", switcherIconPin, "Pins", "Nothing pinned"},
	{SwitcherAll, "All", switcherIconGrid, "All", "No other sessions"},
}

// The views' icons, each a whole 16px inline SVG, decorative (aria-hidden):
// what names the view is the element around it (switcherBar's icon span, the
// menu item's words). A clock for Recent, a bell for Waiting, the pin the
// pins use for Pins (pins.go), a grid of four for All.
const (
	switcherIconClock = `<svg class="h-4 w-4 shrink-0" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true"><path fill-rule="evenodd" d="M10 18a8 8 0 100-16 8 8 0 000 16zm.75-13a.75.75 0 00-1.5 0v5c0 .414.336.75.75.75h4a.75.75 0 000-1.5h-3.25V5z" clip-rule="evenodd"/></svg>`
	switcherIconBell  = `<svg class="h-4 w-4 shrink-0" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true"><path fill-rule="evenodd" d="M10 2a6 6 0 00-6 6c0 1.887-.454 3.665-1.257 5.234a.75.75 0 00.515 1.076 32.91 32.91 0 003.256.508 3.5 3.5 0 006.972 0 32.903 32.903 0 003.256-.508.75.75 0 00.515-1.076A11.448 11.448 0 0116 8a6 6 0 00-6-6zM8.05 14.943a33.54 33.54 0 003.9 0 2 2 0 01-3.9 0z" clip-rule="evenodd"/></svg>`
	switcherIconPin   = pinIcon
	switcherIconGrid  = `<svg class="h-4 w-4 shrink-0" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true"><path fill-rule="evenodd" d="M4.25 2A2.25 2.25 0 002 4.25v2.5A2.25 2.25 0 004.25 9h2.5A2.25 2.25 0 009 6.75v-2.5A2.25 2.25 0 006.75 2h-2.5zm0 9A2.25 2.25 0 002 13.25v2.5A2.25 2.25 0 004.25 18h2.5A2.25 2.25 0 009 15.75v-2.5A2.25 2.25 0 006.75 11h-2.5zm9-9A2.25 2.25 0 0011 4.25v2.5A2.25 2.25 0 0013.25 9h2.5A2.25 2.25 0 0018 6.75v-2.5A2.25 2.25 0 0015.75 2h-2.5zm0 9A2.25 2.25 0 0011 13.25v2.5A2.25 2.25 0 0013.25 18h2.5A2.25 2.25 0 0018 15.75v-2.5A2.25 2.25 0 0015.75 11h-2.5z" clip-rule="evenodd"/></svg>`
)

// switcherRecentMax is how many entries the bar's Recent row shows.
const switcherRecentMax = 8

// dockRecentMax is how many entries the dock's Recent tab shows (switcher_dock.go;
// operator decision: "8 on the bar, up to 30 in the dock", from the same
// recents). The first switcherRecentMax are the bar's row; the rest travel as
// Switcher.RecentMore, hrefs only. recents.MaxPerOwner must stay above it
// (TestTheRecentsStoreKeepsEnoughForTheDock), so a few gone sessions among the
// stored rows cannot leave the tab short.
const dockRecentMax = 30

// SwitcherCurrent names the page's own session: an agent by id, or a mirrored
// window by its address (AgentID 0). A window addressed by its session alone
// (Window "") is the current one whichever of that session's windows an entry
// names.
type SwitcherCurrent struct {
	AgentID int64
	Mirror  MirrorRef
	// Back is the page itself, where the bar's pin toggle sends the browser
	// back to after a post without script: a Terminal view names its own
	// address, so a pin there does not land on the session's other view. ""
	// is the session's own page (its sidebar row's link, newSwitcherPin).
	Back string
	// Now is the server's clock, which every pill's focus age is worked out at
	// (FocusAgeOf): the clock the Asks list, a notice's push and the chief's
	// tools age titles by. Zero: time.Now.
	Now time.Time
}

// is reports whether e is the page's own session.
func (c SwitcherCurrent) is(e listEntry) bool {
	if e.agent != nil {
		return c.AgentID != 0 && e.agent.ID == c.AgentID
	}
	m := e.mirror
	return c.AgentID == 0 && c.Mirror.Host != "" && m.Host == c.Mirror.Host && m.Session == c.Mirror.Session &&
		(c.Mirror.Window == "" || m.Window == c.Mirror.Window)
}

// Switcher is the bar's content, resolved on the server: one list per view.
type Switcher struct {
	Recent, Waiting, Pins, All []SwitcherItem
	// RecentMore is the hrefs of Recent's entries switcherRecentMax+1 to
	// dockRecentMax, in visit order: the dock's Recent tab draws them from the
	// All row's pills (every one of them is one), after the bar's own.
	RecentMore []string
	// MenuCount, when set, is the ☰ badge's first count: THE ONE OPEN COUNT
	// (internal/api asksPendingOf), set wherever the Asks queue is served, so
	// the badge drawn with the page says what the badge's own route
	// (NavWaitingPath) says. nil: the Waiting view's length (no queue served).
	MenuCount *int
	// pin is the page's own session as the bar's pin toggle posts it; nil
	// when the page is no session or its session is not among the entries.
	pin *switcherPin
}

// SwitcherItem is one entry of a view.
type SwitcherItem struct {
	Href, Label string
	// Kind is "agent" or "mirror".
	Kind string
	// Current: the page's own session (drawn, not linked).
	Current bool
	// Waiting: the entry waits on the viewer (listEntry.waiting).
	Waiting bool
	// Attention is the entry's attention (its card's): with Waiting, what its
	// waiting mark draws (entryWaitMark).
	Attention *CardAttention
	// Host and HostIcon are the entry's host and its icon key — its sidebar row's:
	// the cluster for an agent, the window's host's otherwise. HostNamed: the
	// label already spells the host (labelNamesHost), so the icon is
	// decorative.
	Host, HostIcon string
	HostNamed      bool
	// Code and Title are what the search finds the entry by (palette.go's paletteBox):
	// Code its tmux codename ("mango:2") for a window — its "<session>:<index>"
	// title when the host named none — or its name for an agent; Title what it
	// is called beyond that (its display name, its focus), "" for nothing more.
	Code, Title string
	// Words are what the search finds the entry by AFTER its codename and
	// title, as plain words: its repository (its checkout folder or an agent's,
	// and the chip's when that differs: chipRepoWord), its kind, — a window's — its
	// raw tmux session name and host, and the viewer's own tags on it
	// (sessionTagWords); "" for none. Space-separated, lower-cased.
	Words string
	// Prev is the entry's previous focus titles, newest first, one per line
	// (switcherPrevTitles): what the search finds it by after its current
	// title, and shows as "Previously: …" when that is why it matched.
	Prev string
	// Focus is the entry's current focus title, plained; "" for none. The
	// dock's row draws it as its second line (data-switcher-focus): Title
	// joins it with the display name, so it cannot be split back out.
	Focus string
	// FocusAge is how old Focus is (FocusAgeOf, at render time): the dock and
	// the palette draw it beside the title (data-switcher-focus-age,
	// data-switcher-focus-stale).
	FocusAge FocusAge
	// Repository is the repository the entry works in, as the chief's
	// fleet_list row names it (`repository`): focus.RepoOf over a window's
	// GitHub <owner>/<name> and newest pull requests' repositories
	// (MirrorCardView.PRRepos, cached by internal/api), or an agent's
	// <owner>/<name>. "" for none — a plain checkout folder names none, so it
	// draws no chip and adds no word. The dock and the palette draw it as a chip before the
	// focus title (entryRepoAttrs): its short name, the whole one in its
	// tooltip.
	Repository string
	// Named: the entry is called by a HUMAN name (internal/sessionname), so
	// its technical ids — the host the dock writes beside the name — are
	// left off the main surfaces (they stay in Tip and in Words).
	Named bool
	// TmuxAt and TmuxCode are the entry's MirrorCardView.TmuxAt / TmuxCode:
	// the pill's second line (TmuxCode); and the line under the focus (TmuxAt,
	// entryTmuxAttr's data-switcher-tmux) of the dock's row, the sidebar's row
	// (navRowName) and the command palette's row; "" for none, and always for
	// an agent.
	TmuxAt, TmuxCode string
	// InTeam is the Label without the entry's team (sessionSwitcherLabels'
	// bare): what its sidebar row shows under its team's heading, which
	// already names the team. The row's data-switcher-name stays the Label,
	// so the palette still tells the viewer's chief from a team's.
	InTeam string
	// Tip is the entry's tooltip: its Label, then — when it is called by a
	// human name (internal/sessionname) — the technical id that name hides
	// (an agent's slug; a window's codename, tmux address and host).
	Tip string
}

// switcherName is an entry's WHOLE name, what its pill shows:
//
//   - a window with a codename (Label, unless it only repeats the session): the
//     label as shown, ":<index>" and all ("mango:1");
//   - a window with none: its "<session>:<window index>" title (or the session
//     name, for a per-session host);
//   - an agent: its display name (or name), WHOLE. A pill is as wide as its
//     label (operator ask: "ensure that it's always wide enough to show the
//     full title"), so there is no "…" to add.
//
// 🔴 NOTHING IS CUT FROM IT. It used to have a SHORT form — the codename
// without its ":<index>" — drawn whenever no other entry of the view shared
// it, so a pill read "mango" for "mango:8" (operator report: "it's missing
// the number after the colon").
//
// 🔴 A SESSION WITH A HUMAN NAME IS CALLED BY IT (internal/sessionname: its
// manual or auto name, an agent's task name), never by the codename: that
// stays its search Code and its pill's tooltip.
func switcherName(e listEntry) string {
	if e.agent != nil {
		return sessionTitle(e.agent.SessionName, e.agent.DisplayName, e.agent.Name)
	}
	m := e.mirror
	if m.SessionName.Human() {
		return m.SessionName.Text
	}
	// Its codename as a person reads it: no tmux window index (mirror.PlainCode).
	return mirror.PlainCode(mirrorCodeName(*m))
}

// mirrorCodeName is a window's technical name: its codename (Label, unless it
// only repeats the session) — "mango:1" — else its "<session>:<window index>"
// title, else its session name. What the palette finds it by first (Code),
// and what it is called while it has no human name.
func mirrorCodeName(m MirrorCardView) string {
	if m.Label != "" && m.Label != m.Session {
		return plainOr(m.Label, m.Session)
	}
	return plainOr(m.Title, m.Session)
}

// entryTip is e's tooltip (SwitcherItem.Tip): label, then the technical id a
// human name hides, when it is one and says something label does not.
//
// A mirrored session's technical id (its tmux address) is NOT a tooltip's: the
// tip says where it runs in words (sessionname.Name.Place, "on atlas"), and the
// address is its page's ⓘ (the operator rule).
func entryTip(e listEntry, label string) string {
	n := entryName(e)
	if n.Place != "" {
		if n.Human() {
			return label + " · " + n.Place
		}
		return label
	}
	if n.Human() && n.Technical != "" && n.Technical != label {
		return label + " · " + n.Technical
	}
	return label
}

// entryName is e's resolved name as the server sent it (sessionname.Name),
// or — for a view built without one — what switcherName draws, as a fallback.
func entryName(e listEntry) sessionname.Name {
	if e.agent != nil && e.agent.SessionName.Text != "" {
		return e.agent.SessionName
	}
	if e.mirror != nil && e.mirror.SessionName.Text != "" {
		return e.mirror.SessionName
	}
	return sessionname.Name{Text: switcherName(e), Source: sessionname.SourceFallback}
}

// sessionSwitcherLabels is what each entry of one view says, in the entries'
// order: its whole name (switcherName), and when that is shared with another
// entry of the view (one label on two hosts) the name with the window's
// qualifier ("mango · laptop", "mango · window 2"), the minimal difference
// the list already decided (mirror.SessionView.Qualifier).
//
// The pill also draws its host's icon (switcherEntry), but the label does NOT
// lean on it: the text is disambiguated exactly as it would be without the
// icon, so the search palette, which draws no icons, reads the same.
//
// A TEAM's entry (listEntry.team: a team agent, a team host's session) whose
// name is shared also says its team, right after the name ("chief · Acme",
// "build-01 · Acme · hosta"): the viewer's chief and their team's are two
// entries called "chief", and a window's qualifier is decided within its own
// owner's list, so it cannot tell them apart. bare is each label WITHOUT the
// team — what a sidebar row under its team's heading shows (NavAgentsList),
// where the heading already says it.
func sessionSwitcherLabels(es []listEntry) (labels, bare []string) {
	labels, bare = make([]string, len(es)), make([]string, len(es))
	n := map[string]int{}
	for i, e := range es {
		labels[i] = switcherName(e)
		n[labels[i]]++
	}
	for i, e := range es {
		name := labels[i]
		shared := n[name] > 1
		// A human name is never qualified with the window's address or host:
		// those are what it hides (its tooltip and the detail page show them).
		q := ""
		if shared && e.mirror != nil && !e.mirror.SessionName.Human() {
			q = e.mirror.Qualifier
		}
		bare[i] = mirrorQualified(name, q)
		if _, team := e.team(); shared && strings.TrimSpace(team) != "" {
			name = mirrorQualified(name, team)
		}
		labels[i] = mirrorQualified(name, q)
	}
	return labels, bare
}

// labelNamesHost is whether a window's label already spells its host: the
// label carries the window's qualifier (sessionSwitcherLabels appended it) and
// the qualifier leads with the host — the cross-host form, mirror.qualify's
// first part ("mango · hosta", "Gold · hosta · window 2"). A one-host
// qualifier ("Gold · window 2", "Gold · scratch3:1") names no host. Then the pill's host icon is
// decorative: a screen reader would hear the host twice.
func labelNamesHost(m MirrorCardView, label string) bool {
	if m.Qualifier == "" || !strings.HasSuffix(label, mirrorQualifierSep+m.Qualifier) {
		return false
	}
	first, _, _ := strings.Cut(m.Qualifier, mirrorQualifierSep)
	return first == m.Host
}

// NewSwitcher resolves the bar against the entries (list, mirrors — internal/api
// builds them as it builds the sidebar's) and the viewer's recently opened refs
// (newest first).
func NewSwitcher(list []AgentCardView, mirrors []MirrorCardView, refs []RecentRef, cur SwitcherCurrent) *Switcher {
	entries := orderList(list, mirrors)
	byAgent := map[int64]listEntry{}
	byMirror := map[MirrorRef]listEntry{}
	var pins, waiting []listEntry
	var pin *switcherPin
	for _, e := range entries {
		if e.agent != nil {
			byAgent[e.agent.ID] = e
		} else {
			byMirror[e.mirror.Ref()] = e
		}
		if e.pinned() {
			pins = append(pins, e)
		}
		if e.waiting() {
			waiting = append(waiting, e)
		}
		if pin == nil && cur.is(e) {
			// nil for a team host's session (newSwitcherPin): no pin to offer.
			pin = newSwitcherPin(e)
			if pin != nil && cur.Back != "" {
				pin.back = cur.Back
			}
		}
	}
	var recent []listEntry
	seen := map[listEntry]bool{}
	for _, r := range refs {
		if len(recent) == dockRecentMax {
			break
		}
		var e listEntry
		var ok bool
		if r.AgentID != 0 {
			e, ok = byAgent[r.AgentID]
		} else {
			e, ok = byMirror[r.Mirror]
		}
		// Gone (deleted, no longer listed), the page itself, or a repeat.
		if !ok || cur.is(e) || seen[e] {
			continue
		}
		seen[e] = true
		recent = append(recent, e)
	}
	// The bar's row is the first switcherRecentMax, labelled against each
	// other as before; the rest are hrefs (the dock draws them from All).
	var more []string
	// One clock for every item's focus age (FocusAgeOf); NavAgentsList,
	// which has the page's own, passes that one.
	now := cur.Now
	if now.IsZero() {
		now = time.Now()
	}
	if len(recent) > switcherRecentMax {
		for _, it := range switcherItems(recent[switcherRecentMax:], cur, now) {
			more = append(more, it.Href)
		}
		recent = recent[:switcherRecentMax]
	}
	return &Switcher{Recent: switcherItems(recent, cur, now), RecentMore: more, Waiting: switcherItems(waiting, cur, now),
		Pins: switcherItems(pins, cur, now), All: switcherItems(entries, cur, now), pin: pin}
}

// switcherItems is es as one view's items, labelled against each other, with
// each focus title's age at now.
func switcherItems(es []listEntry, cur SwitcherCurrent, now time.Time) []SwitcherItem {
	labels, bare := sessionSwitcherLabels(es)
	out := make([]SwitcherItem, len(es))
	for i, e := range es {
		_, team := e.team()
		it := SwitcherItem{Label: labels[i], InTeam: bare[i], Current: cur.is(e), Waiting: e.waiting(), Tip: entryTip(e, labels[i]), Named: entryName(e).Human()}
		if e.agent != nil {
			a := e.agent
			it.Attention = a.Attention
			it.Href, it.Kind = a.PageHref(), "agent"
			it.Host, it.HostIcon = podHost, clusterIcon.Key
			it.Code = a.Name
			it.Title = switcherSearchTitle(a.Name, sessionTitle(a.SessionName, a.DisplayName, ""), plainOr(a.DisplayName, ""), focusTitle(a.Focus))
			// The host is a word too (the retired Agents list's host tabs): a
			// dispatched agent's is the cluster.
			it.Repository = focus.RepoOf("", a.Repo, nil)
			it.Words = switcherSearchWords(a.Repo, chipRepoWord(it.Repository, a.Repo), agents.KindLabel(a.Kind), podHost, team, sessionTagWords(a.Tags))
			it.Prev = switcherPrevTitles(a.PrevFocus)
			it.Focus = focusTitle(a.Focus)
			it.FocusAge = focusAgeOf(a.Focus, now)
		} else {
			m := e.mirror
			it.Attention = m.Attention
			it.Href, it.Kind = MirrorCardHref(*m), "mirror"
			it.Host, it.HostIcon = m.Host, m.HostIcon
			it.HostNamed = labelNamesHost(*m, labels[i])
			// The palette finds a window by its codename FIRST, whatever it is
			// called (its human name is the Title, after it).
			it.Code = mirrorCodeName(*m)
			it.Title = switcherSearchTitle(it.Code, nameIfHuman(m.SessionName), focusTitle(m.Focus))
			it.Repository = focus.RepoOf(m.GitHubRepo, m.Repo, m.PRRepos)
			it.Words = switcherSearchWords(m.Repo, chipRepoWord(it.Repository, m.Repo), mirrorKind(*m), m.Session, m.Host, team, sessionTagWords(m.Tags))
			it.Prev = switcherPrevTitles(m.PrevFocus)
			it.Focus = focusTitle(m.Focus)
			it.FocusAge = focusAgeOf(m.Focus, now)
			it.TmuxAt, it.TmuxCode = m.TmuxAt, m.TmuxCode
		}
		out[i] = it
	}
	return out
}

// focusAgeAttrs is it's focus age as the attributes the dock and the palette
// draw it from (FocusAgeOf decided it; the scripts only draw it): none when
// the age is not shown.
func focusAgeAttrs(it SwitcherItem) g.Node {
	if it.Focus == "" || it.FocusAge.Text == "" {
		return nil
	}
	return g.Group{
		g.Attr("data-switcher-focus-age", it.FocusAge.Text),
		g.If(it.FocusAge.Stale, g.Attr("data-switcher-focus-stale", "")),
	}
}

// entryRepoAttrs is it's repository as the attributes the dock's row and the
// palette's result draw their repo chip from (the server decided both
// strings; the scripts only draw them): data-switcher-repo, what the chip
// says (RepoShortName), and data-switcher-repo-full, the whole label for its
// tooltip and accessible name. None when the entry has no repository: no
// placeholder is drawn.
//
// 🔴 THE SAME REPOSITORY AS fleet_list's ROW, BY THE SAME CALL (focus.RepoOf),
// over the same inputs: the checkout and the session's newest pull requests'
// repositories. The pull requests come from internal/api's cache
// (session_repo_cache.go), so a render reads none; until it holds a
// session's (or with the fleet digest off, when fleet_list weighs none
// either) RepoOf names the checkout's GitHub repository, or none.
func entryRepoAttrs(it SwitcherItem) g.Node {
	short := RepoShortName(it.Repository)
	if short == "" {
		return nil
	}
	return g.Group{
		g.Attr("data-switcher-repo", short),
		g.Attr("data-switcher-repo-full", it.Repository),
	}
}

// RepoShortName is what a repo chip says for a focus.RepoOf label: an
// <owner>/<name>'s name alone ("acme/widget" → "widget"), any other label as
// it is; "" for none. The owner is left off to keep the chip narrow — it
// shares one line with the focus title and its age — and is rarely what tells
// two of the viewer's sessions apart; the whole label stays in the chip's
// tooltip and accessible name.
func RepoShortName(label string) string {
	label = strings.TrimSpace(label)
	if i := strings.LastIndexByte(label, '/'); i >= 0 {
		return label[i+1:]
	}
	return label
}

// chipRepoWord is the entry's chip repository (SwitcherItem.Repository) as a
// search word, so typing what the chip says finds the entry — "" when it is
// the repository word already there (repo: a window's checkout folder, an
// agent's repository), so the words do not repeat it. The folder is not
// always the chip's: a worktree folder, a GitHub origin named otherwise, or a
// session whose pull requests land elsewhere.
func chipRepoWord(chip, repo string) string {
	if strings.EqualFold(strings.TrimSpace(chip), strings.TrimSpace(repo)) {
		return ""
	}
	return chip
}

// focusTitle is f's title, plained; "" for none.
func focusTitle(f *FocusView) string {
	if f == nil {
		return ""
	}
	return plainOr(f.Title, "")
}

// switcherSearchTitle is the distinct, non-empty names in names that are not
// code, joined by " · ": what the search shows and matches as an entry's title.
func switcherSearchTitle(code string, names ...string) string {
	var out []string
	seen := map[string]bool{code: true, "": true}
	for _, n := range names {
		if n = strings.TrimSpace(n); !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return strings.Join(out, " · ")
}

// switcherPrevTitles is titles, each on one line (white space collapsed),
// distinct and non-empty, joined by newlines: an entry's data-switcher-prev.
// A focus title is single-line already (focus.Clean); the collapse keeps the
// separator unambiguous whatever reaches it.
func switcherPrevTitles(titles []string) string {
	var out []string
	seen := map[string]bool{"": true}
	for _, t := range titles {
		if t = strings.Join(strings.Fields(t), " "); !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

// switcherSearchWords is the non-empty parts, lower-cased and joined by
// spaces: an entry's data-switcher-words.
func switcherSearchWords(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.ToLower(strings.Join(strings.Fields(p), " ")); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " ")
}

// view is the items of view key.
func (s *Switcher) view(key string) []SwitcherItem {
	switch key {
	case SwitcherWaiting:
		return s.Waiting
	case SwitcherPins:
		return s.Pins
	case SwitcherAll:
		return s.All
	}
	return s.Recent
}

// switcherBar is the bar: the view button, one row per view (Recent shown, the
// others hidden until the script picks them), the search button and, on a
// session's page, the ⋯ — then the view menu and the ⋯ menu, both popovers.
// pinned: the bar spans the screen and is the last thing above its edge — the
// last row of the Rendered view's pinned composer, or of a Terminal view's
// column (in flow, at the column's foot) — so it is inset (switcherPinnedPad)
// and padded by the safe-area insets; otherwise (the agent page, inside its
// already-inset pane) it lines up with the form above it.
// Nothing when s is nil.
//
// moreElsewhere: the page draws the ⋯ BUTTON itself, outside the bar — the
// Rendered view's composer, in its button row (ComposerView.MoreInRow) — so the
// bar leaves it out; the menu it opens, and the tag editor, are still the
// bar's (they are popovers: where they sit in the document moves nothing).
func switcherBar(s *Switcher, pinned bool) g.Node { return switcherBarWith(s, pinned, false) }

// switcherBarWith is switcherBar with moreElsewhere (above).
func switcherBarWith(s *Switcher, pinned, moreElsewhere bool) g.Node {
	if s == nil {
		return nil
	}
	rows := make([]g.Node, 0, len(switcherViews))
	for _, v := range switcherViews {
		rows = append(rows, switcherRow(s, v.key, v.empty, v.key != SwitcherRecent))
	}
	return g.Group{
		Nav(
			ID(SwitcherID),
			g.Attr("aria-label", "Switch session"),
			g.Attr("data-switcher-view", SwitcherRecent),
			// A sideways swipe here is the bar's, not the sidebar edge-swipe's
			// (appScript's ownsSideways), as on the Recent strip.
			g.Attr("data-own-swipe", ""),
			// 🔴 ABSOLUTE, ON ROOM ITS CONTAINER RESERVED (switcherRoom): the
			// bar's markup comes after the form, and a browser may paint the
			// page with the form parsed and the bar not yet — measured, the
			// Rendered view's composer then grew 61→106px under the reader
			// (layout shift 0.0047–0.012 at 1280×800). Reserved by the
			// container's padding from its first byte, the bar's arrival moves
			// nothing.
			//
			// 🔴 AND ITS HEIGHT IS FIXED TOO, to exactly that room: a frame can
			// also land with the <nav> parsed and its row not yet, a 1px bar at
			// the bottom that then grew to 45px and moved up by 44 (measured on a
			// 200-message agent page under a parser stall inside the bar).
			Class("absolute inset-x-0 bottom-0 border-t border-line bg-bg "+switcherHeight(pinned)+classIf(pinned, " "+switcherPinnedPad)+" [&[data-switcher-pending]]:invisible"),
			// 🔴 AND INVISIBLE UNTIL ITS SCRIPT (straight after it) HAS RUN: a
			// frame can land mid-bar too, with the button's Recent icon parsed and
			// the stored view's not yet swapped in (0.00059 at 390px, with the
			// title, under a parser stall there, when the button still had a
			// text label). The bar's room is reserved, so its appearing moves
			// nothing; a <noscript> rule shows it without script.
			g.Attr("data-switcher-pending", ""),
			Div(
				// No gap: each control's 44px box spaces its 32px face from the next.
				Class("flex h-11 min-w-0 items-center"),
				Button(
					ID("switcher-toggle"),
					Type("button"),
					// Opens the view menu: the browser's popover toggle, so it opens,
					// closes on a second tap, a tap outside and Escape with no script.
					g.Attr("popovertarget", switcherMenuID),
					g.Attr("aria-haspopup", "menu"),
					g.Attr("aria-expanded", "false"),
					g.Attr("aria-controls", switcherMenuID),
					g.Attr("aria-label", switcherToggleLabel(SwitcherRecent)),
					g.Attr("title", switcherToggleLabel(SwitcherRecent)),
					// ICON ONLY (the operator asked for an icon in place of the
					// label): every view's icon is drawn, the shown view's
					// visible and the others hidden, so a pick (and the stored
					// view, before paint) only toggles `hidden` inside a fixed
					// 32px face — nothing beside it moves. A 44×44 target.
					Class(switcherIconButtonClass),
					Span(
						Class(switcherIconFaceClass+" group-aria-expanded:bg-s3 group-aria-expanded:text-fg"),
						g.Group(g.Map(switcherViews, func(v struct{ key, name, icon, menu, empty string }) g.Node {
							return Span(
								g.Attr("data-switcher-icon", v.key),
								g.Attr("role", "img"),
								g.Attr("aria-label", v.name),
								g.Attr("title", v.name),
								g.If(v.key != SwitcherRecent, g.Attr("hidden", "")),
								Class("inline-flex"),
								g.Raw(v.icon),
							)
						})),
					),
				),
				g.Group(rows),
				Button(
					ID(switcherSearchOpenID),
					Type("button"),
					// Opens the command palette (palette.go), the one the
					// sidebar's magnifier opens.
					g.Attr(paletteOpenAttr, ""),
					g.Attr("aria-haspopup", "dialog"),
					g.Attr("aria-expanded", "false"),
					g.Attr("aria-controls", paletteID),
					g.Attr("aria-keyshortcuts", "/"),
					g.Attr("aria-label", "Search"),
					g.Attr("title", "Search (/)"),
					Class(switcherIconButtonClass),
					Span(
						Class(switcherIconFaceClass),
						g.Raw(searchIconSVG),
					),
				),
				g.If(!moreElsewhere, switcherMoreButton(s)),
			),
			switcherViewMenu(s),
			switcherMoreMenu(s),
			switcherTagsEditor(s),
		),
		switcherScript(),
		NoScript(StyleEl(g.Raw(`#` + SwitcherID + ` { visibility: visible !important; }`))),
	}
}

// The ids of the view menu and the bar's search button (the palette's own are
// palette.go's; the ⋯ menu's are switcher_pin.go's).
const (
	switcherMenuID       = "switcher-views"
	switcherSearchOpenID = "switcher-search-open"
)

// 🔴 THE BAR IS TIGHT SO THE PILLS GET THE ROOM (the operator asked for less
// padding around and on the bar's buttons, so more of the session pills
// show). 🔴 BUT EVERY ICON BUTTON — the view button, the search, the ⋯ — KEEPS
// A 44×44 TARGET (operator decision; e2e/tests/layout.spec.ts measures it):
// the room comes from elsewhere. The pinned bar has no inset of its own (only
// the safe-area insets: each button's 44px box already holds its 32px face
// 6px in from the edge), the bar's row has no gaps between its controls (the
// same 6px margins space them), and the pills are px-2. Measured at 390px
// wide, the shown row's clientWidth: 182px → 258px on a Terminal view's
// screen-wide bar (e2e/tests/pins.spec.ts), 174px → 226px on an agent's chat
// page, inside its pane (e2e/tests/composer-switcher.spec.ts).
const (
	switcherIconButtonClass = "press group inline-flex h-11 w-11 shrink-0 items-center justify-center"
	switcherIconFaceClass   = "inline-flex h-8 w-8 items-center justify-center rounded-lg bg-s2 text-fg2 ring-1 ring-inset ring-line transition group-hover:bg-s3"
	// switcherPinnedPad is the pinned bar's inset: the safe-area insets at its
	// sides and its foot, nothing more.
	switcherPinnedPad = "pl-[env(safe-area-inset-left)] pr-[env(safe-area-inset-right)] pb-[env(safe-area-inset-bottom)]"
)

// switcherViewMenu is the menu the view button opens: one radio item per view,
// the shown one checked, each with how many entries it holds (refreshed with
// the rows on a restore: RestoreRefreshAttr). A popover (top
// layer, out of flow): it opens upward from the button, placed by the script
// before it is shown, and its open and close are animated in CSS
// (web/css/input.css, #switcher-views) — at once under prefers-reduced-motion.
func switcherViewMenu(s *Switcher) g.Node {
	items := make([]g.Node, 0, len(switcherViews))
	for _, v := range switcherViews {
		items = append(items, Button(
			Type("button"),
			g.Attr("role", "menuitemradio"),
			g.Attr("aria-checked", strconv.FormatBool(v.key == SwitcherRecent)),
			g.Attr("data-switcher-pick", v.key),
			Class("group flex min-h-[44px] w-full items-center gap-2 rounded-lg px-3 text-left text-sm font-medium text-fg outline-none transition hover:bg-s2 focus-visible:bg-s2 aria-checked:text-accent"),
			g.Raw(`<svg class="h-4 w-4 shrink-0 invisible group-aria-checked:visible" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true"><path fill-rule="evenodd" d="M16.704 4.153a.75.75 0 01.143 1.052l-8 10.5a.75.75 0 01-1.127.075l-4.5-4.5a.75.75 0 011.06-1.06l3.894 3.893 7.48-9.817a.75.75 0 011.05-.143z" clip-rule="evenodd"/></svg>`),
			// The view's icon, the one the bar's button shows for it — so the
			// menu teaches what each icon means. Decorative: the words name it.
			Span(g.Attr("data-switcher-menu-icon", v.key), Class("inline-flex text-fg2 group-aria-checked:text-accent"), g.Raw(v.icon)),
			Span(Class("flex-1"), g.Text(v.menu)),
			// The count is redrawn with the rows on a back/forward-cache restore
			// (restore.go), from the same fresh copy, so it never disagrees with
			// the row it counts.
			Span(ID(switcherCountID(v.key)), Class("text-xs tabular-nums text-muted"), g.Attr("data-switcher-count", v.key), g.Attr(RestoreRefreshAttr, "switcher-count-"+v.key), switcherCountText(s, v.key)),
		))
	}
	return Div(
		ID(switcherMenuID),
		g.Attr("popover", ""),
		g.Attr("role", "menu"),
		g.Attr("aria-label", "Session views"),
		Class("m-0 min-w-[11rem] rounded-xl border-0 bg-s1 p-1 text-fg shadow-lg ring-1 ring-line"),
		g.Group(items),
	)
}

// switcherHeight is the bar's own height, the same room switcherRoom
// reserves (border-box, so the border and the safe-area padding are inside it).
func switcherHeight(pinned bool) string {
	if pinned {
		return "h-[calc(2.8125rem+env(safe-area-inset-bottom))]"
	}
	return "h-[2.8125rem]"
}

// switcherRoom is the bottom padding a container holding the bar reserves
// for it: its 44px row and 1px border (2.8125rem), plus the safe-area inset
// when pinned. The bar is absolutely placed in that padding (switcherBar).
func switcherRoom(pinned bool) string {
	if pinned {
		return "pb-[calc(2.8125rem+env(safe-area-inset-bottom))]"
	}
	return "pb-[2.8125rem]"
}

// THE BAR STEPS ASIDE FOR THE KEYBOARD AND ON A VERY SHORT SCREEN (operator
// decision). The bar at a screen's foot — a Terminal view's, the Rendered
// view's — is hidden and its room given back:
//
//   - while a soft keyboard is up: <html data-keyboard>, set by
//     switcherKeyboardJS on a touch screen (DockTouchQuery) when a text field
//     has focus AND the visual viewport is at least switcherKeyboardDrop px
//     shorter than the tallest it has been at this width. The bar comes back
//     when the keyboard goes (or the field loses focus). Hiding it answers the
//     reader's own input — focusing the box — never a page load. 🔴 NOT FOR A
//     FIELD INSIDE THE BAR (its Tags… editor, its Rename dialog): hiding the
//     bar would take that field's box away, blur it, clear the mark, show the
//     bar, and go round again — so a focused field in the bar never sets it;
//   - on a screen at most switcherShortMax tall (a landscape phone): by a CSS
//     media query (web/css/input.css), so it is decided before the first
//     paint and moves nothing. Only an IN-FLOW room ("flow": a Terminal
//     view's) — the Rendered view's pinned composer reserves its height in a
//     measured custom property whose first-paint fallback counts the bar, so
//     collapsing it there by a query would shift the transcript on load.
//
// The thresholds: 150px is less than any phone's soft keyboard (≈250–350px
// portrait, ≈200px landscape) and more than a browser toolbar collapsing as
// the page is used (≈50–100px), which must not flicker the bar. 30rem (480px)
// is taller than every landscape phone (≈320–430px) and shorter than the
// smallest portrait phone's page (≈550px on a 667px-tall phone, its browser
// chrome taken), so no phone held upright loses the bar without a keyboard.
//
// The agent chat page's bar (pinned false, inside its pane — the chief's page
// and every side chat's too) steps aside for the KEYBOARD only: its pane's
// room is marked "pane" (switcherRoomMarkPane), whose padding collapses to
// nothing rather than to the safe-area inset — the pane is already inside the
// page's inset column. Not by the short-screen query: the pane's room is not
// "flow".
const (
	switcherRoomAttr     = "data-switcher-room"
	switcherRoomPane     = "pane"
	switcherKeyboardDrop = 150
	switcherShortMax     = "30rem"
)

// switcherRoomMark marks the element whose bottom padding is the bar's room
// (switcherRoom(true)): "pinned" for the Rendered view's pinned composer,
// "flow" for a Terminal view's in-flow room.
func switcherRoomMark(pinned bool) g.Node {
	if pinned {
		return g.Attr(switcherRoomAttr, "pinned")
	}
	return g.Attr(switcherRoomAttr, "flow")
}

// switcherRoomMarkPane marks the agent chat pane whose bottom padding is its
// bar's room (switcherRoom(false)).
func switcherRoomMarkPane() g.Node { return g.Attr(switcherRoomAttr, switcherRoomPane) }

// classIf is s when ok, "" otherwise: an optional class suffix.
func classIf(ok bool, s string) string {
	if ok {
		return s
	}
	return ""
}

// switcherToggleLabel is the view button's accessible name while key is shown.
func switcherToggleLabel(key string) string {
	for _, v := range switcherViews {
		if v.key == key {
			return "Showing " + v.name + " sessions; choose a view"
		}
	}
	return ""
}

// switcherRowID and switcherCountID are a view's row and its count in the
// menu: the ids the out-of-band refresh swaps into (switcherRefresh).
func switcherRowID(key string) string   { return "switcher-list-" + key }
func switcherCountID(key string) string { return "switcher-count-" + key }

// switcherCountText is how many entries view key holds.
func switcherCountText(s *Switcher, key string) g.Node {
	return g.Text(strconv.Itoa(len(s.view(key))))
}

// switcherRowBody is what a view's row holds: its entries, or the line saying
// it holds none.
func switcherRowBody(s *Switcher, key, empty string) g.Node {
	items := s.view(key)
	if len(items) == 0 {
		return P(g.Attr("data-switcher-empty", ""), Class("truncate text-xs text-muted"), g.Text(empty))
	}
	return g.Group{g.Group(g.Map(items, switcherEntry)), switcherRecentMoreNode(s, key)}
}

// switcherRecentMoreAttr is Recent's entries past the bar's row (Switcher.RecentMore),
// one href per line, on a hidden LAST CHILD of the Recent row: a child, so the
// two refreshes that replace a row's children (the bfcache restore, restore.go;
// the pin toggle's out-of-band copy, switcherRefresh) keep it in step with the
// row at no extra cost. The dock (switcher_dock.go) reads it.
const switcherRecentMoreAttr = "data-switcher-recent-more"

// switcherRecentMoreNode is that child, on Recent's row only, when there is more.
func switcherRecentMoreNode(s *Switcher, key string) g.Node {
	if key != SwitcherRecent || len(s.RecentMore) == 0 {
		return nil
	}
	return Span(g.Attr("hidden", ""), g.Attr(switcherRecentMoreAttr, strings.Join(s.RecentMore, "\n")))
}

// switcherRow is one view's row: its entries, scrolling sideways, or the
// line saying it holds none.
func switcherRow(s *Switcher, key, empty string, hidden bool) g.Node {
	body := switcherRowBody(s, key, empty)
	return Div(
		ID(switcherRowID(key)),
		g.Attr("data-switcher-list", key),
		// A page restored from the back/forward cache redraws its rows from
		// its own fresh copy (restore.go), so Pins and Recent are current —
		// and every entry still links the session it names now.
		g.Attr(RestoreRefreshAttr, "switcher-"+key),
		g.If(hidden, g.Attr("hidden", "")),
		Class("flex min-w-0 flex-1 items-center gap-1 overflow-x-auto"),
		body,
	)
}

// switcherRefresh is the bar's rows and counts as the pin toggle's answer
// carries them, out of band (RenderSwitcherPin): each swaps its CHILDREN into the element of
// its id, so the shown row (a `hidden` the script set) and the view stay as
// the viewer left them. The script skips a copy identical to what is drawn
// (switcherScript), so a refresh that changes nothing leaves focus and the
// row's sideways scroll alone.
func switcherRefresh(s *Switcher) g.Node {
	out := make(g.Group, 0, 2*len(switcherViews))
	for _, v := range switcherViews {
		out = append(out,
			Div(ID(switcherRowID(v.key)), hx("hx-swap-oob", "innerHTML"), switcherRowBody(s, v.key, v.empty)),
			Span(ID(switcherCountID(v.key)), hx("hx-swap-oob", "innerHTML"), switcherCountText(s, v.key)),
		)
	}
	return out
}

// switcherEntryBoxClass is an entry's 44px box: as wide as its pill, with NO
// cap — shrink-0, so the row's flex layout never squeezes it either. A label
// longer than the row makes the row scroll sideways (overflow-x-auto, inside
// its min-w-0 box), never the page.
const switcherEntryBoxClass = "inline-flex h-11 shrink-0 items-center"

// switcherPillClass is an entry's drawn 32px pill (the colours follow it):
// px-2 and gap-1, tight so more pills fit the row.
const switcherPillClass = "inline-flex h-8 items-center gap-1 rounded-full px-2 text-xs font-semibold ring-1 ring-inset "

// switcherLabelClass is an entry's label: one line, never truncated.
const switcherLabelClass = "whitespace-nowrap"

// With "Show tmux sessions" on, a named window's pill stacks its label over a
// second, smaller line, its codename (SwitcherItem.TmuxCode) — inside the
// same h-8 pill (15px + 12.5px of line boxes in its 32px), so the bar's
// height does not change. The codename is capped and cut with an ellipsis
// (a pill is as wide as its NAME, not its codename), and its host is left
// off: the pill's host icon names the host, and the dock row spells it.
const (
	switcherTwoLineClass  = "flex flex-col items-start leading-tight"
	switcherTmuxLineClass = "block max-w-[8rem] truncate text-[10px] font-normal text-fg2"
)

// SwitcherTmuxLineClass is switcherTmuxLineClass, for internal/api's tests.
const SwitcherTmuxLineClass = switcherTmuxLineClass

// switcherEntry is one entry: a real-load link (hx-boost="false", like a
// sidebar row's), or — the page's own session — the same chip, not a link.
func switcherEntry(it SwitcherItem) g.Node {
	// 🔴 A 44px TAP TARGET AROUND A 32px PILL: the entry fills the bar's h-11
	// row (every control in the app is a 44px target; e2e/tests/layout.spec.ts
	// measures it), and only the pill inside it is drawn.
	// Padded px-2 (was px-3: the bar was tightened so more pills show).
	const pill = switcherPillClass
	const box = switcherEntryBoxClass
	// The host's icon (#252): hostMark's fixed
	// 16px box, server-rendered, so it moves nothing; decorative when the
	// label already names the host.
	icon := hostMark(it.Host, it.HostIcon)
	if it.HostNamed {
		icon = hostMarkDecorative(it.Host, it.HostIcon)
	}
	inner := g.Group{
		g.If(it.Waiting, Span(g.Attr("data-switcher-wait", ""), g.Attr("role", "img"), g.Attr("aria-label", "Waiting on you"),
			Class("h-2 w-2 shrink-0 rounded-full bg-accent"))),
		g.If(it.Host != "", icon),
		switcherLabel(it),
	}
	// What the search finds the entry by (palette.go's paletteBox).
	search := g.Group{
		g.If(it.Code != "", g.Attr("data-switcher-code", it.Code)),
		g.If(it.Title != "", g.Attr("data-switcher-title", it.Title)),
		g.If(it.Words != "", g.Attr("data-switcher-words", it.Words)),
		g.If(it.Prev != "", g.Attr("data-switcher-prev", it.Prev)),
		// What the dock's row draws beside the label (switcher_dock.go): the
		// host as its own value (data-switcher-words folds it in lower-cased,
		// the icon only names it), and the current focus title alone.
		// Not for a named entry: the host is a technical id, in its tooltip.
		g.If(it.Host != "" && !it.Named, g.Attr("data-switcher-host", it.Host)),
		g.If(it.Focus != "", g.Attr("data-switcher-focus", it.Focus)),
		focusAgeAttrs(it),
		// The repo chip the dock's row and the palette draw (entryRepoAttrs).
		entryRepoAttrs(it),
		// The dock row's and the palette's codename line ("Show tmux sessions").
		entryTmuxAttr(it),
	}
	if it.Current {
		return Span(
			g.Attr("data-switcher-entry", it.Kind),
			g.Attr("data-switcher-current", ""),
			g.Attr("aria-current", "page"),
			g.Attr("title", it.Tip+" (this session)"),
			search,
			Class(box),
			// The entry's NAME, for the palette (its title is the tooltip, Tip).
			g.Attr("data-switcher-name", it.Label),
			Span(Class(pill+"bg-accent/15 text-accent ring-accent/40"), inner),
		)
	}
	return A(
		Href(it.Href),
		hx("hx-boost", "false"),
		// A link to a window's Rendered view is a warming source for the view
		// snapshots: web/static/mirror-snap.js's candidates() reads
		// a[data-snap-warm] (at most WARM_MAX a pass).
		g.If(strings.HasPrefix(it.Href, "/mirror/view?"), g.Attr("data-snap-warm", "")),
		g.Attr("data-switcher-entry", it.Kind),
		g.Attr("title", it.Tip),
		search,
		Class("press group "+box),
		g.Attr("data-switcher-name", it.Label),
		Span(Class(pill+"bg-s1/70 text-fg ring-line transition group-hover:bg-s2"), inner),
		// The entry's waiting mark, for the command palette's row (palette.go),
		// which draws a copy of it: the SIDEBAR's mark, the same call
		// (entryWaitMark), inert in a <template> after the pill, so the pill
		// draws only its own dot.
		paletteWaitMark(it),
	)
}

// paletteWaitMark is entryWaitMark in a <template> (paletteWaitMarkAttr), or
// nothing when the entry has no mark.
func paletteWaitMark(it SwitcherItem) g.Node {
	mark := entryWaitMark(it)
	if mark == nil {
		return nil
	}
	return Template(g.Attr(paletteWaitMarkAttr, ""), mark)
}

// entryTmuxAttr is an entry's "Show tmux sessions" place as the attribute the
// page's scripts draw it from — data-switcher-tmux="mango:1 @ atlas", the
// entry's TmuxAt (internal/api's one rule, names.go tmuxPlace, decided it) —
// or nothing when it has none (the switch off, a window called by its
// codename already, an agent). 🔴 ONE CALL, ON BOTH KINDS OF ENTRY ELEMENT: a
// switcher pill (switcherEntry) and a sidebar row (navAgentRow), the two
// elements the command palette builds its rows from (palette.go's
// musterPaletteEntry) and the dock its rows (switcher_dock.go's rowOf), so a
// pill and a row cannot carry the place differently.
// TestOnlyTheEntryHelpersDrawTheCodename pins its callers.
func entryTmuxAttr(it SwitcherItem) g.Node {
	return g.If(it.TmuxAt != "", g.Attr("data-switcher-tmux", it.TmuxAt))
}

// switcherLabel is an entry's label as its pill draws it: the name, and —
// with "Show tmux sessions" on — its codename line under it. The codename is
// text inside the link, so it is part of the pill's accessible name
// ("Billing migration mango:1").
func switcherLabel(it SwitcherItem) g.Node {
	name := Span(Class(switcherLabelClass), g.Text(it.Label))
	if it.TmuxCode == "" {
		return name
	}
	return Span(Class(switcherTwoLineClass), name,
		Span(g.Attr("data-switcher-tmux-line", ""), Class(switcherTmuxLineClass), g.Text(it.TmuxCode)))
}

// switcherScript applies the viewer's stored view at once (it runs as the bar
// is parsed, before it is painted), and wires the view menu and the search
// palette. Storage that throws (a private window, blocked site data) leaves
// Recent, and the menu still works for the page.
//
// INLINE after the bar, wherever it is drawn: below a session page's input
// (the agent page, the Rendered view, a Terminal view), as it was measured
// there, and in the global bar on every other sidebar page
// (switcher_global.go). One text, switcherJS.
func switcherScript() g.Node { return Script(g.Raw(switcherJS + switcherFadeJS)) }

// The row's edge fades (switcherFadeJS), as the attributes web/css/input.css
// keys its masks off.
const (
	switcherFadeStartAttr = "data-fade-start"
	switcherFadeEndAttr   = "data-fade-end"
)

// switcherFadeJS: A PILL CUT BY THE ROW'S EDGE READS AS "MORE TO SCROLL", NOT
// AS BROKEN (an operator report: the bar's last pill read "mango:1 · lap",
// cut mid-word by the edge). Operator decision: the row keeps scrolling
// sideways and every title stays whole (TestTitleEntriesAreWider; title-room
// and agents-switcher pin it) — so the edge FADES instead: a row with more to
// its right carries data-fade-end, one scrolled away from its start carries
// data-fade-start, and input.css masks that side to transparent. A row that
// fits carries neither and is drawn exactly as before.
//
// It only READS the row's scroll position (scrollLeft, scrollWidth,
// clientWidth) — it never writes it, so the offset the pin toggle's answer and
// a background refresh keep (host-icons.spec) is untouched. It re-reads on
// the row's own scroll, on a resize, when a row's entries are replaced (the
// out-of-band copy, a back/forward restore) or it is shown (a view switch),
// once the web font has loaded, and on pageshow. It runs in the bar's own
// script, so the first paint already has the right edges. A mask moves no
// layout.
//
// 🔴 THE WINDOW'S resize AND pageshow ARE BOUND ONCE PER WINDOW, and act on
// whichever bar the document holds NOW (window.__musterSwitcherFadeAll, which
// each bar's script replaces): the global bar is on every sidebar page, and a
// boosted navigation swaps the body — and the bar with its script — without a
// new window, so a listener bound per bar would pile up, one per page visited,
// each holding a detached bar. The row's own listeners (scroll, the
// MutationObserver) are on the row, and go with it.
const switcherFadeJS = `
(function () {
  var bar = document.getElementById('` + SwitcherID + `');
  if (!bar || bar.__musterSwitcherFade) return;
  bar.__musterSwitcherFade = true;
  function mark(row, attr, on) {
    if (on === row.hasAttribute(attr)) return;
    if (on) row.setAttribute(attr, ''); else row.removeAttribute(attr);
  }
  function fade(row) {
    if (!row || row.hidden) return;
    var max = row.scrollWidth - row.clientWidth;
    mark(row, '` + switcherFadeStartAttr + `', max > 1 && row.scrollLeft > 1);
    mark(row, '` + switcherFadeEndAttr + `', max > 1 && row.scrollLeft < max - 1);
  }
  var rows = bar.querySelectorAll('[data-switcher-list]');
  function all() { for (var i = 0; i < rows.length; i++) fade(rows[i]); }
  // The window's listeners call the CURRENT bar's (see above).
  window.__musterSwitcherFadeAll = function () {
    var b = document.getElementById('` + SwitcherID + `');
    if (b === bar) all();
  };
  for (var i = 0; i < rows.length; i++) {
    (function (row) { row.addEventListener('scroll', function () { fade(row); }, { passive: true }); })(rows[i]);
  }
  if (typeof MutationObserver !== 'undefined') {
    var mo = new MutationObserver(function (ms) {
      var seen = [];
      ms.forEach(function (m) { if (seen.indexOf(m.target) < 0) { seen.push(m.target); fade(m.target); } });
    });
    for (var j = 0; j < rows.length; j++) mo.observe(rows[j], { childList: true, attributes: true, attributeFilter: ['hidden'] });
  }
  if (!window.__musterSwitcherFadeBound) {
    window.__musterSwitcherFadeBound = true;
    var each = function () { if (window.__musterSwitcherFadeAll) window.__musterSwitcherFadeAll(); };
    window.addEventListener('resize', each);
    window.addEventListener('pageshow', each);
  }
  try { if (document.fonts) document.fonts.ready.then(all); } catch (e) {}
  all();
})();
`

// switcherOOBHandler takes the out-of-band copies of the bar's rows and
// counts (switcherRefresh, in the pin toggle's answer) and swaps them ITSELF, not htmx: the
// copy's CHILDREN go into the element of its id, which keeps the row itself
// (its hidden, the view), and a copy that says what is drawn already is not
// swapped at all.
//
// 🔴 NOT htmx's own innerHTML swap: htmx 2.0.4 inserted the copy ELEMENT into
// the row (two elements of one id, the row's entries one level down),
// measured in e2e/tests/host-icons.spec.ts. What it hands over here is the
// copy, or a fragment holding it; either way its children are used.
//
// 🔴 A SWAP KEEPS THE READER'S PLACE: a pill that had focus has it again
// after the swap (the pill of the same href, wherever the new order put it),
// and the row keeps its sideways scroll.
const switcherOOBHandler = `function (e) {
      var d = e.detail, t = d && d.target;
      if (!t || !t.closest || !t.closest('#` + SwitcherID + `') || !d.fragment) return;
      d.shouldSwap = false;
      var src = d.fragment;
      if (src.nodeType === 11 && src.childNodes.length === 1 && src.firstChild.nodeType === 1 && src.firstChild.id === t.id) src = src.firstChild;
      var box = document.createElement('div');
      for (var c = src.firstChild; c; c = c.nextSibling) box.appendChild(c.cloneNode(true));
      if (box.innerHTML === t.innerHTML) return;
      var a = document.activeElement, href = a && t.contains(a) && a.closest('a[data-switcher-entry]') ? a.closest('a[data-switcher-entry]').getAttribute('href') : null;
      var x = t.scrollLeft;
      t.replaceChildren.apply(t, Array.prototype.slice.call(box.childNodes));
      if (window.htmx) window.htmx.process(t);
      t.scrollLeft = x;
      if (href !== null) {
        var es = t.querySelectorAll('a[data-switcher-entry]');
        for (var i = 0; i < es.length; i++) if (es[i].getAttribute('href') === href) { es[i].focus({ preventScroll: true }); break; }
      }
    }`

// switcherOOBVersion is a hash of switcherOOBHandler: a window holding an
// older handler (or none, under an older build's "/" flag) rebinds.
func switcherOOBVersion() string {
	sum := sha256.Sum256([]byte(switcherOOBHandler))
	return hex.EncodeToString(sum[:6])
}

// switcherOOBJS binds switcherOOBHandler once per window and version,
// replacing an older version's.
var switcherOOBJS = `if (!window.__musterSwitcherOOB || window.__musterSwitcherOOB.v !== '` + switcherOOBVersion() + `') {
    if (window.__musterSwitcherOOB) document.removeEventListener('htmx:oobBeforeSwap', window.__musterSwitcherOOB.fn);
    window.__musterSwitcherOOB = { v: '` + switcherOOBVersion() + `', fn: ` + switcherOOBHandler + ` };
    document.addEventListener('htmx:oobBeforeSwap', window.__musterSwitcherOOB.fn);
  }`

// switcherKeyboardJS sets <html data-keyboard> while a soft keyboard is up
// (see switcherRoomMark): on a touch screen (DockTouchQuery — a fine pointer
// has no soft keyboard, and its height drops are window splits and docked
// developer tools), a text field has focus and the visual viewport is
// switcherKeyboardDrop px or more shorter than the tallest it has been at this
// width (a new width — a rotation — starts afresh). Bound once per window. In
// the view switch's frame (view_swap.go) the viewport measured is the TOP
// window's, as composerPinScript's is: a keyboard that only overlays the page
// shrinks the top window's visual viewport, never the frame's. A pinch (a
// scale other than 1) is not a keyboard.
var switcherKeyboardJS = `if (!window.__musterSwitcherKb) {
    window.__musterSwitcherKb = true;
` + keyboardViewportJS + `
    var root = document.documentElement, vw = kbWin();
    var kbWidth = -1, tallest = 0;
    // A SOFT KEYBOARD NEEDS A TOUCH SCREEN: the touch layout's own query
    // (DockTouchQuery), read live. With a fine pointer a same-width height
    // drop is a window split or docked developer tools, never a keyboard.
    var touch = window.matchMedia ? window.matchMedia('` + DockTouchQuery + `') : null;
    function typing() {
      var a = document.activeElement;
      if (!a || a.disabled || a.readOnly) return false;
      // A field INSIDE the bar (its Tags… editor, its Rename dialog: popovers
      // and a dialog drawn in the bar) is not a reason to hide the bar: that
      // would take the field's own box away, blur it, clear the mark, show the
      // bar, and go round again.
      if (a.closest && a.closest('#` + SwitcherID + `')) return false;
      if (a.isContentEditable || a.tagName === 'TEXTAREA') return true;
      return a.tagName === 'INPUT' && /^(text|search|email|url|tel|password|number)$/.test(a.type);
    }
    function kbCheck() {
      var m = kbMeasure(vw);
      if (!m) return;
      var w = vw.innerWidth, h = m.h;
      if (w !== kbWidth) { kbWidth = w; tallest = h; }
      if (h > tallest) tallest = h;
      var up = !!touch && touch.matches && typing() && tallest - h >= ` + strconv.Itoa(switcherKeyboardDrop) + `;
      if (up !== root.hasAttribute('data-keyboard')) root.toggleAttribute('data-keyboard', up);
    }
    kbCheck();
    vw.addEventListener('resize', kbCheck);
    if (vw.visualViewport) vw.visualViewport.addEventListener('resize', kbCheck);
    document.addEventListener('focusin', kbCheck);
    // On focusout the field still has focus; the next task sees where it went.
    document.addEventListener('focusout', function () { setTimeout(kbCheck, 0); });
    if (vw !== window) window.addEventListener('pagehide', function () {
      vw.removeEventListener('resize', kbCheck);
      if (vw.visualViewport) vw.visualViewport.removeEventListener('resize', kbCheck);
    });
  }`

// switcherJS is the bar's script (switcherScript).
var switcherJS = func() string {
	views, names := "[", "{"
	for i, v := range switcherViews {
		if i > 0 {
			views, names = views+",", names+","
		}
		views += strconv.Quote(v.key)
		names += strconv.Quote(v.key) + ":" + strconv.Quote(switcherToggleLabel(v.key))
	}
	return `
(function () {
  var bar = document.getElementById('` + SwitcherID + `');
  if (bar) bar.removeAttribute('data-switcher-pending'); // whole now (see switcherBar)
  // A property, not an attribute: htmx's history snapshot carries attributes,
  // and after Back an attribute guard left the restored toggle unbound.
  if (!bar || bar.__musterSwitcherBound) return;
  bar.__musterSwitcherBound = true;
  var VIEWS = ` + views + `], NAMES = ` + names + `};
  var KEY = '` + switcherViewKey + `';
  var btn = document.getElementById('switcher-toggle');
  var menu = document.getElementById('` + switcherMenuID + `');
  function picks() { return Array.prototype.slice.call(menu.querySelectorAll('[data-switcher-pick]')); }
  function show(v) {
    if (VIEWS.indexOf(v) < 0) v = VIEWS[0];
    bar.setAttribute('data-switcher-view', v);
    var rows = bar.querySelectorAll('[data-switcher-list]');
    for (var i = 0; i < rows.length; i++) rows[i].hidden = rows[i].getAttribute('data-switcher-list') !== v;
    // The button's icon: every view's is drawn, the shown one's not hidden.
    var icons = btn.querySelectorAll('[data-switcher-icon]');
    for (var j = 0; j < icons.length; j++) icons[j].hidden = icons[j].getAttribute('data-switcher-icon') !== v;
    btn.setAttribute('aria-label', NAMES[v]);
    btn.setAttribute('title', NAMES[v]);
    picks().forEach(function (p) { p.setAttribute('aria-checked', p.getAttribute('data-switcher-pick') === v ? 'true' : 'false'); });
  }
  function choose(v) {
    show(v);
    try { localStorage.setItem(KEY, v); } catch (e) {}
  }
  // The dock's tabs move THIS bar at once (switcher_dock.go): storage alone
  // would reach it only at the next parse. The latest bar's, after a swap.
  window.musterSwitcherShow = choose;
  var stored = null;
  try { stored = localStorage.getItem(KEY); } catch (e) {}
  if (stored) show(stored);
  function isOpen(p) { try { return p.matches(':popover-open'); } catch (e) { return false; } }
  function hide(p) { try { if (isOpen(p)) p.hidePopover(); } catch (e) {} }

  // --- the view menu: opens UPWARD from the button (the bar is at the bottom
  // of the screen), left-aligned to it, kept inside an 8px edge.
  function bottomOf() {
    var vv = window.visualViewport;
    return vv ? vv.height + vv.offsetTop : window.innerHeight;
  }
  // place puts popover m above its button b: left-aligned to it, or — the ⋯
  // menu, at the bar's right end — right-aligned (right).
  function place(m, b, right) {
    var r = b.getBoundingClientRect();
    m.style.position = 'fixed';
    m.style.inset = 'auto';
    m.style.margin = '0';
    var vw = document.documentElement.clientWidth;
    if (right) m.style.right = Math.max(8, Math.round(vw - r.right)) + 'px';
    else m.style.left = Math.max(8, Math.min(Math.round(r.left), vw - 8 - (m.offsetWidth || 176))) + 'px';
    m.style.bottom = Math.max(8, Math.round(window.innerHeight - r.top + 4 - (window.innerHeight - bottomOf()))) + 'px';
  }
  function placeMenu() { place(menu, btn, false); }
  var focusPick = false;
  // Placed BEFORE it is shown (beforetoggle): placed on toggle, it would be
  // painted once at the popover's default place and then jump.
  menu.addEventListener('beforetoggle', function (e) { if (e.newState === 'open') placeMenu(); });
  menu.addEventListener('toggle', function (e) {
    var open = e.newState ? e.newState === 'open' : isOpen(menu);
    btn.setAttribute('aria-expanded', open ? 'true' : 'false');
    if (open) {
      placeMenu();
      // The menu and the palette (palette.go) are never open together.
      var pal = document.getElementById('` + paletteID + `');
      if (pal) hide(pal);
      if (focusPick) {
        var cur = menu.querySelector('[aria-checked="true"]') || picks()[0];
        if (cur) cur.focus();
      }
      focusPick = false;
    } else if (menu.contains(document.activeElement)) {
      btn.focus();
    }
  });
  // --- THE TOUCH LAYOUT: THE VIEW BUTTON IS THE DOCK'S HANDLE (operator
  // decision 5; switcher_dock.go). Where the primary pointer is coarse, at any
  // width, a tap (or ArrowUp / ArrowDown) opens the dock on the shown view's
  // tab instead of the view menu, and the button names the dialog. A fine
  // pointer, however narrow the window, keeps the menu. Without script the
  // button's popovertarget opens the menu, as before.
  //
  // 🔴 THE DOCK IS ALWAYS THE TOP DOCUMENT'S. In the view switch's frame
  // (view_swap.go) this bar asks the parent's — view_swap.go's own framed
  // predicate — and ONLY when the parent has one: an older parent page has no
  // musterDock, and then nothing is prevented, so the frame's view menu opens
  // as it does today. The frame's own dock is never the fallback.
  function touchLayout() { try { return window.matchMedia('` + DockTouchQuery + `').matches; } catch (e) { return false; } }
  function dockHost() {
    var framed = false;
    try { framed = !!(window.frameElement && window.frameElement.hasAttribute('` + ViewFrameAttr + `') && window.parent.musterViews); } catch (e) {}
    var w = framed ? window.parent : window;
    try { return w.musterDock && typeof w.musterDock.open === 'function' ? w.musterDock : null; } catch (e) { return null; }
  }
  function handle() { return touchLayout() ? dockHost() : null; }
  // The button names what it opens: the dialog in the touch layout, the menu
  // otherwise. Synced now, once the document is parsed (appScript, which
  // defines musterDock, may come after the bar), and when the pointer changes.
  function syncHandle() {
    var dock = !!handle();
    btn.setAttribute('aria-haspopup', dock ? 'dialog' : 'menu');
    btn.setAttribute('aria-controls', dock ? '` + DockID + `' : '` + switcherMenuID + `');
  }
  syncHandle();
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', syncHandle);
  window.addEventListener('pageshow', syncHandle);
  try { window.matchMedia('` + DockTouchQuery + `').addEventListener('change', syncHandle); } catch (e) {}
  // Opened by a click, a key or a tap, it puts focus on the shown view, so
  // the arrows work at once (a pointer user never sees the ring: focus-visible).
  btn.addEventListener('click', function (e) {
    var dock = handle();
    syncHandle();
    // 🔴 THE CHECK COMES BEFORE preventDefault: with no dock to open, the
    // click is left alone and the button's popovertarget opens the menu.
    if (dock) {
      e.preventDefault();
      dock.open(bar, btn);
      return;
    }
    focusPick = true;
  });
  btn.addEventListener('keydown', function (e) {
    if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
      e.preventDefault();
      var dock = handle();
      if (dock) { dock.open(bar, btn); return; }
      focusPick = true;
      if (!isOpen(menu)) menu.showPopover();
    }
  });
  menu.addEventListener('keydown', function (e) {
    var it = picks(), i = it.indexOf(document.activeElement);
    function to(n) { it[(n + it.length) % it.length].focus(); }
    if (e.key === 'ArrowDown') { e.preventDefault(); to(i + 1); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); to(i - 1); }
    else if (e.key === 'Home') { e.preventDefault(); to(0); }
    else if (e.key === 'End') { e.preventDefault(); to(-1); }
    else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); hide(menu); btn.focus(); }
    else if (e.key === 'Tab') { hide(menu); }
  });
  menu.addEventListener('click', function (e) {
    var p = e.target && e.target.closest ? e.target.closest('[data-switcher-pick]') : null;
    if (!p) return;
    choose(p.getAttribute('data-switcher-pick'));
    hide(menu);
    btn.focus();
  });

  // --- the ⋯ menu (switcherMoreMenu; absent on a bar with no page session):
  // opens UPWARD from its button, right-aligned to it (an arrow key on the
  // button opens it too, focus on its item; Escape and Tab close it), and
  // closes once an item is used (the pin's form posts on).
  var more = document.getElementById('` + switcherMoreID + `');
  var moreBtn = document.getElementById('` + switcherMoreBtnID + `');
  var focusMore = false;
  function moreItems() { return Array.prototype.slice.call(more.querySelectorAll('[role=menuitem]')).filter(function (b) { return !b.hidden; }); }
  if (more && moreBtn) {
    more.addEventListener('beforetoggle', function (e) { if (e.newState === 'open') place(more, moreBtn, true); });
    more.addEventListener('toggle', function (e) {
      var open = e.newState ? e.newState === 'open' : isOpen(more);
      moreBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
      if (open) {
        place(more, moreBtn, true);
        var pal = document.getElementById('` + paletteID + `');
        if (pal) hide(pal);
        if (focusMore) { var it0 = moreItems()[0]; if (it0) it0.focus(); }
        focusMore = false;
      } else if (more.contains(document.activeElement)) {
        moreBtn.focus();
      }
    });
    moreBtn.addEventListener('click', function () { focusMore = true; });
    moreBtn.addEventListener('keydown', function (e) {
      if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
        e.preventDefault();
        focusMore = true;
        if (!isOpen(more)) more.showPopover();
      }
    });
    // One item, so no arrows or Home/End to move between items.
    more.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); hide(more); moreBtn.focus(); }
      else if (e.key === 'Tab') { hide(more); }
    });
    // An item's form is submitted (htmx posts it — its listener is the
    // form's, so it has run): the menu closes, and focus that was in it goes
    // back to the ⋯ (focus elsewhere — a pill — is left where it is).
    more.addEventListener('submit', function () {
      if (more.contains(document.activeElement)) moreBtn.focus();
      hide(more);
    });
  }

  window.addEventListener('resize', function () {
    if (isOpen(menu)) placeMenu();
    if (more && moreBtn && isOpen(more)) place(more, moreBtn, true);
  });

  // The out-of-band refresh rows (switcherOOBJS): bound per window AND
  // VERSION, not under a once-per-window flag — a window still running an
  // older build's switcher would have that flag set, and never bind this.
  ` + switcherOOBJS + `

  ` + switcherKeyboardJS + `
})();
`
}()
