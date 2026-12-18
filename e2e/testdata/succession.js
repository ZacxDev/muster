
(function () {
  var pageOffs = [];
  function pageOn(t, type, fn, opts) {
    t.addEventListener(type, fn, opts);
    pageOffs.push(function () { t.removeEventListener(type, fn, opts); });
    if (t === window && type === 'pagehide') pageOffs.push(function () { fn.call(window, { type: 'pagehide', persisted: false }); });
  }
  function pageEvery(fn, ms) { var id = setInterval(fn, ms); pageOffs.push(function () { clearInterval(id); }); return id; }
  function pageLater(fn, ms) { var id = setTimeout(fn, ms); pageOffs.push(function () { clearTimeout(id); }); return id; }
  function pageClose(o) { pageOffs.push(function () { try { o.close(); } catch (e) {} }); return o; }
  function pageLeave(fn) { pageOffs.push(fn); }
  document.addEventListener('muster:page-leave', function pageLeft() {
    document.removeEventListener('muster:page-leave', pageLeft);
    var fs = pageOffs;
    pageOffs = [];
    for (var i = fs.length - 1; i >= 0; i--) { try { fs[i](); } catch (e) {} }
  });
  var box = document.getElementById('mv-succession');
  var follow = document.getElementById('mv-follow');
  var stay = document.getElementById('mv-follow-stay');
  if (!box || typeof fetch !== 'function') return;
  var src = box.getAttribute('data-src');
  var vs = window.musterViewStream, armed = {}, stayed = false, timer = null, left = false;
  // Left in place: no follow fires, and a read still in flight draws nothing.
  pageLeave(function () { left = true; });
  function cur() { return box.querySelector('[data-succession]'); }
  function state(el) { return el ? el.getAttribute('data-succession-state') : ''; }
  function open(s) { return s === "proposed" || s === "starting"; }
  function jumped(id) { try { return sessionStorage.getItem('muster.lineage.jumped.' + id) === '1'; } catch (e) { return false; } }
  function markJumped(id) { try { sessionStorage.setItem('muster.lineage.jumped.' + id, '1'); } catch (e) {} }
  if (vs) { vs.on('lineage.changed', refresh); vs.on('chat.reply', refresh); vs.on('open', refresh); }
  function listen() { if (vs) vs.want('succession', true); }
  function go(path, id) {
    if (stayed || jumped(id)) return;
    follow.hidden = false;
    timer = pageLater(function () {
      if (stayed) return;
      markJumped(id);
      var w = window;
      try { if (window.top && window.top !== window) w = window.top; } catch (e) {}
      w.location.assign(path);
    }, 1500);
  }
  function seen(el) {
    if (!el) return;
    var id = el.getAttribute('data-succession'), s = state(el);
    if (open(s)) { armed[id] = true; listen(); }
    // 🔴 ONLY THE VIEW THAT SAW IT OPEN JUMPS: a view opened after the
    // successor ran shows the banner instead.
    if (s === "running" && armed[id]) {
      var p = el.getAttribute('data-successor-path');
      if (p) go(p, id);
    }
  }
  function read(url) {
    return fetch(url, { credentials: 'same-origin', headers: { 'Accept': 'application/json' } }).then(function (r) {
      return r.ok ? r.json() : null;
    });
  }
  function refresh() {
    // The view's own read; once its window is gone (an ended session), the
    // proposal it showed, by id.
    var el = cur(), id = el ? el.getAttribute('data-succession') : '';
    read(src).then(function (j) {
      if (j || !id) return j;
      return read("/mirror/view/proposal" + '?id=' + encodeURIComponent(id));
    }).then(function (j) {
      if (!j || left) return;
      box.innerHTML = j.card_html || '';
      wire();
      seen(cur());
      if (window.musterPinMeasure) window.musterPinMeasure();
      // The update pill moves off a card it now covers (pwa.js).
      try { document.dispatchEvent(new CustomEvent('muster:layout')); } catch (e) {}
    }).catch(function () {});
  }
  function wire() {
    var form = document.getElementById('mv-proposal-form');
    if (!form || form.getAttribute('data-wired')) return;
    form.setAttribute('data-wired', '1');
    form.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var fd = new FormData(form);
      var btn = ev.submitter;
      if (btn && btn.name) fd.set(btn.name, btn.value);
      var el = cur();
      if (el) armed[el.getAttribute('data-succession')] = true;
      listen();
      Array.prototype.forEach.call(form.querySelectorAll('button'), function (b) { b.disabled = true; });
      fetch(form.getAttribute('action'), { method: 'POST', credentials: 'same-origin', body: new URLSearchParams(fd),
        headers: { 'X-Requested-With': 'XMLHttpRequest' } }).then(function (r) {
        if (r.ok) return refresh();
        return r.text().then(function (t) {
          var err = document.getElementById('mv-proposal-error');
          if (err) { err.textContent = t; err.hidden = false; }
          Array.prototype.forEach.call(form.querySelectorAll('button'), function (b) { b.disabled = false; });
        });
      }).catch(function () {});
    });
  }
  if (stay) stay.addEventListener('click', function () {
    stayed = true; if (timer) clearTimeout(timer); follow.hidden = true;
    var el = cur(); if (el) markJumped(el.getAttribute('data-succession'));
  });
  pageOn(document, 'mv-chief-sent', function () { listen(); refresh(); });
  // A page that comes back asks again once (a missed event: a phone asleep, a dropped stream).
  pageOn(document, 'visibilitychange', function () { if (!document.hidden) refresh(); });
  pageOn(window, 'pageshow', function (ev) { if (ev.persisted) refresh(); });
  wire();
  seen(cur());
  // A Back or Forward to this view may be drawn from the browser's cache, as
  // it was before the succession moved: ask once.
  try {
    var nav = performance.getEntriesByType('navigation')[0];
    if (nav && nav.type === 'back_forward') refresh();
  } catch (e) {}
})();
