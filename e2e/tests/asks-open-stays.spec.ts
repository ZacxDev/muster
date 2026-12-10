import { createHash } from 'node:crypto';
import { execFileSync, spawn, ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { asksOpenStaysPort, binDir, dsn, repoRoot, versionTerm } from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';
import { writeFileAtomic } from '../lib/atomic';
import { openSidebarTab } from '../lib/nav';

// OPENING AN ASK NEVER SETTLES IT (an operator's report: "I just clicked on
// the ask and then it clicked out and it disappeared from the asks queue, but
// I didn't actually answer it"). For every kind the Asks queue lists — an
// agent's ask, a chief's ask_owner card, the chief's own ask, a mirrored
// session's ask, and a Claude Code session's own question picker
// (AskUserQuestion) — opening it from the queue and leaving without an
// answer (Back; or a tap outside a card that was expanded) leaves it open and
// in the queue, read from the server again; and an answer is what takes it
// out.

const origin = `http://localhost:${asksOpenStaysPort}`;
const stamp = Date.now().toString(36);
const host = 'e2e-stays-' + stamp;
const sid = 'eeeeeeee-' + stamp;
const mirrorBin = path.join(binDir, 'muster-mirror-e2e');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'asks-stays-'));
const tr = path.join(dir, sid + '.jsonl');
const agentName = 'e2e-stays-agent-' + stamp;
const chiefName = 'e2e-stays-chief-' + stamp;
let server: Running | undefined;
let mirrorProc: ChildProcess | undefined;
let mirrorLog = '';
let token = '';
const procs: ChildProcess[] = [];

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();
const rec = (o: object) => JSON.stringify(o) + '\n';
// The queue's key of the window @1 of tmux session "work" on host (internal/api sessionKey).
const windowKey = 'session-' + createHash('sha256').update(host + '\x00work\x00@1').digest('hex').slice(0, 16);

test.beforeAll(async () => {
  test.setTimeout(240_000);
  execFileSync('go', ['build', '-tags', 'e2emirror', '-o', mirrorBin, './cmd/muster-mirror'], { cwd: repoRoot, stdio: 'inherit' });
  server = await startServer(versionTerm, asksOpenStaysPort, {
    MUSTER_MIRROR: '1',
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
  });
  token = execFileSync(serverBinary(versionTerm), ['mirror', 'token', 'create', host], { env: { ...process.env, DATABASE_URL: dsn } })
    .toString()
    .trim();
  expect(token.startsWith('mmt_'), 'a mirror token was minted').toBe(true);
  fs.writeFileSync(tr, rec({ type: 'user', message: { role: 'user', content: 'set the project up' } }));
  const windows = path.join(dir, 'windows');
  writeFileAtomic(windows, `work|@1|0|1|claude|${Math.floor(Date.now() / 1000) - 60}|${tr}\n`);
  mirrorProc = spawn(mirrorBin, [], {
    env: {
      ...process.env,
      MUSTER_MIRROR_URL: origin,
      MUSTER_MIRROR_ALLOW_HTTP: '1',
      MUSTER_MIRROR_TOKEN: token,
      MUSTER_MIRROR_HOST: host,
      MUSTER_MIRROR_INTERACTIVE: '1',
      MUSTER_MIRROR_E2E_WINDOWS_FILE: windows,
      MUSTER_MIRROR_E2E_REFRESH: '250ms',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  mirrorProc.stdout?.on('data', (d) => (mirrorLog += d));
  mirrorProc.stderr?.on('data', (d) => (mirrorLog += d));
  fix('agent', '1', agentName, 'e2e-stays-agent-token-not-real-' + stamp);
  fix('chief', '1', chiefName, 'e2e-stays-chief-token-not-real-' + stamp);
});

test.afterAll(async () => {
  for (const p of [mirrorProc, ...procs]) {
    if (p && p.exitCode === null) {
      const done = new Promise((r) => p.once('exit', r));
      p.kill('SIGTERM');
      await done;
    }
  }
  try {
    fix('rmagent', '1', agentName);
    fix('rmagent', '1', chiefName);
  } finally {
    await server?.stop();
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

// heldQuestion registers a Claude Code AskUserQuestion on the window, as the
// CLI's `muster-mirror ask` hook does (payload: the PreToolUse shape of
// mirror-ask.spec.ts), and puts its picker on the window's screen.
async function heldQuestion(question: string): Promise<void> {
  const toolUseID = 'toolu_stays_' + Date.now().toString(36);
  const qs = [{ question, header: 'Pick', options: [{ label: 'Alpha', description: 'First' }, { label: 'Beta', description: 'Second' }], multiSelect: false }];
  writeFileAtomic(tr + '.picker.json', JSON.stringify({ toolUseId: toolUseID, questions: qs }));
  const payload = JSON.stringify({
    session_id: sid, transcript_path: tr, cwd: dir, permission_mode: 'default', hook_event_name: 'PreToolUse',
    tool_name: 'AskUserQuestion', tool_input: { questions: qs }, tool_use_id: toolUseID,
  });
  const p = spawn(mirrorBin, ['ask'], {
    env: { ...process.env, MUSTER_MIRROR_URL: origin, MUSTER_MIRROR_ALLOW_HTTP: '1', MUSTER_MIRROR_TOKEN: token },
    stdio: ['pipe', 'pipe', 'pipe'],
  });
  procs.push(p);
  let err = '';
  p.stderr?.on('data', (d) => (err += d));
  p.stdin?.end(payload);
  const code = await new Promise((r) => p.once('exit', r));
  expect(code, err).toBe(0);
}

type Kind = { name: string; make: (tag: string) => Promise<{ key: string; text: string }> };

const kinds: Kind[] = [
  {
    name: "an agent's ask",
    make: async (tag) => {
      const text = `Ship the export fix (${tag})?`;
      return { key: 'ask-' + fix('ask', '1', agentName, text, 'Ship it', 'Hold'), text };
    },
  },
  {
    name: "a chief's ask_owner card",
    make: async (tag) => {
      const text = `Start the proposed agent (${tag})?`;
      return { key: 'ask-' + fix('ownercard', '1', chiefName, text, 'Start', "Don't start"), text };
    },
  },
  {
    name: "the chief's own ask",
    make: async (tag) => {
      const text = `Which week for the launch (${tag})?`;
      return { key: 'ask-' + fix('ask', '1', chiefName, text, 'This week', 'Next week'), text };
    },
  },
  {
    name: "a mirrored session's ask",
    make: async (tag) => {
      const text = `Drop the legacy table (${tag})?`;
      return { key: 'ask-' + fix('sessask', '1', '0', host, sid, '0', text), text };
    },
  },
  {
    name: "a Claude Code session's own question (AskUserQuestion)",
    make: async (tag) => {
      const text = `Which colour for the theme (${tag})?`;
      await heldQuestion(text);
      return { key: windowKey, text };
    },
  },
];

// inQueue is the item key on a freshly loaded Asks page (the server's list).
async function inQueue(page: Page, key: string): Promise<Locator> {
  await page.goto(origin + '/attention');
  return page.locator(`[id="${key}"]`);
}

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1440, height: 900 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`on a ${vp.name}`, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] } });

    for (const k of kinds) {
      test(`${k.name}: opened and left without an answer, it stays open in the queue`, async ({ page }) => {
        test.setTimeout(120_000);
        await signIn(page, origin);
        const { key, text } = await k.make(`${vp.name}-${stamp}`);
        let card = await inQueue(page, key);
        await expect(card, `the queue lists it (host log:\n${mirrorLog.slice(-1500)})`).toBeVisible({ timeout: 20_000 });
        await expect(card.locator('[data-attention-text]')).toContainText(text);

        // Open it from the queue — a tap on its question opens a card with a
        // page of its own; a session's question picker is answered in its
        // session, so its "View in session" — then leave by Back.
        const from = page.url();
        const q = (await card.locator('a[data-asks-card-link]').count())
          ? card.locator('[data-attention-text]')
          : card.getByRole('link', { name: /View in session/ }).first();
        if (vp.use.hasTouch) await q.tap();
        else await q.click();
        await page.waitForURL((u) => u.toString() !== from, { timeout: 15_000 });
        await page.waitForLoadState('load');
        await page.waitForTimeout(1500);
        // 🔴 Nothing on the page it opens withdraws it unless it SAYS so: the
        // report's ✕ — the close mark, which read as "leave" — was Dismiss.
        for (const d of await page.locator('[data-attention-dismiss]:visible').all()) {
          await expect(d, 'a Dismiss says what it does').toHaveText('Dismiss');
        }
        await page.goBack();
        await page.waitForLoadState('load');
        await page.waitForTimeout(1500);
        // The page Back lands on, as it stands (restored, live-refreshed)...
        expect(new URL(page.url()).pathname).toBe('/attention');
        await expect(page.locator(`[id="${key}"]`), 'still on the queue Back returns to').toBeVisible();
        await expect(page.locator(`[id="${key}"]`)).not.toHaveAttribute('data-asks-settled', '');
        // ...and read from the server again.
        card = await inQueue(page, key);
        await expect(card, 'still in the queue after opening it and going back').toBeVisible();
        await expect(card).not.toHaveAttribute('data-asks-settled', '');

        // Expand it in place, then tap outside it: still there.
        const toggle = card.locator('[data-asks-toggle]:visible:not([aria-disabled="true"])').first();
        if (await toggle.count()) {
          if (vp.use.hasTouch) await toggle.tap();
          else await toggle.click();
        }
        await page.mouse.click(5, 5);
        await page.waitForTimeout(1000);
        card = await inQueue(page, key);
        await expect(card, 'still in the queue after a tap outside').toBeVisible();
      });
    }

    test("from the sidebar's Asks tab: opened, left by Back, and the sheet closed by a tap outside, it stays open", async ({ page }) => {
      test.setTimeout(120_000);
      await signIn(page, origin);
      const text = `Merge the docs branch (${vp.name}-sidebar-${stamp})?`;
      const id = fix('ask', '1', agentName, text, 'Merge', 'Wait');
      const row = () => page.locator(`#sidebar-asks-list a[data-nav-ask="ask-${id}"]`);
      const showAsks = async () => {
        if (vp.use.hasTouch) {
          await page.locator('#sidebar-open').click();
          await expect(page.locator('#sidebar-root')).toHaveAttribute('data-open', 'true');
        }
        await openSidebarTab(page, 'asks');
      };
      await page.goto(origin + '/tasks');
      await showAsks();
      await expect(row()).toBeVisible({ timeout: 20_000 });
      if (vp.use.hasTouch) await row().tap();
      else await row().click();
      await page.waitForURL((u) => u.pathname === `/attention/asks/${id}`);
      await page.waitForTimeout(1500);
      await page.goBack();
      await page.waitForLoadState('load');
      await page.waitForTimeout(1000);
      if (vp.use.hasTouch && (await page.locator('#sidebar-root').getAttribute('data-open')) !== 'true') await showAsks();
      else await openSidebarTab(page, 'asks');
      await expect(row(), 'still in the Asks tab after opening it and going back').toBeVisible({ timeout: 20_000 });
      if (vp.use.hasTouch) {
        // Close the sheet by a tap outside it, then look again.
        await page.mouse.click(385, 400);
        await page.waitForTimeout(800);
        await showAsks();
        await expect(row(), 'still in the Asks tab after the sheet was closed').toBeVisible({ timeout: 20_000 });
      }
      await expect(await inQueue(page, 'ask-' + id), 'still in the queue').toBeVisible();
    });

    test("the ask page's Dismiss says so, and is the one way out of the queue besides an answer", async ({ page }) => {
      test.setTimeout(120_000);
      await signIn(page, origin);
      const text = `Archive the old builds (${vp.name}-dismiss-${stamp})?`;
      const id = fix('ask', '1', agentName, text, 'Archive', 'Keep');
      let card = await inQueue(page, 'ask-' + id);
      await expect(card.getByRole('button', { name: 'Dismiss without answering' })).toHaveText('Dismiss');
      const q = card.locator('[data-attention-text]');
      if (vp.use.hasTouch) await q.tap();
      else await q.click();
      await page.waitForURL((u) => u.pathname === `/attention/asks/${id}`);
      const dismiss = page.locator('[data-ask-dismiss]');
      await expect(dismiss, 'the control that withdraws it says so').toHaveText('Dismiss');
      if (vp.use.hasTouch) await dismiss.tap();
      else await dismiss.click();
      await expect(page.locator('[data-ask-dismiss]')).toBeHidden();
      card = await inQueue(page, 'ask-' + id);
      await expect(card, 'dismissed on purpose, it leaves the queue').toHaveCount(0);
    });

    test('an answer is what takes an ask out of the queue', async ({ page }) => {
      test.setTimeout(120_000);
      await signIn(page, origin);
      const text = `Rotate the key now (${vp.name}-${stamp})?`;
      const key = 'ask-' + fix('ask', '1', agentName, text, 'Rotate', 'Later');
      const card = await inQueue(page, key);
      await expect(card).toBeVisible();
      await card.getByRole('button', { name: 'Rotate' }).click();
      await expect(page.locator(`[id="${key}"]`)).toHaveAttribute('data-asks-settled', '');
      await expect(await inQueue(page, key), 'answered, it leaves the Open tab').toHaveCount(0);
    });
  });
}
