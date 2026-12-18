package ui

import (
	"sort"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE SIDEBAR'S OFFICERS TAB (operator decisions, officers in the sidebar):
//
//   - 🔴 WHERE IT IS DRAWN: its own tab, Officers, beside Agents and Asks
//     (nav_tabs.go). This REPLACES the placement decision this file
//     documented before — an Officers group drawn inside the agent list,
//     directly below its top rows (the chief and every session waiting on the
//     operator) and above the rest of the list, which had itself replaced "below
//     the list and the team groups". The officers are standing staff the
//     operator checks on: a tab of their own puts them one tap away on a phone,
//     never under a long list. The tab is drawn only when the viewer can see
//     an officer (Features.OfficerRows); with none it is not there at all.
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
//     drawn below in its team's group). With the officers in a tab of their own
//     the arrows point at nothing, so that decision is replaced too: the
//     Agents tab draws no officer instance at all (navOfficerRowStandsIn), the
//     officer's row is marked waiting (navOfficerWaiting), and the Officers
//     tab's count says how many officers wait (nav_tabs.go). The tab thus
//     always holds exactly one row per officer, and a waiting session is never
//     drawn twice nor nowhere. Officers are never in Idle or Superseded, and
//     the chief is never treated as an officer.
//   - 🔴 A TEAM'S OFFICER FOLLOWS THE SAME RULE, ON PURPOSE. Its instance —
//     waiting or not — is not in its team's group in the Agents tab; its row
//     here (labelled with the team) is marked waiting and counted in the
//     Officers tab's count, as an own officer's is. One rule for every officer
//     means the operator looks for an officer in one place whoever owns it,
//     and the Agents tab's count never counts an officer's wait the Officers
//     tab also counts (TestATeamOfficersWaitingInstanceIsMarkedInOfficers).
//   - Which agent is an officer's instance is internal/api's ONE binding rule
//     (AgentCardView.Officer), never a name matched here.
//
// ⚠ A HOST OFFICER'S INSTANCES ARE WINDOWS, NOT AGENT ROWS (they are listed
// as mirrored sessions), so whether one runs is not known from the list: its
// row says neither running nor asleep (NavOfficer.OnHost) and opens its page.

// NavOfficersGroupID is the Officers tab's rows (navOfficersGroup): the
// element its <ul> is, inside the tab's list (NavOfficersListID).
const NavOfficersGroupID = "sidebar-officers-group"

// NavOfficer is one declared officer's row in the sidebar's Officers tab,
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
// in the Agents tab because its officer's row in the Officers tab stands in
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

// navOfficersGroup is the Officers tab's rows: one per officer
// (navOfficerRow), its instances (as the list met them) by officer, and how
// much needs the operator — the sum of the rows' "needs you" markers
// (navOfficerNeedsCount: the tab's count). Nothing when there is no
// officer. No heading: the tab names it.
func navOfficersGroup(officers []NavOfficer, instances []navOfficerInstance) (g.Node, int) {
	if len(officers) == 0 {
		return nil, 0
	}
	byKey := map[string][]navOfficerInstance{}
	for _, in := range instances {
		k := in.e.officer()
		byKey[k] = append(byKey[k], in)
	}
	var rows []g.Node
	waiting := 0
	for _, o := range navOfficerOrder(officers) {
		row, w := navOfficerRow(o, byKey[o.Key])
		rows = append(rows, row)
		waiting += navOfficerNeedsCount(o, w)
	}
	return Ul(
		ID(NavOfficersGroupID),
		g.Attr("data-nav-officers", ""),
		g.Attr("aria-label", "Officers"),
		Class("flex flex-col gap-0.5 pt-1"),
		g.Group(rows),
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

// navOfficerNeedsCount is what a row adds to the Officers tab's badge: its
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
// the old Officers group, and with the officers in a tab of their own there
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
