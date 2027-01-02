import { execFileSync } from 'node:child_process';
import type { Browser, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, pagesSwitcherPort, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE PAGE SWITCHER AND THE RELATIVE TIMES (internal/pages render.go's owner
// header, internal/api page_switcher.go, internal/ui page_switcher.go and
// relative_when.go; docs/pages.md "Switching pages" and "Relative times"), in
// a real browser against a real muster-server with pages on, over the five
// pages e2e/pagesfix search writes through the real store:
//
//   - "Pages ▾", one button from its first letter to its chevron, opens the
//     switcher: its cards are the whole Pages list in one answer, in the
//     list's order, the page it was opened from marked
//     current and its neighbours in view; "All pages" in it goes to the list,
//     by a click or by Tab and Enter, before the cards load and when they
//     fail to;
//   - typing searches with the list's own rule, and a card opens its page's
//     view in the same tab;
//   - Ctrl+K opens it with the cursor in its search box (from the shell, and
//     from inside the page's frame), ↑/↓ move the highlight, Enter opens the
//     highlighted page, Escape closes it and gives "Pages" the focus back;
//     Enter before the first answer is drawn opens nothing; a page whose own
//     script takes Ctrl+K keeps it;
//   - in the session panel's frame (?embed=1) a card opens a new tab;
//   - on a phone it is a bottom sheet the width of the screen;
//   - the Pages list's rows, and the cards, say how long ago ("Updated 3 min
//     ago"), the exact time in their tooltip.
//
// Every value below is an obvious fake.
//
// NEW FEATURE: at the base the view's header has no switcher and the rows say
// "today at 9:14", so every test here is red there.

const origin = `http://localhost:${pagesSwitcherPort}`;
let server: Running | undefined;
type Seeded = { venue: number; budget: number; notes: number; room: number; ledger: number; number: string };
let ids: Seeded;

const fix = (cmd: 'search' | 'search-clear') =>
  execFileSync('go', ['run', './e2e/pagesfix', cmd, '1'], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString();

const DESKTOP = { width: 1280, height: 800 };
const PHONE = { width: 390, height: 844 };
// AGO is RelativeWhen's words after "Updated " (a page of the fixture is at
// most minutes old).
const AGO = /^Updated (just now|\d+ min ago|\d+ h ago|1 day ago|\d+ days ago)$/;

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, pagesSwitcherPort, { MUSTER_PAGES: '1', MUSTER_PUBLIC_URL: origin });
  ids = JSON.parse(fix('search')) as Seeded;
  expect(ids.room, 'the fixture made its pages').toBeGreaterThan(ids.venue);
});

test.afterAll(async () => {
  try {
    if (server) fix('search-clear');
  } finally {
    await server?.stop();
  }
});

async function signedIn(browser: Browser, viewport: { width: number; height: number }): Promise<Page> {
  const ctx = await browser.newContext({ viewport, baseURL: origin, hasTouch: viewport === PHONE, isMobile: viewport === PHONE });
  const page = await ctx.newPage();
  await signIn(page, origin);
  return page;
}

// listOrder is the Pages screen's rows, in order.
async function listOrder(page: Page): Promise<number[]> {
  await page.goto('/pages');
  await expect(page.locator('li[data-page-id]').first()).toBeVisible();
  return page.locator('li[data-page-id]').evaluateAll((els) => els.map((e) => Number(e.getAttribute('data-page-id'))));
}

const sw = (page: Page) => page.locator('#page-switcher');
const swBtn = (page: Page) => page.locator('[data-page-switcher-open]');
const swAll = (page: Page) => page.locator('[data-page-switcher-all]');
const swBox = (page: Page) => page.locator('[data-page-switcher-search]');
const cards = (page: Page) =>
  sw(page).locator('[role="option"]').evaluateAll((els) => els.map((e) => Number(e.getAttribute('data-page-switcher-page'))));
const highlighted = (page: Page) => sw(page).locator('[role="option"][aria-selected="true"]').getAttribute('data-page-switcher-page');

// view opens page id's own view and waits for its frame.
async function view(page: Page, id: number, query = '') {
  await page.goto(`/pages/${id}/view${query}`);
  await expect(page.frameLocator('iframe#page').locator('main')).toBeVisible();
}

test('Pages opens the Pages list as cards, in its order, at the current page', async ({ browser }) => {
  const page = await signedIn(browser, DESKTOP);
  const order = await listOrder(page);
  expect(order.length, 'CONTROL: the list has the fixture\'s five pages').toBe(5);
  const mid = order[2];
  await view(page, mid);
  // "Pages" is the switcher's button, and no link is drawn beside it.
  await expect(swBtn(page)).toHaveText('Pages');
  await expect(page.locator('header a[data-page-crumb]')).toHaveCount(0);
  await expect(sw(page)).toBeHidden();
  await swBtn(page).click();
  await expect(sw(page)).toBeVisible();
  await expect(swBtn(page)).toHaveAttribute('aria-expanded', 'true');
  await expect(swBox(page)).toBeFocused();
  await expect.poll(() => cards(page), { message: 'the cards are the list, in its order' }).toEqual(order);
  const current = sw(page).locator('[role="option"][aria-current="page"]');
  await expect(current).toHaveCount(1);
  await expect(current).toHaveAttribute('data-page-switcher-page', String(mid));
  // Its neighbours sit right above and below it, in view.
  for (const id of [order[1], mid, order[3]]) {
    await expect(sw(page).locator(`[data-page-switcher-page="${id}"]`), `page ${id} in view`).toBeInViewport();
  }
  // The whole crumb opens it: the word's first letter, the seam before the
  // chevron, the chevron. (Open, its scrim covers the header, as the other
  // popovers' do: Escape closes it.)
  await page.keyboard.press('Escape');
  await expect(sw(page)).toBeHidden();
  const cb = (await swBtn(page).boundingBox())!;
  const cv = (await swBtn(page).locator('svg').boundingBox())!;
  for (const [what, x] of [['the word', cb.x + 8], ['the seam', cv.x - 2], ['the chevron', cv.x + cv.width / 2]] as const) {
    await page.mouse.click(x, cb.y + cb.height / 2);
    await expect(sw(page), `a click on ${what} opens it`).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(sw(page)).toBeHidden();
  }
  // "All pages" goes to the list.
  await swBtn(page).click();
  await Promise.all([page.waitForURL(`${origin}/pages`), swAll(page).click()]);
  await view(page, mid);
  await swBtn(page).click();
  await expect.poll(() => cards(page)).toEqual(order);
  // Each card: title, number, maker, how long ago.
  const card = sw(page).locator(`[data-page-switcher-page="${ids.budget}"]`);
  await expect(card.locator('[data-page-switcher-title]')).toHaveText('Budget review');
  await expect(card.locator('[data-page-switcher-meta]')).toContainText(`#${ids.budget} · by Design helper · Updated`);
});

test('a search narrows the cards with the list\'s rule, and a card opens its page', async ({ browser }) => {
  const page = await signedIn(browser, DESKTOP);
  await view(page, ids.venue);
  await swBtn(page).click();
  await expect.poll(() => cards(page)).toHaveLength(5);
  await swBox(page).pressSequentially('budg', { delay: 30 });
  await expect.poll(() => cards(page), { message: 'typing "budg"' }).toEqual([ids.budget]);
  // A number: its page first, then the title that holds it (the list's rule).
  await swBox(page).fill(`#${ids.venue}`);
  await expect.poll(() => cards(page), { message: `#${ids.venue}` }).toEqual([ids.venue, ids.room]);
  await swBox(page).fill('budg');
  await expect.poll(() => cards(page)).toEqual([ids.budget]);
  await Promise.all([page.waitForURL(`${origin}/pages/${ids.budget}/view`), sw(page).locator(`[data-page-switcher-page="${ids.budget}"]`).click()]);
  expect(page.context().pages().length, 'it opened in the same tab').toBe(1);
});

test('the keyboard: Ctrl+K, ↑/↓, Enter, and Escape back to Pages', async ({ browser }) => {
  const page = await signedIn(browser, DESKTOP);
  const order = await listOrder(page);
  const mid = order[2];
  await view(page, mid);
  await page.keyboard.press('Control+K');
  await expect(sw(page)).toBeVisible();
  await expect(swBox(page)).toBeFocused();
  await expect.poll(() => highlighted(page), { message: 'the current page is highlighted on open' }).toBe(String(mid));
  await page.keyboard.press('ArrowDown');
  await expect.poll(() => highlighted(page)).toBe(String(order[3]));
  await expect(swBox(page)).toHaveAttribute('aria-activedescendant', `page-switcher-opt-${order[3]}`);
  await page.keyboard.press('ArrowUp');
  await page.keyboard.press('ArrowUp');
  await expect.poll(() => highlighted(page)).toBe(String(order[1]));
  await Promise.all([page.waitForURL(`${origin}/pages/${order[1]}/view`), page.keyboard.press('Enter')]);
  await expect(page.frameLocator('iframe#page').locator('main')).toBeVisible();
  // Escape closes it and puts the focus back on Pages.
  await page.keyboard.press('Control+K');
  await expect(sw(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(sw(page)).toBeHidden();
  await expect(swBtn(page)).toBeFocused();
  // From inside the page's frame: the SDK hands Ctrl+K to the shell.
  await page.frameLocator('iframe#page').locator('main h1').first().click();
  await page.keyboard.press('Control+K');
  await expect(sw(page)).toBeVisible();
  await expect(swBox(page)).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(sw(page)).toBeHidden();
  // A page whose own script takes Ctrl+K keeps it: the switcher stays shut.
  await page.frameLocator('iframe#page').locator('body').evaluate((body) =>
    body.ownerDocument.addEventListener('keydown', (e) => {
      if ((e.key === 'k' || e.key === 'K') && e.ctrlKey) {
        e.preventDefault();
        body.setAttribute('data-own-ctrl-k', '1');
      }
    }),
  );
  await page.frameLocator('iframe#page').locator('main h1').first().click();
  await page.keyboard.press('Control+K');
  await expect(page.frameLocator('iframe#page').locator('body')).toHaveAttribute('data-own-ctrl-k', '1');
  await expect(sw(page)).toBeHidden();
});

test('Enter before the first answer is drawn opens nothing', async ({ browser }) => {
  const page = await signedIn(browser, DESKTOP);
  await view(page, ids.venue);
  // Hold the switcher's answer until Enter has been pressed.
  let release!: () => void;
  const held = new Promise<void>((r) => (release = r));
  await page.route('**/switcher*', async (route) => {
    await held;
    await route.continue();
  });
  await page.keyboard.press('Control+K');
  await expect(swBox(page)).toBeFocused();
  await page.keyboard.press('Enter');
  release();
  await expect.poll(() => cards(page)).toHaveLength(5);
  await page.waitForTimeout(500);
  expect(page.url(), 'Enter before the answer opened a page').toBe(`${origin}/pages/${ids.venue}/view`);
  await expect(sw(page)).toBeVisible();
});

test('in the session panel\'s frame (?embed=1) a card opens a new tab', async ({ browser }) => {
  const page = await signedIn(browser, DESKTOP);
  await view(page, ids.venue, '?embed=1');
  await swBtn(page).click();
  await expect.poll(() => cards(page)).toHaveLength(5);
  const card = sw(page).locator(`[data-page-switcher-page="${ids.budget}"]`);
  await expect(card).toHaveAttribute('target', '_blank');
  await expect(card).toHaveAttribute('href', `/pages/${ids.budget}/view`);
  // All pages too, and it leaves the switcher shut.
  const [list] = await Promise.all([page.context().waitForEvent('page'), swAll(page).click()]);
  await expect(list).toHaveURL(`${origin}/pages`);
  await expect(sw(page)).toBeHidden();
});

test('All pages is there before the cards load and when they fail, one Tab from the search', async ({ browser }) => {
  const page = await signedIn(browser, DESKTOP);
  await view(page, ids.venue);
  // The answer is held, then fails.
  let release!: () => void;
  const held = new Promise<void>((r) => (release = r));
  await page.route('**/switcher*', async (route) => {
    await held;
    await route.fulfill({ status: 500, body: '' });
  });
  await swBtn(page).click();
  await expect(swBox(page)).toBeFocused();
  await expect(swAll(page), 'before the cards').toBeVisible();
  release();
  await expect(sw(page).locator('[data-page-switcher-error]')).toBeVisible();
  await expect(swAll(page), 'after they failed').toBeVisible();
  await page.keyboard.press('Tab');
  await expect(swAll(page)).toBeFocused();
  await Promise.all([page.waitForURL(`${origin}/pages`), page.keyboard.press('Enter')]);
});

test('on a phone the switcher is a bottom sheet the width of the screen', async ({ browser }) => {
  const page = await signedIn(browser, PHONE);
  await view(page, ids.venue);
  await swBtn(page).tap();
  await expect(sw(page)).toBeVisible();
  await expect.poll(() => cards(page)).toHaveLength(5);
  const box = (await sw(page).boundingBox())!;
  expect(box.x, 'the sheet starts at the left edge').toBe(0);
  expect(Math.round(box.width), 'the sheet is the screen\'s width').toBe(PHONE.width);
  expect(Math.round(box.y + box.height), 'the sheet sits on the bottom edge').toBe(PHONE.height);
});

test('the Pages list and the cards say how long ago, the exact time in the tooltip', async ({ browser }) => {
  const page = await signedIn(browser, DESKTOP);
  await page.goto('/pages');
  const when = page.locator(`li[data-page-id="${ids.budget}"] [data-page-meta] time[data-rel-when]`);
  await expect(when).toHaveText(AGO);
  await expect(page.locator(`li[data-page-id="${ids.budget}"] [data-page-meta]`)).toHaveText(new RegExp(`^#${ids.budget} · by Design helper · Updated `));
  // The tooltip is the exact date and time (the script's, in this browser's
  // zone): never the relative words.
  await expect.poll(() => when.getAttribute('title')).toMatch(/\d{1,2}:\d{2}/);
  // The script redraws against the reader's clock: an instant ten minutes
  // back reads "10 min ago" once redrawn.
  await when.evaluate((el) => el.setAttribute('data-rel-when', String(Date.now() - 10 * 60_000)));
  await page.evaluate(() => (window as unknown as { __musterRelWhen: () => void }).__musterRelWhen());
  await expect(when).toHaveText('Updated 10 min ago');
  // The cards in the view's switcher too.
  await view(page, ids.venue);
  await swBtn(page).click();
  const cardWhen = sw(page).locator(`[data-page-switcher-page="${ids.budget}"] time[data-rel-when]`);
  await expect(cardWhen).toHaveText(AGO);
  await expect.poll(() => cardWhen.getAttribute('title')).toMatch(/\d{1,2}:\d{2}/);
});
