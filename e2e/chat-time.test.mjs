// A chat message's time label as the page draws it (internal/ui chat_time.go
// chatTimeScriptSrc), run as the browser loads it, minus the DOM: with no
// `document` the script only publishes its pure core
// (globalThis.musterChatTimeCore) and stops. The script is the page's own
// bytes (e2e/testdata/chat-time.js, kept current by internal/ui
// TestTheChatTimeScriptFixtureIsCurrent), and its ladder is held to the same
// table as the server's (e2e/testdata/chat-time-ladder.json, internal/ui
// TestChatTimeLabelLadder).
//
//   node --test e2e/chat-time.test.mjs
//
// The page reads dates in the reader's own zone; the table is UTC's, so the
// script runs here in UTC.
process.env.TZ = 'UTC';

import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const src = fs.readFileSync(path.join(here, 'testdata', 'chat-time.js'), 'utf8');
const ladder = JSON.parse(fs.readFileSync(path.join(here, 'testdata', 'chat-time-ladder.json'), 'utf8'));

const sandbox = {};
sandbox.globalThis = sandbox;
vm.runInNewContext(src, sandbox);
const core = sandbox.musterChatTimeCore;
const now = Date.parse(ladder.now);

test('the core loads without a DOM, and touches none', () => {
  assert.equal(typeof core.label, 'function');
  assert.equal(sandbox.musterChatTime, undefined, 'the browser half did not run');
  // The zone really is UTC (the table is): 00:30 UTC is 00:30 here.
  assert.equal(new Date(Date.parse('2000-06-15T00:30:00Z')).getHours(), 0);
});

test("the ladder, at its boundaries and middles: the server's table", () => {
  assert.ok(ladder.labels.length >= 15, 'the table was read');
  for (const c of ladder.labels) {
    assert.equal(core.label(core.at(c.at), now), c.want, `sent ${c.age} before (${c.at})`);
  }
});

test('the absolute time in words, the title', () => {
  for (const c of ladder.titles) {
    assert.equal(core.title(core.at(c.at)), c.want, c.at);
  }
});

test('a missing or garbage time draws no label: never NaN, never 1970', () => {
  for (const bad of ['', 'garbage', 'NaN', '1970-01-01T00:00:00Z', '1970-01-01T00:00:00.999Z', '0001-01-01T00:00:00Z', null, undefined, 42]) {
    const ms = core.at(bad);
    assert.equal(core.label(ms, now), '', JSON.stringify(bad));
  }
  // Control: the first second past 1970 is a time (a date, being old).
  assert.equal(core.label(core.at('1970-01-01T00:00:01Z'), now), '1 Jan 1970');
  // A clock that cannot be read draws nothing either.
  assert.equal(core.label(core.at('2000-06-15T11:57:00Z'), NaN), '');
});
