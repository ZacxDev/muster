package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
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

// TestASwitcherPillOpensInPlaceAsItsSidebarRowDoes: the session switcher's
// pills (the bar under the composer, and through it the dock's rows, which
// copy the pill's wiring) carry the in-place wiring exactly where a sidebar
// row does — an agent's page and a Rendered view; a terminal does not; the
// page's own pill is no link. Every pill stays a plain link.
func TestASwitcherPillOpensInPlaceAsItsSidebarRowDoes(t *testing.T) {
	list, mirrors := switcherFixture()
	page := renderString(t, switcherBar(NewSwitcher(list, mirrors, nil, SwitcherCurrent{AgentID: 1}), false))
	view := MirrorRef{Host: "tower", Session: "w", Window: "@1"}.ViewPath()
	term := MirrorRef{Host: "tower", Session: "w", Window: "@2"}.TerminalPath()
	cases := map[string]bool{
		"/agents/ag-two":   true,
		"/agents/ag-three": true,
		view:               true,
		term:               false,
	}
	for href, want := range cases {
		tag := navOpenTag(t, page, href)
		if !strings.Contains(tag, ` data-switcher-entry=`) {
			t.Fatalf("%s: CONTROL: not a switcher pill: %s", href, tag)
		}
		if !strings.Contains(tag, ` hx-boost="false"`) {
			t.Errorf("%s: not a plain link (hx-boost=false): %s", href, tag)
		}
		if got := strings.Contains(tag, navInPlaceWiring); got != want {
			t.Errorf("%s: in place = %v, want %v: %s", href, got, want, tag)
		}
		if !want && (strings.Contains(tag, NavInPlaceAttr) || strings.Contains(tag, "hx-push-url")) {
			t.Errorf("%s: carries part of the wiring: %s", href, tag)
		}
	}
	// The page's own pill is a span: nothing to open.
	if regexp.MustCompile(`<span [^>]*data-switcher-current[^>]*` + NavInPlaceAttr).MatchString(page) {
		t.Error("the page's own pill carries the in-place wiring")
	}
	// The dock's row copies the pill's wiring, by the names the server sets,
	// onto every row that is a link (not the page's own, which is a span):
	// the names, and the copy itself in the link branch of rowOf, whole.
	if want := `var IN_PLACE = ["` + NavInPlaceAttr + `","hx-push-url","hx-params"];`; !strings.Contains(dockJS, want) {
		t.Errorf("the dock does not name the pill's wiring %s", want)
	}
	link := regexp.MustCompile(`(?s)if \(cur\) r\.setAttribute\('aria-current', 'page'\);\s*else \{(.*?)\n    \}`).FindStringSubmatch(dockJS)
	if link == nil {
		t.Fatal("CONTROL: no link branch in the dock's rowOf")
	}
	var lines []string
	for _, l := range strings.Split(link[1], "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "//") {
			lines = append(lines, l)
		}
	}
	want := []string{
		"r.setAttribute('href', p.getAttribute('href'));",
		"r.setAttribute('hx-boost', 'false');",
		"IN_PLACE.forEach(function (n) { if (p.hasAttribute(n)) r.setAttribute(n, p.getAttribute(n)); });",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("the dock's link row is drawn\n%q\nwant\n%q", lines, want)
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
	// The table the router's copy (inPlaceHref) is held to as well
	// (e2e/nav-inplace.test.mjs).
	raw, err := os.ReadFile(filepath.Join("..", "..", "e2e", "testdata", "nav-inplace-hrefs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]bool
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 10 {
		t.Fatalf("CONTROL: %d cases", len(cases))
	}
	for href, want := range cases {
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
	"var btn = document.getElementById('mv-text');",          // composerRevealScript
	"window.musterRank is EVERY search picker",               // composerMenuScript
	"var more = document.getElementById('mv-send-more');",    // sendMenuScript
	"var box = document.getElementById('mv-queue');",         // sendQueueScript
	"var cb = document.getElementById('mv-to-chief');",       // viewChiefScript
	"box.removeAttribute('data-compose-pending",              // composerPinScript
	"function mpkB64ToBuf(s)",                                // stepUpScript
	"var src = log.getAttribute('data-subagent-src');",       // subagentCardScript
	"var region = document.getElementById('mv-asks');",       // askScript
	"var box = document.getElementById('mv-succession');",    // successionScript
	"var send = document.getElementById('mv-send');",         // mirrorComposerScript
	"var restorePart = {",                                    // mirrorViewScript
	"its stream closed, its timers cleared",                  // AttentionLiveScript (the asks badge)
	"if (bar) bar.removeAttribute('data-switcher-pending');", // switcherScript
}

// navWindowOnceLedger is every Rendered-view script that binds directly
// because it binds ONCE PER WINDOW (the guard named beside it): what it binds
// is meant to outlive the page, and released on a leave it would never be
// made again.
var navWindowOnceLedger = []string{
	"window.musterStepUpForms = true;",                                    // the step-up forms' ask (StepUpFormScript): delegated on the document, for a managed session's Resume
	"if (window.__musterNavInPlace) return;",                              // the router itself
	"var firstRun = !window.__cgTaskModalInit;",                           // task modal
	"if (window.musterViews) return;",                                     // view frames
	"window.musterViewStream = window.musterViewStream || (function () {", // the view stream singleton (resets on leave)
	"if (window.musterComposerFit) return;",                               // composer fit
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
	"if (window.__musterTabSwipe) return;",                                // tab swipe
	"if (window.__musterPreviewPanel) return;",                            // preview panel
	"if (window.__musterDictate) return;",                                 // dictation
	"if (window.__musterPageErrors) return;",                              // the error log's reporter (page_errors.go)
}

// navBindRe is a binding that outlives the page's elements: a listener on
// window, document, <body> or a visual viewport, an interval, a socket or a
// stream.
var navBindRe = regexp.MustCompile(`(?:\bwindow|\bdocument(?:\.body)?|visualViewport)\.addEventListener\(|matchMedia\([^;\n]{0,80}?\)\.(?:addEventListener|addListener)\(|\bsetInterval\(|new WebSocket\(|new EventSource\(`)

// navNavigatesRe is a navigation of the window (or the top one).
var navNavigatesRe = regexp.MustCompile(`location\.(?:assign|replace|reload)\(|location\.href\s*=[^=]`)

// navTimeoutBodies is the argument text of every setTimeout( call in js.
func navTimeoutBodies(js string) []string { return navCallArgs(js, "setTimeout(") }

// navUnclosedOpens is every socket or stream js opens NOT through pageClose
// (the helper closes what it wraps when the page is left): the text of each
// "new WebSocket(" / "new EventSource(" not immediately inside
// "pageClose(".
func navUnclosedOpens(js string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`new (?:WebSocket|EventSource)\(`).FindAllStringIndex(js, -1) {
		if !strings.HasSuffix(js[:m[0]], "pageClose(") {
			out = append(out, js[m[0]:m[1]])
		}
	}
	return out
}

// navCallArgs is the argument text of every call opened by call (which ends
// in its "(" or starts the arguments) in js, to the matching parenthesis
// (string-blind: a paren inside a string literal can cut it short, never
// make it miss a call).
func navCallArgs(js, call string) []string {
	var out []string
	for i := 0; ; {
		k := strings.Index(js[i:], call)
		if k < 0 {
			return out
		}
		start := i + k + len(call)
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

// navWindowGuardRe opens a once-per-window block: if (!window.X …) {
var navWindowGuardRe = regexp.MustCompile(`if \(!window\.([\w$]+)[^)]*\) \{`)

// navWithoutWindowBlocks is js with every once-per-window block cut out: a
// block opened by "if (!window.X …) {" that itself sets window.X. What it
// binds outlives the page by design (and a page script may hold one: the
// switcher bar's out-of-band and keyboard blocks).
func navWithoutWindowBlocks(js string) string {
	for {
		cut := false
		for _, m := range navWindowGuardRe.FindAllStringSubmatchIndex(js, -1) {
			start, open := m[0], m[1]
			depth, j := 1, open
			for ; j < len(js) && depth > 0; j++ {
				switch js[j] {
				case '{':
					depth++
				case '}':
					depth--
				}
			}
			if strings.Contains(js[open:j], "window."+js[m[2]:m[3]]+" =") {
				js = js[:start] + js[j:]
				cut = true
				break
			}
		}
		if !cut {
			return js
		}
	}
}

// navGuardRe is a once-per-window guard's read: if (window.X …) or
// if (!window.X …).
var navGuardRe = regexp.MustCompile(`if \(!?window\.([\w$]+)`)

// navGuardResets is every script that resets a once-per-window guard — sets
// it false, null, undefined, 0 or ” or deletes it — which would make the
// guarded block bind a second time while the first bindings stay: a guard is
// only "once" if nothing on the page undoes it.
func navGuardResets(scripts []string) []string {
	guards := map[string]bool{}
	for _, s := range scripts {
		for _, m := range navGuardRe.FindAllStringSubmatch(s, -1) {
			guards[m[1]] = true
		}
	}
	var bad []string
	for g := range guards {
		q := regexp.QuoteMeta(g)
		re := regexp.MustCompile(`delete window\.` + q + `\b|window\.` + q + `\s*=\s*(?:false|null|undefined|0|''|"")\s*[;,)}\n]`)
		for i, s := range scripts {
			if m := re.FindString(s); m != "" {
				bad = append(bad, fmt.Sprintf("script %d resets the once-per-window guard window.%s (%q)", i, g, m))
			}
		}
	}
	sort.Strings(bad)
	return bad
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
	seen := map[string]bool{}
	scripts := navScriptsOf(doc)
	bad = append(bad, navGuardResets(scripts)...)
	for i, s := range scripts {
		// A script drawn twice (the tabs' in two places) is one script.
		if seen[s] {
			continue
		}
		seen[s] = true
		page := strings.Contains(s, pageLeaveJS)
		binds := navBindRe.FindAllString(navWithoutWindowBlocks(strings.ReplaceAll(s, pageLeaveJS, "")), -1)
		if page {
			// A page script's sockets and streams are opened through
			// pageClose, which closes each when the page is left: a bare
			// one stays a bind (refused below).
			binds = slices.DeleteFunc(binds, func(b string) bool { return strings.HasPrefix(b, "new ") })
			binds = append(binds, navUnclosedOpens(strings.ReplaceAll(s, pageLeaveJS, ""))...)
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
			bad = append(bad, fmt.Sprintf("once-per-window entry %q matches %d distinct binding scripts, want 1", l, onceHits[l]))
		}
	}
	return bad
}

// navLedgerView is the Rendered view with every optional part that carries a
// script: the chief strip, a succession, uploads, a step-up, the send queue.
func navLedgerView(t *testing.T) string {
	return renderString(t, MirrorViewPage(navLedgerViewView()))
}

// navLedgerViewView is the Rendered view with every part it can draw: each
// field of MirrorViewView set, but those named in navLedgerViewUnset
// (TestTheLedgerViewDrawsEveryPart holds it to that).
func navLedgerViewView() MirrorViewView {
	feat := Features{Connectors: true, Admin: true, Attention: true, Push: true, SnapUser: 7, SnapBuild: "b1"}
	return MirrorViewView{
		Share: "/share", ManagedHref: "/managed", Managed: &ManagedState{ID: 1, Line: "Next check in 1 h", Paused: true}, PlaceAddress: "h · s", DraftUser: 7, AgentSession: "as-1",
		Host: "h", HostIcon: "laptop", Session: "s", Window: "@1", Title: "Work", Label: "mango:1",
		Drift: &SessionDrift{}, Qualifier: "q", Tags: []string{"t"},
		Interactive: true, Agent: "Claude Code", StepUp: stepUpFixture(), Nonce: "0123456789abcdef",
		Dictate: "/dictate", Upload: UploadPath, Queue: &ComposerQueue{Src: "/send-queue?host=h&session=s"},
		FocusHistory: "<li>x</li>", Asks: "2", AsksSrc: "/asks/asker?host=h&session=s", AsksMark: "m1",
		Nav: NavChrome{Feat: feat}, Switcher: &Switcher{}, Suggest: "/suggest", LiveCopy: "/live",
		Note: "a note", Chief: true, Succession: &SuccessionView{}, Predecessor: &SuccessionView{}, End: &EndView{},
		Plugins: &PluginChips{MintPath: "/plugin-handoffs", Host: "h", Session: "s", Window: "@1", Chips: []PluginChip{{ID: 1, Label: "Example"}}},
	}
}

// navLedgerViewUnset is every MirrorViewView field the ledger view leaves at
// its zero, and why: each turns parts of the page OFF (or is a team's or an
// error's variant of the same page), so setting it would draw less, not more.
var navLedgerViewUnset = map[string]string{
	"PlaceAt":         "a place in the order: data, draws no script",
	"SessionName":     "the name's parts: data, draws no script",
	"Owner":           "a team's window: drops the drafts and suggestions",
	"TeamNote":        "a team viewer: disables the composer",
	"ViewOnly":        "a view-only runtime: disables the composer",
	"ViewOnlyWhy":     "ViewOnly's words",
	"ViewOnlySetting": "ViewOnly's setting",
	"Notice":          "a notice line: draws no script",
	"NoticeOK":        "Notice's tone",
	"DictateOff":      "turns dictation off",
	"UploadOff":       "turns uploads off",
	"SuggestPaused":   "pauses suggestions",
	"Offline":         "the host offline: draws less",
}

// TestTheLedgerViewDrawsEveryPart: 🔴 the ledger reads the view with every
// part drawn — a field added to MirrorViewView later is set here, or named
// above with why it is not, so a script it gates cannot be missed (round 2:
// AsksSrc, always set in production, was not set here, and the asks badge's
// stream went unledgered).
func TestTheLedgerViewDrawsEveryPart(t *testing.T) {
	v := reflect.ValueOf(navLedgerViewView())
	ty := v.Type()
	for i := 0; i < ty.NumField(); i++ {
		name := ty.Field(i).Name
		_, unset := navLedgerViewUnset[name]
		if zero := v.Field(i).IsZero(); zero != unset {
			if zero {
				t.Errorf("MirrorViewView.%s is not set by the ledger view, nor named in navLedgerViewUnset", name)
			} else {
				t.Errorf("MirrorViewView.%s is named in navLedgerViewUnset but set", name)
			}
		}
	}
	if !strings.Contains(navLedgerView(t), "'/asks/asker?host=h") && !strings.Contains(navLedgerView(t), `"/asks/asker?host=h`) {
		t.Error("CONTROL: the ledger view does not draw the asks badge's live script")
	}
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
	reset := strings.Replace(doc, "if (window.muTabs) return;", "if (window.muTabs) return;\n  window.__musterNavInPlace = false;", 1)
	if reset == doc || len(navLeaveViolations(reset)) == 0 {
		t.Error("CONTROL: a script resetting a once-per-window guard was not refused")
	}
	dead := strings.Replace(doc, "es = pageClose(new EventSource('/events'));", "es = new EventSource('/events'); if (false) { es.close(); }", 1)
	if dead == doc || len(navLeaveViolations(dead)) == 0 {
		t.Error("CONTROL: a stream opened outside pageClose (closed only in dead code) was not refused")
	}
	media := strings.Replace(doc, "pageOn(window.matchMedia(", "(window.matchMedia(", 1)
	media = strings.Replace(media, "), 'change', syncHandle); } catch", ")).addEventListener('change', syncHandle); } catch", 1)
	if media == doc || len(navLeaveViolations(media)) == 0 {
		t.Error("CONTROL: a page script's bare matchMedia listener was not refused")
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
	v := regexp.MustCompile(`(?s)<script>(.*)</script>`).FindStringSubmatch(renderString(t, viewFrameScript()))
	if v == nil || !strings.Contains(v[1], "dropFrame") {
		t.Fatal("CONTROL: viewFrameScript did not render")
	}
	navGolden(t, "view-frame.js", v[1])
}
