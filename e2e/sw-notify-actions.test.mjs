// The service worker's notification buttons (web/static/sw.js: the push
// handler's shadeActions, notificationclick, answerFromShade), run in node
// against stubbed clients, registration and fetch.
//
//   node --test e2e/sw-notify-actions.test.mjs
//
// 🔴 A BUTTON ACTS ONLY AS THE SERVER DREW IT. The push's `actions` are the
// server's (internal/push/kinds.go): Open, or — on a plain ask its owner may
// answer in place — one button per option. An option button POSTs that option
// to the ask's own answer route, once, with the session cookie and the push
// answer header, and replaces the notification with what the route said
// (already answered, expired, …) — never opening a window. Open and the body
// tap focus the open muster tab at the item (or open one).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const raw = fs.readFileSync(path.join(here, '..', 'web', 'static', 'sw.js'), 'utf8');
const ORIGIN = 'https://muster.test';

// load runs sw.js. tabs is the open windows (each controlled); reply is what
// the answer route answers ({status, json} or a function of the request).
function load({ tabs = 1, reply = { status: 200, json: { state: 'answered' } }, showing = [] } = {}) {
  const src = raw
    .replace('"__MUSTER_BUILD__"', '"build-a"')
    .replace('"__MUSTER_APP_CSS__"', '"/static/app.css?v=aaaaaaaaaaaa"')
    .replace('"__MUSTER_SHELL_JS__"', '[]');
  const handlers = {};
  const seen = { navigated: [], opened: [], focused: 0, shown: [], fetched: [], closed: [] };
  const notes = showing.map((tag) => ({ tag, close: () => seen.closed.push(tag) }));
  const open = [];
  for (let i = 0; i < tabs; i++) {
    const tab = {
      id: 'tab-' + i,
      focus: async () => {
        seen.focused++;
      },
      navigate: async (u) => {
        seen.navigated.push(u);
        return tab;
      },
      postMessage: () => {},
    };
    open.push(tab);
  }
  const memCache = new Map();
  const cache = {
    put: async (k, v) => memCache.set(k, v),
    match: async (k) => memCache.get(k),
    delete: async (k) => memCache.delete(k),
  };
  const sandbox = {
    self: {
      addEventListener: (t, f) => (handlers[t] = f),
      location: { origin: ORIGIN },
      clients: {
        claim: async () => {},
        matchAll: async () => open,
        openWindow: async (u) => {
          seen.opened.push(u);
        },
      },
      registration: {
        showNotification: async (title, options) => {
          seen.shown.push({ title, options });
        },
        getNotifications: async (f) => notes.filter((n) => !f || !f.tag || n.tag === f.tag),
      },
    },
    caches: { open: async () => cache, keys: async () => [], delete: async () => true },
    fetch: async (url, init) => {
      seen.fetched.push({ url, init });
      const r = typeof reply === 'function' ? reply(url, init) : reply;
      if (r instanceof Error) throw r;
      return {
        status: r.status,
        ok: r.status >= 200 && r.status < 300,
        type: r.type || 'basic',
        json: async () => {
          if (r.json === undefined) throw new Error('not json');
          return r.json;
        },
      };
    },
    Response: class {},
    URL, URLSearchParams, Promise, JSON, Object, Array, String, Error, console, Set, Map, setTimeout, clearTimeout,
    MessageChannel, encodeURIComponent,
  };
  vm.runInNewContext(src, sandbox);
  return { handlers, seen };
}

async function push(env, payload) {
  let p;
  env.handlers.push({ data: { json: () => payload, text: () => JSON.stringify(payload) }, waitUntil: (x) => (p = x) });
  await p;
  return env.seen.shown[env.seen.shown.length - 1];
}

async function click(env, shown, action) {
  let p;
  env.handlers.notificationclick({
    notification: {
      title: shown.title,
      tag: shown.options.tag,
      data: shown.options.data,
      icon: shown.options.icon,
      badge: shown.options.badge,
      close: () => {},
    },
    action: action || '',
    waitUntil: (x) => (p = x),
  });
  await p;
}

const ASK = {
  type: 'attention',
  id: 'ask-12',
  tag: 'attention-ask-12',
  title: 'worker-7 asks',
  body: 'Ship it?\nOptions: Ship · Hold',
  data: { url: '/attention/open/ask-12' },
  kind: 'ask',
  badge: '/static/badges/ask-96.png',
  actions: [
    { action: 'answer-0', title: 'Ship', ask: 12, answer: 'Ship' },
    { action: 'answer-1', title: 'Hold', ask: 12, answer: 'Hold' },
  ],
};

test("the server's buttons and badge are drawn; anything else is left out", async () => {
  const env = load();
  const shown = await push(env, ASK);
  assert.deepEqual(JSON.parse(JSON.stringify(shown.options.actions)), [
    { action: 'answer-0', title: 'Ship' },
    { action: 'answer-1', title: 'Hold' },
  ]);
  assert.equal(shown.options.badge, '/static/badges/ask-96.png');

  const odd = await push(load(), {
    ...ASK,
    badge: 'https://evil.example/x.png',
    actions: [
      { action: 'approve', title: 'Approve' },
      { action: 'answer-0', title: 'Ship', ask: '12/../../x', answer: 'Ship' },
      { action: 'answer-1', title: 'Hold', ask: 12 },
      { action: 'open', title: 'Open' },
    ],
  });
  assert.deepEqual(JSON.parse(JSON.stringify(odd.options.actions)), [{ action: 'open', title: 'Open' }]);
  assert.equal(odd.options.badge, '/static/icons/badge-72.png');

  const none = await push(load(), { type: 'task', id: '4', tag: 'task-4-done', title: 't', data: { url: '/tasks/4' } });
  assert.deepEqual(JSON.parse(JSON.stringify(none.options.actions)), []);
  assert.equal(none.options.badge, '/static/icons/badge-72.png');
});

test('an option button answers the ask once through its own route and says so, without opening anything', async () => {
  const env = load();
  const shown = await push(env, ASK);
  await click(env, shown, 'answer-1');
  assert.equal(env.seen.fetched.length, 1);
  const { url, init } = env.seen.fetched[0];
  assert.equal(url, '/attention/asks/12/answer');
  assert.equal(init.method, 'POST');
  assert.equal(init.credentials, 'include');
  assert.equal(init.headers['X-Muster-Push-Answer'], '1');
  assert.equal(init.headers['Content-Type'], 'application/x-www-form-urlencoded');
  assert.equal(init.body, 'option=Hold');
  const after = env.seen.shown[env.seen.shown.length - 1];
  assert.equal(after.options.body, 'Answered: Hold');
  assert.equal(after.options.tag, 'attention-ask-12');
  assert.deepEqual(JSON.parse(JSON.stringify(after.options.actions)), []);
  assert.equal(after.options.silent, true);
  assert.equal(after.options.data.url, '/attention/open/ask-12', 'a tap on the result still opens the ask');
  assert.deepEqual(env.seen.navigated, []);
  assert.deepEqual(env.seen.opened, []);
  assert.equal(env.seen.focused, 0);
});

test('each state the route reports replaces the notification with its words', async () => {
  for (const [reply, want] of [
    [{ status: 409, json: { state: 'already_answered' } }, 'Already answered.'],
    [{ status: 409, json: { state: 'expired' } }, 'This question expired.'],
    [{ status: 409, json: { state: 'closed' } }, 'This question is closed.'],
    [{ status: 409, json: { state: 'open_it' } }, 'Open muster to answer this one.'],
    [{ status: 404, json: { state: 'gone' } }, 'This question is not there any more.'],
    [{ status: 401, json: { error: 'sign in' } }, 'Sign in to muster to answer. Tap to open.'],
    [{ status: 0, type: 'opaqueredirect' }, 'Sign in to muster to answer. Tap to open.'],
    [{ status: 500 }, 'Could not answer. Tap to open.'],
    [new Error('offline'), 'Could not answer. Tap to open.'],
  ]) {
    const env = load({ reply });
    const shown = await push(env, ASK);
    await click(env, shown, 'answer-0');
    const after = env.seen.shown[env.seen.shown.length - 1];
    assert.equal(after.options.body, want, JSON.stringify(reply));
    assert.deepEqual(JSON.parse(JSON.stringify(after.options.actions)), [], 'no button to press again');
  }
});

test('Open and the body tap focus the open muster tab at the item, and answer nothing', async () => {
  for (const action of ['open', '', 'something-an-older-build-drew']) {
    const env = load();
    const shown = await push(env, { ...ASK, actions: [{ action: 'open', title: 'Open' }] });
    await click(env, shown, action);
    assert.deepEqual(env.seen.fetched, [], JSON.stringify(action));
    assert.deepEqual(env.seen.navigated, ['/attention/open/ask-12'], JSON.stringify(action));
    assert.equal(env.seen.focused, 1, JSON.stringify(action));
    assert.deepEqual(env.seen.opened, []);
  }
});

test('with no muster tab open, the tap opens a window at the item', async () => {
  const env = load({ tabs: 0 });
  const shown = await push(env, ASK);
  await click(env, shown, '');
  assert.deepEqual(env.seen.opened, ['/attention/open/ask-12']);
  assert.deepEqual(env.seen.fetched, []);
});

test('a notify-type push draws its buttons and badge too', async () => {
  const env = load();
  const shown = await push(env, {
    type: 'notify',
    id: 'officer-cap-hold-a-b',
    tag: 'officer-cap-hold-a-b',
    title: 'Officer a',
    data: { url: '/officers/a' },
    badge: '/static/badges/officer-96.png',
    actions: [{ action: 'open', title: 'Open' }],
  });
  assert.deepEqual(JSON.parse(JSON.stringify(shown.options.actions)), [{ action: 'open', title: 'Open' }]);
  assert.equal(shown.options.badge, '/static/badges/officer-96.png');
  await click(env, shown, 'open');
  assert.deepEqual(env.seen.navigated, ['/officers/a']);
});

async function message(env, data) {
  let p;
  env.handlers.message({ data, waitUntil: (x) => (p = x) });
  await p;
}

test('a withdrawal closes exactly the notification under its tag', async () => {
  const env = load({ showing: ['attention-ask-12', 'attention-ask-13', 'task-4-done'] });
  let p;
  env.handlers.push({
    data: { json: () => ({ type: 'resolved', id: 'ask-12', tag: 'attention-ask-12' }) },
    waitUntil: (x) => (p = x),
  });
  await p;
  assert.deepEqual(env.seen.closed, ['attention-ask-12']);
  assert.deepEqual(env.seen.shown, [], 'a withdrawal shows nothing');
});

test("a page's sweep asks the server about the attention notifications showing and closes only the stale ones", async () => {
  const env = load({
    showing: ['attention-ask-12', 'attention-ask-13', 'attention-episode-7', 'task-4-done', 'attention-ask-12'],
    reply: (url, init) => ({ status: 200, json: { stale: ['attention-ask-12', 'attention-episode-7', 'attention-ask-999'] } }),
  });
  await message(env, { type: 'SWEEP_NOTIFICATIONS' });
  assert.equal(env.seen.fetched.length, 1);
  const { url, init } = env.seen.fetched[0];
  assert.equal(url, '/api/push/stale-tags');
  assert.equal(init.method, 'POST');
  assert.equal(init.credentials, 'include');
  assert.deepEqual(JSON.parse(init.body), { tags: ['attention-ask-12', 'attention-ask-13', 'attention-episode-7'] });
  assert.deepEqual(env.seen.closed.sort(), ['attention-ask-12', 'attention-ask-12', 'attention-episode-7'],
    'the stale ones close (both copies of 12); 13, the task and a tag not showing are kept');
  // A second sweep at once is skipped (one per SWEEP_EVERY_MS).
  await message(env, { type: 'SWEEP_NOTIFICATIONS' });
  assert.equal(env.seen.fetched.length, 1);
});

test('a sweep with nothing of attention showing asks nothing; a failed answer closes nothing', async () => {
  const quiet = load({ showing: ['task-4-done'] });
  await message(quiet, { type: 'SWEEP_NOTIFICATIONS' });
  assert.deepEqual(quiet.seen.fetched, []);
  for (const reply of [{ status: 401, json: { stale: ['attention-ask-12'] } }, { status: 200 }, new Error('offline')]) {
    const env = load({ showing: ['attention-ask-12'], reply });
    await message(env, { type: 'SWEEP_NOTIFICATIONS' });
    assert.deepEqual(env.seen.closed, [], JSON.stringify(String(reply)));
  }
});
