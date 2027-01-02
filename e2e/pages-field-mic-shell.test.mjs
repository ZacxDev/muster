// The shell's half of a page's field microphone (internal/pages
// field_dictate.go fieldDictateShellJS): the real script
// (e2e/testdata/pages-field-mic-shell.js, kept current by internal/pages
// TestTheFieldMicShellFixtureIsCurrent) runs against a stub document — the
// hidden mic, its box and note — a stub MutationObserver and a fake port.
//
//   - attach(port) tells the frame {on:true};
//   - on(m) presses the hidden mic ONLY for exactly {muster, op, toggle:true}:
//     an extra key, a toggle that is not true, or a disabled mic presses
//     nothing (the frame's port carries nothing else);
//   - the mic's state and note go back on every change, and a transcript
//     landing in the hidden box goes back once, the box emptied.
//
//   node --test e2e/pages-field-mic-shell.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const src = fs.readFileSync(path.join(here, 'testdata', 'pages-field-mic-shell.js'), 'utf8');

function load() {
  const observers = [];
  const el = (id) => ({
    id,
    attrs: {},
    listeners: {},
    hidden: true,
    disabled: false,
    value: '',
    textContent: '',
    clicks: 0,
    getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; },
    setAttribute(n, v) { this.attrs[n] = String(v); for (const o of observers) if (o.target === this) o.fn(); },
    addEventListener(t, fn) { (this.listeners[t] ||= []).push(fn); },
    fire(t) { for (const fn of this.listeners[t] ?? []) fn({ target: this }); },
    click() { this.clicks++; },
  });
  const btn = el('page-field-dictate-mic');
  const ta = el('page-field-dictate-text');
  const note = el('page-field-dictate-note');
  const byId = { [btn.id]: btn, [ta.id]: ta, [note.id]: note };
  const window = {};
  class MutationObserver {
    constructor(fn) { this.fn = fn; }
    observe(target) { observers.push({ target, fn: this.fn }); }
  }
  const ctx = vm.createContext({ window, document: { getElementById: (id) => byId[id] ?? null }, MutationObserver, Object, String });
  vm.runInContext(src, ctx);
  const posted = [];
  const port = { postMessage: (m) => posted.push(JSON.parse(JSON.stringify(m))) };
  const notes = () => observers.filter((o) => o.target === note).forEach((o) => o.fn());
  return { fm: window.__musterFieldMic, btn, ta, note, port, posted, notes };
}

test('the fixture is the shell script that defines the field mic', () => {
  assert.match(src, /window\.__musterFieldMic=/);
  assert.ok(load().fm, 'the script defines window.__musterFieldMic');
});

test('attach tells the frame the mic is on', () => {
  const s = load();
  s.fm.attach(s.port);
  assert.deepEqual(s.posted, [{ on: true, muster: 1, op: 'dictate' }]);
});

test('only exactly {muster, op, toggle:true} presses the hidden mic', () => {
  const s = load();
  s.fm.attach(s.port);
  // CONTROL: the one message the frame sends presses it.
  s.fm.on({ muster: 1, op: 'dictate', toggle: true });
  assert.equal(s.btn.clicks, 1, 'the toggle presses the mic');
  // Every other shape presses nothing.
  for (const m of [
    { muster: 1, op: 'dictate', toggle: true, extra: 1 },
    { muster: 1, op: 'dictate', toggle: true, act: 'toggle' },
    { muster: 1, op: 'dictate', toggle: true, id: 'm1' },
    { muster: 1, op: 'dictate', toggle: 'yes' },
    { muster: 1, op: 'dictate', toggle: 1 },
    { muster: 1, op: 'dictate' },
  ]) {
    s.fm.on(m);
    assert.equal(s.btn.clicks, 1, `pressed for ${JSON.stringify(m)}`);
  }
  s.btn.disabled = true;
  s.fm.on({ muster: 1, op: 'dictate', toggle: true });
  assert.equal(s.btn.clicks, 1, 'a disabled (busy) mic is not pressed');
});

test('state, its note and a transcript go back to the frame', () => {
  const s = load();
  s.fm.attach(s.port);
  s.posted.length = 0;
  s.btn.setAttribute('data-state', 'recording');
  assert.deepEqual(s.posted.at(-1), { state: 'recording', note: '', muster: 1, op: 'dictate' });
  s.note.hidden = false;
  s.note.textContent = 'Stopped: another mic started, so this recording was not transcribed.';
  s.btn.setAttribute('data-state', 'idle');
  assert.deepEqual(s.posted.at(-1), { state: 'idle', note: s.note.textContent, muster: 1, op: 'dictate' });
  s.ta.value = '  said aloud  ';
  s.ta.fire('input');
  assert.deepEqual(s.posted.at(-1), { text: 'said aloud', muster: 1, op: 'dictate' });
  assert.equal(s.ta.value, '', 'the hidden box is emptied');
  const n = s.posted.length;
  s.ta.value = '   ';
  s.ta.fire('input');
  assert.equal(s.posted.length, n, 'a blank box sends nothing');
});

