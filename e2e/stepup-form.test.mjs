// The step-up form script (internal/ui/stepup_confirm.go StepUpFormScript),
// run as the browser runs it against a minimal fake document: a form marked
// data-step-up-form, submitted by a NAMED button on a stale sign-in, asks
// first and — once confirmed — submits with that button's name and value
// (form.submit() sends no submitter: an ask answered by "End it" would
// otherwise submit no answer), and the dialog says the form's own gate. An
// htmx form (hx-post) is asked on htmx:confirm and released with
// issueRequest, never natively submitted; and a 403 + X-Muster-Step-Up on one
// asks and sends it again.
//
//   node --test e2e/stepup-form.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const go = fs.readFileSync(path.join(here, '..', 'internal', 'ui', 'stepup_confirm.go'), 'utf8');
const m = /const StepUpFormScript = `<script>([\s\S]*?)<\/script>`/.exec(go);

function world({ fresh }) {
  const listeners = [];
  const why = { firstChild: { nodeValue: 'The page gate. ' } };
  const appended = [];
  let submitted = 0;
  let sentWith = null; // the form's hidden fields at submit()
  let asked = null;
  const form = {
    attrs: { 'data-step-up-why': 'Ending one of your team sessions needs a sign-in.' },
    matches: (sel) => sel === 'form[data-step-up-form]',
    getAttribute(n) { return this.attrs[n] ?? null; },
    appendChild(el) { appended.push(el); el.parentNode = form; },
    removeChild(el) { const i = appended.indexOf(el); if (i >= 0) appended.splice(i, 1); el.parentNode = null; },
    submit: () => { submitted++; sentWith = appended.map((h) => ({ type: h.type, name: h.name, value: h.value })); },
  };
  const button = { name: 'option', value: 'End it', form };
  const sandbox = {
    window: { musterStepUp: { fresh: () => fresh, ask: (w, done) => { asked = done; } } },
    document: {
      addEventListener: (type, fn) => listeners.push({ type, fn }),
      getElementById: (id) => (id === 'term-confirm-why' ? why : null),
      createElement: () => ({}),
    },
  };
  vm.runInNewContext(m[1], sandbox);
  let prevented = false;
  const ev = { target: form, submitter: button, preventDefault: () => { prevented = true; } };
  for (const l of listeners) if (l.type === 'submit') l.fn(ev);
  return { ev, why, appended, sentWith: () => sentWith, prevented: () => prevented, submitted: () => submitted, confirm: () => asked && asked() };
}

test('the script is found in the Go source', () => {
  assert.ok(m, 'StepUpFormScript was not found in stepup_confirm.go');
});

test('a stale submit by a named button asks first, then submits WITH that button', () => {
  const w = world({ fresh: false });
  assert.equal(w.prevented(), true, 'the stale submit was not held');
  assert.equal(w.submitted(), 0, 'it submitted before the confirm');
  assert.equal(w.why.firstChild.nodeValue, 'Ending one of your team sessions needs a sign-in. ', "the dialog does not say the form's own gate");
  w.confirm();
  assert.equal(w.submitted(), 1, 'the confirm did not submit the form');
  assert.deepEqual(w.sentWith(), [{ type: 'hidden', name: 'option', value: 'End it' }], 'the tapped button was not carried');
  // A page restored from the back-forward cache must not send the old tap
  // with a later submit (a typed answer would carry option=End it).
  assert.equal(w.appended.length, 0, 'the hidden copy of the tapped button stayed in the form after the submit');
});

test('a fresh submit is left alone (the control)', () => {
  const w = world({ fresh: true });
  assert.equal(w.prevented(), false);
  assert.equal(w.appended.length, 0);
});

// htmxWorld is an htmx form (hx-post): the script must hold it on htmx:confirm
// and never on submit (a native f.submit() of it would navigate the page to a
// fragment).
function htmxWorld({ fresh }) {
  const listeners = [];
  const why = { firstChild: { nodeValue: 'The page gate. ' } };
  let asked = null, issued = 0, submitted = 0, requestSubmitted = 0, staled = 0, clicked = 0;
  const form = {
    attrs: { 'hx-post': '/ui/connector-requests/5/approve' },
    tagName: 'FORM',
    matches: (sel) => sel === 'form[data-step-up-form]' || sel === '[data-step-up-form]' || sel.split(',').includes('[hx-post]'),
    closest: (sel) => (sel === '[data-step-up-form]' ? form : null),
    getAttribute(n) { return this.attrs[n] ?? null; },
    submit: () => { submitted++; },
    requestSubmit: () => { requestSubmitted++; },
  };
  const sandbox = {
    window: { musterStepUp: { fresh: () => fresh, stale: () => { staled++; }, ask: (w, done) => { asked = done; } } },
    document: {
      addEventListener: (type, fn) => listeners.push({ type, fn }),
      getElementById: (id) => (id === 'term-confirm-why' ? why : null),
      createElement: () => ({}),
    },
  };
  vm.runInNewContext(m[1], sandbox);
  const fire = (type, ev) => { for (const l of listeners) if (l.type === type) l.fn(ev); };
  return {
    form, fire, confirm: () => asked && asked(),
    asked: () => asked !== null, issued: () => issued, submitted: () => submitted,
    requestSubmitted: () => requestSubmitted, staled: () => staled,
    confirmEvent() {
      let prevented = false;
      const ev = { target: form, detail: { issueRequest: (skip) => { if (skip === true) issued++; } }, preventDefault: () => { prevented = true; } };
      fire('htmx:confirm', ev);
      return () => prevented;
    },
  };
}

test('a stale htmx form is held on htmx:confirm and sent by htmx once confirmed, never natively', () => {
  const w = htmxWorld({ fresh: false });
  const prevented = w.confirmEvent();
  assert.equal(prevented(), true, 'the stale htmx request was not held');
  assert.equal(w.issued(), 0, 'it was sent before the confirm');
  w.confirm();
  assert.equal(w.issued(), 1, 'the confirm did not release the htmx request (issueRequest(true))');
  // The submit event htmx's own listener already handled must not be
  // re-submitted natively.
  let subPrevented = false;
  w.fire('submit', { target: w.form, preventDefault: () => { subPrevented = true; } });
  assert.equal(subPrevented, false, 'the submit path held an htmx form');
  assert.equal(w.submitted(), 0, 'an htmx form was natively submitted');
});

test('a fresh htmx form is left alone (the control)', () => {
  const w = htmxWorld({ fresh: true });
  const prevented = w.confirmEvent();
  assert.equal(prevented(), false);
  assert.equal(w.asked(), false);
});

test("the server's step-up refusal of an htmx form asks, then sends it again", () => {
  const w = htmxWorld({ fresh: true });
  const xhr = (status, hdr) => ({ status, getResponseHeader: (n) => (n === 'X-Muster-Step-Up' ? hdr : null) });
  w.fire('htmx:responseError', { detail: { xhr: xhr(500, null), elt: w.form } });
  assert.equal(w.asked(), false, 'a 500 asked to confirm');
  w.fire('htmx:responseError', { detail: { xhr: xhr(403, 'required'), elt: w.form } });
  assert.equal(w.staled(), 1, 'the page was not told its sign-in is stale');
  assert.equal(w.asked(), true, 'the 403 + X-Muster-Step-Up did not ask');
  w.confirm();
  assert.equal(w.requestSubmitted(), 1, 'the form was not sent again after the confirm');
});

test("a lone htmx button marked data-step-up-form is asked on htmx:confirm and pressed again after a refusal", () => {
  const listeners = [];
  let asked = null, issued = 0, clicked = 0;
  const button = {
    tagName: 'BUTTON',
    attrs: { 'hx-post': '/agents/7/start' },
    matches: (sel) => sel === '[data-step-up-form]',
    closest: (sel) => (sel === '[data-step-up-form]' ? button : null),
    getAttribute(n) { return this.attrs[n] ?? null; },
    click: () => { clicked++; },
  };
  let fresh = false;
  const sandbox = {
    window: { musterStepUp: { fresh: () => fresh, stale: () => {}, ask: (w, done) => { asked = done; } } },
    document: {
      addEventListener: (type, fn) => listeners.push({ type, fn }),
      getElementById: () => null,
      createElement: () => ({}),
    },
  };
  vm.runInNewContext(m[1], sandbox);
  const fire = (type, ev) => { for (const l of listeners) if (l.type === type) l.fn(ev); };
  let prevented = false;
  fire('htmx:confirm', { target: button, detail: { issueRequest: (skip) => { if (skip === true) issued++; } }, preventDefault: () => { prevented = true; } });
  assert.equal(prevented, true, 'a stale Start was not held');
  asked();
  assert.equal(issued, 1, 'the confirm did not send Start');
  fresh = true;
  asked = null;
  fire('htmx:responseError', { detail: { xhr: { status: 403, getResponseHeader: () => 'required' }, elt: button } });
  assert.ok(asked, 'the 403 + X-Muster-Step-Up on Start did not ask');
  asked();
  assert.equal(clicked, 1, 'Start was not pressed again after the confirm');
});
