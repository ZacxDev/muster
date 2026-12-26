// The shell's live stream (internal/pages render.go liveJS; internal/api
// page_live.go): the real script (e2e/testdata/pages-live-shell.js, a link's,
// kept current by internal/pages TestTheLiveShellFixtureIsCurrent) runs
// against a stub document, a fake EventSource, sessionStorage and location,
// and a fake port.
//
//   - "version": the scroll is kept and the shell reloads; a reader who has
//     typed into the page (the SDK's "dirty") is shown "This page was
//     updated." with Reload instead; a pinned owner's view does nothing;
//   - after the reload: "Updated", and the kept scroll goes to the page;
//   - "data": held until the port exists, then handed on in order; a
//     malformed event is dropped.
//
//   node --test e2e/pages-live-shell.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const src = fs.readFileSync(path.join(here, 'testdata', 'pages-live-shell.js'), 'utf8');

function load({ pinned = false, stored = {} } = {}) {
  const code = pinned ? src.replace('PINNED=false', 'PINNED=true') : src;
  assert.notEqual(code.indexOf(pinned ? 'PINNED=true' : 'PINNED=false'), -1, 'the fixture names PINNED');
  const note = {
    hidden: true,
    textContent: '',
    children: [],
    appendChild(c) { this.children.push(c); },
    set textContent_(v) {},
  };
  // textContent resets the children, as the DOM does.
  let text = '';
  Object.defineProperty(note, 'textContent', { get: () => text, set: (v) => { text = String(v); note.children = []; } });
  const document = {
    querySelector: (s) => (s === '[data-live-note]' ? note : null),
    createElement: () => {
      const b = { attrs: {}, listeners: {}, textContent: '', type: '' };
      b.setAttribute = (n, v) => { b.attrs[n] = v; };
      b.addEventListener = (t, fn) => { (b.listeners[t] ||= []).push(fn); };
      return b;
    },
  };
  const store = { ...stored };
  const sessionStorage = {
    getItem: (k) => (k in store ? store[k] : null),
    setItem: (k, v) => { store[k] = String(v); },
    removeItem: (k) => { delete store[k]; },
  };
  let reloads = 0;
  const location = { pathname: '/s/T', search: '', reload: () => { reloads++; } };
  const streams = [];
  class EventSource {
    constructor(url) { this.url = url; this.listeners = {}; streams.push(this); }
    addEventListener(t, fn) { (this.listeners[t] ||= []).push(fn); }
    emit(t, data) { for (const fn of this.listeners[t] ?? []) fn({ data }); }
  }
  const window = { __musterY: () => 640 };
  const ctx = vm.createContext({ window, document, sessionStorage, location, EventSource, setTimeout: () => 0, clearTimeout: () => {}, JSON, Number, String, isFinite });
  vm.runInContext(code, ctx);
  const posted = [];
  const port = { postMessage: (m) => posted.push(JSON.parse(JSON.stringify(m))) };
  return { window, note, store, streams, port, posted, reloads: () => reloads };
}

test('it opens one stream, at the address the server wrote', () => {
  const s = load();
  assert.equal(s.streams.length, 1);
  assert.equal(s.streams[0].url, '/s/T/live?since=1');
});

test('a new version keeps the scroll and reloads', () => {
  const s = load();
  s.streams[0].emit('version', '{}');
  assert.equal(s.reloads(), 1);
  assert.equal(s.store['muster-live-y:/s/T'], '640');
});

test('a reader who typed is asked, not reloaded', () => {
  const s = load();
  s.window.__musterDirty = true;
  s.streams[0].emit('version', '{}');
  assert.equal(s.reloads(), 0);
  assert.equal(s.note.hidden, false);
  assert.equal(s.note.textContent, 'This page was updated.');
  assert.equal(s.note.children.length, 1);
  const btn = s.note.children[0];
  assert.equal(btn.textContent, 'Reload');
  btn.listeners.click[0]();
  assert.equal(s.reloads(), 1, 'Reload reloads');
});

test('a pinned owner is not moved', () => {
  const s = load({ pinned: true });
  s.streams[0].emit('version', '{"version":3}');
  assert.equal(s.reloads(), 0);
  assert.equal(s.note.hidden, true);
});

test('after the reload: Updated, and the kept scroll goes to the page once', () => {
  const s = load({ stored: { 'muster-live-y:/s/T': '640' } });
  assert.equal(s.note.hidden, false);
  assert.equal(s.note.textContent, 'Updated');
  assert.equal(s.store['muster-live-y:/s/T'], undefined, 'the kept scroll is used once');
  s.window.__musterLive(s.port);
  assert.deepEqual(s.posted, [{ muster: 1, op: 'scrollTo', y: 640 }]);
});

test('no kept scroll: no Updated, no scrollTo', () => {
  const s = load();
  assert.equal(s.note.hidden, true);
  s.window.__musterLive(s.port);
  assert.deepEqual(s.posted, []);
});

test('data waits for the port, then goes on in order; malformed is dropped', () => {
  const s = load();
  s.streams[0].emit('data', '{"key":"a","value":{"n":1}}');
  s.streams[0].emit('data', 'not json');
  s.streams[0].emit('data', '{"value":2}');
  s.streams[0].emit('data', '{"key":"b","value":null}');
  assert.deepEqual(s.posted, []);
  s.window.__musterLive(s.port);
  s.streams[0].emit('data', '{"key":"c","value":[1,2]}');
  assert.deepEqual(s.posted, [
    { muster: 1, op: 'data', key: 'a', value: { n: 1 } },
    { muster: 1, op: 'data', key: 'b', value: null },
    { muster: 1, op: 'data', key: 'c', value: [1, 2] },
  ]);
});
