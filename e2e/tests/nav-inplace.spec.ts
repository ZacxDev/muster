import fs from 'node:fs';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { navInPlacePort } from '../lib/env';
import { cc, MirrorRig } from '../lib/mirrorhost';

// A SIDEBAR ROW OPENS ITS SESSION IN PLACE (internal/ui nav_inplace.go), on
// its own server with a fake mirrored host whose Claude Code windows the rows
// open — every hop a mirrored window's Rendered view, the page whose own
// socket and scripts once made the rows real loads.
//
//   1. a tap on a row swaps the page in place: a marker set on `window`
//      before the tap survives it, and no document `load` fires (the
//      listener's positive control is a real reload at the end);
//   2. the address is the row's, Back and Forward walk the hops — in place;
//   3. the new view is live after the swap (a line appended to its transcript
//      streams in), exactly ONE view socket is open after every hop — the
//      left view's is closed, not leaked — and after three views the page's
//      poll runs once per tick (its left views' handlers are gone);
//   4. the sidebar keeps its scroll offset and marks the tapped row; the
//      drawer closes on arrival (desktop and phone).
//
// 🔴 REGRESSION TEST: at origin/main the rows are hx-boost="false" links, so
// every tap is a full load: the marker is gone and a `load` fires.

test.use({ storageState: { cookies: [], origins: [] } });

const rig = new MirrorRig(navInPlacePort, 'e2e-nip');
const origin = rig.origin;
const stamp = Date.now().toString(36);
const ALPHA = 'alpha' + stamp, BRAVO = 'bravo' + stamp, CHARLIE = 'charlie' + stamp;
// Enough rows that the list scrolls on a 800px-tall window.
const FILLERS = Array.from({ length: 24 }, (_, i) => `fill${i}x${stamp}`);
const tr: Record<string, string> = {};

test.beforeAll(async () => {
  test.setTimeout(180_000);
  await rig.start();
  const now = Math.floor(Date.now() / 1000);
  const lines: string[] = [];
  const filler = rig.transcript(cc.prompt('a filler prompt') + cc.reply('a filler reply'), 'filler');
  // The fillers are the most recent, so the three hops' rows are at the
  // list's foot, under its scroll.
  FILLERS.forEach((s, i) => lines.push(`${s}|@1|1|1|claude|${now - 10 - i}|${filler}`));
  [ALPHA, BRAVO, CHARLIE].forEach((s, i) => {
    tr[s] = rig.transcript(cc.prompt(`the prompt of ${s}`) + cc.reply(`${s} says hello`), s);
    lines.push(`${s}|@1|1|1|claude|${now - 300 - 60 * i}|${tr[s]}`);
  });
  await rig.startHost({ MUSTER_MIRROR_INTERACTIVE: '1', MUSTER_MIRROR_E2E_WINDOWS_FILE: rig.transcript(lines.join('\n') + '\n', 'windows'), MUSTER_MIRROR_E2E_REFRESH: '300ms' });
});

test.afterAll(async () => {
  await rig.stopHost();
  await rig.stop();
});

const viewOf = (s: string) => `/mirror/view?host=${encodeURIComponent(rig.host)}&session=${s}&window=%401`;
const rowOf = (page: Page, s: string) => page.locator(`#sidebar-agents-list a[data-nav-agent="mirror"][href*="session=${s}&"]`);
const sessionOf = (u: URL) => (u.pathname === '/mirror/view' ? u.searchParams.get('session') : null);
const marker = (page: Page) => page.evaluate(() => (window as unknown as { __navMarker?: string }).__navMarker ?? null);

// watch counts the page's open Rendered-view sockets, its document loads and
// its uncaught errors from now on.
function watch(page: Page) {
  const w = { sockets: 0, seen: 0, loads: 0, errors: [] as string[] };
  page.on('websocket', (ws) => {
    // The view's own socket; not the snapshot store's warming ones (warm=1).
    const u = new URL(ws.url());
    if (u.pathname !== '/mirror/view/ws' || u.searchParams.has('warm')) return;
    w.sockets++;
    w.seen++;
    ws.on('close', () => w.sockets--);
  });
  page.on('load', () => w.loads++);
  page.on('pageerror', (e) => w.errors.push(String(e)));
  return w;
}

async function openView(page: Page, s: string) {
  await rig.login(page);
  for (const x of [ALPHA, BRAVO, CHARLIE, FILLERS[0]]) await rig.waitListed(page, x);
  await page.goto(origin + viewOf(s));
  await expect(page.locator('#mv-log')).toContainText(`${s} says hello`);
  await expect(page.locator('#mv-status')).toHaveText('Live');
  await page.evaluate(() => { (window as unknown as { __navMarker: string }).__navMarker = 'kept'; });
}

// arrived asserts the page shows s's view, live, swapped in place.
async function arrived(page: Page, w: ReturnType<typeof watch>, s: string) {
  await expect(page).toHaveURL((u) => sessionOf(u) === s);
  await expect(page.locator('#mv-log')).toContainText(`${s} says hello`);
  for (const other of [ALPHA, BRAVO, CHARLIE].filter((x) => x !== s)) {
    await expect(page.locator('#mv-log'), `nothing of ${other} is left on ${s}'s view`).not.toContainText(`${other} says hello`);
  }
  await expect(page.locator('#mv-status')).toHaveText('Live');
  expect(await marker(page), 'the window survived: no full reload').toBe('kept');
  await expect.poll(() => w.sockets, { message: 'exactly one view socket is open' }).toBe(1);
  await expect(page.locator('#sidebar-root'), 'the drawer closed on arrival').toHaveAttribute('data-open', 'false');
}

test.describe('desktop', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('two rows in a row open in place; Back and Forward walk them; the view is live and the sidebar keeps its place', async ({ page }) => {
    test.setTimeout(120_000);
    const w = watch(page);
    await openView(page, ALPHA);
    await expect.poll(() => w.sockets, { message: 'CONTROL: the watch sees the first view socket' }).toBe(1);
    const box = page.locator('#sidebar-agents');

    // ── hop 1: ALPHA → BRAVO, from the foot of a scrolled list ──
    await page.locator('#sidebar-open').click();
    await expect(rowOf(page, BRAVO)).toBeVisible();
    const top = await box.evaluate((b) => { b.scrollTop = b.scrollHeight; return b.scrollTop; });
    expect(top, 'CONTROL: the list scrolls').toBeGreaterThan(100);
    await rowOf(page, BRAVO).click();
    await arrived(page, w, BRAVO);

    // The view swapped in is live: a line its host reads after the swap
    // streams onto it.
    fs.appendFileSync(tr[BRAVO], cc.reply('bravo streamed after the swap'));
    await expect(page.locator('#mv-log')).toContainText('bravo streamed after the swap', { timeout: 20_000 });

    // The sidebar, opened again, is where it was, the tapped row marked.
    await page.locator('#sidebar-open').click();
    await expect(rowOf(page, BRAVO)).toHaveAttribute('aria-current', 'true');
    await expect(rowOf(page, ALPHA)).not.toHaveAttribute('aria-current', 'true');
    expect(Math.abs((await box.evaluate((b) => b.scrollTop)) - top), 'the list kept its scroll offset').toBeLessThanOrEqual(2);

    // ── hop 2: BRAVO → CHARLIE ──
    await rowOf(page, CHARLIE).click();
    await arrived(page, w, CHARLIE);
    expect(w.seen, 'one socket per view visited, no more').toBe(3);

    // NO DUPLICATED HANDLERS after three visits: the questions poll
    // (mirror_ask.go, every 3 s) runs once per tick, not once per view ever
    // visited. Counted by path over 6.5 s: one live poll asks 2-3 times;
    // three (the two left views' leaked beside this one's) would ask 6+.
    const asksPath = new URL(origin + (await page.locator('#mv-asks').getAttribute('data-src'))).pathname;
    let polls = 0;
    const onReq = (r: { url(): string }) => { if (new URL(r.url()).pathname === asksPath) polls++; };
    page.on('request', onReq);
    await page.waitForTimeout(6_500);
    page.off('request', onReq);
    expect(polls, 'CONTROL: the poll is seen at all').toBeGreaterThan(0);
    expect(polls, 'one questions poll, not one per view visited').toBeLessThanOrEqual(3);

    // ── Back, Back, Forward: in place, each live ──
    await page.goBack();
    await arrived(page, w, BRAVO);
    await expect(page.locator('#mv-log')).toContainText('bravo streamed after the swap');
    await page.goBack();
    await arrived(page, w, ALPHA);
    await page.goForward();
    await arrived(page, w, BRAVO);

    expect(w.loads, 'no document load in five hops').toBe(0);
    expect(w.errors, 'no uncaught error').toEqual([]);
    // CONTROL: the load listener sees a real reload.
    await page.reload();
    await expect.poll(() => w.loads).toBe(1);
    expect(await marker(page), 'CONTROL: a real reload loses the marker').toBeNull();
  });
});

test.describe('phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('a tap in the drawer opens the row in place and closes the drawer', async ({ page }) => {
    test.setTimeout(90_000);
    const w = watch(page);
    await openView(page, ALPHA);
    await page.locator('#sidebar-open').tap();
    await expect(page.locator('#sidebar-root')).toHaveAttribute('data-open', 'true');
    await rowOf(page, BRAVO).tap();
    await arrived(page, w, BRAVO);
    // Closed for the eye too: the panel is off screen.
    await expect.poll(async () => (await page.locator('#sidebar').boundingBox())?.x ?? 0).toBeLessThan(0);
    await page.locator('#sidebar-open').tap();
    await rowOf(page, CHARLIE).tap();
    await arrived(page, w, CHARLIE);
    expect(w.loads, 'no document load').toBe(0);
    expect(w.errors, 'no uncaught error').toEqual([]);
  });
});
