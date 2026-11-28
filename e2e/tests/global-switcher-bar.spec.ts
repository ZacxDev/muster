import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';

// THE GLOBAL SWITCHER BAR (internal/ui/switcher_global.go), in a real browser
// on the shared server: the session switcher's bar — the recent sessions and
// the search — on EVERY sidebar page, not only a session's (operator ask: "I
// want that to show on every page … like a global thing"). Pinned to the
// window's foot, the page's content padded clear of it:
//
//   1. on the Asks, Officers and Pages pages (a desktop, 1280×800, fine
//      pointer) the bar is on screen, beside the rail; a Recent pill opens its
//      session; its magnifier opens the command palette; on Asks and Officers
//      "/" opens it too — but not while typing in a text field (the Pages list
//      keeps "/" for its own search box);
//   2. on a phone (390×844, touch) the bar covers none of the page: scrolled
//      to the bottom, every element of the page's content ends at or above the
//      bar's top — on the Asks page and on the Tasks shell, whose FABs stand on
//      the bar — and its view button opens the dock.
//
// 🔴 REGRESSION TESTS: at the base (a6e3ec15) none of these pages draws the
// bar at all (#session-switcher is absent off a session page).

const VISITED = 'docs-sweeper';
const PAGES = ['/attention', '/officers', '/pages'];

const bar = (page: Page) => page.locator('#global-switcher #session-switcher');
const palette = (page: Page) => page.locator('#switcher-search');

// visit opens a seeded agent's page, so it leads the viewer's Recent view.
async function visit(page: Page, name: string) {
  await page.goto('/agents/' + name);
  await page.waitForURL((u) => u.pathname === '/agents/' + name && u.searchParams.has('session'));
}

// showRecent clears the viewer's stored view, so the bar shows Recent.
async function showRecent(page: Page) {
  await page.evaluate(() => { try { localStorage.removeItem('muster.switcher.view'); } catch (e) {} });
}

test.describe('desktop', () => {
  test.use({ viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false });

  test('the bar is on every sidebar page: a Recent pill opens its session, the search and "/" open the palette, "/" in a field does not', async ({ page }) => {
    await visit(page, VISITED);
    await showRecent(page);
    for (const path of PAGES) {
      await page.goto(path);
      await expect(bar(page), `${path} draws the global bar`).toBeVisible();
      await expect(page.locator('#session-switcher'), `${path}: one bar`).toHaveCount(1);
      // Beside the rail (lg:left-72, 288px), at the window's foot.
      const box = (await bar(page).boundingBox())!;
      expect(box.x, `${path}: the bar starts at the rail's edge`).toBeGreaterThanOrEqual(287);
      expect(Math.round(box.y + box.height), `${path}: the bar is at the window's foot`).toBe(800);
      const pill = bar(page).locator(`[data-switcher-list="recent"] a[data-switcher-entry][href^="/agents/${VISITED}"]`);
      await expect(pill, `${path}: the visited agent is in Recent`).toBeVisible();

      // The magnifier opens the palette; Escape closes it.
      await bar(page).locator('#switcher-search-open').click();
      await expect(palette(page)).toBeVisible();
      await page.keyboard.press('Escape');
      await expect(palette(page)).toBeHidden();

      // The Pages list takes "/" for its own search box (ui/page_search.go),
      // so "/" is checked on the other two.
      if (path === '/pages') continue;

      // "/" with focus on the page opens it.
      await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
      await page.keyboard.press('/');
      await expect(palette(page), `${path}: "/" opens the palette`).toBeVisible();
      await page.keyboard.press('Escape');
      await expect(palette(page)).toBeHidden();

      // "/" typed into a text field is the field's, not the palette's. The
      // field is the page's own when it has one; otherwise one is added to
      // the page's content (the guard is about where focus is, not which
      // field it is).
      const field = page.locator('main input[type="search"], main input[type="text"], main textarea').first();
      let target = field;
      if (!(await field.isVisible().catch(() => false))) {
        await page.evaluate(() => {
          const i = document.createElement('input');
          i.type = 'text';
          i.id = 'e2e-global-bar-field';
          document.querySelector('main')!.prepend(i);
        });
        target = page.locator('#e2e-global-bar-field');
      }
      await target.click();
      await page.keyboard.type('a/b');
      await expect(target).toHaveValue(/a\/b$/);
      await expect(palette(page), `${path}: "/" in a field does not open the palette`).toBeHidden();
    }

    // The sidebar's agent list comes from the SAME build as the bar: its rows
    // are in the page, and the rail asks /ui/nav/agents for nothing on load.
    const listLoads: string[] = [];
    page.on('request', (r) => { if (new URL(r.url()).pathname === '/ui/nav/agents') listLoads.push(r.url()); });
    await page.goto('/officers');
    await expect(page.locator('#sidebar-agents-list a[data-nav-agent]').first(), 'the rail shows its rows').toBeVisible();
    await page.waitForLoadState('networkidle');
    await page.waitForTimeout(500);
    expect(listLoads, 'no load of the sidebar list on /officers').toEqual([]);

    // A Recent pill is a real load of its session, from the Asks page.
    await page.goto('/attention');
    await bar(page).locator(`[data-switcher-list="recent"] a[href^="/agents/${VISITED}"]`).click();
    await page.waitForURL((u) => u.pathname === '/agents/' + VISITED);
    // There, the session page's own bar (above its composer), not the global one.
    await expect(page.locator('#session-switcher')).toHaveCount(1);
    await expect(page.locator('#global-switcher')).toHaveCount(0);
  });
});

test.describe('phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  // contentClear scrolls the page to its bottom and reads the lowest bottom
  // edge of the content column's blocks (its children: a block's own scroller
  // may clip what is inside it), against the bar's top.
  async function contentClear(page: Page, content: string) {
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    await page.waitForTimeout(100);
    return page.evaluate((sel) => {
      const b = document.getElementById('session-switcher')!.getBoundingClientRect();
      let low = 0, n = 0, last = '';
      for (const el of Array.from(document.querySelectorAll(sel + ' > *'))) {
        const r = el.getBoundingClientRect();
        if (r.width === 0 || r.height === 0 || getComputedStyle(el).position === 'fixed') continue;
        n++;
        if (r.bottom > low) { low = r.bottom; last = el.tagName + (el.id ? '#' + el.id : ''); }
      }
      return { barTop: b.top, low, n, last };
    }, content);
  }

  test('the bar covers none of the page and its view button opens the dock', async ({ page }) => {
    await visit(page, VISITED);
    await page.goto('/attention');
    await expect(bar(page)).toBeVisible();
    // Spanning the phone's width, at its foot.
    const box = (await bar(page).boundingBox())!;
    expect(box.x).toBe(0);
    expect(Math.round(box.width)).toBe(390);
    expect(Math.round(box.y + box.height)).toBe(844);

    const asks = await contentClear(page, 'main[data-nav-document]');
    expect(asks.n, 'positive control: the Asks content has elements to measure').toBeGreaterThan(0);
    expect(asks.low, `the Asks page's last content (${asks.last}) ends above the bar`).toBeLessThanOrEqual(asks.barTop + 0.5);

    // The Tasks shell: its content and its FABs stand clear of the bar.
    await page.goto('/tasks');
    await expect(bar(page)).toBeVisible();
    const tasks = await contentClear(page, 'main');
    expect(tasks.n, 'positive control: the board has elements to measure').toBeGreaterThan(0);
    expect(tasks.low, `the board's last content (${tasks.last}) ends above the bar`).toBeLessThanOrEqual(tasks.barTop + 0.5);
    for (const fab of ['#fab-tasks', '#notif-fab']) {
      const f = (await page.locator(fab).boundingBox())!;
      expect(f.y + f.height, `${fab} stands on the bar`).toBeLessThanOrEqual(tasks.barTop + 0.5);
    }

    // The view button is the dock's handle in the touch layout.
    await page.goto('/attention');
    await bar(page).locator('#switcher-toggle').tap();
    await expect(page.locator('#switcher-dock'), 'the dock opens').toHaveJSProperty('open', true);
    await expect(page.locator(`#switcher-dock a[href^="/agents/${VISITED}"]`).first(), 'the dock lists the visited agent').toBeVisible();
  });
});
