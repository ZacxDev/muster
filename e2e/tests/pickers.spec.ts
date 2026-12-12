import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { Locator } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { pickersConnectPort, pickersFakePort, pickersPort, repoRoot, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';

// EVERY SEARCH PICKER RANKS BY ONE RULE (internal/searchrank; in the browser
// window.musterRank for the tier and window.musterKey for the order the
// pickers sort by): the label STARTS with the query, then a WORD in it does,
// then it is anywhere in it, then its letters are in it in order — and within
// a tier, a label holding each typed word WHOLE first. Three pickers, each
// driven end to end against a real muster-server whose upstreams are fakes this
// spec runs (the e2eterm build's MUSTER_E2E_GITHUB_API / _OPENROUTER_MODELS, and
// a fake permission router behind MUSTER_ROUTER_URL). The repo picker lists a
// GitHub App's installation repositories — muster's only GitHub identity — so
// the fake also plays the App's API (installations, an installation token, the
// installation's repositories), signed for with a key this spec generates:
//
//   the new-task sheet's repo, model and directory pickers. (The dispatch
//   dialog carried the repo and model pickers too, and a task picker; it was
//   deleted, docs/design/chief-dispatch.md phase 2.)
//
// Each gets four entries for "kw", one per tier, served in the REVERSE of the
// ranked order, so the order can only come out right by being ranked:
//
//   tier 0  starts with kw          tier 1  a word starts with kw
//   tier 2  kw inside a word        tier 3  k … w, in order only
//
// The directory picker is also driven with "gpt 6 luna" against a router that
// answers in the WRONG order with an unmatched path first: one tier, so only
// the whole-word key orders it, and the unmatched path goes last.
//
// And the browser's copy of the rule is run over the Go copy's own table
// (internal/searchrank/testdata/cases.json: musterRank over its tier rows,
// musterKey over its order rows): one table, two implementations.

const origin = `http://localhost:${pickersPort}`;
const fake = `http://127.0.0.1:${pickersFakePort}`;

// The four fixtures per picker, in RANKED order (served reversed).
const REPOS = ['kwanza/app', 'acme/old-kwik', 'acme/makwa', 'acme/kiwi'];
const MODELS = ['kwen/kwen-3', 'acme/old-kwik', 'acme/makwa-2', 'acme/kiwi-1'];
const DIRS = ['kwork/base', '/srv/old-kwik', '/srv/makwa', '/srv/kiwi-tools'];
// "gpt 6 luna" in the directory picker, in RANKED order: one tier (each word
// somewhere), the whole 6 before the 6 of 5.6, then the path that matches no
// word (a remote result the router matched by its own rule). The router
// serves them as LUNA_SERVED: unmatched first, 5.6 before 6.
const LUNA_DIRS = ['/srv/gpt-6-luna', '/srv/gpt-5.6-luna', '/srv/aa-notes'];
const LUNA_SERVED = ['/srv/aa-notes', '/srv/gpt-5.6-luna', '/srv/gpt-6-luna'];

// The fake GitHub App: an invented id, an allowlisted invented account, and a
// throwaway key (the server only needs one that parses; the fake checks no JWT).
const APP_ID = '424242';
const APP_ACCOUNT = { login: 'e2e-picker', id: 4242, type: 'User' };
const APP_KEY = crypto.generateKeyPairSync('rsa', { modulusLength: 2048 }).privateKey.export({ type: 'pkcs1', format: 'pem' }).toString();

let server: Running | undefined;
let upstream: http.Server | undefined;

test.use({ storageState: { cookies: [], origins: [] }, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

test.beforeAll(async () => {
  test.setTimeout(120_000);
  upstream = http.createServer((req, res) => {
    res.setHeader('Content-Type', 'application/json');
    const u = new URL(req.url || '/', fake);
    if (u.pathname === '/app/installations') return res.end(JSON.stringify([{ id: 77, account: APP_ACCOUNT }]));
    if (u.pathname === '/app/installations/77/access_tokens') {
      return res.end(JSON.stringify({ token: 'ghs_e2e_picker_not_a_real_token', expires_at: new Date(Date.now() + 3600_000).toISOString() }));
    }
    if (u.pathname === '/installation/repositories') {
      return res.end(JSON.stringify({ total_count: REPOS.length, repositories: REPOS.slice().reverse().map((full_name) => ({ full_name, private: false })) }));
    }
    if (u.pathname === '/models') return res.end(JSON.stringify({ data: MODELS.slice().reverse().map((id) => ({ id })) }));
    // The permission router's directory read. A real one matches by its own
    // rule; this one answers everything, reversed, and the picker ranks it.
    if (u.pathname === '/api/directories') {
      if ((u.searchParams.get('q') || '').includes('luna')) return res.end(JSON.stringify({ directories: LUNA_SERVED }));
      return res.end(JSON.stringify({ directories: DIRS.slice().reverse() }));
    }
    res.end('{}');
  });
  await new Promise<void>((r) => upstream!.listen(pickersFakePort, '127.0.0.1', () => r()));
  server = await startServer(versionTerm, pickersPort, {
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_GITHUB_APP_ID: APP_ID,
    MUSTER_GITHUB_APP_PRIVATE_KEY: APP_KEY,
    MUSTER_GITHUB_APP_ACCOUNTS: `${APP_ACCOUNT.login}:${APP_ACCOUNT.id}`,
    // The App reaches agents only through the connector store, which needs its
    // key, its listener and the URL agents are told to use.
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x4d).toString('base64'),
    MUSTER_CONNECT_PORT: String(pickersConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${pickersConnectPort}`,
    MUSTER_E2E_GITHUB_API: fake,
    MUSTER_E2E_OPENROUTER_MODELS: fake + '/models',
    // A router instead of the standalone declaration (the two are exclusive).
    MUSTER_STANDALONE: '',
    MUSTER_ROUTER_URL: fake,
    MUSTER_ROUTER_TOKEN: 'e2e-router-token-not-a-real-one',
  });
});

test.afterAll(async () => {
  await server?.stop();
  await new Promise<void>((r) => (upstream ? upstream.close(() => r()) : r()));
});

// shown is a combobox's visible options, top to bottom, as labels, kept to the
// fixture set (seeded quick-picks and other rows are someone else's).
const shown = (box: Locator, mine: string[]) =>
  box.locator('[data-combobox-option]').evaluateAll(
    (els, m) => els.filter((e) => !e.classList.contains('hidden')).map((e) => e.getAttribute('data-label') || '').filter((l) => (m as string[]).includes(l)),
    mine,
  );

async function expectRanked(box: Locator, mine: string[], label: string) {
  await box.locator('[data-combobox-input]').fill('kw');
  await expect.poll(() => shown(box, mine), { message: `${label}: "kw" ranked prefix, word start, substring, letters in order` }).toEqual(mine);
  // Closed again, so the open list covers nothing the next step taps.
  await box.locator('[data-combobox-input]').press('Escape');
}

test("the browser's rank agrees with the Go rank on the shared table", async ({ page }) => {
  await signIn(page, origin);
  const table = JSON.parse(fs.readFileSync(path.join(repoRoot, 'internal/searchrank/testdata/cases.json'), 'utf8')) as {
    cases: { label: string; q: string; tier: number; why: string }[];
    orders: { q: string; labels: string[]; want: string[]; why: string }[];
  };
  expect(table.cases.length, 'the table has rows').toBeGreaterThan(10);
  const got = await page.evaluate((cases) => cases.map((c) => (window as any).musterRank(c.label, c.q)), table.cases);
  const bad = table.cases.map((c, i) => (got[i] === c.tier ? '' : `${c.label} / ${c.q}: ${got[i]} want ${c.tier} (${c.why})`)).filter((s) => s);
  expect(bad).toEqual([]);
  // The order rows: each row's matching labels, stably sorted by
  // window.musterKey, are its literal want (searchrank Key, by the Go test).
  expect(table.orders.length, 'the table has order rows').toBeGreaterThan(3);
  const sorted = await page.evaluate(
    (orders) =>
      orders.map((o) => {
        const key = (l: string) => (window as any).musterKey(l, o.q) as number;
        return o.labels.filter((l) => key(l) >= 0).sort((a, b) => key(a) - key(b));
      }),
    table.orders,
  );
  const badOrders = table.orders.map((o, i) => (JSON.stringify(sorted[i]) === JSON.stringify(o.want) ? '' : `${o.q}: ${JSON.stringify(sorted[i])} want ${JSON.stringify(o.want)} (${o.why})`)).filter((s) => s);
  expect(badOrders).toEqual([]);
});

test('the new-task sheet ranks its repo and model pickers', async ({ page }) => {
  await signIn(page, origin);
  await page.goto(origin + '/tasks');
  await page.click('#fab-tasks');
  const sheet = page.locator('#task-modal form');
  await expect(sheet).toBeVisible();
  await sheet.locator('summary[aria-label="Advanced options"]').click(); // Advanced: model and repository
  const repo = sheet.locator('[data-combobox]:has(input[name="repo"])');
  await expect(repo.locator('[data-combobox-option]', { hasText: REPOS[0] })).toHaveCount(1, { timeout: 15_000 });
  await expectRanked(repo, REPOS, 'repos');

  const model = sheet.locator('[data-combobox][data-combobox-remote="/api/openrouter/models"]');
  await expectRanked(model, MODELS, 'models');
});

test('the new-task sheet ranks its directory picker', async ({ page }) => {
  await signIn(page, origin);
  await page.goto(origin + '/tasks');
  await page.click('#fab-tasks');
  const box = page.locator('#task-modal [data-combobox][data-combobox-remote="/api/directories"]');
  await page.locator('#task-modal summary[aria-label="Advanced options"]').click(); // the directory is an advanced field
  await expect(box).toBeVisible();
  await expect(box).toHaveAttribute('data-directories', 'ok');
  await expectRanked(box, DIRS, 'directories');
});

// The order WITHIN a tier, end to end: "gpt 6 luna" matches both luna paths at
// tier 3, so only window.musterKey (cbArrange) puts the whole 6 first — by
// musterRank alone they keep the router's order, 5.6 first. The unmatched
// remote path sorts after every match (key 8): at 4, as before keys doubled,
// it would sort above both tier-3 matches (keys 6 and 7).
test('the directory picker puts the whole word first and an unmatched result last', async ({ page }) => {
  await signIn(page, origin);
  await page.goto(origin + '/tasks');
  await page.click('#fab-tasks');
  const box = page.locator('#task-modal [data-combobox][data-combobox-remote="/api/directories"]');
  await page.locator('#task-modal summary[aria-label="Advanced options"]').click();
  await expect(box).toBeVisible();
  await expect(box).toHaveAttribute('data-directories', 'ok');
  await box.locator('[data-combobox-input]').fill('gpt 6 luna');
  await expect.poll(() => shown(box, LUNA_DIRS), { message: 'gpt 6 luna: the whole 6, then the 6 of 5.6, then the unmatched path' }).toEqual(LUNA_DIRS);
});
