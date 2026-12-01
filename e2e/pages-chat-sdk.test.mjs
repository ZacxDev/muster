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
//   - After a send is answered, the chat's buttons stay disabled for the
//     landing window (landMs, 500 ms) and only then come back, so a double
//     tap records once.
//
//   node --test e2e/pages-chat-sdk.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const src = fs.readFileSync(path.join(here, 'testdata', 'pages-chat-sdk.js'), 'utf8');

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
function world() {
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
    window: win, document: doc, Reflect, Object, JSON, String, Array, Date: { now: () => now },
    MessagePort: MessagePort_, EventTarget: EventTarget_, Event: Event_, MessageEvent: MessageEvent_, Document: Document_,
    Element: ElementProto, Node: NodeProto, HTMLMediaElement: class { load() {} }, URL: { createObjectURL: () => 'blob:x' },
  };
  vm.runInNewContext(src, sandbox);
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

test('after a send is answered the chat holds its buttons for the landing window', () => {
  const w = world();
  w.doc.dispatch('submit', { target: w.approve.closest('form'), submitter: w.approve, preventDefault() {} });
  const [m] = w.submits();
  assert.deepEqual(m.data, { decision: 'approve' });
  assert.ok(w.buttons().length === 4 && w.buttons().every((b) => b.disabled), 'the buttons were not held while sending');
  w.answer(m.id);
  assert.equal(w.status.textContent, 'Sent: Approve.');
  assert.equal(w.sec.getAttribute('data-muster-decided'), 'approve');
  assert.ok(w.buttons().every((b) => b.disabled), 'a button came back as soon as the send was answered');
  w.advance(499);
  assert.ok(w.buttons().every((b) => b.disabled), 'a button came back before the landing window ended');
  w.advance(1);
  assert.ok(w.buttons().every((b) => !b.disabled), 'the buttons did not come back after the landing window');
});

test('a refused send gives the buttons back at once (control)', () => {
  const w = world();
  w.doc.dispatch('submit', { target: w.dontReply.closest('form'), submitter: w.dontReply, preventDefault() {} });
  const [m] = w.submits();
  assert.deepEqual(m.data, { decision: 'dont_reply' });
  w.answer(m.id, false);
  assert.ok(w.buttons().every((b) => !b.disabled), 'a refused send held the buttons');
  assert.equal(w.sec.getAttribute('data-muster-decided'), null);
});
