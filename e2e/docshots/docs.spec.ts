import { execFileSync, spawn, ChildProcess } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import { AddressInfo } from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { BrowserContext, Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { binDir, docsBrowserPort, docsGotruePort, docsMainPort, dsn, e2eRoot, gotrueSecret, repoRoot, versionA } from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';
import { authenticator } from '../lib/webauthn';
import { writeFileAtomic } from '../lib/atomic';
import { landedHome } from '../lib/nav';
import { revealBox } from '../lib/composer';
import { namedSessions, namesControls } from './names';

// THE DOCS SCREENSHOTS (docs/img/*.png) AND THE README'S TWO ANIMATIONS
// (docs/img/phone-flow.gif and docs/img/ask-flow.gif), generated rather than hand-made, so they can be
// re-taken after any UI change and can never show real data. `make screenshots`
// runs this file alone (MUSTER_E2E_DOCSHOTS=1); it is never part of the suite
// or of its legs. CI runs it as a CHECK (`make docshots-check`), images to a temp
// dir: nothing ran this file between UI changes, so it broke silently — #479's
// collapsed composer left `make screenshots` failing at the step-up shot, and
// the README's GIF showing a page that no longer existed, until someone tried.
//
// 🔴 FIXTURE DATA ONLY. The board is e2e/seed's (global-setup refuses any
// database not named *_e2e, and so does the check below). The mirrored hosts
// are `muster-mirror -tags e2emirror` — real tunnel, FAKE tmux — whose windows
// and Claude Code transcripts are written by this file. The account is a
// throwaway GoTrue user in a throwaway container. The speech-to-text service is
// a fake played by this file, and the microphone is Chromium's fake device.
// Every host, session, codename, path and message below is invented.
//
// One gotrue-mode server (so the step-up dialog can offer a PASSKEY, from
// Chromium's virtual authenticator against the real GoTrue image), with the
// mirror plugin and dictation on.
//
// Phone shots are 390×844 CSS pixels at 2× (780×1688 PNGs); the desktop shot is
// 1280×800 at 2×. Each animation's frames are written to its own directory,
// e2e/.state/phone-flow/ and e2e/.state/ask-flow/, with an ffmpeg concat list;
// `make screenshots` assembles them.

// MUSTER_E2E_DOCSHOTS_OUT redirects the PNGs: `make docshots-check` (CI) runs
// this whole file to catch drift and writes them to a temp dir, never docs/img.
const outDir = process.env.MUSTER_E2E_DOCSHOTS_OUT || path.join(repoRoot, 'docs', 'img');
const framesDir = path.join(e2eRoot, '.state', 'phone-flow');
const askFlowDir = path.join(e2eRoot, '.state', 'ask-flow');
const compose = path.join(e2eRoot, 'gotrue', 'compose.yml');
const project = `muster-e2e-gotrue-${docsGotruePort}`;
const browserURL = `http://localhost:${docsBrowserPort}`;
const machineURL = `http://localhost:${docsMainPort}`;
const gotrueURL = `http://127.0.0.1:${docsGotruePort}`;
const composeEnv = {
  ...process.env,
  MUSTER_E2E_GOTRUE_PROJECT: project,
  MUSTER_E2E_GOTRUE_PORT: String(docsGotruePort),
  MUSTER_E2E_GOTRUE_SITE: browserURL,
  MUSTER_E2E_GOTRUE_PASSKEYS: 'true',
};
// Two invented machines, to show one board across several.
const host = 'workstation';
const host2 = 'laptop';
const adminEmail = `docs-admin-${Date.now()}@example.com`;
const adminPW = 'e2e-docs-password-not-a-real-one';
const sttToken = 'e2e-docs-stt-token-not-a-real-one';
const DICTATED = 'Yes, add the index and rerun the benchmark.';
const mirrorBin = path.join(binDir, 'muster-mirror-e2e-docs');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'muster-docshots-'));
const windowsFile = path.join(dir, 'windows');
const windowsFile2 = path.join(dir, 'windows2');
const labelsFile = path.join(dir, 'labels.json');
const labelsFile2 = path.join(dir, 'labels2.json');
const pasteFile = path.join(dir, 'pasted');
const tr = (n: string) => path.join(dir, `${n}.jsonl`);

let server: Running | undefined;
const mirrors: ChildProcess[] = [];
// Each host's mirror token: the ask-flow animation runs that host's `muster-mirror ask` hook.
const mirrorTokens: Record<string, string> = {};
let mirrorLog = '';

// --- the fake speech-to-text service: answers every recording with DICTATED --
const stt = http.createServer((req, res) => {
  req.resume();
  req.on('end', () => {
    if (req.url !== '/v1/audio/transcriptions' || req.headers.authorization !== 'Bearer ' + sttToken) {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ text: DICTATED, duration_s: 2.0, elapsed_s: 0.2 }));
  });
});

// --- the transcripts -----------------------------------------------------------
const rec = (o: unknown) => JSON.stringify(o) + '\n';
// A turn's usage: the context is input + cache creation + cache read, which is
// what the per-tool-call context badges are measured from.
const usage = (ctx: number) => ({ input_tokens: 5, cache_creation_input_tokens: 1200, cache_read_input_tokens: ctx - 1205, output_tokens: 180 });
const asst = (block: object, ctx: number) => rec({ type: 'assistant', message: { model: 'claude-fixture', content: [block], usage: usage(ctx) } });
const say = (t: string) => ({ type: 'text', text: t });
const call = (id: string, name: string, input: object) => ({ type: 'tool_use', id, name, input });
const result = (id: string, out: string) => rec({ type: 'user', promptId: 'p1', message: { content: [{ type: 'tool_result', tool_use_id: id, content: out }] } });
const prompt = (t: string, id = 'p1') => rec({ type: 'user', promptId: id, origin: { kind: 'human' }, message: { role: 'user', content: t } });

// tasks: the session the animation and most shots open. Three tool calls in a
// row (one "3 tool calls" group), each followed by a turn with usage, so every
// row carries a measured context badge: +1.2k, +4.8k, +610.
const OTTER =
  prompt('The task-list endpoint is slow with 5k tasks. Find out why and fix it.') +
  asst(say("I'll profile the list query first."), 21005) +
  asst(call('t1', 'Bash', { command: 'go test -run TestListTasks -bench . ./internal/notes' }), 21005) +
  result('t1', 'BenchmarkListTasks  412 ms/op') +
  asst(call('t2', 'Read', { file_path: 'internal/notes/list.go' }), 22240) +
  result('t2', '…') +
  asst(call('t3', 'Edit', { file_path: 'internal/notes/list.go' }), 27050) +
  result('t3', 'ok') +
  asst(say('Comments were loaded one query per task. They now load in one batched query: 412 ms → 9 ms. Want me to add an index on the comments table as well?'), 27660);
// What the "agent" answers after the animation's send, appended by this file
// as Claude Code would write it. (The prompt itself is appended by the fake
// host, as the CLI writes what it was sent.)
const OTTER_NEXT =
  asst(say('Adding a migration for the index, then rerunning the benchmark.'), 27900) +
  asst(call('t4', 'Bash', { command: 'go test -run TestListTasks -bench . ./internal/notes' }), 28120) +
  result('t4', 'BenchmarkListTasks  6 ms/op') +
  asst(say('Done: 9 ms → 6 ms with the index. Migration 0042 adds it.'), 28400);

const simple = (q: string, a: string) => prompt(q) + asst(say(a), 15000);

const now = Math.floor(Date.now() / 1000);
// <session>|<window id>|<index>|<active 0/1>|<command>|<activity>|<transcript>
// The tmux session names, as a person names them for the work (`tmux new -s
// release`): they still show where muster draws a window's tmux address (an
// ask's card: `tmux release:1 @ workstation`), so they are never bare
// codenames either. A conversation is called by its NAME (NAMES below), a
// window with none by its host label (LABELS).
const windows = [
  ['tasks', '@1', 1, 1, 'claude', now - 20, tr('tasks')],
  ['release', '@2', 1, 1, 'claude', now - 95, tr('release')],
  ['web', '@3', 1, 1, 'codex', now - 400, ''],
  ['logs', '@4', 1, 1, 'zsh', now - 900, ''],
  ['tasks', '@5', 2, 0, 'zsh', now - 1500, ''],
];
const windows2 = [
  ['flags', '@1', 1, 1, 'claude', now - 60, tr('flags')],
  ['csv', '@2', 1, 1, 'opencode', now - 700, ''],
  ['nightly', '@3', 1, 1, 'claude', now - 2400, tr('nightly')],
];

// 🔴 EVERY SESSION IS CALLED BY ITS WORK, NEVER BY ITS CODENAME (names.ts
// checks every image). A Claude Code window's NAME is its conversation's first
// good focus title, frozen (docs/focus.md, "A session's name"): written here
// through e2e/mkchat as a focus refresh writes it — judged by focus.Nameable
// over the conversation's own first turn (`tail`) — keyed by the session id
// the fake host reads from the transcript's file name. No model is called.
// Each session's focus then moves on, as a refresh's would: `focus` is the
// line under the name, and the name stays put.
const NAMES: Record<string, { name: string; focus: string; description: string; tail: [string, string] }> = {
  tasks: {
    name: 'Speed up the task-list endpoint',
    focus: 'Batching the per-task comment queries',
    description: 'Comments loaded one query per task; they now load in one batched query.',
    tail: ['The task-list endpoint is slow with 5k tasks. Find out why and fix it.', "I'll profile the list query first."],
  },
  release: {
    name: 'Write the 2.4 release notes',
    focus: 'Drafting the 2.4 changelog',
    description: 'Three features and two fixes, drafted in CHANGELOG.md.',
    tail: ['Write the release notes for 2.4.', 'Drafted in CHANGELOG.md — three features, two fixes.'],
  },
  flags: {
    name: 'Rename the billing feature flags',
    focus: 'Renaming 14 flags to the new scheme',
    description: 'Fourteen flags renamed to the new scheme across nine files.',
    tail: ['Rename the billing feature flags to the new scheme.', 'Renamed 14 flags across 9 files; the tests pass.'],
  },
  nightly: {
    name: 'Fix the flaky nightly upload test',
    focus: "Pinning the upload test's fake clock",
    description: 'The upload test timed out against the real clock; the fake clock is now pinned.',
    tail: ['Why is the nightly build red?', 'A flaky timeout in the upload test. I pinned the fake clock.'],
  },
};
// A window with no conversation (a shell, the Codex window, the opencode
// window this harness runs no server for) has nothing muster can name: each
// host gives its tmux sessions work-style LABELS instead (muster-mirror
// -labels-file), drawn `<label>:<index>`, as an operator labels a real host.
// The tasks session's label also titles its shell (tasks:2 is drawn
// tasks-api:2); its Claude window is called by its name.
const LABELS = { tasks: 'tasks-api', web: 'web-lint', logs: 'api-logs' };
const LABELS2 = { csv: 'csv-import' };

function writeNames() {
  const specs = Object.entries(NAMES).map(([sid, n]) => ({
    subject: 'mirror:' + sid,
    title: n.name,
    description: n.description,
    tail: [
      { role: 'user', text: n.tail[0] },
      { role: 'assistant', text: n.tail[1] },
    ],
  }));
  // FOCUS_ONLY against a seeded agent: writes the mirrored sessions' focus
  // and nothing else (no agent of its own to show up in the sidebar). First
  // the title that freezes the name, then the focus it moved on to.
  const later = Object.entries(NAMES).map(([sid, n]) => ({ subject: 'mirror:' + sid, title: n.focus, description: n.description }));
  for (const focus of [specs, later]) {
    execFileSync('go', ['run', './e2e/mkchat'], {
      cwd: repoRoot,
      stdio: 'inherit',
      env: { ...process.env, DATABASE_URL: dsn, MUSTER_E2E_AGENT: 'docs-sweeper', MUSTER_E2E_FOCUS_ONLY: '1', MUSTER_E2E_FOCUS: JSON.stringify(focus) },
    });
  }
}

// The session a sidebar row, palette option or switcher entry OPENS (its
// link's session=): rows are titled by name, so a step finds a session by the
// window it opens, never by its codename in the text.
const opens = async (el: Locator) => {
  const href = (await el.getAttribute('href')) || (await el.getAttribute('data-href')) || '';
  return new URLSearchParams(href.split('?')[1] || '').get('session') || '';
};

function writeTranscripts() {
  fs.writeFileSync(tr('tasks'), OTTER);
  fs.writeFileSync(tr('release'), simple('Write the release notes for 2.4.', 'Drafted in CHANGELOG.md — three features, two fixes.'));
  fs.writeFileSync(tr('flags'), simple('Rename the billing feature flags to the new scheme.', 'Renamed 14 flags across 9 files; the tests pass.'));
  fs.writeFileSync(tr('nightly'), simple('Why is the nightly build red?', 'A flaky timeout in the upload test. I pinned the fake clock.'));
}

test.describe.configure({ mode: 'serial' });
test.use({
  viewport: { width: 390, height: 844 },
  deviceScaleFactor: 2,
  isMobile: true,
  hasTouch: true,
  storageState: { cookies: [], origins: [] },
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'] },
  permissions: ['microphone'],
});

const serverEnv = () => ({ ...process.env, DATABASE_URL: dsn, MUSTER_PUBLIC_URL: browserURL, MUSTER_GOTRUE_URL: gotrueURL, MUSTER_GOTRUE_JWT_SECRET: gotrueSecret });

// The terminal shot's shell, in the fake's MUSTER_MIRROR_E2E_PROMPT.
const TERMINAL_LINES = ['~/board $ git status', 'On branch main', 'nothing to commit, working tree clean', '~/board $ '];

function startMirror(name: string, file: string, labels: string) {
  const token = execFileSync(serverBinary(versionA), ['mirror', 'token', 'create', name], { env: serverEnv() }).toString().trim();
  expect(token.startsWith('mmt_'), 'a mirror token was minted').toBe(true);
  mirrorTokens[name] = token;
  const p = spawn(mirrorBin, [], {
    env: {
      ...process.env,
      MUSTER_MIRROR_URL: machineURL,
      MUSTER_MIRROR_ALLOW_HTTP: '1',
      MUSTER_MIRROR_TOKEN: token,
      MUSTER_MIRROR_HOST: name,
      MUSTER_MIRROR_INTERACTIVE: '1',
      MUSTER_MIRROR_E2E_WINDOWS_FILE: file,
      MUSTER_MIRROR_LABELS_FILE: labels,
      MUSTER_MIRROR_E2E_PASTE_FILE: pasteFile,
      MUSTER_MIRROR_E2E_WINDOW: '120x40',
      // A shell's last lines, drawn ending on the window's bottom row, where a
      // real prompt is: the 40-row window is taller than a phone's terminal,
      // and the Terminal view holds such a view at its bottom, so the fake's
      // row-1 banner alone left the terminal shot blank (#623).
      MUSTER_MIRROR_E2E_PROMPT: TERMINAL_LINES.join('|'),
      // Re-read the windows often, so a session going waiting (the ask-flow's
      // question) reaches muster in a moment rather than on the 5 s default.
      MUSTER_MIRROR_E2E_REFRESH: '500ms',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  p.stdout?.on('data', (d) => (mirrorLog += d));
  p.stderr?.on('data', (d) => (mirrorLog += d));
  mirrors.push(p);
}

test.beforeAll(async () => {
  test.setTimeout(300_000);
  expect(new URL(dsn).pathname, 'screenshots run only against the seeded *_e2e database').toMatch(/_e2e$/);
  fs.mkdirSync(outDir, { recursive: true });
  fs.rmSync(framesDir, { recursive: true, force: true });
  fs.mkdirSync(framesDir, { recursive: true });
  fs.rmSync(askFlowDir, { recursive: true, force: true });
  fs.mkdirSync(askFlowDir, { recursive: true });
  await new Promise<void>((r) => stt.listen(0, '127.0.0.1', () => r()));
  const sttPort = (stt.address() as AddressInfo).port;
  execFileSync('docker', ['compose', '-f', compose, 'up', '-d', '--wait'], { env: composeEnv, stdio: 'inherit' });
  execFileSync('go', ['run', './e2e/seed', '--accounts-only'], { cwd: repoRoot, stdio: 'inherit', env: { ...process.env, DATABASE_URL: dsn } });
  execFileSync('go', ['build', '-tags', 'e2emirror', '-o', mirrorBin, './cmd/muster-mirror'], { cwd: repoRoot, stdio: 'inherit' });
  server = await startServer(versionA, docsMainPort, {
    MUSTER_AUTH_MODE: 'gotrue',
    // This rig's GoTrue allows 1000 passkey prompts per address (e2e/gotrue/compose.yml); so does muster.
    MUSTER_PASSKEY_SIGNIN_OPTIONS_LIMIT: '1000',
    MUSTER_DIRECT_CLIENTS: '1', // the browser reaches muster directly
    MUSTER_GOTRUE_URL: gotrueURL,
    MUSTER_GOTRUE_JWT_SECRET: gotrueSecret,
    MUSTER_BROWSER_PORT: String(docsBrowserPort),
    MUSTER_PUBLIC_URL: browserURL,
    MUSTER_MIRROR: '1',
    MUSTER_STT_URL: `http://127.0.0.1:${sttPort}`,
    MUSTER_STT_TOKEN: sttToken,
  });
  namesControls();
  writeTranscripts();
  writeNames();
  writeFileAtomic(windowsFile, windows.map((w) => w.join('|')).join('\n') + '\n');
  writeFileAtomic(windowsFile2, windows2.map((w) => w.join('|')).join('\n') + '\n');
  fs.writeFileSync(labelsFile, JSON.stringify(LABELS));
  fs.writeFileSync(labelsFile2, JSON.stringify(LABELS2));
  startMirror(host, windowsFile, labelsFile);
  startMirror(host2, windowsFile2, labelsFile2);
});

test.afterAll(async () => {
  try {
    for (const p of mirrors) {
      if (p.exitCode === null && p.signalCode === null) {
        const done = new Promise((r) => p.once('exit', r));
        p.kill('SIGTERM');
        await done;
      }
    }
    await server?.stop();
    await new Promise((r) => stt.close(r));
  } finally {
    execFileSync('docker', ['compose', '-f', compose, 'down', '-v'], { env: composeEnv, stdio: 'inherit' });
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

const q = (h: string, session: string, id: string) => `host=${h}&session=${session}&window=${encodeURIComponent(id)}`;
// view is a session's window-1 Rendered view, its window id looked up in the tables above.
const view = (h: string, session: string) => {
  const w = [...windows, ...windows2].find((r) => r[0] === session && r[2] === 1)!;
  return browserURL + '/mirror/view?' + q(h, session, String(w[1]));
};

// The push-permission line reads "Notifications are blocked…" in a headless
// browser: true of the harness, not of the app. Hidden, as e2e/capture does.
const HIDE = '#push-status{display:none!important} *{caret-color:transparent!important}';
async function shoot(page: Page, file: string, minNamed = 0) {
  await page.addStyleTag({ content: HIDE });
  await page.waitForTimeout(600);
  await namedSessions(page, file, minNamed);
  await page.screenshot({ path: path.join(outDir, file) });
}

// The sidebar's server row names the server you are on: the label you gave it
// in this browser (Manage servers, web/static/servers.js, kept in localStorage)
// or, with none, its address. The harness's address (localhost:<port>) is
// true of the harness only, so this browser has labelled its server "Home",
// as a person does.
test.beforeEach(async ({ context }) => {
  await context.addInitScript((origin) => {
    try {
      localStorage.setItem('muster-servers', JSON.stringify({ v: 1, servers: [{ origin, label: 'Home' }] }));
    } catch {}
  }, browserURL);
});

// One sign-in for the whole file: the admin claims user 1 (the owner of the
// seeded board and of the mirror tokens), and the cookies are reused.
let cookies: Awaited<ReturnType<BrowserContext['cookies']>> | undefined;
async function signIn(page: Page) {
  if (cookies) {
    await page.context().addCookies(cookies);
    return;
  }
  const link = execFileSync(serverBinary(versionA), ['invite', '--claim-admin'], { env: serverEnv() }).toString().trim();
  await page.goto(link);
  await page.fill('#claim-email', adminEmail);
  await page.fill('#claim-password', adminPW);
  await page.fill('#claim-password2', adminPW);
  await Promise.all([page.waitForURL(landedHome(browserURL)), page.click('button[type=submit]')]);
  cookies = await page.context().cookies(browserURL);
}

// GoTrue rotates the refresh token when a page refreshes an expired access
// token, and refuses the old one after that: each test hands the next the
// cookies it ended with, not the first sign-in's.
// The step-up shot forges a STALE access cookie; it is never handed on.
test.afterEach(async ({ context }, info) => {
  if (cookies && !info.title.startsWith('stepup')) cookies = await context.cookies(browserURL);
});

// listed waits until both machines' windows are listed (the sidebar's rows,
// GET /ui/nav/agents — the Agents list page is retired).
async function listed(page: Page) {
  await expect
    .poll(async () => {
      const html = await (await page.request.get(browserURL + '/ui/nav/agents')).text();
      return ['nightly', 'tasks', 'flags'].every((s) => html.includes('session=' + s));
    }, { message: 'both machines are listed', timeout: 20_000 })
    .toBe(true);
}

// visitAll opens each session once, so the switcher's Recent view (the
// viewer's server-side recents) has entries, tasks newest.
let visited = false;
async function visitAll(page: Page) {
  if (visited) return;
  for (const [h, s] of [
    [host2, 'nightly'],
    [host, 'logs'],
    [host2, 'flags'],
    [host, 'release'],
  ]) {
    await page.goto(view(h, s));
    // Enabled, not visible: on a touch screen the box is collapsed behind
    // "Type a message" until revealed (lib/composer.ts).
    await expect(page.locator('#mv-input')).toBeEnabled({ timeout: 20_000 });
  }
  visited = true;
}

async function openOtter(page: Page) {
  await page.goto(view(host, 'tasks'));
  await expect(page.locator('#mv-log [data-bubble="assistant"]').last()).toContainText('batched query', { timeout: 20_000 });
}

test('tasks.png — the task board', async ({ page }) => {
  await signIn(page);
  await page.goto(browserURL + '/tasks');
  await expect(page.locator('#tasks-list article').first()).toBeVisible();
  await shoot(page, 'tasks.png');
});

// It runs SECOND, while the GoTrue session is minutes old: after the longer
// shots below, the passkeys page answered "Passkeys could not be loaded".
//
// A stale sign-in is made by re-signing the access cookie with its `amr` moved
// 13 hours back — the token GoTrue would mint for a sign-in that long ago (see
// e2e/tests/mirror-stepup.spec.ts, which this mirrors).
function b64urlJSON(part: string): Record<string, unknown> {
  return JSON.parse(Buffer.from(part, 'base64url').toString('utf8'));
}
function sign(payload: Record<string, unknown>): string {
  const h = Buffer.from(JSON.stringify({ alg: 'HS256', typ: 'JWT' })).toString('base64url');
  const p = Buffer.from(JSON.stringify(payload)).toString('base64url');
  return `${h}.${p}.${crypto.createHmac('sha256', gotrueSecret).update(h + '.' + p).digest('base64url')}`;
}

test('stepup-passkey.png — confirm it is you, with a passkey', async ({ page, context }) => {
  test.setTimeout(120_000);
  await authenticator(page);
  await signIn(page);
  await page.goto(browserURL + '/account/passkeys');
  await page.locator('#passkey-add').click();
  await expect(page.locator('#passkey-list [data-passkey-id]')).toHaveCount(1);

  await page.goto(view(host, 'release'));
  await expect(page.locator('#mv-input')).toBeEnabled({ timeout: 20_000 });
  const real = (await context.cookies(browserURL)).find((c) => c.name === 'muster_at')!.value;
  const claims = b64urlJSON(real.split('.')[1]);
  const t = Math.floor(Date.now() / 1000);
  claims.amr = [{ method: 'password', timestamp: t - 13 * 3600 }];
  claims.exp = t + 600;
  await context.addCookies([{ name: 'muster_at', value: sign(claims), url: browserURL, httpOnly: true, secure: true, sameSite: 'Lax' }]);

  await revealBox(page);
  await page.locator('#mv-input').fill('Ship it');
  await page.locator('#mv-send').tap();
  await expect(page.locator('#term-confirm')).toBeVisible();
  await expect(page.locator('#term-confirm-passkey')).toBeVisible();
  await shoot(page, 'stepup-passkey.png');
  expect(fs.existsSync(tr('release') + '.pasted'), 'nothing was pasted while the sign-in is stale').toBe(false);
  expect(mirrorLog).not.toContain('panic');
});

test('sidebar.png — every session on two machines, in the sidebar', async ({ page }) => {
  await signIn(page);
  await listed(page);
  await visitAll(page);
  await openOtter(page);
  await page.locator('#sidebar-open').click();
  await expect(page.locator('#sidebar-agents-list a[data-nav-agent]').first()).toBeVisible();
  await expect(page.locator('#sidebar-agents-list a[data-nav-current]')).toHaveCount(1);
  await page.waitForTimeout(400);
  // The four Claude Code windows are in the list: the name check must read them.
  await shoot(page, 'sidebar.png', 4);
});

test('sidebar-search.png — the palette from the sidebar, matching a kind on both machines', async ({ page }) => {
  await signIn(page);
  await listed(page);
  await page.goto(browserURL + '/tasks');
  await page.locator('#sidebar-open').click();
  await expect(page.locator('#sidebar-agents-list a[data-nav-agent]').first()).toBeVisible();
  await page.locator('#sidebar-search').click();
  // A kind matches too, after every codename and title: "claude" lists the
  // Claude Code windows on both machines.
  await page.locator('#switcher-search-input').fill('claude');
  await expect(page.locator('#switcher-search-results [role="option"]').first()).toBeVisible();
  await shoot(page, 'sidebar-search.png');
});

test("agent-actions.png — an agent's page: its live status and its ⋯ menu", async ({ page }) => {
  await signIn(page);
  await page.goto(browserURL + '/agents/docs-sweeper');
  await page.waitForURL((u) => u.pathname === '/agents/docs-sweeper' && u.searchParams.has('session'));
  await expect(page.locator('#agent-strip')).toBeVisible();
  await page.locator('#agent-actions-open').click();
  await expect.poll(() => page.locator('#agent-actions').evaluate((el) => el.matches(':popover-open'))).toBe(true);
  await page.waitForTimeout(300);
  await shoot(page, 'agent-actions.png');
});

test('switcher-search.png — a session page, its bottom bar, and the search palette finding a session by its name', async ({ page }) => {
  await signIn(page);
  await visitAll(page);
  await openOtter(page);
  await page.locator('#switcher-search-open').click();
  await page.locator('#switcher-search-input').fill('release notes');
  const first = page.locator('#switcher-search-results [role="option"]').first();
  await expect(first).toContainText(NAMES.release.name);
  expect(await opens(first), 'the first match opens release').toBe('release');
  await shoot(page, 'switcher-search.png');
});

test('mirror-rendered.png — a Claude Code window as a chat, with the message box and mic', async ({ page }) => {
  await signIn(page);
  await visitAll(page);
  await openOtter(page);
  await expect(page.locator('#mv-dictate')).toBeVisible();
  await revealBox(page);
  await page.locator('#mv-input').fill('Yes, add the index and rerun the benchmark');
  await shoot(page, 'mirror-rendered.png');
});

test('tool-context.png — tool calls grouped as steps', async ({ page }) => {
  await signIn(page);
  await openOtter(page);
  const group = page.locator('#mv-log [data-tool-group]').first();
  await expect(group.locator('summary [data-tool-group-count]')).toHaveText('3 steps', { timeout: 15_000 });
  await group.locator(':scope > summary').click();
  const badges = page.locator('#mv-log [data-tool-ctx]');
  await expect(badges).toHaveCount(3);
  await shoot(page, 'tool-context.png');
});

test('dictation.png — the mic recording into the message box', async ({ page }) => {
  await signIn(page);
  await openOtter(page);
  const mic = page.locator('#mv-dictate');
  await expect(mic).toBeVisible();
  // The box open, as docs/dictation.md's caption has it: the text lands there.
  await revealBox(page);
  await mic.click();
  await expect(mic).toHaveAttribute('data-state', 'recording');
  await expect(page.locator('#mv-dictate-note')).toContainText('Recording 0:0');
  await page.waitForTimeout(1200);
  await page.addStyleTag({ content: HIDE });
  await namedSessions(page, 'dictation.png');
  await page.screenshot({ path: path.join(outDir, 'dictation.png') });
  await mic.click();
  await expect(page.locator('#mv-input')).toHaveValue(new RegExp(DICTATED.replace(/[.]/g, '\\.')));
  await page.locator('#mv-input').fill('');
});

// 🔴 THE SHOT MUST SHOW TERMINAL TEXT, not just hold it in the DOM: #623's
// blank image had the fake's only line on row 1 of a window taller than the
// page, scrolled out of #term-scroll by the view's bottom pin. The check counts
// the rows drawn inside #term-scroll's visible rect that carry text.
test('mirror-terminal.png — the terminal view of a shell window', async ({ page }) => {
  await signIn(page);
  await page.goto(browserURL + '/mirror/terminal?' + q(host, 'logs', '@4'));
  await expect(page.locator('#term .xterm-rows')).toContainText('FAKE-MIRROR', { timeout: 20_000 });
  await expect(page.locator('#mv-input')).toBeEnabled();
  await page.locator('#mv-input').fill('make test');
  const visibleRows = () =>
    page.evaluate(() => {
      const box = document.getElementById('term-scroll')!.getBoundingClientRect();
      return [...document.querySelectorAll('#term .xterm-rows > div')]
        .filter((r) => {
          const b = r.getBoundingClientRect();
          return b.top >= box.top - 0.5 && b.bottom <= box.bottom + 0.5 && (r.textContent ?? '').trim() !== '';
        })
        .map((r) => (r.textContent ?? '').trim());
    });
  await expect.poll(async () => (await visibleRows()).length, { message: 'rows with text inside the visible terminal' }).toBeGreaterThan(0);
  await shoot(page, 'mirror-terminal.png');
});

test.describe('desktop', () => {
  test.use({ viewport: { width: 1280, height: 800 }, deviceScaleFactor: 2, isMobile: false, hasTouch: false });
  test('desktop.png — a session and the bar at a desktop size', async ({ page }) => {
    await signIn(page);
    await openOtter(page);
    const group = page.locator('#mv-log [data-tool-group]').first();
    await group.locator(':scope > summary').click();
    await expect(page.locator('#mv-log [data-tool-ctx]')).toHaveCount(3);
    await shoot(page, 'desktop.png');
  });
});

// --- the README's animation ------------------------------------------------------
// Frames are screenshots, not a video: a screenshot is sharp at 2×, and each
// frame's hold is chosen. A translucent dot marks each tap, since a phone
// recording has none. frames.txt is an ffmpeg concat list.
// A reel is one animation's frames: its directory and its concat list. The
// phone-flow and ask-flow animations each have their own.
class Reel {
  n = 0;
  concat: string[] = [];
  constructor(readonly dir: string) {}
  async frame(page: Page, hold: number, minNamed = 0) {
    const f = path.join(this.dir, `f${String(this.n++).padStart(3, '0')}.png`);
    await namedSessions(page, f, minNamed);
    await page.screenshot({ path: f });
    this.concat.push(`file '${f}'`, `duration ${hold}`);
  }
  // The concat demuxer drops the last entry's duration; repeat the file.
  write() {
    this.concat.push(this.concat[this.concat.length - 2]);
    fs.writeFileSync(path.join(this.dir, 'frames.txt'), this.concat.join('\n') + '\n');
  }
}
const flow = new Reel(framesDir);
const frame = (page: Page, hold: number) => flow.frame(page, hold);
async function tapDot(page: Page, target: Locator, hold = 0.5, reel: Reel = flow) {
  const b = (await target.boundingBox())!;
  await page.evaluate(
    ([x, y]) => {
      const d = document.createElement('div');
      d.id = 'docshots-tap';
      d.style.cssText = `position:fixed;left:${x - 22}px;top:${y - 22}px;width:44px;height:44px;border-radius:50%;background:rgba(255,255,255,.35);border:2px solid rgba(255,255,255,.75);z-index:2147483647;pointer-events:none`;
      document.body.appendChild(d);
    },
    [b.x + b.width / 2, b.y + b.height / 2],
  );
  await reel.frame(page, hold);
  await page.evaluate(() => document.getElementById('docshots-tap')?.remove());
}

test('phone-flow.gif frames — open, switch by search, dictate, send', async ({ page }) => {
  test.setTimeout(120_000);
  await signIn(page);
  await visitAll(page);
  // Start from flags's page, on the other machine.
  await page.goto(view(host2, 'flags'));
  await expect(page.locator('#mv-log [data-bubble="assistant"]').last()).toBeVisible({ timeout: 20_000 });
  await page.addStyleTag({ content: HIDE });
  await page.waitForTimeout(500);
  await frame(page, 1.4);

  // The bar's search: type a word of the session's name.
  await tapDot(page, page.locator('#switcher-search-open'));
  await page.locator('#switcher-search-open').click();
  await expect(page.locator('#switcher-search-input')).toBeVisible();
  await page.waitForTimeout(250);
  await frame(page, 0.5);
  for (const ch of 'task') {
    await page.keyboard.type(ch);
    await page.waitForTimeout(120);
    await frame(page, 0.3);
  }
  const first = page.locator('#switcher-search-results [role="option"]').first();
  await expect(first).toContainText(NAMES.tasks.name);
  expect(await opens(first), 'the first match opens tasks').toBe('tasks');
  await frame(page, 0.8);
  await Promise.all([page.waitForURL(/session=tasks/), page.keyboard.press('Enter')]);
  await expect(page.locator('#mv-log [data-bubble="assistant"]').last()).toContainText('batched query', { timeout: 20_000 });
  await page.addStyleTag({ content: HIDE });
  await page.waitForTimeout(500);
  await frame(page, 2.0);

  // Dictate a reply.
  const mic = page.locator('#mv-dictate');
  await page.locator('#mv-input').focus();
  await tapDot(page, mic);
  await mic.click();
  await expect(mic).toHaveAttribute('data-state', 'recording');
  for (let i = 0; i < 3; i++) {
    await page.waitForTimeout(600);
    await frame(page, 0.6);
  }
  await tapDot(page, mic, 0.4);
  await mic.click();
  await expect(page.locator('#mv-input')).toHaveValue(new RegExp(DICTATED.replace(/[.]/g, '\\.')));
  await expect(mic).toHaveAttribute('data-state', 'idle');
  await page.waitForTimeout(300);
  await frame(page, 1.6);

  // Send it; the session answers.
  const send = page.locator('#mv-send');
  await tapDot(page, send);
  await send.click();
  await expect(page.locator('#mv-input')).toHaveValue('');
  await expect.poll(() => (fs.existsSync(tr('tasks') + '.pasted') ? fs.readFileSync(tr('tasks') + '.pasted', 'utf8') : ''), { message: `pasted (log:\n${mirrorLog})` }).toContain(DICTATED);
  await page.waitForTimeout(300);
  await frame(page, 0.6);
  fs.appendFileSync(tr('tasks'), OTTER_NEXT);
  await expect(page.locator('#mv-log [data-bubble="assistant"]').last()).toContainText('9 ms → 6 ms', { timeout: 20_000 });
  await page.waitForTimeout(500);
  await frame(page, 3.0);
  flow.write();
});

// --- the README's ask-flow animation (docs/img/ask-flow.gif) ---------------------
// The core loop, on a phone: sessions on two machines; one of them asks a
// question (Claude Code's AskUserQuestion, registered by the REAL `muster-mirror
// ask` hook, as e2e/tests/mirror-ask.spec.ts plays it); it shows on the Asks
// page; the owner taps an answer in the session; the fake host types it into the
// terminal's picker, as the shipped binary does; the agent carries on.
const askFlow = new Reel(askFlowDir);
const RELEASE_Q = {
  question: 'Release notes for 2.4 are ready. Tag v2.4.0 and publish it now?',
  header: 'Release',
  options: [
    { label: 'Publish now', description: 'Tag, push and publish the release' },
    { label: 'Hold for review', description: 'Open it as a draft PR instead' },
  ],
  multiSelect: false,
};
// What the agent does once answered, appended as Claude Code would write it.
const FALCON_NEXT =
  asst(say('Tagging v2.4.0 and publishing the release.'), 16200) +
  asst(call('r1', 'Bash', { command: 'git tag v2.4.0 && git push origin v2.4.0' }), 16400) +
  result('r1', ' * [new tag]  v2.4.0 -> v2.4.0') +
  asst(say('Published v2.4.0: the release page is live, with the notes from CHANGELOG.md.'), 16900);

// askHook runs `muster-mirror ask` as Claude Code's PreToolUse hook would: the
// AskUserQuestion payload on stdin, the host's mirror token. It registers the
// question and returns at once, printing nothing. The picker file is the
// terminal drawing its own picker (the fake host plays it).
async function askHook(h: string, session: string, toolUseId: string) {
  const t = tr(session);
  // Claude Code reports the session waiting while its picker shows (the fake
  // host reads that from T.waiting); that report is what moves the Asks count.
  fs.writeFileSync(t + '.waiting', '');
  writeFileAtomic(t + '.picker.json', JSON.stringify({ toolUseId, questions: [RELEASE_Q] }));
  const p = spawn(mirrorBin, ['ask'], {
    env: { ...process.env, MUSTER_MIRROR_URL: machineURL, MUSTER_MIRROR_ALLOW_HTTP: '1', MUSTER_MIRROR_TOKEN: mirrorTokens[h] },
    stdio: ['pipe', 'pipe', 'pipe'],
  });
  let out = '';
  let err = '';
  p.stdout?.on('data', (d) => (out += d));
  p.stderr?.on('data', (d) => (err += d));
  p.stdin?.end(
    JSON.stringify({
      session_id: session,
      transcript_path: t,
      cwd: dir,
      permission_mode: 'default',
      hook_event_name: 'PreToolUse',
      tool_name: 'AskUserQuestion',
      tool_input: { questions: [RELEASE_Q] },
      tool_use_id: toolUseId,
    }),
  );
  const code = await new Promise((r) => p.once('exit', r));
  expect(code, err).toBe(0);
  expect(out, 'the hook printed something: the CLI would read it as the answer').toBe('');
}

test('ask-flow.gif frames — two machines, a question, an answer, the agent continues', async ({ page }) => {
  test.setTimeout(120_000);
  await signIn(page);
  await listed(page);
  await visitAll(page);

  // 1. Every session on both machines, in the sidebar.
  await page.goto(browserURL + '/tasks');
  await expect(page.locator('#tasks-list article').first()).toBeVisible();
  await page.addStyleTag({ content: HIDE });
  await tapDot(page, page.locator('#sidebar-open'), 0.5, askFlow);
  await page.locator('#sidebar-open').click();
  await expect(page.locator('#sidebar-agents-list a[data-nav-agent]').first()).toBeVisible();
  await page.waitForTimeout(400);
  // The list is open: the name check must read its Claude Code windows.
  await askFlow.frame(page, 2.4, 4);

  // 2. release asks. Its row moves to the top with a question mark and the Asks
  // count goes up.
  await askHook(host, 'release', 'toolu_docs_release');
  await expect(page.locator('#attention-badge')).toBeVisible({ timeout: 20_000 });
  await expect.poll(() => opens(page.locator('#sidebar-agents-list a[data-nav-agent]').first()), { timeout: 20_000 }).toBe('release');
  await expect(page.locator('#sidebar-agents-list a[data-nav-agent]').first()).toContainText(NAMES.release.name);
  await page.waitForTimeout(600);
  await askFlow.frame(page, 2.2);

  // The Asks page: everything waiting on you, the question in full. Its link
  // is under the sidebar's More.
  const more = page.locator('#sidebar-more-summary');
  await tapDot(page, more, 0.5, askFlow);
  await more.click();
  const asks = page.locator('#sidebar-attention');
  await expect(asks).toBeVisible();
  await page.waitForTimeout(250);
  await tapDot(page, asks, 0.5, askFlow);
  await asks.click();
  await page.waitForURL((u) => u.pathname === '/attention');
  const item = page.locator('[data-attention-item]', { hasText: 'Tag v2.4.0' });
  await expect(item).toBeVisible({ timeout: 20_000 });
  await page.addStyleTag({ content: HIDE });
  await page.waitForTimeout(400);
  await askFlow.frame(page, 2.6);

  // 3. Answer it in the session: tap an option, submit.
  // The held question's card: View in session opens its question card.
  const open = item.locator('a[data-asks-view-session]');
  await tapDot(page, open, 0.5, askFlow);
  await Promise.all([page.waitForURL(/session=release/), open.click()]);
  const card = page.locator('#mv-asks [data-ask-live][data-ask-tool="toolu_docs_release"]');
  await expect(card).toHaveAttribute('data-ask-state', 'pending', { timeout: 20_000 });
  await page.addStyleTag({ content: HIDE });
  await card.scrollIntoViewIfNeeded();
  await page.waitForTimeout(400);
  await askFlow.frame(page, 2.0);
  // The README's still of the same moment: the question as a form, unanswered.
  await shoot(page, 'ask-card.png');
  const choice = card.getByText('Publish now', { exact: true });
  await tapDot(page, choice, 0.6, askFlow);
  await choice.tap();
  await page.waitForTimeout(200);
  await askFlow.frame(page, 0.8);
  const submit = card.getByRole('button', { name: 'Submit answers' });
  await tapDot(page, submit, 0.6, askFlow);
  await submit.tap();
  await expect(card, `typed into the picker (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'answered', { timeout: 20_000 });
  // The conversation draws the answered call (the row the live card names in
  // data-ask-row), and the live card goes: the question is on screen once.
  // 🔴 By identity, not words, so the README's GIF cannot go back to showing
  // it twice: exactly one visible element is this call, and it is the row.
  const rowID = await card.getAttribute('data-ask-row');
  const answered = page.locator(`#mv-log [id="${rowID}"]`);
  const shownOnce = async () => {
    await expect(answered).toHaveAttribute('data-ask-state', 'history', { timeout: 20_000 });
    await expect(answered).toBeVisible();
    await expect(card, 'the live card of a call the conversation shows answered').toBeHidden();
    await expect(page.locator(`#mv-log [id="${rowID}"]:visible, #mv-asks [data-ask-live][data-ask-tool="toolu_docs_release"]:visible`)).toHaveCount(1);
  };
  await shownOnce();
  await answered.scrollIntoViewIfNeeded();
  await page.waitForTimeout(300);
  await askFlow.frame(page, 1.4);

  // 4. The agent carries on: no longer waiting, it writes its next turn.
  fs.rmSync(tr('release') + '.waiting', { force: true });
  const lines = fs.readFileSync(tr('release'), 'utf8').trim().split('\n').map((l) => JSON.parse(l));
  expect(lines.find((l) => l.toolUseResult)?.toolUseResult?.answers).toEqual({ [RELEASE_Q.question]: 'Publish now' });
  fs.appendFileSync(tr('release'), FALCON_NEXT);
  await expect(page.locator('#mv-log [data-bubble="assistant"]').last()).toContainText('Published v2.4.0', { timeout: 20_000 });
  await page.waitForTimeout(500);
  await shownOnce();
  await askFlow.frame(page, 3.5);
  askFlow.write();
  expect(mirrorLog).not.toContain('panic');
});
