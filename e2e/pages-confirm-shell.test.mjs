// The page shell's posting script (internal/pages/stepup_shell.go shellFetchJS),
// run as the browser runs it with a fake fetch and a fake "Confirm it's you"
// dialog: a Save the server refuses for a stale sign-in asks ONCE and sends the
// same Save again when it is confirmed; a cancel sends nothing more and says
// so; a second refusal is the answer, never a second question; any other
// refusal, and a share link's, asks nothing.
//
// And the review's own script (internal/pages/review.go reviewJS), on a fake
// review: an Approve that started nothing is made again with ONE press in the
// same tab, and then counts as new in the next Save.
//
//   node --test e2e/pages-confirm-shell.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const go = fs.readFileSync(path.join(here, '..', 'internal', 'pages', 'stepup_shell.go'), 'utf8');
const m = /const shellFetchJS = `([\s\S]*?)`\n/.exec(go);

const answer = (status, body, stepUp) => ({
  ok: status < 400,
  status,
  headers: { get: (n) => (n === 'X-Muster-Step-Up' && stepUp ? 'required' : null) },
  json: () => Promise.resolve(body),
});
const stale = () => answer(403, { error: 'confirm first' }, true);
const settle = () => new Promise((r) => setTimeout(r, 5));

// world posts one Save whose answers are answers, in turn.
function world({ answers, owner = true, dialog = true }) {
  const sent = [];
  const asks = [];
  const done = [];
  const window = {};
  if (dialog) window.musterStepUp = { stale() {}, ask: (why, yes, no) => asks.push({ yes, no }) };
  const box = {
    window, OWNER: owner, queue: Promise.resolve(),
    fetch: (p, o) => { sent.push({ path: p, body: o.body }); return Promise.resolve(answers.shift()); },
  };
  vm.runInNewContext(m[1] + '\nfetchJSON("/pages/7/versions/2/submit",{body:"the save"},function(ok,x){DONE(ok,x);});',
    Object.assign(box, { DONE: (ok, x) => done.push([ok, x]) }));
  return { sent, asks, done, window };
}

test('the script is found in the Go source', () => assert.ok(m));

test('a stale Save asks once and is sent again, the same, when confirmed', async () => {
  const w = world({ answers: [stale(), answer(200, { id: 1 })] });
  await settle();
  assert.equal(w.asks.length, 1);
  assert.equal(w.sent.length, 1, 'it was sent again before the confirm');
  assert.equal(w.done.length, 0, 'the page was answered before the confirm');
  assert.equal(w.window.__musterDirty, true, 'a new version may reload the page under the dialog');
  w.asks[0].yes();
  await settle();
  assert.deepEqual(w.sent, [w.sent[0], w.sent[0]]);
  assert.equal(w.sent[1].body, 'the save');
  assert.deepEqual(w.done, [[true, { id: 1 }]]);
});

test('a cancel sends nothing more and says so', async () => {
  const w = world({ answers: [stale()] });
  await settle();
  w.asks[0].no();
  await settle();
  assert.equal(w.sent.length, 1);
  assert.deepEqual(w.done, [[false, 'Not confirmed. Nothing was saved and nothing was started.']]);
});

test('a second refusal is the answer, not a second question', async () => {
  const w = world({ answers: [stale(), stale()] });
  await settle();
  w.asks[0].yes();
  await settle();
  assert.equal(w.asks.length, 1);
  assert.deepEqual(w.done, [[false, 'confirm first']]);
});

test('with no dialog drawn the person is told where to confirm', async () => {
  const w = world({ answers: [stale()], dialog: false });
  await settle();
  assert.equal(w.sent.length, 1);
  assert.match(w.done[0][1], /^Open this page on its own to confirm it's you/);
});

test('another refusal, and a share link, ask nothing', async () => {
  for (const o of [{ answers: [answer(403, { error: 'no' }, false)] }, { answers: [answer(409, { error: 'no' }, true)] }, { answers: [answer(403, { error: 'no' }, true)], owner: false }]) {
    const w = world(o);
    await settle();
    assert.equal(w.asks.length, 0);
    assert.deepEqual(w.done, [[false, 'no']]);
  }
});

// The review's script, each of Go's values in it a number.
const rv = fs.readFileSync(path.join(here, '..', 'internal', 'pages', 'review.go'), 'utf8');
const rm = /function revOne\(sec\)\{[\s\S]*?\n\}`/.exec(rv);

// el is an element with attributes attrs whose selectors answer kids.
function el(attrs = {}, kids = {}) {
  const on = {};
  return {
    hidden: false, textContent: '', value: '', disabled: false, classList: { toggle() {} }, on,
    getAttribute: (n) => attrs[n] ?? null, hasAttribute: (n) => n in attrs, setAttribute: (n, v) => { attrs[n] = v; },
    querySelector: (s) => kids[s]?.[0] ?? null, querySelectorAll: (s) => kids[s] ?? [],
    addEventListener: (t, f) => { on[t] = f; }, focus() {}, scrollIntoView() {},
  };
}

// review runs the script on one item that starts an agent, drawn as lands says,
// with kept what the shell kept of it; answers answer its Saves in turn.
function review({ lands, kept = null, answers }) {
  assert.ok(rm, 'revOne was not found in review.go');
  const approve = el({ 'data-muster-decide': 'approve' });
  const body = el();
  const item = el({ 'data-muster-id': 'p1', 'data-muster-start': '', ...(lands ? { 'data-muster-lands': lands } : {}) },
    { '.mp-review-toggle': [el()], '.mp-review-body': [body], '[data-muster-decide]': [approve] });
  const status = el();
  const save = el();
  const bar = el({}, { '[data-muster-save]': [save], '[data-muster-status]': [status] });
  const sec = el({ 'data-muster-component': 'work', 'data-muster-decisions': 'approve drop' }, { 'li[data-muster-item]': [item], '.mp-review-bar': [bar] });
  const w = { approve, save, status, item, sent: [], kept };
  const send = (op, id, v, done) => {
    if (op === 'recall') return done(true, w.kept);
    if (op === 'keep') { w.kept = JSON.parse(JSON.stringify(v)); return done(true); }
    w.sent.push(JSON.parse(JSON.stringify(v.decisions[0])));
    done(true, answers.shift());
  };
  vm.runInNewContext(rm[0].slice(0, -1).replace(/` \+ [^`]+ \+ `/g, '500') + '\nrevOne(SEC);', {
    SEC: sec, send, revs: [], RVER: 1, RLAB: {}, RHAS: Object.prototype.hasOwnProperty, RNONE: '', landEl: null, landAt: 0, next() {}, R() {}, ST: null, W: null,
  });
  return w;
}

test('an Approve that started nothing is made again with one press', () => {
  const w = review({ lands: 'no', answers: [{ note: 'asked' }, { note: 'again', again: ['p1'] }, { note: 'started' }] });
  w.approve.on.click();
  w.save.on.click();
  w.save.on.click();
  assert.equal(w.status.textContent, 'again');
  w.approve.on.click();
  assert.equal(w.status.textContent, 'Approved again: Save to start it.');
  w.save.on.click();
  assert.equal(w.status.textContent, 'started');
  assert.deepEqual(w.sent.map((d) => d.new === true), [true, false, true]);
});

test('a new Approve says what the page said of the finished work, and only a new one', () => {
  for (const [lands, want] of [['yes', true], ['no', false]]) {
    const w = review({ lands, answers: [{ note: 'a' }, { note: 'b' }] });
    w.approve.on.click();
    w.save.on.click();
    w.save.on.click();
    assert.deepEqual(w.sent, [{ id: 'p1', decision: 'approve', new: true, lands: want }, { id: 'p1', decision: 'approve' }]);
  }
});

test('an Approve pressed beside one sentence and not saved is gone when the page says the other', () => {
  const before = review({ lands: 'no', answers: [] });
  before.approve.on.click();
  const same = review({ lands: 'no', kept: before.kept, answers: [] });
  assert.equal(same.item.getAttribute('data-muster-decision'), 'approve', 'a reload that changes nothing keeps it');
  const other = review({ lands: 'yes', kept: before.kept, answers: [] });
  assert.equal(other.item.getAttribute('data-muster-decision'), '', 'it stands beside a sentence it was not pressed under');
  // One kept by the release before this one, which did not say.
  const { l, ...old } = before.kept;
  assert.equal(review({ lands: 'no', kept: old, answers: [] }).item.getAttribute('data-muster-decision'), '');
});

test('a saved Approve is kept, whatever the page says now', () => {
  const w = review({ lands: 'no', answers: [{ note: 'started' }] });
  w.approve.on.click();
  w.save.on.click();
  assert.equal(review({ lands: 'yes', kept: w.kept, answers: [] }).item.getAttribute('data-muster-decision'), 'approve');
});
