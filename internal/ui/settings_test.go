package ui

import (
	"regexp"
	"strings"
	"testing"
	"time"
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
		`<span id="tile-q7-title" class="break-words text-sm font-semibold text-fg">Quill title</span>`,
		`<span id="tile-q7-desc" class="sr-only text-sm text-fg2 sm:not-sr-only">Ember description<span class="mt-1 block text-xs font-medium text-muted" data-tile-status="">4 lanterns</span></span>`,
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
var everyServed = SettingsAccess{GoTrue: true, Teams: true, HostJoin: true, Apps: true, Appearance: true, Routing: true}

// paletteSettings is the settings results the palette's template holds in
// page h (data-palette-setting), as hrefs.
func paletteSettings(h string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<a href="([^"]*)" data-palette-setting="`).FindAllStringSubmatch(h, -1) {
		out = append(out, m[1])
	}
	return out
}

// paletteHrefs is every destination the palette's template holds in page h —
// its screens (data-palette-page) and its settings — as hrefs: a setting that
// is also a screen is found as the screen (settingsNotScreens).
func paletteHrefs(h string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<a href="([^"]*)" data-palette-(?:setting|page)="`).FindAllStringSubmatch(h, -1) {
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
	page := func(f Features) string { return renderString(t, sidebarIn("", "", false, f, false)) }
	admin := paletteHrefs(page(Features{Admin: true, Setup: true, Settings: everyServed}))
	member := paletteHrefs(page(Features{Settings: everyServed}))
	guestAccess := everyServed
	guestAccess.Guest = true
	guestPage := page(Features{Settings: guestAccess})
	guest := paletteHrefs(guestPage)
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
	if g := paletteSettings(guestPage); len(g) != 0 {
		t.Errorf("a guest's search offers settings: %v", g)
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

// TestTheSettingsTileIsCompactOnAPhone pins the compact phone tile (operator
// decision): below sm, two tiles to a row, each its icon and title only; the
// description and state are sr-only there (still the link's description, so
// a screen reader hears what the tile is for) and drawn from sm up; the tap
// target stays at least 44px. Literal class sets, not read off the code.
//
// 🔴 RED at the base: one column on a phone, the description drawn.
func TestTheSettingsTileIsCompactOnAPhone(t *testing.T) {
	section := renderString(t, SettingsSectionNode(SettingsSection{Heading: "Hx", Tiles: []SettingsTile{
		{ID: "tile-k1", Href: "/k1", Icon: "key", Title: "Kestrel", Description: "Larch line", Status: "9 moths"}}}))
	grid := regexp.MustCompile(`<ul class="([^"]*)" role="list">`).FindStringSubmatch(section)
	if grid == nil {
		t.Fatalf("no tile grid:\n%s", section)
	}
	if grid[1] != "grid grid-cols-2 gap-2 sm:gap-3 xl:grid-cols-3 min-[2560px]:grid-cols-4" {
		t.Errorf("the tile grid's classes: %q, want two to a row on a phone, three at xl, four at 2560", grid[1])
	}
	link := regexp.MustCompile(`<a id="tile-k1" [^>]*class="([^"]*)"`).FindStringSubmatch(section)
	if link == nil {
		t.Fatalf("no tile link:\n%s", section)
	}
	if link[1] != "press flex h-full min-h-[44px] min-w-0 items-center gap-2 rounded-xl border border-line px-3 py-2 text-left ring-1 sm:items-start sm:gap-3 sm:px-4 sm:py-3 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus bg-s1/70 ring-line hover:bg-s2" {
		t.Errorf("the tile link's classes: %q", link[1])
	}
	desc := regexp.MustCompile(`<span id="tile-k1-desc" class="([^"]*)">Larch line<span[^>]*data-tile-status="">9 moths</span></span>`).FindStringSubmatch(section)
	if desc == nil {
		t.Fatalf("the description and state are not one span:\n%s", section)
	}
	if desc[1] != "sr-only text-sm text-fg2 sm:not-sr-only" {
		t.Errorf("the description's classes: %q, want sr-only below sm, drawn from sm", desc[1])
	}
	if !strings.Contains(section, `aria-describedby="tile-k1-desc"`) {
		t.Error("the compact tile lost its accessible description")
	}
	if title := regexp.MustCompile(`<span id="tile-k1-title" class="([^"]*)"`).FindStringSubmatch(section); title == nil || strings.Contains(title[1], "sr-only") {
		t.Errorf("the title is not drawn on a phone: %v", title)
	}
}

// TestTheTeamTilesAreOnlyThePagesServed: a team's officers and connector
// requests tiles are drawn only where those pages open (operator decision);
// the chief, computers and viewer plugins tiles always. Literal hrefs.
//
// 🔴 RED at the base: the five tiles were drawn whatever the server served.
func TestTheTeamTilesAreOnlyThePagesServed(t *testing.T) {
	hrefs := func(served TeamSettingsServed) string {
		var out []string
		for _, tl := range TeamSettingsTiles("42", served).Tiles {
			out = append(out, tl.Href)
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		served TeamSettingsServed
		want   string
	}{
		{TeamSettingsServed{}, "/teams/42/chief /teams/42/hosts /teams/42/plugins"},
		{TeamSettingsServed{Officers: true}, "/teams/42/chief /teams/42/hosts /teams/42/plugins /teams/42/officers"},
		{TeamSettingsServed{Connectors: true}, "/teams/42/chief /teams/42/hosts /teams/42/plugins /teams/42/connectors"},
		{TeamSettingsServed{Officers: true, Connectors: true}, "/teams/42/chief /teams/42/hosts /teams/42/plugins /teams/42/officers /teams/42/connectors"},
	} {
		if got := hrefs(c.served); got != c.want {
			t.Errorf("served %+v: tiles %q, want %q", c.served, got, c.want)
		}
	}
}

// TestASettingThatIsAScreenIsFoundOnce: Features is a screen (the sidebar's)
// and a setting; the admin's Users setting opens the Admin screen. The
// palette's template holds each such href ONCE; a setting no screen opens
// (Access keys) is still there, as a setting (the control).
//
// 🔴 RED at the base: "Features" was in the search twice.
func TestASettingThatIsAScreenIsFoundOnce(t *testing.T) {
	h := renderString(t, sidebarIn("", "", false, Features{Admin: true, Setup: true, Settings: everyServed}, false))
	count := func(href string) int {
		return len(regexp.MustCompile(`<a href="`+regexp.QuoteMeta(href)+`" data-palette-(?:page|setting)="`).FindAllString(h, -1))
	}
	for _, href := range []string{FeaturesPagePath, "/admin/users"} {
		if n := count(href); n != 1 {
			t.Errorf("the search holds %s %d times, want once", href, n)
		}
	}
	if !strings.Contains(h, `<a href="/account/tokens" data-palette-setting="account-tokens"`) {
		t.Error("CONTROL: Access keys, a setting no screen opens, is not in the search")
	}
}

// TestTheFilterNarrowsOnlyMarkedCards pins the filter script's targets: the
// tiles and the elements marked SettingsCardAttr — never "every child of the
// card grid", which took the page's step-up dialog and its scripts with it —
// and a card's text is read without its scripts, styles, templates and
// dialogs. (No JS unit seam exists in this package; the browser case is
// e2e/tests/responsive-layout.spec.ts.)
//
// 🔴 RED at the base: the script selected '[data-settings-cards] > *' and
// matched on textContent.
func TestTheFilterNarrowsOnlyMarkedCards(t *testing.T) {
	if SettingsCardAttr != "data-settings-card" {
		t.Fatalf("SettingsCardAttr is %q", SettingsCardAttr)
	}
	js := SettingsFilterHTML()
	sel := regexp.MustCompile(`querySelectorAll\('([^']*)'\)`).FindAllStringSubmatch(js, -1)
	var got []string
	for _, m := range sel {
		got = append(got, m[1])
	}
	if strings.Join(got, " | ") != "[data-settings-tile] | [data-settings-section] | [data-settings-card]" {
		t.Errorf("the filter's targets: %q, want the tiles, their sections and the marked cards only", got)
	}
	if !strings.Contains(js, "hits(cardText(c), qs)") || strings.Contains(js, "c.textContent") {
		t.Error("a card is matched on its raw textContent (its scripts' source included)")
	}
	if !strings.Contains(js, ".closest('script,style,template,dialog')") {
		t.Error("cardText does not skip scripts, styles, templates and dialogs")
	}
}

// TestTheSharePageIsOneReadableColumn: the Share this session page is a
// sentence, one form and a list of links — on the wide nav column each is
// capped at the prose measure (operator decision: wide by default, sentences
// and one-column forms capped on their own element): the intro, the made
// link's card, the form box and the list of links. Fixture values distinct
// from every constant the page writes.
//
// 🔴 RED at the base: none of the four carried a cap.
func TestTheSharePageIsOneReadableColumn(t *testing.T) {
	now := time.Now()
	h := renderString(t, SessionSharesMain(SessionSharesView{Title: "Otter run", Back: "/agents/q", Host: "h-q", Session: "s-q",
		Action: "/share/q", Choices: []SessionShareChoice{{Value: "1h", Words: "an hour"}}, Default: "1h",
		Made:  &SessionShareMade{Kind: "read", Until: now.Add(time.Hour), URL: "https://example.test/l/q"},
		Links: []SessionShareRow{{ID: 77, Kind: "read", Until: now.Add(time.Hour), Revoke: "/share/q/77/revoke"}}}))
	for _, c := range []struct{ what, re string }{
		{"the intro", `<p class="([^"]*)">` + regexp.QuoteMeta(SessionShareIntro[:40])},
		{"the made link's card", `<div id="session-share-made" role="status" class="([^"]*)"`},
		{"the form box", `<form method="post" action="/share/q" id="session-share-new" class="([^"]*)"`},
		{"the links", `<ul id="session-share-links" class="([^"]*)"`},
	} {
		m := regexp.MustCompile(c.re).FindStringSubmatch(h)
		if m == nil {
			t.Errorf("%s: not found in the page", c.what)
			continue
		}
		if !strings.Contains(" "+m[1]+" ", " max-w-[70ch] ") {
			t.Errorf("%s is not capped at the prose measure: %q", c.what, m[1])
		}
	}
}

// TestTheSessionsSettingIsOfferedOnlyWithRouting: the Account page's
// Sessions card ("Let sessions answer routed requests without confirming") is
// found by the search on a server with session routing on, and not on one
// without it (where the card is not drawn); it is a card, never a tile.
func TestTheSessionsSettingIsOfferedOnlyWithRouting(t *testing.T) {
	find := func(a SettingsAccess) bool {
		for _, p := range SettingsFor(Features{Settings: a}) {
			if p.Href == "/account#sessions" {
				return true
			}
		}
		return false
	}
	if !find(SettingsAccess{Routing: true}) {
		t.Error("with routing on, the search does not find the Sessions card")
	}
	if find(SettingsAccess{}) {
		t.Error("with routing off, the search offers the Sessions card")
	}
	for _, s := range SettingsSectionsFor(Features{Settings: SettingsAccess{Routing: true}}, nil, "") {
		for _, tl := range s.Tiles {
			if tl.Href == "/account#sessions" {
				t.Error("the Sessions card is drawn as a tile")
			}
		}
	}
}
