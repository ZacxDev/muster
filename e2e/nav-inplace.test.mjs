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
