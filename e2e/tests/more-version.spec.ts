import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { versionA } from '../lib/env';
import { openMore } from '../lib/nav';

// THE VERSION AT THE FOOT OF MORE (internal/ui/nav_version.go;
// docs/upgrading.md), on the shared server, in a real browser, at a phone's
// size (the slide-out drawer) and a desktop's (the rail):
//
//   1. shut, More's header carries no update dot: this server's update check
//      is off (global-setup sets DO_NOT_TRACK=1), so nothing says a newer
//      release is out;
//   2. opened, More's LAST block is the running version in plain words —
//      "muster <the build /health reports>" — shown, inside the sidebar, below
//      the account links;
//   3. nothing about being behind or up to date (no check has answered), and
//      no "Update with an agent" action;
//   4. nothing in More scrolls the sidebar sideways.
//
// The release link, "7 versions behind", its dot and the admin-only action are
// drawn from a release-numbered build and an update check's answer, which
// this suite's builds (e2e-a, …) are not: internal/ui nav_version_test.go and
// internal/api updates_test.go pin those.

async function expectTheFoot(page: Page): Promise<void> {
  const health = await (await page.request.get('/health')).json();
  expect(health.version, 'the shared server is build A').toBe(versionA);
  await expect(page.locator('#sidebar-more-summary [data-nav-update-dot]'), 'no update dot on a server whose check is off').toHaveCount(0);
  await openMore(page);
  const foot = page.locator('#sidebar-more-body > #sidebar-version');
  await expect(foot).toBeVisible();
  await expect(foot).toHaveAttribute('data-nav-version', versionA);
  await expect(foot.locator('#sidebar-version-label')).toHaveText(`muster ${versionA}`);
  // More's last block, after the account links.
  const last = await page.locator('#sidebar-more-body').evaluate((b) => (b.lastElementChild as HTMLElement | null)?.id ?? '');
  expect(last, "More's last block").toBe('sidebar-version');
  const order = await page.locator('#sidebar-more-body').evaluate((b) => {
    const prefs = b.querySelector('#sidebar-prefs');
    const foot = b.querySelector('#sidebar-version');
    return !!prefs && !!foot && !!(prefs.compareDocumentPosition(foot) & Node.DOCUMENT_POSITION_FOLLOWING);
  });
  expect(order, 'the version comes after the account links').toBe(true);
  await expect(page.locator('#sidebar-version-update'), 'no update line').toHaveCount(0);
  await expect(page.locator('#sidebar-version-current'), 'not said to be up to date: no check ran').toHaveCount(0);
  await expect(page.locator('#sidebar-version-action'), 'no update action').toHaveCount(0);
  await foot.scrollIntoViewIfNeeded();
  await expect(foot).toBeInViewport();
  const sideways = await page.locator('#sidebar').evaluate((s) => s.scrollWidth - s.clientWidth);
  expect(sideways, 'the sidebar scrolls sideways').toBeLessThanOrEqual(0);
}

test.describe('phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('More ends with the running version', async ({ page }) => {
    await page.goto('/tasks');
    await page.locator('#sidebar-open').click();
    await expect(page.locator('#sidebar-root')).toHaveAttribute('data-open', 'true');
    await expectTheFoot(page);
  });
});

test.describe('desktop', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('More ends with the running version', async ({ page }) => {
    await page.goto('/tasks');
    await expect(page.locator('#sidebar')).toBeInViewport();
    await expectTheFoot(page);
  });
});
