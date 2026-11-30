// The matcher of "Search this chat" (internal/ui/chat_search.go
// chatSearchScriptSrc), run as the browser loads it, minus the DOM: with no
// `document` the script only publishes its pure core
// (globalThis.musterChatSearchCore) and stops.
//
//   node --test e2e/chat-search.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const go = fs.readFileSync(path.join(here, '..', 'internal', 'ui', 'chat_search.go'), 'utf8');
const m = /var chatSearchScriptSrc = staticJS\("chat-search", `([\s\S]*?)`\)/.exec(go);

function load() {
  assert.ok(m, 'chatSearchScriptSrc is in chat_search.go');
  const sandbox = {};
  sandbox.globalThis = sandbox;
  vm.runInNewContext(m[1], sandbox);
  return sandbox;
}
const sandbox = load();
const core = sandbox.musterChatSearchCore;
const plain = (x) => JSON.parse(JSON.stringify(x));
// hits is which texts match q, newest first.
const hits = (texts, q) => plain(core.search(texts, q).matches).map((x) => x.i);
// found is the matched substrings of each match, newest first.
const found = (texts, q) => plain(core.search(texts, q).matches).map((x) => x.spans.map(([s, e]) => texts[x.i].slice(s, e)));

test('the core loads without a DOM, and touches none', () => {
  assert.equal(typeof core.search, 'function');
  assert.equal(sandbox.muSearch, undefined, 'the browser half did not run');
});

test('an empty or blank query matches nothing', () => {
  const texts = ['anything at all', ' ', ''];
  for (const q of ['', ' ', '   \t\n', null, undefined]) {
    assert.deepEqual(hits(texts, q), [], JSON.stringify(q));
  }
});

test('case and accents are folded, both ways', () => {
  const texts = ['Café crème at noon', 'the CAFE is shut', 'Straße and Smørrebrød', 'nothing here'];
  assert.deepEqual(hits(texts, 'cafe'), [1, 0]);
  assert.deepEqual(hits(texts, 'CAFÉ'), [1, 0]);
  assert.deepEqual(hits(texts, 'creme'), [0]);
  assert.deepEqual(hits(texts, 'strasse'), [2], 'ß is ss');
  assert.deepEqual(hits(texts, 'smorrebrod'), [2], 'ø is o');
  // The span is the ORIGINAL text's, accent and all.
  assert.deepEqual(found(texts, 'creme'), [['crème']]);
  assert.deepEqual(found(texts, 'strasse'), [['Straße']]);
});

test("the query's words match in order, with gaps", () => {
  const texts = ['deploy the hotfix tonight', 'the hotfix will not deploy', 'deploy now'];
  assert.deepEqual(hits(texts, 'deploy hotfix'), [0], 'in order only');
  assert.deepEqual(found(texts, 'deploy hotfix'), [['deploy', 'hotfix']], 'each word its own span');
  assert.deepEqual(hits(texts, 'hotfix deploy'), [1]);
  // A gap wider than GAP is not one match.
  const far = 'deploy ' + 'x'.repeat(core.GAP + 5) + ' hotfix';
  assert.deepEqual(hits([far], 'deploy hotfix'), []);
  const near = 'deploy ' + 'x'.repeat(core.GAP - 10) + ' hotfix';
  assert.deepEqual(hits([near], 'deploy hotfix'), [0]);
});

test('one typo, only for words of four letters or more, and only when nothing matches exactly', () => {
  const texts = ['restart the scheduler', 'cat dog'];
  // A wrong letter, a swapped pair (4+ letters).
  assert.deepEqual(hits(texts, 'schedulor'), [0]);
  assert.deepEqual(hits(texts, 'rsetart'), [0]);
  assert.deepEqual(found(texts, 'schedulor'), [['scheduler']]);
  assert.equal(core.search(texts, 'schedulor').fuzzy, true);
  // A missing or an extra letter (5+).
  assert.deepEqual(hits(texts, 'restat'), [0]);
  assert.deepEqual(hits(texts, 'restarrt'), [0]);
  // Under four letters, never: 'cot' is not 'cat'.
  assert.deepEqual(hits(texts, 'cot'), []);
  // Four letters: a wrong letter yes, a missing one no.
  assert.deepEqual(hits(['the plan is set'], 'plen'), [0]);
  assert.deepEqual(hits(['the plan is set'], 'pln'), []);
  // Two typos, never.
  assert.deepEqual(hits(texts, 'schedalor'), []);
  // Exact matches anywhere turn the typo pass off: 'beta' does not also find 'bets'.
  assert.deepEqual(hits(['place your bets', 'beta build'], 'beta'), [1]);
  assert.equal(core.search(['place your bets', 'beta build'], 'beta').fuzzy, false);
  // A typo is matched at a word's start, not inside one.
  assert.deepEqual(hits(['unrestart'], 'rsetart'), []);
});

test('matches are ranked newest first: the last text first, and in a text its last match first', () => {
  const texts = ['fix one', 'nothing', 'fix two, then fix three'];
  const ms = plain(core.search(texts, 'fix').matches);
  assert.deepEqual(ms.map((x) => x.i), [2, 2, 0]);
  assert.ok(ms[0].spans[0][0] > ms[1].spans[0][0], 'in one text the later match comes first');
  assert.deepEqual(found(texts, 'fix'), [['fix'], ['fix'], ['fix']]);
});

test('it is deterministic', () => {
  const texts = ['a deploy', 'b deploy deploy', 'c'];
  assert.deepEqual(plain(core.search(texts, 'deploy')), plain(core.search(texts, 'deploy')));
});

test('a query under two characters, folded and trimmed, searches nothing and says so', () => {
  const texts = ['a b é ab', 'abc'];
  for (const q of ['a', ' a ', 'é', 'É ']) {
    const r = plain(core.search(texts, q));
    assert.deepEqual([r.matches, r.short], [[], true], JSON.stringify(q));
  }
  const two = plain(core.search(texts, 'ab'));
  assert.equal(two.short, false);
  assert.deepEqual(two.matches.map((x) => x.i), [1, 0]);
  assert.equal(core.MIN, 2);
});

test('at most MAX (1000) matches are kept, and capped says there were more', () => {
  assert.equal(core.MAX, 1000);
  const word = (n) => Array(n).fill('fix').join(' ');
  // 5 texts × 200 (the per-text cap) = exactly 1000: all kept, not capped.
  const exact = plain(core.search(Array(5).fill(word(200)), 'fix'));
  assert.deepEqual([exact.matches.length, exact.capped], [1000, false]);
  // 6 × 200 = 1200: 1000 kept, the newest first, capped.
  const over = plain(core.search(Array(6).fill(word(200)), 'fix'));
  assert.deepEqual([over.matches.length, over.capped], [1000, true]);
  assert.equal(over.matches[0].i, 5, 'the newest are the ones kept');
});

test('texts folded ahead (a cache) give the same answer as folding here', () => {
  const texts = ['Café one', 'plain cafe', 'CAFE three'];
  const pre = texts.map((t) => core.fold(t));
  assert.deepEqual(plain(core.search(texts, 'cafe', { folded: pre })), plain(core.search(texts, 'cafe')));
  // The cache IS what is searched (not folded again): a stale entry shows.
  assert.deepEqual(plain(core.search(['cafe'], 'cafe', { folded: [core.fold('other words')] }).matches), []);
  // A missing cache entry is folded on the spot.
  assert.deepEqual(plain(core.search(texts, 'cafe', { folded: [pre[0]] })), plain(core.search(texts, 'cafe')));
});

test('the current match survives the log redrawing every bubble as a new element with the same data-msg-id', () => {
  const texts = ['deploy one', 'deploy two', 'deploy three'];
  const ids = ['11', '12', '13'];
  const draw = () => texts.map((_, i) => ({ id: ids[i] })); // fresh "elements" each time
  const matches = (els) => plain(core.search(texts, 'deploy').matches).map((m) => ({ el: els[m.i], id: els[m.i].id, spans: m.spans }));
  const before = matches(draw());
  const cur = 1; // the reader stepped to the second newest
  const key = { id: before[cur].id, el: before[cur].el, at: before[cur].spans[0][0] };
  const after = matches(draw()); // every element replaced
  assert.equal(core.keepAt(after, key), cur, 'the same match, by id');
  assert.equal(after.length, before.length, 'the count is the same');
  // A bubble with no id is kept by its element: the same element is found,
  // a replaced one is not.
  const bare = { id: '', el: after[cur].el, at: key.at };
  const noIds = after.map((m) => ({ ...m, id: '' }));
  assert.equal(core.keepAt(noIds, bare), cur);
  assert.equal(core.keepAt(noIds.map((m) => ({ ...m, el: {} })), bare), -1);
  assert.equal(core.keepAt(after, null), -1);
});

test('a rerun of the log waits 200ms after the last change, but never more than 1s after the first', () => {
  assert.equal(core.wait(0, 0), 200);
  assert.equal(core.wait(0, 500), 200);
  assert.equal(core.wait(0, 900), 100);
  assert.equal(core.wait(0, 1000), 0);
  assert.equal(core.wait(0, 5000), 0);
});

test('a step that runs a search still waiting on typing lands on the newest, and does not step past it', () => {
  // Typing pending: Enter (older) and Shift+Enter (newer) both land on 0.
  assert.equal(core.stepTo(0, 1, 5, true), 0);
  assert.equal(core.stepTo(0, -1, 5, true), 0);
  assert.equal(core.stepTo(-1, 1, 0, true), -1, 'no matches: nothing');
  // Otherwise a step moves one, and stops at either end.
  assert.equal(core.stepTo(0, 1, 5, false), 1);
  assert.equal(core.stepTo(4, 1, 5, false), 4);
  assert.equal(core.stepTo(0, -1, 5, false), 0);
  assert.equal(core.stepTo(3, -1, 5, false), 2);
});
