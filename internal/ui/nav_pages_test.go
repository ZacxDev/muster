package ui

import (
	"regexp"
	"strings"
	"testing"
)

// THE ONE NAV LIST (nav_pages.go), read by the sidebar and the palette. These
// tests read only the rendered document (sidebarIn) — the sidebar's More links
// and the palette's template of screens — so they compile on the commit before
// the list, and are RED there by assertion: the palette had no screens.

// navListCases are sidebars across the nav list's gates: every entry's gate on
// and off, an admin and a member, each kind of entry marked current.
var navListCases = []struct {
	name               string
	active, current    string
	hasPanels, overlay bool
	feat               Features
}{
	{name: "bare", active: "tasks", current: "tasks", hasPanels: true},
	{name: "member-all-on", active: NavPages, current: NavPages,
		feat: Features{Connectors: true, Attention: true, Pages: true, Officers: true,
			Apps: []AppTab{{ID: 7, Label: "Board", Icon: "B"}, {ID: 9, Label: "Ledger", Icon: "L"}}}},
	{name: "admin-connectors-off", active: NavAdmin, current: NavAdmin, overlay: true,
		feat: Features{Admin: true, Setup: true, Attention: true, Officers: true}},
	{name: "setup-asks-current", active: NavAttention, current: NavAttention,
		feat: Features{Setup: true, Attention: true, Pages: true, Apps: []AppTab{{ID: 3, Label: "Notes", Icon: "N"}}}},
	{name: "app-current", active: NavAppEntry(9), current: NavAppEntry(9), hasPanels: true,
		feat: Features{Connectors: true, Admin: true, Setup: true, Attention: true, Pages: true, Officers: true,
			Apps: []AppTab{{ID: 9, Label: "Ledger", Icon: "L"}}}},
}

// sidebarMoreHrefs is the hrefs of the links in the sidebar's More section, in
// order, less a feature-off hint (it links to the Features page's sheet, not
// to a page of the app).
func sidebarMoreHrefs(t *testing.T, h string) []string {
	t.Helper()
	i := strings.Index(h, `id="`+navMoreID+`-body"`)
	j := strings.Index(h, `</details>`)
	if i < 0 || j < i {
		t.Fatal("the sidebar draws no More section")
	}
	var out []string
	for _, tag := range regexp.MustCompile(`<a [^>]*>`).FindAllString(h[i:j], -1) {
		if strings.Contains(tag, "data-feature-off=") {
			continue
		}
		out = append(out, regexp.MustCompile(`href="([^"]*)"`).FindStringSubmatch(tag)[1])
	}
	return out
}

// paletteScreenHrefs is the hrefs of the screens the palette searches, in
// order, and the words each is found by ("label|words").
func paletteScreenHrefs(h string) (hrefs, found []string) {
	i := strings.Index(h, `<template data-palette-pages="">`)
	if i < 0 {
		return nil, nil
	}
	j := strings.Index(h[i:], `</template>`)
	for _, m := range regexp.MustCompile(`<a href="([^"]*)" data-palette-page="[^"]*" data-palette-icon="[^"]*" data-palette-words="([^"]*)">([^<]*)</a>`).FindAllStringSubmatch(h[i:i+j], -1) {
		hrefs = append(hrefs, m[1])
		found = append(found, m[3]+"|"+m[2])
	}
	return hrefs, found
}

// TestThePaletteSearchesExactlyTheSidebarsPages: for every feature set the
// cases cover, the screens the palette searches are the sidebar's page links
// — More's, the same set in the same order, and the Asks and Pages pages, whose
// links left More for the foot of their tabs ("All asks", "All pages",
// nav_tabs.go): the palette finds each exactly when the sidebar draws its
// link. So a page added
// to (or gated out of) one is added to (or gated out of) the other. Fails when
// either side GROWS or SHRINKS.
func TestThePaletteSearchesExactlyTheSidebarsPages(t *testing.T) {
	for _, c := range navListCases {
		h := renderString(t, sidebarIn(c.active, c.current, c.hasPanels, c.feat, c.overlay))
		side := sidebarMoreHrefs(t, h)
		pal, _ := paletteScreenHrefs(h)
		if len(side) < 3 {
			t.Fatalf("%s: the sidebar lists %v (instrument: too few to compare)", c.name, side)
		}
		var palMore []string
		palAsks, palPages := false, false
		for _, href := range pal {
			if href == "/asks" {
				palAsks = true
				continue
			}
			if href == "/pages" {
				palPages = true
				continue
			}
			palMore = append(palMore, href)
		}
		if strings.Join(palMore, " ") != strings.Join(side, " ") {
			t.Errorf("%s: the palette searches %v, the sidebar's More draws %v", c.name, palMore, side)
		}
		tabAsks := regexp.MustCompile(`<a id="sidebar-attention" href="/asks"`).MatchString(h)
		if palAsks != tabAsks || palAsks != c.feat.Attention {
			t.Errorf("%s: the palette finds the Asks page = %v, the Asks tab links it = %v, the queue is served = %v", c.name, palAsks, tabAsks, c.feat.Attention)
		}
		tabPages := regexp.MustCompile(`<a id="sidebar-pages" href="/pages"`).MatchString(h)
		if palPages != tabPages || palPages != c.feat.Pages {
			t.Errorf("%s: the palette finds the Pages page = %v, the Pages tab links it = %v, pages are served = %v", c.name, palPages, tabPages, c.feat.Pages)
		}
	}
}

// TestAGatedPageIsNeitherDrawnNorFound: a member with every feature off is
// drawn — and the palette searches — only the tasks and their account pages;
// an admin with every feature on, every page, Admin among them. Literal lists:
// More's links, and the Asks page's link — at the foot of the Asks tab since
// Asks left More (nav_tabs.go), as Pages did — drawn and found only with the
// queue served.
func TestAGatedPageIsNeitherDrawnNorFound(t *testing.T) {
	for _, c := range []struct {
		name      string
		feat      Features
		more, pal string
		asks      bool
	}{
		{"member, everything off", Features{Setup: false}, "/tasks /account /account/features", "/tasks /account /account/features", false},
		{"member, everything on", Features{Connectors: true, Attention: true, Pages: true, Officers: true, Apps: []AppTab{{ID: 4, Label: "Board", Icon: "B"}}},
			"/tasks /connectors /officers /apps/4 /account /account/features",
			"/tasks /connectors /asks /pages /officers /apps/4 /account /account/features", true},
		{"admin, everything on", Features{Admin: true, Setup: true, Connectors: true, Attention: true, Pages: true, Officers: true},
			"/tasks /connectors /officers /admin/users /account /account/features",
			"/tasks /connectors /asks /pages /officers /admin/users /account /account/features", true},
	} {
		h := renderString(t, sidebarIn("", "", false, c.feat, false))
		side := strings.Join(sidebarMoreHrefs(t, h), " ")
		hrefs, _ := paletteScreenHrefs(h)
		pal := strings.Join(hrefs, " ")
		if side != c.more {
			t.Errorf("%s: More draws %q, want %q", c.name, side, c.more)
		}
		if got := regexp.MustCompile(`<a id="sidebar-attention" href="/asks"`).MatchString(h); got != c.asks {
			t.Errorf("%s: the Asks tab's All asks link drawn = %v, want %v", c.name, got, c.asks)
		}
		if pal != c.pal {
			t.Errorf("%s: the palette searches %q, want %q", c.name, pal, c.pal)
		}
	}
}

// TestTheScreensAreFoundByTheirRouteWords: what each screen is found by — its
// label (the template's text) and its own words — as the palette reads them.
func TestTheScreensAreFoundByTheirRouteWords(t *testing.T) {
	h := renderString(t, sidebarIn("", "", false, Features{Admin: true, Setup: true, Connectors: true, Attention: true, Pages: true, Officers: true}, false))
	_, found := paletteScreenHrefs(h)
	want := []string{
		"Tasks|board todo",
		"Connectors|integrations credentials",
		"Asks|attention questions answers drafts",
		"Pages|docs documents shared links",
		"Officers|schedules",
		"Admin|users settings",
		"Account|settings profile sign out",
		"Features|settings",
	}
	if strings.Join(found, "\n") != strings.Join(want, "\n") {
		t.Errorf("the screens are found by:\n%s\nwant:\n%s", strings.Join(found, "\n"), strings.Join(want, "\n"))
	}
}
