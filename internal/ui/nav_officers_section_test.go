package ui

import (
	"regexp"
	"strings"
	"testing"
)

// THE OFFICERS SECTION (nav_officers.go's navOfficersSection), as the sidebar
// draws it.

// navOfficersOn is a sidebar whose viewer sees three officers.
var navOfficersOn = Features{Attention: true, Pages: true, Officers: true, OfficerRows: true, OfficerCount: 3}

// TestTheOfficersSectionIsAboveTheAgentsNotInTheirScroller: in the Agents tab
// the section comes before the agent list's scroll box and is not inside it
// (nor the other way round), its rows in a box of their own with a height cap
// and its own scroll; its head links the Officers page and is open by default.
// With no officer to see there is no section, and the Agents panel is, byte
// for byte, the list alone.
func TestTheOfficersSectionIsAboveTheAgentsNotInTheirScroller(t *testing.T) {
	src := renderString(t, navMiddle(false, navOfficersOn, "", ""))
	root := ccParse(t, src)
	one := func(id string) int {
		if n := len(ccWithAttr(root, "id", id)); n != 1 {
			t.Fatalf("#%s is drawn %d times", id, n)
		}
		return strings.Index(src, `id="`+id+`"`)
	}
	if one(navOfficersSectionID) > one("sidebar-agents") {
		t.Error("the section is below the agent list")
	}
	box, agents := ccWithAttr(root, "id", NavOfficersPanelID)[0], ccWithAttr(root, "id", "sidebar-agents")[0]
	if navInGroup(box, "sidebar-agents") || navInGroup(agents, navOfficersSectionID) || !navInGroup(box, navTabPanelID(NavTabAgents)) {
		t.Error("the officers' box and the agents' box are not siblings of the Agents tab")
	}
	cls, _ := ccAttr(box, "class")
	for _, want := range []string{"max-h-[min(25dvh,10.25rem)]", "overflow-y-auto", "overscroll-contain"} {
		if !strings.Contains(cls, want) {
			t.Errorf("the officers' box lacks %s: %s", want, cls)
		}
	}
	if sec := openTagByID(t, src, navOfficersSectionID); !strings.Contains(sec, "max-h-[50%]") || !strings.Contains(sec, "has-[[data-nav-officers-empty]]:hidden") {
		t.Errorf("the section is not held to half the panel, or does not go with its last officer: %s", sec)
	}
	btn := openTagByID(t, src, navOfficersToggleID)
	if !strings.Contains(btn, `aria-expanded="true"`) || !strings.Contains(btn, `aria-controls="`+NavOfficersPanelID+`"`) || !strings.Contains(btn, "h-11") {
		t.Errorf("the head: %s", btn)
	}
	if all := openTagByID(t, src, "sidebar-officers-all"); !strings.Contains(all, `href="/officers"`) || !strings.Contains(all, "h-11 min-w-[44px]") {
		t.Errorf("the head's link: %s", all)
	}
	none := navOfficersOn
	none.OfficerRows = false
	if got, want := renderString(t, navAgentsPanel(false, none, nil, navDrawn(none))), renderString(t, navAgentsSlot(false, none, nil, navDrawn(none))); got != want || strings.Contains(got, "officers") {
		t.Errorf("no officers to see, yet the Agents panel is %s", got)
	}
}

// TestTheOfficersSectionKeepsItsRowsRoom: before its rows arrive the section
// says how many officers there are and holds that many 44px places, spaced as
// the rows are — so the agent list does not move when they come — up to a
// bound past the box's own cap.
func TestTheOfficersSectionKeepsItsRowsRoom(t *testing.T) {
	list, offs := navOfficerFixture()
	rows := renderString(t, navBuild(list, nil, offs, "", navNow).officers)
	for n, want := range map[int]int{0: 1, 1: 1, 6: 6, 500: navOfficersPendingMax} {
		p := renderString(t, navOfficersPending(n))
		if got := strings.Count(p, `class="flex h-11 `); got != want || !strings.Contains(p, "data-nav-officers-pending") {
			t.Errorf("%d officers: %d places, want %d: %s", n, got, want, p)
		}
		if gap := `class="flex flex-col gap-0.5 pt-1"`; !strings.Contains(p, gap) || !strings.Contains(rows, gap) {
			t.Errorf("the places are not spaced as the rows are: %s", p)
		}
	}
	sec := renderString(t, navOfficersSection(nil, 6))
	if !regexp.MustCompile(`id="`+navOfficersCountID+`"[^>]*>6<`).MatchString(sec) || !strings.Contains(openTagByID(t, sec, navOfficersNeedID), " hidden") {
		t.Errorf("the pending head: %.900s", sec)
	}
}

// TestTheOfficersSectionRemembersBeingShut: the section's script shuts it from
// the stored choice where it stands (right after the section, inline, so
// before a paint), stores each choice, and holds every storage access in a
// try; the in-place router carries a shut section across a hop. Structural:
// the tap itself is e2e/tests/sidebar-tabs.spec.ts's.
func TestTheOfficersSectionRemembersBeingShut(t *testing.T) {
	src := renderString(t, navMiddle(false, navOfficersOn, "", ""))
	js, agents := strings.Index(src, navOfficersOpenJS), strings.Index(src, `id="sidebar-agents"`)
	if js < strings.Index(src, `id="`+navOfficersSectionID+`"`) || js > agents {
		t.Fatalf("the script is not between the section and the agent list")
	}
	for _, want := range []string{
		"try { if (localStorage.getItem('muster.nav.officers.open') === '0') set(false); } catch (e) {}",
		"try { localStorage.setItem('muster.nav.officers.open', p.hidden ? '0' : '1'); } catch (e) {}",
		"b.setAttribute('aria-expanded', open ? 'true' : 'false'); p.hidden = !open;",
	} {
		if !strings.Contains(navOfficersOpenJS, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	router := navInPlaceJS()
	for _, want := range []string{"oshut: !!obox && obox.hidden", "if (obox && btn && k.oshut) { obox.hidden = true; btn.setAttribute('aria-expanded', 'false'); }"} {
		if !strings.Contains(router, want) {
			t.Errorf("the router lacks %q", want)
		}
	}
}

// TestAnOfficerThatNeedsYouIsAtTheTop: the section's box shows a few rows, so
// the officers that need the viewer — by a count (a team's, last by name) or by
// an instance that waits — come first, each group in the section's own order.
func TestAnOfficerThatNeedsYouIsAtTheTop(t *testing.T) {
	list, offs := navOfficerFixture()
	list[5].Officer = navOffWeb // the waiting instance is Web triage's here
	offs[0].NeedsYou = 3        // Ops watch, the team's
	keys, _ := navOfficerRows(ccParse(t, renderString(t, navBuild(list, nil, offs, "", navNow).officers)))
	if want := navOffWeb + " " + navOffOps + " " + navOffAudit + " " + navOffDocs; strings.Join(keys, " ") != want {
		t.Errorf("the rows are %v, want %s", keys, want)
	}
}
