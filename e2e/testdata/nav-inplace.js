
(function () {
  if (window.__musterNavInPlace) return;
  // 🔴 NOT IN THE VIEW FRAME (view_swap.go). A swap there would replace only
  // the frame — the top window's address, title and terminal staying the old
  // session's. The frame's own handler sends a link that leaves the view to
  // the TOP window.
  try { if (window.frameElement && window.frameElement.hasAttribute("data-muster-view")) return; } catch (e) {}
  window.__musterNavInPlace = true;

  // leave tells the page on screen it is being left: each page script
  // undoes its own bindings (pageLeaveJS), the agent chat closes its socket,
  // the view stream singleton resets. Idempotent: a script's listener goes
  // with its first leave.
  function leave() {
    try { document.dispatchEvent(new CustomEvent("muster:page-leave")); } catch (e) {}
  }

  // ---- The router --------------------------------------------------------
  var ROW = "data-nav-inplace", CAN = "data-nav-inplace-page", STASH = "nav-body-attrs";
  var LIST = "sidebar-agents-list", BOX = 'sidebar-agents';
  var OLIST = "sidebar-officers-list", OBOX = "sidebar-officers-panel", OBTN = "sidebar-officers-toggle";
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
  var VIEW = "/mirror/view?", AGENT = "/agents/";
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
