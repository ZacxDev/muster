package ui

import (
	"strconv"

	"github.com/ZacxDev/muster/web"
)

// LanderLiveID is the element of the Lander's page that follows the Lander.
const LanderLiveID = "lander-live"

// landerSettleMs is how long after a button appeared, moved or came to mean
// something else, or what is said beside it did, a press on it is taken as meant
// for what was there before.
const landerSettleMs = 300

// landerStillMs is how long the page then stands still, so that the press that
// follows finds its button where it is.
const landerStillMs = 2000

// landerAgainMs is how often the page reads itself with no event.
const landerAgainMs = 60000

// LanderLiveScript keeps the Lander's page current (internal/api
// lander_live.go): on event, whenever its stream is new (liveStreamJS), and every
// landerAgainMs, it reads src (of the page at page), which answers the element
// LanderLiveID as a full load draws it, and morphs that into the one on the page.
//
// 🔴 THE EVENT IS ONLY WHAT MAKES IT QUICK. One may never come (lander_live.go says
// when), and nothing else would tell the page that it is wrong: reading itself again
// is what bounds how long it can be.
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
//   - a press that begins within landerSettleMs of its button appearing or
//     moving, or of a change of what it sends or of anything its row says, the ⓘ's
//     details included, does nothing: it was aimed at what was there before. For a
//     key only the last two count: the focus goes where its button goes.
//     🔴 NEVER TWICE FOR ONE REASON: no update is drawn for landerStillMs after
//     it, so on a page that changes all the time the next press is taken. The
//     server's own check (lander_page.go, "Something changed before you
//     pressed that") is for everything else;
//   - what the page answered a press with (role=alert) stays until the next one.
func LanderLiveScript(page, src, event, mark string) string {
	return `<script src="` + web.Asset("/static/vendor/idiomorph-ext.min.js") + `" defer></script><script>
(function () {
` + pageLeaveJS + `
  var list = document.getElementById(` + strconv.Quote(LanderLiveID) + `);
  if (!list || !window.EventSource) return;
  var src = ` + strconv.Quote(src) + `, SETTLE = ` + strconv.Itoa(landerSettleMs) + `, STILL = ` + strconv.Itoa(landerStillMs) + `, AGAIN = ` + strconv.Itoa(landerAgainMs) + `;
  var pending = false, seq = 0, drawn = 0, down = false, finger = false, lift = 0, still = false, stillFor = 0, fails = 0;
  // When each button last moved or appeared, and last meant something else; the
  // press that came too soon after that, and the key that is down on a button.
  var moved = new WeakMap(), meant = new WeakMap(), late = null, key = null;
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

  // means is everything a button sends and everything its row says, but for how
  // long ago it was.
  function means(b) {
    var f = b.form;
    if (!f) return b.textContent;
    var c = (b.closest('li') || b.closest('section') || f).cloneNode(true), out = f.getAttribute('action');
    c.querySelectorAll('time').forEach(function (t) { t.remove(); });
    f.querySelectorAll('input').forEach(function (i) { out += '|' + i.value; });
    return out + '|' + c.textContent;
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
      if (!o || o.says !== b.says) meant.set(b.el, now);
      if (!o || Math.abs(o.at.top - b.at.top) > 4 || Math.abs(o.at.left - b.at.left) > 4) moved.set(b.el, now);
    });
  }

  function soon(when, b, at) { return at - (when.get(b) || 0) < SETTLE; }
  function button(e) { var b = e.target.closest && e.target.closest('button'); return b && list.contains(b) ? b : null; }
  // The click follows the finger's or the key's going up: held, and the key
  // remembered, until it was sent. Many keys send none.
  function press() { down = true; clearTimeout(lift); lift = 0; }
  function up() {
    if (lift) return;
    lift = pageLater(function () { lift = 0; down = finger = false; key = null; release(); }, 50);
  }
  pageOn(document, 'pointerdown', function (e) {
    var b = button(e), now = Date.now();
    if (e.button === 0 && list.contains(e.target)) { press(); finger = true; }
    late = b && (soon(moved, b, now) || soon(meant, b, now)) ? b : null;
  }, true);
  pageOn(document, 'pointerup', up, true);
  pageOn(document, 'pointercancel', up, true);
  // 🔴 A FINGER THAT WENT UP UNHEARD (let go over a scrollbar, a menu, another
  // window) would hold the page for good: a pointer that moves with nothing pressed
  // says so.
  pageOn(document, 'pointermove', function (e) { if (finger && !e.buttons) up(); }, true);
  pageOn(document, 'keydown', function (e) {
    if (!list.contains(e.target)) return;
    late = null;
    press();
    if (!e.repeat) key = { b: button(e), at: Date.now() };
  }, true);
  pageOn(document, 'keyup', up, true);
  // A key or a finger that went up elsewhere.
  pageOn(window, 'blur', up);
  pageOn(document, 'click', function (e) {
    var b = button(e), not = b && late === b;
    // No finger: a key that went down on it, or a program that reads the page out.
    if (b && !e.detail) not = soon(meant, b, key && key.b === b ? key.at : Date.now());
    late = key = null;
    if (!not) return;
    e.preventDefault();
    e.stopPropagation();
    still = true;
    clearTimeout(stillFor);
    stillFor = pageLater(function () { still = false; release(); }, STILL);
  }, true);
  // A dialog or a sheet that closed (neither event bubbles).
  pageOn(document, 'close', release, true);
  pageOn(document, 'toggle', function (e) { if (e.newState === 'closed') release(); }, true);
` + liveStreamJS(event, mark) + `  pageEvery(refresh, AGAIN);
})();
</script>`
}
