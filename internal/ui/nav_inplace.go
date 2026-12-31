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
//   - EACH PAGE SCRIPT CLEANS UP AFTER ITSELF. A Rendered-view script that
//     binds outside its own elements carries pageLeaveJS and binds through it:
//     pageOn (a window/document/visualViewport listener) and pageEvery (an
//     interval). On PageLeaveEvent — dispatched when the page is being left by
//     a swap or a history restore — it runs its own pagehide handlers as a
//     real unload would (the view saves its snapshot and closes its socket,
//     the composer marks its sends gone), then removes every listener and
//     clears every interval it made, and unbinds itself. A script with a
//     once-per-window guard binds directly: what it binds is meant to outlive
//     the page. TestEveryRenderedViewScriptThatBindsCleansUp holds both sets,
//     and that no page script binds around the helper.
//
//   - THE ROUTER (navInPlaceJS). A click on a row carrying NavInPlaceAttr
//     (a sidebar row, a session switcher pill, or a switcher dock row, which
//     copies its pill's wiring), on a page that can be left this way (a
//     boosted body, or one marked NavInPlacePageAttr), is fetched with htmx into <body>: htmx pushes the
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
	out := make(g.Group, len(navInPlaceWiringAttrs))
	for i, a := range navInPlaceWiringAttrs {
		out[i] = g.Attr(a[0], a[1])
	}
	return out
}

// navInPlaceWiringAttrs is the wiring navInPlaceRowAttrs puts on a row, in order.
// The switcher dock's rows (switcher_dock.go), drawn by script from a bar
// pill, copy these attributes from it by name (navInPlaceWiringNamesJS).
var navInPlaceWiringAttrs = [][2]string{{NavInPlaceAttr, ""}, {"hx-push-url", "true"}, {"hx-params", "none"}}

// navInPlaceWiringNamesJS is navInPlaceWiringAttrs's attribute names as a JS array.
func navInPlaceWiringNamesJS() string {
	names := make([]string, len(navInPlaceWiringAttrs))
	for i, a := range navInPlaceWiringAttrs {
		names[i] = a[0]
	}
	b, _ := json.Marshal(names)
	return string(b)
}

// navInPlaceViewPrefix is a window's Rendered view's address, up to its query.
const navInPlaceViewPrefix = "/mirror/view?"

// navInPlaceHref: href is a page the router opens in place — an agent's page
// (boosted) or a mirrored window's Rendered view (NavInPlacePageAttr). A
// window's terminal is its own xterm document and stays a real load.
//
// 🔴 ONE RULE, TWO RUNTIMES: the router carries it as inPlaceHref
// (navInPlaceJS), for a history entry it did not draw a row for, and
// e2e/testdata/nav-inplace-hrefs.json is the table both are held to
// (TestOnlyAnAgentsPageOrARenderedViewIsInPlace, e2e/nav-inplace.test.mjs).
func navInPlaceHref(href string) bool {
	if strings.HasPrefix(href, navInPlaceViewPrefix) {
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

// pageLeaveJS is a page script's cleanup, placed first inside its IIFE (the
// scope its bindings are made in): pageOn(target, type, fn, opts) binds a
// listener that outlives the page's elements, pageEvery(fn, ms) an interval,
// pageLater(fn, ms) a timeout (one that navigates MUST be one: a raw one
// fires on the page that replaced it), pageClose(o) a socket or stream (every
// one a page script opens is wrapped in it: new WebSocket(…) and new
// EventSource(…) appear only as pageClose(new …)), pageLeave(fn) any other
// work; on PageLeaveEvent all of it is undone, newest
// first, a window pagehide handler run (persisted: false) before it is
// removed, and the script's own PageLeaveEvent listener removed with it — so
// three visits of a page leave one set of bindings, never three.
const pageLeaveJS = `  var pageOffs = [];
  function pageOn(t, type, fn, opts) {
    t.addEventListener(type, fn, opts);
    pageOffs.push(function () { t.removeEventListener(type, fn, opts); });
    if (t === window && type === 'pagehide') pageOffs.push(function () { fn.call(window, { type: 'pagehide', persisted: false }); });
  }
  function pageEvery(fn, ms) { var id = setInterval(fn, ms); pageOffs.push(function () { clearInterval(id); }); return id; }
  function pageLater(fn, ms) { var id = setTimeout(fn, ms); pageOffs.push(function () { clearTimeout(id); }); return id; }
  function pageClose(o) { pageOffs.push(function () { try { o.close(); } catch (e) {} }); return o; }
  function pageLeave(fn) { pageOffs.push(fn); }
  document.addEventListener('` + PageLeaveEvent + `', function pageLeft() {
    document.removeEventListener('` + PageLeaveEvent + `', pageLeft);
    var fs = pageOffs;
    pageOffs = [];
    for (var i = fs.length - 1; i >= 0; i--) { try { fs[i](); } catch (e) {} }
  });`

func navInPlaceJS() string {
	tone := func(current bool) string {
		b, _ := json.Marshal(strings.Fields(navRowTone(current)))
		return string(b)
	}
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	return `
(function () {
  if (window.__musterNavInPlace) return;
  // 🔴 NOT IN THE VIEW FRAME (view_swap.go). A swap there would replace only
  // the frame — the top window's address, title and terminal staying the old
  // session's. The frame's own handler sends a link that leaves the view to
  // the TOP window.
  try { if (window.frameElement && window.frameElement.hasAttribute(` + q(ViewFrameAttr) + `)) return; } catch (e) {}
  window.__musterNavInPlace = true;

  // leave tells the page on screen it is being left: each page script
  // undoes its own bindings (pageLeaveJS), the agent chat closes its socket,
  // the view stream singleton resets. Idempotent: a script's listener goes
  // with its first leave.
  function leave() {
    try { document.dispatchEvent(new CustomEvent(` + q(PageLeaveEvent) + `)); } catch (e) {}
  }

  // ---- The router --------------------------------------------------------
  var ROW = ` + q(NavInPlaceAttr) + `, CAN = ` + q(NavInPlacePageAttr) + `, STASH = ` + q(navInPlaceBodyAttrsID) + `;
  var LIST = ` + q(NavAgentsListID) + `, BOX = 'sidebar-agents';
  var OLIST = ` + q(NavOfficersListID) + `, OBOX = ` + q(NavOfficersPanelID) + `, OBTN = ` + q(navOfficersToggleID) + `;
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
  // viewport puts the incoming page's viewport meta on this head (a page may
  // ask for interactive-widget=resizes-content, another not).
  function viewport(doc) {
    var want = doc.querySelector('meta[name="viewport"]'), have = document.querySelector('meta[name="viewport"]');
    if (!want || !have) return;
    var c = want.getAttribute('content') || '';
    if (have.getAttribute('content') !== c) have.setAttribute('content', c);
  }
  function stash() {
    var old = byId(STASH);
    if (old) old.remove();
    var t = document.createElement('template');
    t.id = STASH;
    t.setAttribute('data-attrs', JSON.stringify(attrsOf(document.body)));
    var vp = document.querySelector('meta[name="viewport"]');
    if (vp) t.setAttribute('data-viewport', vp.getAttribute('content') || '');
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
      oshut: !!obox && obox.hidden,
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
      // The tapped row by its id (an agent or window row), its officer (an
      // officer row), or — tapped outside the list (a switcher pill or a dock
      // row, which have neither) — the row of the same href. A page with no
      // row in the list leaves none marked: the carried-over mark is the
      // page just left's.
      rows.forEach(function (r) {
        if (p.id ? r.id === p.id : p.officer ? r.getAttribute('data-nav-officer') === p.officer : r.getAttribute('href') === p.href) hit = r;
      });
      rows.forEach(function (r) { tone(r, r === hit); });
    }
    var box = byId(BOX), obox = byId(OBOX);
    if (box) box.scrollTop = k.top;
    // Shut stays shut in this very frame: the section's own script, in the
    // swapped page, runs only once htmx settles it.
    var btn = byId(OBTN);
    if (obox && btn && k.oshut) { obox.hidden = true; btn.setAttribute('aria-expanded', 'false'); }
    if (obox) obox.scrollTop = k.otop;
  }

  document.addEventListener('click', function (e) {
    var a = e.target && e.target.closest ? e.target.closest('a[' + ROW + ']') : null;
    if (!a || e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var href = a.getAttribute('href');
    if (!href || !window.htmx || !capable(document.body)) return;
    e.preventDefault();
    // A second tap on the row already on its way: one swap, one history entry.
    if (pending && pending.href === href) return;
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
      viewport(doc);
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
  //
  // 🔴 A MISS ON AN ENTRY THAT IS NOT AN IN-PLACE PAGE IS A REAL LOAD. The
  // view switch (view_swap.go) rewrites the address to the frame's view —
  // a terminal — and htmx then stamps that entry with it, while its snapshot
  // is kept under the page's own path, or not kept at all (the Rendered
  // view). A Back or Forward to it misses htmx's cache, and htmx would fetch
  // the terminal and swap its body — its own socket, no page-leave — into
  // this window. So on every restore htmx is told to reload on a miss when
  // the entry's address is not one the router enters in place (inPlaceHref,
  // navInPlaceHref's rule). A hit is a snapshot this window took of a page it
  // was on, and is restored as before.
  var VIEW = ` + q(navInPlaceViewPrefix) + `, AGENT = ` + q(AgentPath("")) + `;
  function inPlaceHref(h) {
    if (h.indexOf(VIEW) === 0) return true;
    var p = h, i = p.search(/[?#]/);
    if (i >= 0) p = p.slice(0, i);
    if (p.indexOf(AGENT) !== 0) return false;
    var name = p.slice(AGENT.length);
    return name !== '' && name.indexOf('/') < 0;
  }
  var baseRefresh = null;
  window.addEventListener('popstate', function (e) {
    if (!(e.state && e.state.htmx)) return;
    if (window.htmx) {
      if (baseRefresh === null) baseRefresh = !!htmx.config.refreshOnHistoryMiss;
      htmx.config.refreshOnHistoryMiss = baseRefresh || !inPlaceHref(location.pathname + location.search);
    }
    leave();
  });
  document.addEventListener('htmx:historyCacheMiss', function () { leave(); });
  document.addEventListener('htmx:historyCacheMissLoad', function (e) {
    var x = e.detail && e.detail.xhr;
    if (!x || typeof x.response !== 'string') return;
    try {
      var doc = new DOMParser().parseFromString(x.response, 'text/html');
      if (doc.body) setAttrs(attrsOf(doc.body));
      viewport(doc);
    } catch (err) {}
  });
  document.addEventListener('htmx:historyRestore', function () {
    var s = byId(STASH);
    if (!s) return;
    try { setAttrs(JSON.parse(s.getAttribute('data-attrs') || '{}')); } catch (err) {}
    // A Back drawn from htmx's cache: its page's viewport too.
    var vp = document.querySelector('meta[name="viewport"]');
    if (vp && s.hasAttribute('data-viewport') && vp.getAttribute('content') !== s.getAttribute('data-viewport')) vp.setAttribute('content', s.getAttribute('data-viewport'));
    s.remove();
  });
})();
`
}

var navInPlaceSrc = staticJS("nav-inplace", navInPlaceJS())

// navInPlaceScript is the router's tag, in the HEAD of every document a row
// is tapped on or opens in place (the shell, an agent's page, a task's, a
// Rendered view): its popstate listener must be bound before htmx's own, and —
// unlike a parser-blocking script in <body> — it runs before anything is painted
// (TestTheViewPagesPaintWholeBeforeAnyScript). Those heads name the same
// assets, so a hop between them is never refused by sameAssets.
func navInPlaceScript() g.Node { return staticScript(navInPlaceSrc) }
