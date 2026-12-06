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
// And the owner's Feedback panel (internal/pages feedback.go feedbackScript;
// the real script, e2e/testdata/pages-feedback-shell.js, kept current by
// TestTheFeedbackShellFixtureIsCurrent): while its mic records, Send reads
// "Transcribe & send"; pressed, it stops the mic and posts the box once the
// transcript is in — never without one; the mic's own tap only inserts.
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

// ---- the Feedback panel's Transcribe & send --------------------------------
const fbSrc = fs.readFileSync(path.join(here, 'testdata', 'pages-feedback-shell.js'), 'utf8');

function panel({ mic = true } = {}) {
  const observers = [];
  const el = (sel, extra = {}) => ({
    sel, attrs: {}, listeners: {}, hidden: false, disabled: false, value: '', textContent: '', clicks: 0, ...extra,
    getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; },
    setAttribute(n, v) { this.attrs[n] = String(v); for (const o of observers) if (o.target === this) o.fn(); },
    addEventListener(t, fn) { (this.listeners[t] ||= []).push(fn); },
    fire(t, ev = {}) { for (const fn of this.listeners[t] ?? []) fn({ target: this, preventDefault() {}, ...ev }); },
    click() { this.clicks++; this.fire('click'); },
    focus() {},
    setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; },
  });
  const parts = {
    '[data-feedback-text]': el('ta'),
    '[data-feedback-send]': el('send', { textContent: 'Send', disabled: true }),
    '[data-feedback-close]': el('x'),
    '[data-feedback-status]': el('st'),
    '[data-feedback-count]': el('cnt'),
  };
  if (mic) parts['[data-dictate]'] = el('mic', { attrs: { 'data-state': 'idle' } });
  const box = el('box', { hidden: true, querySelector: (s) => parts[s] ?? (s === '[data-dictate][data-state=recording]' && parts['[data-dictate]']?.attrs['data-state'] === 'recording' ? parts['[data-dictate]'] : null) });
  const pill = el('pill');
  const posts = [];
  const fetch = (url, o) => { posts.push({ url, body: JSON.parse(o.body) }); return new Promise(() => {}); };
  class MutationObserver { constructor(fn) { this.fn = fn; } observe(target) { observers.push({ target, fn: this.fn }); } }
  vm.runInContext(fbSrc, vm.createContext({
    document: { querySelector: (s) => (s === '[data-feedback-pill]' ? pill : null), getElementById: (id) => (id === 'page-feedback' ? box : null) },
    MutationObserver, fetch, JSON, String,
  }));
  const ta = parts['[data-feedback-text]'];
  return {
    pill, box, ta, posts, send: parts['[data-feedback-send]'], mic: parts['[data-dictate]'],
    // the recorder inserting a transcript at the caret (internal/ui insert)
    insert(t) {
      const a = typeof ta.selectionStart === 'number' ? ta.selectionStart : ta.value.length;
      const before = ta.value.slice(0, a), after = ta.value.slice(a);
      ta.value = before + (before && !/\s$/.test(before) ? ' ' : '') + t + (after && !/^\s/.test(after) ? ' ' : '') + after;
      ta.fire('input');
    },
  };
}
const SENDL = 'Transcribe & send';

test('the panel fixture is the Feedback panel script', () => {
  assert.match(fbSrc, /data-feedback-send/);
  assert.match(fbSrc, /POST="\/pages\/7\/versions\/2\/feedback"/);
});

test("Feedback panel: while the mic records Send reads Transcribe & send; pressed, it stops the mic and posts the transcript once", () => {
  const p = panel();
  p.pill.click();
  assert.equal(p.send.disabled, true, 'CONTROL: an empty box has no Send');
  p.mic.setAttribute('data-state', 'recording');
  assert.equal(p.send.textContent, SENDL, 'Send was not relabelled while recording');
  assert.equal(p.send.disabled, false, 'Transcribe & send is disabled on an empty box');
  p.send.click();
  assert.equal(p.mic.clicks, 1, 'the press did not stop the recording');
  assert.equal(p.send.disabled, true, 'Send is not held while transcribing');
  assert.deepEqual(p.posts, [], 'it posted before the transcript was in');
  p.send.click();
  assert.equal(p.mic.clicks, 1, 'a second press stopped it twice');
  p.mic.setAttribute('data-state', 'busy');
  p.insert('from the mic');
  assert.deepEqual(p.posts, [], 'it posted before the mic was idle');
  p.mic.setAttribute('data-state', 'idle');
  assert.deepEqual(p.posts, [{ url: '/pages/7/versions/2/feedback', body: { text: 'from the mic' } }]);
  assert.equal(p.send.textContent, 'Send', "Send's own label did not come back");
});

test('Feedback panel: no transcript, nothing posted; Ctrl+Enter is the same press, the transcript after the typed text', () => {
  const p = panel();
  p.pill.click();
  p.ta.value = 'typed';
  p.ta.fire('input');
  p.mic.setAttribute('data-state', 'recording');
  p.box.fire('keydown', { key: 'Enter', ctrlKey: true, target: p.ta });
  assert.equal(p.mic.clicks, 1, 'Ctrl+Enter did not stop the recording');
  assert.deepEqual(p.posts, [], 'Ctrl+Enter posted before the transcript');
  p.mic.setAttribute('data-state', 'busy');
  p.mic.setAttribute('data-state', 'idle');
  assert.deepEqual(p.posts, [], 'it posted without a transcript');
  assert.equal(p.send.textContent, 'Send');
  assert.equal(p.send.disabled, false, 'the typed box lost its Send');
  // With a transcript, it goes AFTER the typed text whatever the caret.
  p.ta.setSelectionRange(0, 0);
  p.mic.setAttribute('data-state', 'recording');
  p.box.fire('keydown', { key: 'Enter', ctrlKey: true, target: p.ta });
  p.mic.setAttribute('data-state', 'busy');
  p.insert('from the mic');
  p.mic.setAttribute('data-state', 'idle');
  assert.deepEqual(p.posts.map((x) => x.body), [{ text: 'typed from the mic' }]);
});

test("Feedback panel: the mic's own tap only inserts; no mic, no relabel", () => {
  const p = panel();
  p.pill.click();
  p.mic.setAttribute('data-state', 'recording');
  p.mic.click();
  p.mic.setAttribute('data-state', 'busy');
  assert.equal(p.send.textContent, 'Send', 'the label stayed after the mic itself stopped it');
  p.insert('only inserted');
  p.mic.setAttribute('data-state', 'idle');
  assert.deepEqual(p.posts, [], 'the mic posted');
  assert.equal(p.ta.value, 'only inserted');
  const l = panel({ mic: false });
  l.pill.click();
  l.ta.value = 'x';
  l.ta.fire('input');
  l.send.click();
  assert.deepEqual(l.posts, [{ url: '/pages/7/versions/2/feedback', body: { text: 'x' } }], 'CONTROL: Send posts at once without a mic');
  assert.equal(l.send.textContent, 'Send');
});
