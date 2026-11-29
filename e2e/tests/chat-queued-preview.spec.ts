import { execFileSync, spawn, ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { Page, Route } from '@playwright/test';
import { revealBox } from '../lib/composer';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { binDir, chatPreviewPort, chatPreviewS3Port, dsn, repoRoot, versionTerm } from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';
import { FakeS3, startFakeS3 } from '../lib/fakes3';
import { writeFileAtomic } from '../lib/atomic';

// THE RENDERED VIEW DRAWS A MESSAGE THE SAME WAY BEFORE AND AFTER IT LANDS
// (operator report, 2026-11-28): "when I've attached a file, it doesn't do the
// rendered preview until the message shows as fully sent … while it's queued,
// it just shows this big raw message", and "in the sent state … it shows like a
// pasted content tag".
//
//   1. A message with an attachment, its send HELD (the POST is parked by this
//      spec until it lets it go): the pending bubble shows the transcript's
//      chip and thumbnail — never the raw `[attached: …]` line, its signed link
//      or its curl command — and once the transcript row lands there is
//      exactly ONE bubble of it, still with the chip.
//   2. A prompt Claude Code recorded inside its paste wrapper
//      (`<pasted_content id="…">…</pasted_content id="…">`) is drawn as a
//      folded "Pasted text · N lines" that opens on a tap; no raw tag is
//      shown, and a <script> inside it is text.
//
// Both on a PHONE (390×844, touch: the composer starts collapsed) and a
// DESKTOP (1280×800) viewport, set here, not inherited.
//
// Against a real muster-server with a FAKE S3 (lib/fakes3) and a real
// muster-mirror built with `-tags e2emirror`, whose paste into the Claude
// window is appended to the transcript as a prompt (uploads.spec.ts's rig).
// ⚠ WHAT THIS CANNOT SHOW: the real CLI wrapping a long paste — the wrapper is
// written into the transcript by this spec, as the CLI records it.

const origin = `http://localhost:${chatPreviewPort}`;
const stamp = Date.now().toString(36);
const host = 'e2e-cqp-' + stamp;
const mirrorBin = path.join(binDir, 'muster-mirror-e2e');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'chat-preview-'));
const tr = path.join(dir, 'efefefef-0003.jsonl');
const ACCESS = 'e2e-s3-access-not-real';
let server: Running | undefined;
let s3: FakeS3 | undefined;
const procs: ChildProcess[] = [];
let mirrorLog = '';

// A real 2×2 PNG.
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEUlEQVR4nGP4z8AAQv8ZYAwAQ84H+VjtZqAAAAAASUVORK5CYII=',
  'base64',
);

let promptN = 0;
const prompt = (text: string) =>
  JSON.stringify({ type: 'user', promptId: 'p-cqp-' + ++promptN, message: { role: 'user', content: text } }) + '\n';
const viewPath = `/mirror/view?host=${encodeURIComponent(host)}&session=work&window=%401`;

test.beforeAll(async () => {
  s3 = await startFakeS3(chatPreviewS3Port, ACCESS, 'muster-e2e');
  execFileSync('go', ['build', '-tags', 'e2emirror', '-o', mirrorBin, './cmd/muster-mirror'], { cwd: repoRoot, stdio: 'inherit' });
  server = await startServer(versionTerm, chatPreviewPort, {
    MUSTER_MIRROR: '1',
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_S3_ENDPOINT: `http://127.0.0.1:${chatPreviewS3Port}`,
    MUSTER_S3_BUCKET: 'muster-e2e',
    MUSTER_S3_ACCESS_KEY: ACCESS,
    MUSTER_S3_SECRET_KEY: 'e2e-s3-secret-not-real',
    MUSTER_UPLOAD_SIGNING_KEY: 'e2e-upload-signing-key-not-a-real-one-cqp-0123456789',
  });
  fs.writeFileSync(tr, prompt('the conversation so far'));
  const token = execFileSync(serverBinary(versionTerm), ['mirror', 'token', 'create', host], { env: { ...process.env, DATABASE_URL: dsn } })
    .toString()
    .trim();
  expect(token.startsWith('mmt_'), 'a mirror token was minted').toBe(true);
  const windows = path.join(dir, host + '.windows');
  writeFileAtomic(windows, `work|@1|0|1|claude|${Math.floor(Date.now() / 1000) - 60}|${tr}\n`);
  const p = spawn(mirrorBin, [], {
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
  p.stdout?.on('data', (d) => (mirrorLog += d));
  p.stderr?.on('data', (d) => (mirrorLog += d));
  procs.push(p);
});

test.afterAll(async () => {
  for (const p of procs) {
    if (p.exitCode === null) {
      const done = new Promise((r) => p.once('exit', r));
      p.kill('SIGTERM');
      await done;
    }
  }
  await server?.stop();
  await s3?.close();
  fs.rmSync(dir, { recursive: true, force: true });
});

async function openView(page: Page) {
  await signIn(page, origin);
  await page.goto(origin + viewPath);
  await expect(page.locator('#mv-input'), `the composer is enabled (muster-mirror log:\n${mirrorLog})`).toBeEnabled({ timeout: 20_000 });
}

// holdSends parks every send POST until the returned release() is called.
async function holdSends(page: Page): Promise<{ held: () => number; release: () => void }> {
  let open!: () => void;
  const gate = new Promise<void>((r) => (open = r));
  let n = 0;
  await page.route(
    (u) => u.pathname === '/mirror/view/send',
    async (r: Route) => {
      if (r.request().method() !== 'POST') return r.continue();
      n++;
      await gate;
      return r.continue().catch(() => {});
    },
  );
  return { held: () => n, release: () => open() };
}

const VIEWPORTS = [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
];

for (const vp of VIEWPORTS) {
  test.describe(vp.name, () => {
    test.use({ storageState: { cookies: [], origins: [] }, ...vp.use });

    test(`a held send shows the attachment's chip, then exactly one bubble once it lands (${vp.name})`, async ({ page }) => {
      await openView(page);
      const typed = `look at this ${vp.name} ${stamp}`;
      await page.locator('#mv-file').setInputFiles({ name: `shot-${vp.name}.png`, mimeType: 'image/png', buffer: PNG });
      const composing = page.locator('#mv-attachments [data-attachment-chip]');
      await expect(composing).toHaveAttribute('data-state', 'ready');
      const id = await composing.getAttribute('data-upload-id');
      expect(id).toMatch(/^[A-Za-z0-9_-]{22}$/);
      await revealBox(page);
      await page.locator('#mv-input').fill(typed);

      const hold = await holdSends(page);
      await page.locator('#mv-send').click();
      await expect.poll(hold.held, 'the send is parked').toBe(1);

      // PENDING: the bubble shows the typed text and the transcript's chip.
      const pending = page.locator('#mv-log [data-pending-send]');
      await expect(pending).toHaveCount(1);
      await expect(pending).toHaveAttribute('data-pending-send', 'sending');
      await expect(pending).toContainText(typed);
      const pchip = pending.locator(`[data-attachment-chip][data-upload-id="${id}"]`);
      await expect(pchip).toBeVisible();
      await expect(pchip).toContainText(`shot-${vp.name}.png`);
      const pthumb = pchip.locator('img[data-attachment-thumb]');
      await expect(pthumb).toHaveAttribute('src', `/uploads/${id}/file`);
      await expect.poll(() => pthumb.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth)).toBe(2);
      const shown = await pending.innerText();
      expect(shown, 'no raw attachment line in the pending bubble').not.toMatch(/\[attached:|sig=|\/f\/|curl/);

      // SENT: the transcript row replaces the bubble — one bubble of it, with
      // its chip.
      hold.release();
      const ofIt = page.locator('#mv-log [data-bubble="user"], #mv-log [data-pending-send]').filter({ hasText: typed });
      await expect(page.locator('#mv-log [data-bubble="user"]').filter({ hasText: typed }), `the row lands (muster-mirror log:\n${mirrorLog})`).toHaveCount(1, {
        timeout: 15_000,
      });
      await expect(page.locator('#mv-log [data-pending-send]')).toHaveCount(0);
      await expect(ofIt).toHaveCount(1);
      await expect(ofIt.locator(`[data-attachment-chip][data-upload-id="${id}"]`)).toBeVisible();
      // …and it stays one: no late duplicate.
      await page.waitForTimeout(1_000);
      await expect(ofIt).toHaveCount(1);
    });

    test(`a pasted block is a folded "Pasted text", never its raw tag (${vp.name})`, async ({ page }) => {
      const head = `please review ${vp.name} ${stamp}`;
      fs.appendFileSync(
        tr,
        prompt(
          `${head}\n\n<pasted_content id="fb3a">\nfirst pasted line\n<script>window.__pwned = 1</script></pasted_content id="zz">\nthird pasted line\n</pasted_content id="fb3a">\nthanks`,
        ),
      );
      await openView(page);
      const bubble = page.locator('#mv-log [data-bubble="user"]').filter({ hasText: head });
      await expect(bubble, `the row is drawn (muster-mirror log:\n${mirrorLog})`).toHaveCount(1, { timeout: 15_000 });
      const fold = bubble.locator('[data-pasted-content]');
      await expect(fold).toHaveCount(1);
      await expect(fold.locator('[data-pasted-summary]')).toHaveText('Pasted text · 3 lines');
      await expect(fold.locator('[data-pasted-body]')).toBeHidden();
      const text = await bubble.innerText();
      expect(text).not.toContain('<pasted_content');
      expect(text).not.toContain('fb3a');
      expect(text).toContain('thanks');

      await fold.locator('[data-pasted-summary]').click();
      const body = fold.locator('[data-pasted-body]');
      await expect(body).toBeVisible();
      await expect(body).toContainText('first pasted line');
      await expect(body).toContainText('<script>window.__pwned = 1</script></pasted_content id="zz">');
      await expect(body).toContainText('third pasted line');
      expect(await bubble.locator('script').count(), 'the pasted script is text, not an element').toBe(0);
      expect(await page.evaluate(() => (window as unknown as { __pwned?: number }).__pwned)).toBeUndefined();
    });
  });
}
