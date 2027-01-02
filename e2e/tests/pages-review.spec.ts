import { execFileSync } from 'node:child_process';
import type { Browser, FrameLocator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, password, pagesReviewConnectPort, pagesReviewPort, repoRoot, versionA } from '../lib/env';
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
//     phone it is one folded row;
//   - RANKING (a second page, e2e/pagesfix rank: a review with rank of
//     "Module A" a-1 … a-4 and "Module B" b-1 … b-3): taps rank 1, 2, 3 in
//     tap order; un-tapping 2 moves 3 up to 2; a Drop of a ranked item does
//     the same; each group counts from 1 on its own; a reload keeps the
//     ranks; Save sends them on the ranked decisions only; Tab reaches a
//     badge, Space ranks and a second press at once is held; on a phone
//     the badge is a 44px tap target.
//
//   - AN ITEM THAT STARTS AN AGENT (a third page, e2e/pagesfix starts): what
//     would start is drawn as plain text; "Approve all remaining" leaves it
//     alone; the first press on it folded unfolds it; in the owner's view a
//     refusal for a stale sign-in opens "Confirm it's you" in muster's shell,
//     a cancel sends nothing more, and a confirm sends the same Save again;
//     an Approve is new in one Save only.
//
// ⚠ WHAT THIS CANNOT SHOW: a real phone's keyboard, or a screen reader; nor an
// agent starting (no machine is connected: internal/api page_start_pg_test.go).

const origin = `http://localhost:${pagesReviewPort}`;
const KEY = Buffer.alloc(32, 0x6e).toString('base64');
let server: Running | undefined;
let token = '';
let pageID = 0;
let rankToken = '';
let rankPageID = 0;

const fix = (cmd: 'review' | 'review-clear' | 'rank' | 'rank-clear' | 'starts' | 'starts-clear') =>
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
  const ranked = JSON.parse(fix('rank')) as { page: number; token: string };
  rankToken = ranked.token;
  rankPageID = ranked.page;
  expect(rankToken.length, 'the rank fixture made a live link').toBeGreaterThan(20);
});

test.afterAll(async () => {
  if (server) fix('review-clear');
  if (server) fix('rank-clear');
  if (server) fix('starts-clear');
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
async function ownerReads(browser: Browser, id: number, pid = pageID): Promise<Record<string, unknown>> {
  const ctx = await browser.newContext();
  try {
    const p = await ctx.newPage();
    await signIn(p, origin);
    const r = await p.request.get(`${origin}/pages/${pid}/responses/${id}/raw`);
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

// ---------------------------------------------------------------------------
// RANKING (rank: true)

const RANKED = ['a-1', 'a-2', 'a-3', 'a-4', 'b-1', 'b-2', 'b-3'];
const badge = (f: FrameLocator, id: string) => item(f, id).locator('[data-muster-rank]');
const rankCount = (f: FrameLocator, g: number) => f.locator(`[data-muster-rank-count="${g}"]`);

// openRank is the ranking page's link, once its review is drawn and its
// recall answered.
async function openRank(page: Page, decided = 0): Promise<FrameLocator> {
  await page.goto(`${origin}/s/${rankToken}`);
  const f = page.frameLocator('iframe#page');
  await expect(f.locator('li[data-muster-item]')).toHaveCount(7);
  await expect(f.locator('.mp-review-bar [data-muster-progress]')).toHaveText(`${decided} of 7 decided`);
  return f;
}

// ranks is every item's badge, by id: its number, "Rank" or "–".
async function ranks(f: FrameLocator): Promise<Record<string, string>> {
  return f.locator('li[data-muster-item]').evaluateAll((els) =>
    Object.fromEntries(els.map((e) => [e.getAttribute('data-muster-id') ?? '', e.querySelector('[data-muster-rank]')?.textContent ?? '?'])),
  );
}

// want is every item's badge: "Rank" for those named approved, the numbers
// given, "–" for the rest.
function want(approved: string[], ranked: Record<string, number>): Record<string, string> {
  return Object.fromEntries(RANKED.map((id) => [id, ranked[id] ? String(ranked[id]) : approved.includes(id) ? 'Rank' : '–']));
}

// approveAll approves every item of the ranking page (its two groups' Approve
// all remaining).
async function approveAll(f: FrameLocator) {
  await f.locator('[data-muster-approve-group="1"]').click();
  await f.locator('[data-muster-approve-group="2"]').click();
  await expect(f.locator('.mp-review-bar [data-muster-progress]')).toHaveText('7 of 7 decided');
}

test.describe('ranking', () => {
  test('an undecided item cannot be ranked; taps rank 1, 2, 3 in tap order', async ({ page }) => {
    const f = await openRank(page);
    expect(await ranks(f), 'nothing decided: every badge is –').toEqual(want([], {}));
    await expect(badge(f, 'a-1')).toBeDisabled();
    await expect(rankCount(f, 1)).toHaveText('None to rank yet');
    await approveAll(f);
    expect(await ranks(f)).toEqual(want(RANKED, {}));
    await expect(rankCount(f, 1)).toHaveText('0 of 4 ranked');
    await badge(f, 'a-3').click();
    await badge(f, 'a-1').click();
    await badge(f, 'a-4').click();
    expect(await ranks(f), 'the tap order').toEqual(want(RANKED, { 'a-3': 1, 'a-1': 2, 'a-4': 3 }));
    await expect(rankCount(f, 1)).toHaveText('3 of 4 ranked');
    await expect(badge(f, 'a-1')).toHaveAttribute('aria-pressed', 'true');
    await expect(badge(f, 'a-2')).toHaveAttribute('aria-pressed', 'false');
  });

  test('un-tapping 2 moves 3 up to 2', async ({ page }) => {
    const f = await openRank(page);
    await approveAll(f);
    for (const id of ['a-2', 'a-4', 'a-1']) await badge(f, id).click();
    expect(await ranks(f)).toEqual(want(RANKED, { 'a-2': 1, 'a-4': 2, 'a-1': 3 }));
    await badge(f, 'a-4').click();
    expect(await ranks(f), 'a-4 lost 2, and a-1 closed the gap').toEqual(want(RANKED, { 'a-2': 1, 'a-1': 2 }));
    await expect(rankCount(f, 1)).toHaveText('2 of 4 ranked');
    // A tap on it at once is held (the landing window: a double tap ranks
    // once); past the window a-4 is the group's next: 3.
    await badge(f, 'a-4').click();
    expect(await ranks(f), 'a second tap at once is held').toEqual(want(RANKED, { 'a-2': 1, 'a-1': 2 }));
    await page.waitForTimeout(700);
    await badge(f, 'a-4').click();
    expect(await ranks(f)).toEqual(want(RANKED, { 'a-2': 1, 'a-1': 2, 'a-4': 3 }));
  });

  test('a Drop of a ranked item takes its rank away and the rest close the gap', async ({ page }) => {
    const f = await openRank(page);
    await approveAll(f);
    for (const id of ['a-1', 'a-2', 'a-3']) await badge(f, id).click();
    await decide(f, 'a-1', 'drop').click();
    await expect(item(f, 'a-1')).toHaveAttribute('data-muster-decision', 'drop');
    const now = await ranks(f);
    expect(now, 'a-1 dropped: no rank, and a-2, a-3 are 1, 2').toEqual({ ...want(RANKED, { 'a-2': 1, 'a-3': 2 }), 'a-1': '–' });
    await expect(badge(f, 'a-1')).toBeDisabled();
    await expect(rankCount(f, 1)).toHaveText('2 of 3 ranked');
    // A Change keeps its rank (a Change is ranked too).
    await decide(f, 'a-3', 'change').click();
    await expect(badge(f, 'a-3')).toHaveText('2');
    // Clear ranking clears its group only.
    await badge(f, 'b-1').click();
    await f.locator('[data-muster-rank-clear="1"]').click();
    expect((await ranks(f))['a-2'], 'Module A cleared').toBe('Rank');
    expect((await ranks(f))['b-1'], 'Module B untouched').toBe('1');
  });

  test('each group ranks from 1 on its own', async ({ page }) => {
    const f = await openRank(page);
    await approveAll(f);
    await badge(f, 'a-2').click();
    await badge(f, 'b-3').click();
    await badge(f, 'a-1').click();
    await badge(f, 'b-1').click();
    expect(await ranks(f)).toEqual(want(RANKED, { 'a-2': 1, 'a-1': 2, 'b-3': 1, 'b-1': 2 }));
    await expect(rankCount(f, 1)).toHaveText('2 of 4 ranked');
    await expect(rankCount(f, 2)).toHaveText('2 of 3 ranked');
    // Un-tapping Module A's 1 renumbers Module A only.
    await badge(f, 'a-2').click();
    expect(await ranks(f)).toEqual(want(RANKED, { 'a-1': 1, 'b-3': 1, 'b-1': 2 }));
  });

  test('a reload keeps the ranks, and Save sends them on the ranked decisions', async ({ page, browser }) => {
    const submits: string[] = [];
    page.on('request', (r) => {
      if (r.method() === 'POST' && new URL(r.url()).pathname.endsWith('/submit')) submits.push(r.postData() ?? '');
    });
    let f = await openRank(page);
    await decide(f, 'a-1', 'approve').click();
    await decide(f, 'a-2', 'drop').click();
    // The Drop moved the keyboard to a-3's Approve, which holds a press for
    // the landing window.
    await page.waitForTimeout(700);
    await decide(f, 'a-3', 'approve').click();
    await decide(f, 'a-4', 'change').click();
    await item(f, 'a-4').locator('textarea[data-muster-note]').fill('A shorter hook');
    await decide(f, 'b-2', 'approve').click();
    await badge(f, 'a-4').click();
    await badge(f, 'a-1').click();
    await badge(f, 'b-2').click();
    const before = await ranks(f);
    expect(before).toEqual({ 'a-1': '2', 'a-2': '–', 'a-3': 'Rank', 'a-4': '1', 'b-1': '–', 'b-2': '1', 'b-3': '–' });

    await page.reload();
    f = page.frameLocator('iframe#page');
    await expect(f.locator('.mp-review-bar [data-muster-progress]')).toHaveText('5 of 7 decided');
    await expect.poll(() => ranks(f), 'the reload keeps the ranks').toEqual(before);
    await expect(rankCount(f, 1)).toHaveText('2 of 3 ranked');
    expect(submits, 'nothing was sent before Save').toHaveLength(0);

    const answered = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname.endsWith('/submit'));
    await f.locator('[data-muster-save]').click();
    const r = await answered;
    expect(r.status(), 'the Save was recorded').toBe(200);
    const { id } = (await r.json()) as { id: number };
    await expect(f.locator('.mp-review-bar [data-muster-status]')).toHaveText('Saved.');
    expect(submits, 'exactly one submit').toHaveLength(1);
    const stored = await ownerReads(browser, id, rankPageID);
    expect(stored.part).toBe('ranked');
    expect(stored.data).toEqual({
      decisions: [
        { id: 'a-1', decision: 'approve', rank: 2 },
        { id: 'a-2', decision: 'drop' },
        { id: 'a-3', decision: 'approve' },
        { id: 'a-4', decision: 'change', note: 'A shorter hook', rank: 1 },
        { id: 'b-2', decision: 'approve', rank: 1 },
      ],
    });
  });

  test('Tab reaches a badge, Space and Enter rank, a press at once is held, and Ctrl+Enter saves', async ({ page }) => {
    const f = await openRank(page);
    await approveAll(f);
    await item(f, 'a-1').locator('.mp-review-toggle').focus();
    await page.keyboard.press('Tab'); // a-1's Approve (a-1 is folded: its body is hidden)
    await page.keyboard.press('Tab'); // Change
    await page.keyboard.press('Tab'); // Drop
    await page.keyboard.press('Tab'); // a-2's badge
    await expect(badge(f, 'a-2'), 'Tab reaches the next item’s badge').toBeFocused();
    // Two presses at once: the first ranks a-2, the second is held.
    await page.keyboard.press('Space');
    await page.keyboard.press('Space');
    await expect(badge(f, 'a-2')).toHaveText('1');
    await page.waitForTimeout(700);
    // Past the window, a press takes the rank away; Enter gives it back.
    await page.keyboard.press('Space');
    await expect(badge(f, 'a-2'), 'a press past the window unranks').toHaveText('Rank');
    await page.waitForTimeout(700);
    await page.keyboard.press('Enter');
    await expect(badge(f, 'a-2'), 'Enter ranks').toHaveText('1');
    // Ctrl+Enter at once — inside the badge's hold — still saves: the hold
    // is the badge's own press, never the review's Save.
    const answered = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname.endsWith('/submit'), { timeout: 5_000 });
    await page.keyboard.press('Control+Enter');
    expect((await answered).status(), 'Ctrl+Enter right after a rank press saves').toBe(200);
    await expect(f.locator('.mp-review-bar [data-muster-status]')).toHaveText('Saved.');
  });

  test('a reload makes an inconsistent kept rank set 1 to k again, per group', async ({ page }) => {
    let f = await openRank(page);
    // Kept state no page of this version writes: Module A ranked 3 and 1 (a
    // gap), a rank on undecided b-1, and b-2's lone 5. The shell keeps a
    // review under "muster-picks:<path>|v<version>:<id>".
    await page.evaluate(() => {
      sessionStorage.setItem('muster-picks:' + location.pathname + '|v1:ranked', JSON.stringify({
        d: { 'a-1': 'approve', 'a-2': 'approve', 'a-3': 'change', 'b-2': 'approve' },
        n: { 'a-3': 'A shorter hook' },
        r: { 'a-1': 3, 'a-3': 1, 'b-1': 2, 'b-2': 5 },
        h: null,
      }));
    });
    await page.reload();
    f = page.frameLocator('iframe#page');
    await expect(f.locator('.mp-review-bar [data-muster-progress]')).toHaveText('4 of 7 decided');
    await expect
      .poll(() => ranks(f), 'each group is 1 to k again; the undecided item has none')
      .toEqual({ 'a-1': '2', 'a-2': 'Rank', 'a-3': '1', 'a-4': '–', 'b-1': '–', 'b-2': '1', 'b-3': '–' });
    await expect(rankCount(f, 1)).toHaveText('2 of 3 ranked');
    await expect(rankCount(f, 2)).toHaveText('1 of 1 ranked');
    // And the next tap in Module A is 3.
    await badge(f, 'a-2').click();
    await expect(badge(f, 'a-2')).toHaveText('3');
  });
});

test.describe('ranking on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  test('the badge is a 44px tap target that ranks in tap order, and its group says how many are ranked', async ({ page }) => {
    const f = await openRank(page);
    await f.locator('[data-muster-approve-group="1"]').tap();
    const box = await badge(f, 'a-3').boundingBox();
    expect(box, 'the badge is drawn').not.toBeNull();
    expect(box!.width, 'the badge is at least 44px wide').toBeGreaterThanOrEqual(44);
    expect(box!.height, 'and 44px tall').toBeGreaterThanOrEqual(44);
    await expect(badge(f, 'a-3')).toHaveText('Rank');
    await expect(badge(f, 'b-1')).toHaveText('–');
    await badge(f, 'a-3').tap();
    await badge(f, 'a-1').tap();
    await expect(badge(f, 'a-3')).toHaveText('1');
    await expect(badge(f, 'a-1')).toHaveText('2');
    await expect(rankCount(f, 1)).toHaveText('2 of 4 ranked');
    await expect(rankCount(f, 1)).toBeVisible();
    await expect(f.locator('[data-muster-rank-clear="1"]')).toBeEnabled();
  });
});

test('an item that starts an agent is read, then approved, then confirmed in place', async ({ browser }) => {
  const made = JSON.parse(fix('starts')) as { page: number; token: string };
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 } });
  try {
    const page = await ctx.newPage();
    await signIn(page, origin);
    // The server's answer to a stale sign-in, for the first two Saves; what
    // comes after them is its own.
    const sent: string[] = [];
    await page.route(`**/pages/${made.page}/versions/1/submit`, async (route) => {
      sent.push(route.request().postData() ?? '');
      if (sent.length > 2) return route.continue();
      await route.fulfill({ status: 403, headers: { 'X-Muster-Step-Up': 'required' }, json: { error: 'stale' } });
    });
    await page.goto(`${origin}/pages/${made.page}/view`);
    const f = page.frameLocator('iframe#page');
    const status = f.locator('.mp-review-bar [data-muster-status]');
    await expect(item(f, 'start').locator('[data-muster-starts]'), 'said while the item is folded').toHaveText(
      'Approve starts an agent on host-a, in example/widgets.',
    );
    await f.locator('[data-muster-approve-all]').click();
    await expect(f.locator('.mp-review-bar [data-muster-progress]'), 'approve-all leaves the starting item alone').toHaveText('1 of 2 decided');
    const brief = item(f, 'start').locator('[data-muster-brief]');
    await expect(brief).toBeHidden();
    await decide(f, 'start', 'approve').click();
    await expect(brief, 'the first press unfolds it').toBeVisible();
    await expect(brief).toHaveText('Fix the typo in the README.\n<b>Exactly</b> that.');
    await expect(item(f, 'start')).toHaveAttribute('data-muster-decision', '');
    await decide(f, 'start', 'approve').click();
    await expect(item(f, 'start')).toHaveAttribute('data-muster-decision', 'approve');

    const dialog = page.locator('#term-confirm');
    await expect(dialog).toBeHidden();
    await page.waitForTimeout(700); // the landing window on Save
    await f.locator('[data-muster-save]').click();
    await expect(dialog).toBeVisible();
    await expect(dialog).toContainText('Starting an agent needs a sign-in from the last');
    await page.locator('#term-confirm-cancel').click();
    await expect(dialog).toBeHidden();
    await expect(status).toHaveText('Not confirmed. Nothing was saved and nothing was started.');
    expect(sent.length, 'a cancel sends nothing more').toBe(1);

    await f.locator('[data-muster-save]').click();
    await expect(dialog).toBeVisible();
    await page.locator('#term-confirm-password').fill(password);
    await page.locator('#term-confirm-submit').click();
    await expect(dialog).toBeHidden();
    // No machine is connected here, so the real answer is that it did not start.
    await expect(status).toContainText('“Fix the typo” was not started:');
    await expect(status).toContainText('Nothing was saved.');
    expect(sent.length).toBe(3);
    expect(sent[2], 'the same Save again').toBe(sent[1]);

    // A Save that is taken: the Approve is new in it, and not in the next one,
    // in this load or after a reload, until it is pressed again.
    await page.unroute(`**/pages/${made.page}/versions/1/submit`);
    const fresh: boolean[] = [];
    let left: string[] = ['start'];
    await page.route(`**/pages/${made.page}/versions/1/submit`, async (route) => {
      const body = JSON.parse(route.request().postData() ?? '{}') as { data: { decisions: { id: string; new?: boolean; lands?: boolean }[] } };
      const start = body.data.decisions.find((d) => d.id === 'start');
      // No Lander here: the page says the merge is the owner's, and a new Approve says so back.
      expect(start?.lands, 'what the page said, with a new Approve only').toBe(start?.new ? false : undefined);
      fresh.push(start?.new === true);
      await route.fulfill({ status: 200, json: { id: 1, note: `answer ${fresh.length}`, left } });
    });
    const save = async (g: FrameLocator) => {
      const n = fresh.length + 1;
      await g.locator('[data-muster-save]').click();
      await expect(g.locator('.mp-review-bar [data-muster-status]')).toHaveText(`answer ${n}`);
      await page.waitForTimeout(700); // the landing window
    };
    await save(f); // not started, so not recorded: still new
    left = [];
    await save(f);
    await save(f);
    await page.reload();
    const again = page.frameLocator('iframe#page');
    await expect(item(again, 'start')).toHaveAttribute('data-muster-decision', 'approve');
    await save(again);
    expect(fresh).toEqual([true, true, false, false]);
  } finally {
    await ctx.close();
  }
});
