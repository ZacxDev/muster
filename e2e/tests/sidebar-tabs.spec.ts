import { execFileSync } from 'node:child_process';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { dsn, hookToken, repoRoot, sidebarTabsConnectPort, sidebarTabsPort, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { signIn } from '../lib/signin';
import { openSidebarTab } from '../lib/nav';
import { touchDrag } from '../lib/touch';

// THE SIDEBAR'S TABS (internal/ui/nav_tabs.go), in a real browser against its
// own server — the attention queue served, and one officer declared, so all
// three tabs are drawn: Agents, Officers, Asks.
//
//   1. each tab shows its own list, and only that one; the Asks list is not
//      read until its tab is first shown;
//   2. the arrow keys, Home and End move between the tabs (the tabs
//      component's keyboard contract);
//   3. the chosen tab survives a reload; a remembered tab that is no longer
//      drawn (its officer removed) falls back to Agents;
//   4. an ask's row opens that ask's page, and an ask that opens brings the
//      Asks tab's count up;
//   5. on a phone: a sideways swipe on the lists moves to the next or previous
//      tab, a vertical drag does not, and the drawer's close swipe still
//      closes it — from the tab bar, and from the lists on the last tab
//      (components.go's precedence).
//
// NEW FEATURE: at the base the sidebar has no tabs at all, so every test here
// is red there.

const stamp = Date.now().toString(36);
const origin = `http://localhost:${sidebarTabsPort}`;
const OFFICER = `e2e-tabs-officer-${stamp}:main`;
const ASKER = `e2e-tabs-asker-${stamp}`;
const QUESTION = 'Which changelog heading should the release use?';
const LATER = 'Should the docs page say beta or preview?';
let server: Running | undefined;
const askIds: string[] = [];

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

async function declare(): Promise<void> {
  const r = await fetch(`${origin}/api/officers/declared`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${hookToken}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ policy: { starter_prompts: ['What are you working on?', 'What is waiting on me?', 'What did you do today?'] }, id: OFFICER, name: 'E2E tabs officer', charter: 'Summarise the queue. Never post anything.', runtime: 'pod', mode: 'shadow' }),
  });
  expect(r.status, `the officer is declared: ${await r.text()}`).toBe(201);
}
async function undeclare(): Promise<void> {
  await fetch(`${origin}/api/officers/declared/${encodeURIComponent(OFFICER)}`, { method: 'DELETE', headers: { Authorization: `Bearer ${hookToken}` } });
}

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(150_000);
  server = await startServer(versionA, sidebarTabsPort, {
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-sidebar-tabs',
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x5d).toString('base64'),
    MUSTER_CONNECT_PORT: String(sidebarTabsConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${sidebarTabsConnectPort}`,
  });
  await declare();
  fix('agent', '1', ASKER, `e2e-tabs-asker-token-not-a-real-one-${stamp}`);
  askIds.push(fix('ask', '1', ASKER, QUESTION));
});

test.afterAll(async () => {
  for (const id of askIds) fix('rmask', '1', id);
  fix('rmagent', '1', ASKER);
  if (server) await undeclare();
  await server?.stop();
});

const tab = (page: Page, key: string) => page.locator(`#sidebar-tabs-tab-${key}`);

// asksReads records every GET of the Asks tab's list from now on.
function asksReads(page: Page): string[] {
  const seen: string[] = [];
  page.on('request', (r) => {
    if (new URL(r.url()).pathname === '/ui/nav/asks') seen.push(r.url());
  });
  return seen;
}

// expectBarFits: the tab bar is at most width px wide, nothing in it runs past
// its box (no sideways overflow), and every tab is at least 44px tall.
async function expectBarFits(page: Page, width: number) {
  const m = await page.locator('#sidebar-tabbar').evaluate((bar) => ({
    w: Math.round(bar.getBoundingClientRect().width),
    over: bar.scrollWidth - bar.clientWidth,
    listOver: (bar.firstElementChild as HTMLElement).scrollWidth - (bar.firstElementChild as HTMLElement).clientWidth,
    short: [...bar.querySelectorAll('[role="tab"]')].map((t) => Math.round(t.getBoundingClientRect().height)).filter((h) => h < 44),
  }));
  expect(m.w, `the tab bar is ${m.w}px wide`).toBeLessThanOrEqual(width);
  expect(m.over, 'the tab bar scrolls sideways').toBeLessThanOrEqual(0);
  expect(m.listOver, 'the tabs run past the bar').toBeLessThanOrEqual(0);
  expect(m.short, 'tabs under 44px tall').toEqual([]);
}

// expectShown: key's tab is the selected one, its panel shown and every
// other panel hidden.
async function expectShown(page: Page, key: string) {
  for (const k of ['agents', 'officers', 'asks']) {
    await expect(tab(page, k)).toHaveAttribute('aria-selected', k === key ? 'true' : 'false');
    await expect(tab(page, k)).toHaveAttribute('tabindex', k === key ? '0' : '-1');
    if (k === key) await expect(page.locator(`#sidebar-tabs-panel-${k}`)).toBeVisible();
    else await expect(page.locator(`#sidebar-tabs-panel-${k}`)).toBeHidden();
  }
}

test.describe.serial('the sidebar tabs', () => {
  test('desktop: each tab shows its list; the Asks list is read only once shown; the arrow keys move between tabs; the choice survives a reload', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await signIn(page, origin);
    const reads = asksReads(page);
    await page.goto(`${origin}/tasks`);
    await expect(page.locator('#sidebar-tabs')).toHaveAttribute('role', 'tablist');
    await expect(page.locator('#sidebar-tabs [role="tab"]')).toHaveText([/^Agents/, /^Officers/, /^Asks/]);
    await expectShown(page, 'agents');
    await expect(page.locator(`#sidebar-agents-list a[data-nav-agent][href^="/agents/${ASKER}"]`)).toBeVisible();
    // The asker's open ask waits on the operator: the Agents tab counts it.
    await expect.poll(async () => Number(await page.locator('#sidebar-tab-count-agents').getAttribute('data-count'))).toBeGreaterThanOrEqual(1);
    await expect(page.locator('#sidebar-tab-count-agents')).toBeVisible();
    await page.waitForTimeout(500);
    expect(reads, 'the Asks list is not read while its tab is not shown').toEqual([]);
    // The bar fits the rail's 18rem with its counts drawn: 288px wide, nothing
    // scrolling sideways, every tab a 44px target.
    await expectBarFits(page, 288);

    await openSidebarTab(page, 'officers');
    await expectShown(page, 'officers');
    await expect(page.locator('#sidebar-officers-list a[data-nav-officer]').filter({ hasText: 'E2E tabs officer' })).toBeVisible();

    const got = page.waitForResponse((r) => new URL(r.url()).pathname === '/ui/nav/asks');
    await openSidebarTab(page, 'asks');
    await got;
    await expectShown(page, 'asks');
    await expect(page.locator(`#sidebar-asks-list a[data-nav-ask="ask-${askIds[0]}"]`)).toBeVisible();
    const all = page.locator('#sidebar-attention');
    await expect(all).toBeVisible();
    await expect(all).toHaveText(/All asks/);
    await expect(all).toHaveAttribute('href', '/attention');

    // The keyboard contract: focus on the selected tab; the arrows move AND
    // select, wrapping; Home and End go to the ends.
    await tab(page, 'agents').click();
    await expect(tab(page, 'agents')).toBeFocused();
    for (const [key, want] of [
      ['ArrowRight', 'officers'],
      ['ArrowRight', 'asks'],
      ['ArrowRight', 'agents'],
      ['ArrowLeft', 'asks'],
      ['Home', 'agents'],
      ['End', 'asks'],
      ['ArrowLeft', 'officers'],
    ] as const) {
      await page.keyboard.press(key);
      await expect(tab(page, want), `${key} selects ${want}`).toBeFocused();
      await expectShown(page, want);
    }

    // The choice is remembered across a reload (Officers is the last one
    // chosen above).
    await page.reload();
    await expectShown(page, 'officers');
    await expect(page.locator('#sidebar-officers-list a[data-nav-officer]').first()).toBeVisible();
  });

  test('desktop: an ask row opens its ask; an ask that opens brings the Asks count up', async ({ page }) => {
    test.setTimeout(150_000);
    await page.setViewportSize({ width: 1280, height: 800 });
    await signIn(page, origin);
    await page.goto(`${origin}/tasks`);
    const badge = page.locator('#sidebar-tabs-tab-asks #attention-badge');
    await expect.poll(async () => Number(await badge.getAttribute('data-count'))).toBeGreaterThanOrEqual(1);
    const before = Number(await badge.getAttribute('data-count'));
    // A fixture ask, written straight to the store: the badge's own refresh
    // (its minute's poll, when no event announces it) brings it up.
    askIds.push(fix('ask', '1', ASKER, LATER));
    await expect.poll(async () => Number(await badge.getAttribute('data-count')), { timeout: 90_000, message: 'the Asks tab counts the new ask' }).toBe(before + 1);
    await expect(badge).toBeVisible();

    await openSidebarTab(page, 'asks');
    const row = page.locator(`#sidebar-asks-list a[data-nav-ask="ask-${askIds[1]}"]`);
    await expect(row).toBeVisible();
    await expect(row.locator('[data-nav-ask-text]')).toHaveText(LATER);
    await row.click();
    await expect(page).toHaveURL(`${origin}/attention/asks/${askIds[1]}`);
  });

  test('phone: a sideways swipe on the lists changes tab, a vertical drag does not, and the close swipe still closes the drawer', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await signIn(page, origin);
    await page.goto(`${origin}/tasks`);
    const open = async () => {
      await page.locator('#sidebar-open').click();
      await expect(page.locator('#sidebar-root')).toHaveAttribute('data-open', 'true');
      await expect(page.locator('#sidebar')).toBeInViewport({ ratio: 0.99 });
    };
    await open();
    await expectShown(page, 'agents');
    await expectBarFits(page, 288);
    const area = (await page.locator('#sidebar-tabs-area').boundingBox())!;
    const bar = (await page.locator('#sidebar-tabbar').boundingBox())!;
    const y = area.y + area.height * 0.5;
    const right = { x: area.x + area.width * 0.85, y };
    const left = { x: area.x + area.width * 0.2, y };
    expect(left.x, 'the swipe starts clear of the 28px edge').toBeGreaterThan(28);

    // Vertical: no tab change, the drawer stays.
    await touchDrag(page, { x: area.x + area.width / 2, y: area.y + area.height * 0.75 }, { x: area.x + area.width / 2 + 6, y: area.y + area.height * 0.25 });
    await expectShown(page, 'agents');
    await expect(page.locator('#sidebar-root')).toHaveAttribute('data-open', 'true');

    // Sideways on the lists: next tab, then back — the drawer stays open.
    await touchDrag(page, right, left);
    await expectShown(page, 'officers');
    await expect(page.locator('#sidebar-root'), 'a tab swipe does not close the drawer').toHaveAttribute('data-open', 'true');
    await touchDrag(page, left, right);
    await expectShown(page, 'agents');
    await expect(page.locator('#sidebar-root')).toHaveAttribute('data-open', 'true');

    // The close swipe from the tab bar, as from anywhere outside the lists.
    await touchDrag(page, { x: bar.x + bar.width * 0.85, y: bar.y + bar.height / 2 }, { x: bar.x + bar.width * 0.2, y: bar.y + bar.height / 2 });
    await expect(page.locator('#sidebar-root'), 'the close swipe on the tab bar closes the drawer').toHaveAttribute('data-open', 'false');
    await expect(tab(page, 'agents'), 'closing changed no tab').toHaveAttribute('aria-selected', 'true');

    // On the LAST tab a left swipe on the lists has no tab to go to: it is the
    // close swipe, and the tab stays.
    await open();
    await openSidebarTab(page, 'asks');
    await touchDrag(page, right, left);
    await expect(page.locator('#sidebar-root'), 'on the last tab the swipe closes the drawer').toHaveAttribute('data-open', 'false');
    await expect(tab(page, 'asks')).toHaveAttribute('aria-selected', 'true');
  });

  test('phone at 360px: the tab bar fits the drawer (85vw) with its counts', async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 780 });
    await signIn(page, origin);
    await page.goto(`${origin}/tasks`);
    await page.locator('#sidebar-open').click();
    await expect(page.locator('#sidebar')).toBeInViewport({ ratio: 0.99 });
    await expect.poll(async () => Number(await page.locator('#sidebar-tabs-tab-asks #attention-badge').getAttribute('data-count'))).toBeGreaterThanOrEqual(1);
    await expectBarFits(page, Math.floor(360 * 0.85));
  });

  test('storage that throws: the tabs still switch, and a reload opens on Agents', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    // Every localStorage read and write throws, as in a browser with site
    // data blocked: the tabs must work without it (tabs.go: every access in
    // try/catch), and nothing is remembered.
    await page.addInitScript(() => {
      const no = () => {
        throw new DOMException('storage is blocked', 'SecurityError');
      };
      Storage.prototype.getItem = no;
      Storage.prototype.setItem = no;
    });
    await signIn(page, origin);
    await page.goto(`${origin}/tasks`);
    await expectShown(page, 'agents');
    await openSidebarTab(page, 'officers');
    await expectShown(page, 'officers');
    await tab(page, 'officers').focus();
    await page.keyboard.press('ArrowRight');
    await expectShown(page, 'asks');
    await page.reload();
    await expectShown(page, 'agents');
  });

  test('a remembered tab that is no longer drawn falls back to Agents', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await signIn(page, origin);
    await page.goto(`${origin}/tasks`);
    await openSidebarTab(page, 'officers');
    expect(await page.evaluate(() => localStorage.getItem('muster:tabs:sidebar')), 'the choice is stored').toBe('officers');
    // The viewer's one officer is removed: the Officers tab is no longer drawn.
    await undeclare();
    await expect
      .poll(async () => {
        await page.reload();
        return page.locator('#sidebar-tabs-tab-officers').count();
      }, { timeout: 20_000, message: 'the Officers tab is gone once no officer is left' })
      .toBe(0);
    await expect(page.locator('#sidebar-tabs [role="tab"]')).toHaveText([/^Agents/, /^Asks/]);
    await expect(tab(page, 'agents')).toHaveAttribute('aria-selected', 'true');
    await expect(page.locator('#sidebar-tabs-panel-agents')).toBeVisible();
    await expect(page.locator('#sidebar-agents-list a[data-nav-agent]').first()).toBeVisible();
    // Put it back for afterAll's tidy-up to remove.
    await declare();
  });
});
