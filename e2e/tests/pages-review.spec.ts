import { execFileSync } from 'node:child_process';
import type { Browser, FrameLocator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, pagesReviewConnectPort, pagesReviewPort, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE REVIEW BLOCK AND THE JUMP LIST (internal/pages review.go, render.go's
// toc; docs/pages.md#review, "On this page"), in a real Chromium against a
// real muster-server, through a share link (a link's viewer: no confirm bar
// either way). The page (e2e/pagesfix review) is a markdown block with one
// "## Overview" and a review of three groups ("Module A" to "Module C") of
// four items (a-1 … c-4, "Tip A1" …), every body in ES and EN ("Cuerpo A1" /
// "Body A1").
//
//   - the variant switch flips EVERY body, and a reload keeps the choice;
//   - Tab reaches an item's decision buttons and Space decides; the keyboard
//     then lands on the next undecided item, unfolded — and a second press at
//     once is held (the landing window), so a double press decides one item;
//   - Change needs its note: Save refuses without one, and sends nothing;
//   - a group's "Approve all remaining" approves only that group's undecided
//     items (a decided one keeps its decision; other groups are untouched);
//   - a reload keeps the unsaved decisions and the note; a sessionStorage at
//     its quota loses only that (the review says so; Save still sends);
//   - Save (Ctrl+Enter) records exactly ONE response, holding exactly the
//     decided items, in the items' order;
//   - the jump list lists the four headings and scrolls to a group; on a
//     phone it is one folded row.
//
// ⚠ WHAT THIS CANNOT SHOW: a real phone's keyboard, or a screen reader.

const origin = `http://localhost:${pagesReviewPort}`;
const KEY = Buffer.alloc(32, 0x6e).toString('base64');
let server: Running | undefined;
let token = '';
let pageID = 0;

const fix = (cmd: 'review' | 'review-clear') =>
  execFileSync('go', ['run', './e2e/pagesfix', cmd, '1'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY },
  }).toString();

test.use({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 720 } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, pagesReviewPort, {
    MUSTER_PAGES: '1',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
    // A link key is the connector key, and that one needs its listener.
    MUSTER_CONNECT_PORT: String(pagesReviewConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${pagesReviewConnectPort}`,
  });
  const out = JSON.parse(fix('review')) as { page: number; token: string };
  token = out.token;
  pageID = out.page;
  expect(token.length, 'the fixture made a live link').toBeGreaterThan(20);
});

test.afterAll(async () => {
  if (server) fix('review-clear');
  await server?.stop();
});

const ALL = ['a-1', 'a-2', 'a-3', 'a-4', 'b-1', 'b-2', 'b-3', 'b-4', 'c-1', 'c-2', 'c-3', 'c-4'];
const item = (f: FrameLocator, id: string) => f.locator(`li[data-muster-id="${id}"]`);
const decide = (f: FrameLocator, id: string, d: string) => item(f, id).locator(`[data-muster-decide="${d}"]`);

// open is the link's page, once the review is drawn and its recall answered
// (the progress says how many are decided, want of them).
async function open(page: Page, decided = 0): Promise<FrameLocator> {
  await page.goto(`${origin}/s/${token}`);
  const f = page.frameLocator('iframe#page');
  await expect(f.locator('li[data-muster-item]')).toHaveCount(12);
  await expect(f.locator('.mp-review-bar [data-muster-progress]')).toHaveText(`${decided} of 12 decided`);
  return f;
}

// decisions is every item's decision, by id ("" for none).
async function decisions(f: FrameLocator): Promise<Record<string, string>> {
  return f.locator('li[data-muster-item]').evaluateAll((els) =>
    Object.fromEntries(els.map((e) => [e.getAttribute('data-muster-id') ?? '', e.getAttribute('data-muster-decision') ?? ''])),
  );
}

// shown is how many bodies of variant lang are shown (not hidden), folded
// rows included.
const shown = (f: FrameLocator, lang: string) =>
  f.locator(`[data-muster-variant-body="${lang}"]`).evaluateAll((els) => els.filter((e) => !(e as HTMLElement).hidden).length);

// ownerReads is a stored response, through the owner's own raw route.
async function ownerReads(browser: Browser, id: number): Promise<Record<string, unknown>> {
  const ctx = await browser.newContext();
  try {
    const p = await ctx.newPage();
    await signIn(p, origin);
    const r = await p.request.get(`${origin}/pages/${pageID}/responses/${id}/raw`);
    expect(r.status(), 'the owner reads the response').toBe(200);
    return (await r.json()) as Record<string, unknown>;
  } finally {
    await ctx.close();
  }
}

test('the variant switch flips every body, and a reload keeps it', async ({ page }) => {
  let f = await open(page);
  expect(await shown(f, 'ES'), 'every body starts in the first variant').toBe(12);
  expect(await shown(f, 'EN')).toBe(0);
  await expect(item(f, 'a-1').locator('[data-muster-variant-body="ES"]')).toBeVisible();
  await expect(item(f, 'a-1').locator('[data-muster-variant-body="ES"]')).toContainText('Cuerpo A1');
  await f.locator('[data-muster-variant="EN"]').click();
  await expect(f.locator('[data-muster-variant="EN"]')).toHaveAttribute('aria-pressed', 'true');
  await expect.poll(() => shown(f, 'EN'), 'every body flips to EN').toBe(12);
  expect(await shown(f, 'ES')).toBe(0);
  await expect(item(f, 'a-1').locator('[data-muster-variant-body="EN"]')).toBeVisible();
  await expect(item(f, 'a-1').locator('[data-muster-variant-body="EN"]')).toContainText('Body A1');
  await page.reload();
  f = page.frameLocator('iframe#page');
  await expect.poll(() => shown(f, 'EN'), 'the reload keeps EN').toBe(12);
  expect(await shown(f, 'ES')).toBe(0);
  await expect(f.locator('[data-muster-variant="EN"]')).toHaveAttribute('aria-pressed', 'true');
});

test('Tab and Space decide an item, the keyboard lands on the next undecided one, and a double press decides one', async ({ page }) => {
  const f = await open(page);
  await expect(item(f, 'a-1').locator('.mp-review-toggle'), 'the first undecided item starts unfolded').toHaveAttribute('aria-expanded', 'true');
  await item(f, 'a-1').locator('.mp-review-toggle').focus();
  await page.keyboard.press('Tab');
  await expect(decide(f, 'a-1', 'approve'), 'Tab reaches the item’s Approve').toBeFocused();
  // Two presses at once: the first decides a-1, the second lands in a-2's
  // landing window and is held.
  await page.keyboard.press('Space');
  await page.keyboard.press('Space');
  await expect(item(f, 'a-1')).toHaveAttribute('data-muster-decision', 'approve');
  await expect(item(f, 'a-2'), 'the second press decided nothing').toHaveAttribute('data-muster-decision', '');
  await expect(decide(f, 'a-2', 'approve'), 'the keyboard moved to the next undecided item').toBeFocused();
  await expect(item(f, 'a-2').locator('.mp-review-toggle'), 'and unfolded it').toHaveAttribute('aria-expanded', 'true');
  await expect(item(f, 'a-1').locator('.mp-review-toggle'), 'the decided one folded').toHaveAttribute('aria-expanded', 'false');
  await expect(f.locator('.mp-review-bar [data-muster-progress]')).toHaveText('1 of 12 decided');
  // Past the window, a press decides a-2 and moves on to a-3.
  await page.waitForTimeout(700);
  await page.keyboard.press('Space');
  await expect(item(f, 'a-2')).toHaveAttribute('data-muster-decision', 'approve');
  await expect(decide(f, 'a-3', 'approve')).toBeFocused();
  await expect(f.locator('.mp-review-bar [data-muster-progress]')).toHaveText('2 of 12 decided');
});

test('Change needs a note; a group’s Approve all touches only its undecided items; a reload keeps them; Save records one response', async ({ page, browser }) => {
  const submits: string[] = [];
  page.on('request', (r) => {
    if (r.method() === 'POST' && new URL(r.url()).pathname.endsWith('/submit')) submits.push(r.postData() ?? '');
  });
  let f = await open(page);
  const status = () => f.locator('.mp-review-bar [data-muster-status]');
  const note = () => item(f, 'b-1').locator('textarea[data-muster-note]');

  await decide(f, 'b-1', 'change').click();
  await expect(note(), 'Change opens its note').toBeVisible();
  await expect(note()).toBeFocused();
  await f.locator('[data-muster-save]').click();
  await expect(status(), 'Save refuses a Change without its note').toHaveText('Say what should change in “Tip B1” first.');
  expect(submits, 'nothing was sent').toHaveLength(0);
  await note().fill('A shorter hook');
  await decide(f, 'b-2', 'drop').click();

  // Module B is the second group: its Approve all leaves b-1 and b-2 as
  // decided, and Modules A and C undecided.
  await f.locator('[data-muster-approve-group="2"]').click();
  const want: Record<string, string> = Object.fromEntries(ALL.map((id) => [id, '']));
  Object.assign(want, { 'b-1': 'change', 'b-2': 'drop', 'b-3': 'approve', 'b-4': 'approve' });
  expect(await decisions(f)).toEqual(want);
  await expect(f.locator('.mp-review-bar [data-muster-progress]')).toHaveText('4 of 12 decided');

  // A reload keeps the decisions and the note.
  await page.reload();
  f = page.frameLocator('iframe#page');
  await expect(f.locator('.mp-review-bar [data-muster-progress]')).toHaveText('4 of 12 decided');
  expect(await decisions(f)).toEqual(want);
  await expect(note()).toHaveValue('A shorter hook');
  expect(submits, 'nothing was sent before Save').toHaveLength(0);

  // Ctrl+Enter inside the review is Save: ONE response, the decided items.
  const answered = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname.endsWith('/submit'));
  await note().focus();
  await page.keyboard.press('Control+Enter');
  const r = await answered;
  expect(r.status(), 'the Save was recorded').toBe(200);
  const { id } = (await r.json()) as { id: number };
  await expect(status()).toHaveText('Saved.');
  await page.waitForTimeout(500);
  expect(submits, 'exactly one submit').toHaveLength(1);
  const stored = await ownerReads(browser, id);
  expect(stored.part).toBe('posts');
  expect(stored.by_owner).toBe(false);
  expect(stored.data).toEqual({
    decisions: [
      { id: 'b-1', decision: 'change', note: 'A shorter hook' },
      { id: 'b-2', decision: 'drop' },
      { id: 'b-3', decision: 'approve' },
      { id: 'b-4', decision: 'approve' },
    ],
  });
});

test('a full sessionStorage loses only the reload: the review says so, and Save still sends', async ({ page }) => {
  const f = await open(page);
  // Fill the SHELL's sessionStorage (the top document, muster's origin) to
  // the browser's quota, so the next keep's write throws QuotaExceeded.
  // Halving chunks down to one character, so not even a short keep fits.
  const filled = await page.evaluate(() => {
    let n = 0;
    for (let size = 1 << 20; size >= 1; ) {
      try {
        sessionStorage.setItem('fill-' + n++, 'x'.repeat(size));
      } catch {
        size = Math.floor(size / 2);
      }
    }
    try {
      sessionStorage.setItem('probe', 'x');
      return false;
    } catch {
      return true;
    }
  });
  expect(filled, 'the quota was reached').toBe(true);
  const kept = f.locator('.mp-review-bar [data-muster-kept]');
  await expect(kept).toBeHidden();
  await decide(f, 'a-1', 'approve').click();
  await expect(item(f, 'a-1')).toHaveAttribute('data-muster-decision', 'approve');
  await expect(kept, 'the review says the decisions are not kept').toBeVisible();
  await expect(kept).toHaveText('Not kept for a reload in this tab: Save to keep these decisions.');
  const answered = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname.endsWith('/submit'));
  await f.locator('[data-muster-save]').click();
  expect((await answered).status(), 'Save still sends').toBe(200);
  await expect(f.locator('.mp-review-bar [data-muster-status]')).toHaveText('Saved.');
  await page.evaluate(() => sessionStorage.clear());
});

test('the jump list lists the headings and scrolls to a group', async ({ page }) => {
  const f = await open(page);
  const links = f.locator('nav[data-muster-toc] [data-muster-toc-link]');
  await expect(links).toHaveText(['Overview', 'Module A', 'Module B', 'Module C']);
  // Module B: with eight items under it, the page can scroll it to the top.
  const heading = f.locator('h3.mp-review-group', { hasText: 'Module B' });
  const top = () => heading.evaluate((e) => Math.round(e.getBoundingClientRect().top));
  const below = await heading.evaluate((e) => e.getBoundingClientRect().top > window.innerHeight);
  expect(below, 'Module B starts below the fold (the scroll is measurable)').toBe(true);
  await links.nth(2).click();
  await expect(heading, 'the heading takes the keyboard').toBeFocused();
  await expect.poll(top, 'Module B is scrolled to the top, below the shell header').toBeLessThan(160);
  expect(await top()).toBeGreaterThanOrEqual(0);
});

test.describe('phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  test('the jump list is one folded row on a phone', async ({ page }) => {
    const f = await open(page);
    const details = f.locator('nav[data-muster-toc] details');
    await expect(details).not.toHaveAttribute('open', '');
    await expect(f.locator('[data-muster-toc-link]').first()).toBeHidden();
    await f.locator('nav[data-muster-toc] summary').tap();
    await expect(f.locator('[data-muster-toc-link]').first()).toBeVisible();
    await f.locator('[data-muster-toc-link]', { hasText: 'Module B' }).tap();
    await expect(f.locator('h3.mp-review-group', { hasText: 'Module B' })).toBeFocused();
  });
});
