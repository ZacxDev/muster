package ui

import (
	"regexp"
	"slices"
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

// TestThePartialFillsTheOtherTabsOnlyWhereTheyAre: the Agents list's partial
// carries the Officers rows and both counts out of band to a sidebar with
// those tabs — and nothing out of band to one with no tab bar (an
// out-of-band part with nowhere to land is an htmx error).
func TestThePartialFillsTheOtherTabsOnlyWhereTheyAre(t *testing.T) {
	list, offs := navOfficerFixture()
	render := func(offs []NavOfficer, attention bool) string {
		var b strings.Builder
		if err := RenderNavAgentsWithOfficers(&b, list, nil, offs, attention, "", navNow); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	oobIDs := func(src string) []string {
		var out []string
		for _, m := range regexp.MustCompile(`<[a-z]+ id="([^"]+)"[^>]*hx-swap-oob=`).FindAllStringSubmatch(src, -1) {
			out = append(out, m[1])
		}
		return out
	}
	for _, c := range []struct {
		name      string
		offs      []NavOfficer
		attention bool
		want      []string
	}{
		{"no tabs", nil, false, nil},
		{"asks only", nil, true, []string{navTabCountID(NavTabAgents)}},
		{"officers only", offs, false, []string{navTabCountID(NavTabAgents), NavOfficersListID, navTabCountID(NavTabOfficers)}},
		{"all", offs, true, []string{navTabCountID(NavTabAgents), NavOfficersListID, navTabCountID(NavTabOfficers)}},
	} {
		if got := oobIDs(render(c.offs, c.attention)); !slices.Equal(got, c.want) {
			t.Errorf("%s: out of band %v, want %v", c.name, got, c.want)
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
	})))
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
	empty := renderString(t, NavAsksList(nil))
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
	for _, want := range []string{"#sidebar [" + TabSwipeAttr + "]", "x <= SB_EDGE", "ts[ts.length - 1].getAttribute('aria-selected') !== 'true'"} {
		if !strings.Contains(fn, want) {
			t.Errorf("sbTabSwipe lacks %q:\n%s", want, fn)
		}
	}
}
