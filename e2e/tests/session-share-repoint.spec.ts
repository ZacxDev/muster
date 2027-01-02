import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { sessionShareRepointPort } from '../lib/env';
import { cc, entryMatches, mirroredEntries, MirrorRig } from '../lib/mirrorhost';

// SESSION LINKS: 14 DAYS, AND POINTING AN ENDED LINK AT THE WINDOW AGAIN
// (internal/api session_share.go, session_share_repoint.go), against a REAL
// muster-server and a REAL muster-mirror built with `-tags e2emirror`. The
// fake host's session main is a Claude Code pane whose transcript this spec
// writes. Its window GOES AWAY the way a tmux restart makes it go: the host
// comes back listing no main (the link ends), then lists main again — and the
// owner points the ended link at it on the Share page. Every name and line is
// invented.
test.use({ viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

const rig = new MirrorRig(sessionShareRepointPort, 'e2e-repoint');
const origin = rig.origin;
const host = rig.host;
const sharePage = `${origin}/session-shares?host=${encodeURIComponent(host)}&session=main`;

test.beforeAll(async () => {
  await rig.start();
});

test.afterEach(async () => {
  await rig.stopHost();
});

test.afterAll(async () => {
  await rig.stop();
});

// hostWith (re)starts the fake host listing sessions (main a Claude pane
// showing transcript when listed) and waits until the hub lists them so.
async function hostWith(page: Page, sessions: string, transcript: string) {
  await rig.startHost({ MUSTER_MIRROR_E2E_SESSIONS: sessions, MUSTER_MIRROR_E2E_CLAUDE: 'main=' + transcript });
  const wantMain = sessions.split(',').includes('main');
  await expect
    .poll(
      async () => {
        if (!rig.log.includes('muster-mirror: connected to ')) return 'muster-mirror not connected yet';
        const rows = mirroredEntries(await (await page.request.get(origin + '/ui/nav/agents')).text()).filter((e) => e.markup.includes(`host=${encodeURIComponent(host)}&`));
        if (!rows.some((e) => e.state === 'online')) return 'the host is not listed online';
        // (A session that just went away may linger as an offline row: only
        // an ONLINE main counts.)
        const main = rows.filter((e) => e.state === 'online' && entryMatches(e.markup, 'data-f-session="main"'));
        if (wantMain !== main.length > 0) return wantMain ? 'main not listed yet' : 'main still listed';
        return 'ready';
      },
      { message: `the host lists ${sessions} (muster-mirror log:\n${rig.log})`, timeout: 30_000 },
    )
    .toBe('ready');
}

// makeLink makes a read-only link of lifetime on main's Share page and
// returns its address and the expiry the page drew (epoch ms).
async function makeLink(page: Page, lifetime: string): Promise<{ link: string; until: number }> {
  await page.goto(sharePage);
  await expect(page.locator('#session-shares')).toBeVisible();
  await page.locator(`input[name="lifetime"][value="${lifetime}"]`).check();
  await page.locator('#session-share-new button[type="submit"]').click();
  const made = page.locator('#session-share-made');
  await expect(made).toContainText('Anyone with this link can watch this session');
  const until = Number(await made.locator('time[data-plain-when]').getAttribute('data-plain-when'));
  await made.locator('summary').click();
  let link = await made.locator('input[type="text"]').inputValue();
  if (link.startsWith('/')) link = origin + link;
  expect(link).toMatch(/\/w\/[A-Za-z0-9_-]{43}$/);
  return { link, until };
}

test('the owner makes a link that lasts 14 days', async ({ page }) => {
  await rig.login(page);
  await hostWith(page, 'main', rig.transcript(cc.prompt('Fix the login page') + cc.reply('A reply for the long link')));
  await page.goto(sharePage);
  // The five choices, in order, and 24 hours still the default.
  await expect(page.locator('#session-share-new input[name="lifetime"]')).toHaveCount(5);
  expect(await page.locator('#session-share-new input[name="lifetime"]').evaluateAll((els) => els.map((e) => (e as HTMLInputElement).value))).toEqual(['1h', '8h', '24h', '7d', '14d']);
  await expect(page.locator('input[name="lifetime"][value="24h"]')).toBeChecked();
  await expect(page.locator('#session-share-new')).toContainText('14 days');
  const before = Date.now();
  const { until } = await makeLink(page, '14d');
  const days = (until - before) / 86_400_000;
  expect(days, 'the link works for 14 days').toBeGreaterThan(13.99);
  expect(days).toBeLessThan(14.01);
  await expect(page.locator('#session-share-links [data-share-link]')).toHaveCount(1);
});

test('a link whose window went away is pointed at the window again, and the same address works', async ({ page, browser }) => {
  const line = 'A reply that outlives a tmux restart';
  const transcript = rig.transcript(cc.prompt('Fix the login page') + cc.reply(line));
  await rig.login(page);
  await hostWith(page, 'main', transcript);
  // The test above left its 14-day link on this same session, on this same
  // server: it would end with main too and be listed beside this one. Revoke
  // whatever works here first, so this test's link is the only one.
  await page.goto(sharePage);
  const leftover = page.locator('#session-share-links [data-share-link]');
  while ((await leftover.count()) > 0) {
    const n = await leftover.count();
    await leftover.first().getByRole('button', { name: 'Revoke' }).click();
    await expect(leftover).toHaveCount(n - 1);
  }
  const { link, until } = await makeLink(page, '8h');

  const stranger = await browser.newContext({ storageState: { cookies: [], origins: [] } });
  const sp = await stranger.newPage();
  await sp.goto(link);
  await expect(sp.locator('#mv-log')).toContainText(line, { timeout: 15_000 });

  // The window goes away: the host comes back without main.
  await hostWith(page, 'other', transcript);
  await expect(sp.locator('main')).toContainText('This link no longer works', { timeout: 30_000 });
  expect((await (await stranger.newPage()).goto(link))?.status(), 'the link once its window went away').toBe(404);

  // main is back. Its Share page lists the ended link, with the button.
  await hostWith(page, 'other,main', transcript);
  await page.goto(sharePage);
  const ended = page.locator('#session-share-ended [data-share-ended]');
  await expect(ended).toHaveCount(1);
  await expect(page.getByRole('heading', { name: 'Links that stopped when their window went away' })).toBeVisible();
  await expect(page.locator('#session-share-links [data-share-link]')).toHaveCount(0);
  await ended.getByRole('button', { name: 'Point at this window' }).click();

  // It works again: listed as working, until the SAME time.
  const row = page.locator('#session-share-links [data-share-link]');
  await expect(row).toHaveCount(1);
  await expect(page.locator('#session-share-ended')).toHaveCount(0);
  expect(Number(await row.locator('time[data-plain-when]').getAttribute('data-plain-when')), 'the expiry is unchanged').toBe(until);
  const again = await stranger.newPage();
  const resp = await again.goto(link);
  expect(resp?.status(), 'the same address after the re-point').toBe(200);
  await expect(again.locator('#mv-log')).toContainText(line, { timeout: 15_000 });
  await stranger.close();
});
