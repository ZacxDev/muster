// A Rendered-view script's own cleanup (internal/ui nav_inplace.go
// pageLeaveJS, rendered as e2e/testdata/page-leave.js and kept current by
// internal/ui TestThePageLeaveFixtureIsCurrent): when the page is left in
// place (muster:page-leave), what the script bound through it is undone —
// its pagehide run first, as an unload would — and nothing else is. Run in a
// vm with a minimal window and document.
//
//   node --test e2e/nav-inplace.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const helper = fs.readFileSync(path.join(here, 'testdata', 'page-leave.js'), 'utf8');
const LEAVE = 'muster:page-leave';

// world is a fresh window; page(body) runs body as a page script — inside
// an IIFE, after the helper, as the pages carry it.
function world() {
  const win = new EventTarget();
  const doc = new EventTarget();
  const live = new Set();
  // Numeric ids, as a browser's are; unref'd, so a timer left running fails
  // its test instead of holding the run open.
  win.setInterval = (fn, ms) => { const t = setInterval(fn, ms); t.unref(); live.add(+t); return +t; };
  win.clearInterval = (id) => { live.delete(id); clearInterval(id); };
  win.hits = {};
  const ctx = vm.createContext({ window: win, document: doc, setInterval: win.setInterval, clearInterval: win.clearInterval, CustomEvent, Event });
  const page = (body) => vm.runInContext(`(function () {\n${helper}\n${body}\n})();`, ctx);
  const app = (body) => vm.runInContext(body, ctx);
  const leave = () => doc.dispatchEvent(new CustomEvent(LEAVE));
  const hit = (k) => win.hits[k] ?? 0;
  return { win, doc, page, app, leave, live, hit };
}
const fire = (t, type) => t.dispatchEvent(new Event(type));
const count = (k) => `function () { window.hits[${JSON.stringify(k)}] = (window.hits[${JSON.stringify(k)}] || 0) + 1; }`;

test("a page script's window and document listeners go with the page; a script binding directly keeps its own", () => {
  const w = world();
  w.page(`pageOn(window, 'resize', ${count('page')}); pageOn(document, 'mv-sent', ${count('doc')});`);
  w.app(`window.addEventListener('resize', ${count('app')});`);
  fire(w.win, 'resize'); fire(w.doc, 'mv-sent');
  assert.deepEqual([w.hit('page'), w.hit('doc'), w.hit('app')], [1, 1, 1]);
  w.leave();
  fire(w.win, 'resize'); fire(w.doc, 'mv-sent');
  assert.deepEqual([w.hit('page'), w.hit('doc'), w.hit('app')], [1, 1, 2]);
});

test('three visits of the same page leave ONE listener, not three', () => {
  const w = world();
  for (let i = 0; i < 3; i++) {
    w.page(`pageOn(document, 'visibilitychange', ${count('vis')});`);
    if (i < 2) w.leave();
  }
  fire(w.doc, 'visibilitychange');
  assert.equal(w.hit('vis'), 1);
});

test("the page's pagehide runs on leave as an unload that is not persisted, once, before it is removed", () => {
  const w = world();
  w.win.seen = [];
  w.page(`pageOn(window, 'pagehide', function (e) { window.seen.push('page:' + e.persisted); });`);
  w.app(`window.addEventListener('pagehide', function () { window.seen.push('app'); });`);
  w.leave();
  assert.deepEqual([...w.win.seen], ['page:false']);
  w.leave();
  fire(w.win, 'pagehide');
  assert.deepEqual([...w.win.seen], ['page:false', 'app'], 'the page\'s handler is gone; the app\'s still hears a real one');
});

test("the page's intervals are cleared on leave; a direct one runs on", () => {
  const w = world();
  w.page(`pageEvery(function () {}, 60000); pageEvery(function () {}, 60000);`);
  w.app(`window.appIv = setInterval(function () {}, 60000);`);
  assert.equal(w.live.size, 3);
  w.leave();
  assert.equal(w.live.size, 1);
  w.win.clearInterval(w.win.appIv);
});

test("the page's timeouts are cleared on leave", () => {
  const w = world();
  // A timeout clock the test drives: ids, and the callbacks still pending.
  const pending = new Map();
  let n = 0;
  const ctxSet = (fn) => { n++; pending.set(n, fn); return n; };
  const ctxClear = (id) => pending.delete(id);
  const ctx = vm.createContext({ window: w.win, document: w.doc, setTimeout: ctxSet, clearTimeout: ctxClear, setInterval: () => 0, clearInterval: () => {}, CustomEvent, Event });
  vm.runInContext(`(function () {\n${helper}\npageLater(function () {}, 1500);\n})();`, ctx);
  assert.equal(pending.size, 1, 'CONTROL: the timeout is pending');
  w.leave();
  assert.equal(pending.size, 0);
});

test('pageLeave runs any other work, newest first, after the pagehide', () => {
  const w = world();
  w.win.order = [];
  w.page(`pageLeave(function () { window.order.push('first'); });
          pageOn(window, 'pagehide', function () { window.order.push('pagehide'); });
          pageLeave(function () { window.order.push('last'); });`);
  w.leave();
  assert.deepEqual([...w.win.order], ['last', 'pagehide', 'first']);
});

test('a script that throws in its cleanup does not stop the rest', () => {
  const w = world();
  w.page(`pageOn(document, 'x', ${count('x')}); pageLeave(function () { throw new Error('boom'); });`);
  w.leave();
  fire(w.doc, 'x');
  assert.equal(w.hit('x'), 0);
});

// ---- The router stays out of the view frame (view_swap.go) ---------------
// e2e/testdata/nav-inplace.js: the router as the pages load it (internal/ui
// TestTheInPlaceNodeFixturesAreCurrent). In the frame a swap would replace
// the frame alone; the frame's own handler sends the link to the top window.
const router = fs.readFileSync(path.join(here, 'testdata', 'nav-inplace.js'), 'utf8');
function routerIn(frameElement) {
  const win = new EventTarget();
  const doc = new EventTarget();
  let clicks = 0;
  const add = doc.addEventListener.bind(doc);
  doc.addEventListener = (type, ...rest) => { if (type === 'click') clicks++; return add(type, ...rest); };
  win.frameElement = frameElement;
  vm.runInContext(router, vm.createContext({ window: win, document: doc, CustomEvent, Event, JSON }));
  return { win, clicks: () => clicks };
}

test('in the view frame the router binds nothing; at the top, and in any other frame, it does (control)', () => {
  const inView = routerIn({ hasAttribute: (n) => n === 'data-muster-view' });
  assert.equal(inView.clicks(), 0, 'the router took clicks inside the view frame');
  assert.equal(inView.win.__musterNavInPlace, undefined);
  const top = routerIn(null);
  assert.equal(top.clicks(), 1, 'CONTROL: the top window binds its click');
  const other = routerIn({ hasAttribute: () => false });
  assert.equal(other.clicks(), 1, 'CONTROL: a frame that is not the view frame is a page like any other');
});

// ---- The succession's follow stops with its page --------------------------
// e2e/testdata/succession.js: the Rendered view's succession script, as the
// page carries it. The view saw the successor proposed; a refresh then reads
// it running, which arms the 1.5 s follow to the successor's page.
const succession = fs.readFileSync(path.join(here, 'testdata', 'succession.js'), 'utf8');
function successionWorld() {
  const win = new EventTarget();
  const doc = new EventTarget();
  const el = (state) => ({ getAttribute: (n) => ({ 'data-succession': '7', 'data-succession-state': state, 'data-successor-path': '/next' })[n] ?? null });
  const box = { _cur: el('proposed'), getAttribute: (n) => (n === 'data-src' ? '/succession' : null), querySelector() { return this._cur; } };
  Object.defineProperty(box, 'innerHTML', { set(v) { box._cur = el(v); } });
  const ids = { 'mv-succession': box, 'mv-follow': { hidden: true } };
  doc.getElementById = (id) => ids[id] ?? null;
  const timers = [];
  const reads = [];
  const assigned = [];
  win.location = { assign: (p) => assigned.push(p) };
  win.top = win;
  const ctx = vm.createContext({
    window: win, document: doc, CustomEvent, Event, JSON, encodeURIComponent,
    setTimeout: (fn) => { timers.push(fn); return timers.length; },
    clearTimeout: (id) => { timers[id - 1] = null; },
    setInterval: () => 0, clearInterval: () => {},
    sessionStorage: { getItem: () => null, setItem: () => {} },
    performance: { getEntriesByType: () => [] },
    fetch: () => new Promise((resolve) => reads.push(resolve)),
  });
  vm.runInContext(succession, ctx);
  const running = () => reads.shift()({ ok: true, json: () => ({ card_html: 'running' }) });
  const tick = () => new Promise((r) => setImmediate(r));
  const fireTimers = () => timers.splice(0).forEach((fn) => fn && fn());
  const pending = () => timers.filter(Boolean).length;
  return { doc, box, running, tick, fireTimers, pending, assigned, reads };
}
const LEAVE_EV = () => new CustomEvent('muster:page-leave');

test('CONTROL: on screen, a refresh that reads the successor running follows it', async () => {
  const w = successionWorld();
  w.doc.dispatchEvent(new Event('mv-chief-sent'));
  w.running();
  for (let i = 0; i < 5; i++) await w.tick();
  w.fireTimers();
  assert.deepEqual(w.assigned, ['/next']);
});

test('a follow armed before the page is left never fires', async () => {
  const w = successionWorld();
  w.doc.dispatchEvent(new Event('mv-chief-sent'));
  w.running();
  for (let i = 0; i < 5; i++) await w.tick();
  assert.equal(w.pending(), 1, 'CONTROL: the follow is armed');
  w.doc.dispatchEvent(LEAVE_EV());
  assert.equal(w.pending(), 0, 'the follow timer is cleared, not left to fire');
  w.fireTimers();
  assert.deepEqual(w.assigned, []);
});

test('a read still in flight when the page is left arms nothing', async () => {
  const w = successionWorld();
  w.doc.dispatchEvent(new Event('mv-chief-sent'));
  w.doc.dispatchEvent(LEAVE_EV());
  w.running();
  for (let i = 0; i < 5; i++) await w.tick();
  assert.equal(w.box.querySelector().getAttribute('data-succession-state'), 'proposed', 'the left page drew nothing');
  assert.equal(w.pending(), 0, 'and armed nothing');
  w.fireTimers();
  assert.deepEqual(w.assigned, []);
});

// ---- A page left in place takes its view frame with it (view_swap.go) -----
// e2e/testdata/view-frame.js: the view switch's script, as the page carries
// it, in the TOP window, with a frame open over the page (the page's other
// children marked inert, <html data-view>).
const viewFrame = fs.readFileSync(path.join(here, 'testdata', 'view-frame.js'), 'utf8');
function el(attrs = {}) {
  return {
    attrs: { ...attrs }, inert: false, removed: false,
    hasAttribute(n) { return n in this.attrs; },
    getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; },
    setAttribute(n, v) { this.attrs[n] = String(v); },
    removeAttribute(n) { delete this.attrs[n]; },
    remove() { this.removed = true; },
  };
}
function frameWorld() {
  const win = new EventTarget();
  const doc = new EventTarget();
  const root = el({ 'data-view': 'terminal' });
  const page = el({ 'data-view-inert': '' });
  page.inert = true;
  const frame = el({ 'data-muster-view': 'terminal' });
  doc.documentElement = root;
  doc.body = { children: [page, frame] };
  doc.querySelector = (sel) => (sel.indexOf('iframe') >= 0 && !frame.removed ? frame : null);
  doc.querySelectorAll = () => [];
  doc.getElementById = () => null;
  win.frameElement = null;
  win.location = { href: 'http://x.test/mirror/view?session=a' };
  vm.runInContext(viewFrame, vm.createContext({ window: win, document: doc, location: win.location, history: { state: null, replaceState() {}, pushState() {} }, CustomEvent, Event, URL, JSON, setTimeout, clearTimeout }));
  return { doc, root, page, frame };
}

test('leaving a page in place removes its view frame and clears <html data-view> and the inert marks', () => {
  const w = frameWorld();
  assert.equal(w.frame.removed, false, 'CONTROL: the frame is there before the leave');
  w.doc.dispatchEvent(new CustomEvent('muster:page-leave'));
  assert.equal(w.frame.removed, true, 'the frame outlived its page');
  assert.equal(w.root.hasAttribute('data-view'), false, '<html data-view> outlived its page');
  assert.equal(w.page.inert, false);
  assert.equal(w.page.hasAttribute('data-view-inert'), false);
});

// ---- A Back drawn from htmx's cache gets its page's viewport back --------
// The router stashes <body>'s attributes and the viewport meta into the
// snapshot as htmx saves the page (htmx:beforeHistorySave), and puts both
// back when htmx restores that snapshot (htmx:historyRestore).
function routerWorld(viewport) {
  const win = new EventTarget();
  const doc = new EventTarget();
  const node = (tag, attrs = {}) => ({
    tagName: tag, id: '', attrs: { ...attrs },
    get attributes() { return Object.entries(this.attrs).map(([name, value]) => ({ name, value })); },
    hasAttribute(n) { return n in this.attrs; },
    getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; },
    setAttribute(n, v) { this.attrs[n] = String(v); },
    removeAttribute(n) { delete this.attrs[n]; },
    remove() { doc.body.kids = doc.body.kids.filter((k) => k !== this); },
  });
  const meta = node('META', { name: 'viewport', content: viewport });
  doc.body = node('BODY', { class: 'page-a' });
  doc.body.kids = [];
  doc.body.appendChild = (k) => doc.body.kids.push(k);
  doc.createElement = (tag) => node(tag.toUpperCase());
  doc.getElementById = (id) => doc.body.kids.find((k) => k.id === id) ?? null;
  doc.querySelector = (sel) => (sel === 'meta[name="viewport"]' ? meta : null);
  win.frameElement = null;
  vm.runInContext(router, vm.createContext({ window: win, document: doc, CustomEvent, Event, JSON }));
  return { doc, meta };
}

test("a Back from htmx's cache restores the page's viewport and body attributes", () => {
  const w = routerWorld('width=device-width, interactive-widget=resizes-content');
  w.doc.dispatchEvent(new CustomEvent('htmx:beforeHistorySave'));
  // The next page drew its own.
  w.meta.setAttribute('content', 'width=device-width');
  w.doc.body.setAttribute('class', 'page-b');
  w.doc.dispatchEvent(new CustomEvent('htmx:historyRestore'));
  assert.equal(w.meta.getAttribute('content'), 'width=device-width, interactive-widget=resizes-content');
  assert.equal(w.doc.body.getAttribute('class'), 'page-a');
  assert.equal(w.doc.getElementById('nav-body-attrs'), null, 'the stash is removed once applied');
});

// ---- A history miss on an entry that is not an in-place page reloads ------
// The view switch rewrites the address to its frame's view (a terminal), and
// htmx stamps that entry with it. A Back or Forward to it misses htmx's
// cache; htmx must reload then, never fetch the terminal into this window.
// The router tells it so on every htmx restore, by navInPlaceHref's rule:
// e2e/testdata/nav-inplace-hrefs.json is the table the Go rule is held to.
const hrefs = JSON.parse(fs.readFileSync(path.join(here, 'testdata', 'nav-inplace-hrefs.json'), 'utf8'));
function historyWorld(base) {
  const win = new EventTarget();
  const doc = new EventTarget();
  const location = { pathname: '/', search: '' };
  const htmx = { config: { refreshOnHistoryMiss: base } };
  win.frameElement = null;
  win.htmx = htmx;
  vm.runInContext(router, vm.createContext({ window: win, document: doc, location, htmx, CustomEvent, Event, JSON }));
  const pop = (href, state) => {
    const u = new URL(href, 'http://x');
    location.pathname = u.pathname;
    location.search = u.search;
    const e = new Event('popstate');
    e.state = state;
    win.dispatchEvent(e);
    return htmx.config.refreshOnHistoryMiss;
  };
  return { pop, htmx };
}

test('a restore reloads on a miss exactly where the entry is not an in-place page', () => {
  assert.ok(Object.keys(hrefs).length >= 10, 'CONTROL: the table loaded');
  assert.ok(Object.values(hrefs).includes(true) && Object.values(hrefs).includes(false), 'CONTROL: both outcomes in the table');
  const w = historyWorld(false);
  // Hash-free entries: location carries no hash, as a popstate's address
  // is read here (pathname + search).
  for (const [href, inPlace] of Object.entries(hrefs)) {
    if (href.includes('#')) continue;
    assert.equal(w.pop(href, { htmx: true }), !inPlace, `${href}: reload on a miss`);
  }
});

test("a popstate that is not htmx's leaves htmx's setting alone; a page that always reloads on a miss still does", () => {
  const w = historyWorld(false);
  assert.equal(w.pop('/mirror/terminal?host=h&session=s', null), false, 'not an htmx entry: untouched');
  assert.equal(w.pop('/mirror/terminal?host=h&session=s', { htmx: true }), true, 'CONTROL: the same entry, htmx\'s');
  const always = historyWorld(true);
  assert.equal(always.pop('/mirror/view?host=h&session=s&window=%401', { htmx: true }), true);
});
