// The shell's live stream (internal/pages render.go liveJS; internal/api
// page_live.go): the real script (e2e/testdata/pages-live-shell.js, a link's,
// kept current by internal/pages TestTheLiveShellFixtureIsCurrent) runs
// against a stub document (with its visibility), a fake EventSource, fake
// timers and clock, sessionStorage and location, and a fake port.
//
//   - "version": the scroll is kept and the shell reloads — at most once per
//     30 s, a sooner version waiting for the rest of the gap (one reload for
//     all of them); a reader who has typed into the page (the SDK's "dirty")
//     is shown "This page was updated." with Reload instead; a pinned
//     owner's view does nothing;
//   - after the reload: "Updated", and the kept scroll goes to the page;
//   - "data": held until the port exists, then handed on in order; a
//     malformed event is dropped;
//   - the stream is open only while the tab is visible, and one the browser
//     gave up on (CLOSED) is reopened after a backoff.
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
const KEY = 'muster-live-y:/s/T';

function load({ pinned = false, stored = {}, hidden = false, now = 1_000_000 } = {}) {
  const code = pinned ? src.replace('PINNED=false', 'PINNED=true') : src;
  assert.notEqual(code.indexOf(pinned ? 'PINNED=true' : 'PINNED=false'), -1, 'the fixture names PINNED');
  const note = { hidden: true, children: [], appendChild(c) { this.children.push(c); } };
  let text = '';
  Object.defineProperty(note, 'textContent', { get: () => text, set: (v) => { text = String(v); note.children = []; } });
  const docListeners = {};
  const document = {
    visibilityState: hidden ? 'hidden' : 'visible',
    querySelector: (s) => (s === '[data-live-note]' ? note : null),
    addEventListener: (t, fn) => { (docListeners[t] ||= []).push(fn); },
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
  const clock = { now };
  const timers = [];
  const setTimeout = (fn, ms) => { timers.push({ fn, at: clock.now + ms, live: true }); return timers.length; };
  const clearTimeout = (id) => { if (id && timers[id - 1]) timers[id - 1].live = false; };
  const advance = (ms) => {
    clock.now += ms;
    for (const t of timers) if (t.live && t.at <= clock.now) { t.live = false; t.fn(); }
  };
  const streams = [];
  class EventSource {
    constructor(url) { this.url = url; this.listeners = {}; this.readyState = 0; this.closed = false; streams.push(this); }
    addEventListener(t, fn) { (this.listeners[t] ||= []).push(fn); }
    emit(t, data) { for (const fn of this.listeners[t] ?? []) fn({ data }); }
    close() { this.closed = true; this.readyState = 2; }
  }
  const window = { __musterY: () => 640 };
  const ctx = vm.createContext({
    window, document, sessionStorage, location, EventSource, setTimeout, clearTimeout,
    Date: { now: () => clock.now }, Math, JSON, Number, String, isFinite,
  });
  vm.runInContext(code, ctx);
  const posted = [];
  const port = { postMessage: (m) => posted.push(JSON.parse(JSON.stringify(m))) };
  const show = (state) => { document.visibilityState = state; for (const fn of docListeners.visibilitychange ?? []) fn(); };
  return { window, note, store, streams, port, posted, reloads: () => reloads, advance, show };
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
  assert.equal(s.store[KEY], '640');
  assert.equal(s.store[KEY + ':at'], '1000000');
});

test('a version within 30 s of the last reload waits for the rest of the gap, and many are one reload', () => {
  const s = load({ stored: { [KEY + ':at']: String(1_000_000 - 10_000) } });
  s.streams[0].emit('version', '{}');
  s.streams[0].emit('version', '{}');
  assert.equal(s.reloads(), 0, 'not yet: 10 s since the last');
  s.advance(19_999);
  assert.equal(s.reloads(), 0);
  s.advance(1);
  assert.equal(s.reloads(), 1, 'one reload, 30 s after the last');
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
  s.advance(60_000);
  assert.equal(s.reloads(), 0);
  assert.equal(s.note.hidden, true);
});

test('after the reload: Updated, and the kept scroll goes to the page once', () => {
  const s = load({ stored: { [KEY]: '640' } });
  assert.equal(s.note.hidden, false);
  assert.equal(s.note.textContent, 'Updated');
  assert.equal(s.store[KEY], undefined, 'the kept scroll is used once');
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

test('a hidden tab holds no stream: opened when shown, closed when hidden', () => {
  const s = load({ hidden: true });
  assert.equal(s.streams.length, 0, 'none while hidden');
  s.show('visible');
  assert.equal(s.streams.length, 1);
  s.show('hidden');
  assert.equal(s.streams[0].closed, true);
  s.show('visible');
  assert.equal(s.streams.length, 2, 'a new stream when shown again');
});

test('a stream the browser gave up on is reopened after a backoff', () => {
  const s = load();
  const first = s.streams[0];
  first.readyState = 0; // reconnecting: the browser's own retry, nothing to do
  first.emit('error');
  assert.equal(s.streams.length, 1);
  first.readyState = 2; // CLOSED: given up
  first.emit('error');
  assert.equal(s.streams.length, 1, 'not at once');
  s.advance(5_000);
  assert.equal(s.streams.length, 2, 'reopened within the first backoff (2.5 to 5 s)');
  s.streams[1].readyState = 2;
  s.streams[1].emit('error');
  s.advance(4_999);
  assert.ok(s.streams.length <= 3);
  s.advance(5_001);
  assert.equal(s.streams.length, 3, 'reopened within the doubled backoff (5 to 10 s)');
});
