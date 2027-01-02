// A session view's chief strip answering the chief's question card
// (internal/ui viewChiefScript + ownerAskWireJS). The real rendered script
// (e2e/testdata/view-chief-strip.js, kept current by internal/ui
// TestTheViewChiefScriptFixtureIsCurrent) runs against a stub DOM and a fetch
// whose answers the test decides:
//
//   - a stored card posts to EXACTLY the route the server drew on it, with the
//     answer route's fields (option, answer, note) and header;
//   - a 403 asking for a step-up runs "Confirm it's you" and posts once more,
//     and only once;
//   - a stored card with no route sends nothing (a line would settle nothing);
//   - a card bound to no ask is a line through the view's chief door;
//   - a refusal gives the card back with a sentence.
//
//   node --test e2e/view-chief-strip.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const src = fs.readFileSync(path.join(here, 'testdata', 'view-chief-strip.js'), 'utf8');

// A route no script could build: it shares nothing with the real one.
const ROUTE = '/e2e-strip-route/xq7/go';
const CHIEF = '/mirror/view/chief?host=tower&session=w&window=%401';
const NOT_SENT = "That answer was not sent. Answer it in your chief's chat.";
const NO_ROUTE = "This question can't be answered here right now: answer it in your chief's chat.";

function el(attrs = {}) {
  return {
    attrs: { ...attrs },
    listeners: {},
    children: [],
    disabled: false,
    textContent: '',
    getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; },
    setAttribute(n, v) { this.attrs[n] = String(v); },
    removeAttribute(n) { delete this.attrs[n]; },
    hasAttribute(n) { return n in this.attrs; },
    addEventListener(t, fn) { (this.listeners[t] ||= []).push(fn); },
    dispatchEvent() { return true; },
    appendChild(c) { this.children.push(c); return c; },
  };
}

// world runs the script with the strip in chief mode, and answers each POST
// from `answers` in turn (default 200).
function world({ answers = [], stepUp = true } = {}) {
  const posts = [];
  const gets = [];
  const ids = {
    'mv-compose': el(),
    'mv-form': el({ action: '/mirror/view/send?host=tower&session=w&window=%401' }),
    'mv-input': el({ placeholder: 'Message', 'aria-label': 'Message' }),
    'mv-to': el(),
    'mv-to-chief': el({ 'data-mode-key': 'k' }),
    'mv-send-chief': el({ formaction: CHIEF }),
    'mv-chief-log': el({ 'data-src': '/mirror/view/chief/log?x=1' }),
  };
  const hidden = [
    { name: 'host', value: 'tower' },
    { name: 'session', value: 'w' },
    { name: 'window', value: '@1' },
    { name: 'nonce', value: 'composer-nonce' },
  ];
  ids['mv-form'].querySelectorAll = (sel) => (sel === 'input[type=hidden]' ? hidden : []);
  const su = { stale: 0, asked: [], fresh: () => false };
  su.ask = (w, ok, cancel) => su.asked.push({ ok, cancel });
  su.stale = () => { su.staleCalls = (su.staleCalls || 0) + 1; };
  const queue = [...answers];
  const sandbox = {
    window: stepUp ? { musterStepUp: su } : {},
    document: {
      hidden: false,
      getElementById: (id) => ids[id] || null,
      addEventListener() {},
      createElement: () => el(),
    },
    localStorage: { getItem: (k) => (k === 'k' ? 'chief' : null), setItem() {}, removeItem() {} },
    setInterval: () => 1,
    clearInterval() {},
    URLSearchParams,
    Event: class { constructor(t) { this.type = t; } },
    fetch: (url, opts = {}) => {
      if ((opts.method || 'GET') === 'GET') {
        gets.push(url);
        return Promise.resolve({ ok: true, status: 204, headers: { get: () => null }, text: async () => '' });
      }
      posts.push({ url, headers: { ...opts.headers }, body: new URLSearchParams(opts.body) });
      const a = queue.shift() || { status: 200 };
      const h = a.headers || {};
      return Promise.resolve({
        ok: a.status >= 200 && a.status < 300,
        status: a.status,
        headers: { get: (n) => h[n] ?? null },
        text: async () => a.body || '',
      });
    },
  };
  vm.runInNewContext(src, sandbox);
  assert.equal(ids['mv-to-chief'].checked, true, 'CONTROL: the strip is not in chief mode');
  const log = ids['mv-chief-log'];
  assert.ok((log.listeners.submit || []).length > 0, 'CONTROL: nothing listens for the card\'s submit on the strip');
  return { posts, gets, log, su };
}

// card is a waiting question card in the strip: picks ticked, typed in Other.
function card({ ask = 0, route = '', picks = [], typed = '' } = {}) {
  const attrs = { 'data-owner-ask': '', 'data-owner-ask-state': 'waiting' };
  if (ask) attrs['data-owner-ask-id'] = String(ask);
  if (route) attrs['data-owner-ask-answer-path'] = route;
  const c = el(attrs);
  const controls = [el(), el(), el()];
  const error = { el: null };
  c.querySelectorAll = (sel) => (sel === 'button, input, textarea' ? controls : []);
  c.querySelector = (sel) => (sel === '[data-owner-ask-error]' ? error.el : null);
  c.appendChild = (e) => { error.el = e; return e; };
  const other = { value: typed };
  const form = {
    closest: (sel) => (sel === '[data-owner-ask-form]' ? form : sel === '[data-owner-ask]' ? c : null),
    querySelector: (sel) => (sel === '[data-owner-ask-other]' ? other : null),
    querySelectorAll: (sel) => (sel === '[data-owner-ask-check]:checked' ? picks.map((value) => ({ value })) : []),
  };
  return { c, form, controls, error: () => (error.el ? error.el.textContent : '') };
}

function submit(log, form) {
  let prevented = false;
  for (const fn of log.listeners.submit) fn({ target: form, preventDefault: () => { prevented = true; } });
  return prevented;
}

const settle = async () => { for (let i = 0; i < 10; i++) await new Promise((r) => setImmediate(r)); };

test('a stored card posts to EXACTLY the route on the card, with option and the asks-card header', async () => {
  const w = world();
  const k = card({ ask: 77, route: ROUTE, picks: ['The schema check'] });
  assert.equal(submit(w.log, k.form), true, 'the native submit was not stopped');
  await settle();
  assert.equal(w.posts.length, 1);
  const p = w.posts[0];
  assert.equal(p.url, ROUTE, 'the strip posted somewhere other than the route the server drew');
  assert.deepEqual(p.body.getAll('option'), ['The schema check']);
  assert.equal(p.body.has('answer'), false);
  assert.equal(p.headers['X-Muster-Asks-Card'], '1', 'the asks-card header is missing: the route would redirect');
  assert.equal(p.headers['HX-Request'], 'true');
  assert.equal(p.headers['Content-Type'], 'application/x-www-form-urlencoded');
  // Accepted: the strip is read again (it draws the card answered).
  assert.ok(w.gets.length >= 2, 'the strip was not read again after the answer');
});

test('the Other text alone is the answer; beside picks it is the note', async () => {
  const w = world();
  const a = card({ ask: 77, route: ROUTE, typed: 'only the docs' });
  submit(w.log, a.form);
  await settle();
  assert.deepEqual([...w.posts[0].body.entries()], [['answer', 'only the docs']]);
  const b = card({ ask: 78, route: ROUTE, picks: ['The retry path'], typed: 'and soon' });
  submit(w.log, b.form);
  await settle();
  assert.deepEqual([...w.posts[1].body.entries()], [['option', 'The retry path'], ['note', 'and soon']]);
});

test('a 403 asking for a step-up runs "Confirm it\'s you", then posts once more — and only once', async () => {
  const stepUp = { status: 403, headers: { 'X-Muster-Step-Up': 'required' } };
  const w = world({ answers: [stepUp, { status: 200 }] });
  const k = card({ ask: 77, route: ROUTE, picks: ['The docs'] });
  submit(w.log, k.form);
  await settle();
  assert.equal(w.su.staleCalls, 1, 'the page was not told its sign-in is stale');
  assert.equal(w.su.asked.length, 1, '"Confirm it\'s you" was not asked');
  assert.equal(w.posts.length, 1, 'it posted again before the confirm');
  w.su.asked[0].ok();
  await settle();
  assert.equal(w.posts.length, 2, 'the confirm did not post the answer again');
  assert.equal(w.posts[1].url, ROUTE);
  assert.deepEqual(w.posts[1].body.getAll('option'), ['The docs']);

  // A second refusal after the confirm is not asked again.
  const v = world({ answers: [stepUp, stepUp] });
  const k2 = card({ ask: 77, route: ROUTE, picks: ['The docs'] });
  submit(v.log, k2.form);
  await settle();
  v.su.asked[0].ok();
  await settle();
  assert.equal(v.su.asked.length, 1, 'asked twice');
  assert.equal(v.posts.length, 2);
  assert.equal(k2.c.getAttribute('data-owner-ask-state'), 'waiting', 'the card was not given back');
  assert.equal(k2.error(), NOT_SENT);
});

test('a refusal gives the card back, controls on, saying it was not sent', async () => {
  const w = world({ answers: [{ status: 409, body: '<p>already answered</p>' }] });
  const k = card({ ask: 77, route: ROUTE, picks: ['The docs'] });
  submit(w.log, k.form);
  await settle();
  assert.equal(k.c.getAttribute('data-owner-ask-state'), 'waiting');
  assert.ok(k.controls.every((c) => c.disabled === false));
  assert.equal(k.error(), NOT_SENT);
});

test('a stored card with NO route sends nothing and says where to answer', async () => {
  const w = world();
  const k = card({ ask: 77, picks: ['The docs'] });
  submit(w.log, k.form);
  await settle();
  assert.equal(w.posts.length, 0, 'a stored card with no route was sent (as a line that settles nothing)');
  assert.equal(k.c.getAttribute('data-owner-ask-state'), 'waiting');
  assert.equal(k.error(), NO_ROUTE);
});

test('a card bound to no ask is a line through the view\'s chief door (the control)', async () => {
  const w = world();
  const k = card({ picks: ['The docs'], typed: 'first' });
  submit(w.log, k.form);
  await settle();
  assert.equal(w.posts.length, 1);
  assert.equal(w.posts[0].url, CHIEF);
  assert.deepEqual([...w.posts[0].body.entries()], [['host', 'tower'], ['session', 'w'], ['window', '@1'], ['text', 'The docs; first']]);
});
