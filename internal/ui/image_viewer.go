package ui

import (
	g "maragu.dev/gomponents"
)

// THE IMAGE VIEWER (docs/pages.md#gallery has the pages' own): a thumbnail
// anywhere in muster's own documents — an ask's attachments, a content set's
// media, a step-up card's images, a task's image attachments — opens full
// size over the page. It is the pages gallery's viewer (internal/pages
// gallery.go, which runs in a page's sandboxed frame and so cannot be shared as
// code) drawn the same way for the shell: a horizontal scroll-snap track (a
// swipe, with the browser's own momentum), arrows and ← / → on a desktop, Esc
// and × close, a counter and the caption, pinch and double-tap zoom with a pan
// while zoomed, the images either side loaded as one is shown.
//
// ONE SCRIPT, ONE HOOK. The script is delegated from the document, so a
// thumbnail an htmx swap or an SSE refresh draws later is wired already:
//
//   - A trigger is any element marked ImageViewerAttr. Its full-size URL is the
//     attribute's value, else its href, else the src of its <img> (or its
//     own, an <img>). Its caption is ImageViewerCaptionAttr, else the <img>'s
//     alt or title.
//   - The viewer walks the trigger's group: every trigger inside the nearest
//     ancestor marked ImageViewerGroupAttr (an ask's strip, a content entry,
//     a task's attachments); a trigger with no group walks alone.
//   - A trigger that is a link keeps its href, so with the script absent the
//     tap still opens the file in a new tab; the script takes the click.
//
// 🔴 BACK CLOSES IT, AND LEAVES THE PAGE WHERE IT IS. Opening pushes ONE
// history entry (state musterImageViewer); a Back that pops it closes the
// viewer, and a close by ×, Esc or a tap beside the picture pops it itself, so
// the entry never costs an extra Back. A boosted navigation that replaces the
// body takes the viewer with it, and the next open builds it again.

// ImageViewerAttr marks a thumbnail that opens full size (see above).
const ImageViewerAttr = "data-image-viewer"

// ImageViewerGroupAttr marks the container whose ImageViewerAttr elements the
// viewer walks through together.
const ImageViewerGroupAttr = "data-image-viewer-group"

// ImageViewerCaptionAttr is a trigger's caption, when its <img> has no alt.
const ImageViewerCaptionAttr = "data-image-viewer-caption"

// imageViewerScriptSrc is the path imageViewerScript's code is served at,
// /static/js/image-viewer.js (static_script.go).
var imageViewerScriptSrc = staticJS("image-viewer", `
(function () {
  'use strict';
  if (window.__musterImageViewer) return;
  window.__musterImageViewer = true;
  var TRIGGER = '[`+ImageViewerAttr+`]', GROUP = '[`+ImageViewerGroupAttr+`]';
  var vw = null, items = [], cur = 0, opener = null, open = false, pushed = false, aim = -1, aimAt = 0;
  var z = { s: 1, x: 0, y: 0 }, pinch = null, pan = null, tap = null, lastTap = null, mpan = null;

  function el(tag, css, parent) {
    var e = document.createElement(tag);
    if (css) e.style.cssText = css;
    if (parent) parent.appendChild(e);
    return e;
  }
  function button(css, label, text, parent) {
    var b = el('button', css, parent);
    b.type = 'button';
    b.setAttribute('aria-label', label);
    b.textContent = text;
    return b;
  }
  function reduced() { try { return window.matchMedia('(prefers-reduced-motion: reduce)').matches; } catch (e) { return false; } }

  // describe is a trigger as an item: where its full size is, what to call it.
  function describe(t) {
    var img = t.tagName === 'IMG' ? t : t.querySelector('img');
    var src = t.getAttribute('` + ImageViewerAttr + `') || t.getAttribute('href') || (img && img.getAttribute('src')) || '';
    var cap = t.getAttribute('` + ImageViewerCaptionAttr + `') || (img && (img.getAttribute('alt') || '')) || t.getAttribute('title') || '';
    return { t: t, src: src, cap: cap };
  }
  function itemsFor(t) {
    var grp = t.closest(GROUP), list = grp ? grp.querySelectorAll(TRIGGER) : [t], out = [];
    for (var i = 0; i < list.length; i++) { var d = describe(list[i]); if (d.src) out.push(d); }
    return out;
  }

  // --- zoom ---------------------------------------------------------------
  function im() { return vw.slides[cur].im; }
  function apply() {
    var m = im();
    m.style.transform = z.s > 1 ? 'translate(' + z.x + 'px,' + z.y + 'px) scale(' + z.s + ')' : '';
    m.setAttribute('data-image-viewer-zoom', String(Math.round(z.s * 100) / 100));
    vw.tr.style.overflowX = z.s > 1 ? 'hidden' : 'auto';
    vw.tr.style.touchAction = z.s > 1 ? 'none' : 'pan-x';
  }
  // drawn is the size the picture is drawn at, unzoomed: the img fills its
  // slide and object-fit: contain letterboxes it.
  function drawn(m) {
    var w = m.clientWidth, h = m.clientHeight, nw = m.naturalWidth, nh = m.naturalHeight;
    if (!nw || !nh) return { w: 0, h: 0 };
    var s = Math.min(w / nw, h / nh);
    return { w: nw * s, h: nh * s };
  }
  function clamp() {
    var w = vw.tr.clientWidth, h = vw.tr.clientHeight, d = drawn(im());
    var mx = Math.max(0, (z.s * d.w - w) / 2), my = Math.max(0, (z.s * d.h - h) / 2);
    z.x = Math.max(-mx, Math.min(mx, z.x));
    z.y = Math.max(-my, Math.min(my, z.y));
  }
  function rel(x, y) { var r = vw.tr.getBoundingClientRect(); return { x: x - (r.left + r.width / 2), y: y - (r.top + r.height / 2) }; }
  function unzoom() {
    if (!vw) return;
    if (z.s !== 1 || z.x || z.y) { z = { s: 1, x: 0, y: 0 }; apply(); }
    pinch = null; pan = null; mpan = null;
  }
  function zoomTo(s, px, py) {
    var m = rel(px, py);
    s = Math.max(1, Math.min(5, s));
    z.x = m.x - s * (m.x - z.x) / z.s;
    z.y = m.y - s * (m.y - z.y) / z.s;
    z.s = s;
    if (s === 1) { z.x = 0; z.y = 0; }
    clamp(); apply();
  }
  // beside: a tap that misses the picture (its slide, or the img's letterbox).
  function beside(t, x, y) {
    if (!t || !t.getAttribute) return false;
    if (t.getAttribute('data-image-viewer-slide') !== null) return true;
    if (t !== im()) return false;
    var r = t.getBoundingClientRect(), d = drawn(t);
    return Math.abs(x - (r.left + r.width / 2)) > d.w / 2 || Math.abs(y - (r.top + r.height / 2)) > d.h / 2;
  }

  // --- the track ----------------------------------------------------------
  function prep(j) {
    for (var k = Math.max(0, j - 1); k <= Math.min(items.length - 1, j + 1); k++) {
      var sl = vw.slides[k];
      if (!sl.set) { sl.im.setAttribute('src', items[k].src); sl.set = true; }
    }
  }
  function setCur(j) {
    if (j !== cur) unzoom();
    cur = j; prep(j);
    vw.cnt.textContent = (j + 1) + ' / ' + items.length;
    vw.cnt.hidden = items.length < 2;
    vw.cap.textContent = items[j].cap; vw.cap.hidden = !items[j].cap;
    vw.pv.style.display = vw.nx.style.display = items.length < 2 ? 'none' : '';
    vw.pv.setAttribute('aria-disabled', j === 0 ? 'true' : 'false');
    vw.nx.setAttribute('aria-disabled', j === items.length - 1 ? 'true' : 'false');
    vw.pv.style.opacity = j === 0 ? '.3' : ''; vw.nx.style.opacity = j === items.length - 1 ? '.3' : '';
  }
  function go(j) {
    if (!open || j < 0 || j >= items.length) return;
    unzoom(); setCur(j); aim = j; aimAt = Date.now();
    vw.tr.scrollTo({ left: j * vw.tr.clientWidth, behavior: reduced() ? 'auto' : 'smooth' });
  }

  function focusables() {
    var l = vw.d.querySelectorAll('button'), o = [];
    for (var i = 0; i < l.length; i++) if (!l[i].hidden && l[i].getClientRects().length) o.push(l[i]);
    return o;
  }
  function keys(e) {
    if (!open) return;
    var k = e.key;
    if (k === 'Escape') { e.preventDefault(); e.stopPropagation(); close(); }
    else if (k === 'ArrowLeft') { e.preventDefault(); go(cur - 1); }
    else if (k === 'ArrowRight') { e.preventDefault(); go(cur + 1); }
    else if (k === 'Tab') {
      var f = focusables(); if (!f.length) return;
      var ix = f.indexOf(document.activeElement);
      if (e.shiftKey) { if (ix <= 0) { e.preventDefault(); f[f.length - 1].focus(); } }
      else if (ix < 0 || ix === f.length - 1) { e.preventDefault(); f[0].focus(); }
    }
  }
  function trap(e) { if (open && !vw.d.contains(e.target)) vw.x.focus(); }

  function build() {
    var d = el('div', 'position:fixed;inset:0;z-index:70;display:flex;flex-direction:column;background:rgba(0,0,0,.94);color:#fff;overscroll-behavior:contain');
    d.setAttribute('role', 'dialog'); d.setAttribute('aria-modal', 'true'); d.setAttribute('aria-label', 'Image full size');
    d.setAttribute('data-image-viewer-dialog', ''); d.hidden = true;
    var top = el('div', 'flex:none;display:flex;align-items:center;justify-content:space-between;gap:8px;padding:calc(env(safe-area-inset-top) + 8px) 8px 4px 16px', d);
    var cnt = el('span', 'font-variant-numeric:tabular-nums;font-weight:600', top);
    cnt.setAttribute('aria-live', 'polite');
    var x = button('min-width:44px;min-height:44px;padding:0 12px;font-size:24px;line-height:1;background:transparent;color:#fff;border:1px solid rgba(255,255,255,.35);border-radius:10px;cursor:pointer', 'Close full size', '×', top);
    var tr = el('div', 'flex:1;min-height:0;display:flex;overflow-x:auto;overflow-y:hidden;scroll-snap-type:x mandatory;overscroll-behavior:contain;touch-action:pan-x;scrollbar-width:none', d);
    var arrow = 'position:absolute;top:50%;transform:translateY(-50%);width:48px;height:64px;padding:0;font-size:32px;line-height:1;background:rgba(0,0,0,.45);color:#fff;border:0;border-radius:10px;cursor:pointer;';
    var pv = button(arrow + 'left:8px', 'Previous image', '‹', d), nx = button(arrow + 'right:8px', 'Next image', '›', d);
    var cap = el('p', 'flex:none;margin:0;padding:8px 16px calc(12px + env(safe-area-inset-bottom));overflow-wrap:anywhere;min-height:1.5em', d);
    vw = { d: d, cnt: cnt, x: x, tr: tr, slides: [], pv: pv, nx: nx, cap: cap };
    x.addEventListener('click', close);
    pv.addEventListener('click', function () { go(cur - 1); });
    nx.addEventListener('click', function () { go(cur + 1); });
    tr.addEventListener('scroll', function () {
      if (z.s > 1) return;
      var w = tr.clientWidth; if (!w) return;
      var j = Math.round(tr.scrollLeft / w);
      if (aim >= 0) { if (j !== aim && Date.now() - aimAt < 1500) return; aim = -1; }
      if (j !== cur && j >= 0 && j < items.length) setCur(j);
    }, { passive: true });
    tr.addEventListener('click', function (e) { if (z.s === 1 && beside(e.target, e.clientX, e.clientY)) close(); });
    tr.addEventListener('dblclick', function (e) { if (z.s > 1) unzoom(); else zoomTo(2.5, e.clientX, e.clientY); });
    tr.addEventListener('touchstart', function (e) {
      var t = e.touches; aim = -1;
      if (t.length === 2) {
        e.preventDefault();
        var m = rel((t[0].clientX + t[1].clientX) / 2, (t[0].clientY + t[1].clientY) / 2);
        pinch = { d: Math.hypot(t[0].clientX - t[1].clientX, t[0].clientY - t[1].clientY) || 1, s: z.s, x: z.x, y: z.y, mx: m.x, my: m.y };
        pan = null; tap = null;
      } else if (t.length === 1) {
        tap = { x: t[0].clientX, y: t[0].clientY };
        if (z.s > 1) { e.preventDefault(); pan = { x: t[0].clientX, y: t[0].clientY, ox: z.x, oy: z.y }; }
      }
    }, { passive: false });
    tr.addEventListener('touchmove', function (e) {
      var t = e.touches;
      if (pinch && t.length === 2) {
        e.preventDefault();
        var m = rel((t[0].clientX + t[1].clientX) / 2, (t[0].clientY + t[1].clientY) / 2),
          s = Math.max(1, Math.min(5, pinch.s * Math.hypot(t[0].clientX - t[1].clientX, t[0].clientY - t[1].clientY) / pinch.d));
        z.x = m.x - s * (pinch.mx - pinch.x) / pinch.s; z.y = m.y - s * (pinch.my - pinch.y) / pinch.s; z.s = s;
        clamp(); apply();
      } else if (pan && t.length === 1) {
        e.preventDefault();
        z.x = pan.ox + t[0].clientX - pan.x; z.y = pan.oy + t[0].clientY - pan.y;
        clamp(); apply();
      }
      if (tap && t.length === 1 && Math.abs(t[0].clientX - tap.x) + Math.abs(t[0].clientY - tap.y) > 12) tap = null;
    }, { passive: false });
    tr.addEventListener('touchend', function (e) {
      if (pinch && e.touches.length < 2) { pinch = null; if (z.s < 1.05) unzoom(); }
      if (pan && !e.touches.length) pan = null;
      if (tap && !e.touches.length && e.changedTouches.length === 1) {
        var c = e.changedTouches[0], now = Date.now();
        if (lastTap && now - lastTap.at < 320 && Math.abs(c.clientX - lastTap.x) + Math.abs(c.clientY - lastTap.y) < 30) {
          e.preventDefault(); lastTap = null;
          if (z.s > 1) unzoom(); else zoomTo(2.5, c.clientX, c.clientY);
        } else lastTap = { x: c.clientX, y: c.clientY, at: now };
      }
      tap = null;
    }, { passive: false });
    tr.addEventListener('pointerdown', function (e) { if (e.pointerType === 'mouse' && z.s > 1) { e.preventDefault(); mpan = { x: e.clientX, y: e.clientY, ox: z.x, oy: z.y }; } });
    window.addEventListener('pointermove', function (e) { if (mpan) { z.x = mpan.ox + e.clientX - mpan.x; z.y = mpan.oy + e.clientY - mpan.y; clamp(); apply(); } });
    window.addEventListener('pointerup', function () { mpan = null; });
    document.body.appendChild(d);
  }

  // fill replaces the track's slides with one per item.
  function fill() {
    vw.tr.textContent = ''; vw.slides = [];
    for (var j = 0; j < items.length; j++) {
      var sl = el('div', 'flex:0 0 100%;width:100%;height:100%;scroll-snap-align:center;scroll-snap-stop:always;display:flex;align-items:center;justify-content:center;overflow:hidden', vw.tr);
      sl.setAttribute('data-image-viewer-slide', '');
      var m = el('img', 'width:100%;height:100%;object-fit:contain;transform-origin:center;user-select:none;-webkit-user-select:none;-webkit-user-drag:none', sl);
      m.alt = items[j].cap; m.draggable = false;
      vw.slides.push({ sl: sl, im: m, set: false });
    }
  }

  // --- history: Back closes -----------------------------------------------
  function show(list, k, from) {
    if (!vw || !vw.d.isConnected) { vw = null; build(); }
    if (open) return;
    items = list; opener = from; open = true;
    fill(); vw.d.hidden = false; document.documentElement.style.overflow = 'hidden';
    cur = k; unzoom(); setCur(k); vw.tr.scrollLeft = k * vw.tr.clientWidth; vw.x.focus();
    document.addEventListener('keydown', keys, true); document.addEventListener('focusin', trap, true);
    try { history.pushState({ musterImageViewer: 1 }, ''); pushed = true; } catch (e) { pushed = false; }
  }
  // hide closes the viewer's own markup; close is what × / Esc / a tap beside
  // the picture do: pop the entry (its popstate hides), or hide at once when
  // none was pushed.
  function hide() {
    if (!open) return;
    unzoom(); open = false; vw.d.hidden = true; document.documentElement.style.overflow = '';
    document.removeEventListener('keydown', keys, true); document.removeEventListener('focusin', trap, true);
    var o = opener; opener = null;
    if (o && o.focus && o.isConnected) { try { o.focus({ preventScroll: true }); } catch (e) {} }
  }
  function close() {
    if (!open) return;
    var st = null; try { st = history.state; } catch (e) {}
    if (pushed && st && st.musterImageViewer === 1) { pushed = false; history.back(); }
    else { pushed = false; hide(); }
  }
  window.addEventListener('popstate', function () { pushed = false; hide(); });

  function openFrom(t) {
    var list = itemsFor(t);
    if (!list.length) return false;
    var k = 0;
    for (var i = 0; i < list.length; i++) if (list[i].t === t) k = i;
    show(list, k, t);
    return true;
  }
  // 🔴 CAPTURE, SO A CARD THAT TAKES A TAP (the Asks card's own toggle, a
  // step-up card's link to its page) never sees one that opens the viewer.
  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target.closest(TRIGGER) : null;
    if (!t || e.defaultPrevented || e.button > 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    if (openFrom(t)) { e.preventDefault(); e.stopPropagation(); }
  }, true);
  // A trigger that is not a link or a button (an <img role="button">) opens by
  // Enter or Space.
  document.addEventListener('keydown', function (e) {
    if (open || (e.key !== 'Enter' && e.key !== ' ')) return;
    var t = e.target && e.target.closest ? e.target.closest(TRIGGER) : null;
    if (!t || t.tagName === 'A' || t.tagName === 'BUTTON' || e.target !== t) return;
    if (openFrom(t)) { e.preventDefault(); e.stopPropagation(); }
  }, true);
  var st = document.createElement('style');
  st.textContent = TRIGGER + '{cursor:zoom-in}';
  document.head.appendChild(st);
})();
`)

// imageViewerScript is the tag for imageViewerScriptSrc: appScript carries it,
// so every shell document that draws a thumbnail has its viewer.
func imageViewerScript() g.Node { return staticScript(imageViewerScriptSrc) }
