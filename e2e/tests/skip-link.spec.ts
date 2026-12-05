import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { skipLinkPort, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { signIn } from '../lib/signin';

// SKIP TO CONTENT (internal/ui/skip_link.go), by keyboard, in a real browser:
// on a page with the sidebar the FIRST Tab reaches "Skip to content" — hidden
// until then, shown once focused, 44px tall — and Enter follows its fragment
// (#main-content, the page's <main>, focusable by tabindex="-1"; no script),
// so the next Tab is the page's own first control, not the menu. On a phone's size and a desktop's (where the sidebar is a rail).
//
// 🔴 REGRESSION TEST: on the base branch the first Tab landed in the menu.

const origin = `http://localhost:${skipLinkPort}`;
let server: Running | undefined;

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  server = await startServer(versionA, skipLinkPort);
});

test.afterAll(async () => {
  await server?.stop();
});

// focused is the id of the element that has focus, and whether it is inside
// the document's <main>.
const focused = (page: Page) =>
  page.evaluate(() => {
    const el = document.activeElement as HTMLElement | null;
    return { id: el?.id ?? '', tag: el?.tagName ?? '', inMain: !!el?.closest('main') };
  });

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 } } },
]) {
  test.describe(vp.name, () => {
    test.use(vp.use);

    for (const path of ['/account', '/tasks']) {
      test(`the first Tab on ${path} is Skip to content, and Enter moves into the page`, async ({ page }) => {
        await signIn(page, origin);
        await page.goto(origin + path);
        const link = page.locator('#skip-to-content');
        await expect(link).toHaveCount(1);
        // Hidden until it has focus (sr-only: a 1px box).
        const before = (await link.boundingBox())!;
        expect(before.height, 'the link is visually hidden before focus').toBeLessThanOrEqual(1);

        await page.keyboard.press('Tab');
        expect((await focused(page)).id, 'the first Tab').toBe('skip-to-content');
        await expect(link).toBeVisible();
        await expect(link).toHaveText('Skip to content');
        const shown = (await link.boundingBox())!;
        expect(shown.height, 'a 44px target once shown').toBeGreaterThanOrEqual(44);
        await expect(link).toBeInViewport();

        await expect(link).toHaveAttribute('href', '#main-content');
        await page.keyboard.press('Enter');
        await expect.poll(async () => (await focused(page)).id, { message: 'Enter moves focus to #main-content' }).toBe('main-content');
        expect((await focused(page)).tag, '#main-content is the <main> here').toBe('MAIN');
        // The next Tab is inside the page, not the menu.
        await page.keyboard.press('Tab');
        const next = await focused(page);
        expect(next.inMain, `the Tab after skipping reaches <${next.tag} id="${next.id}"> outside <main>`).toBe(true);
      });
    }
  });
}
