import { execFileSync } from 'node:child_process';
import { test, expect } from '../lib/fixtures';
import { dsn, pagesFleetConnectPort, pagesFleetPort, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE FLEET BLOCKS (internal/pages fleet.go; docs/pages.md#sessions-and-officers)
// on a 360px phone, through a share link, in a real Chromium against a real
// muster-server. The page (e2e/pagesfix fleet) is a fleet of two sessions —
// a waiting one with a very long name and 30 messages ("Message 1" …
// "Message 30", one a minute, every fifth but the last a nudge "Continue"),
// url /agents/101, and "Busy one" (one message "Ship it"), url /agents/202 —
// and one officer over its budget:
//
//   - nothing is wider than the phone: the page does not scroll sideways, and
//     the long name is cut with an ellipsis inside its card;
//   - the waiting session's card shows its newest message, "Message 30"; a
//     tap on it opens the history, every message newest first, in a list
//     that scrolls on its own, a nudge dimmed; a tap on "Close" closes it;
//   - "Open session" on each card opens a new tab at THAT card's url.
//
// ⚠ WHAT THIS CANNOT SHOW: a real finger's fling (the list is scrolled by
// the wheel, the browser's own scroll of it).

const origin = `http://localhost:${pagesFleetPort}`;
const KEY = Buffer.alloc(32, 0x6d).toString('base64');
let server: Running | undefined;
let token = '';

const fix = (cmd: 'fleet' | 'fleet-clear') =>
  execFileSync('go', ['run', './e2e/pagesfix', cmd, '1'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY },
  }).toString();

test.use({ viewport: { width: 360, height: 780 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, pagesFleetPort, {
    MUSTER_PAGES: '1',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
    MUSTER_CONNECT_PORT: String(pagesFleetConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${pagesFleetConnectPort}`,
  });
  token = (JSON.parse(fix('fleet')) as { token: string }).token;
  expect(token.length, 'the fixture made a live link').toBeGreaterThan(20);
});

test.afterAll(async () => {
  if (server) fix('fleet-clear');
  await server?.stop();
});

test('a session card opens its history newest first, scrolls, closes, and opens its own session', async ({ page }) => {
  const ctx = page.context();
  // The sessions' screens answer here, so the new tab's address is the
  // link's and not a sign-in redirect.
  for (const id of ['101', '202']) {
    await ctx.route(`${origin}/agents/${id}`, (r) => r.fulfill({ status: 200, contentType: 'text/html', body: `<p>session ${id}</p>` }));
  }
  await page.goto(`${origin}/s/${token}`);
  const frame = page.frameLocator('iframe#page');

  const cards = frame.locator('.mp-fleet article.mp-session');
  await expect(cards).toHaveCount(2);
  const waiting = cards.filter({ hasText: 'Waiting one' });
  const busy = cards.filter({ hasText: 'Busy one' });
  await expect(waiting.locator('.mp-chip')).toHaveText('Waiting on you');
  await expect(busy.locator('.mp-chip')).toHaveText('Busy');
  // The groups, in order, each with its count.
  await expect(frame.locator('.mp-fleet-group')).toHaveText(['Waiting on you 1', 'Busy 1']);

  // NOTHING SCROLLS SIDEWAYS at 360px, and the long name is cut inside its card.
  const doc = await frame.locator('html').evaluate((h) => ({ scroll: h.scrollWidth, client: h.clientWidth }));
  expect(doc.scroll, `the page scrolls sideways (${doc.scroll} > ${doc.client})`).toBeLessThanOrEqual(doc.client);
  const name = waiting.locator('.mp-card-name');
  const cut = await name.evaluate((e) => ({ scroll: e.scrollWidth, client: e.clientWidth, overflow: getComputedStyle(e).textOverflow }));
  expect(cut.scroll, 'the long name is longer than its line (the fixture is long enough)').toBeGreaterThan(cut.client);
  expect(cut.overflow).toBe('ellipsis');
  const cardBox = await waiting.boundingBox();
  expect(cardBox && cardBox.x + cardBox.width <= 360, `the card fits the phone (${JSON.stringify(cardBox)})`).toBe(true);

  // THE LATEST MESSAGE, then a tap opens the history.
  const history = waiting.locator('details.mp-session-history');
  const summary = history.locator('summary');
  await expect(history).toHaveJSProperty('open', false);
  await expect(summary.locator('.mp-session-latest .mp-msg-text')).toHaveText('Message 30');
  const list = history.locator('ol.mp-session-msgs');
  await expect(list).toBeHidden();
  await summary.tap();
  await expect(history).toHaveJSProperty('open', true);
  await expect(list).toBeVisible();
  // The summary now reads only "Close" (the latest message is hidden while the list shows).
  await expect(summary).toHaveText('Close', { useInnerText: true });

  // Every message, newest first.
  const items = list.locator('li.mp-msg');
  await expect(items).toHaveCount(30);
  await expect(items.first().locator('.mp-msg-text')).toHaveText('Message 30');
  await expect(items.nth(1).locator('.mp-msg-text')).toHaveText('Message 29');
  await expect(items.last().locator('.mp-msg-text')).toHaveText('Message 1');
  // A nudge is dimmed (and says so in words).
  const nudge = list.locator('li.mp-msg-nudge').first();
  await expect(nudge.locator('.mp-msg-tag')).toHaveText('Nudge');
  const opacity = Number(await nudge.evaluate((e) => getComputedStyle(e).opacity));
  expect(opacity, 'a nudge is dimmed').toBeLessThan(1);
  const plainOpacity = Number(await items.first().evaluate((e) => getComputedStyle(e).opacity));
  expect(plainOpacity, 'a message that is not a nudge is not').toBe(1);

  // It scrolls inside its own list, and the page still does not scroll sideways.
  const dims = await list.evaluate((e) => ({ scroll: e.scrollHeight, client: e.clientHeight }));
  expect(dims.scroll, 'the history is taller than its list (so it scrolls)').toBeGreaterThan(dims.client);
  await list.hover();
  await page.mouse.wheel(0, 4000);
  await expect.poll(() => list.evaluate((e) => e.scrollTop), { message: 'the history scrolled' }).toBeGreaterThan(0);
  await expect(items.last()).toBeInViewport();
  const after = await frame.locator('html').evaluate((h) => h.scrollWidth <= h.clientWidth);
  expect(after, 'the open history makes the page scroll sideways').toBe(true);

  // Close.
  await summary.tap();
  await expect(history).toHaveJSProperty('open', false);
  await expect(list).toBeHidden();
  await expect(summary.locator('.mp-session-latest .mp-msg-text')).toHaveText('Message 30');

  // "OPEN SESSION" opens each card's own session, in a new tab.
  for (const [card, id] of [[waiting, '101'], [busy, '202']] as const) {
    const link = card.locator('a.mp-card-open');
    await expect(link).toHaveAttribute('href', `/agents/${id}`);
    const opened = ctx.waitForEvent('page');
    await link.tap();
    const tab = await opened;
    await tab.waitForURL(`${origin}/agents/${id}`);
    expect(tab.url(), "the new tab is at the card's session").toBe(`${origin}/agents/${id}`);
    await tab.close();
  }

  // The officer over its budget: a full bar in words too.
  const officer = frame.locator('article.mp-officer');
  await expect(officer.locator('.mp-chip')).toHaveText(['Live', 'Running']);
  await expect(officer.locator('.mp-budget-text')).toHaveText('$7.50 of $5.00 today Over budget');
  const fill = await officer.locator('.mp-budget-fill').evaluate((e) => e.getBoundingClientRect().width / (e.parentElement as HTMLElement).getBoundingClientRect().width);
  expect(fill, 'an over-budget bar is full, never wider').toBeCloseTo(1, 2);
});
