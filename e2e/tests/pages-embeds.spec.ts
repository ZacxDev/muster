import { execFileSync } from 'node:child_process';
import type { FrameLocator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { dsn, pagesEmbedsConnectPort, pagesEmbedsPort, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { signIn } from '../lib/signin';

// A PAGE THAT LINKS OTHER PAGES (internal/pages embed.go; docs/pages.md
// "Linking another page") in a real Chromium against a real muster-server.
// The page (e2e/pagesfix embeds) links a shared page, with a title longer than
// a phone's line, a right-to-left summary and a picture, and a private one:
//
//   - through the share link, the shared page is a chip in its sentence and a
//     card on its own line, each opening that page's OWN share link; the
//     private one is a box with none of its words;
//   - in the owner's view both are drawn, the private one saying that people
//     with the link cannot see it;
//   - each embed is one link named by its title, reached by Tab with a visible
//     ring, big enough for a finger; nothing is wider than the screen, and
//     nothing moves once it is drawn.
//
// And a page that shows others LARGE (docs/pages.md "A large one"): a long one,
// cut with a button that shows the rest and keeps the keyboard, a short one
// with none, and a private one, to a stranger the one box. Nothing in them
// runs or can be answered.
//
// ⚠ WHAT THIS CANNOT SHOW: a real screen reader's speech.

const origin = `http://localhost:${pagesEmbedsPort}`;
const KEY = Buffer.alloc(32, 0x6d).toString('base64');
const TITLE = 'Launch week: every announcement, every channel and who has said yes to what so far';
const SECRET = 'Zanzibar budget';
const NOTE = 'People with the link can’t see this';
let server: Running | undefined;
let made: { page: number; token: string; shared: number; sharedToken: string; private: number; large: number; largeToken: string; guideToken: string; turn: number };

const fix = (cmd: 'embeds' | 'embeds-clear') =>
  execFileSync('go', ['run', './e2e/pagesfix', cmd, '1'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY },
  }).toString();

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, pagesEmbedsPort, {
    MUSTER_PAGES: '1',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
    MUSTER_CONNECT_PORT: String(pagesEmbedsConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${pagesEmbedsConnectPort}`,
  });
  made = JSON.parse(fix('embeds'));
  expect(made.token.length, 'the fixture made a live link').toBeGreaterThan(20);
});

test.afterAll(async () => {
  if (server) fix('embeds-clear');
  await server?.stop();
});

async function fits(frame: FrameLocator) {
  const doc = await frame.locator('html').evaluate((h) => ({ scroll: h.scrollWidth, client: h.clientWidth }));
  expect(doc.scroll, `the page scrolls sideways (${doc.scroll} > ${doc.client})`).toBeLessThanOrEqual(doc.client);
}

// focused walks Tab to link and returns the outline of what draws its ring.
async function focused(page: Page, frame: FrameLocator, selector: string, pseudo?: string) {
  const link = frame.locator(selector).first();
  let reached = false;
  for (let i = 0; i < 20 && !reached; i++) {
    await page.keyboard.press('Tab');
    reached = await link.evaluate((a) => a.ownerDocument.activeElement === a);
  }
  expect(reached, `Tab reaches ${selector}`).toBe(true);
  return link.evaluate((a, p) => {
    const cs = getComputedStyle(a, p);
    return { style: cs.outlineStyle, width: parseFloat(cs.outlineWidth) };
  }, pseudo);
}

test.describe('through the share link, on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('a shared page is drawn and opens its own link; a private one says nothing', async ({ page, context }) => {
    await page.goto(`${origin}/s/${made.token}`);
    const frame = page.frameLocator('iframe#page');
    const chip = frame.locator('a.mp-embed-chip');
    const card = frame.locator('.mp-embed-medium:not(.mp-embed-off)');
    await expect(chip).toHaveCount(1);
    await expect(card).toHaveCount(1);
    // One link each, named by the title alone.
    await expect(frame.getByRole('link', { name: TITLE, exact: true })).toHaveCount(2);
    await expect(frame.getByRole('link')).toHaveCount(2);

    // The private page: three boxes, and none of it in the document.
    await expect(frame.getByText('Private page', { exact: true })).toHaveCount(3);
    const html = await frame.locator('html').innerHTML();
    for (const s of [SECRET, 'Quokka', 'the budget', '/pages/']) expect(html, `the document holds ${s}`).not.toContain(s);

    // Drawn, with its picture, within the screen, big enough for a finger.
    const img = card.locator('img');
    expect(await img.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth > 0), 'the picture is drawn').toBe(true);
    await expect(img).toHaveAttribute('alt', '');
    await fits(frame);
    expect((await chip.boundingBox())!.height).toBeGreaterThanOrEqual(32);
    expect((await card.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    // The Hebrew summary reads from the right.
    expect(await card.locator('.mp-embed-sum').evaluate((p) => getComputedStyle(p).direction)).toBe('rtl');

    // A tap anywhere on the card, its picture included, opens the page through
    // its own share link: a real tap at that point of the screen, which lands
    // on the card's one link (stretched over the card), not on the picture.
    await img.scrollIntoViewIfNeeded();
    const at = (await img.boundingBox())!;
    const [opened] = await Promise.all([context.waitForEvent('page'), page.touchscreen.tap(at.x + at.width / 2, at.y + at.height / 2)]);
    await expect(opened).toHaveURL(`${origin}/s/${made.sharedToken}`);
  });

  test('nothing moves once the page is drawn', async ({ page }) => {
    await page.goto(`${origin}/s/${made.token}`);
    const frame = page.frameLocator('iframe#page');
    const after = frame.locator('section.mp-embed-small');
    await expect(after).toBeVisible();
    const top = (await after.boundingBox())!.y;
    await frame.locator('.mp-embed-img').first().evaluate((i: HTMLImageElement) => i.decode());
    expect((await after.boundingBox())!.y, 'an image moved what is below it').toBe(top);
  });
});

test('the owner sees both, and which one the link hides; each takes the keyboard', async ({ page }) => {
  await signIn(page, origin);
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto(`${origin}/pages/${made.page}/view`);
  const frame = page.frameLocator('iframe#page');
  await expect(frame.getByRole('link', { name: SECRET, exact: true })).toHaveCount(3);
  await expect(frame.getByText('Private page')).toHaveCount(0);
  await expect(frame.getByText(NOTE)).toHaveCount(3);
  await expect(frame.locator('.mp-embed-medium', { hasText: SECRET })).toContainText(NOTE);
  await expect(frame.locator('.mp-embed-medium', { hasText: 'Launch week' })).not.toContainText(NOTE);
  await fits(frame);

  // A click on the sentence's first word starts Tab's walk there.
  await frame.locator('.mp-markdown p').first().click({ position: { x: 3, y: 10 } });
  const chip = await focused(page, frame, 'a.mp-embed-chip');
  expect(chip.style, 'a chip has a visible ring').toBe('solid');
  expect(chip.width).toBeGreaterThanOrEqual(2);
  const card = await focused(page, frame, 'a.mp-embed-link', '::after');
  expect(card.style, 'a card has a visible ring, around the whole of it').toBe('solid');
  expect(card.width).toBeGreaterThanOrEqual(2);
});

test.describe('a page to read in place', () => {
  const GUIDE = 'Field guide';
  const more = (frame: FrameLocator) => frame.getByRole('button', { name: `Show more ${GUIDE}` });
  const less = (frame: FrameLocator) => frame.getByRole('button', { name: `Show less ${GUIDE}` });
  const cut = (frame: FrameLocator) =>
    frame.locator('.mp-read-body').first().evaluate((b) => ({ hidden: b.scrollHeight - b.clientHeight, top: b.scrollTop }));

  test.describe('through the share link, on a phone', () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

    test('is cut, opened and folded by its button; nothing in it runs or answers', async ({ page, context }) => {
      await page.goto(`${origin}/s/${made.largeToken}`);
      const frame = page.frameLocator('iframe#page');
      const guide = frame.getByRole('region', { name: GUIDE, exact: true });
      await expect(guide).toBeVisible();
      await expect(more(frame)).toHaveAttribute('aria-expanded', 'false');
      expect((await cut(frame)).hidden, 'the long page is not cut').toBeGreaterThan(200);
      await fits(frame);

      // Its headings stand under "This week"; its picture is drawn.
      await expect(guide.getByRole('heading', { name: GUIDE, level: 3 })).toBeVisible();
      await expect(guide.getByRole('heading', { name: 'Before you go', level: 4 })).toBeVisible();
      const img = guide.getByRole('img', { name: 'The ridge at noon' });
      expect(await img.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth), 'the picture is drawn').toBe(960);

      // To read, not to use.
      for (const words of ['Which day suits you?', 'Coast', 'High water at six.']) await expect(guide).toContainText(words);
      await expect(guide.locator('form, input, textarea, select, script')).toHaveCount(0);
      await expect(guide.getByRole('button')).toHaveCount(1);
      expect(await frame.locator('html').evaluate(() => (window as unknown as { INNER_RAN?: number }).INNER_RAN), "the other page's script ran").toBeUndefined();

      // The private page: named in it twice and shown large once.
      await expect(frame.getByText('Private page', { exact: true })).toHaveCount(3);
      const html = await frame.locator('html').innerHTML();
      for (const s of [SECRET, 'Quokka', 'the budget', '/pages/']) expect(html, `the document holds ${s}`).not.toContain(s);

      // The short one has no button.
      const short = frame.getByRole('region', { name: 'Short note', exact: true });
      await expect(short).toContainText('One line is all there is.');
      await expect(short.getByRole('button')).toHaveCount(0);

      await more(frame).tap();
      await expect(less(frame)).toHaveAttribute('aria-expanded', 'true');
      expect((await cut(frame)).hidden).toBeLessThanOrEqual(0);
      await fits(frame);
      await less(frame).tap();
      await expect(more(frame)).toBeInViewport();
      expect((await cut(frame)).hidden).toBeGreaterThan(200);

      const [opened] = await Promise.all([context.waitForEvent('page'), guide.getByRole('link', { name: `Open page ${GUIDE}` }).tap()]);
      await expect(opened).toHaveURL(`${origin}/s/${made.guideToken}`);
    });
  });

  test('takes the keyboard: the button keeps it, and what is out of sight opens when it is reached', async ({ page }) => {
    await signIn(page, origin);
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`${origin}/pages/${made.large}/view`);
    const frame = page.frameLocator('iframe#page');
    await expect(more(frame)).toBeVisible();
    await expect(frame.getByRole('region', { name: SECRET, exact: true })).toContainText('Quokka.');
    await fits(frame);

    await more(frame).focus();
    await page.keyboard.press('Enter');
    await expect(less(frame)).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(more(frame)).toBeFocused();
    await expect(more(frame)).toBeInViewport();

    await page.reload();
    await expect(more(frame)).toBeVisible();
    // Back from the button: the last link of the page, far below the cut.
    await more(frame).focus();
    await page.keyboard.press('Shift+Tab');
    const last = frame.getByRole('link', { name: 'more on tides' });
    await expect(last).toBeFocused();
    await expect(less(frame)).toHaveAttribute('aria-expanded', 'true');
    await expect(last).toBeInViewport();
    expect(await cut(frame)).toEqual({ hidden: 0, top: 0 });
  });

  test('what a search reaches stays where it was when the rest is shown', async ({ page }) => {
    await signIn(page, origin);
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`${origin}/pages/${made.large}/view`);
    const frame = page.frameLocator('iframe#page');
    await expect(more(frame)).toBeVisible();
    // As a browser's search does: the words are brought to the middle of the
    // screen, through the box they are cut off in.
    const last = frame.getByRole('link', { name: 'more on tides' });
    const at = () => last.evaluate((a) => Math.round(a.getBoundingClientRect().top));
    const before = await last.evaluate((a) => {
      a.scrollIntoView({ block: 'center' });
      return Math.round(a.getBoundingClientRect().top);
    });
    await expect(less(frame)).toHaveAttribute('aria-expanded', 'true');
    expect(Math.abs((await at()) - before), 'the words moved').toBeLessThanOrEqual(2);
    await expect(last).toBeInViewport();
  });

  test('a section the reader opened stays open to them when the window changes', async ({ page }) => {
    await signIn(page, origin);
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`${origin}/pages/${made.turn}/view`);
    const frame = page.frameLocator('iframe#page');
    const tides = frame.getByRole('region', { name: 'Tide notes', exact: true });
    const body = tides.locator('.mp-read-body');
    const isCut = () => body.evaluate((b) => b.scrollHeight > b.clientHeight);
    const top = () => frame.locator('html').evaluate((h) => Math.round(h.scrollTop));
    await expect(tides).toBeVisible();
    await expect(tides.getByRole('button')).toHaveCount(0);

    // Nothing touched yet, its first section open by itself: a narrow window
    // cuts it, and a wide one does not.
    await page.setViewportSize({ width: 390, height: 800 });
    await expect(tides.getByRole('button', { name: 'Show more Tide notes' })).toBeVisible();
    expect(await isCut()).toBe(true);
    await page.setViewportSize({ width: 1280, height: 800 });
    await expect(tides.getByRole('button')).toHaveCount(0);

    await tides.getByText('Every hour').click();
    await frame.getByText('That is the list.').scrollIntoViewIfNeeded();
    const y = await top();
    expect(y, 'the opened section makes the page scroll').toBeGreaterThan(400);
    for (const size of [{ width: 1280, height: 740 }, { width: 1180, height: 740 }]) {
      await page.setViewportSize(size);
      await page.waitForTimeout(300);
      expect(await isCut(), `folded at ${size.width} by ${size.height}`).toBe(false);
      expect(Math.abs((await top()) - y), `the place was lost at ${size.width} by ${size.height}`).toBeLessThanOrEqual(60);
    }
  });
});
