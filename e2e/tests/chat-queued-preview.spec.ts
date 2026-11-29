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
//      A long message the CLI records inside its paste wrapper (the fake's
//      .wrap-pastes) settles on its row the same way — not 30 s later
//      (pendingSentSettleMS) beside it, the duplicate before PR #1085.
//   2. The same message queued with the Queue button (muster's send queue):
//      its row and its whole-text popover show the chip, never the raw line.
//   3. A prompt Claude Code recorded inside its paste wrapper
//      (`<pasted_content id="…">…</pasted_content id="…">`) never shows the
//      raw tag: a long block (> 15 lines) inside a larger message is a folded
//      "Pasted text · N lines" that opens on a tap, a <script> in it text; a
//      wrapper around the WHOLE message is drawn inline, as typed (operator
//      decision, PR #1085).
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

    test(`a long message the CLI records wrapped settles on its row: one bubble, still one past the settle time (${vp.name})`, async ({ page }) => {
      // The fake records this window's pastes inside the CLI's paste wrapper.
      fs.writeFileSync(tr + '.wrap-pastes', '');
      try {
        // The page's clock, so the pending bubble's 30 s settle timer
        // (pendingSentSettleMS) can be passed without waiting it out.
        await page.clock.install();
        await openView(page);
        const head = `a long held message ${vp.name} ${stamp}`;
        const typed = head + '\n' + Array.from({ length: 40 }, (_, i) => `long line ${i + 1} of a message`).join('\n');
        await revealBox(page);
        await page.locator('#mv-input').fill(typed);
        const hold = await holdSends(page);
        await page.locator('#mv-send').click();
        await expect.poll(hold.held, 'the send is parked').toBe(1);
        await expect(page.locator('#mv-log [data-pending-send]')).toHaveCount(1);
        hold.release();

        const rowOf = page.locator('#mv-log [data-bubble="user"]').filter({ hasText: head });
        await expect(rowOf, `the wrapped row lands (muster-mirror log:\n${mirrorLog})`).toHaveCount(1, { timeout: 15_000 });
        // The row was recorded wrapped: the bubble matched it anyway, at once —
        // not 30 s later.
        await expect(page.locator('#mv-log [data-pending-send]'), 'the pending bubble settles on its wrapped row').toHaveCount(0, { timeout: 5_000 });
        const ofIt = page.locator('#mv-log [data-bubble="user"], #mv-log [data-pending-send]').filter({ hasText: head });
        await expect(ofIt).toHaveCount(1);
        expect(await rowOf.innerText()).not.toContain('pasted_content');
        await expect(rowOf.locator('[data-pasted-content]'), 'a whole-message wrap is drawn inline').toHaveCount(0);
        // Well past the settle point: still exactly one.
        await page.clock.fastForward(35_000);
        await expect(ofIt).toHaveCount(1);
      } finally {
        fs.rmSync(tr + '.wrap-pastes', { force: true });
      }
    });

    test(`a message queued with the Queue button shows the attachment's chip, in its row and its whole text (${vp.name})`, async ({ page }) => {
      // Claude Code busy: the send queue holds the message (send-queue.spec.ts).
      writeFileAtomic(tr + '.status', JSON.stringify({ status: 'busy', statusUpdatedAt: Date.now() }));
      try {
        await openView(page);
        const typed = `queued with a file ${vp.name} ${stamp}`;
        await page.locator('#mv-file').setInputFiles({ name: `queued-${vp.name}.png`, mimeType: 'image/png', buffer: PNG });
        const composing = page.locator('#mv-attachments [data-attachment-chip]');
        await expect(composing).toHaveAttribute('data-state', 'ready');
        const id = await composing.getAttribute('data-upload-id');
        await revealBox(page);
        await page.locator('#mv-input').fill(typed);
        const touch = vp.name === 'phone';
        const more = page.locator('#mv-send-more');
        const qbtn = page.locator('#mv-queue-send');
        if (touch) await more.tap();
        else await more.click();
        await expect(qbtn).toBeVisible();
        if (touch) await qbtn.tap();
        else await qbtn.click();
        await expect(page.locator('#mv-note')).toHaveText('Queued.');

        const row = page.locator('#mv-queue [data-queue-id]', { hasText: typed });
        await expect(row, `the row is listed (muster-mirror log:\n${mirrorLog})`).toHaveCount(1, { timeout: 15_000 });
        await expect(row).toHaveAttribute('data-queue-state', 'queued');
        const rchip = row.locator(`[data-attachment-chip][data-upload-id="${id}"]`).first();
        await expect(rchip).toBeVisible();
        await expect(rchip.locator('img[data-attachment-thumb]')).toHaveAttribute('src', `/uploads/${id}/file`);
        expect(await row.innerText(), 'no raw attachment line in the queued row').not.toMatch(/\[attached:|sig=|\/f\/|curl/);

        // The whole text: the chip again, no raw line.
        const opener = row.locator('[data-queue-full-open]');
        if (touch) await opener.tap();
        else await opener.click();
        const pop = row.locator('[data-queue-full]');
        await expect(pop).toBeVisible();
        await expect(pop).toContainText(typed);
        await expect(pop.locator(`[data-attachment-chip][data-upload-id="${id}"]`)).toBeVisible();
        expect(await pop.innerText(), 'no raw attachment line in the whole text').not.toMatch(/\[attached:|sig=|\/f\/|curl/);
      } finally {
        writeFileAtomic(tr + '.status', JSON.stringify({ status: 'idle', statusUpdatedAt: Date.now() }));
      }
    });

    test(`a long pasted block inside a message is a folded "Pasted text", never its raw tag (${vp.name})`, async ({ page }) => {
      const head = `please review ${vp.name} ${stamp}`;
      const filler = Array.from({ length: 18 }, (_, i) => `filler line ${i + 1}`).join('\n');
      fs.appendFileSync(
        tr,
        prompt(
          `${head}\n\n<pasted_content id="fb3a">\nfirst pasted line\n<script>window.__pwned = 1</script></pasted_content id="zz">\n${filler}\n</pasted_content id="fb3a">\nthanks`,
        ),
      );
      await openView(page);
      const bubble = page.locator('#mv-log [data-bubble="user"]').filter({ hasText: head });
      await expect(bubble, `the row is drawn (muster-mirror log:\n${mirrorLog})`).toHaveCount(1, { timeout: 15_000 });
      const fold = bubble.locator('[data-pasted-content]');
      await expect(fold).toHaveCount(1);
      await expect(fold.locator('[data-pasted-summary]')).toHaveText('Pasted text · 20 lines');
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
      await expect(body).toContainText('filler line 18');
      expect(await bubble.locator('script').count(), 'the pasted script is text, not an element').toBe(0);
      expect(await page.evaluate(() => (window as unknown as { __pwned?: number }).__pwned)).toBeUndefined();
    });

    test(`a message wrapped whole is drawn inline, as typed — no fold, no tag (${vp.name})`, async ({ page }) => {
      const head = `a long message ${vp.name} ${stamp}`;
      const lines = Array.from({ length: 30 }, (_, i) => `body line ${i + 1}`).join('\n');
      fs.appendFileSync(tr, prompt(`\n\n<pasted_content id="c0de">\n${head}\n${lines}\n</pasted_content id="c0de">\n`));
      await openView(page);
      const bubble = page.locator('#mv-log [data-bubble="user"]').filter({ hasText: head });
      await expect(bubble, `the row is drawn (muster-mirror log:\n${mirrorLog})`).toHaveCount(1, { timeout: 15_000 });
      await expect(bubble.locator('[data-pasted-content]')).toHaveCount(0);
      const text = await bubble.innerText();
      expect(text).not.toContain('pasted_content');
      expect(text).not.toContain('c0de');
      expect(text).toContain('body line 30');
    });
  });
}
