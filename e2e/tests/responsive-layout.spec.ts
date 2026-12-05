import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { responsivePort, responsiveConnectPort, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { signIn } from '../lib/signin';

// EVERY PAGE IS WIDE BY DEFAULT, AND THE SETTINGS ARE TILES YOU CAN FILTER AND
// SEARCH (internal/ui nav_layout.go, settings.go), in a real browser against a
// real muster-server with the optional pages on, signed in as the operator
// (password mode: the operator is the admin):
//
//   - at 390 (phone), 820 (tablet), 1440 (laptop) and 2560 (ultrawide), no
//     page scrolls sideways, and at 1440 every page's <main> is at least 900px
//     wide — except the pages kept narrow by design (KEPT_NARROW, the same
//     pages as internal/api keptNarrowPages);
//   - the Account page's filter box narrows its tiles and cards, says "No
//     settings match" when nothing does, and Escape clears it;
//   - the global search (the sidebar's magnifier) finds a settings page and
//     opens it.
//
// 🔴 RED at the base: every server-authored page's column was max-w-sm (a
// 384px <main> at 1440), the Account page drew bare links with no filter, and
// the search found no settings page.

const origin = `http://localhost:${responsivePort}`;
let server: Running | undefined;

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  server = await startServer(versionTerm, responsivePort, {
    MUSTER_MIRROR: '1',
    MUSTER_PAGES: '1',
    MUSTER_PLUGINS: '1',
    MUSTER_PLUGIN_ORIGINS: 'https://*.viewer.example.net',
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x52).toString('base64'),
    MUSTER_MORNING_REPORT: '1',
    MUSTER_MORNING_REPORT_TZ: 'UTC',
    MUSTER_CONNECT_PORT: String(responsiveConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${responsiveConnectPort}`,
  });
});

test.afterAll(async () => {
  await server?.stop();
});

// Every nav page the operator can open on this server.
const ROUTES = [
  '/tasks', '/connectors', '/attention', '/answers', '/pages', '/flows', '/plugins', '/rules', '/usage',
  '/officers', '/officers/new', '/officers/spawns', '/morning',
  '/account', '/account/credentials', '/account/tokens', '/account/features', '/account/hosts', '/account/apps',
  '/admin/apps',
];
// Kept narrow by design (one small form): adding a machine by its code.
const KEPT_NARROW = new Set(['/account/hosts']);

const WIDTHS = [
  { w: 390, use: { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true } },
  { w: 820, use: { viewport: { width: 820, height: 1180 }, hasTouch: true } },
  { w: 1440, use: { viewport: { width: 1440, height: 900 } } },
  { w: 2560, use: { viewport: { width: 2560, height: 1440 } } },
];

const geometry = (page: Page) =>
  page.evaluate(() => {
    const d = document.documentElement;
    const m = document.querySelector('main');
    return { scrollW: d.scrollWidth, clientW: d.clientWidth, mainW: m ? Math.round(m.getBoundingClientRect().width) : 0 };
  });

for (const { w, use } of WIDTHS) {
  test.describe(`at ${w}px`, () => {
    test.use(use);
    test(`no page scrolls sideways${w === 1440 ? ', and every wide page is at least 900px' : ''}`, async ({ page }) => {
      await signIn(page, origin);
      const bad: string[] = [];
      for (const route of ROUTES) {
        const resp = await page.goto(origin + route, { waitUntil: 'load' });
        expect(resp?.status(), `${route} opens`).toBeLessThan(400);
        await page.waitForTimeout(250);
        const g = await geometry(page);
        if (g.scrollW > g.clientW) bad.push(`${route}: scrolls sideways (${g.scrollW} > ${g.clientW})`);
        if (w === 1440 && !KEPT_NARROW.has(route) && g.mainW < 900) bad.push(`${route}: main is ${g.mainW}px`);
        if (w === 1440 && KEPT_NARROW.has(route) && g.mainW >= 900) bad.push(`${route}: kept narrow, but main is ${g.mainW}px`);
      }
      expect(bad).toEqual([]);
    });
  });
}

test.describe('settings', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('the Account filter narrows the tiles and cards, says when nothing matches, and Escape clears it', async ({ page }) => {
    await signIn(page, origin);
    await page.goto(origin + '/account');
    const box = page.getByRole('searchbox', { name: 'Filter settings' });
    await expect(box).toBeVisible();
    const tiles = page.locator('[data-settings-tile]:visible');
    const cards = page.locator('[data-settings-cards] > :visible');
    const allTiles = await tiles.count();
    const allCards = await cards.count();
    expect(allTiles, 'tiles before filtering').toBeGreaterThan(3);
    expect(allCards, 'cards before filtering').toBeGreaterThan(1);

    await box.fill('access');
    await expect(tiles).toHaveCount(1);
    await expect(tiles.locator('a#account-tokens')).toBeVisible();
    await expect(page.locator('#settings-filter-empty')).toBeHidden();

    await box.fill('zqxjv');
    await expect(tiles).toHaveCount(0);
    await expect(cards).toHaveCount(0);
    await expect(page.locator('#settings-filter-empty')).toBeVisible();
    await expect(page.locator('#settings-filter-empty')).toHaveText('No settings match.');
    await expect(page.locator('#settings-filter-count')).toHaveText('No settings match');

    await box.press('Escape');
    await expect(box).toHaveValue('');
    await expect(tiles).toHaveCount(allTiles);
    await expect(cards).toHaveCount(allCards);
    await expect(page.locator('#settings-filter-empty')).toBeHidden();
  });

  test('the global search finds a settings page and opens it', async ({ page }) => {
    await signIn(page, origin);
    await page.goto(origin + '/tasks');
    await page.locator('#sidebar-search').click();
    const input = page.locator('#switcher-search-input');
    await expect(input).toBeVisible();
    await input.fill('access keys');
    const hit = page.locator('#switcher-search-results [role="option"][data-type="screen"]', { hasText: 'Access keys' }).first();
    await expect(hit).toBeVisible();
    await expect(hit.locator('[data-palette-kind]')).toHaveText(/^Setting · /);
    await Promise.all([page.waitForURL(origin + '/account/tokens'), hit.click()]);
  });
});
