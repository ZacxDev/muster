import { execFileSync } from 'node:child_process';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, hookToken, officerPagePassConnectPort, officerPagePassPort, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE OFFICER PAGE PASS, in a real browser against a real muster-server, at a
// phone (390×844, touch) and a desktop (1440×900, then 800 wide):
//
//   - the page is in the AGENT PAGE'S COLUMN: as wide as the window below lg
//     (the old column stopped at 576px), the shared ladder above;
//   - its way back is the layout's breadcrumbs, Officers › its name;
//   - its instructions are RENDERED markdown, a script in them inert;
//   - its spend is one compact strip with Run now, Pause and Edit limit;
//   - How it runs says the next run and the last, which links to what it did;
//   - each instance is a card saying how it is;
//   - there is no Technical details.
//
// The officer is MUSTER_OFFICERS's (a builtin pod officer with a $10 daily
// budget), its type, def and schedule put through the admin API; its spend
// and its finished work are the fixture's (e2e/officerfix), because the
// harness runs no officer instance.
//
// 🔴 RED at origin/main: no breadcrumbs (a "← Officers" link), a 576px column
// at 800px, the instructions as raw text, a "Spending details" card, How it
// runs' absolute times, one line for the copies, and Technical details.

const origin = `http://localhost:${officerPagePassPort}`;
const stamp = Date.now().toString(36);
const vps = [
  { name: 'phone 390×844', key: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop 1440×900', key: 'desktop', use: { viewport: { width: 1440, height: 900 } } },
];
const typeOf = (key: string) => `e2epass${key}${stamp}`;
const idOf = (key: string) => `${typeOf(key)}:main`;
let server: Running | undefined;

const CHARTER = [
  '**Check the overnight backups.**',
  '',
  '- Read each job\'s result',
  '- Report once a day',
  '',
  '<script>window.__charterRan = 1</script>',
].join('\n');

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/officerfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

async function api(method: string, path: string, body?: unknown) {
  return fetch(`${origin}${path}`, {
    method,
    headers: { Authorization: `Bearer ${hookToken}`, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}

async function noSidewaysScroll(page: Page) {
  const { sw, iw } = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, iw: window.innerWidth }));
  expect(sw, 'no horizontal scroll').toBeLessThanOrEqual(iw);
}

// mainWidth is the page column's width (<main data-nav-document>).
async function mainWidth(page: Page) {
  return page.locator('main[data-nav-document]').evaluate((m) => m.getBoundingClientRect().width);
}

async function shoot(page: Page, testInfo: { outputPath: (n: string) => string; attach: (n: string, o: { path: string; contentType: string }) => Promise<void> }, name: string) {
  const path = testInfo.outputPath(name);
  try {
    await page.screenshot({ path, fullPage: true });
  } catch (e) {
    if (!(e instanceof Error) || !e.message.includes('Unable to capture screenshot')) throw e;
    await page.waitForTimeout(250);
    await page.screenshot({ path, fullPage: true });
  }
  await testInfo.attach(name, { path, contentType: 'image/png' });
}

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  const roster = vps.map((v) => ({ id: idOf(v.key), backend: 'builtin', daily_budget_usd: 10 }));
  server = await startServer(versionA, officerPagePassPort, {
    MUSTER_OFFICERS: JSON.stringify(roster),
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x53).toString('base64'),
    MUSTER_CONNECT_PORT: String(officerPagePassConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://localhost:${officerPagePassConnectPort}`,
    // A provisioner that starts nothing: the officer is declared, never run.
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-officer-pass',
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'true',
  });
});

test.afterAll(async () => {
  await server?.stop();
});

for (const vp of vps) {
  test.describe(vp.name, () => {
    test.use(vp.use);
    const id = idOf(vp.key);
    const type = typeOf(vp.key);

    test('layout, breadcrumbs, rendered instructions, spend strip, How it runs and instance cards', async ({ page }, testInfo) => {
      const t = await api('PUT', `/api/officers/types/${type}`, { name: `Backup check ${vp.key}`, charter: CHARTER, policy: { starter_prompts: ['What are you working on?', 'What is waiting on me?', 'What did you do today?'] } });
      expect(t.status, `the type is put: ${await t.text()}`).toBeLessThan(300);
      const d = await api('PUT', `/api/officers/defs/${encodeURIComponent(id)}`, { enabled: true });
      expect(d.status, `the def is put: ${await d.text()}`).toBeLessThan(300);
      const s = await api('PUT', `/api/officers/defs/${encodeURIComponent(id)}/schedules/morning`, {
        cron: '0 9 * * 1-5', kind: 'scheduled.pass', subject_key: 'scheduled-morning',
      });
      expect(s.status, `the schedule is put: ${await s.text()}`).toBeLessThan(300);
      fix('spend', '1', id, '3.5');
      fix('activity', '1', id, '1');
      await signIn(page, origin);
      await page.goto(`${origin}/officers/${encodeURIComponent(id)}`);

      // 1. The agent page's column: the window's width on a phone; the
      //    ladder's 1152px beside the sidebar at 1440.
      const cw = await page.evaluate(() => document.documentElement.clientWidth);
      if (vp.key === 'phone') {
        expect(await mainWidth(page), 'the column is the phone\'s width').toBeGreaterThanOrEqual(cw - 1);
      } else {
        // Beside the 288px sidebar: the ladder's 1152px step, or the room
        // left when a scrollbar takes some.
        const w = await mainWidth(page);
        expect(w, 'the column at 1440 fills the room beside the sidebar').toBeGreaterThanOrEqual(Math.min(1152, cw - 288) - 1);
        expect(w, 'the column at 1440 is the ladder\'s xl step at most').toBeLessThanOrEqual(1152.5);
      }

      // 2. The way back is the breadcrumbs, above the card.
      const crumbs = page.locator('main[data-nav-document] nav[aria-label="Breadcrumb"]');
      await expect(crumbs.locator('a[data-breadcrumb]')).toHaveText('Officers');
      await expect(crumbs.locator('a[data-breadcrumb]')).toHaveAttribute('href', '/officers');
      // The last crumb is what the card's heading calls it. A MUSTER_OFFICERS
      // officer has no name of its own (its type's is shared by every env
      // officer of that type), so both say its id in words — never the
      // type's name.
      const title = `E2epass${vp.key}${stamp} — Main`;
      await expect(page.locator('#officer-head h1')).toHaveText(title);
      await expect(crumbs.locator('[aria-current="page"]')).toHaveText(title);
      const cb = (await crumbs.boundingBox())!;
      const hb = (await page.locator('#officer-head').boundingBox())!;
      expect(cb.y + cb.height, 'the breadcrumbs are above the card').toBeLessThanOrEqual(hb.y);
      await expect(page.getByText('← Officers')).toHaveCount(0);

      // 3. The instructions, rendered: bold is bold, the list a list, the
      //    script inert.
      const charter = page.locator('#officer-charter');
      await expect(charter.locator('[data-charter-preview] strong')).toHaveText('Check the overnight backups.');
      await expect(charter.locator('[data-charter-preview]')).not.toContainText('**');
      await charter.locator('[data-charter-body] > summary').click();
      await expect(charter.locator('[data-charter-text] li')).toHaveCount(2);
      await expect(charter.locator('[data-charter-text]')).toContainText('<script>window.__charterRan = 1</script>');
      await expect(charter.locator('[data-charter-preview]')).toBeHidden();
      expect(await page.evaluate(() => (window as unknown as { __charterRan?: number }).__charterRan), 'the charter\'s script never ran').toBeUndefined();
      await charter.locator('[data-charter-body] > summary').click();

      // 4. The spend strip, in the Budget card: one line, one bar, then Run
      //    now, Pause and Edit limit on one row — icon buttons named by their
      //    aria-label, each a 44px target both ways — and no Spending details.
      await expect(page.locator('#officer-budget > h2')).toHaveText('Budget');
      const run = page.locator('#officer-run');
      await expect(run.locator('[data-run-spend]')).toHaveText('$3.50 of $10 today');
      await expect(run.locator('[data-spend-details]')).toHaveCount(0);
      // The row's own buttons only: Edit limit's <details> holds its form's
      // Save button (and, with a limit set here, a Clear) in the DOM even
      // while closed, so a descendant `button` would count it as a fourth.
      const buttons = run.locator('[data-run-actions] > form > button, [data-run-actions] > details > summary');
      expect(await buttons.evaluateAll((els) => els.map((e) => e.getAttribute('aria-label')))).toEqual(['Run now', 'Pause', 'Edit limit']);
      expect(await buttons.evaluateAll((els) => els.map((e) => e.getAttribute('title')))).toEqual(['Run now', 'Pause', 'Edit limit']);
      const boxes = await buttons.evaluateAll((els) => els.map((e) => e.getBoundingClientRect()).map((r) => ({ top: r.top, h: r.height, w: r.width })));
      for (const b of boxes) {
        expect(b.h, 'a 44px target').toBeGreaterThanOrEqual(44);
        expect(b.w, 'a 44px target').toBeGreaterThanOrEqual(44);
      }
      expect(new Set(boxes.map((b) => Math.round(b.top))).size, 'the three buttons share one row').toBe(1);
      await run.locator('#officer-daily-limit > summary').click();
      await expect(run.locator('#officer-daily-limit [data-daily-limit-words]')).toHaveText('Daily limit: $10.');

      // 5. How it runs: the next run in relative words, the last run a link
      //    to what it did (that run, opened as a chat).
      const how = page.locator('#officer-schedules');
      await expect(how.locator('[data-next-run]')).toContainText('Its morning run');
      // Live: a <time data-rel-until> the page's relative-time script keeps
      // current.
      await expect(how.locator('[data-next-run-at] time[data-rel-until]')).toHaveText(/^(in |now)/);
      await expect(how.locator('[data-schedules-more], #officer-schedules-more')).not.toHaveAttribute('open');
      const last = how.locator('[data-last-run-link]');
      await expect(last).toContainText('1 h ago');
      expect((await last.boundingBox())!.height, 'Last run is a 44px target').toBeGreaterThanOrEqual(44);

      // 6. One card per instance, saying how it is.
      const cards = page.locator('#officer-instances [data-instance]');
      expect(await cards.count(), 'a card per instance').toBeGreaterThanOrEqual(1);
      await expect(cards.first()).toHaveAttribute('data-instance-state', 'not-started');
      await expect(cards.first().locator('[data-instance-label]')).toHaveText('Copy 1');
      await expect(cards.first().locator('[data-instance-status]')).toHaveText('Not started: it starts when there is work');

      // 7. No Technical details.
      await expect(page.locator('#officer-technical')).toHaveCount(0);
      await expect(page.getByText('Technical details')).toHaveCount(0);

      await noSidewaysScroll(page);
      await shoot(page, testInfo, `officer-page-pass-${vp.key}.png`);

      // The last run opens what it did: that run as a chat (the Chat tab on
      // it, its card heading the conversation).
      await last.click();
      await page.waitForURL((u) => u.searchParams.get('tab') === 'chat' && !!u.searchParams.get('run'));
      await expect(page.locator('#officer-chat [data-run-card]')).toBeVisible();

      if (vp.key === 'desktop') {
        // Below lg, the column is the window's width — the agent page's —
        // where the old column stopped at 576px.
        await page.setViewportSize({ width: 800, height: 900 });
        await page.goto(`${origin}/officers/${encodeURIComponent(id)}`);
        const cw800 = await page.evaluate(() => document.documentElement.clientWidth);
        expect(await mainWidth(page), 'at 800px the column is the window').toBeGreaterThanOrEqual(cw800 - 1);
        await noSidewaysScroll(page);
      }
    });
  });
}
