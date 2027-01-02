// The ask page's submit listeners TOGETHER (e2e/testdata/ask-page-submit-scripts.json,
// the scripts internal/api renders for a step-up gated card, kept current by
// TestTheAskPageSubmitScriptsFixtureIsCurrent), run as the browser runs them
// on one fake document: the page's own in-place post (askPageScript), the
// step-up form script (ui.StepUpFormScript) and the shell's answer gate.
//
// On a STALE sign-in a tap on an option of the step-up answer form asks
// "Confirm it's you" and posts NOTHING (no fetch, no navigation) until the
// confirm, which then submits the form once WITH the tapped option. Whichever
// order the page registered the listeners in. On a FRESH sign-in the answer is
// posted in place, as before (the control: the fake fetch can be seen).
//
// 🔴 REGRESSION: before the fix the page's own listener posted the answer by
// fetch at the same moment the dialog opened, and followed the server's
// refusal redirect — reloading the page under the passkey ceremony.
//
//   node --test e2e/ask-page-stepup.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const scripts = JSON.parse(fs.readFileSync(path.join(here, 'testdata', 'ask-page-submit-scripts.json'), 'utf8'));

const OPTION = 'Approve and start';

// world builds the fake page, runs every script in it (in `order`), and taps
// the option button of the step-up answer form.
function world({ fresh, reverse = false, gated = true }) {
  const listeners = [];
  const fetches = [];
  const navigations = [];
  const asked = [];
  let submitted = 0;
  let sentWith = null;
  const attrs = gated ? { 'data-step-up-form': '', 'data-step-up-why': 'Starting an agent needs a recent sign-in.' } : {};
  const appended = [];
  const form = {
    id: 'ask-answer',
    tagName: 'FORM',
    action: '/asks/asks/41/answer',
    elements: [],
    matches(sel) {
      // Only the step-up selectors match: the form has no hx-* attribute.
      return gated && (sel === 'form[data-step-up-form]' || sel === '[data-step-up-form]');
    },
    hasAttribute: (n) => n in attrs,
    getAttribute: (n) => (n in attrs ? attrs[n] : null),
    setAttribute: (n, v) => { attrs[n] = String(v); },
    removeAttribute: (n) => { delete attrs[n]; },
    appendChild(el) { appended.push(el); el.parentNode = form; },
    removeChild(el) { const i = appended.indexOf(el); if (i >= 0) appended.splice(i, 1); el.parentNode = null; },
    submit() { submitted++; sentWith = appended.map((h) => ({ name: h.name, value: h.value })); },
  };
  const button = { id: '', name: 'option', value: OPTION, form, hasAttribute: () => false, getAttribute: () => null };
  const box = { value: '', focus() {}, form };
  const errorEl = { textContent: '', hidden: true };
  const whyEl = { firstChild: { nodeValue: 'The page gate. ' } };
  class FakeFormData {
    constructor() { this.m = new Map(); }
    has(k) { return this.m.has(k); }
    append(k, v) { this.m.set(k, v); }
  }
  class FakeParams { constructor(d) { this.d = d; } }
  const sandbox = {
    document: {
      addEventListener: (type, fn) => listeners.push({ type, fn }),
      getElementById: (id) => ({ 'ask-input': box, 'ask-error': errorEl, 'ask-answer': form, 'term-confirm-why': whyEl })[id] ?? null,
      querySelectorAll: () => [],
      createElement: () => ({}),
    },
    location: { href: 'http://muster.test/asks/asks/41', assign: (u) => navigations.push(u) },
    musterStepUp: { fresh: () => fresh, ask: (_w, done) => asked.push(done), stale() {} },
    fetch: (url, opts) => {
      fetches.push({ url, opts });
      // The server's answer: its redirect, followed — what reloads the page.
      return Promise.resolve({ ok: true, status: 200, url: 'http://muster.test/asks/asks/41?notice=ask-step-up' });
    },
    FormData: FakeFormData,
    URLSearchParams: FakeParams,
    addEventListener() {},
    matchMedia: () => ({ matches: false }),
    setTimeout,
    clearTimeout,
  };
  sandbox.window = sandbox;
  vm.createContext(sandbox);
  for (const src of reverse ? [...scripts].reverse() : scripts) vm.runInContext(src, sandbox);
  const ev = {
    target: form,
    submitter: button,
    defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
  };
  for (const l of listeners) if (l.type === 'submit') l.fn(ev);
  return {
    ev,
    fetches,
    navigations,
    asked,
    submitted: () => submitted,
    sentWith: () => sentWith,
    confirm: () => asked.forEach((done) => done()),
  };
}

const settle = () => new Promise((r) => setImmediate(r));

test('the fixture holds the page\'s answer script and the step-up form script', () => {
  assert.ok(scripts.some((s) => s.includes("f.id !== 'ask-answer'")), 'the ask page script is missing');
  assert.ok(scripts.some((s) => s.includes('window.musterStepUpForms')), 'the step-up form script is missing');
});

for (const reverse of [false, true]) {
  const order = reverse ? 'step-up script first' : 'page order';
  test(`stale (${order}): the tap asks first and posts nothing, then the confirm submits once with the option`, async () => {
    const w = world({ fresh: false, reverse });
    await settle();
    assert.equal(w.ev.defaultPrevented, true, 'the native submit was not held');
    assert.equal(w.asked.length, 1, 'the dialog was not asked exactly once');
    assert.deepEqual(w.fetches, [], 'the answer was posted in place while the dialog asks');
    assert.deepEqual(w.navigations, [], 'the page navigated under the dialog');
    assert.equal(w.submitted(), 0, 'the form was submitted before the confirm');
    w.confirm();
    await settle();
    assert.equal(w.submitted(), 1, 'the confirm did not submit the form once');
    assert.deepEqual(w.sentWith(), [{ name: 'option', value: OPTION }], 'the submit did not carry the tapped option');
    assert.deepEqual(w.fetches, [], 'the confirm posted in place as well');
  });
}

test('CONTROL, fresh: the answer is posted in place once and nothing asks', async () => {
  const w = world({ fresh: true });
  await settle();
  assert.equal(w.asked.length, 0, 'a fresh sign-in was asked');
  assert.equal(w.fetches.length, 1, 'the fresh answer was not posted in place');
  assert.equal(w.fetches[0].url, '/asks/asks/41/answer');
  assert.equal(w.submitted(), 0);
});

test('CONTROL, stale but not a step-up form: the answer is posted in place (only the gated form waits)', async () => {
  const w = world({ fresh: false, gated: false });
  await settle();
  assert.equal(w.asked.length, 0, 'a form with no step-up gate was asked');
  assert.equal(w.fetches.length, 1, 'an ungated answer on a stale sign-in was not posted in place');
});
