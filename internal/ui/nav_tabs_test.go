package ui

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// THE SIDEBAR'S TABS (nav_tabs.go).

// navTabIDs is the sidebar's tabs, in order, as drawn in src's sidebar — nil
// when it draws no tablist.
func navTabIDs(t *testing.T, src string) []string {
	t.Helper()
	panel := sidebarPanel(t, src)
	if !strings.Contains(panel, `role="tablist"`) {
		return nil
	}
	var out []string
	for _, m := range regexp.MustCompile(`<button[^>]* id="`+NavTabsID+`-tab-([a-z]+)"[^>]*role="tab"`).FindAllStringSubmatch(panel, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestTheSidebarsTabsAreTheFeaturesInUse: the tab set and its order for each
// combination of the attention queue, the officers feature and whether the
// viewer can see an officer — and with one tab left, NO tab bar: no tablist,
// no swipe area, no tab script, the Agents list drawn with its visible head as
// it was before the tabs.
func TestTheSidebarsTabsAreTheFeaturesInUse(t *testing.T) {
	cases := []struct {
		name string
		feat Features
		want []string
	}{
		{"nothing", Features{}, nil},
		{"asks only", Features{Attention: true}, []string{"agents", "asks"}},
		{"officers only", Features{Officers: true, OfficerRows: true}, []string{"agents", "officers"}},
		{"officers on, none visible", Features{Officers: true}, nil},
		{"rows without the feature", Features{OfficerRows: true}, nil},
		{"all", Features{Attention: true, Officers: true, OfficerRows: true}, []string{"agents", "officers", "asks"}},
		{"asks, officers on but none visible", Features{Attention: true, Officers: true}, []string{"agents", "asks"}},
	}
	for _, c := range cases {
		src := documentSource(t, Page("tasks", c.feat))
		got := navTabIDs(t, src)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: the tabs are %v, want %v", c.name, got, c.want)
		}
		panel := sidebarPanel(t, src)
		if c.want == nil {
			for _, gone := range []string{`role="tablist"`, TabSwipeAttr, `id="` + NavTabsAreaID + `"`, "window.muTabs"} {
				if strings.Contains(panel, gone) {
					t.Errorf("%s: one tab, yet the sidebar draws %s", c.name, gone)
				}
			}
			head := elementByID(t, panel, navAgentsLabelID)
			if strings.Contains(head[:strings.Index(head, ">")], "sr-only") {
				t.Errorf("%s: with no tab bar the Agents head is hidden", c.name)
			}
			continue
		}
		// The app's tabs component, its choice stored under the sidebar's key,
		// its panels the swipe area of that tablist.
		list := openTagByID(t, panel, NavTabsID)
		if !strings.Contains(list, `role="tablist"`) || !strings.Contains(list, `data-tabs-key="`+navTabsKey+`"`) {
			t.Errorf("%s: the tablist is not the tabs component's, stored under %q: %s", c.name, navTabsKey, list)
		}
		if area := openTagByID(t, panel, NavTabsAreaID); !strings.Contains(area, TabSwipeAttr+`="`+NavTabsID+`"`) {
			t.Errorf("%s: the panels are not the tablist's swipe area: %s", c.name, area)
		}
		// Agents is drawn selected; every other panel hidden.
		for i, k := range c.want {
			tab := openTagByID(t, panel, NavTabsID+"-tab-"+k)
			if sel := strings.Contains(tab, `aria-selected="true"`); sel != (i == 0) {
				t.Errorf("%s: tab %s selected = %v", c.name, k, sel)
			}
		}
	}
}

// TestTheTabCountsHideAtZero: the Agents and Officers counts are hidden at
// zero and say their number otherwise (99+ past 99); the Asks tab's is the one
// open count's slot, whose fragment is hidden at zero too.
func TestTheTabCountsHideAtZero(t *testing.T) {
	for _, c := range []struct {
		n            int
		shown        string
		hidden, word bool
	}{{0, "0", true, false}, {3, "3", false, true}, {120, "99+", false, true}} {
		html := renderString(t, navTabCount(NavTabOfficers, c.n, false))
		if got := strings.Contains(html, " hidden"); got != c.hidden {
			t.Errorf("count %d: hidden = %v, want %v: %s", c.n, got, c.hidden, html)
		}
		if !strings.Contains(html, `<span aria-hidden="true">`+c.shown+`</span>`) {
			t.Errorf("count %d: does not show %q: %s", c.n, c.shown, html)
		}
		if got := strings.Contains(html, "waiting on you"); got != c.word {
			t.Errorf("count %d: words drawn = %v, want %v", c.n, got, c.word)
		}
		if strings.Contains(html, "hx-swap-oob") {
			t.Errorf("count %d: the page's count is marked out of band", c.n)
		}
	}
	if oob := renderString(t, navTabCount(NavTabAgents, 2, true)); !strings.Contains(oob, `hx-swap-oob="outerHTML"`) || !strings.Contains(oob, `id="`+navTabCountID(NavTabAgents)+`"`) {
		t.Errorf("the partial's count is not an out-of-band swap of the tab's count: %s", oob)
	}
	if !strings.Contains(AttentionBadgeHTML(0), " hidden") || strings.Contains(AttentionBadgeHTML(4), " hidden") {
		t.Error("the Asks tab's count is not hidden exactly at zero")
	}
}

// TestTheFirstPaintCountsTheBuild: a page that draws the lists from its own
// build (Features.NavFirst) draws the Agents and Officers counts from it —
// one own agent waiting, one officer whose instance waits — and the Officers
// tab's rows, with no load of their own.
func TestTheFirstPaintCountsTheBuild(t *testing.T) {
	list, offs := navOfficerFixture()
	feat := Features{Attention: true, Officers: true, OfficerRows: true,
		NavFirst: &NavFirstPaint{List: list, Officers: offs, Now: navNow, CurrentURL: "/tasks", Complete: true}}
	feat.NavFirst.List = append(feat.NavFirst.List, AgentCardView{ID: 46, Name: "own-blocked", AwaitingApproval: true, LastActiveAt: navNow.Add(-time.Hour)})
	panel := sidebarPanel(t, documentSource(t, Page("tasks", feat)))
	for key, want := range map[string]string{NavTabAgents: "1", NavTabOfficers: "1"} {
		c := openTagByID(t, panel, navTabCountID(key))
		if !strings.Contains(c, `data-count="`+want+`"`) || strings.Contains(c, " hidden") {
			t.Errorf("the %s tab's first count: %s; want %s, shown", key, c, want)
		}
	}
	if !strings.Contains(elementByID(t, panel, NavOfficersListID), `data-nav-officer="`+navOffAudit+`"`) {
		t.Error("the Officers tab's rows are not drawn with the page")
	}
}

// navPartial renders the Agents list's partial for a sidebar that drew tabs
// drawn, over the officer fixture's entries and offs.
func navPartial(t *testing.T, offs []NavOfficer, drawn []string) string {
	t.Helper()
	list, _ := navOfficerFixture()
	var b strings.Builder
	if err := RenderNavAgentsWithOfficers(&b, list, nil, offs, drawn, "", navNow); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// navOOBIDs is the ids of the out-of-band parts in a partial, in order.
func navOOBIDs(src string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<[a-z]+ id="([^"]+)"[^>]*hx-swap-oob=`).FindAllStringSubmatch(src, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestThePartialFillsTheOtherTabsOnlyWhereTheyAre: the Agents list's partial
// carries the Officers rows and both counts out of band to a sidebar that
// drew those tabs — and nothing out of band to one with no tab bar (an
// out-of-band part with nowhere to land is an htmx error).
func TestThePartialFillsTheOtherTabsOnlyWhereTheyAre(t *testing.T) {
	_, offs := navOfficerFixture()
	for _, c := range []struct {
		name  string
		drawn []string
		want  []string
	}{
		{"no tabs", []string{NavTabAgents}, nil},
		{"asks only", []string{NavTabAgents, NavTabAsks}, []string{navTabCountID(NavTabAgents)}},
		{"officers only", []string{NavTabAgents, NavTabOfficers}, []string{navTabCountID(NavTabAgents), NavOfficersListID, navTabCountID(NavTabOfficers)}},
		{"all", []string{NavTabAgents, NavTabOfficers, NavTabAsks}, []string{navTabCountID(NavTabAgents), NavOfficersListID, navTabCountID(NavTabOfficers)}},
	} {
		if got := navOOBIDs(navPartial(t, offs, c.drawn)); !slices.Equal(got, c.want) {
			t.Errorf("%s: out of band %v, want %v", c.name, got, c.want)
		}
	}
}

// TestThePartialBuildsForTheTabsTheSidebarDrew: the roster changed after the
// page was drawn, in each direction, and the partial follows the DRAWN tabs:
//
//   - officers appeared, but the sidebar drew no Officers tab: no Officers part
//     is sent, and the officers' instances (the fixture's 51, 52 and 53) are
//     ordinary Agents rows — not taken out of the list into a tab the page
//     does not have, where they would be on screen nowhere;
//   - the officers went, but the sidebar drew an Officers tab: its list is
//     sent saying "No officers" and its count 0, never left holding rows of
//     officers that are gone.
func TestThePartialBuildsForTheTabsTheSidebarDrew(t *testing.T) {
	_, offs := navOfficerFixture()
	agentRows := func(src string) []string {
		var out []string
		agents := src
		if i := strings.Index(src, `id="`+NavOfficersListID+`"`); i >= 0 {
			agents = src[:i]
		}
		for _, m := range regexp.MustCompile(`<a id="(nav-agent-\d+)"`).FindAllStringSubmatch(agents, -1) {
			out = append(out, m[1])
		}
		return out
	}
	// Officers appeared; none drawn.
	src := navPartial(t, offs, []string{NavTabAgents, NavTabAsks})
	if got := navOOBIDs(src); !slices.Equal(got, []string{navTabCountID(NavTabAgents)}) {
		t.Errorf("no Officers tab drawn: out of band %v, want the Agents count only", got)
	}
	rows := agentRows(src)
	for _, id := range []string{"nav-agent-51", "nav-agent-52", "nav-agent-53"} {
		if !slices.Contains(rows, id) {
			t.Errorf("no Officers tab drawn: instance %s is not an Agents row (rows %v)", id, rows)
		}
	}
	if strings.Contains(src, "data-nav-officer=") {
		t.Error("no Officers tab drawn, yet officer rows are sent")
	}
	// CONTROL: with the Officers tab drawn the same roster takes them.
	if rows := agentRows(navPartial(t, offs, []string{NavTabAgents, NavTabOfficers, NavTabAsks})); slices.Contains(rows, "nav-agent-53") {
		t.Errorf("CONTROL: with an Officers tab drawn the waiting instance is still an Agents row: %v", rows)
	}
	// The officers went; the tab was drawn.
	src = navPartial(t, nil, []string{NavTabAgents, NavTabOfficers, NavTabAsks})
	if got := navOOBIDs(src); !slices.Equal(got, []string{navTabCountID(NavTabAgents), NavOfficersListID, navTabCountID(NavTabOfficers)}) {
		t.Errorf("Officers tab drawn, roster empty: out of band %v", got)
	}
	part := elementByID(t, src, NavOfficersListID)
	part = part[:strings.Index(part, "</div>")]
	if !strings.Contains(part, "data-nav-officers-empty") || !strings.Contains(part, "No officers") || strings.Contains(part, "data-nav-officer=") {
		t.Errorf("Officers tab drawn, roster empty: the list sent is %s", part)
	}
	if c := openTagByID(t, src, navTabCountID(NavTabOfficers)); !strings.Contains(c, `data-count="0"`) || !strings.Contains(c, " hidden") {
		t.Errorf("Officers tab drawn, roster empty: its count %s", c)
	}
}

// TestTheListNamesTheTabsItsSidebarDrew: the Agents list's request carries the
// sidebar's drawn tabs (hx-vals), and NavDrawnTabs reads them back — known
// keys only, Agents always, in the sidebar's order; absent is "not said".
func TestTheListNamesTheTabsItsSidebarDrew(t *testing.T) {
	for _, c := range []struct {
		feat Features
		want string
	}{
		{Features{}, "agents"},
		{Features{Attention: true}, "agents,asks"},
		{Features{Attention: true, Officers: true, OfficerRows: true}, "agents,officers,asks"},
	} {
		list := openTagByID(t, renderString(t, navMiddle(false, c.feat, "", "")), NavAgentsListID)
		if want := `hx-vals="{&#34;` + NavTabsParam + `&#34;:&#34;` + c.want + `&#34;}"`; !strings.Contains(list, want) {
			t.Errorf("%+v: the list's request does not name %q: %s", c.feat, c.want, list)
		}
	}
	for _, c := range []struct {
		in   string
		want []string
		ok   bool
	}{
		{"", nil, false},
		{"agents,officers,asks", []string{"agents", "officers", "asks"}, true},
		{"asks, officers", []string{"agents", "officers", "asks"}, true},
		{"asks,nope", []string{"agents", "asks"}, true},
		{"agents", []string{"agents"}, true},
	} {
		got, ok := NavDrawnTabs(c.in)
		if ok != c.ok || !slices.Equal(got, c.want) {
			t.Errorf("NavDrawnTabs(%q) = %v, %v; want %v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestTheAsksListLoadsOnlyWhenShown: the Asks list's every trigger is filtered
// on its panel being shown (no [hidden] ancestor) — so a sidebar whose Asks
// tab is never opened never asks for it — and it listens for its panel being
// shown (TabShownEvent, which the tabs' script dispatches on a panel it
// shows). An overlay page's list follows no live event, as its Agents list.
func TestTheAsksListLoadsOnlyWhenShown(t *testing.T) {
	for _, overlay := range []bool{false, true} {
		trig := navAsksTrigger(overlay)
		parts := strings.Split(trig, ", ")
		if len(parts) < 3 {
			t.Fatalf("overlay=%v: CONTROL: %d triggers in %q", overlay, len(parts), trig)
		}
		for _, p := range parts {
			if !strings.Contains(p, "!this.closest('[hidden]')") {
				t.Errorf("overlay=%v: trigger %q fires with the Asks panel hidden", overlay, p)
			}
		}
		if !strings.Contains(trig, TabShownEvent+"[") || !strings.Contains(trig, "from:#"+navTabPanelID(NavTabAsks)) {
			t.Errorf("overlay=%v: the list does not load on its panel being shown: %q", overlay, trig)
		}
		if live := strings.Contains(trig, "sse:attention_queue.changed"); live == overlay {
			t.Errorf("overlay=%v: follows the queue's live event = %v", overlay, live)
		}
	}
	// The dispatch WITH its condition — a panel that was hidden and is now
	// the shown one — pinned whole: the event's name alone survived a mutant
	// that never dispatched it (if (false)). Structural, not behavioural: the
	// list loading on a tap of its tab is sidebar-tabs.spec.ts's.
	if !strings.Contains(tabsJS, "if (on && was) { try { p.dispatchEvent(new CustomEvent('"+TabShownEvent+"')); } catch (e) {} }") {
		t.Error("the tabs' script does not say a panel it showed was shown")
	}
}

// TestTheAsksTabsRows: one row per ask with who asks, the question cut to ONE
// line, its age and its link; the empty list says so; the "All asks" link at
// the foot goes to the Asks page.
func TestTheAsksTabsRows(t *testing.T) {
	since := navNow.Add(-90 * time.Minute)
	rows := ccParse(t, renderString(t, NavAsksList([]NavAsk{
		{Key: "ask-31", Who: "Release desk", Text: "\n  Which   branch\nshould the rebase target?", Href: "/attention/asks/31", Since: since, Age: "1h ago"},
		{Key: "episode-7", Who: "fern", Text: "Needs you", Href: "/attention/open/episode-7"},
	}, false)))
	as := ccWithAttr(rows, "data-nav-ask", "")
	if len(as) != 2 {
		t.Fatalf("%d rows, want 2", len(as))
	}
	field := func(i int, attr string) string {
		f := ccWithAttr(as[i], attr, "")
		if len(f) != 1 {
			return "<none>"
		}
		return ccText(f[0])
	}
	for _, c := range []struct {
		i                    int
		key, href, who, text string
		age                  string
	}{
		{0, "ask-31", "/attention/asks/31", "Release desk", "Which branch", "1h ago"},
		{1, "episode-7", "/attention/open/episode-7", "fern", "Needs you", "<none>"},
	} {
		a := as[c.i]
		if k, _ := ccAttr(a, "data-nav-ask"); k != c.key {
			t.Errorf("row %d key %q, want %q", c.i, k, c.key)
		}
		if h, _ := ccAttr(a, "href"); h != c.href {
			t.Errorf("row %d opens %q, want %q", c.i, h, c.href)
		}
		if id, _ := ccAttr(a, "id"); id != "nav-ask-"+c.key {
			t.Errorf("row %d id %q", c.i, id)
		}
		if got := field(c.i, "data-nav-ask-who"); got != c.who {
			t.Errorf("row %d who %q, want %q", c.i, got, c.who)
		}
		if got := field(c.i, "data-nav-ask-text"); got != c.text {
			t.Errorf("row %d text %q, want %q", c.i, got, c.text)
		}
		if got := field(c.i, "data-nav-ask-age"); got != c.age {
			t.Errorf("row %d age %q, want %q", c.i, got, c.age)
		}
	}
	if dt, _ := ccAttr(ccWithAttr(as[0], "data-nav-ask-age", "")[0], "datetime"); dt != since.UTC().Format(time.RFC3339) {
		t.Errorf("the age's datetime %q", dt)
	}
	// A long one-line question is cut, with an ellipsis; a blank one is no line.
	long := strings.Repeat("é", 2*navAskLineMax)
	if got := navAskLine(long); got != strings.Repeat("é", navAskLineMax)+"…" {
		t.Errorf("a long question is drawn %d runes: %q", len([]rune(got)), got)
	}
	if got := navAskLine(" \n\t\n"); got != "" {
		t.Errorf("a blank question is drawn %q", got)
	}
	empty := renderString(t, NavAsksList(nil, false))
	if !strings.Contains(empty, "data-nav-asks-empty") || strings.Contains(empty, "data-nav-ask=") {
		t.Errorf("the empty list: %s", empty)
	}
	// "All asks", at the foot of the Asks panel, is the Asks page.
	panel := renderString(t, navAsksSlot(false, Features{Attention: true}, NavAttention, NavAttention))
	all := openTagByID(t, panel, "sidebar-attention")
	if !strings.Contains(all, `href="/attention"`) || !strings.Contains(all, `aria-current="page"`) {
		t.Errorf("the All asks link: %s", all)
	}
	if strings.Index(panel, `id="sidebar-attention"`) < strings.Index(panel, `id="`+NavAsksListID+`"`) {
		t.Error("All asks is not below the list")
	}
}

// TestTheSidebarCloseSwipeYieldsToTheTabSwipe: the sidebar's close swipe
// arms on a touch in the open sidebar EXCEPT where the tab swipe takes it — on
// the tab panels' swipe area, outside the edge, with the shown tab not the
// last (components.go's precedence). Asserted on the touchstart body and the
// predicate it calls, so a close that arms everywhere again (the two would
// both act on one left swipe) is red.
func TestTheSidebarCloseSwipeYieldsToTheTabSwipe(t *testing.T) {
	js := mustStripJSComments(t, jsSource(t, appScript(Features{Attention: true})))
	bodies := touchListenerBodies(t, js)
	if !strings.Contains(bodies["touchstart"], "t.closest('#sidebar') && !sbTabSwipe(t, x)") {
		t.Errorf("the close swipe does not yield to the tab swipe on the panels:\n%s", bodies["touchstart"])
	}
	i := strings.Index(js, "function sbTabSwipe(")
	if i < 0 {
		t.Fatal("no sbTabSwipe")
	}
	fn := js[i : i+strings.Index(js[i:], "\n  }")]
	for _, want := range []string{"window." + TabSwipeTakesJS, "takes(t, x)", "area.closest('#sidebar')", "ts[ts.length - 1].getAttribute('aria-selected') !== 'true'"} {
		if !strings.Contains(fn, want) {
			t.Errorf("sbTabSwipe lacks %q:\n%s", want, fn)
		}
	}
	// 🔴 ONE RULE: the close swipe asks the tab swipe's own predicate and
	// restates none of its stand-down conditions — a copy would drift, and a
	// condition the copy lacked kept the drawer from closing on a touch the
	// tab swipe then ignored (the swipe did nothing at all).
	for _, own := range []string{"getSelection", "ownsSideways", "data-own-swipe", "zoomed", "visualViewport", "SB_EDGE"} {
		if strings.Contains(fn, own) {
			t.Errorf("sbTabSwipe restates the tab swipe's condition %q:\n%s", own, fn)
		}
	}
}

// TestTheTabSwipePublishesTheOneRuleItUses: the tab swipe's touchstart arms
// on exactly the predicate it publishes for the close swipe (takes), and that
// predicate holds every stand-down condition — the edge, a field or media,
// data-own-swipe, a sideways scroller, selected text, a pinch zoom — each
// returning null.
func TestTheTabSwipePublishesTheOneRuleItUses(t *testing.T) {
	js := mustStripJSComments(t, jsSource(t, tabSwipeScript()))
	if !strings.Contains(js, "window."+TabSwipeTakesJS+" = takes;") {
		t.Fatalf("the tab swipe does not publish its rule as window.%s", TabSwipeTakesJS)
	}
	i := strings.Index(js, "function takes(t, x) {")
	if i < 0 {
		t.Fatal("no takes")
	}
	fn := js[i : i+strings.Index(js[i:], "\n  }")]
	for _, want := range []string{"x <= " + strconv.Itoa(TabSwipeEdgePx) + ") return null", "if (zoomed()) return null",
		"[data-own-swipe]')) return null", "if (ownsSideways(t)) return null", "if (s) return null", "return area;"} {
		if !strings.Contains(fn, want) {
			t.Errorf("takes lacks %q:\n%s", want, fn)
		}
	}
	j := strings.Index(js, "document.addEventListener('touchstart'")
	start := js[j : j+strings.Index(js[j:], "}, { passive: true });")]
	if !strings.Contains(start, "var area = takes(t, x);") || !strings.Contains(start, "if (!area) return;") {
		t.Errorf("the touchstart does not arm on takes:\n%s", start)
	}
}

// TestAFailedAsksReadSaysSo: a read that failed is never drawn as an empty
// queue. With nothing read the tab says the Asks page's "could not be read"
// line and NOT "Nothing is waiting on you"; with part read it draws those
// rows under that line. CONTROL: the same empty list read whole says nothing
// waits.
func TestAFailedAsksReadSaysSo(t *testing.T) {
	none := renderString(t, NavAsksList(nil, true))
	if !strings.Contains(none, "data-nav-asks-error") || !strings.Contains(none, NavAsksUnreadText) || strings.Contains(none, "data-nav-asks-empty") || strings.Contains(none, "Nothing is waiting") {
		t.Errorf("a failed read with nothing read: %s", none)
	}
	some := renderString(t, NavAsksList([]NavAsk{{Key: "ask-5", Who: "Desk", Text: "Go?", Href: "/attention/asks/5"}}, true))
	if !strings.Contains(some, NavAsksUnreadText) || !strings.Contains(some, `data-nav-ask="ask-5"`) || strings.Index(some, NavAsksUnreadText) > strings.Index(some, `data-nav-ask="ask-5"`) {
		t.Errorf("a part read: %s", some)
	}
	if ok := renderString(t, NavAsksList(nil, false)); !strings.Contains(ok, "Nothing is waiting on you") || strings.Contains(ok, NavAsksUnreadText) {
		t.Errorf("CONTROL: a whole read of nothing: %s", ok)
	}
}

// TestEveryIDOnAPageWithTheSidebarTabsIsUnique: for each set of sidebar tabs,
// no id is drawn twice on the page (a second one makes #id match two elements:
// the Officers tab's box once shared the Officers link's id).
func TestEveryIDOnAPageWithTheSidebarTabsIsUnique(t *testing.T) {
	ids := regexp.MustCompile(`\sid="([^"]+)"`)
	for _, feat := range []Features{
		{Attention: true},
		{Officers: true, OfficerRows: true},
		{Attention: true, Officers: true, OfficerRows: true},
	} {
		src := documentSource(t, Page("tasks", feat))
		seen := map[string]int{}
		for _, m := range ids.FindAllStringSubmatch(src, -1) {
			seen[m[1]]++
		}
		if seen[NavOfficersListID] == 0 && feat.OfficerRows {
			t.Fatalf("%+v: no %q drawn; the page is not the one this test means", feat, NavOfficersListID)
		}
		for id, n := range seen {
			if n > 1 {
				t.Errorf("%+v: id %q is drawn %d times", feat, id, n)
			}
		}
	}
}
