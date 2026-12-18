package ui

import (
	"fmt"
	"io"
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
// and its head loads the router.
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
	head := doc[:strings.Index(doc, "</head>")]
	if !strings.Contains(head, `src="`+web.Asset(navInPlaceSrc)+`"`) {
		t.Error("the view's head does not load the router")
	}
}

// navPageScriptLedger is every Rendered-view script that cleans up after
// itself on PageLeaveEvent (pageLeaveJS), each by a line only it carries.
var navPageScriptLedger = []string{
	"var btn = document.getElementById('mv-text');",       // composerRevealScript
	"window.musterRank is EVERY search picker",            // composerMenuScript
	"var more = document.getElementById('mv-send-more');", // sendMenuScript
	"var box = document.getElementById('mv-queue');",      // sendQueueScript
	"var cb = document.getElementById('mv-to-chief');",    // viewChiefScript
	"box.removeAttribute('data-compose-pending",           // composerPinScript
	"function mpkB64ToBuf(s)",                             // stepUpScript
	"var src = log.getAttribute('data-subagent-src');",    // subagentCardScript
	"var region = document.getElementById('mv-asks');",    // askScript
	"var box = document.getElementById('mv-succession');", // successionScript
	"var send = document.getElementById('mv-send');",      // mirrorComposerScript
	"window.__musterRestoreParts",                         // mirrorViewScript
}

// navWindowOnceLedger is every Rendered-view script that binds directly
// because it binds ONCE PER WINDOW (the guard named beside it): what it binds
// is meant to outlive the page, and released on a leave it would never be
// made again.
var navWindowOnceLedger = []string{
	"if (window.__musterNavInPlace) return;",                              // the router itself
	"var firstRun = !window.__cgTaskModalInit;",                           // task modal
	"if (window.musterViews) return;",                                     // view frames
	"window.musterViewStream = window.musterViewStream || (function () {", // the view stream singleton (resets on leave)
	"if (window.musterComposerFit) return;",                               // composer fit
	"if (!window.musterDraft) {",                                          // drafts
	"if (window.__musterAttachRevoke) return;",                            // attachments' revoke
	"if (window.__musterFloatingMenu) return;",                            // floating menus
	"var w = window.__musterAgentTitleFit;",                               // title fit
	"if (window.musterToolGroups) return;",                                // tool groups
	"if (window.muClamp) {",                                               // bubble clamp
	"if (window.musterChatTime) {",                                        // chat time
	"if (window.muTabs) return;",                                          // tabs
	"if (window.muFocusHistory) return;",                                  // focus history
	"if (window.muIndex) return;",                                         // message index
	"if (root.musterChatSearchCore && root.muSearch) return;",             // chat search
	"var APP_TAG = document.currentScript;",                               // app.js (initGlobal, __cgInit)
	"if (window.__musterImageViewer) return;",                             // image viewer
	"P = window.__musterPDF = {",                                          // pdf viewer
	"if (window.__muAskSendGate) return;",                                 // ask send gate
	"if (window.__muAskCard) return;",                                     // ask card
	"if (window.__musterQuickActionsInit) return;",                        // quick actions
	"if (window.__musterPWA) return;",                                     // pwa
	"if (window.__musterSwapInline) return;",                              // swap inline
}

// navBindRe is a binding that outlives the page's elements: a listener on
// window, document, <body> or a visual viewport, an interval, a socket or a
// stream.
var navBindRe = regexp.MustCompile(`(?:\bwindow|\bdocument(?:\.body)?|visualViewport)\.addEventListener\(|\bsetInterval\(|new WebSocket\(|new EventSource\(`)

// navNavigatesRe is a navigation of the window (or the top one).
var navNavigatesRe = regexp.MustCompile(`location\.(?:assign|replace|reload)\(|location\.href\s*=[^=]`)

// navTimeoutBodies is the argument text of every setTimeout( call in js, to
// its matching parenthesis (string-blind: a paren inside a string literal
// can cut it short, never make it miss a call).
func navTimeoutBodies(js string) []string {
	var out []string
	for i := 0; ; {
		k := strings.Index(js[i:], "setTimeout(")
		if k < 0 {
			return out
		}
		start := i + k + len("setTimeout(")
		depth, j := 1, start
		for ; j < len(js) && depth > 0; j++ {
			switch js[j] {
			case '(':
				depth++
			case ')':
				depth--
			}
		}
		out = append(out, js[start:j])
		i = start
	}
}

// navScriptsOf is every script body of doc (static ones expanded).
func navScriptsOf(doc string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`(?s)<script\b[^>]*>(.*?)</script>`).FindAllStringSubmatch(doc, -1) {
		out = append(out, m[1])
	}
	return out
}

// navLeaveViolations is what is wrong with doc's scripts against the two
// ledgers: a script that binds with no cleanup and no once-per-window entry,
// a page script that binds around its cleanup, a ledger entry that matches
// no script or several.
func navLeaveViolations(doc string) []string {
	var bad []string
	pageHits := map[string]int{}
	onceHits := map[string]int{}
	for i, s := range navScriptsOf(doc) {
		page := strings.Contains(s, pageLeaveJS)
		binds := navBindRe.FindAllString(strings.ReplaceAll(s, pageLeaveJS, ""), -1)
		if page && strings.Contains(s, "pageOn(window, 'pagehide',") {
			// A socket or stream of a page script is closed by its own
			// pagehide, which its cleanup runs.
			binds = slices.DeleteFunc(binds, func(b string) bool { return strings.HasPrefix(b, "new ") })
		}
		head := strings.TrimSpace(s)
		if len(head) > 70 {
			head = head[:70]
		}
		if page {
			n := 0
			for _, l := range navPageScriptLedger {
				if strings.Contains(s, l) {
					pageHits[l]++
					n++
				}
			}
			if n != 1 {
				bad = append(bad, fmt.Sprintf("script %d cleans up but matches %d page-script entries: %q", i, n, head))
			}
			if len(binds) > 0 {
				bad = append(bad, fmt.Sprintf("script %d binds around its cleanup (%v): %q", i, binds, head))
			}
			for _, cb := range navTimeoutBodies(s) {
				if navNavigatesRe.MatchString(cb) {
					bad = append(bad, fmt.Sprintf("script %d navigates from a raw setTimeout (use pageLater): %q", i, head))
				}
			}
			continue
		}
		if len(binds) == 0 {
			continue
		}
		n := 0
		for _, l := range navWindowOnceLedger {
			if strings.Contains(s, l) {
				onceHits[l]++
				n++
			}
		}
		if n != 1 {
			bad = append(bad, fmt.Sprintf("script %d binds (%v) with no page-leave cleanup and %d once-per-window entries: %q", i, binds, n, head))
		}
	}
	for _, l := range navPageScriptLedger {
		if pageHits[l] != 1 {
			bad = append(bad, fmt.Sprintf("page-script entry %q matches %d scripts that clean up, want 1", l, pageHits[l]))
		}
	}
	for _, l := range navWindowOnceLedger {
		if onceHits[l] != 1 {
			bad = append(bad, fmt.Sprintf("once-per-window entry %q matches %d binding scripts, want 1", l, onceHits[l]))
		}
	}
	return bad
}

// navLedgerView is the Rendered view with every optional part that carries a
// script: the chief strip, a succession, uploads, a step-up, the send queue.
func navLedgerView(t *testing.T) string {
	return renderString(t, MirrorViewPage(MirrorViewView{Host: "h", Session: "s", Interactive: true, Chief: true, Upload: UploadPath,
		Succession: &SuccessionView{}, StepUp: stepUpFixture(), Queue: &ComposerQueue{Src: "/send-queue?host=h&session=s"}}))
}

// TestEveryRenderedViewScriptThatBindsCleansUp: 🔴 THE SET, BOTH WAYS. Every
// script on a Rendered view that binds past its own elements either undoes it
// on PageLeaveEvent (pageLeaveJS, binding only through it) or is a
// once-per-window script, named. A script added unguarded with no cleanup
// leaks a listener set per in-place visit; a once-per-window script given a
// cleanup would lose its bindings on the first leave for good. Either fails
// here and must be decided.
func TestEveryRenderedViewScriptThatBindsCleansUp(t *testing.T) {
	doc := navLedgerView(t)
	for _, b := range navLeaveViolations(doc) {
		t.Error(b)
	}
	// CONTROLS, on the same page: a page script that forgets its cleanup, and
	// one that binds around it, are both refused.
	forgot := strings.Replace(doc, pageLeaveJS, "", 1)
	if len(navLeaveViolations(forgot)) == 0 {
		t.Error("CONTROL: a page script with its cleanup removed was not refused")
	}
	around := strings.Replace(doc, "pageOn(document, 'visibilitychange', poll);", "document.addEventListener('visibilitychange', poll);", 1)
	if around == doc || len(navLeaveViolations(around)) == 0 {
		t.Error("CONTROL: a page script binding around its cleanup was not refused")
	}
	raw := strings.Replace(doc, "timer = pageLater(function () {", "timer = setTimeout(function () {", 1)
	if raw == doc || len(navLeaveViolations(raw)) == 0 {
		t.Error("CONTROL: a page script navigating from a raw setTimeout was not refused")
	}
}

// TestThePageLeaveFixtureIsCurrent: e2e/testdata/page-leave.js is pageLeaveJS
// byte for byte, so e2e/nav-inplace.test.mjs tests what the pages carry.
func TestThePageLeaveFixtureIsCurrent(t *testing.T) {
	path := filepath.Join("..", "..", "e2e", "testdata", "page-leave.js")
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(pageLeaveJS), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != pageLeaveJS {
		t.Errorf("%s is not the current pageLeaveJS (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/ui -run TestThePageLeaveFixtureIsCurrent", path, err)
	}
}

// navGolden keeps e2e/testdata/<name> equal to got (MUSTER_UPDATE_GOLDEN=1
// writes it), so a node test there tests what the pages carry.
func navGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("..", "..", "e2e", "testdata", name)
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != got {
		t.Errorf("%s is not current (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/ui -run %s", path, err, t.Name())
	}
}

// TestTheInPlaceNodeFixturesAreCurrent: the router and the succession
// script, as the pages carry them, for e2e/nav-inplace.test.mjs.
func TestTheInPlaceNodeFixturesAreCurrent(t *testing.T) {
	navGolden(t, "nav-inplace.js", navInPlaceJS())
	m := regexp.MustCompile(`(?s)<script>(.*)</script>`).FindStringSubmatch(renderString(t, successionScript()))
	if m == nil || !strings.Contains(m[1], "mv-succession") {
		t.Fatal("CONTROL: successionScript did not render")
	}
	navGolden(t, "succession.js", m[1])
}
