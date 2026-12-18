package ui

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	g "maragu.dev/gomponents"

	"github.com/ZacxDev/muster/web"
)

// navInPlaceWiring is the exact set of attributes a row the router opens in
// place carries, in its order (navInPlaceRowAttrs).
const navInPlaceWiring = ` data-nav-inplace="" hx-push-url="true" hx-params="none"`

// navOpenTag is the opening tag of the row whose href is href.
func navOpenTag(t *testing.T, html, href string) string {
	t.Helper()
	for _, tag := range regexp.MustCompile(`<a [^>]*>`).FindAllString(html, -1) {
		if strings.Contains(tag, ` href="`+strings.ReplaceAll(href, "&", "&amp;")+`"`) {
			return tag
		}
	}
	t.Fatalf("no row opens %q", href)
	return ""
}

// TestASidebarRowOpensInPlaceOnlyWhereTheRouterCan: an agent's row and a
// Claude window's row (its Rendered view) carry the in-place wiring; a shell
// window's row (its terminal) does not. Every row stays a plain link htmx's
// boost leaves alone, so without script it is the real load it was.
func TestASidebarRowOpensInPlaceOnlyWhereTheRouterCan(t *testing.T) {
	html := renderString(t, NavAgentsList(navAgentFixture(), navMirrorFixture(), "", navNow))
	cases := map[string]bool{
		"/agents/asker": true,
		"/mirror/view?host=laptop&session=s-fresh&window=%408":       true,
		"/mirror/terminal?host=laptop&session=s-unknown&window=%407": false,
		"/mirror/view?host=laptop&session=s-prompt&window=%409":      true,
		"/agents/chief-a": true,
	}
	for href, want := range cases {
		tag := navOpenTag(t, html, href)
		if !strings.Contains(tag, ` hx-boost="false"`) {
			t.Errorf("%s: not a plain link (hx-boost=false): %s", href, tag)
		}
		if got := strings.Contains(tag, navInPlaceWiring); got != want {
			t.Errorf("%s: in place = %v, want %v: %s", href, got, want, tag)
		}
		if !want && strings.Contains(tag, NavInPlaceAttr) {
			t.Errorf("%s: carries part of the wiring: %s", href, tag)
		}
	}
}

// TestARunningOfficersRowOpensItsSessionInPlace: a running officer's row
// opens its instance's page in place; an asleep one's officer page (a
// server-authored document, not in-place capable) is a real load.
func TestARunningOfficersRowOpensItsSessionInPlace(t *testing.T) {
	list, offs := navOfficerFixture()
	root, _ := navOfficersRender(t, list, offs, "")
	_, by := navOfficerRows(root)
	for k, want := range map[string]bool{navOffDocs: true, navOffAudit: true, navOffWeb: false, navOffOps: false} {
		a := navOfficerRowOf(t, by, k)
		_, got := ccAttr(a, NavInPlaceAttr)
		href, _ := ccAttr(a, "href")
		if got != want {
			t.Errorf("%s (%s): in place = %v, want %v", k, href, got, want)
		}
		if push, _ := ccAttr(a, "hx-push-url"); want && push != "true" {
			t.Errorf("%s: hx-push-url %q, want true", k, push)
		}
		if b, _ := ccAttr(a, "hx-boost"); b != "false" {
			t.Errorf("%s: hx-boost %q, want false", k, b)
		}
	}
}

// TestOnlyAnAgentsPageOrARenderedViewIsInPlace pins navInPlaceHref at its
// edges: the agent's page with and without its session, not its terminal,
// not the retired list, not a window's terminal.
func TestOnlyAnAgentsPageOrARenderedViewIsInPlace(t *testing.T) {
	for href, want := range map[string]bool{
		"/agents/keen-wren":                         true,
		"/agents/keen-wren?session=3&from=list":     true,
		"/agents/keen-wren#session-moment":          true,
		"/agents/keen-wren/terminal":                false,
		"/agents":                                   false,
		"/agents/":                                  false,
		"/mirror/view?host=h&session=s&window=%401": true,
		"/mirror/terminal?host=h&session=s":         false,
		"/officers/scout:docs":                      false,
		"/tasks":                                    false,
	} {
		if got := navInPlaceHref(href); got != want {
			t.Errorf("navInPlaceHref(%q) = %v, want %v", href, got, want)
		}
	}
}

// navHead is a document's head: every script and stylesheet URL it names.
func navHead(t *testing.T, doc string) []string {
	t.Helper()
	i := strings.Index(doc, "</head>")
	if i < 0 {
		t.Fatal("no </head>")
	}
	var out []string
	for _, m := range regexp.MustCompile(`<(?:script[^>]*\ssrc|link[^>]*rel="stylesheet"[^>]*\shref)="([^"]+)"`).FindAllStringSubmatch(doc[:i], -1) {
		out = append(out, m[1])
	}
	slices.Sort(out)
	return out
}

// TestTheInPlaceDestinationsNeedNoAssetTheOtherLacks: the router leaves a
// page by a real load when the incoming head names an asset this document
// has not loaded (nav_inplace.go's sameAssets). So the two destinations — an
// agent's page and a window's Rendered view — name the same head assets, and
// the shell (the other page with a rail a row is tapped on) names all of
// them: otherwise every hop between them would quietly be a full reload.
func TestTheInPlaceDestinationsNeedNoAssetTheOtherLacks(t *testing.T) {
	f := Features{}
	agent := navHead(t, renderRaw(t, g.NodeFunc(func(w io.Writer) error { return RenderAgentDetail(w, sampleAgentDetailView(), f) })))
	view := navHead(t, renderRaw(t, MirrorViewPage(MirrorViewView{Host: "h", Session: "s", Interactive: true, Nav: NavChrome{Feat: f}})))
	shell := navHead(t, renderRaw(t, Page("tasks", f)))
	if len(agent) < 3 {
		t.Fatalf("CONTROL: the agent page's head names %v", agent)
	}
	if !slices.Equal(agent, view) {
		t.Errorf("an agent's page and a Rendered view name different head assets:\n agent %v\n view  %v", agent, view)
	}
	for _, a := range agent {
		if !slices.Contains(shell, a) {
			t.Errorf("the shell's head lacks %s, which an agent's page names", a)
		}
	}
}

// TestTheRenderedViewIsAnInPlacePage: its <body> says it can be left and
// entered in place, its conversation keeps it out of htmx's history cache,
// and the router's script comes before every page-scoped script it records.
func TestTheRenderedViewIsAnInPlacePage(t *testing.T) {
	doc := renderRaw(t, MirrorViewPage(MirrorViewView{Host: "h", Session: "s", Interactive: true}))
	body := regexp.MustCompile(`<body[^>]*>`).FindString(doc)
	if !strings.Contains(body, ` `+NavInPlacePageAttr+`=""`) {
		t.Errorf("the view's <body> is not marked in-place capable: %s", body)
	}
	if strings.Contains(body, "hx-boost") {
		t.Errorf("the view's <body> is boosted: %s", body)
	}
	if !regexp.MustCompile(`<main id="mv-log" data-hx-history="false"`).MatchString(doc) {
		t.Error("#mv-log does not keep the view out of htmx's history cache")
	}
	router := strings.Index(doc, `src="`+web.Asset(navInPlaceSrc)+`"`)
	first := strings.Index(doc, PageScopedAttr+`=""`)
	if router < 0 || first < 0 || router > first {
		t.Errorf("the router's script (at %d) must precede the first page-scoped script (at %d)", router, first)
	}
}

// navScopedLedger is every page-scoped script on a Rendered view, each by a
// line only it carries. 🔴 THE SET, BOTH WAYS: a script added to the page
// unguarded and untagged leaks a listener per in-place visit; a script with a
// once-per-window guard tagged would lose its bindings on the first leave and
// never make them again. Either change fails here and must be decided.
var navScopedLedger = []string{
	"var btn = document.getElementById('mv-text');",       // composerRevealScript
	"window.musterRank is EVERY search picker",            // composerMenuScript
	"var cb = document.getElementById('mv-to-chief');",    // viewChiefScript
	"box.removeAttribute('data-compose-pending",           // composerPinScript
	"function mpkB64ToBuf(s)",                             // stepUpScript
	"var src = log.getAttribute('data-subagent-src');",    // subagentCardScript
	"var region = document.getElementById('mv-asks');",    // askScript
	"var box = document.getElementById('mv-succession');", // successionScript
	"var send = document.getElementById('mv-send');",      // mirrorComposerScript
	"window.__musterRestoreParts",                         // mirrorViewScript
}

func TestTheRenderedViewsPageScriptsAreScoped(t *testing.T) {
	doc := renderString(t, MirrorViewPage(MirrorViewView{Host: "h", Session: "s", Interactive: true, Chief: true, Upload: UploadPath,
		Succession: &SuccessionView{}}))
	var scoped []string
	for _, m := range regexp.MustCompile(`(?s)<script([^>]*)>(.*?)</script>`).FindAllStringSubmatch(doc, -1) {
		if strings.Contains(m[1], PageScopedAttr) {
			scoped = append(scoped, m[2])
		}
	}
	if len(scoped) != len(navScopedLedger) {
		t.Errorf("%d page-scoped scripts on the view, the ledger names %d", len(scoped), len(navScopedLedger))
	}
	for _, line := range navScopedLedger {
		n := 0
		for _, s := range scoped {
			if strings.Contains(s, line) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d page-scoped scripts carry %q, want exactly 1", n, line)
		}
	}
}

// TestTheNavInPlaceScriptFixtureIsCurrent: e2e/testdata/nav-inplace.js is the
// script the pages load, byte for byte, so e2e/nav-inplace.test.mjs tests it.
func TestTheNavInPlaceScriptFixtureIsCurrent(t *testing.T) {
	got, err := fs.ReadFile(web.Files, strings.TrimPrefix(navInPlaceSrc, "/"))
	if err != nil || !strings.Contains(string(got), "__musterPage") {
		t.Fatalf("CONTROL: %s is not the in-place script (%v)", navInPlaceSrc, err)
	}
	path := filepath.Join("..", "..", "e2e", "testdata", "nav-inplace.js")
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != string(got) {
		t.Errorf("%s is not the current in-place script (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/ui -run TestTheNavInPlaceScriptFixtureIsCurrent", path, err)
	}
}
