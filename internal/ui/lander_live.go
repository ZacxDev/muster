package ui

import (
	"strconv"

	"github.com/ZacxDev/muster/web"
)

// LanderLiveID is the element of the Lander's page that follows the Lander.
const LanderLiveID = "lander-live"

// landerSettleMs is how long after a button appeared, moved or came to mean
// something else a press on it is taken as meant for what was there before.
const landerSettleMs = 300

// landerStillMs is how long the page then stands still, so that the press that
// follows finds its button where it is.
const landerStillMs = 2000

// LanderLiveScript keeps the Lander's page current (internal/api
// lander_live.go): on event, and whenever its stream is new (liveStreamJS), it
// reads src (of the page at page), which answers the element LanderLiveID as a full load draws it,
// and morphs that into the one on the page.
//
// 🔴 AN UPDATE NEVER GETS IN THE READER'S WAY. It waits while a finger or a key
// is down on the page, while a dialog is open ("Confirm it's you" sends the very
// form that was pressed once it is confirmed), and while the ⓘ sheet that is
// open would be gone. Then it reads again. When it is drawn:
//
//   - a form keeps its element only as the same button (landerButton gives each
//     an id of its own), so nothing focused or pressed turns into another;
//   - an open sheet, an opened <details>, the focus, what was typed and the
//     scroll stay as they were. What is being read stays where it is on the
//     screen: the first row in sight that did not change its section;
//   - a press that begins within landerSettleMs of its button appearing,
//     moving or changing does nothing: it was aimed at what was there before.
//     🔴 NEVER TWICE FOR ONE REASON: no update is drawn for landerStillMs after
//     it, so on a page that changes all the time the next press is taken;
//     The server's own check (lander_page.go, "Something changed before you
//     pressed that") is for everything else;
//   - what the page answered a press with (role=alert) stays until the next one.
func LanderLiveScript(page, src, event, mark string) string {
	return `<script src="` + web.Asset("/static/vendor/idiomorph-ext.min.js") + `" defer></script><script>
(function () {
` + pageLeaveJS + `
  var list = document.getElementById(` + strconv.Quote(LanderLiveID) + `);
  if (!list || !window.EventSource) return;
  var src = ` + strconv.Quote(src) + `, SETTLE = ` + strconv.Itoa(landerSettleMs) + `, STILL = ` + strconv.Itoa(landerStillMs) + `;
  var pending = false, seq = 0, drawn = 0, down = false, lift = 0, still = false, stillFor = 0, fails = 0, late = null, changed = new WeakMap();
  // The page keeps the place itself (place, below): the browser's own anchoring
  // would correct it a second time.
  document.documentElement.style.overflowAnchor = 'none';
  pageLeave(function () { document.documentElement.style.overflowAnchor = ''; });

  function held() { return down || still || !!document.querySelector('dialog[open]'); }
  function release() { if (pending && !held()) refresh(); }
  function again() { var mine = seq; pageLater(function () { if (mine === seq) refresh(); }, liveDelay(++fails)); }
  function refresh() {
    if (held()) { pending = true; return; }
    pending = false;
    // An answer is drawn unless a later one was: one that waited for the last
    // would never draw while changes come faster than answers.
    var mine = ++seq;
    fetch(src, { credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
      if (mine < drawn) return;
      // Signed out, or no Lander any more: the page says so itself.
      if (r.redirected || r.status === 401 || r.status === 404) {
        if (held()) pending = true; else location.assign(` + strconv.Quote(page) + `);
        return;
      }
      if (!r.ok) { if (mine === seq) again(); return; }
      fails = 0;
      return r.text().then(function (html) {
        if (mine < drawn) return;
        if (held()) { pending = true; return; }
        drawn = mine;
        draw(html);
      });
    }).catch(function () { if (mine === seq) again(); });
  }

  // means is everything a button sends, so that a change of it is seen.
  function means(b) {
    var f = b.form, out = b.textContent;
    if (f) { out += f.getAttribute('action'); f.querySelectorAll('input').forEach(function (i) { out += '|' + i.value; }); }
    return out;
  }
  function buttons() {
    return Array.prototype.map.call(list.querySelectorAll('button'), function (b) { return { el: b, at: b.getBoundingClientRect(), says: means(b) }; });
  }
  function section(el) { var s = el.closest('section'); return s ? s.getAttribute('data-testid') : ''; }
  // place is what is in sight, top first, each with where it is.
  function place() {
    return Array.prototype.map.call(list.querySelectorAll('[data-lander-change], section'), function (el) {
      var r = el.getBoundingClientRect();
      return { el: el, top: r.top, seen: r.bottom > 0 && r.top < window.innerHeight, inside: section(el) };
    }).filter(function (p) { return p.seen; }).sort(function (a, b) {
      // A row before the section it is in, which may have begun far above.
      return (a.top < 0) - (b.top < 0) || a.top - b.top;
    });
  }
  function draw(html) {
    if (!window.Idiomorph) { again(); return; }
    var sheet = list.querySelector('[popover]:popover-open'), scrolled = [];
    if (sheet) {
      var t = document.createElement('template');
      t.innerHTML = html;
      if (!t.content.getElementById(sheet.id)) { pending = true; return; }
      [sheet].concat(Array.prototype.slice.call(sheet.querySelectorAll('*'))).forEach(function (el) { if (el.scrollTop) scrolled.push([el, el.scrollTop]); });
    }
    var focus = list.contains(document.activeElement) ? document.activeElement : null;
    var was = new Map(), seen = window.scrollY > 0 ? place() : [];
    buttons().forEach(function (b) { was.set(b.el, b); });
    window.Idiomorph.morph(list, html, { morphStyle: 'outerHTML', callbacks: {
      beforeNodeRemoved: function (n) { return !(n.getAttribute && n.getAttribute('role') === 'alert'); },
      beforeAttributeUpdated: function (name, el) {
        if (name === 'open' && el.tagName === 'DETAILS') return false;
        return !(name === 'value' && (el.tagName === 'TEXTAREA' || (el.tagName === 'INPUT' && el.type !== 'hidden')));
      }
    } });
    if (window.__musterRelWhen) window.__musterRelWhen();
    if (sheet && sheet.isConnected && !sheet.matches(':popover-open')) { try { sheet.showPopover(); } catch (e) {} }
    scrolled.forEach(function (s) { if (s[0].scrollTop !== s[1]) s[0].scrollTop = s[1]; });
    if (focus && focus.isConnected && document.activeElement !== focus) focus.focus({ preventScroll: true });
    for (var i = 0; i < seen.length; i++) {
      var p = seen[i];
      if (!p.el.isConnected || section(p.el) !== p.inside) continue;
      var by = p.el.getBoundingClientRect().top - p.top;
      if (by) window.scrollBy({ top: by, behavior: 'instant' });
      break;
    }
    var now = Date.now();
    buttons().forEach(function (b) {
      var o = was.get(b.el);
      if (!o || o.says !== b.says || Math.abs(o.at.top - b.at.top) > 4 || Math.abs(o.at.left - b.at.left) > 4) changed.set(b.el, now);
    });
  }

  pageOn(document, 'pointerdown', function (e) {
    var b = e.target.closest && e.target.closest('button');
    if (e.button === 0) press();
    late = b && list.contains(b) && Date.now() - (changed.get(b) || 0) < SETTLE ? b : null;
  }, true);
  // The click follows the finger's going up: held until it was sent.
  function press() { down = true; clearTimeout(lift); }
  function up() { clearTimeout(lift); lift = pageLater(function () { down = false; release(); }, 50); }
  pageOn(document, 'pointerup', up, true);
  pageOn(document, 'pointercancel', up, true);
  pageOn(document, 'click', function (e) {
    var b = late;
    late = null;
    if (!b || !e.detail || !b.contains(e.target)) return;
    e.preventDefault();
    e.stopPropagation();
    still = true;
    clearTimeout(stillFor);
    stillFor = pageLater(function () { still = false; release(); }, STILL);
  }, true);
  pageOn(document, 'keydown', function (e) { if (list.contains(e.target)) press(); }, true);
  pageOn(document, 'keyup', up, true);
  // A key or a finger that went up elsewhere.
  pageOn(window, 'blur', up);
  // A dialog or a sheet that closed (neither event bubbles).
  pageOn(document, 'close', release, true);
  pageOn(document, 'toggle', function (e) { if (e.newState === 'closed') release(); }, true);
` + liveStreamJS(event, mark) + `})();
</script>`
}
