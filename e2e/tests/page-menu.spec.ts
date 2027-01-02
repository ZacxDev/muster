import { execFileSync } from 'node:child_process';
import type { Browser, BrowserContext, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { openSidebarTab } from '../lib/nav';
import { dsn, pageMenuConnectPort, pageMenuPort, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE MENU BUTTON OF A PAGE'S OWN VIEW (internal/pages shell_menu.go,
// internal/ui nav_frame.go; docs/pages.md "The owner's view") and THE PAGES
// LIST AT FULL WIDTH, in a real browser on a phone and a desktop:
//
//   - reading a page loads no sidebar; the first tap does, over the page, and
//     focus moves into it; the page behind is out of reach;
//   - the ✕, the backdrop and Escape (with the keyboard in the sidebar) close
//     it, focus comes back to the button, and a tap opens it again without a
//     second load;
//   - a link in it, and its search, move the top window;
//   - one that cannot load leaves the page usable and says so;
//   - the page's own sandboxed script can neither read it, move it, frame it
//     nor open it by a message;
//   - a link's viewer and the view in a session's panel have no such button;
//   - the list's rows take the whole width, and nothing is stranded.
//
// Every value below is an obvious fake. NEW FEATURE: red at the base.

const origin = `http://localhost:${pageMenuPort}`;
const KEY = Buffer.alloc(32, 0x5a).toString('base64');
const NAV = '/ui/nav/frame';
let server: Running | undefined;
let seeded: { plan: number; long: number; token: string };

const fix = (cmd: 'seed' | 'clear') =>
  execFileSync('go', ['run', './e2e/pagesfix', cmd, '1'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY },
  }).toString();

const sizes = [
  { name: 'phone', viewport: { width: 390, height: 844 }, touch: true },
  { name: 'desktop', viewport: { width: 1280, height: 800 }, touch: false },
];
type Size = (typeof sizes)[number];

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, pageMenuPort, {
    MUSTER_PAGES: '1',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
    MUSTER_CONNECT_PORT: String(pageMenuConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${pageMenuConnectPort}`,
  });
  seeded = JSON.parse(fix('seed'));
});

test.afterAll(async () => {
  try {
    if (server) fix('clear');
  } finally {
    await server?.stop();
  }
});

async function open(browser: Browser, s: Size): Promise<[BrowserContext, Page, string[]]> {
  const ctx = await browser.newContext({ viewport: s.viewport, baseURL: origin, hasTouch: s.touch, isMobile: s.touch });
  const page = await ctx.newPage();
  await signIn(page, origin);
  // Off the screen sign-in lands on: it has an event stream of its own,
  // which on a slow machine opens only now, and is not the menu's.
  await page.goto('about:blank');
  const asked: string[] = [];
  page.on('request', (r) => asked.push(new URL(r.url()).pathname));
  await page.goto(`/pages/${seeded.long}/view`);
  await expect(page.frameLocator('iframe#page').locator('main')).toContainText('The first version.');
  return [ctx, page, asked];
}

const button = (p: Page) => p.locator('[data-page-menu]');
const layer = (p: Page) => p.locator('iframe[data-page-menu-frame]');
const nav = (p: Page) => p.frameLocator('iframe[data-page-menu-frame]');
const tap = (p: Page, s: Size) => (s.touch ? button(p).tap() : button(p).click());

async function shown(p: Page) {
  await expect(layer(p)).toBeVisible();
  await expect(button(p)).toHaveAttribute('aria-expanded', 'true');
  await expect(nav(p).locator('#sidebar')).toBeInViewport();
  // Focus is inside the sidebar, and the page behind is inert.
  await expect.poll(() => nav(p).locator('#sidebar').evaluate((e) => e.contains(document.activeElement))).toBe(true);
  expect(await p.evaluate(() => document.activeElement?.hasAttribute('data-page-menu-frame'))).toBe(true);
  expect(await p.locator('iframe#page').evaluate((e) => (e as HTMLElement).inert), 'the page behind is reachable').toBe(true);
}
async function shut(p: Page) {
  await expect(layer(p)).toBeHidden();
  await expect(button(p)).toHaveAttribute('aria-expanded', 'false');
  await expect(button(p)).toBeFocused();
  expect(await p.evaluate(() => document.querySelectorAll('[inert]:not([data-page-menu-frame])').length), 'something is still inert').toBe(0);
}

for (const s of sizes) {
  test(`the menu opens over the page and closes three ways (${s.name})`, async ({ browser }) => {
    const [ctx, page, asked] = await open(browser, s);
    try {
      expect(asked.filter((p) => p.startsWith('/ui/nav')), 'reading a page loaded the sidebar').toEqual([]);
      const first = await page.locator('header[data-page-brand] > *').first().getAttribute('data-page-menu');
      expect(first, 'the menu is not first in the header').not.toBeNull();
      const target = await button(page).evaluate((e) => [parseFloat(getComputedStyle(e, '::after').width), parseFloat(getComputedStyle(e, '::after').height)]);
      expect(Math.min(...target), 'the tap target').toBeGreaterThanOrEqual(44);

      await tap(page, s);
      await shown(page);
      await expect(nav(page).locator('#sidebar [aria-current="page"]')).toHaveAttribute('href', '/pages');
      await page.keyboard.press('Escape');
      await shut(page);

      await tap(page, s);
      await shown(page);
      await page.mouse.click(s.viewport.width - 15, 400);
      await shut(page);

      await tap(page, s);
      await shown(page);
      await nav(page).locator('#sidebar-close').click();
      await shut(page);
      expect(asked.filter((p) => p === NAV).length, 'opening it again loaded it again').toBe(1);
      expect(asked.filter((p) => p === '/events'), 'the menu opened an event stream').toEqual([]);
    } finally {
      await ctx.close();
    }
  });

  test(`a link and the search in the menu move the top window (${s.name})`, async ({ browser }) => {
    const [ctx, page] = await open(browser, s);
    try {
      await tap(page, s);
      await shown(page);
      await openSidebarTab(nav(page), 'pages');
      await Promise.all([page.waitForURL(origin + '/pages'), nav(page).locator('#sidebar-pages').click()]);
      await expect(page.locator('[data-testid="pages-page"]')).toBeVisible();

      await page.goto(`/pages/${seeded.long}/view`);
      await tap(page, s);
      await shown(page);
      await nav(page).locator('#sidebar button[aria-label*="earch"]').first().click();
      await page.keyboard.type('Quarter plan');
      await expect(nav(page).locator('[role="option"][data-type="page"]').first()).toContainText('Quarter plan');
      await Promise.all([page.waitForURL(`${origin}/pages/${seeded.plan}`), nav(page).locator('[role="option"][data-type="page"]').first().click()]);
      expect(page.frames().length, 'the page opened inside the layer').toBe(1);
    } finally {
      await ctx.close();
    }
  });

  test(`a menu that cannot load leaves the page usable (${s.name})`, async ({ browser }) => {
    const [ctx, page] = await open(browser, s);
    try {
      await page.route('**' + NAV, (r) => r.abort());
      await tap(page, s);
      await expect(page.locator('[data-page-toast]')).toHaveText('The menu could not be opened. Reload this page and try again.');
      await expect(layer(page)).toHaveCount(0);
      await expect(button(page)).toBeFocused();
      await page.frameLocator('iframe#page').locator('input').first().fill('still here');
      await page.unroute('**' + NAV);
      await tap(page, s);
      await shown(page);
    } finally {
      await ctx.close();
    }
  });
}

test('the menu shuts the header\'s popovers, and the header stays while it is open', async ({ browser }) => {
  const [ctx, page] = await open(browser, sizes[1]);
  try {
    const header = page.locator('header[data-page-brand]');
    const content = page.frameLocator('iframe#page').locator('body');
    await page.locator('[data-version-chip]').click();
    await expect(page.locator('#page-versions')).toBeVisible();
    await button(page).focus();
    await page.keyboard.press('Enter');
    await shown(page);
    await expect(page.locator('#page-versions')).toBeHidden();
    const scrollTo = (y: number) => content.evaluate((b, to) => {
      if (!document.getElementById('tall')) b.insertAdjacentHTML('beforeend', '<div id="tall" style="height:5000px"></div>');
      window.scrollTo(0, to);
    }, y);
    await scrollTo(900);
    await page.waitForTimeout(400);
    await expect(header).not.toHaveAttribute('data-hidden');
    await page.keyboard.press('Escape');
    await shut(page);
    await scrollTo(2000);
    await expect(header, 'CONTROL: the same scroll hides it once the menu is shut').toHaveAttribute('data-hidden', '');
  } finally {
    await ctx.close();
  }
});

test("the page's own script cannot reach the menu", async ({ browser }) => {
  const [ctx, page] = await open(browser, sizes[1]);
  try {
    const attack = () =>
      page.frameLocator('iframe#page').locator('body').evaluate(async (body, src) => {
        const got: string[] = [];
        const probe = (what: string, f: () => unknown) => {
          try {
            if (f()) got.push(what);
          } catch {
            /* refused */
          }
        };
        for (let i = 0; i < window.parent.frames.length; i++) {
          const w = window.parent.frames[i];
          if (w === window) continue;
          probe('read', () => w.document.body);
          probe('address', () => w.location.href);
          probe('move', () => ((w.location.href = 'about:blank'), false));
          w.postMessage({ muster: 1, op: 'menu', open: true }, '*');
          w.postMessage('sidebar-open', '*');
        }
        window.parent.postMessage({ muster: 1, op: 'menu', open: true }, '*');
        probe('popup', () => window.open(src));
        const f = document.createElement('iframe');
        f.src = src;
        body.appendChild(f);
        await new Promise((r) => setTimeout(r, 500));
        return { got, others: window.parent.frames.length - 1 };
      }, origin + NAV);
    expect(await attack(), 'before it is opened').toEqual({ got: [], others: 0 });
    await expect(layer(page), 'a message opened the menu').toHaveCount(0);
    await tap(page, sizes[1]);
    await shown(page);
    expect(await attack(), 'while it is open').toEqual({ got: [], others: 1 });
    await shown(page);
    await page.keyboard.press('Escape');
    await shut(page);
    await attack();
    await shut(page);
    // The one it framed itself drew no sidebar.
    const framed = page.frames().filter((f) => f.parentFrame() === page.frames().find((x) => x.url().includes('/content')));
    expect(framed.length, 'CONTROL: it did add its frames').toBeGreaterThan(0);
    for (const f of framed) expect(await f.locator('#sidebar-root').count(), 'the page framed the sidebar').toBe(0);
  } finally {
    await ctx.close();
  }
});

test("a link's viewer and a session's panel have no menu", async ({ browser }) => {
  const [ctx, page] = await open(browser, sizes[0]);
  try {
    await expect(button(page), 'CONTROL').toBeVisible();
    for (const url of [`${origin}/s/${seeded.token}`, `/pages/${seeded.long}/view?embed=1`]) {
      await page.goto(url);
      await expect(page.locator('header[data-page-brand] [data-page-title]')).toBeVisible();
      await expect(button(page)).toHaveCount(0);
      expect(await page.content()).not.toContain('/ui/nav');
    }
  } finally {
    await ctx.close();
  }
});

for (const [width, columns] of [[390, 1], [768, 1], [1280, 2], [1920, 3], [2560, 4]]) {
  test(`the Pages list fills the width at ${width}px`, async ({ browser }) => {
    const ctx = await browser.newContext({ viewport: { width, height: 900 }, baseURL: origin });
    try {
      const page = await ctx.newPage();
      await signIn(page, origin);
      await page.goto('/pages');
      await expect(page.locator('[data-testid="pages"] > li').first()).toBeVisible();
      const m = await page.evaluate(() => {
        const box = (s: string) => document.querySelector(s)!.getBoundingClientRect();
        const rows = Array.from(document.querySelectorAll('[data-testid="pages"] > li')).map((e) => e.getBoundingClientRect());
        const list = box('[data-testid="pages"]');
        return {
          left: list.left, right: window.innerWidth - list.right,
          rail: window.innerWidth >= 1024 ? 288 : 0,
          columns: rows.filter((r) => Math.abs(r.top - rows[0].top) < 2).length,
          widest: Math.max(...rows.map((r) => r.width)),
          over: document.documentElement.scrollWidth - window.innerWidth,
          search: box('[data-pages-search-input]').right, waiting: box('[data-pages-waiting]').left,
          under: box('[data-pages-waiting]').top >= box('[data-pages-search-input]').bottom,
        };
      });
      expect(m.left - m.rail, 'the gutter at the left').toBeLessThanOrEqual(16);
      expect(m.right, 'the list stops short of the right edge').toBeLessThanOrEqual(16);
      expect(m.columns).toBe(columns);
      expect(m.widest, "a row's ⋯ is far from its title").toBeLessThanOrEqual(740);
      expect(m.over, 'the list scrolls sideways').toBeLessThanOrEqual(0);
      if (!m.under) expect(m.waiting - m.search, 'the filter is stranded from the search').toBeLessThanOrEqual(24);
    } finally {
      await ctx.close();
    }
  });
}
