// A chat block's decisions in the content document's SDK (internal/pages
// chat.go chatJS, render.go sdkScript): the real rendered script
// (e2e/testdata/pages-chat-sdk.js, kept current by internal/pages
// TestTheChatSDKFixtureIsCurrent) runs against a stub DOM — the chat's own
// markup, which the script parses out of its BLOCKS and inserts itself — a
// fake message port and a fake clock.
//
//   - Ctrl+Enter in a chat's feedback note sends the FEEDBACK, never Approve
//     (Approve is the chat's first submit button, the one a plain form's
//     Ctrl+Enter presses); on Approve it sends Approve; anywhere else in the
//     chat it sends nothing and asks for a decision.
//   - One press SETTLES a chat (and an approval): the pressed decision reads
//     "Sending…" until the answer, then the status says "Sent: …", the
//     decision buttons are hidden and held, and a Change stands in their
//     place. A repeat press — seconds later, by tap or Ctrl+Enter — sends
//     nothing; Change gives the buttons back. A refused send gives them back
//     at once.
//
//   node --test e2e/pages-chat-sdk.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const read = (f) => fs.readFileSync(path.join(here, 'testdata', f), 'utf8');
const src = read('pages-chat-sdk.js');
// The SDK of a script-free page with a field mic in every kind of box
// (internal/pages TestTheFieldMicSDKFixtureIsCurrent): "Transcribe & send".
const micSrc = read('pages-field-mic-sdk.js');

// ---- a stub DOM: just enough of an element tree and selectors ------------
const VOID = new Set(['input', 'br', 'img', 'meta', 'hr', 'source']);
const decode = (s) => s.replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&#34;/g, '"').replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&amp;/g, '&');

class Node_ {}
class Element_ extends Node_ {
  constructor(doc, tag, attrs) {
    super();
    this.doc = doc; this.tag = tag; this.attrs = attrs; this.children = []; this.parent = null; this.listeners = {};
    this.disabled = 'disabled' in attrs; this.value = attrs.value ?? ''; this.ownText = null; this.className = attrs.class ?? '';
  }
  get tagName() { return this.tag.toUpperCase(); }
  get type() { return this.tag === 'button' ? (this.attrs.type ?? 'submit') : this.tag === 'textarea' ? 'textarea' : (this.attrs.type ?? 'text'); }
  set type(v) { this.attrs.type = String(v); }
  get parentNode() { return this.parent; }
  get id() { return this.attrs.id ?? ''; }
  get isConnected() { let e = this; while (e.parent) e = e.parent; return e.tag === 'main'; }
  dispatchEvent() { return true; }
  setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; }
  get name() { return this.attrs.name ?? ''; }
  get hidden() { return 'hidden' in this.attrs; }
  set hidden(v) { if (v) this.attrs.hidden = ''; else delete this.attrs.hidden; }
  get textContent() { return this.ownText ?? this.children.map((c) => (typeof c === 'string' ? c : c.textContent)).join(''); }
  set textContent(v) { this.ownText = String(v); this.children = []; }
  getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; }
  setAttribute(n, v) { this.attrs[n] = String(v); }
  removeAttribute(n) { delete this.attrs[n]; }
  hasAttribute(n) { return n in this.attrs; }
  addEventListener(t, fn) { (this.listeners[t] ||= []).push(fn); }
  appendChild(c) {
    if (c instanceof Fragment) { for (const k of c.children) this.appendChild(k); return c; }
    if (typeof c !== 'string') c.parent = this; this.children.push(c); return c;
  }
  insertBefore(c, ref) { this.children.unshift(c); c.parent = this; return c; }
  focus() { this.doc.active = this; }
  click() { for (const fn of this.listeners.click ?? []) fn({ target: this, preventDefault() {} }); }
  scrollIntoView() {}
  *descendants() { for (const c of this.children) if (typeof c !== 'string') { yield c; yield* c.descendants(); } }
  matches(sel) { return sel.split(',').some((s) => matchChain(this, s.trim().split(/\s+/))); }
  closest(sel) { for (let e = this; e instanceof Element_; e = e.parent) if (e.matches(sel)) return e; return null; }
  querySelectorAll(sel) { const out = []; for (const d of this.descendants()) if (d.matches(sel)) out.push(d); return out; }
  querySelector(sel) { return this.querySelectorAll(sel)[0] ?? null; }
  // a form's
  get elements() { const o = {}; for (const d of this.descendants()) if (d.attrs.name && !(d.attrs.name in o)) o[d.attrs.name] = d; return o; }
  reset() { for (const d of this.descendants()) if (d.tag === 'textarea') d.value = ''; }
  requestSubmit(sub) { this.doc.requested.push(sub ? `${sub.tag}[value=${sub.getAttribute('value')}]` : null); this.doc.dispatch('submit', { target: this, submitter: sub, preventDefault() {} }); }
}
class Fragment { constructor() { this.children = []; } }

// matchChain: the last compound matches el, and each earlier one an ancestor.
function matchChain(el, parts) {
  if (!matchCompound(el, parts[parts.length - 1])) return false;
  let rest = parts.slice(0, -1);
  for (let a = el.parent; rest.length && a instanceof Element_; a = a.parent) if (matchCompound(a, rest[rest.length - 1])) rest = rest.slice(0, -1);
  return rest.length === 0;
}
function matchCompound(el, c) {
  const m = /^([a-z0-9]*)(.*)$/.exec(c);
  if (m[1] && el.tag !== m[1]) return false;
  for (const p of m[2].matchAll(/\[([\w-]+)(?:=(?:"([^"]*)"|([^\]]*)))?\]|\.([\w-]+)|(:.*)/g)) {
    if (p[5]) throw new Error(`the stub DOM does not take ${c}`);
    if (p[4]) { if (!el.className.split(/\s+/).includes(p[4])) return false; continue; }
    if (!(p[1] in el.attrs)) return false;
    const want = p[2] ?? p[3];
    if (want !== undefined && el.attrs[p[1]] !== want) return false;
  }
  return true;
}
// parse: the content's markup as elements (its tags and text only).
function parse(doc, html) {
  const root = new Fragment();
  const stack = [root];
  const add = (n) => { const top = stack[stack.length - 1]; if (top instanceof Element_) top.appendChild(n); else { if (typeof n !== 'string') n.parent = null; top.children.push(n); } };
  for (const t of html.matchAll(/<(\/?)([a-zA-Z0-9]+)([^>]*)>|([^<]+)/g)) {
    if (t[4] !== undefined) { add(decode(t[4])); continue; }
    if (t[1]) { stack.pop(); continue; }
    const attrs = {};
    for (const a of t[3].matchAll(/([\w:-]+)(?:="([^"]*)")?/g)) attrs[a[1]] = a[2] === undefined ? '' : decode(a[2]);
    const el = new Element_(doc, t[2].toLowerCase(), attrs);
    add(el);
    if (!VOID.has(el.tag)) stack.push(el);
  }
  return root;
}

// ---- the world: window, document, the shell's port, a clock -------------
function world(script = src) {
  let now = 0;
  const timers = [];
  const listeners = { window: [], document: [] };
  class EventTarget_ {
    addEventListener(type, fn, opt) { listeners[this === win ? 'window' : 'document'].push({ type, fn, capture: opt === true || !!(opt && opt.capture) }); }
    dispatchEvent() { return true; }
  }
  class Event_ { constructor(type) { this.type = type; } stopImmediatePropagation() {} }
  const getter = (proto, name) => Object.defineProperty(proto, name, { get() { return this['_' + name]; }, configurable: true });
  class MessageEvent_ {}
  for (const n of ['source', 'data', 'ports']) getter(MessageEvent_.prototype, n);
  getter(Event_.prototype, 'target');
  class Document_ extends EventTarget_ {}
  getter(Document_.prototype, 'activeElement');
  getter(Document_.prototype, 'readyState');
  const sent = [];
  const port = { onmessage: null };
  class MessagePort_ { postMessage(m) { if (this === port) sent.push(m); } }
  const win = new EventTarget_();
  const parent = { postMessage() {} };
  const doc = new Document_();
  const main = new Element_(doc, 'main', { class: 'mp' });
  Object.assign(doc, {
    _readyState: 'complete', active: null, requested: [], scrollingElement: {},
    get _activeElement() { return this.active; },
    querySelector: (s) => (s === 'main.mp' ? main : main.querySelector(s)),
    querySelectorAll: (s) => main.querySelectorAll(s),
    getElementById: (id) => main.querySelector(`[id="${id}"]`),
    createRange: () => ({ selectNodeContents() {}, createContextualFragment: (h) => parse(doc, h) }),
    createElement: (t) => new Element_(doc, t, {}),
    // a dispatch as the browser's: window's capture listeners, then the
    // document's, then window's bubbling ones.
    dispatch(type, ev) {
      ev._target ??= ev.target;
      for (const l of listeners.window) if (l.type === type && l.capture) l.fn(ev);
      for (const l of listeners.document) if (l.type === type) l.fn(ev);
      for (const l of listeners.window) if (l.type === type && !l.capture) l.fn(ev);
    },
  });
  Object.assign(win, {
    parent, Event: Event_, Promise, Blob: class {}, navigator: { platform: 'Linux' },
    setTimeout: (fn, ms) => { timers.push({ at: now + (ms | 0), fn }); return timers.length; },
    setInterval: () => 0, clearInterval: () => {},
    requestAnimationFrame: (fn) => fn(),
  });
  // Reflect.apply on an Element getter: only tagName is read.
  const ElementProto = class {};
  Object.defineProperty(ElementProto.prototype, 'tagName', { get() { return this.tag.toUpperCase(); } });
  Object.defineProperty(ElementProto.prototype, 'scrollTop', { get() { return 0; } });
  ElementProto.prototype.closest = Element_.prototype.closest;
  ElementProto.prototype.setAttribute = Element_.prototype.setAttribute;
  ElementProto.prototype.removeAttribute = Element_.prototype.removeAttribute;
  ElementProto.prototype.getAttribute = Element_.prototype.getAttribute;
  const NodeProto = class {};
  Object.defineProperty(NodeProto.prototype, 'parentNode', { get() { return this.parent; } });
  Document_.prototype.querySelectorAll = function (s) { return this.querySelectorAll(s); };
  const sandbox = {
    window: win, document: doc, Reflect, Object, JSON, String, Array, Number, Math, Date: { now: () => now },
    setInterval: () => 0, clearInterval: () => {},
    MessagePort: MessagePort_, EventTarget: EventTarget_, Event: Event_, MessageEvent: MessageEvent_, Document: Document_,
    Element: ElementProto, Node: NodeProto, HTMLMediaElement: class { load() {} }, URL: { createObjectURL: () => 'blob:x' },
  };
  vm.runInNewContext(script, sandbox);
  // the shell hands the frame its port: the SDK takes it, then shows the page
  for (const l of listeners.window) if (l.type === 'message') l.fn({ _source: parent, _ports: [port], _data: { muster: 1, op: 'port' } });
  const sec = main.querySelector('section[data-muster-kind="chat"]');
  assert.ok(sec, 'the chat was not put in the page');
  const btn = (sel) => { const b = sec.querySelector(sel); assert.ok(b, `no ${sel}`); return b; };
  return {
    sec, doc, sent, port,
    buttons: () => sec.querySelectorAll('button'),
    approve: btn('button[name="decision"][value="approve"]'),
    dontReply: btn('button[name="decision"][value="dont_reply"]'),
    send: btn('button[name="decision"][value="feedback"]'),
    toggle: btn('[data-muster-chat-feedback]'),
    note: btn('textarea[name="feedback"]'),
    status: btn('[data-muster-status]'),
    // (JSON round trip: the script's objects are of the sandbox's realm)
    submits: () => JSON.parse(JSON.stringify(sent.filter((m) => m.op === 'submit'))),
    answer(id, ok = true) { port.onmessage({ _data: { muster: 1, id, ok } }); },
    advance(ms) {
      const until = now + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at);
        const t = timers[0];
        if (!t || t.at > until) break;
        timers.shift(); now = t.at; t.fn();
      }
      now = until;
    },
    ctrlEnter(target) { doc.dispatch('keydown', { isTrusted: true, key: 'Enter', ctrlKey: true, repeat: false, _target: target, preventDefault() {} }); },
  };
}

test('the fixture is the SDK with a chat', () => {
  assert.match(src, /function chatSent\(sec,sub\)\{/);
});

test('Ctrl+Enter in the feedback note sends the feedback, never Approve', () => {
  const w = world();
  // Approve is the chat's first submit button: what a plain form's Ctrl+Enter
  // would press.
  assert.ok(w.sec.querySelector('form[data-muster-form]').querySelector('button[type="submit"]') === w.approve, 'Approve is not the first submit button');
  w.toggle.click();
  assert.equal(w.sec.querySelector('.mp-chat-feedback').hidden, false, 'Feedback did not unfold the note');
  assert.ok(w.doc.active === w.note, 'the unfolded note did not take the keyboard');
  w.note.value = 'Say the price first.';
  w.ctrlEnter(w.note);
  assert.deepEqual(w.doc.requested, ['button[value=feedback]'], 'Ctrl+Enter in the note pressed something other than its Send');
  assert.deepEqual(w.submits().map((m) => ({ component: m.component, data: m.data })), [{ component: 'maria', data: { decision: 'feedback', feedback: 'Say the price first.' } }]);
});

test('Ctrl+Enter on Approve sends Approve; elsewhere in the chat it asks for a decision', () => {
  const w = world();
  w.ctrlEnter(w.approve);
  assert.deepEqual(w.submits().map((m) => m.data), [{ decision: 'approve' }]);
  const v = world();
  v.ctrlEnter(v.sec.querySelector('[data-muster-draft]'));
  assert.deepEqual(v.doc.requested, [], 'Ctrl+Enter on the draft pressed a button');
  assert.equal(v.submits().length, 0);
  assert.equal(v.status.textContent, 'Choose a decision.');
});

// ---- ONE PRESS SETTLES (render.go decided) --------------------------------
// press is a press of a submit button as the browser makes it: the form's
// submit event with the button as its submitter. tap is a person's own click
// (the SDK's Change takes only a trusted one).
const press = (w, btn) => w.doc.dispatch('submit', { target: btn.closest('form'), submitter: btn, preventDefault() {} });
const tap = (w, el) => w.doc.dispatch('click', { isTrusted: true, _target: el, preventDefault() {} });
const decisionButtons = (sec) => sec.querySelectorAll('button').filter((b) => !b.hasAttribute('data-muster-change'));

test('one press settles the chat: the decision reads Sending… while it is sent, then Sent, its buttons hidden and held, a Change in their place', () => {
  const w = world();
  const change = w.sec.querySelector('[data-muster-change]');
  assert.ok(change && change.hidden, 'CONTROL: the Change button is drawn, hidden');
  press(w, w.approve);
  const [m] = w.submits();
  assert.deepEqual(m.data, { decision: 'approve' });
  assert.equal(w.approve.textContent, 'Sending…', 'the pressed decision does not say it is sending');
  assert.equal(w.approve.getAttribute('aria-busy'), 'true');
  assert.ok(decisionButtons(w.sec).every((b) => b.disabled), 'the buttons were not held while sending');
  w.answer(m.id);
  assert.equal(w.approve.textContent, 'Approve', "the decision's own words did not come back");
  assert.equal(w.approve.getAttribute('aria-busy'), null);
  assert.equal(w.status.textContent, 'Sent: Approve.');
  assert.match(w.status.className, /\bmp-sent\b/);
  assert.equal(w.sec.getAttribute('data-muster-decided'), 'approve');
  assert.equal(w.sec.querySelector('.mp-buttons').hidden, true, 'the decision buttons are still shown');
  assert.equal(change.hidden, false, 'no Change in their place');
  assert.equal(change.disabled, false);
  w.advance(60_000);
  assert.ok(decisionButtons(w.sec).every((b) => b.disabled), 'a decision button came back on its own');
  assert.equal(w.sec.querySelector('.mp-buttons').hidden, true, 'the buttons came back on their own');
});

test('a repeat press of the settled decision, seconds later, sends nothing (by press and by Ctrl+Enter)', () => {
  const w = world();
  press(w, w.approve);
  w.answer(w.submits()[0].id);
  for (const ms of [2000, 3000, 8000]) {
    w.advance(ms);
    press(w, w.approve);
    w.ctrlEnter(w.approve);
  }
  press(w, w.dontReply);
  assert.equal(w.submits().length, 1, 'a settled chat sent again');
  assert.equal(w.status.textContent, 'Sent: Approve.', 'the Sent line was overwritten');
});

test('Change gives the buttons back, and the next press records another response', () => {
  const w = world();
  press(w, w.approve);
  w.answer(w.submits()[0].id);
  const change = w.sec.querySelector('[data-muster-change]');
  tap(w, change);
  assert.equal(w.sec.getAttribute('data-muster-decided'), null);
  assert.equal(w.sec.querySelector('.mp-buttons').hidden, false);
  assert.equal(change.hidden, true);
  assert.ok(decisionButtons(w.sec).every((b) => !b.disabled), 'Change did not give the buttons back');
  assert.ok(w.doc.active === w.approve, 'the first decision did not take the keyboard');
  press(w, w.dontReply);
  assert.deepEqual(w.submits().map((m) => m.data), [{ decision: 'approve' }, { decision: 'dont_reply' }]);
  w.answer(w.submits()[1].id);
  assert.equal(w.status.textContent, "Sent: Don't reply.");
  assert.equal(w.sec.getAttribute('data-muster-decided'), 'dont_reply');
});

test('a refused send gives the buttons and their words back at once, and says why (control)', () => {
  const w = world();
  press(w, w.dontReply);
  const [m] = w.submits();
  assert.deepEqual(m.data, { decision: 'dont_reply' });
  assert.equal(w.dontReply.textContent, 'Sending…');
  w.answer(m.id, false);
  assert.ok(decisionButtons(w.sec).every((b) => !b.disabled), 'a refused send held the buttons');
  assert.equal(w.dontReply.textContent, "Don't reply");
  assert.equal(w.sec.getAttribute('data-muster-decided'), null);
  assert.equal(w.sec.querySelector('[data-muster-change]').hidden, true);
  assert.match(w.status.className, /\bmp-bad\b/);
  press(w, w.dontReply);
  assert.equal(w.submits().length, 2, 'a refused send blocked the retry');
});

test('a feedback sent settles too: the note folds, Sent names Feedback', () => {
  const w = world();
  w.toggle.click();
  w.note.value = 'Say the price first.';
  press(w, w.send);
  assert.equal(w.send.textContent, 'Send', "the note's Send is not relabelled (a field mic owns its label)");
  w.answer(w.submits()[0].id);
  assert.equal(w.status.textContent, 'Sent: Feedback.');
  assert.equal(w.sec.querySelector('.mp-chat-feedback').hidden, true);
  press(w, w.send);
  assert.equal(w.submits().length, 1);
});

// ---- TRANSCRIBE & SEND (internal/pages field_dictate.go micSend) ----------
// The shell's half is played by hand: it says {on:true}, then the recorder's
// states and the transcript as fieldDictateShellJS hands them on.
const SENDL = 'Transcribe & send';
function micWorld() {
  const w = world(micSrc);
  const say = (d) => w.port.onmessage({ _data: { muster: 1, op: 'dictate', ...d } });
  say({ on: true });
  const sec = (id) => w.doc.querySelector(`section[data-muster-component="${id}"]`);
  const toggles = () => w.sent.filter((m) => m.op === 'dictate' && m.toggle === true).length;
  return {
    ...w, say, sec, toggles,
    mic: (id) => sec(id).querySelector('[data-muster-mic]'),
    // a person's own tap on a mic (the SDK takes only a trusted click)
    tap(el) { w.doc.dispatch('click', { isTrusted: true, _target: el, preventDefault() {} }); },
    // a press of a submit button, as the browser makes it: the form's submit
    // event with the button as its submitter
    press(btn) { w.doc.dispatch('submit', { target: btn.closest('form'), submitter: btn, preventDefault() {} }); },
  };
}

test('the mic fixture is the SDK with a field mic in every kind of box', () => {
  assert.match(micSrc, /function dictate\(d\)\{/);
  const w = micWorld();
  for (const id of ['ana', 'notes', 'q1', 'ship']) assert.ok(w.mic(id), `no mic in ${id}`);
});

test("chat: while the note's mic records its Send reads Transcribe & send; pressed, it transcribes, then sends the note once with the transcript", () => {
  const w = micWorld();
  const send = w.sec('ana').querySelector('button[name="decision"][value="feedback"]');
  assert.equal(send.textContent, 'Send feedback', "CONTROL: the chat's own submit_label");
  w.toggle.click();
  w.note.value = 'Ask her:';
  w.tap(w.mic('ana'));
  assert.equal(w.toggles(), 1, 'the tap started nothing');
  w.say({ state: 'opening', note: '' });
  assert.equal(send.textContent, 'Send feedback', 'relabelled before the recording started');
  w.say({ state: 'recording', note: '' });
  assert.equal(send.textContent, SENDL, 'Send was not relabelled while recording');
  assert.equal(send.disabled, false);

  w.press(send);
  assert.equal(w.submits().length, 0, 'it sent before the transcript was in');
  assert.equal(w.toggles(), 2, 'the press did not stop the recording');
  assert.equal(send.disabled, true, 'Send is not held while transcribing');
  w.press(send);
  assert.equal(w.toggles(), 2, 'a second press stopped it twice');
  w.say({ state: 'busy', note: '' });
  assert.equal(send.textContent, SENDL);
  w.say({ text: 'say the price first' });
  assert.equal(w.submits().length, 0, 'it sent before the mic was idle');
  w.say({ state: 'idle', note: '' });
  assert.deepEqual(w.submits().map((m) => ({ component: m.component, data: m.data })),
    [{ component: 'ana', data: { decision: 'feedback', feedback: 'Ask her: say the price first' } }]);
  assert.deepEqual(w.doc.requested, ['button[value=feedback]'], 'it was not sent through the note\'s own Send');
  assert.equal(send.textContent, 'Send feedback', "the chat's own label did not come back");
});

test('no transcript (silence, a failure): nothing is sent, the label and the button come back, the note says why', () => {
  const w = micWorld();
  const send = w.sec('ana').querySelector('button[name="decision"][value="feedback"]');
  w.toggle.click();
  w.note.value = 'draft';
  w.tap(w.mic('ana'));
  w.say({ state: 'recording', note: '' });
  w.press(send);
  w.say({ state: 'busy', note: '' });
  w.say({ state: 'idle', note: 'Nothing was heard.' });
  assert.equal(w.submits().length, 0, 'it sent without a transcript');
  assert.deepEqual(w.doc.requested, []);
  assert.equal(send.textContent, 'Send feedback');
  assert.equal(send.disabled, false, 'Send stayed disabled');
  assert.equal(w.note.value, 'draft');
  assert.equal(w.sec('ana').querySelector('[data-muster-mic-note]').textContent, 'Nothing was heard.');
});

test("the mic's own second tap still only inserts, and gives Send its words back", () => {
  const w = micWorld();
  const send = w.sec('notes').querySelector('button[type="submit"]');
  const ta = w.sec('notes').querySelector('textarea');
  w.tap(w.mic('notes'));
  w.say({ state: 'recording', note: '' });
  assert.equal(send.textContent, SENDL);
  w.tap(w.mic('notes'));
  assert.equal(w.toggles(), 2);
  w.say({ state: 'busy', note: '' });
  assert.equal(send.textContent, 'Send', 'the label stayed after the mic itself stopped it');
  w.say({ text: 'only inserted' });
  w.say({ state: 'idle', note: '' });
  assert.equal(ta.value, 'only inserted');
  assert.equal(w.submits().length, 0, 'the mic sent');
  assert.equal(send.disabled, false);
});

test("a form's and a question's own send button, by click and by Ctrl+Enter, send the fields with the transcript after the box's text", () => {
  const w = micWorld();
  const send = w.sec('notes').querySelector('button[type="submit"]');
  w.tap(w.mic('notes'));
  w.say({ state: 'recording', note: '' });
  w.press(send);
  w.say({ state: 'busy', note: '' });
  w.say({ text: 'form words' });
  w.say({ state: 'idle', note: '' });
  assert.deepEqual(w.submits().map((m) => ({ component: m.component, data: m.data })), [{ component: 'notes', data: { fields: { why: 'form words' } } }]);
  assert.equal(send.textContent, 'Send');

  const v = micWorld();
  const qs = v.sec('q1').querySelector('button[type="submit"]');
  const qa = v.sec('q1').querySelector('textarea');
  qa.value = 'first';
  qa.setSelectionRange(0, 0); // the caret at the START: the transcript still goes after
  v.tap(v.mic('q1'));
  v.say({ state: 'recording', note: '' });
  assert.equal(qs.textContent, SENDL);
  v.ctrlEnter(qa);
  assert.equal(v.submits().length, 0, 'Ctrl+Enter sent before the transcript was in');
  assert.equal(v.toggles(), 2, 'Ctrl+Enter did not stop the recording');
  v.say({ state: 'busy', note: '' });
  v.say({ text: 'second' });
  v.say({ state: 'idle', note: '' });
  assert.deepEqual(v.submits().map((m) => m.data), [{ answer: 'first second' }]);
  assert.equal(qs.textContent, 'Answer', "the question's own submit_label did not come back");
});

test("an approval's comment has no one send button: Approve and Decline keep their words and send as ever", () => {
  const w = micWorld();
  const approve = w.sec('ship').querySelector('button[value="approve"]');
  w.tap(w.mic('ship'));
  w.say({ state: 'recording', note: '' });
  assert.deepEqual(w.sec('ship').querySelectorAll('button[type="submit"]').map((b) => b.textContent), ['Approve', 'Decline']);
  w.press(approve);
  assert.deepEqual(w.submits().map((m) => m.data), [{ decision: 'approve' }], 'Approve did not send as ever');
  assert.equal(w.toggles(), 1, 'Approve stopped the recording');
});

test('an approval settles on one press too: Sent, Change, and a repeat press sends nothing', () => {
  const w = micWorld();
  const ship = w.sec('ship');
  const approve = ship.querySelector('button[value="approve"]');
  w.press(approve);
  assert.equal(approve.textContent, 'Sending…');
  w.answer(w.submits()[0].id);
  assert.equal(ship.querySelector('[data-muster-status]').textContent, 'Sent: Approve.');
  assert.equal(ship.getAttribute('data-muster-decided'), 'approve');
  assert.equal(ship.querySelector('.mp-buttons').hidden, true);
  w.advance(10_000);
  w.press(approve);
  assert.equal(w.submits().length, 1, 'a settled approval sent again');
  w.tap(ship.querySelector('[data-muster-change]'));
  w.press(ship.querySelector('button[value="decline"]'));
  assert.deepEqual(w.submits().map((m) => m.data), [{ decision: 'approve' }, { decision: 'decline' }]);
});
