import { spawn } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { codexApprovePort } from '../lib/env';
import { MirrorRig, mirrorBin } from '../lib/mirrorhost';
import { writeFileAtomic } from '../lib/atomic';

// ANSWERING CODEX FROM MUSTER (docs/design/codex-first-class.md), ON A REAL SERVER AND
// A REAL muster-mirror, asked by the REAL hook command (`muster-mirror codex-hook`),
// which this spec runs as Codex does: with the event on its input, reading its output.
// The fakes are tmux and the Codex process: its session file, its title, and the /proc
// entries that say the hook is its child. Every value is invented fixture data.
//
// 🔴 REGRESSION TEST. On origin/main a Codex approval is answered in its terminal only.

const rig = new MirrorRig(codexApprovePort, 'e2e-cxask');
const thread = '01900000-0000-7000-8000-0000000000e4';
const t0 = Math.floor(Date.now() / 1000);
let file = '';
let proc = '';
let ran = '';

const record = (type: string, payload: object) =>
  fs.appendFileSync(file, JSON.stringify({ timestamp: new Date().toISOString(), type, payload }) + '\n');
const start = (turn: string) => record('event_msg', { type: 'task_started', turn_id: turn, model_context_window: 200000 });
const done = (turn: string) => record('event_msg', { type: 'task_complete', turn_id: turn });
const stat = (pid: string, comm: string, ppid: number) => `${pid} (${comm}) S ${ppid} 1 1 0 -1 4194560 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0`;

// The program `codex queue` runs: one whole turn for the message it is handed.
const program = () => `#!${process.execPath}
const fs = require('fs');
const text = process.argv.find((a) => a.startsWith('--message=')).slice('--message='.length);
fs.appendFileSync(${JSON.stringify(ran)}, JSON.stringify(text) + '\\n');
const write = (payload) =>
  fs.appendFileSync(${JSON.stringify(file)}, JSON.stringify({ timestamp: new Date().toISOString(), type: 'event_msg', payload }) + '\\n');
console.log('Queued message 01900000-0000-7000-8000-0000000000f4 for thread ${thread}.');
write({ type: 'task_started', turn_id: 'q', turn_trigger: 'queue' });
write({ type: 'item_completed', item: { type: 'UserMessage', id: 'q' + Date.now(), content: [{ type: 'text', text }] } });
write({ type: 'task_complete', turn_id: 'q' });
`;

// hook runs the hook for command and is what it printed, once it ends.
function hook(command: string): Promise<string> {
  const { tmuxSocket } = JSON.parse(fs.readFileSync(path.join(rig.dir, 'hook.json'), 'utf8'));
  // Its /proc entry first, under the pid it keeps: a child of the window's Codex.
  const sh = 'mkdir -p "$P/$$" && printf "%s" "$$ (muster-mirror) S 1 1 1 0 -1 4194560 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0" > "$P/$$/stat" && exec "$B" codex-hook';
  const p = spawn('/bin/sh', ['-c', sh], {
    env: { ...process.env, P: proc, B: mirrorBin, TMUX: `${tmuxSocket},1,0`, TMUX_PANE: '%e2e-cx-@2', MUSTER_MIRROR_HOOK_CONFIG: path.join(rig.dir, 'hook.json') },
    stdio: ['pipe', 'pipe', 'pipe'],
  });
  let out = '';
  p.stdout.on('data', (d) => (out += d));
  p.stderr.on('data', (d) => (rig.log += d));
  p.stdin.end(
    JSON.stringify({
      session_id: thread, turn_id: 't1', cwd: '/srv/fixture', hook_event_name: 'PermissionRequest', tool_name: 'Bash',
      tool_input: { command, description: 'The fixture needs the network.', sandbox_permissions: 'require_escalated' },
    }),
  );
  return new Promise((r) => p.on('close', () => r(out)));
}

test.beforeAll(async ({ browser }) => {
  test.setTimeout(180_000);
  await rig.start();
  const home = fs.mkdtempSync(path.join(rig.dir, 'codex-'));
  const dir = path.join(home, 'sessions', '2026', '01', '02');
  fs.mkdirSync(dir, { recursive: true });
  file = path.join(dir, 'rollout-2026-01-02T03-04-05-fixture.jsonl');
  ran = path.join(home, 'ran');
  fs.writeFileSync(ran, '');
  fs.writeFileSync(path.join(home, 'session_index.jsonl'), JSON.stringify({ id: thread, thread_name: 'Publish the fixture', updated_at: 'x' }) + '\n');
  record('session_meta', { id: thread, cwd: '/srv/fixture', thread_source: 'user' });
  start('t1');
  record('event_msg', { type: 'item_completed', item: { type: 'AgentMessage', id: 'a1', content: [{ type: 'Text', text: 'Ready to publish.' }] } });
  writeFileAtomic(path.join(rig.dir, 'codex-windows'), `cx|@2|0|1|${t0 - 10}|${file}|Publish the fixture | fixture\n`);

  proc = path.join(rig.dir, 'codex-proc');
  fs.mkdirSync(path.join(proc, '1'), { recursive: true });
  const bin = path.join(home, 'codex');
  fs.writeFileSync(bin, program(), { mode: 0o755 });
  fs.symlinkSync(bin, path.join(proc, '1', 'exe'));
  fs.writeFileSync(path.join(proc, '1', 'environ'), `HOME=${home}\0CODEX_HOME=${home}\0`);
  fs.writeFileSync(path.join(proc, '1', 'stat'), stat('1', 'codex', 0));
  fs.writeFileSync(path.join(proc, '1', 'cmdline'), 'codex\0');

  const windows = path.join(rig.dir, 'windows');
  writeFileAtomic(windows, `plain|@1|0|1|zsh|${t0 - 50}|\n`);
  await rig.startHost({
    MUSTER_MIRROR_E2E_WINDOWS_FILE: windows,
    MUSTER_MIRROR_E2E_CODEX_WINDOWS_FILE: path.join(rig.dir, 'codex-windows'),
    MUSTER_MIRROR_E2E_CODEX_PROC: proc,
    MUSTER_MIRROR_E2E_REFRESH: '200ms',
    MUSTER_MIRROR_INTERACTIVE: '1',
    MUSTER_MIRROR_CODEX_SEND: '1',
    MUSTER_MIRROR_WRITE_HOOK_CONFIG: '1',
    MUSTER_MIRROR_HOOK_CONFIG: path.join(rig.dir, 'hook.json'),
    MUSTER_MIRROR_TOKEN_FILE: rig.tokenFile(),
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

// submit sends the card's answer. What muster says of it is read off the response: the
// card goes with the next poll, once Codex no longer waits.
async function submit(page: Page, card: Locator) {
  const resp = page.waitForResponse((r) => r.request().method() === 'POST' && r.url().includes('/mirror/view/ask'));
  await card.locator('[data-ask-form]:not([data-ask-dismiss]) [data-ask-submit]').click();
  expect(await (await resp).text()).toContain('Answered here — Codex has it.');
}

async function open(page: Page) {
  await rig.login(page);
  await page.goto(`${rig.origin}${rig.viewPath('cx')}&window=${encodeURIComponent('@2')}`);
  await expect(page.locator('#mv-log'), `mirror log:\n${rig.log}`).toContainText('Ready to publish.', { timeout: 20_000 });
}

test('a command Codex asks about is shown whole and allowed, once, from the view', async ({ page }) => {
  await open(page);
  const out = hook('npm publish \\\n  --tag next');
  const card = page.locator('#mv-asks [data-ask-live]');
  await expect(card.locator('[data-ask-command]'), `mirror log:\n${rig.log}`).toHaveText('npm publish \\\n  --tag next', { timeout: 20_000 });
  await expect(card.locator('[data-ask-reason]')).toHaveText('Codex says: The fixture needs the network.');
  await expect(card.locator('[data-ask-unsandboxed]')).toBeVisible();
  await expect(card.getByLabel('Other')).toHaveCount(0);
  await card.getByLabel('Allow once').check();
  await submit(page, card);
  expect(JSON.parse(await out)).toEqual({ hookSpecificOutput: { hookEventName: 'PermissionRequest', decision: { behavior: 'allow' } } });
});

test('a short command is refused from Asks, and Codex is told so', async ({ page }) => {
  await rig.login(page);
  const out = hook('npm unpublish fixture');
  await expect(async () => {
    await page.goto(`${rig.origin}/asks`);
    await expect(page.locator('[data-opencode-choice="reject"]')).toBeVisible({ timeout: 1_000 });
  }).toPass({ timeout: 20_000 });
  await expect(page.locator('main')).toContainText('npm unpublish fixture');
  // The row that offers the buttons says all that the card does.
  await expect(page.locator('[data-ask-fact]')).toHaveText([
    'Folder, as Codex gives it: /srv/fixture',
    "It would run outside Codex's sandbox, with everything the user it runs as can reach.",
    'Codex says: The fixture needs the network.',
  ]);
  await page.locator('[data-opencode-choice="reject"]').click();
  await expect(page.getByTestId('attention-notice')).toHaveText('Answered here: Codex has your answer.');
  expect(JSON.parse(await out).hookSpecificOutput.decision.behavior).toBe('deny');
});

test('a question Codex posted is answered through its queue, in its own form', async ({ page }) => {
  await open(page);
  record('event_msg', {
    type: 'item_completed',
    item: { type: 'AgentMessage', id: 'call_q1', content: [{ type: 'Text', text: 'Which tag?' }], questions: [{ title: 'Which tag?', options: ['next', 'latest'] }] },
  });
  done('t1');
  const card = page.locator('#mv-asks [data-ask-live]', { hasText: 'Which tag?' });
  await card.getByLabel('latest').check({ timeout: 20_000 });
  await submit(page, card);
  await expect(page.locator('#mv-log [data-bubble="user"]', { hasText: 'latest' })).toHaveCount(1, { timeout: 20_000 });
  const sent = fs.readFileSync(ran, 'utf8').trim().split('\n').map((l) => JSON.parse(l) as string);
  expect(sent).toEqual([
    '<send_user_message_question_reply>\n[{"answer":"latest","question":"Which tag?","questionItemId":"[\\"request_user_input_async\\",\\"call_q1\\",0]"}]\n</send_user_message_question_reply>',
  ]);
});
