import fs from 'node:fs';
import path from 'node:path';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { codexSendPort } from '../lib/env';
import { MirrorRig } from '../lib/mirrorhost';
import { writeFileAtomic } from '../lib/atomic';
import { revealBox } from '../lib/composer';

// SENDING TO CODEX THROUGH ITS QUEUE (docs/design/codex-first-class.md), ON A REAL
// SERVER (the mirror plugin on, a 1 s send-queue idle) AND A REAL muster-mirror
// with -interactive and -codex-send. The fakes are tmux and the Codex process: its
// session file, its title, and the program its /proc entry names, a script that
// takes `codex queue` and writes the message into the session file as the TUI does
// when it starts on it. So the view's own row for a message is the proof that it
// landed, and how many times. Every value is invented fixture data.
//
// 🔴 REGRESSION TEST. On origin/main a Codex composer is always disabled ("cannot
// send to it from here yet"), with no queue.

const rig = new MirrorRig(codexSendPort, 'e2e-cxsend', { MUSTER_SEND_QUEUE_IDLE: '1s' });
const thread = '01900000-0000-7000-8000-0000000000e3';
const t0 = Math.floor(Date.now() / 1000);
let file = '';
let ran = '';

const record = (type: string, payload: object) =>
  fs.appendFileSync(file, JSON.stringify({ timestamp: new Date().toISOString(), type, payload }) + '\n');
const start = (turn: string) => record('event_msg', { type: 'task_started', turn_id: turn, model_context_window: 200000 });
const done = (turn: string) => record('event_msg', { type: 'task_complete', turn_id: turn });
const show = (title: string) => writeFileAtomic(path.join(rig.dir, 'codex-windows'), `cx|@2|0|1|${t0 - 10}|${file}|${title}\n`);

// The program: one whole turn for each message it is handed.
const program = () => `#!${process.execPath}
const fs = require('fs');
const args = process.argv.slice(2);
fs.appendFileSync(${JSON.stringify(ran)}, JSON.stringify(args) + '\\n');
const text = args.find((a) => a.startsWith('--message=')).slice('--message='.length);
const write = (payload) =>
  fs.appendFileSync(${JSON.stringify(file)}, JSON.stringify({ timestamp: new Date().toISOString(), type: 'event_msg', payload }) + '\\n');
console.log('Queued message 01900000-0000-7000-8000-0000000000f3 for thread ${thread}.');
write({ type: 'task_started', turn_id: 'q', turn_trigger: 'queue' });
write({ type: 'item_completed', item: { type: 'UserMessage', id: 'q' + Date.now(), content: [{ type: 'text', text }] } });
write({ type: 'task_complete', turn_id: 'q' });
`;

test.beforeAll(async ({ browser }) => {
  test.setTimeout(180_000);
  await rig.start();
  const home = fs.mkdtempSync(path.join(rig.dir, 'codex-'));
  const dir = path.join(home, 'sessions', '2026', '01', '02');
  fs.mkdirSync(dir, { recursive: true });
  file = path.join(dir, 'rollout-2026-01-02T03-04-05-fixture.jsonl');
  ran = path.join(home, 'ran');
  fs.writeFileSync(ran, '');
  fs.writeFileSync(path.join(home, 'session_index.jsonl'), JSON.stringify({ id: thread, thread_name: 'Fix the fixture loader', updated_at: 'x' }) + '\n');
  record('session_meta', { id: thread, cwd: '/srv/fixture', thread_source: 'user' });
  start('t1');
  record('event_msg', { type: 'item_completed', item: { type: 'AgentMessage', id: 'a1', content: [{ type: 'Text', text: 'Ready for a message.' }] } });
  done('t1');
  show('Fix the fixture loader | fixture');

  // The window's process, as the host reads it: its program and environment.
  const proc = path.join(rig.dir, 'codex-proc');
  fs.mkdirSync(path.join(proc, '1'), { recursive: true });
  const bin = path.join(home, 'codex');
  fs.writeFileSync(bin, program(), { mode: 0o755 });
  fs.symlinkSync(bin, path.join(proc, '1', 'exe'));
  fs.writeFileSync(path.join(proc, '1', 'environ'), `HOME=${home}\0CODEX_HOME=${home}\0`);

  const windows = path.join(rig.dir, 'windows');
  writeFileAtomic(windows, `plain|@1|0|1|zsh|${t0 - 50}|\n`);
  await rig.startHost({
    MUSTER_MIRROR_E2E_WINDOWS_FILE: windows,
    MUSTER_MIRROR_E2E_CODEX_WINDOWS_FILE: path.join(rig.dir, 'codex-windows'),
    MUSTER_MIRROR_E2E_CODEX_PROC: proc,
    MUSTER_MIRROR_E2E_REFRESH: '200ms',
    MUSTER_MIRROR_INTERACTIVE: '1',
    MUSTER_MIRROR_CODEX_SEND: '1',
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

const view = () => `${rig.origin}${rig.viewPath('cx')}&window=${encodeURIComponent('@2')}`;
const pendingOf = (page: Page, text: string) => page.locator('#mv-log [data-pending-send]', { hasText: text });
const rowsOf = (page: Page, text: string) => page.locator('#mv-log [data-bubble="user"]', { hasText: text });
const runs = () => fs.readFileSync(ran, 'utf8').split('\n').filter(Boolean).map((l) => JSON.parse(l) as string[]);

async function open(page: Page) {
  await rig.login(page);
  await page.goto(view());
  await expect(page.locator('#mv-log'), `mirror log:\n${rig.log}`).toContainText('Ready for a message.', { timeout: 20_000 });
  await revealBox(page);
  await expect(page.locator('#mv-input')).toBeEnabled();
}

test('a message sent from the Rendered view reaches the Codex conversation once', async ({ page }) => {
  await open(page);
  await expect(page.locator('#mv-readonly')).toHaveCount(0);
  await expect(page.locator('#mv-input')).toHaveAttribute('placeholder', 'Message Codex…');
  const text = `--resume is a word here, and so is $HOME ${Date.now()}`;
  await page.locator('#mv-input').fill(text);
  await page.locator('#mv-send').click();
  await expect(pendingOf(page, text)).toHaveCount(1);
  await expect(rowsOf(page, text)).toHaveCount(1, { timeout: 20_000 });
  await expect(page.locator('#mv-log [data-pending-send]')).toHaveCount(0, { timeout: 10_000 });
  expect(runs().filter((a) => a.join(' ').includes(text))).toEqual([['queue', `--thread=${thread}`, `--message=${text}`]]);
});

test('a message queued while Codex works is sent once it is idle', async ({ page }) => {
  test.setTimeout(60_000);
  await open(page);
  start('t2');
  await expect(page.locator('#mv-working')).toBeVisible({ timeout: 20_000 });
  const text = `queued for codex ${Date.now()}`;
  await page.locator('#mv-input').fill(text);
  await page.locator('#mv-send-more').click();
  await page.locator('#mv-queue-send').click();
  await expect(page.locator('#mv-note')).toHaveText('Queued.', { timeout: 10_000 });
  await page.waitForTimeout(2_500);
  await expect(rowsOf(page, text)).toHaveCount(0);
  done('t2');
  await expect(rowsOf(page, text), 'delivered once idle').toHaveCount(1, { timeout: 30_000 });
});

test('a Codex command, and a window showing a newer conversation, are refused in words', async ({ page }) => {
  await open(page);
  const before = runs().length;
  const text = '/compact the fixtures';
  await page.locator('#mv-input').fill(text);
  await page.locator('#mv-send').click();
  await expect(pendingOf(page, text)).toHaveAttribute('data-pending-send', 'failed', { timeout: 20_000 });
  await expect(pendingOf(page, text)).toContainText('that starts like a Codex command');

  // After /new the title names no conversation.
  show('fixture');
  await expect
    .poll(
      async () => {
        await page.goto(view());
        return page.locator('#mv-readonly').textContent({ timeout: 2_000 }).catch(() => '');
      },
      { timeout: 30_000 },
    )
    .toContain('seems to be showing a newer conversation than this one');
  await expect(page.locator('#mv-input')).toBeDisabled();
  await expect(page.locator('#mv-queue, #mv-queue-send')).toHaveCount(0);
  expect(runs().length, 'neither reached Codex').toBe(before);
});
