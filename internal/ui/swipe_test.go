package ui

import (
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/web"
)

// touchListenerBodies returns the source of every document-level touch
// listener appScript registers, keyed by the event name.
//
// ⚠ A TEXT EXTRACT: from the `addEventListener('touch…'` to the `{ passive:
// true });` that closes it. Every touch listener in appScript is registered
// that way; one that is not is MISSED here, which the positive controls below
// turn into a failure rather than a silent pass.
func touchListenerBodies(t *testing.T, js string) map[string]string {
	t.Helper()
	out := map[string]string{}
	rest := js
	for {
		i := strings.Index(rest, "document.addEventListener('touch")
		if i < 0 {
			return out
		}
		rest = rest[i:]
		nameEnd := strings.Index(rest[len("document.addEventListener('"):], "'")
		name := rest[len("document.addEventListener('") : len("document.addEventListener('")+nameEnd]
		end := strings.Index(rest, "{ passive: true });")
		if end < 0 {
			t.Fatalf("the %s listener has no `{ passive: true });` terminator — the extract cannot find its end", name)
		}
		out[name] += rest[:end]
		rest = rest[end:]
	}
}

// addListenerRE is every `.addEventListener(` call, whatever its receiver.
var addListenerRE = regexp.MustCompile(`\.addEventListener\(\s*`)

// onGestureRE is a gesture handler set as a property (`x.ontouchend = …`,
// `x.onpointerup = …`), which addEventListener's ledger would not see.
var onGestureRE = regexp.MustCompile(`\.on(touch|pointer)\w*\s*=[^=]`)

// gestureListeners is every touch* and pointer* listener in js (comments
// already stripped), keyed "<receiver>.<event>", each mapped to the source of
// its whole addEventListener(…) call. What it covers, exactly:
//
//   - every `.addEventListener(` call, on ANY receiver: an identifier receiver
//     is keyed by that identifier (document, list); any other receiver — a
//     call, an index, `x.querySelector(…)` — is keyed "(expr)";
//   - an event name written as a string literal in single or double quotes:
//     one starting "touch" or "pointer" is a ledger key;
//   - an event name that is the parameter of an enclosing
//     `[<literals>].forEach(function (<p>) {` (within 300 bytes before the
//     call) is each of those literals, and each is a key as above;
//   - any other event name that is NOT a literal (a variable, a call, a
//     concatenation) FAILS the test: a computed name could be any gesture;
//   - a gesture handler set as a property, `.on(touch|pointer)…=`, FAILS it.
//
// ⚠ NOT COVERED: a listener registered with no `.addEventListener(` text at
// all (a call through a stored reference to the function, `el['addEventListener']`,
// a template-literal event name), and a gesture library's own API.
func gestureListeners(t *testing.T, js string) map[string]string {
	t.Helper()
	if m := onGestureRE.FindString(js); m != "" {
		t.Errorf("a gesture handler is set as a property (%q): the ledger below cannot see one", m)
	}
	out := map[string]string{}
	for _, m := range addListenerRE.FindAllStringIndex(js, -1) {
		at := m[1]
		var names []string
		if at < len(js) && (js[at] == '\'' || js[at] == '"') {
			close := strings.IndexByte(js[at+1:], js[at])
			if close < 0 {
				t.Fatalf("an unterminated event name at %d", at)
			}
			names = []string{js[at+1 : at+1+close]}
		} else if ns, ok := forEachNames(js, m[0], at); ok {
			names = ns
		} else {
			ctx := js[m[0]:min(len(js), m[0]+60)]
			t.Errorf("an addEventListener with a computed event name (%q): it could register any gesture, and the ledger cannot name it", ctx)
			continue
		}
		recv := "(expr)"
		if i := m[0]; i > 0 && isIdentByte(js[i-1]) {
			j := i
			for j > 0 && isIdentByte(js[j-1]) {
				j--
			}
			recv = js[j:i]
		}
		body := js[m[0]:callEnd(t, js, m[0]+len(".addEventListener"))]
		for _, name := range names {
			if strings.HasPrefix(name, "touch") || strings.HasPrefix(name, "pointer") {
				out[recv+"."+name] += body
			}
		}
	}
	return out
}

// forEachRE is `[<string literals>].forEach(function (<param>) {`.
var forEachRE = regexp.MustCompile(`\[((?:\s*(?:'[^']*'|"[^"]*")\s*,?)+)\]\.forEach\(function\s*\((\w+)\)\s*\{`)

var literalRE = regexp.MustCompile(`'([^']*)'|"([^"]*)"`)

// forEachNames: the call at callAt names its event by an identifier at arg;
// when that identifier is the parameter of the nearest enclosing forEach over
// string literals (within 300 bytes before the call), those literals.
func forEachNames(js string, callAt, arg int) ([]string, bool) {
	id := arg
	for id < len(js) && isIdentByte(js[id]) {
		id++
	}
	if id == arg {
		return nil, false
	}
	param := js[arg:id]
	from := max(0, callAt-300)
	ms := forEachRE.FindAllStringSubmatch(js[from:callAt], -1)
	if len(ms) == 0 || ms[len(ms)-1][2] != param {
		return nil, false
	}
	var out []string
	for _, l := range literalRE.FindAllStringSubmatch(ms[len(ms)-1][1], -1) {
		out = append(out, l[1]+l[2])
	}
	return out, true
}

func isIdentByte(b byte) bool {
	return b == '_' || b == '$' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// callEnd is the index just past the `)` that closes the call whose `(` is at
// open, string literals skipped (comments are stripped already).
func callEnd(t *testing.T, js string, open int) int {
	t.Helper()
	depth := 0
	for i := open; i < len(js); i++ {
		switch c := js[i]; c {
		case '\'', '"', '`':
			for i++; i < len(js) && js[i] != c; i++ {
				if js[i] == '\\' {
					i++
				}
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	t.Fatalf("the addEventListener call at %d never closes", open)
	return len(js)
}

// TestNoTabSwitchSwipe pins the removal of the tab-switch swipe AND the survival
// of the sidebar's edge-swipe, in the one script both lived in.
//
// 🔴 NARROWED, NOT LIFTED: the switcher dock's own tabs DO change by a swipe
// (switcher_dock.go), and only there. So the ledger below lists EVERY touch
// and pointer listener appScript registers, on any receiver (gestureListeners),
// and fails when the set grows or
// shrinks: the sidebar's two on document, the dock's three on its list (the
// tabpanel inside the modal dialog, marked data-own-swipe), and the scroll
// restore's stop-on-operator-input on window (touchstart and pointerdown, from
// a forEach, components.go: it stops a restore, it is no swipe), and the
// relative times' press and hold on document (relative_when.go: a finger held
// on a time shows its exact time; it is no swipe either). None of them names
// the page's tab router. A swipe bound anywhere else — a tabpanel, the
// document, the recents strip — is a new key here, and red.
//
// 🔴 THE TWO HALVES ARE ONE TEST ON PURPOSE. Deleting the touch block wholesale
// would satisfy "no tab switch on swipe" while taking the sidebar gesture with
// it; keeping the block untouched would keep the sidebar and the bug. Each half
// alone is walkable by the other mistake.
//
// The behaviour is pinned in the browser too (recent-agents.spec.ts): a sideways
// swipe on the recents strip leaves the tab alone, and an edge-swipe still opens
// the sidebar.
func TestNoTabSwitchSwipe(t *testing.T) {
	forEachFeatureShape(t, func(t *testing.T, shape string, feat Features) {
		js := mustStripJSComments(t, jsSource(t, appScript(feat)))
		bodies := touchListenerBodies(t, js)

		// THE LEDGER: every touch and pointer listener in the script, by
		// receiver (gestureListeners says exactly what it can see).
		all := gestureListeners(t, js)
		var keys []string
		for k := range all {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if got, want := strings.Join(keys, " "), "document.pointercancel document.pointerdown document.pointermove document.pointerup document.touchend document.touchstart list.touchcancel list.touchend list.touchstart window.pointerdown window.touchstart"; got != want {
			t.Errorf("%s: appScript's touch listeners = %q\nwant %q (the sidebar's on document, the page Share button's address fetch on document's pointerdown (page_card.go, pageShareJS: no gesture, it only fetches), the relative times' press and hold on document's pointerdown, pointermove, pointerup and pointercancel (relative_when.go: a finger held on a time shows its exact time; no swipe, no navigation), the dock's on its list, the scroll restore's stop-on-input on window, nothing else)", shape, got, want)
		}
		for k, body := range all {
			if strings.HasPrefix(k, "list.") && strings.Contains(body, "document.") {
				t.Errorf("%s: the dock's %s listener reaches the document:\n%s", shape, k, body)
			}
			// The dock's bodies join the removal check below: none may reach
			// the page's tab router either.
			if strings.HasPrefix(k, "list.") {
				bodies["dock "+k] = body
			}
			// Every ledger body joins the removal check below.
			bodies["ledger "+k] = body
		}

		// POSITIVE CONTROLS: both listeners were found and carry real code.
		for _, ev := range []string{"touchstart", "touchend"} {
			if len(bodies[ev]) < 40 {
				t.Fatalf("%s: no %s listener extracted (%q) — nothing below is a claim about the gesture code",
					shape, ev, bodies[ev])
			}
		}

		// THE REMOVAL. No touch listener reaches the tab router, and nothing arms on
		// a tabpanel.
		for ev, body := range bodies {
			for _, gone := range []string{"switchTab", "TABS", "tabFromPath", "PANEL_SELECTOR", "tabpanel", "#panel-"} {
				if strings.Contains(body, gone) {
					t.Errorf("%s: the %s listener still names %q — a horizontal swipe can switch the tab "+
						"again (swiping the recent-agents strip switched the parent tab)", shape, ev, gone)
				}
			}
		}
		if strings.Contains(js, "PANEL_SELECTOR") {
			t.Errorf("%s: appScript still emits PANEL_SELECTOR, whose only consumer was the tab-switch swipe", shape)
		}

		// THE SURVIVOR. The sidebar's edge-swipe arms at the edge and opens/closes.
		if !strings.Contains(bodies["touchstart"], "ownsSideways(t)") || !strings.Contains(js, "data-own-swipe") {
			t.Errorf("%s: the edge-swipe no longer stands down for a touch that began on something that "+
				"swipes sideways itself (the recent-agents strip starts inside the edge zone)", shape)
		}
		if !strings.Contains(bodies["touchstart"], "SB_EDGE") {
			t.Errorf("%s: touchstart no longer arms the sidebar's open gesture at the left edge (SB_EDGE)", shape)
		}
		for _, want := range []string{"setOpen(true)", "setOpen(false)"} {
			if !strings.Contains(bodies["touchend"], want) {
				t.Errorf("%s: touchend no longer calls %s — the mobile sidebar's swipe is gone", shape, want)
			}
		}
	})
}

// jsBlock is the `{ … }` block that follows the first `marker` in js, braces
// balanced and string literals skipped (comments are stripped already), its
// whitespace collapsed to single spaces. "" when marker or its block is
// missing.
func jsBlock(js, marker string) string {
	at := strings.Index(js, marker)
	if at < 0 {
		return ""
	}
	open := strings.IndexByte(js[at:], '{')
	if open < 0 {
		return ""
	}
	open += at
	depth := 0
	for i := open; i < len(js); i++ {
		switch c := js[i]; c {
		case '\'', '"', '`':
			for i++; i < len(js) && js[i] != c; i++ {
				if js[i] == '\\' {
					i++
				}
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return strings.Join(strings.Fields(js[open:i+1]), " ")
			}
		}
	}
	return ""
}

// TestSidebarDrawerOneAnswer: whether the sidebar is a DRAWER (a slide-out that
// opens over the page) is asked in one place, musterNavDrawer, and that answer
// is "the viewport is below lg OR the page keeps the sidebar an overlay at
// every width" (data-overlay: the mirrored views, the terminal, an app's page).
//
// 🔴 A REGRESSION TEST. The edge swipe asked the WIDTH alone (innerWidth <
// 1024), so on a tablet's chat or terminal — a drawer at 1280px, closed — the
// swipe never armed; on a phone it did. setOpen's scroll lock and the Asks
// feed's overlayOpen carried the same width-only copy.
//
// THE LEDGER: the lg width (1024) appears exactly once in appScript and not
// at all in the Asks feed's script; every consumer (the touchstart arm,
// setOpen's scroll lock, musterNavShown, overlayOpen) calls musterNavDrawer.
// A new width-only copy is a second 1024, and red.
//
// And the open swipe's stand-down (ownsSideways): a horizontal scroller owns
// the swipe only while it can still scroll left (scrollLeft > 0); a terminal
// wider than the page sat at scrollLeft 0 and shut the edge swipe off at
// every width. data-own-swipe stays an unconditional opt-out.
//
// The behaviour is pinned in a browser too (sidebar-edge-swipe.spec.ts).
func TestSidebarDrawerOneAnswer(t *testing.T) {
	forEachFeatureShape(t, func(t *testing.T, shape string, feat Features) {
		js := mustStripJSComments(t, jsSource(t, appScript(feat)))
		asks := mustStripJSComments(t, asksFeedJS)

		// THE ANSWER, whole: a reworded predicate is a changed predicate.
		const wantDrawer = "{ var root = document.getElementById('sidebar-root'); if (!root) return false; " +
			"return window.innerWidth < 1024 || 'overlay' in root.dataset; }"
		if got := jsBlock(js, "window.musterNavDrawer = function"); got != wantDrawer {
			t.Errorf("%s: musterNavDrawer =\n%q\nwant\n%q\n(the sidebar is a drawer below lg OR on a data-overlay page)", shape, got, wantDrawer)
		}

		// THE LEDGER of the width rule.
		if n := strings.Count(js, "1024"); n != 1 {
			t.Errorf("%s: appScript names the lg width %d times, want 1 (musterNavDrawer's): a second copy asks the width alone", shape, n)
		}
		if strings.Contains(asks, "1024") {
			t.Errorf("%s: the Asks feed's script names the lg width: its overlayOpen must ask musterNavDrawer", shape)
		}
		if strings.Contains(js, "sbMobile") {
			t.Errorf("%s: appScript still defines sbMobile, the edge swipe's width-only predicate", shape)
		}

		// EVERY CONSUMER asks it.
		bodies := touchListenerBodies(t, js)
		for name, body := range map[string]string{
			"the edge swipe's touchstart": bodies["touchstart"],
			"setOpen's scroll lock":       jsBlock(js, "function setOpen(open)"),
			"musterNavShown":              jsBlock(js, "window.musterNavShown = function"),
			"the Asks feed's overlayOpen": jsBlock(asks, "function overlayOpen()"),
		} {
			if len(body) < 40 {
				t.Errorf("%s: %s was not found (%q): nothing here is a claim about it", shape, name, body)
				continue
			}
			if !strings.Contains(body, "musterNavDrawer()") {
				t.Errorf("%s: %s does not ask musterNavDrawer():\n%s", shape, name, body)
			}
			if strings.Contains(body, "innerWidth") {
				t.Errorf("%s: %s reads the width itself:\n%s", shape, name, body)
			}
		}
		if got := jsBlock(js, "window.musterNavShown = function"); !strings.Contains(got, "return !window.musterNavDrawer();") {
			t.Errorf("%s: musterNavShown no longer says the rail is shown exactly when the sidebar is not a drawer:\n%s", shape, got)
		}
		if got := jsBlock(js, "function setOpen(open)"); !strings.Contains(got, "(open && window.musterNavDrawer()) ? 'hidden' : ''") {
			t.Errorf("%s: setOpen no longer locks the page's scroll exactly while an open drawer covers it:\n%s", shape, got)
		}

		// THE STAND-DOWN, whole.
		const wantOwns = "{ for (var el = t; el && el.nodeType === 1 && el !== document.body; el = el.parentElement) { " +
			"if (el.hasAttribute('data-own-swipe')) return true; " +
			"if (el.scrollWidth > el.clientWidth + 1 && el.scrollLeft > 0) { var ox = getComputedStyle(el).overflowX; " +
			"if (ox === 'auto' || ox === 'scroll') return true; } } return false; }"
		if got := jsBlock(js, "function ownsSideways(t)"); got != wantOwns {
			t.Errorf("%s: ownsSideways =\n%q\nwant\n%q\n(a scroller at scrollLeft 0 cannot take a rightward swipe; data-own-swipe always can)", shape, got, wantOwns)
		}
	})
}

// TestEdgeSwipeStandsDownUnderAModal: the sidebar's open swipe never arms
// while something modal is over the page. musterModalOpen is the one answer
// (an open <dialog>, or a shown aria-modal element), asked by the swipe's
// touchstart and by the Asks feed's overlayOpen; and the image viewer's photo
// strip is marked data-own-swipe.
//
// 🔴 A REGRESSION TEST. Once a sideways scroller at scrollLeft 0 stopped
// owning the open swipe, a left-edge swipe on the image viewer's FIRST image
// (its strip at scrollLeft 0) opened the sidebar BEHIND the modal viewer.
// Either half alone closes that case; both are pinned, because each also
// covers what the other cannot: the modal check covers every dialog, the
// strip's mark covers the strip wherever it is drawn.
//
// The behaviour is pinned in a browser too (sidebar-edge-swipe.spec.ts).
func TestEdgeSwipeStandsDownUnderAModal(t *testing.T) {
	viewerSrc, err := fs.ReadFile(web.Files, strings.TrimPrefix(imageViewerScriptSrc, "/"))
	if err != nil {
		t.Fatalf("reading the image viewer's script: %v", err)
	}
	viewer := mustStripJSComments(t, string(viewerSrc))
	asks := mustStripJSComments(t, asksFeedJS)
	forEachFeatureShape(t, func(t *testing.T, shape string, feat Features) {
		js := mustStripJSComments(t, jsSource(t, appScript(feat)))

		const wantModal = "{ if (document.querySelector('dialog[open]')) return true; " +
			"var m = document.querySelectorAll('[aria-modal=\"true\"]'); " +
			"for (var i = 0; i < m.length; i++) if (m[i].getClientRects().length > 0 && !m[i].closest('[hidden]')) return true; " +
			"return false; }"
		if got := jsBlock(js, "window.musterModalOpen = function"); got != wantModal {
			t.Errorf("%s: musterModalOpen =\n%q\nwant\n%q", shape, got, wantModal)
		}

		// The open swipe arms only with no modal showing.
		start := strings.Join(strings.Fields(touchListenerBodies(t, js)["touchstart"]), " ")
		if !strings.Contains(start, "} else if (x <= SB_EDGE && !window.musterModalOpen() && !ownsSideways(t)) { sbMode = 'open'; }") {
			t.Errorf("%s: the open swipe arms without asking musterModalOpen():\n%s", shape, start)
		}

		// THE LEDGER: the modal test is written once, in appScript.
		if n := strings.Count(js, "dialog[open]") + strings.Count(asks, "dialog[open]"); n != 1 {
			t.Errorf("%s: dialog[open] is written %d times across appScript and the Asks feed, want 1 (musterModalOpen's)", shape, n)
		}
		if got := jsBlock(asks, "function overlayOpen()"); !strings.Contains(got, "if (window.musterModalOpen && musterModalOpen()) return true;") {
			t.Errorf("%s: the Asks feed's overlayOpen does not ask musterModalOpen:\n%s", shape, got)
		}
	})

	// The strip: built as `tr`, the scroll-snap track, and marked at once.
	strip := "var tr = el('div', 'flex:1;min-height:0;display:flex;overflow-x:auto;"
	at := strings.Index(viewer, strip)
	if at < 0 {
		t.Fatalf("the image viewer's strip (%q) was not found: nothing below is a claim about it", strip)
	}
	if next := viewer[at:min(len(viewer), at+400)]; !strings.Contains(next, "tr.setAttribute('data-own-swipe', '');") {
		t.Errorf("the image viewer's strip is not marked data-own-swipe right where it is built:\n%s", next)
	}
}
