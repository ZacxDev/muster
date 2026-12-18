// The page scope of the sidebar's in-place navigation (internal/ui
// nav_inplace.go, rendered as e2e/testdata/nav-inplace.js and kept current by
// internal/ui TestTheNavInPlaceScriptFixtureIsCurrent): what a page-scoped
// script binds outside its own elements is released when the page is left,
// and nothing else is. Run in a vm with a minimal DOM: one window, one
// document, a <body>, and the script tags whose currentScript says which
// page script is running.
//
//   node --test e2e/nav-inplace.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const src = fs.readFileSync(path.join(here, 'testdata', 'nav-inplace.js'), 'utf8');

// world builds a fresh window with the script installed, and returns it with
// run(code, scoped): code run as a page script, tagged data-page-scoped or not.
function world() {
  class ET extends EventTarget {}
  class El extends ET {
    constructor(attrs = {}) { super(); this.attrs = attrs; }
    hasAttribute(n) { return n in this.attrs; }
    getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; }
  }
  const timers = { live: new Set() };
  const win = new ET();
  const doc = new ET();
  doc.body = new El();
  doc.documentElement = new El();
  doc.currentScript = null;
  doc.getElementById = () => null;
  doc.querySelectorAll = () => [];
  // Numeric ids, as a browser's are; unref'd, so a timer a broken scope
  // leaves running fails its test instead of holding the run open.
  const num = (t) => { t.unref(); return +t; };
  win.setTimeout = (fn, ms) => { const id = num(setTimeout(() => { timers.live.delete(id); fn(); }, ms)); timers.live.add(id); return id; };
  win.clearTimeout = (id) => { timers.live.delete(id); clearTimeout(id); };
  win.setInterval = (fn, ms) => { const id = num(setInterval(fn, ms)); timers.live.add(id); return id; };
  win.clearInterval = (id) => { timers.live.delete(id); clearInterval(id); };
  win.closed = [];
  win.WebSocket = class { constructor(u) { this.url = u; this.readyState = 1; } close() { this.readyState = 3; win.closed.push(this.url); } };
  win.EventSource = class { constructor(u) { this.url = u; this.readyState = 1; } close() { this.readyState = 2; win.closed.push(this.url); } };
  win.MutationObserver = class { constructor() { this.on = true; } disconnect() { this.on = false; } };
  const sandbox = { window: win, document: doc, EventTarget: ET, Element: El, Event, CustomEvent, Proxy, Reflect, WeakMap, JSON, console };
  vm.createContext(sandbox);
  vm.runInContext(src, sandbox);
  const run = (code, scoped) => {
    doc.currentScript = scoped ? new El({ 'data-page-scoped': '' }) : new El();
    try { vm.runInContext(code, sandbox); } finally { doc.currentScript = null; }
  };
  return { win, doc, run, timers, P: win.__musterPage };
}

const fire = (t, type, init) => t.dispatchEvent(init ? new CustomEvent(type, init) : new Event(type));

test('the script installs its page scope once (positive control)', () => {
  const w = world();
  assert.equal(typeof w.P.leave, 'function');
  const again = w.P;
  vm.runInContext(src, vm.createContext({ window: w.win, document: w.doc }));
  assert.equal(w.win.__musterPage, again, 'a second run keeps the first scope');
});

test("a page script's window and document listeners are released when the page is left; another script's are not", () => {
  const w = world();
  w.win.hits = { page: 0, app: 0, doc: 0 };
  w.run(`window.addEventListener('resize', function () { window.hits.page++; });
         document.addEventListener('mv-sent', function () { window.hits.doc++; });`, true);
  w.run(`window.addEventListener('resize', function () { window.hits.app++; });`, false);
  fire(w.win, 'resize'); fire(w.doc, 'mv-sent');
  assert.deepEqual({ ...w.win.hits }, { page: 1, app: 1, doc: 1 });
  w.P.leave();
  fire(w.win, 'resize'); fire(w.doc, 'mv-sent');
  assert.deepEqual({ ...w.win.hits }, { page: 1, app: 2, doc: 1 });
});

test('three hops of the same page leave ONE listener, not three', () => {
  const w = world();
  w.win.hits = 0;
  for (let i = 0; i < 3; i++) {
    w.run(`document.addEventListener('visibilitychange', function () { window.hits++; });`, true);
    if (i < 2) w.P.leave();
  }
  fire(w.doc, 'visibilitychange');
  assert.equal(w.win.hits, 1);
});

test('what a page-scoped listener binds when it runs later is the page\'s too', () => {
  const w = world();
  w.win.hits = 0;
  w.run(`document.addEventListener('DOMContentLoaded', function () {
           window.addEventListener('keydown', function () { window.hits++; });
         });`, true);
  fire(w.doc, 'DOMContentLoaded');
  fire(w.win, 'keydown');
  assert.equal(w.win.hits, 1);
  w.P.leave();
  fire(w.win, 'keydown');
  assert.equal(w.win.hits, 1, 'the nested listener outlived the page');
});

test("the page's pagehide runs once on leave, as an unload that is not persisted; nobody else's does", () => {
  const w = world();
  w.win.seen = [];
  w.run(`window.addEventListener('pagehide', function (e) { window.seen.push('page:' + !!e.persisted); });`, true);
  w.run(`window.addEventListener('pagehide', function () { window.seen.push('app'); });`, false);
  w.P.leave();
  assert.deepEqual([...w.win.seen], ['page:false']);
  w.P.leave();
  assert.deepEqual([...w.win.seen], ['page:false'], 'a second leave runs nothing of the first page');
});

test('a page removing its own listener still can', () => {
  const w = world();
  w.win.hits = 0;
  w.run(`window.f = function () { window.hits++; }; window.addEventListener('resize', window.f);`, true);
  w.run(`window.removeEventListener('resize', window.f);`, false);
  fire(w.win, 'resize');
  assert.equal(w.win.hits, 0);
});

test("the page's intervals and timeouts are cleared on leave; another script's run on", () => {
  const w = world();
  w.run(`window.pageIv = window.setInterval(function () {}, 60000); window.pageTo = window.setTimeout(function () {}, 60000);`, true);
  w.run(`window.appIv = window.setInterval(function () {}, 60000);`, false);
  assert.equal(w.timers.live.size, 3);
  w.P.leave();
  assert.equal(w.timers.live.size, 1, 'only the untagged interval is left');
  w.win.clearInterval(w.win.appIv);
});

test("the page's sockets, its streams and its observers are closed on leave", () => {
  const w = world();
  w.run(`window.mo = new window.MutationObserver(function () {}); window.es = new window.EventSource('/events');
         window.ws = new window.WebSocket('/mirror/view/ws');`, true);
  // The snapshot store's warming socket and the shell's stream are the
  // window's, not the page's.
  w.run(`window.warm = new window.WebSocket('/mirror/view/ws?warm=1'); window.appEs = new window.EventSource('/app-events');`, false);
  assert.ok(w.win.ws instanceof w.win.WebSocket, 'a tracked socket is still a WebSocket');
  w.P.leave();
  assert.deepEqual([...w.win.closed].sort(), ['/events', '/mirror/view/ws']);
  assert.equal(w.win.mo.on, false);
  assert.equal(w.win.warm.readyState, 1, "an untagged script's socket is not the page's");
  assert.equal(w.win.appEs.readyState, 1, "an untagged script's stream is not the page's");
});

test('leave tells the page it is being left, before it releases anything', () => {
  const w = world();
  w.win.order = [];
  w.run(`document.addEventListener('muster:page-leave', function () { window.order.push('leave'); });
         window.addEventListener('pagehide', function () { window.order.push('pagehide'); });`, true);
  w.P.leave();
  assert.deepEqual([...w.win.order], ['leave', 'pagehide']);
});

test("the view's shared stream singleton is reset with the page", () => {
  const w = world();
  let reset = 0;
  w.win.musterViewStream = { reset: () => reset++ };
  w.P.leave();
  assert.equal(reset, 1);
});
