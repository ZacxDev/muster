package ui

import (
	"strings"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/uikit"
)

// THE SETTINGS PAGES, ONE REGISTRY (operator decision: settings are found as
// tiles, by a filter box and by the global search). settingsRegistry is every
// settings destination — a page of its own (Account → Access keys, Admin →
// Users) or a card on the Account page (Devices) — with its title, its plain
// one-line description, the words it is also found by, where it opens and who
// may see it. THREE READERS, NO SECOND LIST:
//
//   - the tiles: the Account page's and the admin pages' sections
//     (SettingsSectionsFor), the team page's (TeamSettingsTiles);
//   - the filter box on those pages, which matches a tile on its title, its
//     description and its words (the tile's data-settings-words);
//   - the global search (palette.go): SettingsFor(feat) is what the palette's
//     template holds for this viewer, as "Setting" results.
//
// 🔴 VISIBILITY IS APPLIED ONCE, HERE (settingsVisible). An admin-only page is
// in no member's and no guest's tiles or search results; a page whose feature
// is not served is in nobody's. The server still refuses a page to whoever may
// not open it — this only decides what is OFFERED — but an offer of a page the
// viewer cannot open is a dead end, and an admin page in a member's search
// tells them it exists (TestASettingsPageIsOfferedOnlyToWhoMayOpenIt).

// SettingsAudience is who may see a settings entry.
type SettingsAudience int

const (
	// SettingsEveryone: anyone signed in with an account page (never a guest).
	SettingsEveryone SettingsAudience = iota
	// SettingsAdmin: an admin only (Features.Setup).
	SettingsAdmin
	// SettingsTeamManager: a team's manager, on that team's page only; never
	// in the global search (it needs the team).
	SettingsTeamManager
)

// SettingsNeed is the server fact an entry needs beside its audience: the
// page exists only where its subsystem is served.
type SettingsNeed int

const (
	needNothing    SettingsNeed = iota
	needGoTrue                  // GoTrue accounts (passkeys)
	needAccounts                // the admin account pages (Features.Admin)
	needTeams                   // team accounts
	needHostJoin                // adding a machine by its code
	needApps                    // server-installed apps
	needAppearance              // the server's appearance page
)

// SettingsAccess is what the settings registry reads about this server, on
// every page (internal/api shellFeatures fills it, from memory: no read).
type SettingsAccess struct {
	// Guest: a session-share guest, who has no account page: no settings.
	Guest bool
	// GoTrue: accounts sign in with GoTrue (passkeys exist).
	GoTrue bool
	// Teams: team accounts are served.
	Teams bool
	// HostJoin: a machine can be added by its join code.
	HostJoin bool
	// Apps: server-installed apps are served.
	Apps bool
	// Appearance: the server's appearance page is served.
	Appearance bool
}

// The settings sections, in their order on the page.
const (
	SettingsSectionSecurity = "Sign-in and security"
	SettingsSectionSetup    = "Your setup"
	SettingsSectionServer   = "Server"
	SettingsSectionTeam     = "Team settings"
)

// SettingsPage is one settings destination.
type SettingsPage struct {
	// ID is its tile's element id (the Account page's link ids, kept).
	ID      string
	Section string
	Title   string
	// Description is one plain line: what it is for, no setting names.
	Description string
	// Words are what else it is found by (filter and search); never drawn.
	Words string
	// Href is where it opens: a page, or the Account page's card anchor.
	// A team entry's carries {team}.
	Href string
	// Icon is a ui kit icon name (uikit.Icons).
	Icon     string
	Audience SettingsAudience
	Need     SettingsNeed
	// Card: a card on the Account page (an anchor), not a page of its own —
	// found by the search, never drawn as a tile (the card itself is there).
	Card bool
}

// settingsRegistry is every settings destination, in page order.
var settingsRegistry = []SettingsPage{
	{ID: "account-passkeys", Section: SettingsSectionSecurity, Title: "Passkeys", Description: "Sign in with your fingerprint, face or screen lock.",
		Words: "security webauthn fingerprint face sign in", Href: "/account/passkeys", Icon: "lock", Need: needGoTrue},
	{ID: "account-tokens", Section: SettingsSectionSecurity, Title: "Access keys", Description: "Let an app or script act as you.",
		Words: "api tokens keys scripts security", Href: "/account/tokens", Icon: "key"},
	{ID: "account-devices-card", Section: SettingsSectionSecurity, Title: "Devices", Description: "Phones paired with your account.",
		Words: "phone android app pair", Href: "/account#devices", Icon: "phone", Card: true},
	{ID: "account-notifications-card", Section: SettingsSectionSetup, Title: "Notifications", Description: "What muster tells you, and where.",
		Words: "push alerts notify", Href: "/account#notifications", Icon: "info", Card: true},
	{ID: "account-chief-card", Section: SettingsSectionSetup, Title: "Your chief", Description: "Turn your chief on or off.",
		Words: "chief assistant", Href: "/account#chief", Icon: "chat", Card: true},
	{ID: "account-credentials", Section: SettingsSectionSetup, Title: "Your AI accounts", Description: "The AI accounts your agents use.",
		Words: "credentials claude openrouter models usage", Href: "/account/credentials", Icon: "spark"},
	{ID: "account-features", Section: SettingsSectionSetup, Title: "Features", Description: "What this server can do.",
		Words: "settings options turn on", Href: FeaturesPagePath, Icon: "sliders"},
	{ID: "account-apps-link", Section: SettingsSectionSetup, Title: "Apps", Description: "Apps installed for everyone; hide or show them.",
		Words: "plugins tabs hide show", Href: "/account/apps", Icon: "grid", Need: needApps},
	{ID: "account-teams-link", Section: SettingsSectionSetup, Title: "Teams", Description: "Your teams and their notifications.",
		Words: "team members groups", Href: "/account/teams", Icon: "people", Need: needTeams},
	{ID: "admin-users-link", Section: SettingsSectionServer, Title: "Users", Description: "Everyone with an account, and their roles.",
		Words: "admin people accounts roles disable reset", Href: "/admin/users", Icon: "person", Audience: SettingsAdmin, Need: needAccounts},
	{ID: "admin-invites-link", Section: SettingsSectionServer, Title: "Invites", Description: "Make a link for someone new to join.",
		Words: "admin invite join link new account", Href: "/admin/invites", Icon: "mail", Audience: SettingsAdmin, Need: needAccounts},
	{ID: "admin-teams-link", Section: SettingsSectionServer, Title: "All teams", Description: "Make teams and choose their managers.",
		Words: "admin teams managers", Href: "/admin/teams", Icon: "people", Audience: SettingsAdmin, Need: needAccounts},
	{ID: "admin-apps-link", Section: SettingsSectionServer, Title: "Install apps", Description: "Apps for everyone on this server.",
		Words: "admin plugins apps install", Href: "/admin/apps", Icon: "puzzle", Audience: SettingsAdmin, Need: needApps},
	{ID: "account-appearance", Section: SettingsSectionServer, Title: "Server appearance", Description: "Name, logo and colours for everyone.",
		Words: "admin branding theme logo colours colors name", Href: "/account/appearance", Icon: "palette", Audience: SettingsAdmin, Need: needAppearance},
	{ID: "account-hosts-link", Section: SettingsSectionServer, Title: "Hosts", Description: "Add one of your computers to muster.",
		Words: "admin machines computers join host", Href: "/account/hosts", Icon: "monitor", Audience: SettingsAdmin, Need: needHostJoin},
	{ID: "team-chief-link", Section: SettingsSectionTeam, Title: "Team chief", Description: "One chief the whole team shares.",
		Words: "chief assistant", Href: "/teams/{team}/chief", Icon: "chat", Audience: SettingsTeamManager},
	{ID: "team-hosts-link", Section: SettingsSectionTeam, Title: "Team computers", Description: "Computers the team's sessions run on.",
		Words: "hosts machines tokens", Href: "/teams/{team}/hosts", Icon: "monitor", Audience: SettingsTeamManager},
	{ID: "team-plugins-link", Section: SettingsSectionTeam, Title: "Viewer plugins", Description: "Previews team members can open.",
		Words: "plugins viewers previews", Href: "/teams/{team}/plugins", Icon: "puzzle", Audience: SettingsTeamManager},
	{ID: "team-officers-link", Section: SettingsSectionTeam, Title: "Team officers", Description: "Officer types the team owns.",
		Words: "officers charters types", Href: "/teams/{team}/officers", Icon: "shield", Audience: SettingsTeamManager},
	{ID: "team-connectors-link", Section: SettingsSectionTeam, Title: "Connector requests", Description: "What the team's agents asked to reach.",
		Words: "connectors requests repositories", Href: "/teams/{team}/connectors", Icon: "link", Audience: SettingsTeamManager},
}

// settingsVisible is THE gate: whether viewer feat is offered p.
func settingsVisible(p SettingsPage, feat Features) bool {
	a := feat.Settings
	if a.Guest {
		return false
	}
	switch p.Audience {
	case SettingsAdmin:
		if !feat.Setup {
			return false
		}
	case SettingsTeamManager:
		return false // on its team's page only (TeamSettingsTiles)
	}
	switch p.Need {
	case needGoTrue:
		return a.GoTrue
	case needAccounts:
		return feat.Admin
	case needTeams:
		return a.Teams
	case needHostJoin:
		return a.HostJoin
	case needApps:
		return a.Apps
	case needAppearance:
		return a.Appearance
	}
	return true
}

// SettingsFor is every settings destination viewer feat is offered, in page
// order: the global search's list, and (without the cards) the tiles'.
func SettingsFor(feat Features) []SettingsPage {
	var out []SettingsPage
	for _, p := range settingsRegistry {
		if settingsVisible(p, feat) {
			out = append(out, p)
		}
	}
	return out
}

// SettingsTile is one tile: a whole-card link.
type SettingsTile struct {
	ID, Href, Icon, Title, Description string
	// Status is a short count or state the page already knows ("11 on"),
	// "" for none.
	Status string
	// Words are what else the filter finds it by; never drawn.
	Words string
	// Current marks the page the reader is on (aria-current="page").
	Current bool
}

// SettingsSection is a heading and its tiles.
type SettingsSection struct {
	Heading string
	Tiles   []SettingsTile
}

// tileOf is p as a tile.
func tileOf(p SettingsPage) SettingsTile {
	return SettingsTile{ID: p.ID, Href: p.Href, Icon: p.Icon, Title: p.Title, Description: p.Description, Words: p.Words}
}

// SettingsSectionsFor is the tile sections viewer feat is offered, in order,
// restricted to the sections named (none: every section); status adds a tile's
// count or state by its id; current is the href of the page being shown.
func SettingsSectionsFor(feat Features, status map[string]string, current string, sections ...string) []SettingsSection {
	want := func(s string) bool {
		if len(sections) == 0 {
			return true
		}
		for _, x := range sections {
			if x == s {
				return true
			}
		}
		return false
	}
	var out []SettingsSection
	for _, p := range SettingsFor(feat) {
		if p.Card || !want(p.Section) {
			continue
		}
		t := tileOf(p)
		t.Status = status[p.ID]
		t.Current = current != "" && p.Href == current
		if n := len(out); n > 0 && out[n-1].Heading == p.Section {
			out[n-1].Tiles = append(out[n-1].Tiles, t)
		} else {
			out = append(out, SettingsSection{Heading: p.Section, Tiles: []SettingsTile{t}})
		}
	}
	return out
}

// TeamSettingsTiles is team's settings tiles (its manager's page), hrefs filled.
func TeamSettingsTiles(team string) SettingsSection {
	s := SettingsSection{Heading: SettingsSectionTeam}
	for _, p := range settingsRegistry {
		if p.Audience == SettingsTeamManager {
			t := tileOf(p)
			t.Href = strings.ReplaceAll(t.Href, "{team}", team)
			s.Tiles = append(s.Tiles, t)
		}
	}
	return s
}

// IconSVG is ui kit icon name, inline (the sprite's drawing, so no request
// and no <use> lookup), in class. Decoration: aria-hidden.
func IconSVG(name, class string) g.Node {
	return g.Raw(`<svg class="mu-icon ` + class + `" viewBox="0 0 24 24" aria-hidden="true" focusable="false">` + uikit.Icons[name] + `</svg>`)
}

// SettingsTileClass is a tile's box: a whole-card link, at least 44px (it is
// far taller), the card's colours, the press motion (transform only, the
// motion tokens, so reduced motion stills it).
const SettingsTileClass = "press flex h-full min-h-[44px] min-w-0 items-start gap-3 rounded-xl border border-line px-4 py-3 text-left ring-1 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"

// The tile's colours: a resting tile, and the page being shown.
const (
	settingsTileRest    = " bg-s1/70 ring-line hover:bg-s2"
	settingsTileCurrent = " bg-accent/10 ring-accent/40"
)

// SettingsTileGridClass is a section's tiles: one column on a phone, a grid
// wider.
const SettingsTileGridClass = "grid gap-3 sm:grid-cols-2 xl:grid-cols-3 min-[2560px]:grid-cols-4"

// SettingsTileNode is the ONE tile component: a whole-card link with an icon,
// its title, a one-line description and, when known, a count or state. Its
// accessible name is the title alone (aria-labelledby); the description and
// state are its description (aria-describedby).
func SettingsTileNode(t SettingsTile) g.Node {
	tid, did := t.ID+"-title", t.ID+"-desc"
	cls := SettingsTileClass + settingsTileRest
	if t.Current {
		cls = SettingsTileClass + settingsTileCurrent
	}
	return Li(
		Class("min-w-0"),
		g.Attr("data-settings-tile", ""),
		g.Attr("data-settings-words", strings.TrimSpace(t.Title+" "+t.Description+" "+t.Words)),
		A(
			ID(t.ID), Href(t.Href),
			g.Attr("data-tile", ""),
			g.Attr("aria-labelledby", tid),
			g.Attr("aria-describedby", did),
			g.If(t.Current, g.Attr("aria-current", "page")),
			Class(cls),
			Span(Class("mt-0.5 inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-s2 text-accent"), IconSVG(t.Icon, "h-5 w-5")),
			Span(Class("flex min-w-0 flex-1 flex-col"),
				Span(ID(tid), Class("text-sm font-semibold text-fg"), g.Text(t.Title)),
				Span(ID(did), Class("text-sm text-fg2"),
					g.Text(t.Description),
					g.If(t.Status != "", Span(Class("mt-1 block text-xs font-medium text-muted"), g.Attr("data-tile-status", ""), g.Text(t.Status))),
				),
			),
		),
	)
}

// SettingsSectionNode is one section: its heading and its tiles' grid.
func SettingsSectionNode(s SettingsSection) g.Node {
	if len(s.Tiles) == 0 {
		return nil
	}
	return Section(
		g.Attr("data-settings-section", ""),
		Class("flex min-w-0 flex-col gap-2"),
		H2(Class("text-xs font-medium uppercase tracking-wide text-muted"), g.Text(s.Heading)),
		Ul(Class(SettingsTileGridClass), g.Attr("role", "list"), g.Map(s.Tiles, SettingsTileNode)),
	)
}

// SettingsSectionsHTML is sections as markup, for internal/api's pages.
func SettingsSectionsHTML(ss []SettingsSection) string {
	var b strings.Builder
	for _, s := range ss {
		b.WriteString(nodeHTML(SettingsSectionNode(s)))
	}
	return b.String()
}

// The filter's ids.
const (
	SettingsFilterInputID = "settings-filter"
	SettingsFilterEmptyID = "settings-filter-empty"
	SettingsFilterCountID = "settings-filter-count"
)

// SettingsFilterHTML is the filter box at the top of a settings page: it
// narrows the page's tiles ([data-settings-tile]) and its cards (every child
// of a [data-settings-cards] grid) as it is typed, with no page load, inside
// the nearest [data-settings-scope]. "No settings match" when nothing does;
// Escape clears it; the count is announced politely.
//
// 🔴 IT WORKS WITH SCRIPT OFF BY NOT BEING THERE: the box is drawn hidden and
// the script shows it, so a page with no script shows every tile and card and
// no control that does nothing.
func SettingsFilterHTML() string {
	return `<div data-settings-filter hidden class="` + NavSpanAllClass + `">
<label for="` + SettingsFilterInputID + `" class="sr-only">Filter settings</label>
<div class="flex w-full max-w-[70ch] items-center gap-2 rounded-md bg-bg px-3 text-muted ring-1 ring-inset ring-edge focus-within:ring-2 focus-within:ring-focus">` +
		nodeHTML(IconSVG("search", "h-4 w-4")) + `
<input id="` + SettingsFilterInputID + `" type="search" autocomplete="off" spellcheck="false" enterkeyhint="search" placeholder="Filter settings" aria-describedby="` + SettingsFilterCountID + `" class="min-h-[44px] min-w-0 flex-1 bg-transparent text-base text-fg outline-none placeholder:text-muted">
</div>
<p id="` + SettingsFilterCountID + `" class="sr-only" aria-live="polite" aria-atomic="true"></p>
<p id="` + SettingsFilterEmptyID + `" data-settings-out class="mt-3 text-sm text-fg2">No settings match.</p>
</div>
<script>` + settingsFilterJS + `</script>`
}

// settingsFilterJS runs the filter (SettingsFilterHTML). A query matches an
// item when every word of it starts a word of the item's text (a tile's
// data-settings-words, a card's own text). A section whose tiles are all
// filtered out goes too. data-settings-out hides (input.css), so a utility
// class's display cannot win over it.
const settingsFilterJS = `(function(){
  var box = document.getElementById('` + SettingsFilterInputID + `');
  if (!box || box.dataset.bound) return;
  box.dataset.bound = '1';
  var wrap = box.closest('[data-settings-filter]'), scope = box.closest('[data-settings-scope]') || document;
  var empty = document.getElementById('` + SettingsFilterEmptyID + `'), count = document.getElementById('` + SettingsFilterCountID + `');
  wrap.hidden = false;
  function words(s) { return String(s || '').toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean); }
  function hits(text, qs) {
    var ws = words(text);
    return qs.every(function (q) { return ws.some(function (w) { return w.indexOf(q) === 0; }); });
  }
  function out(el, gone) { if (gone) el.setAttribute('data-settings-out', ''); else el.removeAttribute('data-settings-out'); }
  var timer = 0;
  function apply() {
    var qs = words(box.value), shown = 0;
    scope.querySelectorAll('[data-settings-tile]').forEach(function (t) {
      var ok = !qs.length || hits(t.getAttribute('data-settings-words'), qs);
      out(t, !ok); if (ok) shown++;
    });
    scope.querySelectorAll('[data-settings-section]').forEach(function (s) {
      out(s, !s.querySelector('[data-settings-tile]:not([data-settings-out])'));
    });
    scope.querySelectorAll('[data-settings-cards] > *').forEach(function (c) {
      var ok = !qs.length || hits(c.textContent, qs);
      out(c, !ok); if (ok) shown++;
    });
    out(empty, !qs.length || shown > 0);
    clearTimeout(timer);
    timer = setTimeout(function () {
      count.textContent = !qs.length ? '' : shown === 0 ? 'No settings match' : shown === 1 ? '1 setting matches' : shown + ' settings match';
    }, 400);
  }
  box.addEventListener('input', apply);
  box.addEventListener('keydown', function (e) {
    if (e.key === 'Escape' && box.value) { e.preventDefault(); box.value = ''; apply(); }
  });
})();`
