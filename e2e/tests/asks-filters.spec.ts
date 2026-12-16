import { execFileSync } from 'node:child_process';
import type { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { asksFiltersPort, dsn, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE ASKS PAGE'S FILTER (internal/api asks_filter.go): the address names it
// (?from=<source>, ?type=<type>) — a session page's asks badge links with
// ?from= — in a real browser against a real muster-server with plugins on, at
// a phone (390×844, touch), a desktop (1440×900) and a phone with no script:
//
//   - the feed draws NO chip row (operator decision: the one feed);
//   - ?from= the marketing officer keeps only what it raised — its questions
//     and the step-up card a SESSION filed for its draft (drawn as the draft's
//     own card, so the drafts list does not draw it again), and on History's
//     Done its answered question — and its line says whose asks these are,
//     with Show all back to every one; ?type= narrows it again;
//   - nothing of the other owner's (the same officer id) is ever listed.
//
// The queue is fixture rows (e2e/asksfiltfix), re-seeded before every test.
//
// 🔴 RED AT THE BASE: the feed drew a chip row.

const origin = `http://localhost:${asksFiltersPort}`;
const stamp = 'filters' + Date.now().toString(36);
let server: Running | undefined;
type Ids = Record<string, number>;
let ids: Ids;

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/asksfiltfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, asksFiltersPort, { MUSTER_PLUGINS: '1', MUSTER_FOCUS_INTERVAL: '0' });
});

test.beforeEach(async () => {
  ids = JSON.parse(fix('seed', '1', stamp)) as Ids;
});

test.afterAll(async () => {
  try {
    fix('clear', '1', stamp);
  } finally {
    await server?.stop();
  }
});

// The ids of the cards a list holds, by their element ids' prefix.
async function listed(page: Page, list: string, prefix: string): Promise<number[]> {
  const out = await page.locator(`${list} > li[id^="${prefix}"]`).evaluateAll((els, p) => els.map((e) => Number(e.id.slice((p as string).length))), prefix);
  return out.sort((a, b) => a - b);
}

// What the fixture's own ids are, of those listed (the leg's database is
// shared: another spec's rows may be on the page too).
const OWN = ['mkt_ask', 'mkt_ask2', 'mkt_stepup', 'mkt_answered', 'mkt_draft', 'product_ask', 'agent_ask', 'agent_ask2', 'agent_answered', 'agent_draft',
  'session_ask', 'notice', 'other_mkt_ask', 'other_sales_ask', 'other_draft'];
const mine = (got: number[]) => got.filter((id) => OWN.some((k) => ids[k] === id)).sort((a, b) => a - b);
const sorted = (...n: number[]) => n.slice().sort((a, b) => a - b);

for (const vp of [
  { name: 'phone 390×844', js: true, use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop 1440×900', js: true, use: { viewport: { width: 1440, height: 900 } } },
  { name: 'phone 390×844, no script', js: false, use: { viewport: { width: 390, height: 844 }, javaScriptEnabled: false } },
]) {
  test.describe(vp.name, () => {
    test.use(vp.use);

    test('the feed draws no chip row; a ?from= link shows only what the marketing officer raised, and Show all shows every ask', async ({ page }) => {
      await signIn(page, origin);
      await page.goto(origin + '/attention');
      await expect(page.locator('[data-asks-chips], [data-asks-chip]')).toHaveCount(0);
      await expect(page.locator('body')).not.toContainText('OTHER OWNER');
      const allOpen = mine(await listed(page, '#attention-items', 'ask-'));
      expect(allOpen.length, 'control: the unfiltered feed lists the other sources too').toBeGreaterThan(3);

      // A session page's badge's link: ?from= the source.
      await page.goto(origin + '/attention?from=officer%3A1%3Amarketing%3Aacme');
      expect(mine(await listed(page, '#attention-items', 'ask-')), 'the feed').toEqual(sorted(ids.mkt_ask, ids.mkt_ask2, ids.mkt_stepup));
      // ONE DRAFT, ONE CARD: the draft is the step-up card's, not drawn again.
      expect(mine(await listed(page, '#asks-drafts-pending', 'draft-')), 'the drafts list').toEqual([]);
      await expect(page.locator('body')).not.toContainText('OTHER OWNER');
      await expect(page.locator('[data-asks-chips], [data-asks-chip]')).toHaveCount(0);
      // History's Done, under the same filter: its answered question.
      await page.goto(origin + '/attention/history?from=officer%3A1%3Amarketing%3Aacme');
      expect(mine(await listed(page, '#attention-answered', 'answered-')), 'Done').toEqual([ids.mkt_answered]);

      // Show all clears it.
      await page.goto(origin + '/attention?from=officer%3A1%3Amarketing%3Aacme');
      const all = page.locator('[data-testid="asks-filter"] [data-asks-filter-all]');
      await expect(all).toBeVisible();
      if (vp.use.hasTouch) await all.tap();
      else await all.click();
      await expect(page).toHaveURL(origin + '/attention');
      expect(mine(await listed(page, '#attention-items', 'ask-'))).toEqual(allOpen);
    });

    test('a type and a source together', async ({ page }) => {
      await signIn(page, origin);
      await page.goto(origin + '/attention?from=officer%3A1%3Amarketing%3Aacme&type=confirmation');
      expect(mine(await listed(page, '#attention-items', 'ask-'))).toEqual([ids.mkt_stepup]);
      await expect(page.locator('[data-asks-chips], [data-asks-chip]')).toHaveCount(0);
    });
  });
}
