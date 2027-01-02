package ui

import (
	"html"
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
// combination of the attention queue, shareable pages, and officers the viewer
// can see — which are a section of the Agents tab, never a tab — and with one
// tab left, NO tab bar: no tablist, no swipe area, no tab script, the Agents
// list drawn with its visible head as it was before the tabs.
func TestTheSidebarsTabsAreTheFeaturesInUse(t *testing.T) {
	cases := []struct {
		name string
		feat Features
		want []string
	}{
		{"nothing", Features{}, nil},
		{"asks only", Features{Attention: true}, []string{"agents", "asks"}},
		{"pages only", Features{Pages: true}, []string{"agents", "pages"}},
		{"officers only", Features{Officers: true, OfficerRows: true}, nil},
		{"asks and officers", Features{Attention: true, Officers: true, OfficerRows: true}, []string{"agents", "asks"}},
		{"all", Features{Attention: true, Pages: true, Officers: true, OfficerRows: true}, []string{"agents", "asks", "pages"}},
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

// TestTheTabCountsHideAtZero: the Agents count (an old document's Officers
// count too) is hidden at zero and says its number otherwise (99+ past 99); the Asks tab's is the one
// open count's slot, whose fragment is hidden at zero too.
func TestTheTabCountsHideAtZero(t *testing.T) {
	for _, c := range []struct {
		n            int
		shown        string
		hidden, word bool
	}{{0, "0", true, false}, {3, "3", false, true}, {120, "99+", false, true}} {
		html := renderString(t, navTabCount(NavTabAgents, c.n, false))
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
// build (Features.NavFirst) draws from it the Agents tab's count — 2: one own
// agent waiting and one officer whose instance waits, so a waiting officer is
// counted though its section be shut — the section's head (4 officers, "1
// needs you") and its rows, with no load of their own.
func TestTheFirstPaintCountsTheBuild(t *testing.T) {
	list, offs := navOfficerFixture()
	feat := Features{Attention: true, Officers: true, OfficerRows: true,
		NavFirst: &NavFirstPaint{List: list, Officers: offs, Now: navNow, CurrentURL: "/tasks", Complete: true}}
	feat.NavFirst.List = append(feat.NavFirst.List, AgentCardView{ID: 46, Name: "own-blocked", AwaitingApproval: true, LastActiveAt: navNow.Add(-time.Hour)})
	src := documentSource(t, Page("tasks", feat))
	panel := sidebarPanel(t, src)
	if c := openTagByID(t, panel, navTabCountID(NavTabAgents)); !strings.Contains(c, `data-count="2"`) || strings.Contains(c, " hidden") {
		t.Errorf("the Agents tab's first count: %s; want 2, shown", c)
	}
	root := ccParse(t, src)
	for id, want := range map[string]string{navOfficersCountID: "4", navOfficersNeedID: "1 needs you"} {
		if n := ccWithAttr(root, "id", id); len(n) != 1 || ccText(n[0]) != want {
			t.Errorf("#%s does not say %q", id, want)
		}
	}
	if !strings.Contains(elementByID(t, panel, NavOfficersListID), `data-nav-officer="`+navOffAudit+`"`) {
		t.Error("the Officers section's rows are not drawn with the page")
	}
}

// navPartial renders the Agents list's partial for a sidebar that drew d, over the officer fixture's entries and offs.
func navPartial(t *testing.T, offs []NavOfficer, d NavDrawn) string {
	t.Helper()
	list, _ := navOfficerFixture()
	var b strings.Builder
	if err := RenderNavAgentsWithOfficers(&b, list, nil, offs, d, "", navNow); err != nil {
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

// The sidebars the partial's tests stand for: today's with its Officers
// section, today's drawn while no officer could be seen, and an OLD document's,
// drawn while officers had a tab.
var (
	navDrewSection = NavDrawn{Tabs: []string{NavTabAgents, NavTabAsks, NavTabPages}, Officers: true}
	navDrewNone    = NavDrawn{Tabs: []string{NavTabAgents, NavTabAsks, NavTabPages}}
	navDrewOldTab  = NavDrawn{Tabs: []string{NavTabAgents, NavTabOfficersOld, NavTabAsks}}
)

// TestThePartialSendsOnlyPartsTheSidebarHas: the Agents list's partial carries,
// out of band, exactly the parts the asking sidebar has an element for (one
// with nowhere to land is an htmx error): the Agents count with a tab bar, the
// section's list and head with a section — with or without a tab bar — and to
// an old document its Officers tab's list and count, and none of the new parts.
func TestThePartialSendsOnlyPartsTheSidebarHas(t *testing.T) {
	_, offs := navOfficerFixture()
	section := []string{NavOfficersListID, navOfficersCountID, navOfficersNeedID}
	agents := navTabCountID(NavTabAgents)
	for _, c := range []struct {
		name string
		d    NavDrawn
		want []string
	}{
		{"no tabs", NavDrawn{Tabs: []string{NavTabAgents}}, nil},
		{"the section with no tabs", NavDrawn{Tabs: []string{NavTabAgents}, Officers: true}, section},
		{"tabs, no section", navDrewNone, []string{agents}},
		{"tabs and the section", navDrewSection, append([]string{agents}, section...)},
		{"old, all tabs", navDrewOldTab, []string{agents, NavOfficersListID, "sidebar-tab-count-officers"}},
		{"old, no asks", NavDrawn{Tabs: []string{NavTabAgents, NavTabOfficersOld}}, []string{agents, NavOfficersListID, "sidebar-tab-count-officers"}},
	} {
		got := navOOBIDs(navPartial(t, offs, c.d))
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: out of band %v, want %v", c.name, got, c.want)
		}
		// 🔴 THE SEAM: every part sent to a sidebar drawn today is in the
		// sidebar the same features draw.
		if c.d.oldOfficersTab() {
			continue
		}
		feat := Features{Attention: slices.Contains(c.d.Tabs, NavTabAsks), Pages: slices.Contains(c.d.Tabs, NavTabPages), Officers: c.d.Officers, OfficerRows: c.d.Officers}
		drawn := renderString(t, navMiddle(false, feat, "", ""))
		for _, id := range got {
			if strings.Count(drawn, ` id="`+id+`"`) != 1 {
				t.Errorf("%s: #%s is sent, but the sidebar draws it %d times", c.name, id, strings.Count(drawn, ` id="`+id+`"`))
			}
		}
	}
}

// TestAnOldDocumentsOfficersTabIsAnsweredAsItWas: a document drawn with an
// Officers tab gets its officers' rows, its Officers count (1: the audit desk),
// and an Agents count WITHOUT them (0: no agent waits) — today's sidebar, over
// the same entries, counts the officer on its Agents tab.
func TestAnOldDocumentsOfficersTabIsAnsweredAsItWas(t *testing.T) {
	_, offs := navOfficerFixture()
	count := func(src, key string) string {
		return regexp.MustCompile(`data-count="(\d+)"`).FindStringSubmatch(openTagByID(t, src, navTabCountID(key)))[1]
	}
	old := navPartial(t, offs, navDrewOldTab)
	if a, o := count(old, NavTabAgents), count(old, NavTabOfficersOld); a != "0" || o != "1" {
		t.Errorf("an old document's counts: agents %s, officers %s; want 0 and 1", a, o)
	}
	if n := strings.Count(old, "data-nav-officer="); n != 4 {
		t.Errorf("an old document gets %d officer rows, want 4", n)
	}
	if a := count(navPartial(t, offs, navDrewSection), NavTabAgents); a != "1" {
		t.Errorf("today's Agents count is %s, want 1", a)
	}
}

// TestThePartialBuildsForTheTabsTheSidebarDrew: the roster changed after the
// page was drawn, in each direction, and the partial follows what was DRAWN:
//
//   - officers appeared, but the sidebar drew no section: no officer part is
//     sent, and the officers' instances (the fixture's 51, 52 and 53) are
//     ordinary Agents rows — not taken out of the list into a place the page
//     does not have, where they would be on screen nowhere;
//   - the officers went, but the sidebar drew their section (or, an old
//     document, their tab): its list is sent saying "No officers" and its
//     count 0, never left holding rows of officers that are gone.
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
	src := navPartial(t, offs, navDrewNone)
	rows := agentRows(src)
	for _, id := range []string{"nav-agent-51", "nav-agent-52", "nav-agent-53"} {
		if !slices.Contains(rows, id) {
			t.Errorf("no section drawn: instance %s is not an Agents row (rows %v)", id, rows)
		}
	}
	if strings.Contains(src, "data-nav-officer=") {
		t.Error("no section drawn, yet officer rows are sent")
	}
	for name, c := range map[string]struct {
		d     NavDrawn
		count string
	}{"section": {navDrewSection, navOfficersNeedID}, "old tab": {navDrewOldTab, navTabCountID(NavTabOfficersOld)}} {
		// CONTROL: drawn, the same roster takes them.
		if rows := agentRows(navPartial(t, offs, c.d)); slices.Contains(rows, "nav-agent-53") {
			t.Errorf("CONTROL: %s: the waiting instance is still an Agents row: %v", name, rows)
		}
		// The officers went.
		src = navPartial(t, nil, c.d)
		part := elementByID(t, src, NavOfficersListID)
		part = part[:strings.Index(part, "</div>")]
		if !strings.Contains(part, "data-nav-officers-empty") || !strings.Contains(part, "No officers") || strings.Contains(part, "data-nav-officer=") {
			t.Errorf("%s, roster empty: the list sent is %s", name, part)
		}
		if n := openTagByID(t, src, c.count); !strings.Contains(n, `data-count="0"`) || !strings.Contains(n, " hidden") {
			t.Errorf("%s, roster empty: its count %s", name, n)
		}
	}
}

// TestTheListNamesTheTabsItsSidebarDrew: the Agents list's request carries what
// its sidebar drew (hx-vals), and NavDrawnTabs reads it back — known names
// only, Agents always, in the sidebar's order; absent is "not said". The old
// tab's key and the section's are never both taken.
func TestTheListNamesTheTabsItsSidebarDrew(t *testing.T) {
	for _, c := range []struct {
		feat Features
		want string
	}{
		{Features{}, "agents"},
		{Features{Attention: true}, "agents,asks"},
		{Features{Officers: true, OfficerRows: true}, "agents,officers-section"},
		{Features{Attention: true, Pages: true, Officers: true, OfficerRows: true}, "agents,asks,pages,officers-section"},
	} {
		list := openTagByID(t, renderString(t, navMiddle(false, c.feat, "", "")), NavAgentsListID)
		if want := `hx-vals="{&#34;` + NavTabsParam + `&#34;:&#34;` + c.want + `&#34;}"`; !strings.Contains(list, want) {
			t.Errorf("%+v: the list's request does not name %q: %s", c.feat, c.want, list)
		}
	}
	for _, c := range []struct {
		in   string
		want NavDrawn
		ok   bool
	}{
		{"", NavDrawn{}, false},
		{"agents,asks,pages,officers-section", navDrewSection, true},
		{"pages, asks", navDrewNone, true},
		{"agents,officers,asks", navDrewOldTab, true},
		{"agents,officers,officers-section,asks", navDrewOldTab, true},
		{"asks,nope", NavDrawn{Tabs: []string{"agents", "asks"}}, true},
		{"agents", NavDrawn{Tabs: []string{"agents"}}, true},
	} {
		got, ok := NavDrawnTabs(c.in)
		if ok != c.ok || got.Officers != c.want.Officers || !slices.Equal(got.Tabs, c.want.Tabs) {
			t.Errorf("NavDrawnTabs(%q) = %+v, %v; want %+v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestTheAsksAndPagesListsLoadOnlyWhenShown: each list's every trigger is
// filtered on its panel being shown (no [hidden] ancestor) — so a sidebar whose
// Asks or Pages tab is never opened never asks for its list — and it listens
// for ITS panel being shown (TabShownEvent, which the tabs' script dispatches
// on a panel it shows). An overlay page's list follows no live event and no
// minute's tick, as its Agents list.
func TestTheAsksAndPagesListsLoadOnlyWhenShown(t *testing.T) {
	for _, overlay := range []bool{false, true} {
		slots := renderString(t, navMiddle(overlay, Features{Attention: true, Pages: true}, "", ""))
		for key, c := range map[string]struct{ list, path, trig string }{
			NavTabAsks:  {NavAsksListID, "/ui/nav/asks", navAsksTrigger(overlay)},
			NavTabPages: {NavPagesListID, "/ui/nav/pages", navPagesTrigger(overlay)},
		} {
			tag := html.UnescapeString(openTagByID(t, slots, c.list))
			if !strings.Contains(tag, `hx-get="`+c.path+`"`) || !strings.Contains(tag, `hx-trigger="`+c.trig+`"`) {
				t.Errorf("%s overlay=%v: the list does not load %s by its trigger: %s", key, overlay, c.path, tag)
			}
			parts := strings.Split(c.trig, ", ")
			if len(parts) < 3 {
				t.Fatalf("%s overlay=%v: CONTROL: %d triggers in %q", key, overlay, len(parts), c.trig)
			}
			for _, p := range parts {
				if !strings.Contains(p, "!this.closest('[hidden]')") {
					t.Errorf("%s overlay=%v: trigger %q fires with its panel hidden", key, overlay, p)
				}
			}
			if !strings.Contains(c.trig, TabShownEvent+"[") || !strings.Contains(c.trig, "from:#"+navTabPanelID(key)) {
				t.Errorf("%s overlay=%v: the list does not load on its panel being shown: %q", key, overlay, c.trig)
			}
			if tick := strings.Contains(c.trig, "every 60s"); tick == overlay {
				t.Errorf("%s overlay=%v: follows the minute's tick = %v", key, overlay, tick)
			}
		}
		if live := strings.Contains(navAsksTrigger(overlay), "sse:attention_queue.changed["); live == overlay {
			t.Errorf("overlay=%v: the Asks list follows the queue's live event = %v", overlay, live)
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
		{Key: "ask-31", Who: "Release desk", Text: "\n  Which   branch\nshould the rebase target?", Href: "/asks/asks/31", Since: since, Age: "1h ago"},
		{Key: "episode-7", Who: "fern", Text: "Needs you", Href: "/asks/open/episode-7"},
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
		{0, "ask-31", "/asks/asks/31", "Release desk", "Which branch", "1h ago"},
		{1, "episode-7", "/asks/open/episode-7", "fern", "Needs you", "<none>"},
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
	if !strings.Contains(all, `href="/asks"`) || !strings.Contains(all, `aria-current="page"`) {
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
	some := renderString(t, NavAsksList([]NavAsk{{Key: "ask-5", Who: "Desk", Text: "Go?", Href: "/asks/asks/5"}}, true))
	if !strings.Contains(some, NavAsksUnreadText) || !strings.Contains(some, `data-nav-ask="ask-5"`) || strings.Index(some, NavAsksUnreadText) > strings.Index(some, `data-nav-ask="ask-5"`) {
		t.Errorf("a part read: %s", some)
	}
	if ok := renderString(t, NavAsksList(nil, false)); !strings.Contains(ok, "Nothing is waiting on you") || strings.Contains(ok, NavAsksUnreadText) {
		t.Errorf("CONTROL: a whole read of nothing: %s", ok)
	}
}

// TestEveryIDOnAPageWithTheSidebarTabsIsUnique: for each set of sidebar tabs,
// no id is drawn twice on the page (a second one makes #id match two elements:
// the officers' box once shared the Officers link's id).
func TestEveryIDOnAPageWithTheSidebarTabsIsUnique(t *testing.T) {
	ids := regexp.MustCompile(`\sid="([^"]+)"`)
	for _, feat := range []Features{
		{Attention: true},
		{Officers: true, OfficerRows: true},
		{Attention: true, Pages: true, Officers: true, OfficerRows: true},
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
