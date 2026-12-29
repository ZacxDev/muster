import fs from 'node:fs';
import path from 'node:path';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { codexViewPort } from '../lib/env';
import { MirrorRig } from '../lib/mirrorhost';
import { writeFileAtomic } from '../lib/atomic';

// A CODEX WINDOW, ON A REAL SERVER AND A REAL muster-mirror whose only fakes are
// tmux and the process (docs/design/codex-first-class.md): the host is told
// which session file the TUI holds open and the pane's title
// (internal/cmd/host/e2ecodex.go), and binds, reads and streams that file as it
// does a live one. The spec writes the file, in the shapes of codex-cli 0.180.0.
// Every value is invented fixture data.
//
// 🔴 REGRESSION TEST. On origin/main a Codex window has no rendered view: its row
// opens the Terminal, and /mirror/view redirects there.

const rig = new MirrorRig(codexViewPort, 'e2e-codex');
const thread = '01900000-0000-7000-8000-0000000000e2';
const t0 = Math.floor(Date.now() / 1000);
let file = '';
let n = 0;

function record(type: string, payload: object) {
  fs.appendFileSync(file, JSON.stringify({ timestamp: new Date().toISOString(), ordinal: n++, type, payload }) + '\n');
}
const event = (payload: object) => record('event_msg', payload);
const item = (it: object) => event({ type: 'item_completed', thread_id: thread, item: it });
const user = (id: string, text: string) => item({ type: 'UserMessage', id, content: [{ type: 'text', text }] });
const agent = (id: string, text: string) => item({ type: 'AgentMessage', id, content: [{ type: 'Text', text }] });
const start = (turn: string) => {
  event({ type: 'task_started', turn_id: turn, model_context_window: 200000 });
  record('turn_context', { turn_id: turn, cwd: '/srv/fixture', model: 'fixture-model' });
};
const done = (turn: string) => event({ type: 'task_complete', turn_id: turn });

// <session>|<window id>|<index>|<active>|<activity>|<session file>|<pane title>
const show = (title: string) =>
  writeFileAtomic(path.join(rig.dir, 'codex-windows'), `cx|@2|0|1|${t0 - 10}|${file}|${title}\ncx|@3|1|0|${t0 - 20}||fixture\n`);

test.beforeAll(async ({ browser }) => {
  test.setTimeout(180_000);
  await rig.start();
  const home = fs.mkdtempSync(path.join(rig.dir, 'codex-'));
  const dir = path.join(home, 'sessions', '2026', '01', '02');
  fs.mkdirSync(dir, { recursive: true });
  file = path.join(dir, 'rollout-2026-01-02T03-04-05-fixture.jsonl');
  fs.writeFileSync(path.join(home, 'session_index.jsonl'), JSON.stringify({ id: thread, thread_name: 'Fix the fixture loader', updated_at: 'x' }) + '\n');
  record('session_meta', { id: thread, cwd: '/srv/fixture', thread_source: 'user', base_instructions: { text: 'INSTRUCTIONS-NEVER-SHOWN' } });
  start('t1');
  user('u1', 'list the codex fixtures');
  item({ type: 'Reasoning', id: 'r1', summary_text: ['REASONING-NEVER-SHOWN'] });
  item({ type: 'CommandExecution', id: 'c1', command: ['/bin/zsh', '-lc', 'ls fixtures/'], cwd: '/srv/fixture', status: 'completed', exit_code: 0, aggregated_output: 'a b' });
  agent('a1', 'Listed them.');
  event({ type: 'token_count', info: { last_token_usage: { input_tokens: 27000 }, model_context_window: 200000 }, rate_limits: null });
  done('t1');
  show('Fix the fixture loader | fixture');
  const windows = path.join(rig.dir, 'windows');
  writeFileAtomic(windows, `plain|@1|0|1|zsh|${t0 - 50}|\n`);
  await rig.startHost({
    MUSTER_MIRROR_E2E_WINDOWS_FILE: windows,
    MUSTER_MIRROR_E2E_CODEX_WINDOWS_FILE: path.join(rig.dir, 'codex-windows'),
    MUSTER_MIRROR_E2E_REFRESH: '200ms',
    // Interactive, without -codex-send: the message box is off because of that.
    MUSTER_MIRROR_INTERACTIVE: '1',
  });
  const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] } });
  const page = await ctx.newPage();
  await rig.login(page);
  await rig.waitListed(page, 'session=cx');
  await ctx.close();
});

test.afterAll(async () => {
  await rig.stop();
});

test.use({ storageState: { cookies: [], origins: [] } });

const viewOf = (window: string) => `${rig.viewPath('cx')}&window=${encodeURIComponent(window)}`;
const row = (page: Page, window: string) =>
  page.locator(`#sidebar-agents-list a[data-nav-agent="mirror"][href*="session=cx"][href*="window=${encodeURIComponent(window)}"]`);

test('a Codex window opens a read-only rendered view of its session, live', async ({ page }) => {
  await rig.login(page);
  await page.goto(rig.origin + '/tasks');
  await page.locator('#sidebar-open').click();
  // The window with a session opens its view; a new one, with no file yet, the Terminal.
  await expect(row(page, '@2'), `mirror log:\n${rig.log}`).toHaveAttribute('href', /^\/mirror\/view\?/, { timeout: 20_000 });
  await expect(row(page, '@3')).toHaveAttribute('href', /^\/mirror\/terminal\?/);

  await page.goto(rig.origin + viewOf('@2'));
  const log = page.locator('#mv-log');
  await expect(log.locator('[data-bubble="user"]').first()).toContainText('list the codex fixtures', { timeout: 20_000 });
  await expect(log.locator('[data-tool-row]').first()).toContainText('ls fixtures/');
  await expect(log).toContainText('Listed them.');
  await expect(log).not.toContainText('NEVER-SHOWN');
  await expect(page.locator('#mv-host-note')).toHaveCount(0);
  await expect(page.locator('#mv-context')).toContainText('fixture-model');
  await expect(page.locator('#mv-context')).toContainText('27k/200k');

  // This host did not turn sending to Codex on: the box is off and says so.
  await expect(page.locator('#mv-input')).toBeDisabled();
  await expect(page.locator('#mv-readonly')).toContainText('replying to Codex from muster is not turned on for this computer');
  await expect(page.locator('#mv-queue, #mv-queue-send')).toHaveCount(0);

  // A turn arrives without a reload: the prompt, the command while it runs, the
  // reply, idle after.
  start('t2');
  user('u2', 'and again, LIVE');
  record('response_item', { type: 'custom_tool_call', call_id: 'x1', name: 'exec', input: "await tools.exec_command({cmd: 'sleep 9'})" });
  const running = page.locator('#mv-running');
  await expect(log.locator('[data-bubble="user"]').last()).toContainText('and again, LIVE', { timeout: 20_000 });
  await expect(running.locator('[data-running-item]')).toHaveText(['Command: sleep 9'], { timeout: 20_000 });
  await expect(page.locator('#mv-working')).toBeVisible();
  record('response_item', { type: 'custom_tool_call_output', call_id: 'x1', output: 'ok' });
  agent('a2', 'Second reply, also live.');
  done('t2');
  await expect(log).toContainText('Second reply, also live.', { timeout: 20_000 });
  await expect(running).toBeHidden({ timeout: 20_000 });
  await expect(page.locator('#mv-working')).toBeHidden({ timeout: 20_000 });

  // A window with no session has no view: its address goes to the Terminal.
  await page.goto(rig.origin + viewOf('@3'));
  await expect(page).toHaveURL(/\/mirror\/terminal\?/);
});

test('a Codex window that waits on an approval is on the Asks page', async ({ page }) => {
  await rig.login(page);
  start('t3');
  record('response_item', { type: 'custom_tool_call', call_id: 'x2', name: 'exec', input: "await tools.exec_command({cmd: 'npm publish', justification: 'It needs the network.'})" });
  show('[ ! ] Action Required | Fix the fixture loader | fixture');
  await expect
    .poll(
      async () => {
        await page.goto(rig.origin + '/asks');
        return page.getByText('Command: npm publish').first().isVisible().catch(() => false);
      },
      { message: `the Asks page (mirror log:\n${rig.log})`, timeout: 30_000 },
    )
    .toBe(true);
});

// After /new the pane's title no longer names the conversation whose file is open.
test('a title that names no conversation says the view may be out of date', async ({ page }) => {
  await rig.login(page);
  show('fixture');
  await expect
    .poll(
      async () => {
        await page.goto(rig.origin + viewOf('@2'));
        return page.locator('#mv-host-note').textContent({ timeout: 2_000 }).catch(() => '');
      },
      { timeout: 30_000 },
    )
    .toContain('may be showing a newer conversation');
  await expect(page.locator('#mv-log')).toContainText('Listed them.', { timeout: 20_000 });
});
