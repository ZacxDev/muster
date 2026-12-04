// UI ledger capture pass 2: visits every HTML view at desktop (1440×900) and
// mobile (390×844, isMobile, hasTouch), screenshots each meaningful state.
// Runs under MUSTER_E2E_CAPTURE=1 only — never in CI.
//
//   MUSTER_E2E_DATABASE_URL=postgres://root@127.0.0.1:55496/muster_e2e?sslmode=disable
//   MUSTER_UI_LEDGER_RUN_DIR=$HOME/workspace/muster-ui-runs/<ts>
//   MUSTER_E2E_CAPTURE=1 nice -n19 ionice -c3 \
//     npx playwright test e2e/capture/ui-ledger.spec.ts --workers=1
//
// Provenance: this file at the commit sha recorded in docs/ui-ledger.md.

import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import { execFileSync } from 'node:child_process';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { dsn, hookToken, repoRoot, binDir } from '../lib/env';
import { MirrorRig } from '../lib/mirrorhost';
import { THROTTLED, throttle } from '../lib/throttle';
import { signIn } from '../lib/signin';
import { openSidebarTab } from '../lib/nav';

const runDir = process.env.MUSTER_UI_LEDGER_RUN_DIR;
if (!runDir) throw new Error('MUSTER_UI_LEDGER_RUN_DIR is required');

// --- constants ---------------------------------------------------------------

const PORT = 55610;
const CONNECT = 55611;
const STAMP = Date.now().toString(36);
const KEY = Buffer.alloc(32, 0x4c).toString('base64');
const VER = 'e2e-term';

const DT = { width: 1440, height: 900 };
const MB = { width: 390, height: 844 };

// --- helpers ----------------------------------------------------------------

function vdir(slug: string): string {
  const d = path.join(runDir, slug);
  fs.mkdirSync(d, { recursive: true });
  return d;
}

const HIDE = '#push-status{display:none!important} *{caret-color:transparent!important}';
async function snap(page: Page, f: string) {
  await page.addStyleTag({ content: HIDE });
  await page.waitForTimeout(400);
  await page.screenshot({ path: f, fullPage: true });
}

function genv() { return { ...process.env, DATABASE_URL: dsn }; }

function fix(...args: string[]): string {
  return execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: genv() }).toString().trim();
}
function morning(...args: string[]): string {
  return execFileSync('go', ['run', './e2e/morningfix', ...args], { cwd: repoRoot, env: genv() }).toString().trim();
}
function mkteam(...args: string[]): string {
  return execFileSync('go', ['run', './e2e/mkteam', ...args], { cwd: repoRoot, env: genv() }).toString().trim();
}
function pages(...args: string[]): string {
  return execFileSync('go', ['run', './e2e/pagesfix', ...args], { cwd: repoRoot, env: genv() }).toString().trim();
}

// --- mirror rig --------------------------------------------------------------

const rig = new MirrorRig(PORT, `e2e-ledger`, {
  MUSTER_PAGES: '1',
  MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
  MUSTER_CONNECT_PORT: String(CONNECT),
  MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${CONNECT}`,
  MUSTER_MORNING_REPORT: '1',
  MUSTER_MORNING_REPORT_TZ: 'America/Chicago',
  MUSTER_FOCUS_INTERVAL: '0',
  MUSTER_AGENT_KINDS: 'gateway,claude-code',
  MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
  MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
  MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-FAKE-ledger-not-real',
  MUSTER_AGENT_PROVISIONER: 'noop',
  MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
  MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
}, { decimalHost: true });

const origin = rig.origin;
const h = rig.host;

// --- dynamic IDs -------------------------------------------------------------

let teamId = 0;
let officerId = '';
let morningDate = '';
let askId = '';
let taskId = 0;
let pageId = 0;

function rt(tmpl: string): string {
  return tmpl
    .replace('{team}', String(teamId))
    .replace('{officer}', officerId)
    .replace('{task}', String(taskId))
    .replace('{page}', String(pageId))
    .replace('{ask}', askId)
    .replace('{morning}', morningDate);
}

// --- view definition ---------------------------------------------------------

type State = 'default' | 'focus' | 'error' | 'hover' | 'disabled' | 'empty' | 'loading';

interface View {
  slug: string;
  route: string;
  waitFor?: string;
  signedOut?: boolean;
  states?: State[];
  hoverSel?: string;
  skipDesktop?: boolean;
  skipMobile?: boolean;
  setup?: (page: Page) => Promise<void>;
}

// --- pass-1 views (kept) -----------------------------------------------------

const P1: View[] = [
  { slug: 'login', route: '/login', waitFor: '#muster-password', signedOut: true },
  { slug: 'agents-home', route: '/agents', waitFor: '#agent-strip',
    states: ['empty', 'hover'], hoverSel: 'a[data-nav-agent]:first-child' },
  { slug: 'tasks', route: '/tasks', waitFor: '#tasks-list',
    states: ['empty', 'hover'], hoverSel: '[id^="task-"]:first-child' },
  { slug: 'agents-docs-sweeper', route: '/agents/docs-sweeper', waitFor: '#agent-strip',
    states: ['hover'], hoverSel: '#chat-log' },
  { slug: 'account', route: '/account' },
  { slug: 'account-credentials', route: '/account/credentials' },
  { slug: 'account-passkeys', route: '/account/passkeys' },
  { slug: 'account-tokens', route: '/account/tokens' },
  { slug: 'account-apps', route: '/account/apps' },
  { slug: 'account-teams', route: '/account/teams' },
  { slug: 'account-features', route: '/account/features' },
  { slug: 'account-hosts', route: '/account/hosts' },
  { slug: 'attention', route: '/attention', waitFor: '#attention-queue, #attention-empty, [data-attention-item]',
    states: ['hover'], hoverSel: '[data-attention-item]:first-child' },
  { slug: 'answers', route: '/answers' },
  { slug: 'pages', route: '/pages', waitFor: '#pages-list, #pages-empty, [data-page-id]',
    states: ['hover'], hoverSel: '[data-page-id]:first-child' },
  { slug: 'flows', route: '/flows' },
  { slug: 'plugins', route: '/plugins', waitFor: '#plugins-page, #plugins-empty, [data-plugin-id]' },
  { slug: 'officers', route: '/officers', waitFor: '#officer-new, #officers-mine',
    states: ['hover'], hoverSel: '[data-officer]:first-child a' },
  { slug: 'usage', route: '/usage' },
  { slug: 'rules', route: '/rules' },
  { slug: 'send-queue', route: '/send-queue' },
  { slug: 'morning', route: '/morning', waitFor: '[data-testid="morning-report"], #morning-report' },
];

// --- pass-2: mirror views ----------------------------------------------------

const MIR: View[] = [
  { slug: 'mirror-view', route: `/mirror/view?host=${encodeURIComponent(h)}&session=main`,
    waitFor: '#mv-log, #mv-send, #mv-readonly',
    states: ['hover', 'disabled'], hoverSel: '#mv-log [data-bubble]:first-child' },
  { slug: 'mirror-terminal', route: `/mirror/terminal?host=${encodeURIComponent(h)}&session=main`,
    waitFor: '#term, #term-error',
    states: ['hover'], hoverSel: '#term .xterm-rows' },
  { slug: 'mirror-view-chief', route: `/mirror/view/chief?host=${encodeURIComponent(h)}&session=main`,
    waitFor: '#chief-panel, #chief-empty, #mv-chief' },
  { slug: 'mirror-view-asks', route: `/mirror/view/asks?host=${encodeURIComponent(h)}&session=main`,
    waitFor: '#mirror-asks, #mirror-asks-empty, [data-mirror-asks]' },
  { slug: 'mirror-host', route: `/mirror/host?host=${encodeURIComponent(h)}`,
    waitFor: '#mirror-host-page, [data-mirror-host]' },
];

// --- pass-2: admin pages -----------------------------------------------------

const ADM: View[] = [
  { slug: 'admin-users', route: '/admin/users', waitFor: '#admin-users, [data-user-id]',
    states: ['hover'], hoverSel: '[data-user-id]:first-child' },
  { slug: 'admin-invites', route: '/admin/invites', waitFor: '#admin-invites, [data-invite-id]' },
  { slug: 'admin-apps', route: '/admin/apps', waitFor: '#admin-apps, #admin-apps-empty' },
  { slug: 'admin-teams', route: '/admin/teams', waitFor: '#admin-teams, #admin-teams-empty, [data-team-id]',
    states: ['hover'], hoverSel: '[data-team-id]:first-child' },
];

// --- pass-2: team pages ------------------------------------------------------

const TEAM: View[] = [
  { slug: 'team-detail', route: '/teams/{team}', waitFor: '#team-page, [data-team-name]' },
  { slug: 'team-chief', route: '/teams/{team}/chief', waitFor: '#team-chief, #team-chief-empty' },
  { slug: 'team-connectors', route: '/teams/{team}/connectors', waitFor: '#team-connectors, #team-connectors-empty' },
  { slug: 'team-hosts', route: '/teams/{team}/hosts', waitFor: '#team-hosts, #team-hosts-empty' },
  { slug: 'team-officers', route: '/teams/{team}/officers', waitFor: '#team-officers, #team-officers-empty' },
  { slug: 'team-plugins', route: '/teams/{team}/plugins', waitFor: '#team-plugins, #team-plugins-empty' },
];

// --- pass-2: officer detail --------------------------------------------------

const OFF: View[] = [
  { slug: 'officer-detail', route: '/officers/{officer}',
    waitFor: '#officer-head, [data-officer]',
    states: ['hover'], hoverSel: '#officer-head a, #officer-edit',
    skipDesktop: true, skipMobile: true }, // gap: pod officer page tries to connect to non-existent agent plane
  { slug: 'officer-edit', route: '/officers/{officer}/edit',
    waitFor: '#officer-form, #officer-edit-form, #officer-name',
    states: ['disabled'] },
];

// --- pass-2: detail pages ----------------------------------------------------

const DTL: View[] = [
  { slug: 'task-detail', route: '/tasks/{task}', waitFor: '#task-detail, #task-page',
    states: ['hover'], hoverSel: '[data-task-detail] a:first-child' },
  { slug: 'page-detail', route: '/pages/{page}', waitFor: '[data-testid="page-detail"], #page-detail',
    states: ['hover'], hoverSel: '[data-page-share-box] button:first-child' },
  { slug: 'attention-ask', route: '/attention/asks/{ask}', waitFor: '#ask-page, [data-ask-id]',
    states: ['hover'], hoverSel: '[data-ask-id] button:first-child' },
  { slug: 'morning-date', route: '/morning/{morning}', waitFor: '[data-testid="morning-report"]' },
  { slug: 'sessions-tags', route: '/sessions/tags', waitFor: '#sessions-tags, #sessions-tags-empty' },
  { slug: 'share', route: '/share?title=Test&text=https://example.com/a&url=',
    waitFor: '#task-modal, #muster-email', signedOut: true },
];

// --- connectors --------------------------------------------------------------

const CON: View[] = [
  { slug: 'connectors', route: '/connectors', waitFor: '#connectors-page, #connectors-empty' },
];

// --- signed-out token pages --------------------------------------------------

const TOK: View[] = [
  { slug: 'invite-page', route: '/invite', waitFor: 'form[action="/invite"], form[action$="/invite"]', signedOut: true },
  { slug: 'auth-claim', route: '/auth/claim', waitFor: 'form[action="/auth/claim"]', signedOut: true },
  { slug: 'auth-reset', route: '/auth/reset', waitFor: 'form[action="/auth/reset"]', signedOut: true },
];

// --- all loop-captured views -------------------------------------------------

const ALL = [...P1, ...MIR, ...ADM, ...TEAM, ...OFF, ...DTL, ...CON, ...TOK];

// --- state helpers -----------------------------------------------------------

async function doEmpty(page: Page) {
  await page.route('**/ui/**', async (r) => {
    await r.fulfill({ status: 200, body: '', contentType: 'text/html' });
  });
  const url = page.url();
  await page.goto(url, { waitUntil: 'networkidle' }).catch(() => {});
  await page.waitForTimeout(800);
}

async function doHover(page: Page, sel: string) {
  const el = page.locator(sel).first();
  if (await el.count() > 0) { try { await el.hover(); } catch {} }
  await page.waitForTimeout(300);
}

async function doError(page: Page) {
  await page.route('**/api/**', async (r) => {
    await r.fulfill({ status: 500, body: '{"error":"internal"}' });
  });
  const url = page.url();
  await page.goto(url, { waitUntil: 'networkidle' }).catch(() => {});
  await page.waitForTimeout(800);
}

async function doLoading(page: Page) {
  await throttle(page, THROTTLED);
  const url = page.url();
  await page.goto(url, { waitUntil: 'load' }).catch(() => {});
  await page.waitForTimeout(500);
}

async function doFocus(page: Page) {
  await page.keyboard.press('Tab');
  await page.waitForTimeout(300);
}

// --- capture a single view ---------------------------------------------------

async function captureView(
  page: Page, v: View, vpName: string, vp: { width: number; height: number },
) {
  const u = new URL(dsn);
  const dbNames = [u.pathname.slice(1), ...u.searchParams.getAll('dbname'), ...u.searchParams.getAll('database')];
  for (const name of dbNames) expect(name, 'must be _e2e db').toMatch(/_e2e$/);

  const out = vdir(v.slug);
  const ext = `${vpName}.png`;

  // sign in/out
  if (v.signedOut) {
    await page.context().clearCookies();
  } else {
    await signIn(page, origin);
  }
  if (v.setup) await v.setup(page);

  // navigate
  const r = rt(v.route);
  await page.goto(origin + r, { waitUntil: 'networkidle' }).catch(() => {});
  await page.waitForTimeout(1000);
  if (v.waitFor) {
    try { await page.waitForSelector(v.waitFor, { timeout: 8_000 }); } catch {}
  }

  // --- default ---
  await snap(page, path.join(out, `default-${ext}`));

  // --- focus ---
  await doFocus(page);
  await snap(page, path.join(out, `focus-${ext}`));
  // Restore
  await page.goto(origin + r, { waitUntil: 'networkidle' }).catch(() => {});
  await page.waitForTimeout(500);
  if (v.waitFor) try { await page.waitForSelector(v.waitFor, { timeout: 8_000 }); } catch {}

  // --- extra states ---
  for (const st of v.states || []) {
    switch (st) {
      case 'hover':
        if (v.hoverSel) { await doHover(page, v.hoverSel); }
        await snap(page, path.join(out, `hover-${ext}`));
        break;
      case 'disabled':
        await snap(page, path.join(out, `disabled-${ext}`));
        break;
      case 'empty':
        await doEmpty(page);
        await snap(page, path.join(out, `empty-${ext}`));
        await page.unroute('**/ui/**');
        await page.goto(origin + r, { waitUntil: 'networkidle' }).catch(() => {});
        await page.waitForTimeout(500);
        if (v.waitFor) try { await page.waitForSelector(v.waitFor, { timeout: 8_000 }); } catch {}
        break;
      case 'loading':
        await doLoading(page);
        await snap(page, path.join(out, `loading-${ext}`));
        await page.unroute('**/*');
        await page.goto(origin + r, { waitUntil: 'networkidle' }).catch(() => {});
        await page.waitForTimeout(500);
        break;
    }
  }

  // --- error ---
  await doError(page);
  await snap(page, path.join(out, `error-${ext}`));
  await page.unroute('**/api/**');
  await page.goto(origin + r, { waitUntil: 'networkidle' }).catch(() => {});
  await page.waitForTimeout(500);
}

// --- sidebar helpers ---------------------------------------------------------

async function sbLoginTasks(page: Page) {
  await signIn(page, origin);
  await page.goto(origin + '/tasks', { waitUntil: 'networkidle' }).catch(() => {});
  await page.waitForTimeout(1000);
  try { await page.waitForSelector('#sidebar-tabs', { timeout: 8_000 }); } catch {}
}

async function sbOpenDrawer(page: Page) {
  await sbLoginTasks(page);
  const btn = page.locator('#sidebar-open');
  if (await btn.isVisible()) {
    await btn.click();
    await page.waitForTimeout(500);
    try { await page.locator('#sidebar').waitFor({ state: 'visible', timeout: 3_000 }); } catch {}
  }
}

// --- beforeAll / afterAll ----------------------------------------------------

const rec = (o: object) => JSON.stringify(o) + '\n';
const pmt = (t: string) => rec({ type: 'user', promptId: 'p', origin: { kind: 'human' }, message: { role: 'user', content: t } });
const rpl = (t: string) => rec({ type: 'assistant', message: { content: [{ type: 'text', text: t }] } });
const tu = (id: string, name: string, cmd: string) =>
  rec({ type: 'assistant', message: { content: [{ type: 'tool_use', id, name, input: { command: cmd, description: 'Run' } }] } });
const tr = (id: string, out: string) =>
  rec({ type: 'user', promptId: 'p', message: { content: [{ type: 'tool_result', tool_use_id: id, content: out, is_error: false }] } });

let trDir = '';

function mkTranscript(): string {
  trDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ledger-tr-'));
  const p = path.join(trDir, `tr-${STAMP}.jsonl`);
  fs.writeFileSync(p,
    pmt('list the files') + rpl('One moment.') +
    tu('tu_ls', 'Bash', 'ls -la /srv') + tr('tu_ls', 'alpha\nbeta\ngamma') +
    rpl('Three files: alpha, beta, gamma.') +
    pmt('run the tests') + tu('tu_test', 'Bash', 'go test ./...'),
  );
  return p;
}

// --- top-level describe wraps everything so beforeAll is inside a suite -------

test.describe('ui-ledger capture', () => {

  test.beforeAll(async () => {
    test.setTimeout(300_000);
    execFileSync('go', ['build', '-tags', 'e2emirror', '-o', path.join(binDir, 'muster-mirror-e2e'), './cmd/muster-mirror'], {
      cwd: repoRoot, stdio: 'inherit',
    });
    await rig.start();
    const trFile = mkTranscript();
    await rig.startHost({
      MUSTER_MIRROR_E2E_SESSIONS: 'main,scratch',
      MUSTER_MIRROR_E2E_CLAUDE: 'main=' + trFile,
    });

    // Team
    const tOut = JSON.parse(mkteam('create', `Ledger-${STAMP}`));
    teamId = Number(tOut.team);

    // Officer
    officerId = `e2e-ledger-o-${STAMP}:main`;
    const or = await fetch(`${origin}/api/officers/declared`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${hookToken}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: officerId, name: 'Ledger Officer', charter: 'Summarise the queue. Never post.', runtime: 'auto', mode: 'shadow' }),
    });
    const orText = await or.text();
    expect(or.status, `declare officer: ${orText.slice(0, 200)}`).toBe(201);

    // Morning report
    morningDate = morning('seed', '1');
    expect(morningDate).toBeTruthy();

    // Task
    const tResp = await fetch(`${origin}/api/tasks`, { headers: { Authorization: `Bearer ${hookToken}` } });
    const tasks = (tResp.ok ? await tResp.json() : []) as { id: number }[];
    taskId = tasks.length > 0 ? tasks[0].id : 1;

    // Ask
    const an = `ledger-ask-${STAMP}`;
    fix('agent', '1', an, `tok-${STAMP}`);
    askId = fix('ask', '1', an, 'Which version should we ship?', 'v1', 'v2');
    expect(askId).toBeTruthy();

    // Pages — use pagesfix titled, which creates one plain page and prints its id
    try {
      pageId = Number(pages('titled', '1', `LedgerPg-${STAMP}`).trim());
      if (isNaN(pageId)) pageId = 0;
    } catch { pageId = 0; }
  });

  test.afterAll(async () => {
    try { morning('clear', '1'); } catch {}
    if (trDir) { try { fs.rmSync(trDir, { recursive: true, force: true }); } catch {} }
    await rig.stop();
  });

  // --- desktop: looped views -------------------------------------------------

  test.describe('desktop 1440×900', () => {
    test.use({ viewport: DT, isMobile: false, hasTouch: false, storageState: { cookies: [], origins: [] } });
    for (const v of ALL) {
      if (v.skipDesktop) continue;
      test(v.slug, async ({ page }) => {
        test.setTimeout(90_000);
        await captureView(page, v, 'desktop', DT);
      });
    }
  });

  // --- mobile: looped views --------------------------------------------------

  test.describe('mobile 390×844', () => {
    test.use({ viewport: MB, isMobile: true, hasTouch: true, storageState: { cookies: [], origins: [] } });
    for (const v of ALL) {
      if (v.skipMobile) continue;
      test(v.slug, async ({ page }) => {
        test.setTimeout(90_000);
        await captureView(page, v, 'mobile', MB);
      });
    }
  });

  // --- desktop sidebar tabs (rail) -------------------------------------------

  test.describe('desktop sidebar tabs', () => {
    test.use({ viewport: DT, isMobile: false, hasTouch: false, storageState: { cookies: [], origins: [] } });

    test('sb-dt-agents', async ({ page }) => {
      await sbLoginTasks(page);
      await openSidebarTab(page, 'agents');
      const out = vdir('sb-dt-agents');
      await snap(page, path.join(out, 'default-desktop.png'));
      await doError(page);
      await snap(page, path.join(out, 'error-desktop.png'));
      await page.unroute('**/api/**');
    });

    test('sb-dt-officers', async ({ page }) => {
      await sbLoginTasks(page);
      await openSidebarTab(page, 'officers');
      const out = vdir('sb-dt-officers');
      await snap(page, path.join(out, 'default-desktop.png'));
      await doError(page);
      await snap(page, path.join(out, 'error-desktop.png'));
      await page.unroute('**/api/**');
    });

    test('sb-dt-asks', async ({ page }) => {
      await sbLoginTasks(page);
      await openSidebarTab(page, 'asks');
      const out = vdir('sb-dt-asks');
      await snap(page, path.join(out, 'default-desktop.png'));
      await doError(page);
      await snap(page, path.join(out, 'error-desktop.png'));
      await page.unroute('**/api/**');
    });
  });

  // --- mobile sidebar drawer states ------------------------------------------

  test.describe('mobile sidebar drawer', () => {
    test.use({ viewport: MB, isMobile: true, hasTouch: true, storageState: { cookies: [], origins: [] } });

    test('sb-mobile-drawer-open', async ({ page }) => {
      await sbOpenDrawer(page);
      const out = vdir('sb-mobile-drawer-open');
      await snap(page, path.join(out, 'default-mobile.png'));
      await doError(page);
      await snap(page, path.join(out, 'error-mobile.png'));
      await page.unroute('**/api/**');
    });

    test('sb-mobile-drawer-officers', async ({ page }) => {
      await sbOpenDrawer(page);
      try { await openSidebarTab(page, 'officers'); } catch {}
      await page.waitForTimeout(300);
      const out = vdir('sb-mobile-drawer-officers');
      await snap(page, path.join(out, 'default-mobile.png'));
    });

    test('sb-mobile-drawer-asks', async ({ page }) => {
      await sbOpenDrawer(page);
      try { await openSidebarTab(page, 'asks'); } catch {}
      await page.waitForTimeout(300);
      const out = vdir('sb-mobile-drawer-asks');
      await snap(page, path.join(out, 'default-mobile.png'));
    });

    test('sb-mobile-drawer-closed', async ({ page }) => {
      await sbLoginTasks(page);
      const out = vdir('sb-mobile-drawer-closed');
      await snap(page, path.join(out, 'default-mobile.png'));
    });
  });

});
