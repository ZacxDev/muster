package ui

import (
	"encoding/json"
	"strings"

	g "maragu.dev/gomponents"
)

// A SIDEBAR ROW OPENS ITS SESSION IN PLACE (operator report: a tap on an agent
// in the sidebar reloaded the whole page).
//
// The rows were real loads (hx-boost="false") on purpose: the mirrored
// Rendered view (mirror_view.go) is "its own document … with its own socket
// and script", and the scripts it runs were written for one page per window.
// Each binds window/document listeners, intervals and a WebSocket when it runs
// and never lets them go — fine while every visit is a fresh document, a leak
// (and a second socket per visit) under an htmx body swap, which re-runs the
// incoming page's scripts in the SAME window.
//
// What makes the swap safe now, in three parts:
//
//   - THE PAGE SCOPE (navInPlaceJS's first half). A script whose tag carries
//     PageScopedAttr has every window/document/body listener, timer, animation
//     frame, observer and EventSource it makes while it runs — and every one
//     made later from inside those listeners and timers — recorded against the
//     page on screen. When the page is left (a body swap, a history restore),
//     its `pagehide` listeners are run as a real unload would run them (the
//     view saves its snapshot and closes its socket; the composer saves its
//     draft), PageLeaveEvent is dispatched, and everything recorded is
//     removed, cleared, disconnected and closed. A script with a
//     once-per-window guard is NOT tagged: what it binds is meant to outlive
//     the page (the snapshot store's warming socket, mirror-snap.js, among
//     them). A socket a page reopens from its own onclose is not recorded —
//     the page's pagehide is what stops it (the view's sets its closed flag).
//
//   - THE ROUTER (its second half). A click on a row carrying NavInPlaceAttr,
//     on a page that can be left this way (a boosted body, or one marked
//     NavInPlacePageAttr), is fetched with htmx into <body>: htmx pushes the
//     URL (the redirect's, for an agent's latest session) before the swap, so
//     back/forward and deep links work and htmx's own history stays coherent;
//     the incoming <body>'s attributes are put on <body> (its class is the
//     page's layout); the sidebar's rows and its scroll offset are carried
//     over, the tapped row marked; and the phone drawer arrives closed, as the
//     new page draws it. Anything the swap cannot honour — a failed request, a
//     page that is not itself in-place capable (the terminal, a server-authored
//     page), a head that needs an asset this window has not loaded (a deploy
//     between the two) — becomes the real load the link always was.
//
//   - THE LINK STAYS A LINK. The row keeps its href and hx-boost="false", so
//     with script off (or htmx not yet loaded, or a modified click) it is the
//     full load it was.
//
// The mirrored view also keeps itself out of htmx's history cache
// (data-hx-history="false" on #mv-log): a Back to it loads it fresh from the
// server — in place — rather than re-running its scripts over a snapshot of
// a conversation they already drew.
//
// e2e/tests/nav-inplace.spec.ts measures it in a real browser.

// NavInPlaceAttr marks a sidebar row the router opens in place.
const NavInPlaceAttr = "data-nav-inplace"

// NavInPlacePageAttr marks a <body> whose page can be left, and entered, by
// an in-place swap without being boosted itself (the mirrored Rendered view).
// A boosted <body> (hx-boost="true") already is: every script on it was
// written for boosted swaps.
const NavInPlacePageAttr = "data-nav-inplace-page"

// PageScopedAttr marks a <script> whose bindings belong to the page it runs
// on: they are released when the page is left (the page scope above).
const PageScopedAttr = "data-page-scoped"

// PageLeaveEvent is dispatched on document when the page on screen is being
// left by a swap (never by a real unload, which needs none).
const PageLeaveEvent = "muster:page-leave"

// navInPlaceBodyAttrsID is the element a history snapshot carries its
// <body>'s attributes in: htmx's cache keeps the body's innerHTML only.
const navInPlaceBodyAttrsID = "nav-body-attrs"

// navInPlaceRowAttrs is a row's in-place wiring for href, or nil when href is
// not a page the router opens in place. The row keeps its href and
// hx-boost="false": the router reads the href; htmx's push of the URL reads
// hx-push-url from the row (htmx.ajax's source); hx-params="none" keeps the
// list's inherited hx-vals off the page's URL.
func navInPlaceRowAttrs(href string) g.Node {
	if !navInPlaceHref(href) {
		return nil
	}
	return g.Group{g.Attr(NavInPlaceAttr, ""), hx("hx-push-url", "true"), hx("hx-params", "none")}
}

// navInPlaceHref: href is a page the router opens in place — an agent's page
// (boosted) or a mirrored window's Rendered view (NavInPlacePageAttr). A
// window's terminal is its own xterm document and stays a real load.
func navInPlaceHref(href string) bool {
	if strings.HasPrefix(href, "/mirror/view?") {
		return true
	}
	p := href
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	// /agents/<name> exactly: not /agents/<name>/terminal, not /agents.
	name, ok := strings.CutPrefix(p, AgentPath(""))
	return ok && name != "" && !strings.Contains(name, "/")
}

// pageScoped is PageScopedAttr, for a page script's tag: Script(pageScoped(),
// g.Raw(js)). ONLY for a script with no once-per-window guard around what it
// binds — a guarded binding released with the page would never be made
// again (TestTheMirroredViewsPageScriptsAreScoped holds the set).
func pageScoped() g.Node { return g.Attr(PageScopedAttr, "") }

func navInPlaceJS() string {
	tone := func(current bool) string {
		b, _ := json.Marshal(strings.Fields(navRowTone(current)))
		return string(b)
	}
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	return `
(function () {
  if (window.__musterPage) return;

  // ---- The page scope ----------------------------------------------------
  var SCOPED = ` + q(PageScopedAttr) + `;
  var ET = EventTarget.prototype, add = ET.addEventListener, rem = ET.removeEventListener;
  var wraps = new WeakMap();
  function fresh() { return { ls: [], t: {}, iv: {}, raf: {}, obs: [], sock: [] }; }
  var P = window.__musterPage = { depth: 0, cur: fresh(), leave: leave };
  // recording: inside a tagged script's own run, or inside a listener or
  // timer such a script made.
  function recording() {
    if (P.depth > 0) return true;
    var s = document.currentScript;
    return !!(s && s.hasAttribute && s.hasAttribute(SCOPED));
  }
  function inScope(fn) {
    return function () { P.depth++; try { return fn.apply(this, arguments); } finally { P.depth--; } };
  }
  // What outlives a body swap: anything that is not an element inside
  // <body> (window, document, visualViewport, a MediaQueryList, a socket),
  // and <body> and <html> themselves.
  function outlives(t) { return !(t instanceof Element) || t === document.body || t === document.documentElement; }
  ET.addEventListener = function (type, fn, opts) {
    var self = this == null ? window : this;
    if (fn && outlives(self) && recording()) {
      var w = fn;
      if (typeof fn === 'function') { w = wraps.get(fn); if (!w) { w = inScope(fn); wraps.set(fn, w); } }
      P.cur.ls.push([self, type, w, opts]);
      return add.call(self, type, w, opts);
    }
    return add.call(self, type, fn, opts);
  };
  ET.removeEventListener = function (type, fn, opts) {
    var self = this == null ? window : this;
    var w = typeof fn === 'function' ? wraps.get(fn) : null;
    if (w) rem.call(self, type, w, opts);
    return rem.call(self, type, fn, opts);
  };
  var st = window.setTimeout, ct = window.clearTimeout, si = window.setInterval, ci = window.clearInterval;
  var rq = window.requestAnimationFrame, cr = window.cancelAnimationFrame;
  var slice = Array.prototype.slice;
  window.setTimeout = function (fn, ms) {
    if (typeof fn !== 'function' || !recording()) return st.apply(window, arguments);
    var s = P.cur, args = slice.call(arguments, 2), id;
    id = st.call(window, function () { delete s.t[id]; P.depth++; try { fn.apply(window, args); } finally { P.depth--; } }, ms);
    s.t[id] = 1;
    return id;
  };
  window.setInterval = function (fn, ms) {
    if (typeof fn !== 'function' || !recording()) return si.apply(window, arguments);
    var args = slice.call(arguments, 2);
    var id = si.call(window, function () { P.depth++; try { fn.apply(window, args); } finally { P.depth--; } }, ms);
    P.cur.iv[id] = 1;
    return id;
  };
  if (rq) window.requestAnimationFrame = function (fn) {
    if (typeof fn !== 'function' || !recording()) return rq.apply(window, arguments);
    var s = P.cur, id;
    id = rq.call(window, function (ts) { delete s.raf[id]; P.depth++; try { fn.call(window, ts); } finally { P.depth--; } });
    s.raf[id] = 1;
    return id;
  };
  // Constructors made while recording are the page's.
  function track(name, list) {
    var C = window[name];
    if (typeof C !== 'function' || typeof Proxy !== 'function' || typeof Reflect !== 'object') return;
    window[name] = new Proxy(C, { construct: function (T, a, nt) {
      var o = Reflect.construct(T, a, nt);
      if (recording()) {
        var l = P.cur[list];
        if (list === 'sock') P.cur.sock = l = l.filter(function (x) { return x.readyState < 2; });
        l.push(o);
      }
      return o;
    } });
  }
  track('WebSocket', 'sock');
  track('EventSource', 'sock');
  track('ResizeObserver', 'obs');
  track('MutationObserver', 'obs');
  track('IntersectionObserver', 'obs');

  // leave releases the page on screen: its unload work first (as a real
  // unload would run it), then everything it holds.
  function leave() {
    var s = P.cur;
    try { document.dispatchEvent(new CustomEvent(` + q(PageLeaveEvent) + `)); } catch (e) {}
    var ev;
    try { ev = new PageTransitionEvent('pagehide', { persisted: false }); } catch (e) { ev = new Event('pagehide'); }
    s.ls.forEach(function (l) {
      if (l[0] === window && l[1] === 'pagehide' && typeof l[2] === 'function') { try { l[2].call(window, ev); } catch (e) {} }
    });
    P.cur = fresh();
    s.ls.forEach(function (l) { try { rem.call(l[0], l[1], l[2], l[3]); } catch (e) {} });
    var k;
    for (k in s.t) ct.call(window, +k);
    for (k in s.iv) ci.call(window, +k);
    if (cr) for (k in s.raf) cr.call(window, +k);
    s.obs.forEach(function (o) { try { o.disconnect(); } catch (e) {} });
    s.sock.forEach(function (o) { try { if (o.readyState < 2) o.close(); } catch (e) {} });
    // The view's one /events stream (view_succession.go) is a window-wide
    // singleton whose handlers are the page's.
    var vs = window.musterViewStream;
    if (vs && vs.reset) { try { vs.reset(); } catch (e) {} }
  }

  // ---- The router --------------------------------------------------------
  var ROW = ` + q(NavInPlaceAttr) + `, CAN = ` + q(NavInPlacePageAttr) + `, STASH = ` + q(navInPlaceBodyAttrsID) + `;
  var LIST = ` + q(NavAgentsListID) + `, BOX = 'sidebar-agents';
  var OLIST = ` + q(NavOfficersListID) + `, OBOX = ` + q(NavOfficersPanelID) + `;
  var ON = ` + tone(true) + `, OFF = ` + tone(false) + `;
  var pending = null;
  function byId(id) { return document.getElementById(id); }
  function capable(b) { return !!b && (b.hasAttribute(CAN) || b.getAttribute('hx-boost') === 'true'); }
  function sourceOf(d) { return (d && d.requestConfig && d.requestConfig.elt) || (d && d.elt) || null; }
  function mine(d) { return !!pending && sourceOf(d) === pending.a; }
  function full(to) { pending = null; window.location.assign(to); }

  // attrsOf / setAttrs: a <body>'s attributes, and putting a set on <body>
  // (every other one removed — a page's class is its layout).
  function attrsOf(el) {
    var o = {};
    for (var i = 0; i < el.attributes.length; i++) o[el.attributes[i].name] = el.attributes[i].value;
    return o;
  }
  function setAttrs(o) {
    var b = document.body, names = [], i;
    for (i = 0; i < b.attributes.length; i++) names.push(b.attributes[i].name);
    names.forEach(function (n) { if (!(n in o)) b.removeAttribute(n); });
    for (var n in o) if (b.getAttribute(n) !== o[n]) b.setAttribute(n, o[n]);
  }
  function stash() {
    var old = byId(STASH);
    if (old) old.remove();
    var t = document.createElement('template');
    t.id = STASH;
    t.setAttribute('data-attrs', JSON.stringify(attrsOf(document.body)));
    document.body.appendChild(t);
  }
  // sameAssets: every script and stylesheet the incoming head names is
  // already in this document (else a deploy happened in between, or the page
  // needs something only a real load brings).
  function sameAssets(doc) {
    var have = {};
    document.querySelectorAll('script[src], link[rel="stylesheet"][href]').forEach(function (el) { have[el.getAttribute('src') || el.getAttribute('href')] = true; });
    var ok = true;
    doc.head.querySelectorAll('script[src], link[rel="stylesheet"][href]').forEach(function (el) {
      if (!have[el.getAttribute('src') || el.getAttribute('href')]) ok = false;
    });
    return ok;
  }
  function keepSidebar(p) {
    var box = byId(BOX), obox = byId(OBOX), l = byId(LIST), o = byId(OLIST);
    p.keep = {
      top: box ? box.scrollTop : 0,
      otop: obox ? obox.scrollTop : 0,
      rows: l && !l.querySelector('[data-nav-agents-pending]') ? l.innerHTML : null,
      orows: o && !o.querySelector('[data-nav-officers-pending]') ? o.innerHTML : null
    };
  }
  function tone(r, on) {
    if (on) { r.setAttribute('aria-current', 'true'); r.setAttribute('data-nav-current', ''); }
    else { r.removeAttribute('aria-current'); r.removeAttribute('data-nav-current'); }
    (on ? OFF : ON).forEach(function (c) { r.classList.remove(c); });
    (on ? ON : OFF).forEach(function (c) { r.classList.add(c); });
  }
  // restoreSidebar puts the rows the sidebar showed where the new page drew
  // only "Loading…" (its own fetch, if it makes one, replaces them), marks
  // the tapped row, and scrolls both lists back to where they were.
  function restoreSidebar(p) {
    var k = p.keep;
    if (!k) return;
    var seeded = false;
    var l = byId(LIST), o = byId(OLIST);
    if (l && k.rows != null && l.querySelector('[data-nav-agents-pending]')) { l.innerHTML = k.rows; htmx.process(l); seeded = true; }
    if (o && k.orows != null && o.querySelector('[data-nav-officers-pending]')) { o.innerHTML = k.orows; htmx.process(o); seeded = true; }
    var root = byId('sidebar-root');
    if (seeded && root) {
      var rows = root.querySelectorAll('a[data-nav-agent], a[data-nav-officer]'), hit = null;
      rows.forEach(function (r) {
        if (p.id ? r.id === p.id : (p.officer && r.getAttribute('data-nav-officer') === p.officer)) hit = r;
      });
      if (hit) rows.forEach(function (r) { tone(r, r === hit); });
    }
    var box = byId(BOX), obox = byId(OBOX);
    if (box) box.scrollTop = k.top;
    if (obox) obox.scrollTop = k.otop;
  }

  document.addEventListener('click', function (e) {
    var a = e.target && e.target.closest ? e.target.closest('a[' + ROW + ']') : null;
    if (!a || e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var href = a.getAttribute('href');
    if (!href || !window.htmx || !capable(document.body)) return;
    e.preventDefault();
    if (pending && pending.a !== a) { try { htmx.trigger(pending.a, 'htmx:abort'); } catch (err) {} }
    pending = { a: a, href: href, id: a.id || '', officer: a.getAttribute('data-nav-officer') || '' };
    htmx.ajax('GET', href, { source: a, target: document.body, swap: 'innerHTML show:window:top' });
  });

  document.addEventListener('htmx:beforeSwap', function (e) {
    var d = e.detail || {};
    if (mine(d)) {
      var x = d.xhr;
      // An expired session: the sign-in's own handler navigates (components.go).
      if (x && x.status === 401) { pending = null; return; }
      var doc = null;
      if (x && x.status >= 200 && x.status < 300 && typeof d.serverResponse === 'string') {
        try { doc = new DOMParser().parseFromString(d.serverResponse, 'text/html'); } catch (err) {}
      }
      if (!doc || !capable(doc.body) || !doc.getElementById('sidebar-root') || !sameAssets(doc)) {
        d.shouldSwap = false;
        d.isError = false;
        full((x && x.responseURL) || pending.href);
        return;
      }
      keepSidebar(pending);
      // The page being left, as htmx is about to snapshot it (zt), then the
      // incoming page's attributes.
      stash();
      pending.stashed = true;
      pending.attrs = attrsOf(doc.body);
    }
    if (d.target === document.body && d.shouldSwap) leave();
    if (mine(d) && d.shouldSwap) setAttrs(pending.attrs);
  });
  document.addEventListener('htmx:afterSwap', function (e) {
    var d = e.detail || {};
    if (!mine(d) || d.target !== document.body) return;
    var p = pending;
    pending = null;
    var s = byId(STASH);
    if (s) s.remove();
    restoreSidebar(p);
  });
  ['htmx:sendError', 'htmx:timeout', 'htmx:swapError'].forEach(function (n) {
    document.addEventListener(n, function (e) { if (mine(e.detail)) full(pending.href); });
  });

  // ---- History ------------------------------------------------------------
  // htmx's cache keeps <body>'s innerHTML: the attributes ride in it. (NOT a
  // leave: htmx saves before a partial swap that replaces the address too,
  // and that page stays. Every leave is a body swap or a restore, below.)
  document.addEventListener('htmx:beforeHistorySave', function () {
    if (!(pending && pending.stashed)) stash();
  });
  // A Back/Forward htmx restores: the page on screen is left before htmx
  // swaps (this listener is bound before htmx's own onpopstate: the script
  // runs in <body>, htmx is deferred).
  window.addEventListener('popstate', function (e) { if (e.state && e.state.htmx) leave(); });
  document.addEventListener('htmx:historyCacheMiss', function () { leave(); });
  document.addEventListener('htmx:historyCacheMissLoad', function (e) {
    var x = e.detail && e.detail.xhr;
    if (!x || typeof x.response !== 'string') return;
    try {
      var doc = new DOMParser().parseFromString(x.response, 'text/html');
      if (doc.body) setAttrs(attrsOf(doc.body));
    } catch (err) {}
  });
  document.addEventListener('htmx:historyRestore', function () {
    var s = byId(STASH);
    if (!s) return;
    try { setAttrs(JSON.parse(s.getAttribute('data-attrs') || '{}')); } catch (err) {}
    s.remove();
  });
})();
`
}

var navInPlaceSrc = staticJS("nav-inplace", navInPlaceJS())

// navInPlaceScript is the page scope and router's tag, in the HEAD of every
// document a row is tapped on or opens in place (the shell, an agent's page, a
// task's, a Rendered view): before any page script it records, and — unlike a
// parser-blocking script in <body> — before anything is painted
// (TestTheViewPagesPaintWholeBeforeAnyScript). Those heads name the same
// assets, so a hop between them is never refused by sameAssets.
func navInPlaceScript() g.Node { return staticScript(navInPlaceSrc) }
