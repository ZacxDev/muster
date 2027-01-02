import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { edgeSwipeMirrorPort, edgeSwipeTermPort, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { createAgent } from '../lib/seed';
import { cc, MirrorRig } from '../lib/mirrorhost';
import { touchDrag } from '../lib/touch';

// THE SIDEBAR'S LEFT-EDGE SWIPE ON THE FULL-HEIGHT VIEWS, at a tablet's sizes.
//
// 🔴 A REGRESSION TEST. The mirrored Rendered view (a chat) and the terminal
// keep the sidebar a drawer at EVERY width (data-overlay, sidebarIn), but the
// edge swipe armed only below 1024px — so on a tablet at 1280×800 the drawer
// was closed and no swipe could open it, while the same swipe worked on a
// phone. And a terminal wider than the page (#term-scroll scrolls sideways)
// took every edge swipe for itself, even sitting at its left edge where a
// rightward swipe has nothing to scroll. One answer now says whether the
// sidebar is a drawer (appScript's musterNavDrawer, TestSidebarDrawerOneAnswer),
// and a sideways scroller gives up an open swipe while it is at scrollLeft 0.
//
// WHICH CASE IS WHICH, by what it did BEFORE the fix (each test's name says
// so too):
//
//   - REGRESSION (red before the fix): the chat at 1280×800 (the width rule),
//     and the wide terminal at 1280×800, 820×1180 and 390×844 (the scroller
//     rule: it blocked the swipe at every width, a phone's included).
//   - CONTROL (green before the fix, and must stay green): the chat at
//     820×1180 and 390×844, both below 1024px, where the swipe always armed;
//     the terminal scrolled right, where the swipe is still the terminal's.
//   - GUARDS for the new rules' edges: an open image viewer (a modal dialog
//     whose strip sits at scrollLeft 0 on its first image) keeps the swipe off
//     the sidebar; a page with the persistent rail at 1280×800 arms no swipe.
//
// All with touch. The swipe is a real one (lib/touch.ts: CDP touch events,
// through the browser's own gesture handling): from x=4 to x=220, flat.
//
// Two servers of this file's own: a mirror rig (a fake host with a Claude Code
// session, for the Rendered view) and an e2eterm server whose fake pod reports
// a 300-column session window — wider than every size here, so its terminal
// scrolls sideways at all three. The rail case uses the shared server.

const WIN = { cols: 300, rows: 30 };
const rig = new MirrorRig(edgeSwipeMirrorPort, 'e2e-edge');
const termOrigin = `http://localhost:${edgeSwipeTermPort}`;
let termServer: Running | undefined;
let termAgent = '';

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  await rig.start();
  await rig.startHost({
    MUSTER_MIRROR_E2E_SESSIONS: 'main',
    MUSTER_MIRROR_E2E_CLAUDE: 'main=' + rig.transcript(cc.prompt('hello') + cc.reply('Hi.')),
  });
  termServer = await startServer(versionTerm, edgeSwipeTermPort, {
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-edge-swipe-alpha',
    MUSTER_E2E_TERM_WINDOW: `${WIN.cols}x${WIN.rows}`,
  });
  termAgent = (await createAgent(termOrigin, { kind: 'claude-code', prompt: 'e2e edge swipe' })).name;
});

test.afterAll(async () => {
  await termServer?.stop();
  await rig.stop();
});

const root = (page: Page) => page.locator('#sidebar-root');

// ready checks what every case below stands on: the layout viewport is the
// size asked for (so "a tablet" really is ≥1024px wide where it should be),
// this page keeps the sidebar an overlay, and the drawer starts shut.
async function ready(page: Page, width: number) {
  expect(await page.evaluate(() => window.innerWidth), 'the layout viewport is the size under test').toBe(width);
  expect(await root(page).evaluate((el) => 'overlay' in (el as HTMLElement).dataset), 'an overlay page (data-overlay)').toBe(true);
  await expect(root(page)).toHaveAttribute('data-open', 'false');
}

// The swipe, from the left edge rightwards at height y.
const edgeSwipe = (page: Page, y: number) => touchDrag(page, { x: 4, y }, { x: 220, y: y + 4 });

// openChat opens the mirrored Rendered view (a chat) and checks ready.
async function openChat(page: Page, width: number) {
  await rig.login(page);
  await rig.waitListed(page, 'data-mirror-claude');
  await page.goto(rig.origin + rig.viewPath('main'));
  await expect(page.locator('#mv-log')).toBeVisible({ timeout: 20_000 });
  await ready(page, width);
}

// chat says whether the chat case at this size is a REGRESSION case (red
// before the fix: at ≥1024px the swipe never armed) or a CONTROL (below
// 1024px it always did). The terminal case is a regression case at all three.
for (const vp of [
  { width: 1280, height: 800, label: 'a landscape tablet (1280×800)', chat: 'REGRESSION' },
  { width: 820, height: 1180, label: 'a portrait tablet (820×1180)', chat: 'CONTROL' },
  { width: 390, height: 844, label: 'a phone (390×844)', chat: 'CONTROL' },
]) {
  test.describe(vp.label, () => {
    test.use({ viewport: { width: vp.width, height: vp.height }, hasTouch: true, isMobile: true });

    test(`${vp.chat}: a left-edge swipe in the mirrored chat opens the sidebar`, async ({ page }) => {
      await openChat(page, vp.width);

      // Instrument check: the swipe starts on the chat, not on a control that
      // swipes sideways itself (the switcher bar at the bottom is one).
      const y = Math.round(vp.height / 2);
      expect(await page.evaluate(([x, yy]) => !!document.elementFromPoint(x, yy)?.closest('#mv-log'), [4, y]), 'the swipe starts on the chat').toBe(true);

      await edgeSwipe(page, y);
      await expect(root(page), 'the edge swipe opened the drawer').toHaveAttribute('data-open', 'true');
      // setOpen's scroll lock follows the same answer: an open drawer over the
      // page locks it at every width an overlay page is drawn.
      expect(await page.evaluate(() => document.body.style.overflow), 'the page under the open drawer is locked').toBe('hidden');
    });

    test('REGRESSION: a left-edge swipe on a terminal wider than the page, at its left edge, opens the sidebar; CONTROL: scrolled right, the swipe stays the terminal\'s', async ({ page }) => {
      await signIn(page, termOrigin);
      await page.goto(termOrigin + '/agents/' + termAgent + '/terminal');
      await expect(page.locator('#term .xterm-rows')).toContainText('FAKE-TUI', { timeout: 20_000 });
      await expect(page.locator('#term')).toHaveAttribute('data-remote', `${WIN.cols}x${WIN.rows}`);
      await ready(page, vp.width);

      // Instrument checks: the swipe starts INSIDE #term-scroll, which really
      // scrolls sideways, and sits at its left edge.
      const scroll = page.locator('#term-scroll');
      const box = (await scroll.boundingBox())!;
      const y = Math.round(box.y + box.height / 2);
      expect(await page.evaluate(([x, yy]) => !!document.elementFromPoint(x, yy)?.closest('#term-scroll'), [4, y]), 'the swipe starts on the terminal').toBe(true);
      await expect
        .poll(() => scroll.evaluate((el) => el.scrollWidth - el.clientWidth), { message: 'the terminal scrolls sideways at this size' })
        .toBeGreaterThan(100);
      expect(await scroll.evaluate((el) => ((el.scrollLeft = 0), el.scrollLeft)), 'at its left edge').toBe(0);

      // At its left edge it cannot take a rightward swipe: the sidebar's.
      await edgeSwipe(page, y);
      await expect(root(page), 'the edge swipe on a terminal at its left edge opened the drawer').toHaveAttribute('data-open', 'true');

      // Scrolled right, the same swipe is the terminal's (it scrolls back): the
      // drawer stays shut. This keeps the stand-down for a scroller that CAN
      // scroll left — so the open above is the scrollLeft rule, not a scroller
      // check that never runs.
      await page.goto(termOrigin + '/agents/' + termAgent + '/terminal');
      await expect(page.locator('#term .xterm-rows')).toContainText('FAKE-TUI', { timeout: 20_000 });
      await ready(page, vp.width);
      await expect.poll(() => scroll.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeGreaterThan(100);
      const left = await scroll.evaluate((el) => ((el.scrollLeft = 200), el.scrollLeft));
      expect(left, 'scrolled right').toBeGreaterThan(100);
      await edgeSwipe(page, y);
      await page.waitForTimeout(250);
      await expect(root(page), 'a terminal that can scroll left keeps the swipe').toHaveAttribute('data-open', 'false');
      expect(await scroll.evaluate((el) => el.scrollLeft), 'and the swipe scrolled it back towards its start').toBeLessThan(left);
    });
  });
}

// A two-image group drawn into the chat, for the image viewer. ⚠ INJECTED: no
// chat view draws viewer thumbnails today; the viewer's script is delegated
// from the document (image_viewer.go), so a trigger added to the page is
// wired exactly as a drawn one is. Everything from the tap on is the shipped
// code. The images are inline SVGs, two colours, so the strip has two slides.
const svg = (fill: string) => 'data:image/svg+xml,' + encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" width="400" height="300"><rect width="400" height="300" fill="${fill}"/></svg>`);
async function injectGallery(page: Page) {
  await page.evaluate(([a, b]) => {
    const g = document.createElement('div');
    g.setAttribute('data-image-viewer-group', '');
    g.id = 'e2e-edge-gallery';
    for (const [i, src] of [a, b].entries()) {
      const link = document.createElement('a');
      link.setAttribute('data-image-viewer', src);
      link.href = src;
      const img = document.createElement('img');
      img.src = src;
      img.alt = 'test image ' + (i + 1);
      img.style.cssText = 'width:120px;height:90px;display:inline-block';
      link.appendChild(img);
      g.appendChild(link);
    }
    document.getElementById('mv-log')!.prepend(g);
  }, [svg('#3366cc'), svg('#cc6633')]);
}

for (const vp of [
  { width: 390, height: 844, label: 'a phone (390×844)' },
  { width: 1280, height: 800, label: 'a landscape tablet (1280×800)' },
]) {
  test.describe(`${vp.label}, the image viewer`, () => {
    test.use({ viewport: { width: vp.width, height: vp.height }, hasTouch: true, isMobile: true });

    // 🔴 GUARD: with a scroller at scrollLeft 0 no longer owning the swipe, an
    // edge swipe on the viewer's FIRST image (its strip at scrollLeft 0)
    // opened the sidebar BEHIND the modal viewer. A modal over the page now
    // arms no open swipe (musterModalOpen), and the strip is data-own-swipe.
    test('GUARD: a left-edge swipe on the first image of an open viewer leaves the sidebar shut; closed, the same swipe opens it', async ({ page }) => {
      await openChat(page, vp.width);
      await injectGallery(page);
      await page.locator('#e2e-edge-gallery [data-image-viewer]').first().tap();
      const viewer = page.locator('[data-image-viewer-dialog]');
      await expect(viewer).toBeVisible();
      await expect(viewer.locator('[data-image-viewer-count]')).toHaveText('1 / 2');

      // Instrument checks: the viewer is modal over the page, on its first
      // image (the strip at scrollLeft 0, with somewhere to scroll), and the
      // swipe starts on the strip — clear of the arrows, centred at mid-height.
      expect(await viewer.evaluate((d) => (d as HTMLDialogElement).open && d.matches(':modal')), 'a modal dialog').toBe(true);
      const strip = await viewer.evaluate((d) => {
        let s: HTMLElement | null = null;
        for (const c of Array.from(d.children)) if (getComputedStyle(c).overflowX === 'auto') s = c as HTMLElement;
        return s ? { left: s.scrollLeft, room: s.scrollWidth - s.clientWidth, top: s.getBoundingClientRect().top, h: s.clientHeight } : null;
      });
      expect(strip, 'the viewer has its sideways strip').not.toBeNull();
      expect(strip!.left, 'on the first image').toBe(0);
      expect(strip!.room, 'with a second image to scroll to').toBeGreaterThan(100);
      const y = Math.round(strip!.top + strip!.h * 0.25);
      expect(
        await page.evaluate(([x, yy]) => {
          const e = document.elementFromPoint(x, yy);
          return !!e?.closest('[data-image-viewer-dialog]') && !e.closest('button');
        }, [4, y]),
        'the swipe starts on the strip, not on a button',
      ).toBe(true);

      await edgeSwipe(page, y);
      await page.waitForTimeout(250);
      await expect(root(page), 'the sidebar stayed shut behind the viewer').toHaveAttribute('data-open', 'false');
      await expect(viewer, 'and the viewer is still open').toBeVisible();

      // POSITIVE CONTROL: with the viewer closed, the same swipe opens the
      // sidebar — so "stayed shut" above was the modal, not a dead swipe.
      await page.keyboard.press('Escape');
      await expect(viewer).toBeHidden();
      await edgeSwipe(page, y);
      await expect(root(page), 'with the viewer closed, the swipe opens the sidebar').toHaveAttribute('data-open', 'true');
    });
  });
}

test.describe('a page with the persistent sidebar', () => {
  test.use({ viewport: { width: 1280, height: 800 }, hasTouch: true, isMobile: true });

  // GUARD: the swipe's "is it a drawer" is narrow OR data-overlay, never
  // always. At 1280×800 /tasks draws the sidebar as a persistent rail (no
  // data-overlay): an edge swipe there opens nothing.
  test('GUARD: at 1280×800 an edge swipe on /tasks (the rail) arms nothing; below 1024px it opens the drawer', async ({ page }) => {
    await signIn(page);
    await page.goto('/tasks');
    await expect(page.locator('#sidebar')).toBeVisible();
    expect(await page.evaluate(() => window.innerWidth), 'the layout viewport is 1280px').toBe(1280);
    expect(await root(page).evaluate((el) => 'overlay' in (el as HTMLElement).dataset), 'no data-overlay: the rail').toBe(false);
    await expect(root(page)).toHaveAttribute('data-open', 'false');

    await edgeSwipe(page, 400);
    await page.waitForTimeout(250);
    await expect(root(page), 'the rail page armed no swipe').toHaveAttribute('data-open', 'false');

    // POSITIVE CONTROL: the same page and swipe below 1024px, where the
    // sidebar is a drawer, opens it — the swipe itself is live here.
    await page.setViewportSize({ width: 900, height: 800 });
    await expect.poll(() => page.evaluate(() => window.innerWidth)).toBe(900);
    await edgeSwipe(page, 400);
    await expect(root(page), 'below 1024px the swipe opens the drawer').toHaveAttribute('data-open', 'true');
  });
});
