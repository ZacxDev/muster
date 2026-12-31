package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

// THE SIDEBAR'S OFFICERS SECTION (nav_officers.go; the section itself is
// nav_officers_section_test.go's). The rows are read off the Agents list's
// partial as a tabbed sidebar receives it: the agent list's rows, then — out of
// band — the Agents tab's count, the section's list (NavOfficersListID) and
// its head's number and "need you".
//
// Fixture values are pairwise distinct so no hardcoded literal can pass: the
// queued counts (3, 5, 1) are none of the spends or budgets; the budgets
// ($7.50, $12, $9) differ from each other and from every spend ($6.40,
// $13.25); one officer is over its budget and one under; the team (900) is
// none of the agents' ids; and an ordinary agent is NAMED like an officer's
// instance but carries no Officer (the server's binding rule said no).

const (
	navOffDocs  = "scout-k1"  // own, running (an idle instance), under budget
	navOffWeb   = "triage-k2" // own, asleep, over budget (held)
	navOffAudit = "audit-k3"  // own, its instance waits on the operator
	navOffOps   = "ops:watch" // the team's, asleep, spend unreadable
	navOffTeam  = int64(900)
	navOffTName = "Platform"
)

func navIntP(n int) *int           { return &n }
func navFloatP(v float64) *float64 { return &v }

func navOfficerFixture() ([]AgentCardView, []NavOfficer) {
	ago := func(d time.Duration) time.Time { return navNow.Add(-d) }
	list := []AgentCardView{
		{ID: 7, Name: "chief-901", DisplayName: "chief", IsChief: true, PrimaryChief: true, LastActiveAt: ago(3 * time.Hour)},
		{ID: 42, Name: "own-active", DisplayName: "own-active", LastActiveAt: ago(time.Minute)},
		{ID: 43, Name: "own-idle", DisplayName: "own-idle", Idle: true, LastActiveAt: ago(48 * time.Hour)},
		// Named like the docs scout's second instance, but NOT one: no Officer.
		{ID: 44, Name: "officer-scout-k1-2", DisplayName: "decoy", LastActiveAt: ago(5 * time.Minute)},
		// The docs scout's instance: running, and idle — never in Idle.
		{ID: 51, Name: "officer-scout-k1-1", DisplayName: "docs scout", Status: "running", Officer: navOffDocs, SessionID: 610, Idle: true, LastActiveAt: ago(40 * time.Hour)},
		// The audit desk's instance: running, waiting at a permission prompt.
		{ID: 53, Name: "officer-audit-k3-1", DisplayName: "audit desk", Status: "running", Officer: navOffAudit, SessionID: 630, AwaitingApproval: true, LastActiveAt: ago(20 * time.Hour)},
		// The web triage's instance row, stopped: the officer is asleep.
		{ID: 52, Name: "officer-triage-k2-1", DisplayName: "web triage", Status: "stopped", Officer: navOffWeb, SessionID: 620, LastActiveAt: ago(30 * time.Hour)},
	}
	// Deliberately out of the group's order.
	offs := []NavOfficer{
		{Key: navOffOps, ID: "ops:watch", Name: "Ops watch", TeamOwner: navOffTeam, Team: navOffTName, Href: "/officers/ops:watch?owner=900", Budget: 9},
		{Key: navOffWeb, ID: "triage:web", Name: "Web triage", Href: "/officers/triage:web", Queued: navIntP(5), Budget: 12, Spent: navFloatP(13.25), Held: true},
		{Key: navOffDocs, ID: "scout:docs", Name: "Docs scout", Href: "/officers/scout:docs", Queued: navIntP(3), Budget: 7.5, Spent: navFloatP(6.4)},
		{Key: navOffAudit, ID: "audit:desk", Name: "Audit desk", Href: "/officers/audit:desk", Queued: navIntP(1)},
	}
	return list, offs
}

func navOfficersRender(t *testing.T, list []AgentCardView, offs []NavOfficer, current string) (*html.Node, string) {
	t.Helper()
	var b strings.Builder
	if err := RenderNavAgentsWithOfficers(&b, list, nil, offs, NavDrawn{Tabs: []string{NavTabAgents, NavTabAsks}, Officers: true}, current, navNow); err != nil {
		t.Fatal(err)
	}
	return ccParse(t, b.String()), b.String()
}

// navInOfficersSection reports whether n is inside the section's list (the
// partial's out-of-band part for it).
func navInOfficersSection(n *html.Node) bool { return navInGroup(n, NavOfficersListID) }

// navOfficerRows is the Officers group's rows, by data-nav-officer, in order.
func navOfficerRows(root *html.Node) ([]string, map[string]*html.Node) {
	var keys []string
	by := map[string]*html.Node{}
	for _, a := range ccWithAttr(root, "data-nav-officer", "") {
		k, _ := ccAttr(a, "data-nav-officer")
		keys = append(keys, k)
		by[k] = a
	}
	return keys, by
}

// navOfficerRowOf is officer k's row, failing the test when it has none.
func navOfficerRowOf(t *testing.T, by map[string]*html.Node, k string) *html.Node {
	t.Helper()
	a := by[k]
	if a == nil {
		t.Fatalf("no Officers row for %s", k)
	}
	return a
}

// navWantWaits: the partial's Agents tab count is agents, and the Officers
// section's head says words.
func navWantWaits(t *testing.T, root *html.Node, agents, words string) {
	t.Helper()
	c := ccWithAttr(root, "data-nav-tab-count", "")
	if len(c) != 1 {
		t.Fatalf("%d tab counts in the partial, want the Agents tab's alone", len(c))
	}
	key, _ := ccAttr(c[0], "data-nav-tab-count")
	if n, _ := ccAttr(c[0], "data-count"); key != NavTabAgents || n != agents {
		t.Errorf("the %s tab counts %s, want agents %s", key, n, agents)
	}
	if need := ccWithAttr(root, "id", navOfficersNeedID); len(need) != 1 || ccText(need[0]) != words {
		t.Errorf("the Officers head does not say %q", words)
	}
}

// navInGroup reports whether n is inside the Officers group.
func navInGroup(n *html.Node, id string) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if v, _ := ccAttr(p, "id"); v == id {
			return true
		}
	}
	return false
}

// TestTheOfficersSectionHoldsOneRowPerOfficerInAStableOrder: one row per
// officer, in the section's list, the viewer's own first by name, then the team's
// — whatever order the roster arrives in — and none in the Agents tab's rows.
// (It REPLACES the test that put the group between the list and Idle: the
// officers moved to a tab of their own, nav_officers.go's header.)
func TestTheOfficersSectionHoldsOneRowPerOfficerInAStableOrder(t *testing.T) {
	list, offs := navOfficerFixture()
	root, _ := navOfficersRender(t, list, offs, "")
	keys, by := navOfficerRows(root)
	if want := []string{navOffAudit, navOffDocs, navOffWeb, navOffOps}; !slices.Equal(keys, want) {
		t.Fatalf("the officer rows are %v, want %v", keys, want)
	}
	for k, a := range by {
		if !navInOfficersSection(a) || !navInGroup(a, NavOfficersGroupID) {
			t.Errorf("officer %s's row is not in the Officers section's list", k)
		}
	}
	// Reversed input, same order.
	slices.Reverse(offs)
	root2, _ := navOfficersRender(t, list, offs, "")
	if keys2, _ := navOfficerRows(root2); !slices.Equal(keys2, keys) {
		t.Errorf("reversed roster drew %v, want %v", keys2, keys)
	}
	// The Agents tab's rows alone draw no officer row and no group.
	agents := ccParse(t, renderString(t, NavAgentsWithOfficers(list, nil, offs, "", navNow)))
	if n := len(ccWithAttr(agents, "data-nav-officer", "")) + len(ccWithAttr(agents, "data-nav-officers", "")); n != 0 {
		t.Errorf("the Agents tab's rows hold %d officer rows or groups, want none", n)
	}
	if len(ccWithAttr(root, "data-nav-officers", "")) != 1 {
		t.Errorf("want exactly one Officers list")
	}
}

// TestAnOfficersInstanceIsNeverInIdleOrTheList: the docs scout's instance is
// idle, and is drawn neither in Idle nor as a session row — its officer's row
// is it, linking to its chat; the decoy NAMED like an instance is an ordinary
// row.
func TestAnOfficersInstanceIsNeverInIdleOrTheList(t *testing.T) {
	list, offs := navOfficerFixture()
	root, _ := navOfficersRender(t, list, offs, "")
	ids := map[string]*html.Node{}
	for _, a := range ccWithAttr(root, "data-nav-agent", "") {
		id, _ := ccAttr(a, "id")
		ids[id] = a
	}
	if _, ok := ids["nav-agent-51"]; ok {
		t.Error("the docs scout's idle instance has a session row of its own")
	}
	if _, ok := ids["nav-agent-52"]; ok {
		t.Error("the web triage's stopped instance has a session row of its own")
	}
	if a, ok := ids["nav-agent-44"]; !ok || navInOfficersSection(a) || navInGroup(a, NavIdleID) {
		t.Error("the agent named like an instance is not an ordinary row of the list")
	}
	idleRows := 0
	for _, a := range ccWithAttr(root, "data-nav-agent", "") {
		if navInGroup(a, NavIdleID) {
			idleRows++
			if id, _ := ccAttr(a, "id"); id != "nav-agent-43" {
				t.Errorf("Idle holds %s", id)
			}
		}
	}
	if idleRows != 1 {
		t.Errorf("Idle holds %d rows, want the one own idle agent", idleRows)
	}
	_, by := navOfficerRows(root)
	if h, _ := ccAttr(navOfficerRowOf(t, by, navOffDocs), "href"); h != AgentListHref("officer-scout-k1-1", 610) {
		t.Errorf("the running docs scout opens %q, want its instance's chat", h)
	}
	if s, _ := ccAttr(navOfficerRowOf(t, by, navOffDocs), "data-nav-officer-state"); s != "running" {
		t.Errorf("the docs scout reads %q, want running", s)
	}
}

// TestAnAsleepOfficerOpensItsPage: no awake instance (a stopped row, or none
// at all) — the row says asleep and opens /officers/....
func TestAnAsleepOfficerOpensItsPage(t *testing.T) {
	list, offs := navOfficerFixture()
	root, _ := navOfficersRender(t, list, offs, "")
	_, by := navOfficerRows(root)
	for k, want := range map[string]string{navOffWeb: "/officers/triage:web", navOffOps: "/officers/ops:watch?owner=900"} {
		a := navOfficerRowOf(t, by, k)
		if h, _ := ccAttr(a, "href"); h != want {
			t.Errorf("%s opens %q, want %q", k, h, want)
		}
		if s, _ := ccAttr(a, "data-nav-officer-state"); s != "asleep" {
			t.Errorf("%s reads %q, want asleep", k, s)
		}
	}
}

// TestAWaitingOfficerInstanceMarksItsRowOnly: the audit desk's instance
// waits. 🔴 THIS REPLACES THE OLD PLACEMENT, where it was lifted into the
// Agents list right under the chief and its officer's row said "↑ waiting":
// with the officers in a tab of their own the instance has NO session row (the
// Agents list is the chief and then the rest by recency), and its officer's
// row is marked "waiting" — no arrow, nothing above or below to point at — and
// carries the row's waiting flag. No other officer's row is marked, and the
// two tabs' counts say one waiting officer and nothing waiting in Agents.
func TestAWaitingOfficerInstanceMarksItsRowOnly(t *testing.T) {
	list, offs := navOfficerFixture()
	root, _ := navOfficersRender(t, list, offs, "")
	var own []string
	for _, a := range ccWithAttr(root, "data-nav-agent", "") {
		if navInGroup(a, NavIdleID) {
			continue
		}
		id, _ := ccAttr(a, "id")
		own = append(own, id)
	}
	if want := []string{"nav-agent-7", "nav-agent-42", "nav-agent-44"}; !slices.Equal(own, want) {
		t.Errorf("the Agents list is %v, want %v (chief, then by recency; no officer instance)", own, want)
	}
	_, by := navOfficerRows(root)
	for k, a := range by {
		marked := len(ccWithAttr(a, "data-nav-officer-waiting", "")) == 1
		_, flagged := ccAttr(a, "data-nav-wait")
		if marked != (k == navOffAudit) || flagged != (k == navOffAudit) {
			t.Errorf("%s waiting mark = %v, flag = %v", k, marked, flagged)
		}
	}
	if w := ccWithAttr(navOfficerRowOf(t, by, navOffAudit), "data-nav-officer-waiting", ""); len(w) != 1 || ccText(w[0]) != "needs you" {
		t.Errorf("the audit desk's row is not marked \"waiting\"")
	}
	navWantWaits(t, root, "1", "1 needs you")
}

// TestAnOfficerRowShowsItsTeamQueueSpendAndHold: the team's officer carries
// its team's name; each figure is the roster's own; the held mark only on the
// officer over its budget; nothing about spend with no budget or an
// unreadable spend.
func TestAnOfficerRowShowsItsTeamQueueSpendAndHold(t *testing.T) {
	list, offs := navOfficerFixture()
	root, _ := navOfficersRender(t, list, offs, "")
	_, by := navOfficerRows(root)
	facts := func(k string) string {
		f := ccWithAttr(navOfficerRowOf(t, by, k), "data-nav-officer-facts", "")
		if len(f) != 1 {
			return ""
		}
		return ccText(f[0])
	}
	spend := func(k string) (string, bool) {
		s := ccWithAttr(navOfficerRowOf(t, by, k), "data-nav-officer-spend", "")
		if len(s) != 1 {
			return "", false
		}
		return ccText(s[0]), true
	}
	held := func(k string) bool {
		return len(ccWithAttr(navOfficerRowOf(t, by, k), "data-nav-officer-held", "")) == 1
	}

	cases := []struct {
		key, facts, spend string
		held              bool
	}{
		{navOffDocs, "running · 3 queued", "$6.40 / $7.50", false},
		{navOffWeb, "asleep · 5 queued", "$13.25 / $12", true},
		{navOffAudit, "running · 1 queued", "", false},
		{navOffOps, navOffTName + " · Idle", "", false},
	}
	for _, c := range cases {
		if got := facts(c.key); got != c.facts {
			t.Errorf("%s facts %q, want %q", c.key, got, c.facts)
		}
		got, ok := spend(c.key)
		if (c.spend != "") != ok || got != c.spend {
			t.Errorf("%s spend %q (drawn %v), want %q", c.key, got, ok, c.spend)
		}
		if held(c.key) != c.held {
			t.Errorf("%s held = %v, want %v", c.key, held(c.key), c.held)
		}
	}
	if v, _ := ccAttr(navOfficerRowOf(t, by, navOffOps), "data-nav-officer-team"); v != "900" {
		t.Errorf("the team's officer names team %q", v)
	}
	if _, ok := ccAttr(navOfficerRowOf(t, by, navOffDocs), "data-nav-officer-team"); ok {
		t.Error("an own officer names a team")
	}
}

// TestHeldNeedsAKnownSpend: a roster that says Held with no spend read (a
// composer bug) draws no hold — the mark is never drawn without its figure.
func TestHeldNeedsAKnownSpend(t *testing.T) {
	list, _ := navOfficerFixture()
	root, _ := navOfficersRender(t, list, []NavOfficer{{Key: "k", ID: "a:b", Href: "/officers/a:b", Budget: 4, Held: true}}, "")
	if len(ccWithAttr(root, "data-nav-officer-held", "")) != 0 || len(ccWithAttr(root, "data-nav-officer-spend", "")) != 0 {
		t.Error("a hold or a figure is drawn with the spend unknown")
	}
}

// TestNoOfficersNoGroup: no roster (no officers, or the server keeps none) —
// no group, and an instance is drawn as any agent is (here: idle, so in Idle).
func TestNoOfficersNoGroup(t *testing.T) {
	list, _ := navOfficerFixture()
	root, _ := navOfficersRender(t, list, nil, "")
	if len(ccWithAttr(root, "id", NavOfficersGroupID)) != 0 || len(ccWithAttr(root, "data-nav-officer", "")) != 0 {
		t.Fatal("an Officers group is drawn with no officers")
	}
	found := false
	for _, a := range ccWithAttr(root, "id", "nav-agent-51") {
		found = navInGroup(a, NavIdleID)
	}
	if !found {
		t.Error("with no group the idle instance is not an ordinary Idle row")
	}
}

// TestTheChiefIsNeverAnOfficerRow: even carrying an Officer, the chief stays
// pinned first in the list and is not taken into the group.
func TestTheChiefIsNeverAnOfficerRow(t *testing.T) {
	list, offs := navOfficerFixture()
	list[0].Officer = navOffDocs
	root, _ := navOfficersRender(t, list, offs, "")
	rows := ccWithAttr(root, "data-nav-agent", "")
	if len(rows) == 0 {
		t.Fatal("no rows")
	}
	if id, _ := ccAttr(rows[0], "id"); id != "nav-agent-7" {
		t.Errorf("the first row is %s, want the chief", id)
	}
}

// TestTheOfficersRowIsCurrentOnItsInstancesPage: on the docs scout's
// instance's page the officer's row is the current one.
func TestTheOfficersRowIsCurrentOnItsInstancesPage(t *testing.T) {
	list, offs := navOfficerFixture()
	root, _ := navOfficersRender(t, list, offs, "http://x/agents/officer-scout-k1-1?session=610")
	_, by := navOfficerRows(root)
	if v, _ := ccAttr(navOfficerRowOf(t, by, navOffDocs), "aria-current"); v != "true" {
		t.Errorf("the docs scout's row aria-current = %q, want true", v)
	}
	if v, ok := ccAttr(navOfficerRowOf(t, by, navOffWeb), "aria-current"); ok {
		t.Errorf("the web triage's row aria-current = %q", v)
	}
}

// TestOfficersWithNoAgentsStillDrawTheGroup: officers but no session yet.
func TestOfficersWithNoAgentsStillDrawTheGroup(t *testing.T) {
	_, offs := navOfficerFixture()
	root, _ := navOfficersRender(t, nil, offs, "")
	if keys, _ := navOfficerRows(root); len(keys) != len(offs) {
		t.Errorf("%d officer rows with no agents, want %d", len(keys), len(offs))
	}
}

// TestATeamOfficersWaitingInstanceIsMarkedInOfficers: a team officer's
// instance that waits. 🔴 THIS REPLACES THE OLD PLACEMENT (drawn in its
// team's group, its officer's row marked "↓ waiting"): a team's officer
// follows the own officers' rule (nav_officers.go's header) — the instance
// has no row in its team's group or anywhere in the Agents tab, its officer's
// row in the Officers section is marked "needs you", and it counts once: in
// the section's head and so in the Agents tab's count.
func TestATeamOfficersWaitingInstanceIsMarkedInOfficers(t *testing.T) {
	list, offs := navOfficerFixture()
	ago := func(d time.Duration) time.Time { return navNow.Add(-d) }
	list = append(list,
		AgentCardView{ID: 61, Name: "chief-900", DisplayName: "chief", IsChief: true, TeamOwner: navOffTeam, Team: navOffTName, LastActiveAt: ago(time.Hour)},
		AgentCardView{ID: 62, Name: "team-helper", DisplayName: "team-helper", TeamOwner: navOffTeam, Team: navOffTName, LastActiveAt: ago(2 * time.Minute)},
		AgentCardView{ID: 63, Name: "officer-ops-watch-1", DisplayName: "ops watch", Status: "running", Officer: navOffOps, SessionID: 640,
			AwaitingApproval: true, TeamOwner: navOffTeam, Team: navOffTName, LastActiveAt: ago(9 * time.Hour)},
	)
	root, _ := navOfficersRender(t, list, offs, "")
	var team []string
	for _, a := range ccWithAttr(root, "data-nav-agent", "") {
		id, _ := ccAttr(a, "id")
		inTeam := false
		for p := a.Parent; p != nil; p = p.Parent {
			if v, ok := ccAttr(p, "data-nav-team"); ok && v == "900" {
				inTeam = true
			}
		}
		if id == "nav-agent-63" {
			t.Errorf("the team officer's waiting instance has a session row (in its team's group: %v)", inTeam)
		}
		if inTeam {
			team = append(team, id)
		}
	}
	if want := []string{"nav-agent-61", "nav-agent-62"}; !slices.Equal(team, want) {
		t.Errorf("the team's rows are %v, want %v (its chief, the rest; no officer instance)", team, want)
	}
	_, by := navOfficerRows(root)
	ops := navOfficerRowOf(t, by, navOffOps)
	if w := ccWithAttr(ops, "data-nav-officer-waiting", ""); len(w) != 1 || ccText(w[0]) != "needs you" {
		t.Errorf("the team officer's row is not marked \"waiting\"")
	}
	// Two officers wait now (the own audit desk and the team's ops watch);
	// nothing in the agent list does. The Agents tab counts both.
	navWantWaits(t, root, "2", "2 need you")
	if s, _ := ccAttr(ops, "data-nav-officer-state"); s != "running" {
		t.Errorf("the team officer reads %q, want running", s)
	}
}

// TestTheLiveInstanceIsTheMostRecentlyActive: of two running instances the
// row opens the one active last — not the lexically first name (-10 < -2).
func TestTheLiveInstanceIsTheMostRecentlyActive(t *testing.T) {
	ago := func(d time.Duration) time.Time { return navNow.Add(-d) }
	list := []AgentCardView{
		{ID: 71, Name: "officer-scout-k1-10", Status: "running", Officer: navOffDocs, SessionID: 710, LastActiveAt: ago(3 * time.Hour)},
		{ID: 72, Name: "officer-scout-k1-2", Status: "running", Officer: navOffDocs, SessionID: 720, LastActiveAt: ago(4 * time.Minute)},
	}
	offs := []NavOfficer{{Key: navOffDocs, ID: "scout:docs", Name: "Docs scout", Href: "/officers/scout:docs"}}
	root, _ := navOfficersRender(t, list, offs, "")
	_, by := navOfficerRows(root)
	if h, _ := ccAttr(navOfficerRowOf(t, by, navOffDocs), "href"); h != AgentListHref("officer-scout-k1-2", 720) {
		t.Errorf("the row opens %q, want the instance active last", h)
	}
}

// TestAnOfficerRowIsFoundByThePalette: the row carries what the palette's
// sidebar fallback reads (its name, its id as a word), and that fallback
// collects Officers rows.
func TestAnOfficerRowIsFoundByThePalette(t *testing.T) {
	list, offs := navOfficerFixture()
	root, _ := navOfficersRender(t, list, offs, "")
	_, by := navOfficerRows(root)
	a := navOfficerRowOf(t, by, navOffWeb)
	if v, _ := ccAttr(a, "data-switcher-name"); v != "Web triage" {
		t.Errorf("data-switcher-name %q", v)
	}
	if v, _ := ccAttr(a, "data-switcher-words"); v != "triage:web" {
		t.Errorf("data-switcher-words %q", v)
	}
	// After the agents' rows, though the section is above them in the page.
	if !strings.Contains(paletteJS, `['#`+NavAgentsListID+` a[data-nav-agent]:not([data-nav-current])', '#`+NavOfficersListID+` a[data-nav-officer]:not([data-nav-current])']`) {
		t.Error("the palette's sidebar fallback does not collect the Officers section's rows")
	}
}

// TestHomePassesOverAnInstanceItsOfficersRowStandsFor: with no chief and no
// recent session, home opens the sidebar's first SESSION row — not an officer
// instance (drawn only through its officer's row) that is the most recently
// active entry. 🔴 A WAITING INSTANCE NOW TOO: it used to be lifted into the
// Agents list's waiting rows, and so was opened; with the tabs it is drawn
// only through its officer's row (nav_officers.go's header), so home passes
// over it like any other instance.
func TestHomePassesOverAnInstanceItsOfficersRowStandsFor(t *testing.T) {
	ago := func(d time.Duration) time.Time { return navNow.Add(-d) }
	inst := AgentCardView{ID: 81, Name: "officer-scout-k1-1", Status: "running", Officer: navOffDocs, SessionID: 810, LastActiveAt: ago(time.Minute)}
	plain := AgentCardView{ID: 82, Name: "plain-worker", SessionID: 820, LastActiveAt: ago(time.Hour)}
	if got, want := HomeHref([]AgentCardView{inst, plain}, nil, nil), plain.PageHref(); got != want {
		t.Errorf("home = %q, want the first session row %q", got, want)
	}
	inst.AwaitingApproval = true
	if got, want := HomeHref([]AgentCardView{inst, plain}, nil, nil), plain.PageHref(); got != want {
		t.Errorf("home = %q, want the first session row %q over the waiting instance", got, want)
	}
	// CONTROL: the same instance with no Officer (the group off) is a row.
	inst.AwaitingApproval, inst.Officer = false, ""
	if got, want := HomeHref([]AgentCardView{inst, plain}, nil, nil), inst.PageHref(); got != want {
		t.Errorf("home = %q, want %q with no officer group", got, want)
	}
}
