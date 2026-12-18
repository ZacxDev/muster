
(function () {
  if (window.__musterPage) return;

  // ---- The page scope ----------------------------------------------------
  var SCOPED = "data-page-scoped";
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
    try { document.dispatchEvent(new CustomEvent("muster:page-leave")); } catch (e) {}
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
  var ROW = "data-nav-inplace", CAN = "data-nav-inplace-page", STASH = "nav-body-attrs";
  var LIST = "sidebar-agents-list", BOX = 'sidebar-agents';
  var OLIST = "sidebar-officers-list", OBOX = "sidebar-officers-panel";
  var ON = ["bg-s2","text-fg","ring-1","ring-inset","ring-line"], OFF = ["text-fg2","hover:bg-s2","hover:text-fg"];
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
