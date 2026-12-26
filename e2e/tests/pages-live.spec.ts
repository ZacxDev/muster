import { execFileSync } from 'node:child_process';
import type { FrameLocator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { startServer, Running } from '../lib/server';
import { dsn, pagesLiveConnectPort, pagesLivePort, repoRoot, versionA } from '../lib/env';

// LIVE UPDATES (internal/api page_live.go, internal/pages render.go liveJS
// and the SDK's muster.data; docs/pages.md "Live updates"), in a real browser
// against a real muster-server.
//
// A page whose html block shows its version ("v1") and the "count" key of
// its live data (e2e/pagesfix live) is opened through its share link by an
// ANONYMOUS browser. Then, written straight to the database (pagesfix
// live-data, live-publish — no wake reaches the server, so the shell's
// stream learns of each by its poll, the replica-proof path):
//
//   - the count reaches the open page's script without a reload ("7");
//   - a new version swaps the open page to it ("v2"), keeping the scroll
//     where the reader left it, with the shell's "Updated" notice;
//   - a reader who has typed into the page is NOT reloaded: the notice says
//     "This page was updated." with Reload, and only Reload moves them;
//   - the owner's own view pinned to version 1 (?v=1) is not moved.
//
// 🔴 REGRESSION TEST: on origin/main the shell has no stream and the SDK no
// muster.data, so the page keeps "v1" and "waiting" until reloaded by hand.
//
// Every value below is an obvious fake.

const origin = `http://localhost:${pagesLivePort}`;
const KEY = Buffer.alloc(32, 0x6d).toString('base64');
let server: Running | undefined;
let token = '';
let pageID = 0;

const fix = (cmd: 'live' | 'live-clear' | 'live-publish' | 'live-data') =>
  execFileSync('go', ['run', './e2e/pagesfix', cmd, '1'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY },
  }).toString();

// An open page is re-read every 30 s; a change written behind the server's
// back arrives within one re-read.
const ARRIVES = 45_000;

const scrollOf = (frame: FrameLocator) => frame.locator('html').evaluate(() => document.scrollingElement!.scrollTop);

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, pagesLivePort, {
    MUSTER_PAGES: '1',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
    // A link key is the connector key, and that one needs its listener.
    MUSTER_CONNECT_PORT: String(pagesLiveConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${pagesLiveConnectPort}`,
  });
});

test.beforeEach(() => {
  const out = JSON.parse(fix('live')) as { page: number; token: string };
  token = out.token;
  pageID = out.page;
  expect(token.length, 'the fixture made a live link').toBeGreaterThan(20);
});

test.afterAll(async () => {
  if (server) fix('live-clear');
  await server?.stop();
});

async function openLink(page: Page): Promise<FrameLocator> {
  await page.goto(`${origin}/s/${token}`);
  const frame = page.frameLocator('iframe#page');
  await expect(frame.getByTestId('ver')).toHaveText('v1');
  await expect(frame.getByTestId('count')).toHaveText('waiting');
  return frame;
}

test('an open link follows its live data and a new version, keeping the scroll', async ({ page }) => {
  test.setTimeout(180_000);
  await page.setViewportSize({ width: 1280, height: 800 });
  let frame = await openLink(page);

  fix('live-data');
  await expect(frame.getByTestId('count'), 'the data reached the page without a reload').toHaveText('7', { timeout: ARRIVES });
  await expect(frame.getByTestId('ver')).toHaveText('v1');

  await frame.locator('html').evaluate(() => window.scrollTo(0, 900));
  await expect.poll(() => scrollOf(frame)).toBeGreaterThan(850);
  fix('live-publish');
  frame = page.frameLocator('iframe#page');
  await expect(frame.getByTestId('ver'), 'the open page swapped to the new version').toHaveText('v2', { timeout: ARRIVES });
  await expect(page.locator('[data-live-note]')).toHaveText('Updated');
  await expect.poll(() => scrollOf(frame), { message: 'the reader kept their place' }).toBeGreaterThan(850);
  // A page loaded later gets the current values.
  await expect(frame.getByTestId('count')).toHaveText('7');
});

test('a reader who typed is asked before the page changes under them', async ({ page }) => {
  test.setTimeout(180_000);
  const frame = await openLink(page);
  await frame.getByTestId('note').fill('half a thought');
  fix('live-publish');
  const note = page.locator('[data-live-note]');
  await expect(note).toContainText('This page was updated.', { timeout: ARRIVES });
  await expect(frame.getByTestId('ver')).toHaveText('v1');
  await expect(frame.getByTestId('note')).toHaveValue('half a thought');
  await note.getByRole('button', { name: 'Reload' }).click();
  await expect(page.frameLocator('iframe#page').getByTestId('ver')).toHaveText('v2');
});

test("the owner's view of an older version on purpose is not moved", async ({ page }) => {
  test.setTimeout(180_000);
  await signIn(page, origin);
  fix('live-publish');
  await page.goto(`${origin}/pages/${pageID}/view?v=1`);
  const frame = page.frameLocator('iframe#page');
  await expect(frame.getByTestId('ver')).toHaveText('v1');
  fix('live-data');
  // The data still arrives — proof the stream is open — and the version does not move.
  await expect(frame.getByTestId('count')).toHaveText('7', { timeout: ARRIVES });
  fix('live-publish');
  await page.waitForTimeout(35_000);
  await expect(frame.getByTestId('ver')).toHaveText('v1');
  await expect(page.locator('[data-live-note]')).toBeHidden();
});
