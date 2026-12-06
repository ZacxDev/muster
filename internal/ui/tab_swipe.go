package ui

import (
	"strconv"

	g "maragu.dev/gomponents"
)

// THE TAB SWIPE: a sideways swipe on a swipe area moves its tablist one tab,
// in the swipe's direction. ONE implementation for every swiped tablist — the
// Asks page's feed (asks_drafts.go) and the session panel's Previews | Pages
// (plugin_chip.go) — so the two cannot drift apart.
//
// A swipe area is an element carrying TabSwipeAttr, whose value is the id of
// the tablist it moves (role=tab children, aria-selected on the current one,
// tabs.go's markup). The gesture is locked to an axis after TabSwipeLockPx, so
// a vertical scroll never switches a tab; it is ignored when it starts in a
// field, the Asks page's answer row or media, anything marked data-own-swipe or
// that scrolls sideways itself, the sidebar's open-swipe edge, with text
// selected, or with the page pinch-zoomed. A swipe switches the tab by CLICKING
// it, so whatever a tap on the tab does (tabs.go's select and its stored
// choice, a page's own listeners) a swipe does too.
//
// A frame is its own document: a touch inside one (the panel's preview or
// page) never reaches this one, so the swipe there is the frame's.

// TabSwipeAttr marks a swipe area; its value is its tablist's id.
const TabSwipeAttr = "data-tab-swipe"

// TabSwipeTakesJS is the window function the swipe publishes: (target, x) →
// the swipe area it would take a touch landing there for, or null when it
// stands down (the conditions in the header). The sidebar's close swipe asks
// it (components.go), so the two never disagree about whose a touch is.
const TabSwipeTakesJS = "musterTabSwipeTakes"

// The swipe's thresholds.
const (
	// TabSwipeMinPx is the least horizontal travel that switches a tab (the
	// larger of it and TabSwipeMinFrac of the area's width), and TabSwipeMaxPx
	// the most it ever asks for (TabSwipeMinTravel). The cap is for the wide
	// column: every nav page is wide now (nav_layout.go), so the Asks page's
	// swipe area is ~960px on a laptop and ~2400px on an ultrawide, and an
	// uncapped 18% asked for a 173px and a 430px drag there, where the old
	// 640px column asked for 115px. A phone's area (358px: 64px) is below the
	// cap and unchanged.
	TabSwipeMinPx   = 60
	TabSwipeMinFrac = 0.18
	TabSwipeMaxPx   = 120
	// TabSwipeLockPx is how far a finger moves before the gesture is locked
	// to one axis; TabSwipeRatio how much more sideways than vertical it
	// must be to lock horizontal. A vertical lock never switches a tab.
	TabSwipeLockPx = 10
	TabSwipeRatio  = 1.2
	// TabSwipeEdgePx is the sidebar's open-swipe edge (components.go
	// SB_EDGE): a gesture starting inside it is the sidebar's, never a tab's.
	TabSwipeEdgePx = 28
	// TabSwipeMaxScale: with the page pinch-zoomed past this
	// (visualViewport.scale), a sideways drag is the browser's pan, never a
	// tab swipe.
	TabSwipeMaxScale = 1.01
)

// TabSwipeMinTravel is the horizontal travel, in px, a swipe across an area w
// px wide needs to switch a tab: TabSwipeMinFrac of w, at least TabSwipeMinPx
// and at most TabSwipeMaxPx. The script's minTravel (tabSwipeMinTravelJS) is
// the same formula, written from the same constants.
func TabSwipeMinTravel(w float64) float64 {
	return min(max(TabSwipeMinPx, w*TabSwipeMinFrac), TabSwipeMaxPx)
}

// tabSwipeMinTravelJS is TabSwipeMinTravel in the script.
var tabSwipeMinTravelJS = `function minTravel(w) { return Math.min(Math.max(` + strconv.Itoa(TabSwipeMinPx) + `, w * ` +
	strconv.FormatFloat(TabSwipeMinFrac, 'f', -1, 64) + `), ` + strconv.Itoa(TabSwipeMaxPx) + `); }`

// tabSwipeScriptSrc is the swipe, a static file (static_script.go), bound
// once per window by delegation; tabSwipeJS is its source.
var tabSwipeScriptSrc = staticJS("tab-swipe", tabSwipeJS)

var tabSwipeJS = `(function () {
  if (window.__musterTabSwipe) return;
  window.__musterTabSwipe = true;
  var sw = null;
  function zoomed() { var v = window.visualViewport; return !!(v && v.scale > `+strconv.FormatFloat(TabSwipeMaxScale, 'f', -1, 64)+`); }
  function ownsSideways(t) {
    for (var el = t; el && el.nodeType === 1 && el !== document.body; el = el.parentElement) {
      if (el.hasAttribute('data-own-swipe')) return true;
      if (el.scrollWidth > el.clientWidth + 1) { var ox = getComputedStyle(el).overflowX; if (ox === 'auto' || ox === 'scroll') return true; }
    }
    return false;
  }
  function tabsOf(area) {
    var l = document.getElementById(area.getAttribute('`+TabSwipeAttr+`') || '');
    return l ? Array.prototype.slice.call(l.querySelectorAll('[role="tab"]')) : [];
  }
  `+tabSwipeMinTravelJS+`
  function selIndex(ts) { for (var i = 0; i < ts.length; i++) if (ts[i].getAttribute('aria-selected') === 'true') return i; return -1; }
  // takes: the swipe area a touch landing on t at x would be the tab swipe's,
  // or null when the swipe stands down for it. 🔴 THE ONE RULE for "this
  // touch is a tab swipe": the sidebar's close swipe asks it too
  // (window.`+TabSwipeTakesJS+`, components.go's sbTabSwipe), so a touch the
  // tab swipe declines is never also kept from closing the drawer.
  function takes(t, x) {
    var area = t && t.closest && t.closest('[`+TabSwipeAttr+`]');
    if (!area) return null;
    if (x <= `+strconv.Itoa(TabSwipeEdgePx)+`) return null;
    // Pinch-zoomed in: a sideways drag pans the zoomed page (touch-action is
    // left to the browser), never a tab swipe. Checked when the finger lands:
    // a pinch DURING a drag is two touches, which already ends the swipe.
    if (zoomed()) return null;
    if (t.closest('input,textarea,select,[contenteditable],[data-asks-media],[data-asks-answer-row],[data-own-swipe]')) return null;
    if (ownsSideways(t)) return null;
    var s = window.getSelection && String(window.getSelection());
    if (s) return null;
    return area;
  }
  window.`+TabSwipeTakesJS+` = takes;
  document.addEventListener('touchstart', function (e) {
    unbind(sw);
    sw = null;
    if (!e.touches || e.touches.length !== 1) return;
    var t = e.target, x = e.touches[0].clientX, y = e.touches[0].clientY;
    var area = takes(t, x);
    if (!area) return;
    sw = { x: x, y: y, lock: '', area: area, t: t };
    // 🔴 THE GESTURE IS FOLLOWED ON ITS TARGET TOO. A touch's later events go
    // to the element it started on even once that element has left the
    // document — and a detached element's events never bubble to document. A
    // list re-read while the finger is down (the Open panel's Pages tab reads
    // its list each time it is shown, and replaces the rows) left the swipe
    // with no touchmove and no touchend: it went nowhere (measured on
    // session-open.spec's list swipe: lost exactly when the list was replaced
    // mid-gesture). So the target hears them as well; seen marks an event the
    // document already handled on its way up, so none is counted twice.
    t.addEventListener('touchmove', onMove, { passive: true });
    t.addEventListener('touchend', onEnd, { passive: true });
    t.addEventListener('touchcancel', onCancel, { passive: true });
  }, { passive: true });
  var seen = null;
  function unbind(s) {
    if (!s || !s.t) return;
    s.t.removeEventListener('touchmove', onMove);
    s.t.removeEventListener('touchend', onEnd);
    s.t.removeEventListener('touchcancel', onCancel);
  }
  function onMove(e) {
    if (seen === e) return;
    seen = e;
    if (!sw || !e.touches || !e.touches.length) return;
    var dx = e.touches[0].clientX - sw.x, dy = e.touches[0].clientY - sw.y;
    if (!sw.lock && (Math.abs(dx) > `+strconv.Itoa(TabSwipeLockPx)+` || Math.abs(dy) > `+strconv.Itoa(TabSwipeLockPx)+`)) {
      sw.lock = Math.abs(dx) > Math.abs(dy) * `+strconv.FormatFloat(TabSwipeRatio, 'f', -1, 64)+` ? 'x' : 'y';
    }
    sw.dx = dx;
  }
  document.addEventListener('touchmove', onMove, { passive: true });
  function onEnd(e) {
    if (seen === e) return;
    seen = e;
    var s = sw; sw = null;
    unbind(s);
    if (!s || s.lock !== 'x') return;
    if (Math.abs(s.dx || 0) < minTravel(s.area.clientWidth || window.innerWidth)) return;
    var ts = tabsOf(s.area), i = selIndex(ts), n = i + (s.dx < 0 ? 1 : -1);
    if (i < 0 || n < 0 || n >= ts.length) return;
    ts[n].click();
  }
  function onCancel() { unbind(sw); sw = null; }
  document.addEventListener('touchend', onEnd, { passive: true });
  document.addEventListener('touchcancel', onCancel, { passive: true });
})();
`

// tabSwipeScript is the swipe's tag.
func tabSwipeScript() g.Node { return staticScript(tabSwipeScriptSrc) }

// TabSwipeScriptHTML is the swipe's tag as HTML, for a page drawn outside this
// package (the Asks page, internal/api).
func TabSwipeScriptHTML() string { return nodeString(tabSwipeScript()) }
