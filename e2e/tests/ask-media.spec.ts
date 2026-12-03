import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import type { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { askMediaConnectPort, askMediaPort, askMediaS3Port, dsn, repoRoot, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { FakeS3, startFakeS3 } from '../lib/fakes3';

// AN AGENT'S ASK CARRYING AN IMAGE (internal/api ask_media.go,
// docs/attention.md "Attachments and context"), in a real browser against a
// real muster-server whose upload store is a FAKE S3 played by this file:
//
//   the agent's pod sends a PNG to POST /agent/ask-attachments on the connect
//   door with its own token (what `ccd ask-attach` does) → attention_ask over
//   /mcp with attachment_ids and a context → on /attention the ask's feed
//   card shows the thumbnail (loaded, through the authorised route) and the
//   why, on a phone, a tablet and a desktop; tapping the thumbnail opens the
//   full-size image in the page's own viewer (no navigation, no new tab),
//   served image/png to the signed-in session, without toggling the card;
//   /attention/asks/<id> (the same card, expanded) shows them too — and the
//   same URL without a session is refused.
//
// AND A PDF (internal/ui pdf_viewer.go): a 3-page PDF (e2e/testdata/
// three-pages.pdf, each page a dark band and its number) is drawn by pdf.js on
// the device: its thumbnail is page 1 on a canvas with "3 pages"; a tap opens
// the viewer IN the page (the URL does not move, no tab opens, the document is
// not reloaded) at "1 / 3"; a swipe (touch) or → (desktop) goes to page 2;
// only the page shown and its neighbours are held; Back closes it and leaves
// the page where it was.
//
// 🔴 RED AT origin/main: there attention_ask has no attachment_ids (the call
// answers a tool error for the unknown argument) and no ask draws media.

const origin = `http://localhost:${askMediaPort}`;
const connectURL = `http://127.0.0.1:${askMediaConnectPort}`;
const stamp = Date.now().toString(36);
const agentName = 'e2e-askmedia-' + stamp;
const agentToken = 'e2e-askmedia-agent-token-not-a-real-one-' + stamp;
const ACCESS = 'e2e-askmedia-s3-access-not-real';

// A 3-page PDF (see the header).
const PDF = fs.readFileSync(path.join(repoRoot, 'e2e/testdata/three-pages.pdf'));

// A real 2×2 PNG.
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEUlEQVR4nGP4z8AAQv8ZYAwAQ84H+VjtZqAAAAAASUVORK5CYII=',
  'base64',
);

let server: Running | undefined;
let s3: FakeS3 | undefined;
let agentMade = false;
// Every ask this file files, removed in afterAll: other specs read owner 1's
// asks by literal id.
const asks: number[] = [];
const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  s3 = await startFakeS3(askMediaS3Port, ACCESS, 'muster-e2e');
  server = await startServer(versionTerm, askMediaPort, {
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x4d).toString('base64'),
    MUSTER_CONNECT_PORT: String(askMediaConnectPort),
    MUSTER_AGENT_CONNECT_URL: connectURL,
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_S3_ENDPOINT: `http://127.0.0.1:${askMediaS3Port}`,
    MUSTER_S3_BUCKET: 'muster-e2e',
    MUSTER_S3_ACCESS_KEY: ACCESS,
    MUSTER_S3_SECRET_KEY: 'e2e-askmedia-s3-secret-not-real',
    MUSTER_UPLOAD_SIGNING_KEY: 'e2e-askmedia-signing-key-not-a-real-one-0123456789',
  });
  fix('agent', '1', agentName, agentToken);
  agentMade = true;
});

test.afterAll(async () => {
  try {
    for (const id of asks) fix('rmask', '1', String(id));
    if (agentMade) fix('cleanup', '1', agentName);
  } finally {
    await server?.stop();
    await s3?.close();
  }
});

async function mcpCall(name: string, args: Record<string, unknown>): Promise<string> {
  const r = await fetch(connectURL + '/mcp', {
    method: 'POST',
    headers: { 'X-Muster-Token': agentToken, 'Content-Type': 'application/json', Accept: 'application/json, text/event-stream' },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } }),
  });
  expect(r.status, 'the /mcp door answered').toBe(200);
  const j = (await r.json()) as { result?: { content: { text: string }[]; isError?: boolean }; error?: unknown };
  expect(j.error, JSON.stringify(j.error)).toBeUndefined();
  expect(j.result!.isError, j.result!.content[0].text).toBeFalsy();
  return j.result!.content[0].text;
}

// fileAsk is a new ask by the agent carrying one file (sent as the pod's
// `ccd ask-attach` would; the PNG unless told) and a context: its id, the
// file's route, the why.
async function fileAsk(tag: string, file = { name: 'screen.png', body: PNG, type: 'image/png' }): Promise<{ id: number; fileURL: string; why: string }> {
  const up = await fetch(connectURL + '/agent/ask-attachments?filename=' + file.name, {
    method: 'POST',
    headers: { 'X-Muster-Token': agentToken, 'Content-Type': 'application/octet-stream' },
    body: file.body,
  });
  expect(up.status, await up.clone().text()).toBe(201);
  const rec = (await up.json()) as { id: string; type: string };
  expect(rec.type).toBe(file.type);
  const why = `Checking the new header (${tag}) before I ship it`;
  const text = await mcpCall('attention_ask', { question: `Does the header look right? (${tag})`, options: ['ship it', 'fix it'], attachment_ids: [rec.id], context: why });
  const id = (JSON.parse(text) as { id: number }).id;
  asks.push(id);
  return { id, fileURL: `/attention/asks/${id}/attachments/${rec.id}`, why };
}

// THE CARD FEED (#768): the ask's Open card carries the thumbnail and the why
// in its slots, at a phone and a desktop width; tapping the thumbnail opens the
// full-size image and does NOT toggle the card (the card's script ignores a
// tap on media); the ask's own page — the same card, expanded — carries them
// too.
// stayPut arms the checks that a tap stayed in the page: a mark on the window
// (gone if the document reloads), the URL, the scroll and every new page.
async function stayPut(page: Page): Promise<() => Promise<void>> {
  let opened = 0;
  const onPage = () => { opened++; };
  page.context().on('page', onPage);
  page.on('popup', onPage);
  await page.evaluate(() => { (window as unknown as { __stay: number }).__stay = 1; });
  const url0 = page.url();
  const y0 = await page.evaluate(() => window.scrollY);
  return async () => {
    expect(page.url(), 'the tap navigated').toBe(url0);
    expect(await page.evaluate(() => (window as unknown as { __stay?: number }).__stay), 'the document was reloaded').toBe(1);
    expect(await page.evaluate(() => window.scrollY), 'the page moved').toBe(y0);
    expect(opened, 'a new tab or window opened').toBe(0);
    page.context().off('page', onPage);
    page.off('popup', onPage);
  };
}

// inked is how many of a canvas's pixels are dark (the page's band and its
// number), and how many it has: a blank or white canvas has none dark.
async function inked(canvas: Locator): Promise<{ dark: number; all: number }> {
  return canvas.evaluate((c: HTMLCanvasElement) => {
    const d = c.getContext('2d')!.getImageData(0, 0, c.width, c.height).data;
    let dark = 0;
    for (let i = 0; i < d.length; i += 4) if (d[i + 3] > 200 && d[i] + d[i + 1] + d[i + 2] < 384) dark++;
    return { dark, all: d.length / 4 };
  });
}

const viewports = [
  { name: 'phone 390×844', touch: true, use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'tablet 1280×800', touch: true, use: { viewport: { width: 1280, height: 800 }, hasTouch: true, isMobile: true } },
  { name: 'desktop 1280×800', touch: false, use: { viewport: { width: 1280, height: 800 } } },
];

for (const vp of viewports) {
  test.describe(vp.name, () => {
    test.use(vp.use);
    test('an ask with an image shows its thumbnail on its feed card and its page; a tap opens it full size and leaves the card as it was', async ({ page }) => {
      test.setTimeout(90_000);
      const { id, fileURL, why } = await fileAsk(vp.name);
      await signIn(page, origin);
      await page.goto(origin + '/attention');
      const card = page.locator(`#ask-${id}`);
      const thumb = card.locator('[data-ask-media-image] img');
      await expect(thumb).toBeVisible();
      await expect(thumb).toHaveAttribute('src', fileURL);
      await expect.poll(() => thumb.evaluate((e: HTMLImageElement) => e.complete && e.naturalWidth), { timeout: 10_000 }).toBe(2);
      await expect(card.locator('[data-ask-why="agent"]')).toContainText(why);
      await expect(card.locator('[data-ask-media-image]')).toHaveCount(1);

      // A tap on the thumbnail opens the full-size image in the shared
      // viewer (not a new tab), and the card is not toggled by it.
      const before = await card.getAttribute('data-expanded');
      const url0 = page.url();
      const stayed = await stayPut(page);
      if (vp.touch) await card.locator('[data-ask-media-image]').tap();
      else await card.locator('[data-ask-media-image]').click();
      const viewer = page.locator('[data-image-viewer-dialog]');
      await expect(viewer).toBeVisible();
      await expect(viewer.locator('img').first()).toHaveAttribute('src', fileURL);
      await expect.poll(() => viewer.locator('img').first().evaluate((e: HTMLImageElement) => e.complete && e.naturalWidth), { timeout: 10_000 }).toBe(2);
      const served = await page.request.get(origin + fileURL);
      expect(served.status()).toBe(200);
      expect(served.headers()['content-type']).toBe('image/png');
      expect(Buffer.compare(await served.body(), PNG)).toBe(0);
      // Back closes the viewer and stays on the Asks page.
      await expect(viewer.locator('[data-image-viewer-download]')).toHaveAttribute('href', fileURL);
      await page.goBack();
      await expect(viewer).toBeHidden();
      expect(page.url(), 'Back left the page').toBe(url0);
      await stayed();
      // So does Esc, and the entry it pushed is popped (one Back is not spent).
      await card.locator('[data-ask-media-image]').click();
      await expect(viewer).toBeVisible();
      await page.keyboard.press('Escape');
      await expect(viewer).toBeHidden();
      expect(page.url()).toBe(url0);
      await page.waitForTimeout(300);
      expect(await card.getAttribute('data-expanded'), 'a tap on the thumbnail toggled the card').toBe(before);

      // The ask's own page: the same card, expanded, with the same media.
      await page.goto(origin + `/attention/asks/${id}`);
      const pageThumb = page.locator('#ask-page [data-ask-media-image] img');
      await expect(pageThumb).toBeVisible();
      await expect(pageThumb).toHaveAttribute('src', fileURL);
      await expect.poll(() => pageThumb.evaluate((e: HTMLImageElement) => e.complete && e.naturalWidth), { timeout: 10_000 }).toBe(2);
      await expect(page.locator('#ask-page [data-ask-why="agent"]')).toContainText(why);
      await expect(page.locator('#ask-page [data-ask-media-image]')).toHaveCount(1);
      // On the page the image is drawn LARGE (at most 20rem tall, its own
      // aspect), not as the feed's 56px thumbnail.
      await expect(pageThumb).toHaveClass(/(^| )max-h-80( |$)/);
      await expect(page.locator('#ask-page [data-ask-media-image]')).not.toHaveClass(/(^| )h-14( |$)/);

      // The same URL with no session is not the file.
      const anon = await fetch(origin + fileURL, { redirect: 'manual' });
      expect(anon.status, 'no session, no file').not.toBe(200);
      expect(Buffer.from(await anon.arrayBuffer()).includes(PNG.subarray(0, 8))).toBe(false);
    });

    test('an ask with a PDF shows page 1 as its thumbnail; a tap opens every page in the page, and Back closes it', async ({ page }) => {
      test.setTimeout(120_000);
      const { id, fileURL } = await fileAsk(vp.name + ' pdf', { name: 'carousels.pdf', body: PDF, type: 'application/pdf' });
      await signIn(page, origin);
      await page.goto(origin + '/attention');
      const card = page.locator(`#ask-${id}`);
      const item = card.locator('[data-ask-media-pdf]');
      await expect(item).toBeVisible();
      await expect(item).toHaveAttribute('href', fileURL);
      expect(await item.getAttribute('download'), 'the PDF is a download link').toBeNull();
      expect(await item.getAttribute('target'), 'the PDF opens a tab').toBeNull();

      // The thumbnail: page 1 drawn on the device, with the page count.
      await expect(item, 'page 1 never drew').toHaveAttribute('data-pdf-thumb-ready', '3', { timeout: 30_000 });
      await expect(item.locator('[data-pdf-pages]')).toHaveText('3 pages');
      const thumb = item.locator('[data-pdf-thumb-canvas]');
      await expect(thumb).toBeVisible();
      const t = await inked(thumb);
      expect(t.dark, 'the thumbnail is blank').toBeGreaterThan(0);
      expect(t.dark, 'the thumbnail is all ink').toBeLessThan(t.all);

      // A tap opens the viewer in the page at page 1 of 3.
      const before = await card.getAttribute('data-expanded');
      const stayed = await stayPut(page);
      if (vp.touch) await item.tap();
      else await item.click();
      const viewer = page.locator('[data-image-viewer-dialog]');
      await expect(viewer).toBeVisible();
      const count = viewer.locator('[data-image-viewer-count]');
      await expect(count).toHaveText('1 / 3', { timeout: 30_000 });
      const page1 = viewer.locator('[data-image-viewer-page="1"]');
      await expect.poll(async () => (await page1.count()) ? (await inked(page1)).dark : 0, { timeout: 20_000, message: 'page 1 never drew' }).toBeGreaterThan(0);
      await expect(viewer.locator('[data-image-viewer-download]')).toHaveAttribute('href', fileURL);

      // To page 2: a swipe on a touch screen, → on a desktop.
      if (vp.touch) {
        const box = (await viewer.locator('[data-image-viewer-slide]').first().boundingBox())!;
        const cdp = await page.context().newCDPSession(page);
        await cdp.send('Input.synthesizeScrollGesture', {
          x: Math.round(box.x + box.width / 2), y: Math.round(box.y + box.height / 2),
          xDistance: -Math.round(box.width * 0.7), yDistance: 0, gestureSourceType: 'touch', speed: 1600,
        });
        await cdp.detach();
      } else {
        await page.keyboard.press('ArrowRight');
      }
      await expect(count).toHaveText('2 / 3');
      const page2 = viewer.locator('[data-image-viewer-page="2"]');
      await expect.poll(async () => (await page2.count()) ? (await inked(page2)).dark : 0, { timeout: 20_000, message: 'page 2 never drew' }).toBeGreaterThan(0);
      // On to page 3: page 1, two away, is let go.
      await page.keyboard.press('ArrowRight');
      await expect(count).toHaveText('3 / 3');
      await expect(viewer.locator('[data-image-viewer-page="3"]')).toHaveCount(1, { timeout: 20_000 });
      await expect(page1).toHaveCount(0);

      // Back closes it and leaves the page where it was.
      await page.goBack();
      await expect(viewer).toBeHidden();
      await stayed();
      await page.waitForTimeout(300);
      expect(await card.getAttribute('data-expanded'), 'a tap on the PDF toggled the card').toBe(before);

      // The ask's own page draws it the same way.
      await page.goto(origin + `/attention/asks/${id}`);
      await expect(page.locator('#ask-page [data-ask-media-pdf]')).toHaveAttribute('data-pdf-thumb-ready', '3', { timeout: 30_000 });
    });
  });
}
