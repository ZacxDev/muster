import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { dsn, navInPlacePort, repoRoot } from '../lib/env';
import { cc, MirrorRig } from '../lib/mirrorhost';
import { toTerminal } from '../lib/agent-menu';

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
//   5. the other ways in and out: an agent's page ↔ a view, the board (a
//      page with the rail) → a view, a second tap on a row already loading
//      (one history entry), a failed request (the real load the link is), and
//      a row tapped in the Rendered view's FRAME over a terminal (the TOP
//      window goes there — never the frame alone, never the old terminal).
//
//   6. the session switcher's pills (the bar under the composer) and, on a
//      touch screen, the dock's rows open their session the same way: no
//      document load, the session's address, a live view, Back returns.
//
// An officer's row is not driven here: a running officer's row opens its
// session's agent page by the same wiring as an agent's row (internal/ui
// TestARunningOfficersRowOpensItsSessionInPlace), and the agent-page hop is.
//
// 🔴 REGRESSION TEST: at origin/main the rows are hx-boost="false" links, so
// every tap is a full load: the marker is gone and a `load` fires. (The pills
// and the dock's rows, too, until the dock joined the sidebar.)

test.use({ storageState: { cookies: [], origins: [] } });

const rig = new MirrorRig(navInPlacePort, 'e2e-nip');
const origin = rig.origin;
const stamp = Date.now().toString(36);
const ALPHA = 'alpha' + stamp, BRAVO = 'bravo' + stamp, CHARLIE = 'charlie' + stamp;
// Enough rows that the list scrolls on a 800px-tall window.
const FILLERS = Array.from({ length: 24 }, (_, i) => `fill${i}x${stamp}`);
const tr: Record<string, string> = {};
// A dispatched agent of the signed-in person's (e2e/pluginfix), for the
// agent-page hops; removed afterwards.
const AGENT = 'e2e-nip-agent-' + stamp;
const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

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
  fix('agent', '1', AGENT, `e2e-nip-agent-token-not-a-real-one-${stamp}`);
});

test.afterAll(async () => {
  try {
    fix('rmagent', '1', AGENT);
  } finally {
    await rig.stopHost();
    await rig.stop();
  }
});

const viewOf = (s: string) => `/mirror/view?host=${encodeURIComponent(rig.host)}&session=${s}&window=%401`;
const termOf = (s: string) => `/mirror/terminal?host=${encodeURIComponent(rig.host)}&session=${s}&window=%401`;
const agentRow = (page: Page) => page.locator(`#sidebar-agents-list a[data-nav-agent="agent"][href^="/agents/${AGENT}"]`);
const rowOf = (page: Page, s: string) => page.locator(`#sidebar-agents-list a[data-nav-agent="mirror"][href*="session=${s}&"]`);
// The switcher bar's pill for s, in its All view (showAll), and the dock's row.
const pillOf = (page: Page, s: string) => page.locator(`#session-switcher [data-switcher-list="all"] a[data-switcher-entry="mirror"][href*="session=${s}&"]`);
const dockRowOf = (page: Page, s: string) => page.locator(`#switcher-dock #dock-list a[data-dock-row][href*="session=${s}&"]`);
// showAll has the bar draw its All view on every document of this page (the
// view is kept per device), so every window has a pill.
const showAll = (page: Page) => page.addInitScript(() => { try { localStorage.setItem('muster.switcher.view', 'all'); } catch (e) {} });
const sessionOf = (u: URL) => (u.pathname === '/mirror/view' ? u.searchParams.get('session') : null);
const marker = (page: Page) => page.evaluate(() => (window as unknown as { __navMarker?: string }).__navMarker ?? null);

// watch counts the page's open Rendered-view sockets, its document loads and
// its uncaught errors from now on.
function watch(page: Page) {
  const w = { sockets: 0, seen: 0, loads: 0, errors: [] as string[], streams: new Set<unknown>(), streamsSeen: 0 };
  // The page's /events streams (EventSource): open from the request until it
  // finishes or fails (a closed EventSource is an aborted request).
  page.on('request', (r) => { if (new URL(r.url()).pathname === '/events') { w.streams.add(r); w.streamsSeen++; } });
  page.on('requestfinished', (r) => w.streams.delete(r));
  page.on('requestfailed', (r) => w.streams.delete(r));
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

// openView signs in and opens s's view as a real load, and marks the window.
// The watch's document loads are counted from the mark on: the sign-in and
// the view's own load before it are the setup's, not a hop's.
async function openView(page: Page, s: string, w?: { loads: number }) {
  await rig.login(page);
  for (const x of [ALPHA, BRAVO, CHARLIE, FILLERS[0]]) await rig.waitListed(page, x);
  await page.goto(origin + viewOf(s));
  await expect(page.locator('#mv-log')).toContainText(`${s} says hello`);
  await expect(page.locator('#mv-status')).toHaveText('Live');
  await page.evaluate(() => { (window as unknown as { __navMarker: string }).__navMarker = 'kept'; });
  if (w) w.loads = 0;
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
    await openView(page, ALPHA, w);
    await expect.poll(() => w.sockets, { message: 'CONTROL: the watch sees the first view socket' }).toBe(1);
    // The asks badge's own /events stream (attention.go AttentionLiveScript:
    // the server has Attention, as production does) — and the restore list as
    // a view loaded fresh holds it.
    await expect.poll(() => w.streams.size, { message: 'CONTROL: the watch sees the first /events stream' }).toBeGreaterThanOrEqual(1);
    const freshStreams = w.streams.size;
    const restoreParts = () => page.evaluate(() => ((window as unknown as { __musterRestoreParts?: unknown[] }).__musterRestoreParts ?? []).length);
    const freshParts = await restoreParts();
    expect(freshParts, 'CONTROL: a fresh view has restore participants').toBeGreaterThan(0);
    const box = page.locator('#sidebar-agents');

    // ── hop 1: ALPHA → BRAVO, from the foot of a scrolled list ──
    await page.locator('#sidebar-open').click();
    await expect(rowOf(page, BRAVO)).toBeVisible();
    // The offset to keep is the one AT THE TAP, read as the row is clicked. Read
    // before it, it can be another: a click that finds the drawer still sliding
    // in is tried again by Playwright, which then scrolls the list to put the
    // row at its foot.
    await box.evaluate((b) => {
      b.scrollTop = b.scrollHeight;
      document.addEventListener('click', () => { (window as unknown as { __tapTop: number }).__tapTop = b.scrollTop; }, { capture: true, once: true });
    });
    await rowOf(page, BRAVO).click();
    await arrived(page, w, BRAVO);
    const top = await page.evaluate(() => (window as unknown as { __tapTop: number }).__tapTop);
    expect(top, 'CONTROL: the list was scrolled when its row was tapped').toBeGreaterThan(100);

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

    // The restore list (restore.go) holds this view's parts only, as many as
    // a fresh view's: each view left took its own with it.
    expect(await restoreParts(), 'the restore list after six views is a fresh view\'s').toBe(freshParts);
    // And no more /events streams than a fresh view holds (one, the asks
    // badge's) after six views: each left view closed its own (six per host
    // is the browser's limit).
    await expect.poll(() => w.streams.size, { message: "a fresh view's /events streams after six views, no more" }).toBeLessThanOrEqual(freshStreams);
    expect(w.streamsSeen, 'CONTROL: each view opened its stream').toBeGreaterThanOrEqual(4);
    expect(w.loads, 'no document load in five hops').toBe(0);
    expect(w.errors, 'no uncaught error').toEqual([]);
    // CONTROL: the load listener sees a real reload.
    await page.reload();
    await expect.poll(() => w.loads).toBe(1);
    expect(await marker(page), 'CONTROL: a real reload loses the marker').toBeNull();
  });

  test("an agent's page and a view, both ways, in place", async ({ page }) => {
    test.setTimeout(120_000);
    const w = watch(page);
    await openView(page, ALPHA, w);
    await page.locator('#sidebar-open').click();
    await agentRow(page).click();
    await expect(page).toHaveURL((u) => u.pathname === `/agents/${AGENT}`);
    await expect(page.locator('#chat-form')).toBeVisible();
    expect(await marker(page), 'the window survived the hop to the agent page').toBe('kept');
    await expect.poll(() => w.sockets, { message: "the view's socket closed on the way out" }).toBe(0);
    // Back the other way, from the agent page's rail.
    await expect(rowOf(page, BRAVO)).toBeVisible();
    await rowOf(page, BRAVO).click();
    await arrived(page, w, BRAVO);
    expect(w.loads).toBe(0);
    expect(w.errors).toEqual([]);
  });

  test('the board (a page with the rail) into a view, in place: the view\'s scripts run on arrival', async ({ page }) => {
    test.setTimeout(90_000);
    await rig.login(page);
    for (const x of [ALPHA, FILLERS[0]]) await rig.waitListed(page, x);
    await page.goto(origin + '/tasks');
    await page.evaluate(() => { (window as unknown as { __navMarker: string }).__navMarker = 'kept'; });
    const w = watch(page);
    await expect(rowOf(page, ALPHA)).toBeVisible();
    await rowOf(page, ALPHA).click();
    await arrived(page, w, ALPHA);
    expect(w.loads).toBe(0);
    expect(w.errors).toEqual([]);
  });

  test('a second tap on a row already loading is one swap and one history entry', async ({ page }) => {
    test.setTimeout(90_000);
    const w = watch(page);
    await openView(page, ALPHA, w);
    const before = await page.evaluate(() => history.length);
    await page.locator('#sidebar-open').click();
    await expect(rowOf(page, BRAVO)).toBeVisible();
    // Two taps in one task: the second lands while the first is in flight.
    await rowOf(page, BRAVO).evaluate((a: HTMLElement) => { a.click(); a.click(); });
    await arrived(page, w, BRAVO);
    expect(await page.evaluate(() => history.length) - before, 'one history entry').toBe(1);
  });

  test('a row whose request fails is the real load the link always was', async ({ page }) => {
    test.setTimeout(90_000);
    const w = watch(page);
    await openView(page, ALPHA, w);
    // The router's request for BRAVO's view fails; the browser's own load of
    // it (no HX-Request) goes through.
    let refused = 0;
    await page.route((u) => u.pathname === '/mirror/view' && u.searchParams.get('session') === BRAVO, async (route) => {
      if (route.request().headers()['hx-request']) { refused++; await route.fulfill({ status: 500, body: 'down' }); return; }
      await route.continue();
    });
    await page.locator('#sidebar-open').click();
    await rowOf(page, BRAVO).click();
    await expect(page).toHaveURL((u) => sessionOf(u) === BRAVO);
    await expect(page.locator('#mv-status')).toHaveText('Live');
    expect(refused, 'CONTROL: the in-place request was the one refused').toBe(1);
    await expect.poll(() => w.loads, { message: 'a real load' }).toBe(1);
    expect(await marker(page), 'a real load starts a new window').toBeNull();
  });

  test('a switcher pill opens its session in place; Back and Forward walk the hops; the view is live', async ({ page }) => {
    test.setTimeout(120_000);
    const w = watch(page);
    await showAll(page);
    await openView(page, ALPHA, w);
    await expect.poll(() => w.sockets, { message: 'CONTROL: the watch sees the first view socket' }).toBe(1);
    // CONTROL: the pill is the wired link the router takes.
    await expect(pillOf(page, BRAVO)).toHaveAttribute('data-nav-inplace', '');
    // The sidebar's list loaded (opened once, then closed), so the hop
    // carries its rows over.
    await page.locator('#sidebar-open').click();
    await expect(rowOf(page, BRAVO)).toBeVisible();
    await expect(rowOf(page, ALPHA)).toHaveAttribute('aria-current', 'true');
    await page.locator('#sidebar-close').click();
    await expect(page.locator('#sidebar-root')).toHaveAttribute('data-open', 'false');

    // ── pill hop 1: ALPHA → BRAVO ──
    await pillOf(page, BRAVO).click();
    await arrived(page, w, BRAVO);
    // The carried-over rows mark the pill's session, not the page left (the
    // pill has no row id: the router finds the row by its href).
    await expect(rowOf(page, BRAVO)).toHaveAttribute('aria-current', 'true');
    await expect(rowOf(page, ALPHA)).not.toHaveAttribute('aria-current', 'true');
    fs.appendFileSync(tr[BRAVO], cc.reply('bravo streamed after the pill hop'));
    await expect(page.locator('#mv-log')).toContainText('bravo streamed after the pill hop', { timeout: 20_000 });
    // The bar swapped in is the new page's: BRAVO is its own (not a link),
    // ALPHA a pill again.
    await expect(page.locator(`#session-switcher [data-switcher-list="all"] [data-switcher-current][data-switcher-entry="mirror"]`)).toHaveCount(1);
    await expect(pillOf(page, BRAVO)).toHaveCount(0);
    await expect(pillOf(page, ALPHA)).toHaveCount(1);

    // ── pill hop 2: BRAVO → CHARLIE ──
    await pillOf(page, CHARLIE).click();
    await arrived(page, w, CHARLIE);
    expect(w.seen, 'one socket per view visited, no more').toBe(3);

    // ── Back, Back, Forward: in place, each live ──
    await page.goBack();
    await arrived(page, w, BRAVO);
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

  // 🔴 A REGRESSION TEST: the view switch rewrites the address to its
  // frame's terminal, and htmx stamps that entry with it. A Forward back to
  // it missed htmx's cache and fetched the TERMINAL into this window (its own
  // socket, no page-leave). Now a miss on an entry that is not an in-place
  // page is a real load of that address.
  test('Forward to an entry whose address the terminal frame rewrote is a real load of the terminal, never its body swapped in', async ({ page }) => {
    test.setTimeout(120_000);
    const w = watch(page);
    await openView(page, ALPHA, w);
    await page.locator('#sidebar-open').click();
    await rowOf(page, BRAVO).click();
    await arrived(page, w, BRAVO);
    // BRAVO's Terminal, in the frame: the address is the terminal's now.
    await toTerminal(page);
    await expect(page.frameLocator('iframe[data-muster-view]').locator('#term .xterm-rows')).toContainText(`FAKE-MIRROR session=${BRAVO} window=@1`);
    await expect(page).toHaveURL((u) => u.pathname === '/mirror/terminal' && u.searchParams.get('session') === BRAVO);
    const term = page.url();
    // Back: ALPHA's view, in place (an in-place page; the frame went with
    // the page it was over).
    await page.goBack();
    await arrived(page, w, ALPHA);
    await expect(page.locator('iframe[data-muster-view]')).toHaveCount(0);
    expect(w.loads, 'CONTROL: Back was in place').toBe(0);
    // Forward: the terminal's address, as a real load.
    await page.goForward();
    await expect.poll(() => w.loads, { message: 'a real document load' }).toBe(1);
    await page.waitForLoadState('load');
    expect(page.url()).toBe(term);
    expect(await marker(page), 'a new window, not the terminal swapped into this one').toBeNull();
    await expect(page.locator('#term .xterm-rows')).toContainText(`FAKE-MIRROR session=${BRAVO} window=@1`);
    expect(w.errors, 'no uncaught error').toEqual([]);
  });

  test("a row tapped in the Rendered view's frame over a terminal sends the TOP window there", async ({ page }) => {
    test.setTimeout(120_000);
    await rig.login(page);
    for (const x of [ALPHA, BRAVO]) await rig.waitListed(page, x);
    await page.goto(origin + termOf(ALPHA));
    await expect(page.locator('#term .xterm-rows')).toContainText(`FAKE-MIRROR session=${ALPHA} window=@1`);
    // The Rendered view, in the frame over the terminal.
    await page.locator('#view-rendered').click();
    const frame = page.frameLocator('iframe[data-muster-view]');
    await expect(frame.locator('#mv-status')).toHaveText('Live');
    // Its sidebar's row for BRAVO.
    await frame.locator('#sidebar-open').click();
    await frame.locator(`#sidebar-agents-list a[data-nav-agent="mirror"][href*="session=${BRAVO}&"]`).click();
    // The TOP window is BRAVO's view: its address, its title, its log.
    await expect(page).toHaveURL((u) => sessionOf(u) === BRAVO);
    await expect(page.locator('#mv-log')).toContainText(`${BRAVO} says hello`);
    await expect(page).not.toHaveTitle(new RegExp(ALPHA));
    // And its terminal is BRAVO's, never the old one.
    await toTerminal(page);
    await expect(page.frameLocator('iframe[data-muster-view]').locator('#term .xterm-rows')).toContainText(`FAKE-MIRROR session=${BRAVO} window=@1`);
    await expect(page.frameLocator('iframe[data-muster-view]').locator('#term .xterm-rows')).not.toContainText(`session=${ALPHA}`);
  });
});

test.describe('phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('a tap in the drawer opens the row in place and closes the drawer', async ({ page }) => {
    test.setTimeout(90_000);
    const w = watch(page);
    await openView(page, ALPHA, w);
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

  test("a tap on a switcher pill, and on the dock's row, opens the session in place; Back returns", async ({ page }) => {
    test.setTimeout(120_000);
    const w = watch(page);
    await showAll(page);
    await openView(page, ALPHA, w);
    expect(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), 'CONTROL: the touch layout (the dock, not the view menu)').toBe(true);

    // The bar's pill.
    await expect(pillOf(page, BRAVO)).toHaveAttribute('data-nav-inplace', '');
    await pillOf(page, BRAVO).tap();
    await arrived(page, w, BRAVO);

    // The dock's row (its rows are the bar's pills, with their wiring).
    await page.locator('#switcher-toggle').tap();
    await expect.poll(() => page.evaluate(() => (document.getElementById('switcher-dock') as HTMLDialogElement).open)).toBe(true);
    await page.locator('#switcher-dock [data-dock-tab="all"]').tap();
    await expect(dockRowOf(page, CHARLIE)).toHaveAttribute('data-nav-inplace', '');
    await dockRowOf(page, CHARLIE).tap();
    await arrived(page, w, CHARLIE);
    expect(await page.evaluate(() => [!!document.querySelector('dialog[open]'), !!document.querySelector('[inert]'), !!document.querySelector(':modal')]), 'no dock left open, nothing inert').toEqual([false, false, false]);

    // Back: the pill's hop, then the first view.
    await page.goBack();
    await arrived(page, w, BRAVO);
    await page.goBack();
    await arrived(page, w, ALPHA);
    expect(w.loads, 'no document load').toBe(0);
    expect(w.errors, 'no uncaught error').toEqual([]);
  });
});
