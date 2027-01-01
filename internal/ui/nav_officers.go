package ui

import (
	"sort"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE SIDEBAR'S OFFICERS SECTION (operator decisions, officers in the sidebar):
//
//   - 🔴 WHERE IT IS DRAWN: at the top of the Agents tab, above the agent list
//     (navOfficersSection). This REPLACES the Officers tab, whose place in the
//     bar the Pages tab took: officers and agents are both who works for the
//     operator, and pages had no quick way in. It is drawn only when the viewer
//     can see an officer (Features.OfficerRows); with none it is not there at
//     all.
//   - ITS HEAD is one 44px row: "Officers", their number, what of theirs needs
//     the viewer, and a link to the Officers page. It opens and shuts the
//     rows; open by default, the choice kept per browser (navOfficersOpenKey).
//     Shut, the head still says what needs the viewer, and the Agents tab's
//     count holds it either way.
//   - 🔴 IT NEVER TAKES THE PANEL FROM THE AGENTS: its rows scroll in a box of
//     their own beside the agent list's (never one inside the other), three
//     and a half rows high at most (five and a half in a tall window, a quarter
//     of a short one: navOfficersBoxClass), and the whole section at most half
//     of the panel (when More is open the panel is short).
//   - WHAT NEEDS THE VIEWER COMES FIRST in that box (navOfficersGroup): the
//     head must never say "2 need you" over rows that do not show them.
//   - ONE ROW PER DECLARED OFFICER the viewer can see — their own and their
//     teams' — awake or asleep. A team's officer is labelled with its team's
//     name. The roster is internal/api's (navOfficers): cheap in-memory and
//     batched reads, never a pod read.
//   - Each row says whether the officer is running or asleep, how many items
//     are queued for it, and — when it has a daily budget — the day's spend
//     against it ("$6.40 / $10") and "held" once the cap has stopped it for
//     the day. Nothing about spend when it has no budget, and no figure at all
//     when the spend could not be read (never a stale or zero one).
//   - It opens the live instance's chat while one runs, else the officer's
//     own page (/officers/...).
//   - 🔴 EVERY INSTANCE OF AN OFFICER THAT HAS A ROW IS DRAWN THROUGH THAT ROW,
//     AND ONLY THERE — ONE THAT WAITS ON THE OPERATOR INCLUDED. The earlier
//     placement lifted a waiting instance into the Agents list's waiting rows
//     and marked its officer's row "↑ waiting" (or "↓ waiting" for a team's,
//     drawn below in its team's group). With the officers in a place of their own
//     the arrows point at nothing, so that decision is replaced too: the agent
//     list draws no officer instance at all (navOfficerRowStandsIn), the
//     officer's row is marked waiting (navOfficerWaiting), and the section's
//     head says how much waits. The section thus
//     always holds exactly one row per officer, and a waiting session is never
//     drawn twice nor nowhere. Officers are never in Idle or Superseded, and
//     the chief is never treated as an officer.
//   - 🔴 A TEAM'S OFFICER FOLLOWS THE SAME RULE, ON PURPOSE. Its instance —
//     waiting or not — is not in its team's group in the agent list; its row
//     here (labelled with the team) is marked waiting and counted in the
//     head, as an own officer's is. One rule for every officer means the
//     operator looks for an officer in one place whoever owns it, and the
//     Agents tab's count never counts one wait twice
//     (TestATeamOfficersWaitingInstanceIsMarkedInOfficers).
//   - Which agent is an officer's instance is internal/api's ONE binding rule
//     (AgentCardView.Officer), never a name matched here.
//
// ⚠ A HOST OFFICER'S INSTANCES ARE WINDOWS, NOT AGENT ROWS (they are listed
// as mirrored sessions), so whether one runs is not known from the list: its
// row says neither running nor asleep (NavOfficer.OnHost) and opens its page.

// NavOfficersGroupID is the officers' rows (navOfficersGroup): the element
// their <ul> is, inside the section's list (NavOfficersListID).
const NavOfficersGroupID = "sidebar-officers-group"

// NavOfficersListID is the section's list: filled from the page's build or,
// out of band, by the Agents list's partial (navListsOOB). An old document's
// Officers tab has it under the same id.
const NavOfficersListID = "sidebar-officers-list"

// NavOfficersPanelID is the scroll box around that list, which the head opens
// and shuts. Not "sidebar-officers": that is the Officers link's id
// (nav_pages.go).
const NavOfficersPanelID = "sidebar-officers-panel"

// The section, its toggle, its number and its "N need you".
const (
	navOfficersSectionID = "sidebar-officers-section"
	navOfficersToggleID  = "sidebar-officers-toggle"
	navOfficersCountID   = "sidebar-officers-count"
	navOfficersNeedID    = "sidebar-officers-need"
)

// navOfficersOpenKey is where the viewer's open/shut choice is kept: "0" shut,
// anything else open.
const navOfficersOpenKey = "muster.nav.officers.open"

// navOfficersSection is the Officers section: its head, and its rows from the
// page's build (built) or, until the Agents list's next answer brings them,
// their height kept (navOfficersPending). count is how many officers there are
// when there is no build to count.
//
// A roster that empties while the page is open hides the section (has-[…]: the
// partial's "No officers" line is in it), as a page drawn then has none.
func navOfficersSection(built *navLists, count int) g.Node {
	body, need := navOfficersPending(count), 0
	if built != nil && built.officers != nil {
		body, count, need = built.officers, built.officerCount, built.officersWaiting
	}
	return g.Group{
		Div(
			ID(navOfficersSectionID),
			Class("flex max-h-[50%] shrink-0 flex-col overflow-hidden border-b border-line px-2 has-[[data-nav-officers-empty]]:hidden"),
			Div(
				Class("flex h-11 shrink-0 items-center"),
				Button(
					Type("button"),
					ID(navOfficersToggleID),
					g.Attr("aria-expanded", "true"),
					g.Attr("aria-controls", NavOfficersPanelID),
					Class("press group/off flex h-11 min-w-0 flex-1 items-center gap-2 rounded-lg px-3 text-left text-xs font-medium uppercase tracking-wide text-muted transition hover:bg-s2 hover:text-fg"),
					g.Raw(`<svg class="h-3.5 w-3.5 shrink-0 transition-transform group-aria-expanded/off:rotate-90" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M7 5l5 5-5 5"/></svg>`),
					Span(g.Text("Officers")),
					navOfficersCount(count, false),
					navOfficersNeed(need, false),
				),
				A(
					ID("sidebar-officers-all"),
					Href(OfficersPath),
					hx("hx-boost", "false"),
					g.Attr("aria-label", "All officers"),
					Class("press inline-flex h-11 min-w-[44px] shrink-0 items-center justify-center rounded-lg px-2 text-xs font-medium text-fg2 transition hover:bg-s2 hover:text-fg"),
					g.Text("All"),
				),
			),
			Div(
				ID(NavOfficersPanelID),
				Class(navOfficersBoxClass),
				Div(ID(NavOfficersListID), body),
			),
		),
		Script(g.Raw(navOfficersOpenJS)),
	}
}

// navOfficersBoxClass is the rows' scroll box. Its height ends in the middle of
// a row (44px rows, 2px apart, under 4px), so that more of them below shows.
const navOfficersBoxClass = "max-h-[min(25dvh,10.25rem)] min-h-0 overflow-y-auto overscroll-contain pb-1 [@media(min-height:900px)]:max-h-[16rem]"

// navOfficersOpenJS shuts the section when this browser left it shut — run as
// it is parsed, so it is never painted open first — and keeps each choice.
// Storage that throws leaves it open, and it still opens and shuts.
var navOfficersOpenJS = `(function () {
  var b = document.getElementById('` + navOfficersToggleID + `'), p = document.getElementById('` + NavOfficersPanelID + `');
  if (!b || !p) return;
  function set(open) { b.setAttribute('aria-expanded', open ? 'true' : 'false'); p.hidden = !open; }
  try { if (localStorage.getItem('` + navOfficersOpenKey + `') === '0') set(false); } catch (e) {}
  b.addEventListener('click', function () {
    set(p.hidden);
    try { localStorage.setItem('` + navOfficersOpenKey + `', p.hidden ? '0' : '1'); } catch (e) {}
  });
})();`

// navOfficersPendingMax is the most rows navOfficersPending keeps room for:
// past the box's own height (navOfficersBoxClass) on any screen.
const navOfficersPendingMax = 16

// navOfficersPending is the list before its rows arrive: as many empty 44px
// rows as there are officers, spaced as the rows are, so their arrival moves
// nothing below the section.
func navOfficersPending(n int) g.Node {
	n = max(1, min(n, navOfficersPendingMax))
	rows := make([]g.Node, n)
	for i := range rows {
		rows[i] = Div(Class("flex h-11 items-center px-3 text-xs text-muted"), g.If(i == 0, g.Text("Loading…")))
	}
	return Div(g.Attr("data-nav-officers-pending", ""), Class("flex flex-col gap-0.5 pt-1"), g.Group(rows))
}

// navOfficersCount is the head's number of officers.
func navOfficersCount(n int, oob bool) g.Node {
	return Span(ID(navOfficersCountID), g.If(oob, hx("hx-swap-oob", "outerHTML")), Class("tabular-nums"), g.Text(strconv.Itoa(n)))
}

// navOfficersNeed is the head's "3 need you" (NeedsYouWords, the rows' own
// phrase), the sum of the rows' markers; hidden at zero.
func navOfficersNeed(n int, oob bool) g.Node {
	return Span(
		ID(navOfficersNeedID),
		g.If(oob, hx("hx-swap-oob", "outerHTML")),
		g.Attr("data-count", strconv.Itoa(n)),
		g.If(n <= 0, g.Attr("hidden", "")),
		Class("ml-auto shrink-0 rounded-full bg-accent px-1.5 text-[11px] font-semibold normal-case tracking-normal text-on-accent"),
		g.Text(NeedsYouWords(n)),
	)
}

// NavOfficer is one declared officer's row in the sidebar's Officers section,
// composed by internal/api's navOfficers.
type NavOfficer struct {
	// Key is the officer's registry key (officers.Officer.Key): what an
	// instance's AgentCardView.Officer names.
	Key string
	// ID is the officer's id (`<type>:<area>`); Name what it is called ("" is
	// its id).
	ID, Name string
	// Repo is the repository it works on ("owner/name"), "" for none: what
	// it is for when its id's area says nothing better ("main",
	// navOfficerArea).
	Repo string
	// TeamOwner is the team that owns it, 0 for the viewer's own; Team that
	// team's name.
	TeamOwner int64
	Team      string
	// Href is its page (/officers/{id}, with the team's owner= when a team's).
	Href string
	// OnHost: its instances are host windows, so running or asleep is not
	// known from the sidebar's list (see the header).
	OnHost bool
	// Queued is how many items are queued for it; nil when not known (an
	// officer on an external HQ, or the count could not be read).
	Queued *int
	// Budget is its daily budget in USD (officers.Budget.DailyUSD), 0 none.
	Budget float64
	// Spent is its spend for the UTC day, nil when it has no budget or the
	// spend could not be read.
	Spent *float64
	// Held: the budget has stopped it for the day — internal/api's answer of
	// officers.Officer.OverBudget over Spent, never re-derived here. Only ever
	// true with Spent known.
	Held bool
	// Unread is how many of its "What it did" entries finished since the
	// viewer last opened its page (0: none, or not known).
	Unread int
	// Paused: its owner paused it; Trial: it runs as a trial run (shadow
	// mode). Both are its def's, read by internal/api (NavStates).
	Paused, Trial bool
	// NeedsYou is how many things from it need the viewer (internal/api's
	// needsYouCount: its drafts, asks and refusals); 0 none or not known.
	NeedsYou int
	// StuckFor is how long work has waited on it with nothing claimed or
	// finished, when internal/api's stuck rule (officerStuckFor) holds; 0
	// when it is not stuck.
	StuckFor time.Duration
}

// OfficerStuckWords is a stuck officer's state in words: "stuck: nothing
// claimed for 36 h" (whole hours). The sidebar's row and the Officers list
// both say it.
func OfficerStuckWords(d time.Duration) string {
	return "stuck: nothing claimed for " + strconv.Itoa(int(d/time.Hour)) + " h"
}

// NeedsYouWords is n things that need the viewer: "1 needs you", "3 need
// you"; "" for none. ONE PHRASE (internal/api needsYouPhrase).
func NeedsYouWords(n int) string {
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return "1 needs you"
	}
	return strconv.Itoa(n) + " need you"
}

// navOfficerInstance is one officer instance's entry, as the list met it.
type navOfficerInstance struct {
	e  listEntry
	it SwitcherItem
}

// navOfficerKeys is the set of officer keys that have a row.
func navOfficerKeys(officers []NavOfficer) map[string]bool {
	out := make(map[string]bool, len(officers))
	for _, o := range officers {
		if o.Key != "" {
			out[o.Key] = true
		}
	}
	return out
}

// navOfficerRowStandsIn reports whether entry e has no session row of its own
// in the agent list because its officer's row in the Officers section stands in
// for it: it is an officer's instance (AgentCardView.Officer) and not the
// chief — WAITING OR NOT (the header: the earlier "a waiting instance is
// lifted into the waiting rows" was replaced with the tabs). 🔴 ONE PREDICATE
// for the sidebar (NavAgentsWithOfficers, which also needs the officer to HAVE
// a row) and home's first-row fallback (HomeHref), so `/` never opens a row
// the Agents tab does not draw.
func navOfficerRowStandsIn(e listEntry) bool {
	return e.officer() != "" && !e.chief()
}

// navOfficerAwake reports whether an instance's stored status is one of a
// running agent's (started, or starting).
func navOfficerAwake(status string) bool {
	switch status {
	case "running", "provisioning", "pending":
		return true
	}
	return false
}

// navOfficerOrder sorts officers for the group: the viewer's own first, then
// each team's by its name (then its id), each by name and then key — a stable
// order whatever order they arrive in.
func navOfficerOrder(officers []NavOfficer) []NavOfficer {
	out := append([]NavOfficer(nil), officers...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.TeamOwner == 0) != (b.TeamOwner == 0) {
			return a.TeamOwner == 0
		}
		if a.TeamOwner != b.TeamOwner {
			if ta, tb := strings.ToLower(a.Team), strings.ToLower(b.Team); ta != tb {
				return ta < tb
			}
			return a.TeamOwner < b.TeamOwner
		}
		if na, nb := strings.ToLower(navOfficerName(a)), strings.ToLower(navOfficerName(b)); na != nb {
			return na < nb
		}
		return a.Key < b.Key
	})
	return out
}

// navOfficerName is what an officer's row calls it: its name, else its id.
func navOfficerName(o NavOfficer) string {
	if n := strings.TrimSpace(o.Name); n != "" {
		return n
	}
	return o.ID
}

// navOfficerArea is the row's identity word: what the officer is for, in
// words (OfficerAreaName, the one reading of an id's area) — "" when its id
// has no area, or when the name it is drawn under already says it (a name
// that IS its id, or one that names its area), so nothing is said twice. An
// area that says nothing ("main", every first officer's) gives way to the
// repository the officer works on, by its name; "Main" is said only when
// there is nothing better.
func navOfficerArea(o NavOfficer, name string) string {
	area := OfficerAreaName(o.ID)
	if strings.EqualFold(area, "main") {
		repo := strings.TrimSpace(o.Repo)
		if n := repo[strings.LastIndex(repo, "/")+1:]; n != "" {
			area = n
		}
	}
	if area == "" {
		return ""
	}
	n := strings.ToLower(strings.NewReplacer("-", " ", "_", " ").Replace(name))
	if strings.Contains(n, strings.ToLower(area)) {
		return ""
	}
	return area
}

// navOfficersGroup is the Officers section's rows: one per officer, those that
// need the operator first, else in navOfficerOrder
// (navOfficerRow), its instances (as the list met them) by officer, and how
// much needs the operator — the sum of the rows' "needs you" markers
// (navOfficerNeedsCount: the head's count). Nothing when there is no
// officer. No heading: the section's head names it.
func navOfficersGroup(officers []NavOfficer, instances []navOfficerInstance) (g.Node, int) {
	if len(officers) == 0 {
		return nil, 0
	}
	byKey := map[string][]navOfficerInstance{}
	for _, in := range instances {
		k := in.e.officer()
		byKey[k] = append(byKey[k], in)
	}
	var need, rest []g.Node
	waiting := 0
	for _, o := range navOfficerOrder(officers) {
		row, w := navOfficerRow(o, byKey[o.Key])
		if n := navOfficerNeedsCount(o, w); n > 0 {
			need, waiting = append(need, row), waiting+n
			continue
		}
		rest = append(rest, row)
	}
	return Ul(
		ID(NavOfficersGroupID),
		g.Attr("data-nav-officers", ""),
		g.Attr("aria-label", "Officers"),
		Class("flex flex-col gap-0.5 pt-1"),
		g.Group(need),
		g.Group(rest),
	), waiting
}

// navOfficerRow is one officer's row: a real-load link, 44px tall, like a
// session row (navAgentRow).
//
//   - Its link: the live instance's chat (the most recently active awake
//     instance, its name breaking a tie) while one runs, else Href, the
//     officer's page.
//   - Its second line: who it is — the team's name (a team's officer) and
//     what it is for (navOfficerArea) — then running, Idle, or asleep with
//     work queued (not for a host officer), and the queued count when it is
//     not zero.
//   - At its end: the spend against the budget, "held", and the waiting
//     marker when an instance waits on the operator (navOfficerWaiting; no
//     instance has a row of its own, navOfficerRowStandsIn). waiting reports it.
//   - It is the page's own (aria-current="true", as a session row) when the
//     page is one of its instances.
func navOfficerRow(o NavOfficer, instances []navOfficerInstance) (row g.Node, waiting bool) {
	// The most recently active first (the live pick), the name breaking a tie.
	sort.SliceStable(instances, func(i, j int) bool {
		a, b := instances[i].e.agent, instances[j].e.agent
		if ta, tb := a.lastActive(), b.lastActive(); !ta.Equal(tb) {
			return ta.After(tb)
		}
		return a.Name < b.Name
	})
	var live *AgentCardView
	current := false
	for _, in := range instances {
		if live == nil && navOfficerAwake(in.e.agent.Status) {
			live = in.e.agent
		}
		// Waiting: listEntry.waiting, the one waiting predicate — an own
		// instance's and a team's alike (the header).
		waiting = waiting || in.e.waiting()
		current = current || in.it.Current
	}
	href, state := o.Href, ""
	if !o.OnHost {
		state = "asleep"
		if live != nil {
			href, state = live.PageHref(), "running"
		}
	}
	name := navOfficerName(o)
	var facts []string
	// WHO IT IS first (the identity line): its team's name (a team's
	// officer), then what it is for (navOfficerArea) — seven officers of one
	// type share a name, and "Ledger Officer" ×7 with nothing else told none
	// of them apart.
	if o.TeamOwner != 0 && strings.TrimSpace(o.Team) != "" {
		facts = append(facts, o.Team)
	}
	if area := navOfficerArea(o, name); area != "" {
		facts = append(facts, area)
	}
	// ITS STATE, IN THIS ORDER (operator decision: never "running · N
	// queued" for a stuck officer, never "Idle" while something waits):
	//   - Paused, or Trial run — its switch and mode, when not plain live;
	//   - stuck — work waits and nothing has been claimed or finished for
	//     internal/api's threshold — INSTEAD of running/asleep and the queue;
	//   - else running or asleep, and "N queued" when work waits;
	//   - "Idle" only when it is asleep, nothing is queued, nothing needs
	//     the viewer and it is not paused: never beside waiting work.
	// What needs the viewer is the marker at the row's end
	// (navOfficerWaiting), not a fact.
	queued := o.Queued != nil && *o.Queued > 0
	needs := waiting || o.NeedsYou > 0
	switch {
	case o.Paused:
		facts = append(facts, "Paused")
	case o.Trial:
		facts = append(facts, "Trial run")
	}
	switch {
	case o.StuckFor > 0:
		facts = append(facts, OfficerStuckWords(o.StuckFor))
	case o.Paused:
		// Paused says it: no running or asleep beside it.
	case state == "asleep" && !queued && !needs:
		facts = append(facts, "Idle")
	case state != "":
		facts = append(facts, state)
	}
	if queued && o.StuckFor == 0 {
		facts = append(facts, strconv.Itoa(*o.Queued)+" queued")
	}
	tip := "Officer " + o.ID
	if o.TeamOwner != 0 && o.Team != "" {
		tip += " (" + o.Team + ")"
	}
	return Li(
		Class("min-w-0"),
		A(
			Href(href),
			hx("hx-boost", "false"),
			g.Attr("data-nav-officer", o.Key),
			// A running officer's row opens its session's page in place
			// (nav_inplace.go); an asleep one's officer page is a real load.
			navInPlaceRowAttrs(href),
			g.If(waiting, g.Attr("data-nav-wait", "")),
			g.If(state != "", g.Attr("data-nav-officer-state", state)),
			g.If(o.TeamOwner != 0, g.Attr("data-nav-officer-team", strconv.FormatInt(o.TeamOwner, 10))),
			g.If(current, g.Group([]g.Node{g.Attr("aria-current", "true"), g.Attr("data-nav-current", "")})),
			g.Attr("title", tip),
			// What the command palette finds it by on a page with no switcher
			// (palette.go's fallback reads a[data-nav-officer] too): its name,
			// and its id and team as words.
			g.Attr("data-switcher-name", name),
			g.Attr("data-switcher-words", strings.TrimSpace(o.ID+" "+o.Team)),
			Class("press flex min-h-[44px] w-full min-w-0 items-center gap-2 rounded-lg border-l-4 px-3 text-left text-sm font-medium transition border-l-transparent "+navRowTone(current)),
			Span(
				Class("flex min-w-0 flex-1 flex-col leading-tight"),
				Span(g.Attr("data-nav-name", ""), Class("truncate"), g.Text(name)),
				g.If(len(facts) > 0, Span(g.Attr("data-nav-officer-facts", ""), Class(navTmuxLineClass), g.Text(strings.Join(facts, " · ")))),
			),
			g.If(o.Unread > 0, Span(g.Attr("data-nav-officer-unread", strconv.Itoa(o.Unread)),
				g.Attr("title", "New on its page since you last opened it"),
				Class("shrink-0 rounded-full bg-accent px-1.5 text-[11px] font-semibold tabular-nums text-on-accent"), g.Text(strconv.Itoa(o.Unread)+" new"))),
			navOfficerSpend(o),
			g.If(o.StuckFor > 0, g.Attr("data-nav-officer-stuck", strconv.Itoa(int(o.StuckFor/time.Hour)))),
			g.If(o.Held && o.Spent != nil, Span(g.Attr("data-nav-officer-held", ""),
				g.Attr("title", "Its daily budget is spent: it is not woken again until the next UTC midnight"),
				Class("shrink-0 text-[11px] font-semibold text-st-error-fg"), g.Text("held"))),
			navOfficerWaiting(waiting, o.NeedsYou),
		),
	), waiting
}

// navOfficerNeedsCount is what a row adds to the section head's count: its
// "N need you" (NavOfficer.NeedsYou, internal/api's one count), or 1 when
// only an instance of it waits on the operator — exactly what its marker
// (navOfficerWaiting) says, so the badge is the sum of the rows' markers.
func navOfficerNeedsCount(o NavOfficer, waiting bool) int {
	switch {
	case o.NeedsYou > 0:
		return o.NeedsYou
	case waiting:
		return 1
	}
	return 0
}

// navOfficerWaiting is a row's "needs you" marker: "N need you" when things
// from the officer need the viewer (NavOfficer.NeedsYou), else "needs you"
// when one of its instances waits on the operator, nothing when neither.
// ONE PHRASE (NeedsYouWords): never "waiting". 🔴 NO ARROW: the "↑ waiting"
// / "↓ waiting" it replaced pointed at the instance's own row above or below
// the old Officers group, and with the officers in a section of their own there
// is nothing above or below to point at — the row itself is the way to the
// instance (TestAWaitingOfficerInstanceMarksItsRowOnly).
func navOfficerWaiting(waiting bool, needsYou int) g.Node {
	words := NeedsYouWords(needsYou)
	if words == "" && waiting {
		words = "needs you"
	}
	if words == "" {
		return nil
	}
	return Span(g.If(waiting, g.Attr("data-nav-officer-waiting", "")),
		g.If(needsYou > 0, g.Attr("data-nav-officer-needs", strconv.Itoa(needsYou))),
		g.Attr("title", "Something from it needs you"),
		Class("shrink-0 rounded-full bg-accent px-1.5 text-[11px] font-semibold text-on-accent"), g.Text(words))
}

// navOfficerSpend is an officer's spend against its daily budget ("$6.40 /
// $10"): nothing with no budget, and nothing when the spend is not known.
func navOfficerSpend(o NavOfficer) g.Node {
	if o.Budget <= 0 || o.Spent == nil {
		return nil
	}
	text := "$" + strconv.FormatFloat(*o.Spent, 'f', 2, 64) + " / " + navUSD(o.Budget)
	return Span(
		g.Attr("data-nav-officer-spend", text),
		g.Attr("title", "Spent today (UTC) against its daily budget"),
		Class("shrink-0 text-[11px] font-normal tabular-nums text-muted"),
		g.Text(text),
	)
}

// navUSD is a budget in dollars: whole dollars without cents ("$10"), else
// with two places ("$7.50").
func navUSD(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	return "$" + strings.TrimSuffix(s, ".00")
}
