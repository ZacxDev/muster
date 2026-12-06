import { execFileSync } from 'node:child_process';
import path from 'node:path';
import { Browser, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { dsn, e2eRoot, gotrueSecret, repoRoot, responsiveGotrueBrowserPort, responsiveGotrueMainPort, responsiveGotruePort, versionA } from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';
import { landedHome } from '../lib/nav';

// THE WIDTHS PASS ON THE PAGES ONLY A GOTRUE-MODE SERVER HAS. The password-mode
// spec (responsive-layout.spec.ts) cannot open /admin/*, /teams/*,
// /account/passkeys or /account/teams, so a page that scrolled sideways there —
// the admin Teams page on a phone, its "First manager" <select> as wide as its
// longest email — was invisible to it. Here, against a gotrue-mode muster and
// its own real GoTrue, signed in as the claimed admin who manages a team:
//
//   - at 390 (phone) and 1440 (laptop) no such page scrolls sideways, and at
//     1440 every one's <main> is at least 900px wide;
//   - the settings filter on an admin page narrows its TILES ONLY (operator
//     decision): a query that matches nothing hides every tile and says "No
//     settings match", while the page's working cards stay — and its "Confirm
//     it's you" dialog (#term-confirm, in the same grid) still opens visibly;
//   - the team page draws no Connector requests tile on a server with no
//     connector store (and does draw Team officers: the officer store is on
//     wherever there is a database).
//
// NOT WALKED HERE (each needs a live session or an officer's content set):
// the Share this session page and an officer's content entry page; their caps
// are pinned in Go (internal/api, internal/ui).
//
// 🔴 RED at the base: /admin/teams at 390 scrolled sideways, the filter hid
// #term-confirm, and the team page drew the Connector requests tile.

const compose = path.join(e2eRoot, 'gotrue', 'compose.yml');
const project = `muster-e2e-gotrue-${responsiveGotruePort}`;
const composeEnv = {
  ...process.env,
  MUSTER_E2E_GOTRUE_PROJECT: project,
  MUSTER_E2E_GOTRUE_PORT: String(responsiveGotruePort),
  MUSTER_E2E_GOTRUE_SITE: `http://localhost:${responsiveGotrueBrowserPort}`,
  // Passkeys ON in this spec's GoTrue (the compose file's default is off), so
  // /account/passkeys is the real page and its width is measured: with them
  // off it answers 404 "Passkeys are not available" (passkeyAccountCreds,
  // muster asks GoTrue's /settings), which the walk below refuses as a page
  // that did not open. The Passkeys link and tile stay drawn on every
  // gotrue-mode server either way (login_gotrue.go: a slow /settings read must
  // not hide them).
  MUSTER_E2E_GOTRUE_PASSKEYS: 'true',
};
const browserURL = `http://localhost:${responsiveGotrueBrowserPort}`;
const gotrueURL = `http://127.0.0.1:${responsiveGotruePort}`;
const stamp = Date.now().toString(36);
// A long address on purpose: the "First manager" <select> sizes to it.
const adminEmail = `responsive-admin-with-a-long-address-${stamp}@example.com`;
const adminPW = 'e2e-responsive-password-not-a-real-one';

let server: Running | undefined;
let teamID = '';

test.use({ storageState: { cookies: [], origins: [] } });

const serverEnv = () => ({ ...process.env, DATABASE_URL: dsn, MUSTER_PUBLIC_URL: browserURL, MUSTER_GOTRUE_URL: gotrueURL, MUSTER_GOTRUE_JWT_SECRET: gotrueSecret });

test.beforeAll(async () => {
  test.setTimeout(300_000);
  execFileSync('docker', ['compose', '-f', compose, 'up', '-d', '--wait'], { env: composeEnv, stdio: 'inherit' });
  execFileSync('go', ['run', './e2e/seed', '--accounts-only'], { cwd: repoRoot, stdio: 'inherit', env: { ...process.env, DATABASE_URL: dsn } });
  server = await startServer(versionA, responsiveGotrueMainPort, {
    MUSTER_AUTH_MODE: 'gotrue',
    MUSTER_DIRECT_CLIENTS: '1', // the browser reaches muster directly
    MUSTER_GOTRUE_URL: gotrueURL,
    MUSTER_GOTRUE_JWT_SECRET: gotrueSecret,
    MUSTER_BROWSER_PORT: String(responsiveGotrueBrowserPort),
    MUSTER_PUBLIC_URL: browserURL,
    MUSTER_PLUGINS: '1',
    MUSTER_PLUGIN_ORIGINS: 'https://*.viewer.example.net',
    MUSTER_MIRROR: '1',
  });
});

test.afterAll(async () => {
  try {
    await server?.stop();
    execFileSync('docker', ['compose', '-f', compose, 'down', '-v'], { env: composeEnv, stdio: 'inherit' });
  } finally {
    // The claim bound user 1 to this spec's GoTrue user, and the team is a
    // users row: the accounts reset removes both.
    execFileSync('go', ['run', './e2e/seed', '--accounts-only'], { cwd: repoRoot, stdio: 'inherit', env: { ...process.env, DATABASE_URL: dsn } });
  }
});

test.describe.configure({ mode: 'serial' });

const WIDTHS = [
  { w: 390, use: { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true } },
  { w: 1440, use: { viewport: { width: 1440, height: 900 }, isMobile: false, hasTouch: false } },
];

async function signInAt(browser: Browser, use: (typeof WIDTHS)[number]['use']): Promise<Page> {
  const ctx = await browser.newContext({ ...use, storageState: { cookies: [], origins: [] } });
  const page = await ctx.newPage();
  await page.goto(browserURL + '/login');
  await page.fill('#muster-email', adminEmail);
  await page.fill('#muster-password', adminPW);
  await Promise.all([page.waitForURL(landedHome(browserURL)), page.click('button[type=submit]')]);
  return page;
}

const geometry = (page: Page) =>
  page.evaluate(() => {
    const d = document.documentElement;
    const m = document.querySelector('main');
    return { scrollW: d.scrollWidth, clientW: d.clientWidth, mainW: m ? Math.round(m.getBoundingClientRect().width) : 0 };
  });

test('the admin claims and makes a team it manages', async ({ page }) => {
  test.setTimeout(120_000);
  const link = execFileSync(serverBinary(versionA), ['invite', '--claim-admin'], { env: serverEnv() }).toString().trim();
  await page.goto(link);
  await page.fill('#claim-email', adminEmail);
  await page.fill('#claim-password', adminPW);
  await page.fill('#claim-password2', adminPW);
  await Promise.all([page.waitForURL(landedHome(browserURL)), page.click('button[type=submit]')]);
  const teamName = `Responsive ${stamp}`;
  await page.goto(browserURL + '/admin/teams');
  await page.fill('#team-name', teamName);
  await page.selectOption('#team-manager', { label: adminEmail });
  await Promise.all([page.waitForURL(browserURL + '/admin/teams'), page.click('form[action="/admin/teams"] button[type=submit]')]);
  teamID = (await page.locator('#admin-teams [data-team-id]', { has: page.locator('[data-team-name]', { hasText: teamName }) }).getAttribute('data-team-id')) ?? '';
  expect(teamID, 'the team was made').toMatch(/^\d+$/);
});

for (const { w, use } of WIDTHS) {
  test(`at ${w}px no gotrue-only page scrolls sideways${w === 1440 ? ', and every one is at least 900px' : ''}`, async ({ browser }) => {
    test.setTimeout(180_000);
    expect(teamID, 'the team from the first test').toMatch(/^\d+$/);
    const page = await signInAt(browser, use);
    try {
      const routes = [
        '/account', '/account/passkeys', '/account/teams', '/account/tokens',
        '/admin/users', '/admin/invites', '/admin/teams', '/admin/apps',
        `/teams/${teamID}`, `/teams/${teamID}/hosts`, `/teams/${teamID}/plugins`,
      ];
      const bad: string[] = [];
      for (const route of routes) {
        const resp = await page.goto(browserURL + route, { waitUntil: 'load' });
        expect(resp?.status(), `${route} opens`).toBeLessThan(400);
        // The page itself, not a notice drawn at 200 in its place.
        if (route === '/account/passkeys') await expect(page.getByRole('heading', { level: 1 }), `${route} is the passkeys page`).toHaveText('Passkeys');
        await page.waitForTimeout(250);
        const g = await geometry(page);
        if (g.scrollW > g.clientW) bad.push(`${route}: scrolls sideways (${g.scrollW} > ${g.clientW})`);
        if (w === 1440 && g.mainW < 900) bad.push(`${route}: main is ${g.mainW}px`);
      }
      expect(bad).toEqual([]);
    } finally {
      await page.context().close();
    }
  });
}

test('on an admin page the filter narrows the tiles only, and never hides the confirm dialog', async ({ browser }) => {
  test.setTimeout(120_000);
  const page = await signInAt(browser, WIDTHS[1].use);
  try {
    await page.goto(browserURL + '/admin/users');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Users');
    const box = page.getByRole('searchbox', { name: 'Filter settings' });
    const tiles = page.locator('[data-settings-tile]:visible');
    await expect(tiles.first()).toBeVisible();
    await expect(page.locator('#term-confirm'), 'CONTROL: the page has its confirm dialog').toHaveCount(1);

    await box.fill('invite');
    await expect(tiles).toHaveCount(1);
    await expect(page.locator('#settings-filter-count')).toHaveText('1 setting matches');

    await box.fill('zqxjv');
    await expect(tiles).toHaveCount(0);
    await expect(page.locator('#settings-filter-empty')).toBeVisible();
    await expect(page.locator('#settings-filter-count')).toHaveText('No settings match');
    // The working cards are not the filter's: the user list stays.
    await expect(page.locator('#admin-users')).toBeVisible();
    // Nothing the filter hid holds the dialog or a script.
    expect(await page.locator('[data-settings-out] dialog, [data-settings-out] script, dialog[data-settings-out], script[data-settings-out]').count()).toBe(0);
    // The symptom itself: the dialog still opens VISIBLY.
    await page.locator('#term-confirm').evaluate((d) => (d as HTMLDialogElement).showModal());
    await expect(page.locator('#term-confirm')).toBeVisible();
    await page.locator('#term-confirm').evaluate((d) => (d as HTMLDialogElement).close());

    await box.press('Escape');
    await expect(page.locator('#settings-filter-empty')).toBeHidden();
  } finally {
    await page.context().close();
  }
});

test('the team page draws a tile only for a page this server serves', async ({ browser }) => {
  test.setTimeout(60_000);
  const page = await signInAt(browser, WIDTHS[0].use);
  try {
    await page.goto(browserURL + `/teams/${teamID}`);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText(`Responsive ${stamp}`);
    // The officer store is on wherever there is a database; connectors are
    // off (no MUSTER_CONNECTOR_ENCRYPTION_KEY): its tile is not drawn.
    const hrefs = await page.locator('[data-settings-tile] a[data-tile]').evaluateAll((as) => as.map((a) => a.getAttribute('href')));
    expect(hrefs).toEqual([`/teams/${teamID}/chief`, `/teams/${teamID}/hosts`, `/teams/${teamID}/plugins`, `/teams/${teamID}/officers`]);
  } finally {
    await page.context().close();
  }
});
