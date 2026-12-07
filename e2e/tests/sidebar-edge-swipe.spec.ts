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
// Each case runs at 1280×800 and 820×1180 (tablets, the bug) and at 390×844
// (a phone, the control that always worked), all with touch. The swipe is a
// real one (lib/touch.ts: CDP touch events, through the browser's own gesture
// handling): from x=4 to x=220, flat.
//
// Two servers of this file's own: a mirror rig (a fake host with a Claude Code
// session, for the Rendered view) and an e2eterm server whose fake pod reports
// a 300-column session window — wider than every size here, so its terminal
// scrolls sideways at all three.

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

for (const vp of [
  { width: 1280, height: 800, label: 'a landscape tablet (1280×800)' },
  { width: 820, height: 1180, label: 'a portrait tablet (820×1180)' },
  { width: 390, height: 844, label: 'a phone (390×844), the control' },
]) {
  test.describe(vp.label, () => {
    test.use({ viewport: { width: vp.width, height: vp.height }, hasTouch: true, isMobile: true });

    test('a left-edge swipe in the mirrored chat opens the sidebar', async ({ page }) => {
      await rig.login(page);
      await rig.waitListed(page, 'data-mirror-claude');
      await page.goto(rig.origin + rig.viewPath('main'));
      await expect(page.locator('#mv-log')).toBeVisible({ timeout: 20_000 });
      await ready(page, vp.width);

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

    test('a left-edge swipe on a terminal wider than the page opens the sidebar; one that can scroll left keeps it', async ({ page }) => {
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
