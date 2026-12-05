package ui

import (
	"regexp"
	"strings"
	"testing"
)

// TestTheDefaultNavColumnIsTheAgentPagesLadder: a nav page that asks for
// nothing gets the agent page's width ladder — the literal steps, pinned here,
// not read off the code — built from the same function contentWidth is
// (contentMaxW), so the two cannot drift; Narrow alone gives the old 384px
// column.
//
// 🔴 RED at the base: the default column was max-w-sm on every screen.
func TestTheDefaultNavColumnIsTheAgentPagesLadder(t *testing.T) {
	main := regexp.MustCompile(`<main data-nav-document="" class="([^"]*)"`)
	col := func(v NavDocumentView) string {
		m := main.FindStringSubmatch(renderString(t, NavDocument(v)))
		if m == nil {
			t.Fatal("no <main data-nav-document> in the page")
		}
		return m[1]
	}
	def := col(NavDocumentView{Title: "Plain", Main: `<p>x</p>`})
	for _, step := range []string{"max-w-xl", "lg:max-w-5xl", "xl:max-w-6xl", "2xl:max-w-[110rem]", "min-[2560px]:max-w-[150rem]", "min-w-0", "px-4"} {
		if !strings.Contains(" "+def+" ", " "+step+" ") {
			t.Errorf("the default column lacks the ladder's %q: %q", step, def)
		}
	}
	if strings.Contains(def, "max-w-sm") || strings.Contains(def, "md:max-w-2xl") {
		t.Errorf("the default column is still narrow: %q", def)
	}
	if !strings.HasPrefix(def, contentMaxW()) || !strings.HasPrefix(contentWidth(), contentMaxW()) {
		t.Error("the nav column and the agent page's contentWidth do not share contentMaxW")
	}
	if n := col(NavDocumentView{Title: "Form", Narrow: true, Main: `<p>x</p>`}); !strings.Contains(" "+n+" ", " max-w-sm ") || strings.Contains(n, "lg:max-w-5xl") {
		t.Errorf("a Narrow page's column: %q, want the 384px one", n)
	}
}

// TestTheSettingsTileIsOneWholeCardLink pins the tile's markup: the whole
// card is ONE link (no other control inside), carrying the tile's id and
// href, at least 44px tall, named by its title alone and described by its
// description and state; an icon from the kit (decoration), the title, the
// description and the state each drawn. Fixture values are distinct from each
// other and from every constant the tile writes.
func TestTheSettingsTileIsOneWholeCardLink(t *testing.T) {
	h := renderString(t, SettingsTileNode(SettingsTile{ID: "tile-q7", Href: "/somewhere/q7", Icon: "key",
		Title: "Quill title", Description: "Ember description", Status: "4 lanterns", Words: "zircon"}))
	if !strings.HasPrefix(h, `<li class="min-w-0" data-settings-tile="" data-settings-words="Quill title Ember description zircon">`) {
		t.Errorf("the tile's item: %.200s", h)
	}
	if n := strings.Count(h, "<a "); n != 1 || strings.Contains(h, "<button") || strings.Contains(h, "<input") {
		t.Errorf("the tile holds %d links (or another control); want the one whole-card link:\n%s", n, h)
	}
	a := regexp.MustCompile(`<a ([^>]*)>`).FindStringSubmatch(h)
	if a == nil {
		t.Fatal("no link")
	}
	for _, want := range []string{`id="tile-q7"`, `href="/somewhere/q7"`, `data-tile=""`, `aria-labelledby="tile-q7-title"`, `aria-describedby="tile-q7-desc"`, `min-h-[44px]`} {
		if !strings.Contains(a[1], want) {
			t.Errorf("the link lacks %s: <a %s>", want, a[1])
		}
	}
	for _, want := range []string{
		`<svg class="mu-icon h-5 w-5" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><circle cx="7.5" cy="15.5" r="4.5"/>`,
		`<span id="tile-q7-title" class="text-sm font-semibold text-fg">Quill title</span>`,
		`<span id="tile-q7-desc" class="text-sm text-fg2">Ember description<span class="mt-1 block text-xs font-medium text-muted" data-tile-status="">4 lanterns</span></span>`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("the tile lacks %s\n%s", want, h)
		}
	}
	if strings.Contains(h, "zircon</") || strings.Contains(h, "aria-current") {
		t.Error("the tile draws its words, or is marked current unasked")
	}
	cur := renderString(t, SettingsTileNode(SettingsTile{ID: "tile-q8", Href: "/q8", Icon: "person", Title: "T", Description: "D", Current: true}))
	if !strings.Contains(cur, `aria-current="page"`) || strings.Contains(cur, "data-tile-status") {
		t.Errorf("a current tile with no state: %s", cur)
	}
}

// adminOnlyHrefs are the settings pages only an admin may open: literal, not
// read from the registry.
var adminOnlyHrefs = []string{"/admin/users", "/admin/invites", "/admin/teams", "/admin/apps", "/account/appearance", "/account/hosts"}

// everyServed is a server where every settings page exists.
var everyServed = SettingsAccess{GoTrue: true, Teams: true, HostJoin: true, Apps: true, Appearance: true}

// paletteSettings is the settings results the palette's template holds in
// page h (data-palette-setting), as hrefs.
func paletteSettings(h string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<a href="([^"]*)" data-palette-setting="`).FindAllStringSubmatch(h, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestASettingsPageIsOfferedOnlyToWhoMayOpenIt: on a server where every
// settings page exists, a member's and a guest's global search (the palette
// in the sidebar every page draws) hold no admin-only page; an admin's holds
// every one (the positive control, through the same render). A guest gets no
// settings at all; a member still gets their own (Access keys).
func TestASettingsPageIsOfferedOnlyToWhoMayOpenIt(t *testing.T) {
	render := func(f Features) []string { return paletteSettings(renderString(t, sidebarIn("", "", false, f, false))) }
	admin := render(Features{Admin: true, Setup: true, Settings: everyServed})
	member := render(Features{Settings: everyServed})
	guestAccess := everyServed
	guestAccess.Guest = true
	guest := render(Features{Settings: guestAccess})
	has := func(list []string, href string) bool {
		for _, h := range list {
			if h == href {
				return true
			}
		}
		return false
	}
	for _, href := range adminOnlyHrefs {
		if !has(admin, href) {
			t.Errorf("CONTROL: an admin's search does not find %s (%v)", href, admin)
		}
		if has(member, href) {
			t.Errorf("a member's search offers the admin-only %s", href)
		}
		if has(guest, href) {
			t.Errorf("a guest's search offers the admin-only %s", href)
		}
	}
	if !has(member, "/account/tokens") {
		t.Errorf("CONTROL: a member's search does not find their Access keys (%v)", member)
	}
	if len(guest) != 0 {
		t.Errorf("a guest's search offers settings: %v", guest)
	}
	// The tiles read the same gate: a member's Account draws no Server tiles.
	for _, s := range SettingsSectionsFor(Features{Settings: everyServed}, nil, "") {
		for _, tl := range s.Tiles {
			if has(adminOnlyHrefs, tl.Href) {
				t.Errorf("a member's tiles offer the admin-only %s", tl.Href)
			}
		}
	}
}

// TestEverySettingsIconIsInTheKit: a tile's icon is a ui kit icon (no other
// icon set, no emoji): an unknown name would draw an empty box.
func TestEverySettingsIconIsInTheKit(t *testing.T) {
	for _, p := range settingsRegistry {
		if !strings.Contains(nodeHTML(IconSVG(p.Icon, "")), "<path") && !strings.Contains(nodeHTML(IconSVG(p.Icon, "")), "<rect") &&
			!strings.Contains(nodeHTML(IconSVG(p.Icon, "")), "<circle") {
			t.Errorf("%s: icon %q draws nothing", p.ID, p.Icon)
		}
	}
}
