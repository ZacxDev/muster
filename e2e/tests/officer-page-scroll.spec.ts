import { execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, hookToken, officerPageScrollPort, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { touchDrag } from '../lib/touch';

// A TOUCH DRAG SCROLLS AN OFFICER'S PAGE, ON EVERY TAB, in a real browser
// against a real muster-server: at a phone (390×844, the Asks feed spec's
// size) and at a TABLET IN LANDSCAPE (1280×800), both touch. The suite's other
// viewports are a phone and a desktop with a mouse; this spec is where a
// tablet in landscape is measured.
//
// The officer page's tab panels (ui.TabsChosen) are each drawn as a scroller
// (overflow-y:auto, overscroll-behavior:contain: the layout for tabs in a
// fixed-height box). Here they sit in document flow — the DOCUMENT scrolls
// them — so a panel never overflows, and Chromium still treated it as a
// scroll container whose overscroll is contained: a vertical touch drag that
// began on a panel scrolled NOTHING, and whatever was past the fold stayed
// behind the pinned bar at the foot. web/css/input.css undoes both for
// [data-tabs-in-flow] > [role=tabpanel] (the Asks page had its own copy of
// that rule; asks-feed.spec.ts measured it there).
//
// Per tab (Overview, Content, Activity), with the document taller than the
// window and the panel on screen:
//   - NEGATIVE CONTROL: with the panel made a contained scroller again (the
//     rule overridden by an injected style), the same drag scrolls nothing —
//     so this harness can see the bug;
//   - the drag, begun on the panel's content (no field, link or inner
//     scroller under the finger), scrolls the document.
//
// The officer is declared through the admin API; its rows are the fixtures'
// (e2e/officerfix seed, ask, activity; e2e/pluginfix contententry), because
// the harness runs no officer instance.
//
// 🔴 At origin/main the officer page's panels carried no in-flow marker: the
// page as served was in the NEGATIVE CONTROL's state. The control is how this
// spec shows the red side, in the same run as the green one.

const origin = `http://localhost:${officerPageScrollPort}`;
const stamp = Date.now().toString(36);
let server: Running | undefined;
let bin = '';

// The fixtures, built once (a go run per row would compile each time).
const fixture = (name: string, ...args: string[]) =>
  execFileSync(path.join(bin, name), args, { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

const ASKS = 6;
const CONTENT_SETS = 8;
const ACTIVITY = 30;

const vps = [
  { name: 'phone 390×844', key: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'tablet landscape 1280×800', key: 'tablet', use: { viewport: { width: 1280, height: 800 }, hasTouch: true, isMobile: true } },
];

async function declare(id: string) {
  const r = await fetch(`${origin}/api/officers/declared`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${hookToken}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ policy: { starter_prompts: ['What are you working on?', 'What is waiting on me?', 'What did you do today?'] }, id, name: `Scroll ${id.split(':')[0].slice(-6)}`, charter: 'Draft posts for approval. Never post by any other means.',
      runtime: 'host', host: 'e2e-laptop', mode: 'shadow' }),
  });
  expect(r.status, `officer ${id} is declared: ${await r.text()}`).toBe(201);
}

async function remove(id: string) {
  await fetch(`${origin}/api/officers/declared/${encodeURIComponent(id)}`, { method: 'DELETE', headers: { Authorization: `Bearer ${hookToken}` } });
}

const scrollTop = (page: Page) => page.evaluate(() => document.scrollingElement!.scrollTop);

// startOn puts the shown panel on screen with room below to scroll, and
// returns where a drag begins on it: a point over the panel's own content,
// above the pinned bar, with no field, control, link or inner scroller under
// it (a drag there is the content's, not the page's).
async function startOn(page: Page, panelID: string) {
  return page.evaluate((id) => {
    const se = document.scrollingElement!;
    const panel = document.getElementById(id)!;
    const max = se.scrollHeight - window.innerHeight;
    const panelTop = panel.getBoundingClientRect().top + se.scrollTop;
    const top = Math.max(0, Math.min(panelTop - 120, max - 400));
    window.scrollTo({ top, behavior: 'instant' });
    const bar = document.getElementById('global-switcher');
    const bb = bar ? bar.getBoundingClientRect() : null;
    const barTop = bb && bb.height > 0 ? bb.top : window.innerHeight;
    const r = panel.getBoundingClientRect();
    const own = (el: Element) => el.closest('textarea,input,select,button,a,label,summary,[contenteditable],iframe,video');
    const scrollerBetween = (el: Element) => {
      for (let e: Element | null = el; e && e !== panel; e = e.parentElement) {
        const cs = getComputedStyle(e);
        if (/(auto|scroll)/.test(cs.overflowY) && e.scrollHeight > e.clientHeight) return true;
        if (/(auto|scroll)/.test(cs.overflowX) && e.scrollWidth > e.clientWidth) return true;
      }
      return false;
    };
    for (let y = Math.min(barTop - 24, window.innerHeight * 0.75); y > Math.max(r.top + 8, 360); y -= 12) {
      for (const fx of [0.5, 0.3, 0.7, 0.15, 0.85]) {
        const x = r.left + r.width * fx;
        const el = document.elementFromPoint(x, y);
        if (el && panel.contains(el) && !own(el) && !scrollerBetween(el)) {
          return { x, y, top: se.scrollTop, max, docH: se.scrollHeight, winH: window.innerHeight, hit: el.tagName };
        }
      }
    }
    return { x: -1, y: -1, top: se.scrollTop, max, docH: se.scrollHeight, winH: window.innerHeight, hit: '' };
  }, panelID);
}

const REBOX = `[data-tabs-in-flow] > [role="tabpanel"] { overflow-y: auto !important; overscroll-behavior: contain !important; }`;

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(240_000);
  bin = mkdtempSync(path.join(tmpdir(), 'officer-scroll-'));
  for (const name of ['officerfix', 'pluginfix']) {
    execFileSync('go', ['build', '-o', path.join(bin, name), `./e2e/${name}`], { cwd: repoRoot, stdio: 'inherit' });
  }
  server = await startServer(versionA, officerPageScrollPort, { MUSTER_PLUGINS: '1', MUSTER_FOCUS_INTERVAL: '0' });
});

test.afterAll(async () => {
  await server?.stop();
  if (bin) rmSync(bin, { recursive: true, force: true });
});

for (const vp of vps) {
  test.describe(vp.name, () => {
    test.use(vp.use);
    const id = `e2e-scroll-${vp.key}-${stamp}:main`;
    const plugin = `e2e-scroll-${vp.key}-${stamp}`;
    const contentPlugin = (i: number) => `e2e-scroll-content-${vp.key}-${i}-${stamp}`;
    // The asks this test files (officerfix ask), deleted after it: they share
    // the leg's database, and push.spec.ts taps literal ask ids (ask-71) that
    // must not exist, or its tap route lands on this test's ask instead.
    const asks: string[] = [];
    test.afterEach(async () => {
      try {
        for (const a of asks.splice(0)) fixture('pluginfix', 'rmask', '1', a);
        fixture('officerfix', 'rmplugin', '1', plugin);
        for (let i = 0; i < CONTENT_SETS; i++) fixture('pluginfix', 'rmplugin', '1', contentPlugin(i));
      } finally {
        await remove(id);
      }
    });

    test('a touch drag begun on the Overview, Content and Activity panels scrolls the page', async ({ page }) => {
      test.setTimeout(120_000);
      await declare(id);
      fixture('officerfix', 'seed', '1', id, plugin);
      for (let i = 0; i < ASKS; i++) asks.push(fixture('officerfix', 'ask', '1', id, `Which queue should it read first, item ${i + 1}?`));
      fixture('officerfix', 'activity', '1', id, String(ACTIVITY));
      for (let i = 0; i < CONTENT_SETS; i++) {
        fixture('pluginfix', 'contententry', '1', id, contentPlugin(i), 'example.social', `A planned post, number ${i + 1}, long enough to wrap on a phone.`);
      }
      await signIn(page, origin);
      await page.goto(`${origin}/officers/${encodeURIComponent(id)}`);

      for (const tab of ['overview', 'content', 'activity']) {
        const panelID = `officer-tabs-panel-${tab}`;
        await page.locator(`#officer-tabs-tab-${tab}`).click();
        await expect(page.locator(`#${panelID}`)).toBeVisible();
        // The panel is in flow: the marker on its parent, no scroller itself.
        expect(await page.locator(`#${panelID}`).evaluate((el) => {
          const cs = getComputedStyle(el);
          return { flow: el.parentElement!.hasAttribute('data-tabs-in-flow'), oy: cs.overflowY, ob: cs.overscrollBehaviorY };
        }), `${tab}: the panel's styles`).toEqual({ flow: true, oy: 'visible', ob: 'auto' });

        // NEGATIVE CONTROL: the panel a contained scroller again, as it was.
        await page.addStyleTag({ content: REBOX }).then((h) => h.evaluate((el) => (el as Element).setAttribute('data-e2e-rebox', '')));
        let at = await startOn(page, panelID);
        expect(at.docH, `${tab}: the document (${at.docH}px) is taller than the window (${at.winH}px), or the drag proves nothing`).toBeGreaterThan(at.winH + 300);
        expect(at.max - at.top, `${tab}: room left to scroll below`).toBeGreaterThanOrEqual(300);
        expect(at.x, `${tab}: a point on the panel's own content to drag from`).toBeGreaterThan(0);
        await touchDrag(page, { x: at.x, y: at.y }, { x: at.x, y: at.y - 300 }, 16);
        await page.waitForTimeout(700);
        expect(await scrollTop(page), `${tab}: NEGATIVE CONTROL — with the panel a contained scroller the drag must scroll nothing (else this test cannot see the bug)`).toBeLessThanOrEqual(at.top + 2);

        // The page as served: the same drag scrolls the document.
        await page.locator('style[data-e2e-rebox]').evaluate((el) => el.remove());
        at = await startOn(page, panelID);
        expect(at.x, `${tab}: a point on the panel's own content to drag from`).toBeGreaterThan(0);
        await touchDrag(page, { x: at.x, y: at.y }, { x: at.x, y: at.y - 300 }, 16);
        await expect
          .poll(() => scrollTop(page), { message: `${tab}: a drag begun on the panel (${at.hit} at ${Math.round(at.x)},${Math.round(at.y)}) scrolled the page from ${at.top}` })
          .toBeGreaterThan(at.top + 100);
      }
    });
  });
}
