import http from 'node:http';
import { execFileSync } from 'node:child_process';
import { Page, request as pwRequest } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { createFakeRuntime } from '../lib/fakeruntime';
import { signIn } from '../lib/signin';
import { chiefAttachFakePort, chiefAttachPort, chiefAttachS3Port, dsn, repoRoot, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { FakeS3, startFakeS3 } from '../lib/fakes3';

// ATTACHING A FILE IN THE CHIEF'S CHAT (internal/api chief_attach.go; ui
// attach.go's chatAttach; docs/uploads.md "The chief's chat"), in a real
// browser at a phone's and a desktop's size, against a real muster-server
// with an upload store (a FAKE S3, lib/fakes3) and a chief whose turns go to a
// fake runtime played by this file (the e2eterm build's
// MUSTER_E2E_AGENT_ENDPOINT, as tests/chief-reply-push.spec.ts does).
//
//   - the chief's chat draws the composer's paperclip; a file attached shows
//     its chip (a thumbnail for an image), and Send delivers the typed words
//     and the file's line to the chief — whose signed link, fetched with no
//     session as the chief fetches it, serves the file's bytes;
//   - a file over the cap and an empty file are refused with the composer's
//     own words, and nothing is sent;
//   - × before Send takes the file off and ends its link: the message goes
//     without it.
//
// ⚠ WHAT IS PLAYED: the model (the fake runtime records what the chief is
// sent) and the object store. The chat, its socket, the upload route, the
// signed link and the chief's send door are muster's own. The composer's
// upload route refuses no file TYPE (any type is stored, typed from its bytes),
// so the refusals here are the two the route makes: too large, and empty.

const origin = `http://localhost:${chiefAttachPort}`;
const stamp = Date.now().toString(36);
const chiefName = 'e2e-attach-chief-' + stamp;
const chiefToken = 'e2e-attach-chief-token-not-a-real-one-' + stamp;
const ACCESS = 'e2e-s3-access-not-real';
const MAX = 65536;
let server: Running | undefined;
let runtime: http.Server | undefined;
let s3: FakeS3 | undefined;
let chiefMade = false;

// What the chief was sent: the text of the last message of each turn's input.
const sent: string[] = [];

// A real 2×2 PNG.
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEUlEQVR4nGP4z8AAQv8ZYAwAQ84H+VjtZqAAAAAASUVORK5CYII=',
  'base64',
);
const LINK = /(http:\/\/localhost:\d+\/f\/([A-Za-z0-9_-]{22})\?exp=\d+&sig=[A-Za-z0-9_-]{43})/;

const sse = (type: string, data: Record<string, unknown>) => `event: ${type}\ndata: ${JSON.stringify({ type, ...data })}\n\n`;

// textOf is one input item's text, whether its content is a string or parts.
const textOf = (c: unknown): string =>
  typeof c === 'string' ? c : Array.isArray(c) ? c.map((p: { text?: string }) => p?.text ?? '').join('') : '';

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

test.beforeAll(async ({ browser }) => {
  test.setTimeout(180_000);
  s3 = await startFakeS3(chiefAttachS3Port, ACCESS, 'muster-e2e');
  runtime = createFakeRuntime((req, res) => {
    let body = '';
    req.on('data', (d) => (body += d));
    req.on('end', () => {
      if (req.method === 'GET' && (req.url || '') === '/models') {
        res.setHeader('Content-Type', 'application/json');
        return res.end(JSON.stringify({ data: [{ id: 'deepseek/deepseek-v3', name: 'deepseek/deepseek-v3' }] }));
      }
      if (req.method !== 'POST' || !(req.url || '').endsWith('/v1/responses')) {
        res.statusCode = 404;
        return res.end();
      }
      const msgs = (JSON.parse(body).input ?? []).filter((i: { type?: string }) => i.type === 'message');
      sent.push(msgs.length ? textOf(msgs[msgs.length - 1].content) : '');
      const text = 'got it';
      res.setHeader('Content-Type', 'text/event-stream');
      res.write(sse('response.output_text.delta', { delta: text, output_index: 0 }));
      res.end(sse('response.completed', { response: { status: 'completed', output: [{ type: 'message', role: 'assistant', content: [{ type: 'output_text', text }] }] } }));
    });
  });
  await new Promise<void>((r) => runtime!.listen(chiefAttachFakePort, '127.0.0.1', () => r()));
  server = await startServer(versionTerm, chiefAttachPort, {
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'exec true',
    MUSTER_AGENT_OPENROUTER_KEY: 'sk-or-v1-FAKE-e2e-not-a-real-key',
    MUSTER_E2E_AGENT_ENDPOINT: `http://127.0.0.1:${chiefAttachFakePort}`,
    MUSTER_E2E_OPENROUTER_MODELS: `http://127.0.0.1:${chiefAttachFakePort}/models`,
    MUSTER_S3_ENDPOINT: `http://127.0.0.1:${chiefAttachS3Port}`,
    MUSTER_S3_BUCKET: 'muster-e2e',
    MUSTER_S3_ACCESS_KEY: ACCESS,
    MUSTER_S3_SECRET_KEY: 'e2e-s3-secret-not-real',
    MUSTER_UPLOAD_SIGNING_KEY: 'e2e-chief-attach-signing-key-not-a-real-one-0123',
    MUSTER_UPLOAD_MAX_BYTES: String(MAX),
  });
  // Signed in before the chief exists (as tests/chief-reply-push.spec.ts
  // does): the session is cached for every test of this file.
  const signer = await browser.newContext({ storageState: { cookies: [], origins: [] } });
  try {
    await signIn(await signer.newPage(), origin);
  } finally {
    await signer.close();
  }
  fix('chief', '1', chiefName, chiefToken);
  chiefMade = true;
});

test.afterAll(async () => {
  try {
    if (chiefMade) fix('rmagent', '1', chiefName);
  } finally {
    await server?.stop();
    await new Promise<void>((r) => (runtime ? runtime.close(() => r()) : r()));
    await s3?.close();
  }
});

test.afterEach(async ({}, info) => {
  if (info.status === info.expectedStatus) return;
  console.log('server log (tail):', (server?.log() ?? '').split('\n').slice(-40).join('\n'));
});

// fetchNoCookies is what the chief does with the link: a plain GET.
async function fetchNoCookies(url: string) {
  const ctx = await pwRequest.newContext();
  const r = await ctx.get(url, { maxRedirects: 0 });
  const out = { status: r.status(), body: await r.body() };
  await ctx.dispose();
  return out;
}

async function openChief(page: Page) {
  await signIn(page, origin);
  await page.goto(origin + '/agents/' + chiefName);
  await expect(page.locator('#chat-form')).toBeVisible({ timeout: 20_000 });
  await expect(page.locator('#chat-attach')).toBeVisible();
}

const chips = (page: Page) => page.locator('#chat-attachments [data-attachment-chip]');
const marker = () => 'MARK-' + Math.random().toString(36).slice(2, 10);
// sentWith is the message the chief was sent that holds mark ('' for none).
const sentWith = (mark: string) => sent.find((t) => t.includes(mark)) ?? '';

for (const size of [
  { name: 'phone', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true },
  { name: 'desktop', viewport: { width: 1280, height: 900 }, hasTouch: false, isMobile: false },
]) {
  test.describe(`the chief's chat on a ${size.name}`, () => {
    test.use({ viewport: size.viewport, hasTouch: size.hasTouch, isMobile: size.isMobile, storageState: { cookies: [], origins: [] } });

    test('an attached file is previewed, sent with the message, and the chief can fetch its bytes', async ({ page }) => {
      await openChief(page);
      const btn = page.locator('#chat-attach');
      await expect(btn).toHaveAttribute('aria-label', 'Attach a file');
      await page.locator('#chat-file').setInputFiles({ name: 'screen shot.png', mimeType: 'image/png', buffer: PNG });
      await expect(chips(page)).toHaveCount(1);
      const chip = chips(page).first();
      await expect(chip).toHaveAttribute('data-state', 'ready');
      await expect(chip).toContainText('screen_shot.png');
      await expect(chip).toContainText('image/png');
      // The preview: a real thumbnail, through the owner's route.
      const thumb = chip.locator('img[data-attachment-thumb]');
      await expect(thumb).toHaveAttribute('src', /^\/uploads\/[A-Za-z0-9_-]{22}\/file$/);
      await expect.poll(() => thumb.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth)).toBe(2);
      const id = (await chip.getAttribute('data-upload-id')) || '';
      // No signed link anywhere on the composer.
      expect(await page.locator('#chat-input').inputValue()).toBe('');
      expect(await page.locator('#chat-form').innerHTML()).not.toMatch(/sig=|\/f\//);

      const mark = marker();
      await page.locator('#chat-input').fill('look at this ' + mark);
      await page.locator('#chat-send').click();
      await expect.poll(() => sentWith(mark), { message: 'the chief is sent the message', timeout: 20_000 }).not.toBe('');
      const msg = sentWith(mark);
      const m = LINK.exec(msg);
      expect(m, `a signed link in what the chief was sent: ${msg}`).not.toBeNull();
      const [, link, linkID] = m!;
      expect(linkID).toBe(id);
      expect(msg).toContain(`look at this ${mark}\n[attached: screen_shot.png (image/png, ${PNG.length} B) ${link} — download with curl -sSfo screen_shot.png '${link}']`);
      await expect(chips(page), 'the composer is cleared of what was sent').toHaveCount(0);

      // The chief fetches the link with no session: the file's bytes.
      const got = await fetchNoCookies(link);
      expect(got.status).toBe(200);
      expect(Buffer.compare(got.body, PNG)).toBe(0);

      // The transcript draws the chip, never the link.
      const tchip = page.locator(`#chat-log [data-attachment-chip][data-upload-id="${id}"]`);
      await expect(tchip.first()).toBeVisible({ timeout: 15_000 });
      expect(await page.locator('#chat-log').innerHTML()).not.toMatch(/sig=|\/f\/|curl/);
    });

    test('a file over the cap and an empty file are refused in plain words, and nothing is sent', async ({ page }) => {
      await openChief(page);
      const note = page.locator('#chat-attach-note');
      const before = sent.length;
      const stored = () => [...s3!.objects.keys()].filter((k) => k.startsWith('uploads/')).length;
      const objects = stored();
      const bubbles = await page.locator('#chat-log [data-bubble="user"]').count();

      await page.locator('#chat-file').setInputFiles({ name: 'big.bin', mimeType: 'application/octet-stream', buffer: Buffer.alloc(MAX + 1, 0xff) });
      await expect(note).toHaveText('That file is too large to attach.');
      await expect(note).toBeVisible();
      await expect(chips(page)).toHaveCount(0);

      await page.locator('#chat-file').setInputFiles({ name: 'empty.txt', mimeType: 'text/plain', buffer: Buffer.alloc(0) });
      await expect(note).toHaveText('That file is empty, so there was nothing to attach.');
      await expect(chips(page)).toHaveCount(0);

      // Send with nothing typed and nothing attached sends nothing.
      await page.locator('#chat-send').click();
      await page.waitForTimeout(1500);
      expect(sent.length, 'the chief was sent nothing').toBe(before);
      await expect(page.locator('#chat-log [data-bubble="user"]')).toHaveCount(bubbles);
      // Nothing is kept in the store for either refusal.
      expect(stored(), 'no object was kept for a refused file').toBe(objects);
    });

    test('× before Send takes the file off, ends its link, and the message goes without it', async ({ page }) => {
      await openChief(page);
      await page.locator('#chat-file').setInputFiles({ name: 'removed.png', mimeType: 'image/png', buffer: PNG });
      await expect(chips(page)).toHaveCount(1);
      await expect(chips(page).first()).toHaveAttribute('data-state', 'ready');
      const id = (await chips(page).first().getAttribute('data-upload-id')) || '';
      expect(id).not.toBe('');
      await chips(page).first().getByRole('button', { name: 'Remove attachment' }).click();
      await expect(chips(page)).toHaveCount(0);
      await expect(page.locator('#chat-attachments')).toBeHidden();
      await expect.poll(() => s3!.log.includes(`DELETE /muster-e2e/uploads/${id}`), { message: 'its object is deleted' }).toBe(true);

      const mark = marker();
      await page.locator('#chat-input').fill('no file this time ' + mark);
      await page.locator('#chat-send').click();
      await expect.poll(() => sentWith(mark), { message: 'the chief is sent the message', timeout: 20_000 }).not.toBe('');
      expect(sentWith(mark)).not.toContain('[attached:');
      expect(sentWith(mark)).not.toContain(id);
    });
  });
}
