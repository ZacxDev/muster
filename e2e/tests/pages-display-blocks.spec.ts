import { execFileSync } from 'node:child_process';
import { test, expect } from '../lib/fixtures';
import { dsn, pagesDisplayConnectPort, pagesDisplayPort, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE DISPLAY BLOCKS (internal/pages display.go; docs/pages.md#showing-information)
// on a phone, through a share link, in a real Chromium against a real
// muster-server. The page (e2e/pagesfix display) is a warning callout, four
// stats tiles and two sections ("Open one" open, "Closed one" closed):
//
//   - the callout is a note whose tone is said in words ("Warning:"), the word
//     hidden from sight but in the accessible text, and an icon beside it;
//   - the stats tiles wrap to two per row at 390px wide, and nothing is wider
//     than the phone;
//   - a stat's change shows its tone by an arrow (up good, down bad, none
//     neutral), not by colour alone;
//   - a section opens and closes from the keyboard (Tab to its title, Enter,
//     then Space) and starts as the page said; its title keeps a visible focus
//     ring (an invariant check: the page's global ring already covers it).
//
// ⚠ WHAT THIS CANNOT SHOW: a real screen reader's speech.

const origin = `http://localhost:${pagesDisplayPort}`;
const KEY = Buffer.alloc(32, 0x6d).toString('base64');
let server: Running | undefined;
let token = '';

const fix = (cmd: 'display' | 'display-clear') =>
  execFileSync('go', ['run', './e2e/pagesfix', cmd, '1'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY },
  }).toString();

test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, pagesDisplayPort, {
    MUSTER_PAGES: '1',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
    MUSTER_CONNECT_PORT: String(pagesDisplayConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${pagesDisplayConnectPort}`,
  });
  token = (JSON.parse(fix('display')) as { token: string }).token;
  expect(token.length, 'the fixture made a live link').toBeGreaterThan(20);
});

test.afterAll(async () => {
  if (server) fix('display-clear');
  await server?.stop();
});

test('a callout says its tone in words, stats wrap on a phone, sections toggle from the keyboard', async ({ page }) => {
  await page.goto(`${origin}/s/${token}`);
  const frame = page.frameLocator('iframe#page');

  // THE CALLOUT: a note, its tone in words a screen reader reads first.
  const note = frame.getByRole('note');
  await expect(note).toHaveCount(1);
  await expect(note).toContainText('Warning: Deploy paused');
  await expect(note).toContainText('Nothing was lost.');
  const word = note.locator('.mp-sr');
  await expect(word).toHaveText('Warning:');
  const box = await word.boundingBox();
  expect(box && box.width <= 1 && box.height <= 1, 'the tone word is hidden from sight').toBe(true);
  await expect(note.locator('svg.mp-callout-icon[aria-hidden="true"]'), 'the tone has its icon').toHaveCount(1);

  // THE STATS: a description list, two tiles per row on a phone.
  const tiles = frame.locator('.mp-stats dl .mp-stat');
  await expect(tiles).toHaveCount(4);
  await expect(tiles.first().locator('dt')).toHaveText('Signups');
  await expect(tiles.first().locator('dd.mp-stat-value')).toHaveText('1,284');
  // A change's tone is not colour alone: an arrow, up for good, down for bad,
  // none for neutral (and the hidden word for a screen reader).
  const arrow = (i: number) => tiles.nth(i).locator('dd.mp-stat-change svg.mp-stat-arrow[aria-hidden="true"]');
  await expect(arrow(0), 'a good change has an arrow').toHaveCount(1);
  await expect(arrow(0).locator('path')).toHaveAttribute('d', 'M6 10V2M2.5 5.5 6 2l3.5 3.5');
  await expect(arrow(1), 'a bad change has an arrow').toHaveCount(1);
  await expect(arrow(1).locator('path')).toHaveAttribute('d', 'M6 2v8M2.5 6.5 6 10l3.5-3.5');
  await expect(arrow(3), 'a neutral change has none').toHaveCount(0);
  const arrowBox = await arrow(0).boundingBox();
  expect(arrowBox && arrowBox.width > 4, 'the arrow is drawn, not hidden').toBe(true);
  await expect(tiles.nth(0).locator('dd.mp-stat-change .mp-sr')).toHaveText('(good)');
  const tops = await tiles.evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().top)));
  const perRow = new Map<number, number>();
  for (const t of tops) perRow.set(t, (perRow.get(t) ?? 0) + 1);
  expect([...perRow.values()], `tiles per row at 390px (tops ${tops})`).toEqual([2, 2]);
  const doc = await frame.locator('html').evaluate((h) => ({ scroll: h.scrollWidth, client: h.clientWidth }));
  expect(doc.scroll, `the page scrolls sideways (${doc.scroll} > ${doc.client})`).toBeLessThanOrEqual(doc.client);

  // THE SECTIONS: native details, as the page said, toggled from the keyboard.
  const open = frame.locator('details.mp-section', { has: frame.locator('summary', { hasText: 'Open one' }) });
  const closed = frame.locator('details.mp-section', { has: frame.locator('summary', { hasText: 'Closed one' }) });
  await expect(open).toHaveJSProperty('open', true);
  await expect(closed).toHaveJSProperty('open', false);
  await expect(closed.getByText('Hidden until opened.')).toBeHidden();

  const summary = closed.locator('summary');
  // A tap on the last tile (not focusable) starts Tab's walk there.
  await tiles.last().click();
  let reached = false;
  for (let i = 0; i < 20 && !reached; i++) {
    await page.keyboard.press('Tab');
    reached = await summary.evaluate((s) => s.ownerDocument.activeElement === s);
  }
  expect(reached, "Tab reaches the closed section's title").toBe(true);
  // ⚠ INVARIANT CHECK, NOT COVERAGE of displayCSS's summary focus rule: the
  // content document's global :focus-visible rule (contentCSS) already draws
  // this ring, so this cannot fail if display.go's own rule is removed. It
  // pins that a section's title keeps a visible ring at all.
  const ring = await summary.evaluate((s) => {
    const cs = getComputedStyle(s);
    return { style: cs.outlineStyle, width: parseFloat(cs.outlineWidth) };
  });
  expect(ring.style, 'the focused title has a visible ring').toBe('solid');
  expect(ring.width).toBeGreaterThanOrEqual(2);

  await page.keyboard.press('Enter');
  await expect(closed).toHaveJSProperty('open', true);
  await expect(closed.getByText('Hidden until opened.')).toBeVisible();
  await page.keyboard.press('Space');
  await expect(closed).toHaveJSProperty('open', false);
  await expect(closed.getByText('Hidden until opened.')).toBeHidden();
});
