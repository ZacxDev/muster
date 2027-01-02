import { execFileSync } from 'node:child_process';
import http from 'node:http';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, hookToken, officerFullViewConnectPort, officerFullViewPort, officerFullViewSummaryPort, repoRoot, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE OFFICER'S FULL VIEW (the operator: "a full view of what the officer
// does and how it works"), in a real browser against a real muster-server, at
// a phone (390×844, touch) and a desktop (1440×900), each set explicitly:
//
//   - the head shows the officer's charter summary, written in the
//     background by the charter-summary model (here a fake on loopback, the
//     e2eterm build's MUSTER_E2E_CHARTER_SUMMARY_URL);
//   - the charter opens from its collapsed block; an edit and Save stores it,
//     and the head then shows the NEW charter's summary;
//   - How it runs lists its schedule in words ("Weekdays at 09:00 UTC");
//   - Recent activity shows 20 entries and Show more appends the rest in
//     place; the Nothing to do chip (an outcome chip) narrows it to the one
//     item that ended with nothing to do — the one its schedule queued
//     ("From schedule morning", titled "Its morning run");
//   - the feed is drawn BY RUN, each under what woke it in words ("From its
//     morning schedule", linked to How it runs), and a card's time is
//     relative ("1 h ago"); the Overview's Last run opens its run as a chat;
//   - the Overview's Its page card frames the officer's page at a readable
//     size (at least 480px tall at both sizes), with Open still there.
//
// The officer is MUSTER_OFFICERS's (a builtin pod officer), its type, def
// and schedule put through the admin API; its history is the fixture's
// (e2e/officerfix activity), because the harness runs no officer instance.
//
// 🔴 RED at origin/main: no #officer-summary, no [data-schedule-words], no
// Show more and no chips (and, before the outcome chips, no Nothing to do).
// The runs: no [data-run-head], Last run linked the tab's top (no #run-), a
// card's time was "2026-… UTC", and the page frame was the browser's default
// 150px (its height classes were written where Tailwind never looked).

const origin = `http://localhost:${officerFullViewPort}`;
const stamp = Date.now().toString(36);
const vps = [
  { name: 'phone 390×844', key: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop 1440×900', key: 'desktop', use: { viewport: { width: 1440, height: 900 } } },
];
const typeOf = (key: string) => `e2efv${key}${stamp}`;
const idOf = (key: string) => `${typeOf(key)}:main`;
let server: Running | undefined;

// Two charters, each with its own marker word, and the summary the fake
// model writes for each: no constant the server writes.
const CHARTER_1 = 'Read the release queue every weekday morning and flag each blocker. Marker: heron.';
const CHARTER_2 = 'Read the release queue every weekday morning, flag each blocker, and ask before closing one. Marker: osprey.';
const SUMMARY_1 = 'It reads the release queue each weekday and flags what blocks it (heron).';
const SUMMARY_2 = 'It reads the release queue, flags blockers and asks you before closing any (osprey).';
const ITEMS = 24;

// The fake charter-summary model: an OpenAI-style chat completion whose
// content is ScaleDown's JSON `summary`, chosen by the charter's marker.
let summaryCalls = 0;
const fake = http.createServer((req, res) => {
  let body = '';
  req.on('data', (d) => (body += d));
  req.on('end', () => {
    summaryCalls++;
    const summary = body.includes('osprey') ? SUMMARY_2 : body.includes('heron') ? SUMMARY_1 : 'It does something unexpected.';
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({ choices: [{ message: { content: JSON.stringify({ summary }) } }] }));
  });
});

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

// summaryShows reloads page until the head's summary reads want: it is
// written in the background, a moment after the charter is stored.
async function summaryShows(page: Page, want: string) {
  await expect(async () => {
    await page.reload();
    await expect(page.locator('#officer-summary [data-charter-summary="current"]')).toHaveText(want, { timeout: 1_000 });
  }).toPass({ timeout: 30_000 });
}

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  await new Promise<void>((resolve) => fake.listen(officerFullViewSummaryPort, '127.0.0.1', resolve));
  const roster = vps.map((v) => ({ id: idOf(v.key), backend: 'builtin' }));
  server = await startServer(versionTerm, officerFullViewPort, {
    MUSTER_OFFICERS: JSON.stringify(roster),
    MUSTER_FOCUS_INTERVAL: '0',
    // Pages on: the Overview's Its page card is drawn only where pages are
    // served (officerPageHTML; off unless MUSTER_PAGES=1).
    MUSTER_PAGES: '1',
    MUSTER_E2E_CHARTER_SUMMARY_URL: `http://127.0.0.1:${officerFullViewSummaryPort}/chat`,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x53).toString('base64'),
    MUSTER_CONNECT_PORT: String(officerFullViewConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://localhost:${officerFullViewConnectPort}`,
    // A provisioner that starts nothing: the officer is declared, never run.
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-officer-full-view',
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'true',
  });
});

test.afterAll(async () => {
  await server?.stop();
  await new Promise<void>((resolve) => fake.close(() => resolve()));
});

for (const vp of vps) {
  test.describe(vp.name, () => {
    test.use(vp.use);
    const id = idOf(vp.key);
    const type = typeOf(vp.key);

    test('the head summary, the charter edit, How it runs and Recent activity', async ({ page }, testInfo) => {
      const t = await api('PUT', `/api/officers/types/${type}`, { name: `Release ${vp.key}`, charter: CHARTER_1, policy: { starter_prompts: ['What are you working on?', 'What is waiting on me?', 'What did you do today?'] } });
      expect(t.status, `the type is put: ${await t.text()}`).toBeLessThan(300);
      const d = await api('PUT', `/api/officers/defs/${encodeURIComponent(id)}`, { enabled: true });
      expect(d.status, `the def is put: ${await d.text()}`).toBeLessThan(300);
      const s = await api('PUT', `/api/officers/defs/${encodeURIComponent(id)}/schedules/morning`, {
        cron: '0 9 * * 1-5', kind: 'scheduled.pass', subject_key: 'scheduled-morning',
      });
      expect(s.status, `the schedule is put: ${await s.text()}`).toBeLessThan(300);
      const ids = JSON.parse(fix('activity', '1', id, String(ITEMS))) as { done: number[]; fired: number };
      fix('page', '1', id);
      await signIn(page, origin);
      await page.goto(`${origin}/officers/${encodeURIComponent(id)}`);

      // The head: the charter's summary, from the model.
      await summaryShows(page, SUMMARY_1);
      await noSidewaysScroll(page);
      await page.screenshot({ path: testInfo.outputPath(`officer-full-view-${vp.key}.png`), fullPage: true });

      // How it runs: on top only the next run (relative, with its time in
      // words) and the last; the schedule's time in words, what it does under
      // it, its cron only behind the ⓘ — folded under one disclosure.
      await expect(page.locator('#officer-schedules [data-next-run]')).toContainText('Its morning run');
      await page.locator('#officer-schedules-more > summary').click();
      const at = page.locator('#officer-schedules [data-schedule-time="0 9 * * 1-5"]');
      await expect(at.locator('[data-schedule-words]')).toHaveText('Weekdays at 09:00 UTC');
      const sched = at.locator('[data-schedule="morning"]');
      await expect(sched.locator('[data-schedule-does]')).toHaveText('Its morning run');
      await expect(sched.locator('[data-schedule-when]')).toContainText('Has not run yet');
      await expect(page.locator('#officer-wakes')).toBeVisible();

      // Its page: framed big enough to read, at a phone and a desktop alike
      // (the old frame was the browser's default 150px), Open still there.
      const frame = page.locator('#officer-page [data-officer-page-frame]');
      await frame.scrollIntoViewIfNeeded();
      const fb = (await frame.boundingBox())!;
      expect(fb.height, 'the page preview is at least 480px tall').toBeGreaterThanOrEqual(480);
      expect(fb.width, 'the page preview spans the card').toBeGreaterThanOrEqual(vp.use.viewport.width * 0.5);
      await expect(page.locator('#officer-page #officer-page-open')).toBeVisible();

      // Last run: the newest finished item (the last of the fixture's notes),
      // and its link opens that run as a chat: the Chat tab on it, its card
      // saying what woke it (internal/api officer_run_chat.go).
      const newest = ids.done[ids.done.length - 1];
      const lastRun = page.locator('#officer-schedules [data-last-run-link]');
      await expect(lastRun).toHaveAttribute('href', new RegExp(`\\?tab=chat&run=${newest}#officer-chat$`));
      await lastRun.click();
      await page.waitForURL((u) => u.searchParams.get('tab') === 'chat' && u.searchParams.get('run') === String(newest));
      const runCard = page.locator(`[data-run-card="${newest}"]`);
      await expect(runCard).toBeVisible();
      await expect(runCard.locator('[data-run-card-trigger]')).toHaveText('An app connected to it sent it something to handle');
      // On the Activity tab, that run is still at its anchor, and opens as a
      // chat too.
      await page.locator('#officer-tabs-tab-activity').click();
      const landed = page.locator(`#run-${newest}`);
      await expect(landed.locator('[data-run-trigger]')).toHaveText('An app connected to it sent it something to handle');
      await expect(landed.locator(`[data-timeline-item="${newest}"]`)).toBeVisible();
      await expect(landed.locator('[data-run-chat]')).toHaveAttribute('href', new RegExp(`\\?tab=chat&run=${newest}#officer-chat$`));

      // Activity (its own tab): 20 entries, then Show more appends the rest
      // in place.
      await page.locator('#officer-tabs-tab-activity').click();
      const tl = page.locator('#officer-timeline');
      const entries = tl.locator('[data-timeline] li[data-timeline-entry]');
      await expect(entries).toHaveCount(20);
      const more = tl.locator('[data-feed-more-link]');
      expect((await more.boundingBox())!.height, 'Show more is a 44px target').toBeGreaterThanOrEqual(44);
      // Scrolled into view, it stands clear of the global switcher bar
      // (internal/ui/switcher_global.go) at the window's foot.
      await more.scrollIntoViewIfNeeded();
      const bar = (await page.locator('#global-switcher #session-switcher').boundingBox())!;
      const mb = (await more.boundingBox())!;
      expect(mb.y + mb.height, 'Show more is above the global bar').toBeLessThanOrEqual(bar.y + 0.5);
      const url = page.url();
      await more.click();
      // One instructions entry (its type's put) + every item + the schedule's.
      await expect(entries).toHaveCount(1 + ITEMS + 1);
      await expect(tl.locator('[data-feed-more-link]')).toHaveCount(0);
      expect(page.url(), 'Show more stayed on the page (in place)').toBe(url);
      await expect(tl.locator(`[data-timeline-item="${ids.fired}"] [data-timeline-schedule]`)).toHaveText('From schedule morning');
      // By run: the scheduled item under its trigger, which links to How it
      // runs; each run's time and each card's are relative.
      const firedRun = tl.locator(`#run-${ids.fired}`);
      await expect(firedRun.locator('[data-run-trigger]')).toHaveText('From its morning schedule');
      await expect(firedRun.locator('[data-run-trigger]')).toHaveAttribute('href', /\?tab=overview#officer-schedules$/);
      await expect(firedRun.locator('[data-run-when]')).toHaveText('3 h ago');
      await expect(firedRun.locator(`[data-timeline-item="${ids.fired}"] [data-timeline-when]`)).toHaveText('3 h ago');
      await expect(tl.locator('[data-timeline-card]', { hasText: 'UTC' })).toHaveCount(0);
      await expect(tl.locator(`[data-timeline-item="${ids.done[0]}"] [data-timeline-summary]`)).toHaveText('E2E note 0');

      // Each row is titled in words — never "A piece of work" — and its
      // summary is behind Full report, not on the card.
      await expect(tl.locator(`[data-timeline-item="${ids.fired}"] [data-timeline-title]`)).toHaveText('Its morning run');
      await expect(tl.locator('[data-timeline-title]', { hasText: 'A piece of work' })).toHaveCount(0);
      await expect(tl.locator(`[data-timeline-item="${ids.done[0]}"] [data-timeline-full-report] [data-timeline-summary]`)).toHaveCount(1);
      // The chips are by outcome, and only those with anything to show: this
      // officer has done and no_action items, nothing waiting and no posts.
      await expect(tl.locator('[data-feed-chip="did"]')).toHaveCount(1);
      await expect(tl.locator('[data-feed-chip="needs_you"]')).toHaveCount(0);
      await expect(tl.locator('[data-feed-chip="posted"]')).toHaveCount(0);
      // The Nothing to do chip: only the item that ended with nothing to do.
      await tl.locator('[data-feed-chip="nothing"]').click();
      await page.waitForURL((u) => u.searchParams.get('activity_kind') === 'nothing');
      await expect(page.locator('#officer-timeline [data-timeline] li[data-timeline-entry]')).toHaveCount(1);
      await expect(page.locator(`#officer-timeline [data-timeline-item="${ids.fired}"] [data-timeline-schedule]`)).toHaveCount(1);
      await noSidewaysScroll(page);

      // The charter: a preview on the Overview's head card, opened, edited,
      // saved. (The Activity tab was the last chosen: the link names the
      // Overview, which wins over the remembered choice.)
      await page.goto(`${origin}/officers/${encodeURIComponent(id)}?tab=overview`);
      await expect(page.locator('#officer-charter [data-charter-preview]')).toBeVisible();
      const charter = page.locator('#officer-charter');
      const input = charter.locator('[data-charter-input]');
      await expect(input).toBeHidden();
      await charter.locator('[data-charter-body] > summary').click();
      await expect(input).toBeVisible();
      await expect(input).toHaveValue(CHARTER_1);
      await expect(charter.locator('[data-charter-shared]')).toHaveText('Every copy of this officer works from these instructions.');
      await input.fill(CHARTER_2);
      await charter.locator('[data-charter-save]').click();
      await page.waitForURL((u) => u.searchParams.get('notice') === 'charter-saved');
      await expect(page.locator('#officer-charter [data-charter-version-chip]')).toHaveText('Version 2');
      // The head follows the new charter.
      await summaryShows(page, SUMMARY_2);
      // …and the change is in its Activity.
      await page.locator('#officer-tabs-tab-activity').click();
      await expect(page.locator('#officer-timeline [data-timeline-entry="instructions"][data-timeline-version="2"]')).toBeVisible();
      expect(summaryCalls, 'the model was called for each version').toBeGreaterThanOrEqual(2);
    });
  });
}
