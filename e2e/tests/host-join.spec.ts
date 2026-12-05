import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test, expect } from '../lib/fixtures';
import { binDir, hostJoinPort, repoRoot, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { signIn } from '../lib/signin';

// Join a machine from the browser (docs/mirroring.md#join-a-machine-from-the-browser;
// three components, PR 4), the owner's click path: the real `muster-mirror
// join` asks the hub for a code and waits; the owner opens Account → Hosts,
// types the code, sees what is asking (its address and program, the name it
// proposes), renames it and approves; the waiting command receives the token
// and writes it under the approved name. A denial
// tells the command no. The words are the server's constants
// (internal/api host_join.go), pinned whole.

const GRANT =
  'Approving lets that machine act as you on muster. Its terminal windows show here as yours, and anyone signed in here can type into them when typing is on. ' +
  "Its sessions can use muster's tools as you: answer your questions, approve your agents' connector requests, send plugin replies, start and stop agents, and restart your chief.";
const WARNING =
  'Approve only a code you started yourself with `muster host join`, on a machine you control, that shows this same code. If you did not start it, deny it.';
const NO_CODE =
  "No machine is waiting with that code. Check the code the machine shows (it expires after 10 minutes, and works once); if it ran out, run `muster host join` there again.";

const joinBin = path.join(binDir, 'muster-mirror-join');
const origin = `http://localhost:${hostJoinPort}`;
let server: Running;

test.beforeAll(async () => {
  execFileSync('go', ['build', '-o', joinBin, './cmd/muster-mirror'], { cwd: repoRoot, stdio: 'inherit' });
  server = await startServer(versionTerm, hostJoinPort, { MUSTER_MIRROR: '1' });
});

test.afterAll(async () => {
  await server?.stop();
});

// join runs `muster-mirror join` against the hub, returning the code once
// printed and a promise of its exit.
async function join(dir: string, host: string) {
  const tokenFile = path.join(dir, 'token');
  const proc = spawn(joinBin, ['join', '-host', host, '-token-file', tokenFile, origin], { stdio: ['ignore', 'pipe', 'pipe'] });
  let out = '';
  let err = '';
  proc.stdout.on('data', (d) => (out += d));
  proc.stderr.on('data', (d) => (err += d));
  const exited = new Promise<{ code: number | null; out: string; err: string }>((r) => proc.once('exit', (code) => r({ code, out, err })));
  await expect.poll(() => /[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{4}/.exec(err)?.[0], { timeout: 20_000 }).toBeTruthy();
  const code = /[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{4}/.exec(err)![0];
  expect(err, 'the command says where to approve').toContain(origin + '/account/hosts');
  return { code, tokenFile, exited, proc };
}

test('an owner approves a machine by its code, and the machine receives its token', async ({ page }) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'muster-e2e-join-'));
  const run = await join(dir, 'proposed-box');
  try {
    // A fresh sign-in: the approval is step-up gated.
    await signIn(page, origin, { fresh: true });
    await page.goto(origin + '/account');
    await page.locator('#account-hosts-link').click();
    // One card, in plain steps; the command is in the first step's ⓘ.
    await expect(page.getByRole('heading', { name: 'Add a machine', exact: true, level: 1 })).toBeVisible();
    await expect(page.locator('#host-join-steps li')).toHaveCount(2);
    await page.locator('#host-join-command-open').click();
    await expect(page.locator('#host-join-command [data-info-code]')).toContainText('muster host join ');
    await page.keyboard.press('Escape');

    // A code that names nothing is refused, in place.
    await page.locator('#host-join-code').fill('AAAA-AAAA-AAAA');
    await page.getByRole('button', { name: 'Continue' }).click();
    await expect(page.getByRole('alert')).toHaveText(NO_CODE);

    // The real code, typed loosely: the card shows what is asking.
    await page.locator('#host-join-code').fill(run.code.toLowerCase());
    await page.getByRole('button', { name: 'Continue' }).click();
    const card = page.locator('#host-join-card');
    await expect(card.getByRole('heading', { name: 'A machine asks to join your muster' })).toBeVisible();
    await expect(card.locator('#host-join-agent')).toContainText('muster-host-join/');
    await expect(card.locator('#host-join-ip')).not.toBeEmpty();
    await expect(card.locator('#host-join-grant')).toHaveText(GRANT);
    await expect(card.locator('#host-join-warning')).toHaveText(WARNING);
    await expect(card.locator('#host-join-you')).not.toBeEmpty();
    await expect(card.locator('#host-join-name')).toHaveValue('proposed-box');

    await card.locator('#host-join-name').fill('approved-box');
    await card.getByRole('button', { name: 'Approve: connect this machine' }).click();
    await expect(page.locator('#hosts-notice')).toContainText('Approved. approved-box receives its key now');

    const r = await run.exited;
    expect(r.code, r.err).toBe(0);
    expect(r.out).toBe('host=approved-box\n');
    const token = fs.readFileSync(run.tokenFile, 'utf8').trim();
    expect(token).toMatch(/^mmt_[A-Za-z0-9_-]{43}$/);
    expect(fs.statSync(run.tokenFile).mode & 0o777).toBe(0o600);
    await expect(page.locator('body')).not.toContainText(token);
  } finally {
    run.proc.kill('SIGTERM');
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('a denied machine is told no and writes nothing', async ({ page }) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'muster-e2e-join-'));
  const run = await join(dir, 'stranger');
  try {
    await signIn(page, origin);
    await page.goto(origin + '/account/hosts');
    await page.locator('#host-join-code').fill(run.code);
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.locator('#host-join-card').getByRole('button', { name: 'Deny' }).click();
    await expect(page.locator('#hosts-notice')).toHaveText('Denied. The machine was told no; nothing was added.');
    const r = await run.exited;
    expect(r.code).toBe(1);
    expect(r.err).toContain('denied in the browser');
    expect(fs.existsSync(run.tokenFile)).toBe(false);
  } finally {
    run.proc.kill('SIGTERM');
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
