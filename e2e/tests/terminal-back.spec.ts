import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { password, termBackPort } from '../lib/env';
import { noteFormSignIn } from '../lib/server';
import { cc, entryMatches, mirroredEntries, MirrorRig } from '../lib/mirrorhost';
import { toTerminal } from '../lib/agent-menu';

// THE TERMINAL'S BACK ARROW GOES BACK (internal/ui terminal_back.go), against a
// REAL muster-server and a REAL muster-mirror built with `-tags e2emirror`:
// one window running Claude Code (work:1, @1: it has a Rendered view) and one
// shell (shell:1, @2: it has none).
//
//   - From the Rendered view by the Chat | Terminal switch (the terminal in a
//     frame over it), Back shows the Rendered view again.
//   - From any page of this origin by a real load, Back goes back there.
//   - With nothing before it (a fresh tab, a notification), Back opens the
//     window's Rendered view; for a window with none, home leaving it.
//
// TWICE: with the Navigation API (Chromium's own), and without it — the
// referrer fallback a browser without the API takes, hidden here by an init
// script in every document and frame. Only the second can reach the script's
// "framed: do nothing" guard: in a frame, the Navigation API lists none of the
// top window's entries, so it already finds nothing to go back to.
test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

const rig = new MirrorRig(termBackPort, 'e2e-tback');
const origin = rig.origin;
const q = (session: string, win: string) => `host=${encodeURIComponent(rig.host)}&session=${session}&window=${encodeURIComponent(win)}`;
const viewOf = (win = '@1') => `/mirror/view?${q('work', win)}`;
const termOf = (session: string, win: string) => `/mirror/terminal?${q(session, win)}`;
const frameEl = (page: Page) => page.locator('iframe[data-muster-view]');
const framed = (page: Page) => page.frameLocator('iframe[data-muster-view]');
const where = (page: Page) => {
  const u = new URL(page.url());
  return `${u.pathname}?window=${u.searchParams.get('window')}`;
};
// follow navigates the page as a link on it would (location.href), so the new
// page's referrer is the old one, as a real tap leaves it (page.goto sends
// none: a typed address).
async function follow(page: Page, path: string): Promise<void> {
  await Promise.all([page.waitForURL((u) => u.pathname + u.search === path), page.evaluate((u) => { location.href = u; }, path)]);
}
// entries is the tab's history length: a step BACK keeps it, a navigation to
// the href would add one.
const entries = (page: Page) => page.evaluate(() => history.length);

test.beforeAll(async () => {
  test.setTimeout(180_000);
  await rig.start();
  const tr = rig.transcript(cc.prompt('the prompt of the claude window') + cc.reply('Answered.'), 'one');
  const now = Math.floor(Date.now() / 1000);
  const windows = rig.transcript([`work|@1|1|1|claude|${now - 60}|${tr}`, `shell|@2|1|1|zsh|${now - 120}|`].join('\n') + '\n', 'windows');
  await rig.startHost({ MUSTER_MIRROR_INTERACTIVE: '1', MUSTER_MIRROR_E2E_WINDOWS_FILE: windows, MUSTER_MIRROR_E2E_REFRESH: '300ms' });
});

test.afterAll(async () => {
  await rig.stopHost();
  await rig.stop();
});

async function ready(page: Page): Promise<void> {
  await rig.login(page);
  await expect.poll(() => rig.log.includes('connected to '), { message: `the host connected (log:\n${rig.log})`, timeout: 20_000 }).toBe(true);
  await expect
    .poll(async () => mirroredEntries(await (await page.request.get(origin + '/ui/nav/agents')).text()).filter((e) => e.state === 'online' && entryMatches(e.markup, 'data-mirror-claude')).length, {
      message: `the claude window is listed as Claude Code (muster-mirror log:\n${rig.log})`,
      timeout: 20_000,
    })
    .toBe(1);
}

async function openRendered(page: Page): Promise<void> {
  await page.goto(origin + viewOf());
  await expect(page.locator('#mv-log [data-bubble="user"]')).toContainText('the prompt of the claude window');
}

for (const mode of ['navigation API', 'referrer fallback'] as const) {
  test.describe(mode, () => {
    test.beforeEach(async ({ context }) => {
      if (mode === 'referrer fallback') {
        await context.addInitScript(() => Object.defineProperty(window, 'navigation', { value: undefined, configurable: true }));
      }
    });

    // Which path ran: the API is there, or it is not.
    async function apiIs(page: Page): Promise<void> {
      expect(await page.evaluate(() => typeof (window as unknown as { navigation?: unknown }).navigation === 'object'), `control: ${mode}`).toBe(mode === 'navigation API');
    }

    test('Rendered view → Terminal by the switch → Back: the Rendered view, as it was', async ({ page }) => {
      await ready(page);
      await openRendered(page);
      await apiIs(page);
      await toTerminal(page);
      await expect(frameEl(page)).toBeVisible();
      await expect(framed(page).locator('#term-status')).toHaveText(/Connected/);
      expect(where(page)).toBe('/mirror/terminal?window=@1');
      // A marker on the page under the frame: still there after Back means it
      // was SHOWN again, not loaded again.
      await page.evaluate(() => ((window as unknown as { __underFrame: number }).__underFrame = 1));
      await framed(page).locator('#term-back').click();
      await expect.poll(() => where(page)).toBe('/mirror/view?window=@1');
      await expect(frameEl(page)).toBeHidden();
      await expect(page.locator('#mv-log [data-bubble="user"]')).toBeVisible();
      await expect(page.locator('#mv-status')).toHaveText('Live');
      expect(await page.evaluate(() => (window as unknown as { __underFrame?: number }).__underFrame), 'the Rendered view was shown, not reloaded').toBe(1);
      await expect(framed(page).locator('#term-back')).toHaveAttribute('aria-label', 'Back to the chat');
    });

    test('a page of this origin → Terminal by a real load → Back: that page again, a step back through history', async ({ page }) => {
      await ready(page);
      // From the Rendered view.
      await openRendered(page);
      await apiIs(page);
      await follow(page, termOf('work', '@1'));
      await expect(page.locator('#term-status')).toHaveText(/Connected/);
      const n = await entries(page);
      await page.locator('#term-back').click();
      await expect.poll(() => where(page)).toBe('/mirror/view?window=@1');
      await expect(page.locator('#mv-log [data-bubble="user"]')).toContainText('the prompt of the claude window');
      expect(await entries(page), 'it went BACK, not to a new entry').toBe(n);
      // From another page: the board.
      await page.goto(origin + '/tasks');
      await follow(page, termOf('work', '@1'));
      await expect(page.locator('#term-status')).toHaveText(/Connected/);
      const m = await entries(page);
      await page.locator('#term-back').click();
      await expect.poll(() => new URL(page.url()).pathname).toBe('/tasks');
      expect(await entries(page)).toBe(m);
    });

    // A signed-out reader opening a terminal link signs in first: the tab's
    // history is [/login?next=…, the terminal]. The sign-in page is not where
    // they were, so Back opens the window's Rendered view. REGRESSION TEST
    // (round-1 audit F1): Back went to /login, which signed in again into the
    // terminal (or showed its form from the back/forward cache).
    test('a terminal reached through a sign-in: Back opens its Rendered view, never the sign-in page', async ({ page, browser }) => {
      await ready(page);
      const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });
      if (mode === 'referrer fallback') {
        await ctx.addInitScript(() => Object.defineProperty(window, 'navigation', { value: undefined, configurable: true }));
      }
      const p = await ctx.newPage();
      await p.goto(origin + termOf('work', '@1'));
      await expect.poll(() => new URL(p.url()).pathname, 'signed out: the link asks for a sign-in').toBe('/login');
      await p.fill('#muster-password', password);
      await Promise.all([p.waitForURL((u) => u.pathname === '/mirror/terminal'), p.click('button[type=submit]')]);
      noteFormSignIn(origin);
      await expect(p.locator('#term-status')).toHaveText(/Connected/);
      await apiIs(p);
      // Control: the sign-in page IS the entry before (what Back used to take).
      const before = await p.evaluate(() => {
        const nav = (window as unknown as { navigation?: { entries(): { url: string | null }[]; currentEntry: { index: number } } }).navigation;
        if (nav) return new URL(nav.entries()[nav.currentEntry.index - 1].url!).pathname;
        return document.referrer ? new URL(document.referrer).pathname : '(none)';
      });
      expect(before, 'control: the entry before the terminal is the sign-in page').toBe('/login');
      await p.locator('#term-back').click();
      await expect.poll(() => where(p)).toBe('/mirror/view?window=@1');
      await expect(p.locator('#mv-log [data-bubble="user"]')).toContainText('the prompt of the claude window');
      await ctx.close();
    });

    test('a terminal opened with nothing before it: Back opens its Rendered view; a window with none goes home, leaving it', async ({ page }) => {
      await ready(page);
      // A new tab: nothing of this origin's before it (as from a
      // notification, or the app).
      const tab = await page.context().newPage();
      await tab.goto(origin + termOf('work', '@1'));
      await expect(tab.locator('#term-status')).toHaveText(/Connected/);
      await apiIs(tab);
      await tab.locator('#term-back').click();
      await expect.poll(() => where(tab)).toBe('/mirror/view?window=@1');
      await expect(tab.locator('#mv-log [data-bubble="user"]')).toContainText('the prompt of the claude window');
      await tab.close();

      // The shell window has no Rendered view: home, leaving it.
      const shell = await page.context().newPage();
      await shell.goto(origin + termOf('shell', '@2'));
      await expect(shell.locator('#term-status')).toHaveText(/Connected/);
      const back = shell.locator('#term-back');
      await expect(back).toHaveAttribute('aria-label', 'Back to home');
      await expect(back).toHaveAttribute('href', `/?${new URLSearchParams({ leave_host: rig.host, leave_session: 'shell', leave_window: '@2' })}`);
      // Control: bare home is this window (it was just opened).
      const bare = await shell.request.get(origin + '/', { maxRedirects: 0 });
      expect(new URL(bare.headers()['location'], origin).searchParams.get('session'), 'control: bare home is the shell window').toBe('shell');
      await Promise.all([shell.waitForURL((u) => u.pathname !== '/mirror/terminal'), back.click()]);
      expect(new URL(shell.url()).searchParams.get('session'), `home left the shell window out (${shell.url()})`).not.toBe('shell');
    });
  });
}
