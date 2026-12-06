package api

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
	"golang.org/x/net/html"
)

// --- the settings filter's targets (operator decision: on Account it narrows
// the cards; on the admin and team pages, only the tiles) ----------------------

// filterTargets walks page's <main> and returns the ids of the elements marked
// ui.SettingsCardAttr, every marked element that is not a <section>, every
// <dialog>/<script>/<template> inside a marked one, and whether
// #term-confirm was seen (and where).
type filterWalk struct {
	cards       []string // ids of the marked elements
	notSection  []string // a marked element that is not a <section>
	inCard      []string // a dialog, script or template inside a marked card
	unmarked    []string // a <section> child of the card grid with no mark
	confirm     bool     // #term-confirm is in the page
	confirmCard bool     // #term-confirm is inside a marked card
}

func walkFilterTargets(t *testing.T, page string) filterWalk {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(mainOf(t, page)))
	if err != nil {
		t.Fatal(err)
	}
	var w filterWalk
	var walk func(n *html.Node, inCard bool)
	walk = func(n *html.Node, inCard bool) {
		if n.Type == html.ElementNode {
			id, _ := layoutAttr(n, "id")
			_, marked := layoutAttr(n, ui.SettingsCardAttr)
			if marked {
				w.cards = append(w.cards, id)
				if n.Data != "section" {
					w.notSection = append(w.notSection, n.Data+"#"+id)
				}
			}
			switch n.Data {
			case "dialog", "script", "template":
				if inCard || marked {
					w.inCard = append(w.inCard, n.Data+"#"+id)
				}
			}
			if id == "term-confirm" {
				w.confirm = true
				w.confirmCard = inCard
			}
			if _, grid := layoutAttr(n, "data-settings-cards"); grid {
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.ElementNode && c.Data == "section" {
						if _, ok := layoutAttr(c, ui.SettingsCardAttr); !ok {
							cid, _ := layoutAttr(c, "id")
							w.unmarked = append(w.unmarked, cid)
						}
					}
				}
			}
			inCard = inCard || marked
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inCard)
		}
	}
	walk(doc, false)
	sort.Strings(w.cards)
	return w
}

// TestTheSettingsFilterNeverTargetsADialogOrAScript: the filter narrows only
// elements marked ui.SettingsCardAttr (TestTheFilterNarrowsOnlyMarkedCards
// pins the script). On Account — with the step-up dialog drawn, Devices
// served — every card of its grid is marked, each a <section>, and no dialog,
// script or template is marked or sits inside a marked card: #term-confirm is
// in the page (the control) and outside every card. On an admin page (its
// step-up dialog in the same grid) and a team's page NOTHING is marked: there
// the filter narrows the tiles only. Literal id set.
//
// 🔴 RED at the base: the script hid every child of the card grid — the
// admin page's <dialog id="term-confirm"> and its <script>s with them — and
// Account's dialog sat inside the Devices card.
func TestTheSettingsFilterNeverTargetsADialogOrAScript(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{NotifyPrefs: &memNotifyPrefs{}, Users: stubUsers{}, Devices: &pairCodes{}})
	acct := walkFilterTargets(t, pageAs(t, s.handleAccountPage, "/account", authz.RoleAdmin))
	if got := strings.Join(acct.cards, " "); got != "account-signin chief devices notifications" {
		t.Errorf("Account's marked cards: %q, want account-signin chief devices notifications", got)
	}
	if !acct.confirm {
		t.Fatal("CONTROL: Account (Devices served) draws no #term-confirm — the case is not exercised")
	}
	if acct.confirmCard || len(acct.inCard) > 0 || len(acct.notSection) > 0 || len(acct.unmarked) > 0 {
		t.Errorf("Account: #term-confirm in a card %v; dialogs/scripts in or as a card %v; marked non-sections %v; unmarked cards %v",
			acct.confirmCard, acct.inCard, acct.notSection, acct.unmarked)
	}

	adm := plainAdminServer(t)
	for _, c := range []struct {
		name, page string
		dialog     bool
	}{
		{"admin users", render(t, asAdminOf(), func(w http.ResponseWriter, r *http.Request) { adm.renderAdminUsers(w, r, http.StatusOK, "", "") }), true},
		{"team", render(t, asAdminOf(), func(w http.ResponseWriter, r *http.Request) { adm.renderTeamPage(w, r, 2, http.StatusOK, "") }), false},
	} {
		w := walkFilterTargets(t, c.page)
		if len(w.cards) > 0 {
			t.Errorf("%s: the filter narrows its working cards %v; it narrows the tiles only", c.name, w.cards)
		}
		if c.dialog && !w.confirm {
			t.Errorf("CONTROL: %s draws no #term-confirm", c.name)
		}
		if !strings.Contains(c.page, `data-settings-tile`) {
			t.Errorf("CONTROL: %s has no tiles to filter", c.name)
		}
	}
}

// --- the team page's tiles follow what is served ------------------------------

// teamTileHrefs is the team page's tile hrefs, in order.
func teamTileHrefs(t *testing.T, page string) string {
	t.Helper()
	var out []string
	for _, m := range regexp.MustCompile(`<a id="team-[a-z]+-link" href="([^"]*)" data-tile`).FindAllStringSubmatch(page, -1) {
		out = append(out, m[1])
	}
	return strings.Join(out, " ")
}

// TestTheTeamPageDrawsATileOnlyWhereItsPageOpens: with the officer store and
// the connector store off, a team's page draws no Team officers and no
// Connector requests tile — and their own guards refuse those pages (the
// officers page is the "No such team" 404, the connectors page the "turned
// off" notice); with both on, both tiles are drawn and the guards let the
// pages through. The tile and the guard read ONE predicate each
// (teamOfficersServed, teamConnectorsServed). Literal hrefs.
//
// 🔴 RED at the base: the five tiles were drawn whatever was served.
func TestTheTeamPageDrawsATileOnlyWhereItsPageOpens(t *testing.T) {
	s := plainAdminServer(t)
	page := func() string {
		return render(t, asAdminOf(), func(w http.ResponseWriter, r *http.Request) { s.renderTeamPage(w, r, 2, http.StatusOK, "") })
	}
	ms, err := authz.NewMemberships([]authz.Membership{{Team: 2, Role: authz.TeamManager}})
	if err != nil {
		t.Fatal(err)
	}
	manager := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession, Teams: ms})
	officersGuard := func() int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/teams/2/officers", nil).WithContext(manager)
		req.SetPathValue("id", "2")
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		if _, _, ok := s.teamOfficerRole(rec, req); ok {
			return http.StatusOK
		}
		return rec.Code
	}
	connectorsGuard := func() int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/teams/2/connectors", nil).WithContext(manager)
		s.renderTeamConnectors(rec, req, manager, 2, http.StatusOK, "", "")
		return rec.Code
	}

	s.officerStore, s.ext.Connectors = nil, nil
	if got := teamTileHrefs(t, page()); got != "/teams/2/chief /teams/2/hosts /teams/2/plugins" {
		t.Errorf("officers and connectors off: tiles %q, want chief, hosts, plugins only", got)
	}
	if code := officersGuard(); code != http.StatusNotFound {
		t.Errorf("officers off: the officers page's guard answered %d, want its 404", code)
	}
	if code := connectorsGuard(); code != http.StatusServiceUnavailable {
		t.Errorf("connectors off: the connectors page answered %d, want its turned-off 503", code)
	}

	s.officerStore, s.ext.Connectors = &builtin.Store{}, oneRequestConnectors{}
	if got := teamTileHrefs(t, page()); got != "/teams/2/chief /teams/2/hosts /teams/2/plugins /teams/2/officers /teams/2/connectors" {
		t.Errorf("officers and connectors on: tiles %q, want all five", got)
	}
	if code := officersGuard(); code != http.StatusOK {
		t.Errorf("officers on: the officers page's guard refused a manager (%d)", code)
	}
	if code := connectorsGuard(); code == http.StatusServiceUnavailable {
		t.Error("connectors on: the connectors page still says turned off")
	}
}

// --- a member's and a guest's settings, through the REAL features path --------

// adminOnlySettingHrefs are the settings pages only an admin may open:
// literal, not read from the registry.
var adminOnlySettingHrefs = []string{"/admin/users", "/admin/invites", "/admin/teams", "/admin/apps", "/account/appearance", "/account/hosts"}

// TestAMembersAndAGuestsPagesOfferNoAdminSetting renders real pages through
// writeNavDocument — navFeatures → shellFeatures (the palette) and
// settingsFeatures (Account's tiles) — on a GoTrue server whose admin pages
// are served, for a MEMBER (Account, and a notice page) and a session-share
// GUEST (a notice page): no admin-only settings href is anywhere in them —
// palette, tiles or links. The same pages for an ADMIN hold them (the control,
// through the same path), so the check can see one.
func TestAMembersAndAGuestsPagesOfferNoAdminSetting(t *testing.T) {
	s := plainAdminServer(t)
	// Server appearance is an admin page that needs no account store: served
	// here, so the admin gate itself (not only the account store's) is what
	// keeps it from a member.
	s.ext.Branding = &memBranding{}
	notice := func(w http.ResponseWriter, r *http.Request) {
		s.renderNotice(w, r, http.StatusOK, "Quartz notice", "Nothing here.")
	}
	found := func(page string) []string {
		var out []string
		for _, href := range adminOnlySettingHrefs {
			if strings.Contains(page, `href="`+href+`"`) {
				out = append(out, href)
			}
		}
		return out
	}
	guest := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession, Guest: true})
	adminAcct := render(t, asAdminOf(), s.handleAccountPage)
	if got := found(adminAcct); len(got) < 4 || !strings.Contains(adminAcct, `href="/account/appearance"`) || !strings.Contains(adminAcct, `data-palette-setting="admin-invites-link"`) {
		t.Fatalf("CONTROL: an admin's Account offers %v (palette setting present: %v) — the check cannot see an admin setting",
			got, strings.Contains(adminAcct, `data-palette-setting="admin-invites-link"`))
	}
	for _, c := range []struct{ name, page string }{
		{"a member's Account", render(t, asRole(authz.RoleMember), s.handleAccountPage)},
		{"a member's notice page", render(t, asRole(authz.RoleMember), notice)},
		{"a guest's notice page", render(t, guest, notice)},
	} {
		if !strings.Contains(c.page, "<main") {
			t.Fatalf("%s: no page drawn:\n%.600s", c.name, c.page)
		}
		if got := found(c.page); len(got) > 0 {
			t.Errorf("%s offers the admin-only %v", c.name, got)
		}
	}
	if !strings.Contains(render(t, asRole(authz.RoleMember), notice), `data-palette-setting="account-tokens"`) {
		t.Error("CONTROL: a member's palette has no Access keys setting (the palette is not drawn)")
	}
	if strings.Contains(render(t, guest, notice), `data-palette-setting=`) {
		t.Error("a guest's palette offers a setting")
	}
}

// --- every settings page has its heading ---------------------------------------

// namedTeamsUsers is a users store that names its teams (teamNamer), as
// users.PGStore does.
type namedTeamsUsers struct {
	users.Store
	names map[int64]string
}

func (u namedTeamsUsers) TeamNames(_ context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	for _, id := range ids {
		out[id] = u.names[id]
	}
	return out, nil
}

// TestEverySettingsPageHasItsOneHeading: Account, each admin page and a
// team's page open with ONE <h1> — the page's name, before the filter and the
// tiles — Account's spelling (settingsPageHeading). The cards' own titles are
// <h2>s under it. Literal names.
//
// 🔴 RED at the base: an admin page opened on its tiles, its first card's
// title its only heading; the team page's was "Team members".
func TestEverySettingsPageHasItsOneHeading(t *testing.T) {
	adm := plainAdminServer(t)
	// The team page's server names its team (no other page reads a name).
	named := plainAdminServer(t)
	named.ext.Users = namedTeamsUsers{Store: named.ext.Users, names: map[int64]string{2: "Juniper crew"}}
	h1 := regexp.MustCompile(`<h1[^>]*>([^<]*)</h1>`)
	for _, c := range []struct{ name, page, want string }{
		{"account", pageAs(t, plainAccountServer(t).handleAccountPage, "/account", authz.RoleAdmin), "Account"},
		{"admin users", render(t, asAdminOf(), func(w http.ResponseWriter, r *http.Request) { adm.renderAdminUsers(w, r, http.StatusOK, "", "") }), "Users"},
		{"admin invites", render(t, asAdminOf(), func(w http.ResponseWriter, r *http.Request) { adm.renderAdminInvites(w, r, http.StatusOK, "", "") }), "Invites"},
		{"admin teams", render(t, asAdminOf(), func(w http.ResponseWriter, r *http.Request) { adm.renderAdminTeams(w, r, http.StatusOK, "") }), "Teams"},
		{"team", render(t, asAdminOf(), func(w http.ResponseWriter, r *http.Request) { named.renderTeamPage(w, r, 2, http.StatusOK, "") }), "Juniper crew"},
	} {
		main := mainOf(t, c.page)
		all := h1.FindAllStringSubmatch(main, -1)
		if len(all) != 1 || all[0][1] != c.want {
			t.Errorf("%s: <h1>s %v, want exactly one, %q", c.name, all, c.want)
			continue
		}
		if !strings.Contains(main, `<h1 class="text-balance text-lg font-semibold text-fg">`+c.want+`</h1>`) {
			t.Errorf("%s: its heading is not Account's spelling", c.name)
		}
		if i, j := strings.Index(main, "<h1"), strings.Index(main, `id="settings-filter"`); j < 0 || i > j {
			t.Errorf("%s: the heading is not above the filter", c.name)
		}
	}
}

// TestNoSelectWidensAPageInTheNavigation pins the rule that keeps a long
// <select> option (an email in the admin Teams page's "First manager") from
// scrolling a phone's page sideways — in the source and in the built CSS that
// ships. The browser case at 390 is e2e/tests/responsive-gotrue.spec.ts.
func TestNoSelectWidensAPageInTheNavigation(t *testing.T) {
	src, err := os.ReadFile("../../web/css/input.css")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`\[data-nav-document\] select \{\s*max-width: 100%;\s*\}`).Match(src) {
		t.Error("input.css lost `[data-nav-document] select { max-width: 100% }`")
	}
	built, err := os.ReadFile("../../web/static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(built), `[data-nav-document] select{max-width:100%}`) {
		t.Error("the built app.css lacks the select rule: run make css")
	}
}
