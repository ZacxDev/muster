import { execFileSync, spawn, ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { Browser, BrowserContext, Frame, Page } from '@playwright/test';

type Doc = Page | Frame;
import { test, expect } from '../lib/fixtures';
import { clsInit, readCls } from '../lib/cls';
import {
  binDir,
  dsn,
  previewChatAppPort,
  previewChatEdgePort,
  previewChatGatewayPort,
  previewChatMeshPort,
  previewChatOpenRouterPort,
  previewChatPort,
  previewChatSiblingPort,
  repoRoot,
} from '../lib/env';
import { cc, entryMatches, mirroredEntries, MirrorRig } from '../lib/mirrorhost';

// CHAT INSIDE A PREVIEW, END TO END (docs/ui-kit.md "<muster-chat>"), with the
// example app examples/finance-demo served as a preview. Real on the path:
// muster-server (preview chats ON, its management key a fixture file), the
// gateway (cmd/muster-preview) with the owner's viewer plugin token,
// muster-mirror -preview (only tmux played), the TLS edge, the example app
// (served as files by a tiny static server whose pid is window @1's pane), the
// UI kit's <muster-chat> and MusterKit.pdf() loaded live from muster, and
// muster's chat frame. FAKE: OpenRouter (key management and messages, on
// loopback: no real key, no real model) and DNS (every preview name resolves to
// the edge, as previews.spec.ts does).
//
// ⚠ muster is plain http on loopback here and the preview https: Chromium
// treats http://127.0.0.1 as potentially trustworthy, so the preview page may
// load kit.js from it and frame it (in production both are https).
const ZONE_HOST = 'preview.example.net';
const ZONE = `https://*.${ZONE_HOST}`;
const ENTRY = `https://w.${ZONE_HOST}/__muster/enter`;
const OWNER = '1';
const A = previewChatAppPort;
const B = previewChatSiblingPort;
const previewHost = /^https:\/\/p-([a-z2-7]{26})\.preview\.example\.net\//;
const MGMT = 'sk-or-mgmt-e2e-example-not-a-real-key';
const MINTED = 'sk-or-v1-e2e-minted-example-not-real';
const CITE = '[invoice-brightfield.pdf, p. 1]';
// The page's search_documents finds the Brightfield total on its invoice's
// second page (the sample's total is on p. 2), and the answer cites that hit.
const TOOL_CITE = 'The Brightfield invoice totals 412.50 USD [invoice-brightfield.pdf, p. 2].';

test.use({
  storageState: { cookies: [], origins: [] },
  ignoreHTTPSErrors: true,
  launchOptions: { args: [`--host-resolver-rules=MAP *.${ZONE_HOST} 127.0.0.1:${previewChatEdgePort}`] },
});

const keyDir = fs.mkdtempSync(path.join(os.tmpdir(), 'muster-e2e-pchat-'));
const keyFile = path.join(keyDir, 'openrouter-management-key');
const rig = new MirrorRig(previewChatPort, 'e2e-pchat', {
  MUSTER_PLUGINS: '1',
  MUSTER_PLUGIN_ORIGINS: ZONE,
  MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x5c).toString('base64'),
  MUSTER_OPENROUTER_PROVISIONING_KEY_FILE: keyFile,
  MUSTER_E2E_OPENROUTER_API: `http://127.0.0.1:${previewChatOpenRouterPort}`,
  // The model catalogue every pick and turn is checked against: the default
  // allowlist (MUSTER_PREVIEW_CHAT_MODELS) and the vision model.
  MUSTER_E2E_OPENROUTER_MODELS: `http://127.0.0.1:${previewChatOpenRouterPort}/models`,
});
const origin = rig.origin;
const names: string[] = [];
const procs: { name: string; p: ChildProcess; log: () => string }[] = [];
const edgeLog = path.join(rig.dir, 'edge.jsonl');
let pluginId = 0;
const gatewayBin = path.join(binDir, 'muster-preview');
const fixBin = path.join(binDir, 'previewfix');
const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();
const view = `/mirror/view?host=${encodeURIComponent(rig.host)}&session=work&window=${encodeURIComponent('@1')}`;
const buttonSrc = `/ui/mirror/preview-button?host=${encodeURIComponent(rig.host)}&session=work&window=${encodeURIComponent('@1')}`;

// --- the fake OpenRouter ------------------------------------------------------
// POST /v1/keys mints MINTED for the management key; POST /v1/messages answers
// as a model would, streamed: a question about a total asks the page's
// search_documents first, and the answer cites the hit it was handed.
const seen = {
  mints: [] as { auth: string; body: Record<string, unknown> }[],
  calls: [] as { auth: string; tools: string[]; model: string }[],
  images: [] as { auth: string; model: string; mediaType: string }[],
};
const CATALOGUE = ['deepseek/deepseek-v4.1-flash', 'google/gemini-2.5-flash-lite', 'openai/gpt-5-nano'];
const VISION = 'google/gemini-2.5-flash-lite';
// What the fake vision model reads off samples/receipt-image.png.
const IMAGE_FIELDS = { vendor: 'Pebble & Fern Cafe', date: '2026-04-12', total: '23.40', currency: 'EUR' };
let fakeOR: http.Server;

function sse(type: string, data: unknown): string {
  return `event: ${type}\ndata: ${JSON.stringify(data)}\n\n`;
}

async function streamText(res: http.ServerResponse, text: string) {
  res.writeHead(200, { 'Content-Type': 'text/event-stream' });
  res.write(sse('message_start', { type: 'message_start', message: { id: 'msg_e2e', model: 'example/model', usage: { input_tokens: 20, output_tokens: 0 } } }));
  res.write(sse('content_block_start', { type: 'content_block_start', index: 0, content_block: { type: 'text', text: '' } }));
  // In pieces, so the answer streams.
  for (const piece of text.match(/.{1,12}/g) ?? []) {
    res.write(sse('content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'text_delta', text: piece } }));
    await new Promise((r) => setTimeout(r, 30));
  }
  res.write(sse('content_block_stop', { type: 'content_block_stop', index: 0 }));
  res.write(sse('message_delta', { type: 'message_delta', delta: { stop_reason: 'end_turn' }, usage: { output_tokens: 12, cost: 0.0001 } }));
  res.end(sse('message_stop', { type: 'message_stop' }));
}

function streamToolUse(res: http.ServerResponse, id: string, name: string, input: unknown) {
  res.writeHead(200, { 'Content-Type': 'text/event-stream' });
  res.write(sse('message_start', { type: 'message_start', message: { id: 'msg_e2e_t', model: 'example/model', usage: { input_tokens: 20, output_tokens: 0 } } }));
  res.write(sse('content_block_start', { type: 'content_block_start', index: 0, content_block: { type: 'tool_use', id, name, input: {} } }));
  res.write(sse('content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'input_json_delta', partial_json: JSON.stringify(input) } }));
  res.write(sse('content_block_stop', { type: 'content_block_stop', index: 0 }));
  res.write(sse('message_delta', { type: 'message_delta', delta: { stop_reason: 'tool_use' }, usage: { output_tokens: 8, cost: 0.0001 } }));
  res.end(sse('message_stop', { type: 'message_stop' }));
}

type Block = { type: string; text?: string; content?: string; source?: { media_type: string } };
type Msg = { role: string; content: Block[] };

function startFakeOpenRouter(): Promise<void> {
  fakeOR = http.createServer((req, res) => {
    let raw = '';
    req.on('data', (d) => (raw += d));
    req.on('end', () => {
      const auth = req.headers.authorization ?? '';
      const body = raw ? JSON.parse(raw) : {};
      if (req.method === 'POST' && req.url === '/v1/keys') {
        seen.mints.push({ auth, body });
        if (auth !== `Bearer ${MGMT}`) return void res.writeHead(403).end('{"error":{"message":"not a management key"}}');
        res.writeHead(201, { 'Content-Type': 'application/json' });
        return void res.end(JSON.stringify({ data: { hash: 'e2e-hash-1', limit: body.limit }, key: MINTED }));
      }
      if (req.method === 'GET' && req.url === '/models') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        return void res.end(JSON.stringify({ data: CATALOGUE.map((id) => ({ id, name: id, context_length: 128000, pricing: { prompt: '0.0000001', completion: '0.0000004' } })) }));
      }
      if (req.method === 'POST' && req.url === '/v1/messages') {
        const msgs = body.messages as Msg[];
        const last = msgs[msgs.length - 1];
        const image = last.content.find((b) => b.type === 'image');
        if (image) {
          seen.images.push({ auth, model: String(body.model), mediaType: String(image.source?.media_type) });
          if (auth !== `Bearer ${MINTED}`) return void res.writeHead(401).end('{"error":{"type":"authentication_error","message":"bad key"}}');
          return void streamText(res, 'Read: ' + JSON.stringify(IMAGE_FIELDS));
        }
        const tools = ((body.tools ?? []) as { name: string }[]).map((t) => t.name);
        seen.calls.push({ auth, tools, model: String(body.model) });
        if (auth !== `Bearer ${MINTED}`) return void res.writeHead(401).end('{"error":{"type":"authentication_error","message":"bad key"}}');
        const result = last.content.find((b) => b.type === 'tool_result');
        if (result) {
          const hit = (JSON.parse(result.content ?? '{}').hits ?? [])[0] ?? {};
          return void streamText(res, `The Brightfield invoice totals 412.50 USD [${hit.document}, p. ${hit.page}].`);
        }
        const question = last.content.map((b) => b.text ?? '').join(' ');
        if (/total/i.test(question) && tools.includes('search_documents')) {
          return void streamToolUse(res, 'toolu_e2e_1', 'search_documents', { query: 'Brightfield total' });
        }
        return void streamText(res, `Five documents are loaded, among them ${CITE}.`);
      }
      res.writeHead(404).end();
    });
  });
  return new Promise((resolve) => fakeOR.listen(previewChatOpenRouterPort, '127.0.0.1', () => resolve()));
}

// --- the example app's static server ------------------------------------------
// Serves examples/finance-demo on both ports, with config.js naming this
// muster (the preview's start path carries no query).
const staticServer = `
const http = require('http'), fs = require('fs'), path = require('path');
const [root, muster, ...ports] = process.argv.slice(1);
const types = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript', '.mjs': 'text/javascript', '.css': 'text/css',
  '.pdf': 'application/pdf', '.csv': 'text/csv', '.json': 'application/json', '.png': 'image/png' };
for (const port of ports) {
  http.createServer((req, res) => {
    const u = new URL(req.url, 'http://x');
    if (u.pathname === '/config.js') { res.writeHead(200, { 'Content-Type': 'text/javascript' }); return res.end('window.MUSTER_URL = ' + JSON.stringify(muster) + ';'); }
    const p = path.normalize(path.join(root, u.pathname === '/' ? '/index.html' : u.pathname));
    if (!p.startsWith(root) || !fs.existsSync(p) || fs.statSync(p).isDirectory()) { res.writeHead(404); return res.end(); }
    res.writeHead(200, { 'Content-Type': types[path.extname(p)] || 'application/octet-stream' });
    fs.createReadStream(p).pipe(res);
  }).listen(Number(port), '127.0.0.1');
}
console.log('listening');
`;

function start(name: string, bin: string, args: string[], env: NodeJS.ProcessEnv, ready = ''): Promise<ChildProcess> {
  const p = spawn(bin, args, { env: { ...process.env, ...env }, stdio: ['ignore', 'pipe', 'pipe'] });
  let log = '';
  p.stdout?.on('data', (d) => (log += d));
  p.stderr?.on('data', (d) => (log += d));
  procs.push({ name, p, log: () => log });
  if (!ready) return Promise.resolve(p);
  return new Promise((resolve, reject) => {
    const t = setTimeout(() => reject(new Error(`${name} never said ${ready}:\n${log}`)), 20_000);
    p.stdout?.on('data', () => {
      if (log.includes(ready)) {
        clearTimeout(t);
        resolve(p);
      }
    });
    p.once('exit', (c) => {
      clearTimeout(t);
      reject(new Error(`${name} exited ${c}:\n${log}`));
    });
  });
}

const edgeTail = () => (fs.existsSync(edgeLog) ? fs.readFileSync(edgeLog, 'utf8').split('\n').slice(-12).join('\n') : '(no edge log)');
const allLogs = () => procs.map((x) => `--- ${x.name}:\n${x.log()}`).join('\n') + `\n--- muster-mirror:\n${rig.log}`;

async function until(what: string, ok: () => Promise<boolean>): Promise<void> {
  const deadline = Date.now() + 20_000;
  while (!(await ok().catch(() => false))) {
    if (Date.now() > deadline) throw new Error(`${what} never came up:\n${allLogs()}`);
    await new Promise((r) => setTimeout(r, 150));
  }
}

const tcpOpen = (port: number) =>
  new Promise<boolean>((resolve) => {
    const s = net.connect(port, '127.0.0.1');
    s.once('connect', () => (s.destroy(), resolve(true)));
    s.once('error', () => resolve(false));
  });

async function mintViewer(page: Page): Promise<string> {
  const name = 'e2e-pchat-' + Date.now().toString(36);
  names.push(name);
  const form = new URLSearchParams({ name, label: 'Previews', data_scope: 'example', origin: ZONE, entry_url: ENTRY });
  form.append('capability', 'viewer');
  const r = await page.request.post(origin + '/plugins', {
    headers: { Origin: origin, 'Content-Type': 'application/x-www-form-urlencoded' },
    data: form.toString(),
  });
  const html = await r.text();
  expect(r.status(), html.slice(0, 400)).toBe(200);
  const token = /id="minted-plugin-token"[^>]*>(mpl_[A-Za-z0-9_-]+)</.exec(html)?.[1];
  expect(token, 'a plugin token was minted').toBeTruthy();
  const self = await page.request.get(origin + '/plugin/v1/self', { headers: { Authorization: `Bearer ${token}` } });
  pluginId = ((await self.json()) as { plugin_id: number }).plugin_id;
  return token!;
}

test.beforeAll(async ({ browser }: { browser: Browser }) => {
  test.setTimeout(240_000);
  fs.writeFileSync(keyFile, MGMT + '\n', { mode: 0o600 });
  fs.mkdirSync(binDir, { recursive: true });
  execFileSync('go', ['build', '-o', gatewayBin, './cmd/muster-preview'], { cwd: repoRoot, stdio: 'inherit' });
  execFileSync('go', ['build', '-o', fixBin, './e2e/previewfix'], { cwd: repoRoot, stdio: 'inherit' });
  await startFakeOpenRouter();
  await rig.start();
  const appRoot = path.join(repoRoot, 'examples', 'finance-demo');
  const app = await start('example app', process.execPath, ['-e', staticServer, appRoot, origin, String(A), String(B)], {}, 'listening');

  const ctx = await browser.newContext();
  const page = await ctx.newPage();
  await rig.login(page);
  const token = await mintViewer(page);
  await ctx.close();

  const state = fs.mkdtempSync(path.join(rig.dir, 'gw-'));
  const tokens = path.join(rig.dir, 'plugin-tokens');
  fs.writeFileSync(tokens, token + '\n', { mode: 0o600 });
  const gwEnv = {
    MUSTER_URL: origin,
    MUSTER_PUBLIC_URL: origin,
    PLUGIN_TOKENS_FILE: tokens,
    PREVIEW_DOMAIN: ZONE_HOST,
    PREVIEW_LISTEN: `127.0.0.1:${previewChatGatewayPort}`,
    PREVIEW_MESH_LISTEN: `127.0.0.1:${previewChatMeshPort}`,
    STATE_DIR: state,
    PREVIEW_SIGNING_KEY: 'e2e-preview-chat-signing-key-not-a-real-one-0123456789',
  };
  const hostToken = execFileSync(gatewayBin, ['host-token', 'create', rig.host], { env: { ...process.env, ...gwEnv } })
    .toString()
    .split('\n')[0]
    .trim();
  const hostTokenFile = path.join(rig.dir, 'preview-token');
  fs.writeFileSync(hostTokenFile, hostToken + '\n', { mode: 0o600 });
  await start('muster-preview', gatewayBin, ['serve'], gwEnv);
  await until('the gateway', async () => (await fetch(`http://127.0.0.1:${previewChatMeshPort}/healthz`)).ok);
  await start('previewfix edge', fixBin, ['edge', '-listen', `127.0.0.1:${previewChatEdgePort}`, '-upstream', `127.0.0.1:${previewChatGatewayPort}`, '-log', edgeLog], {});
  await until('the edge', () => tcpOpen(previewChatEdgePort));

  const previewsJSON = path.join(rig.dir, 'previews.json');
  fs.writeFileSync(previewsJSON, JSON.stringify({ ports: [String(A), String(B)], offer: true }), { mode: 0o600 });
  const now = Math.floor(Date.now() / 1000);
  const tr = rig.transcript(cc.prompt('serve the finance demo') + cc.reply('It is listening.'), 'one');
  const windows = rig.transcript(`work|@1|1|1|claude|${now - 60}|${tr}\n`, 'windows');
  await rig.startHost({
    MUSTER_MIRROR_E2E_WINDOWS_FILE: windows,
    MUSTER_MIRROR_E2E_REFRESH: '300ms',
    MUSTER_MIRROR_E2E_PANE_PIDS: `@1=${app.pid}`,
    MUSTER_MIRROR_PREVIEW: '1',
    MUSTER_MIRROR_PREVIEW_URLS: `ws://127.0.0.1:${previewChatMeshPort}/v1/host`,
    MUSTER_MIRROR_PREVIEW_TOKEN_FILE: hostTokenFile,
    MUSTER_MIRROR_PREVIEW_FILE: previewsJSON,
  });
});

async function stopProc(p: ChildProcess): Promise<void> {
  if (p.exitCode !== null || p.signalCode !== null) return;
  const done = new Promise<boolean>((r) => p.once('exit', () => r(true)));
  p.kill('SIGTERM');
  const exited = await Promise.race([done, new Promise<boolean>((r) => setTimeout(() => r(false), 5_000))]);
  if (!exited) {
    p.kill('SIGKILL');
    await done;
  }
}

test.afterAll(async () => {
  try {
    for (const { p } of procs.reverse()) await stopProc(p);
    for (const n of names) fix('rmplugin', OWNER, n);
    await new Promise((r) => (fakeOR ? fakeOR.close(() => r(null)) : r(null)));
    fs.rmSync(keyDir, { recursive: true, force: true });
  } finally {
    await rig.stop();
  }
});

// ready signs in, waits for the host to report @1's offers, and opens the
// window's view with its Preview button.
async function ready(page: Page): Promise<void> {
  await rig.login(page);
  await expect
    .poll(
      async () =>
        mirroredEntries(await (await page.request.get(origin + '/ui/nav/agents')).text()).filter(
          (e) => e.state === 'online' && e.markup.includes(`host=${encodeURIComponent(rig.host)}&`) && entryMatches(e.markup, 'data-mirror-claude'),
        ).length,
      { message: `the Claude window listed\n${allLogs()}`, timeout: 20_000 },
    )
    .toBe(1);
  await expect
    .poll(async () => (await (await page.request.get(origin + buttonSrc)).text()).includes('id="preview-toggle"'), {
      message: `the host reported @1's offers\n${allLogs()}`,
      timeout: 30_000,
    })
    .toBe(true);
  await page.goto(origin + view);
  await expect(page.locator('#preview-panel')).toHaveAttribute('data-plugin', String(pluginId));
}

// sessionPage opens the gateway's session page in a tab of its own, from the
// Preview panel's New tab (a row's New tab opens a popup, which a framed
// session page's sandbox would hold back).
async function sessionPage(page: Page) {
  await page.locator('#preview-toggle').click();
  await expect(page.locator('#preview-panel')).toBeVisible();
  const [tab] = await Promise.all([page.context().waitForEvent('page'), page.locator('#preview-panel [data-preview-newtab]').click()]);
  await expect(tab.locator('h1'), allLogs()).toHaveText('Previews');
  return tab;
}
const rowOf = (scope: { locator: Page['locator'] }, port: number) => scope.locator('#list li', { hasText: `· :${port}` });

// openInTab clicks a row's New tab and answers the preview's page.
async function openInTab(ctx: BrowserContext, scope: { locator: Page['locator'] }, port: number): Promise<{ app: Page; id: string }> {
  const [app] = await Promise.all([ctx.waitForEvent('page'), rowOf(scope, port).locator('button[data-how="tab"]').click()]);
  await expect
    .poll(() => previewHost.test(app.url()), { message: `the new tab reached a preview (it is at ${app.url()})\n${edgeTail()}\n${allLogs()}`, timeout: 20_000 })
    .toBe(true);
  await expect(app.locator('h1')).toHaveText('Finance documents');
  return { app, id: previewHost.exec(app.url())![1] };
}

// chatFrame is muster's chat frame inside the preview's page (top-level, or
// itself in muster's Preview panel: page.frames() holds nested frames too).
async function chatFrame(page: Page): Promise<Frame> {
  let f: Frame | undefined;
  await expect
    .poll(() => (f = page.frames().find((x) => x.url().startsWith(origin + '/embed/preview-chat'))) !== undefined, { message: 'the chat frame', timeout: 20_000 })
    .toBe(true);
  return f!;
}

// previewFrame is the frame of the panel now showing the preview.
async function previewFrame(page: Page): Promise<{ frame: Frame; id: string }> {
  let found: Frame | undefined;
  await expect
    .poll(() => (found = page.frames().find((f) => previewHost.test(f.url()))) !== undefined, { message: `a frame on a preview host\n${edgeTail()}`, timeout: 20_000 })
    .toBe(true);
  return { frame: found!, id: previewHost.exec(found!.url())![1] };
}

const chatReady = (app: Doc) => expect(app.locator('.chat-col')).toHaveAttribute('data-chat-state', 'ready', { timeout: 20_000 });

// chatHeightInit records the chat box's (#chat) height at every layout from
// the moment it is parsed — before kit.js upgrades it and long before the
// chat is ready — so a box that grows or shrinks as the chat opens shows up
// as a second height. (CLS cannot see it: on a phone nothing is below the
// chat to move.)
const chatHeightInit = `(() => {
  window.__chatHeights = [];
  const watch = (el) => new ResizeObserver((es) => { for (const e of es) window.__chatHeights.push(Math.round(e.borderBoxSize?.[0]?.blockSize ?? e.contentRect.height)); }).observe(el);
  const find = () => { const el = document.getElementById('chat'); if (el) { watch(el); return true; } return false; };
  const mo = new MutationObserver(() => { if (find()) mo.disconnect(); });
  const start = () => { if (!find()) mo.observe(document.documentElement, { childList: true, subtree: true }); };
  if (document.documentElement) start(); else document.addEventListener('readystatechange', start, { once: true });
})();`;

// The frame's chat is muster's own chat client (agentChatScript in its
// preview mode): its composer is the agent chat's, by the agent chat's ids.
async function ask(f: Frame, q: string) {
  await expect(f.locator('#chat-input')).toBeEnabled();
  await f.locator('#chat-input').fill(q);
  await f.locator('#chat-send').click();
}

// streamWatch records, in the chat frame, the text of muster's client's
// streamed turn ([data-chat-turn]) at every change, so a reply that arrived
// in pieces shows as more than one length before its end.
async function streamWatch(f: Frame) {
  await f.evaluate(() => {
    const w = window as unknown as { __streamed: number[] };
    w.__streamed = [];
    const log = document.getElementById('chat-log')!;
    new MutationObserver(() => {
      // The turn's reply bubble (the client's ensureText), not its tool rows.
      const bs = log.querySelectorAll('[data-chat-turn] > div.rounded-2xl');
      const t = bs[bs.length - 1];
      if (t) w.__streamed.push((t.textContent ?? '').length);
    }).observe(log, { subtree: true, childList: true, characterData: true });
  });
}

// The only requests muster's chat frame may make once it is loaded: the
// preview door's four routes (internal/ui preview_chat.go).
const DOOR = /^\/embed\/preview-chat\/api\/(open|turn|model|read-image)$/;

const viewports = [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 } } },
];

test('the owner reads the sample documents in the example app and asks about them: the chat opens with no layout shift, streams an answer that cites a document, and a declared tool round-trips through the page (phone and desktop)', async ({ browser }) => {
  test.setTimeout(240_000);
  for (const vp of viewports) {
    const ctx = await browser.newContext({ ...vp.use, storageState: { cookies: [], origins: [] }, ignoreHTTPSErrors: true });
    try {
      await ctx.addInitScript(clsInit);
      await ctx.addInitScript(chatHeightInit);
      seen.images.length = 0; // this viewport's reads only
      // Every request and socket muster's chat frame makes (the page's own
      // load aside), for the door check at the end.
      const frameReqs: Promise<{ path: string; auth: string; cookie: string }>[] = [];
      const sockets: string[] = [];
      ctx.on('request', (req) => {
        let fr: Frame;
        try {
          fr = req.frame();
        } catch {
          return;
        }
        if (!fr.url().startsWith(origin + '/embed/preview-chat') || !['fetch', 'xhr', 'eventsource', 'other'].includes(req.resourceType())) return;
        frameReqs.push(req.allHeaders().then((h) => ({ path: new URL(req.url()).pathname, auth: h['authorization'] ?? '', cookie: h['cookie'] ?? '' })));
      });
      // Sockets of the PREVIEW's tab only (its frames, the chat's among
      // them): muster's own tab, the mirrored view, has a socket of its own.
      const anySockets: string[] = [];
      ctx.on('page', (p) =>
        p.on('websocket', (ws) => {
          anySockets.push(ws.url());
          if (previewHost.test(p.url())) sockets.push(ws.url());
        }),
      );
      const page = await ctx.newPage();
      await ready(page);
      const framed = await sessionPage(page);
      await expect(rowOf(framed, A), allLogs()).toHaveCount(1, { timeout: 30_000 });
      const { app } = await openInTab(ctx, framed, A);

      // THE CHAT OPENS IN PLACE: its box is sized before it is ready, so
      // nothing on the page moves while it opens: from the moment #chat is
      // parsed it has ONE height, the one it has once ready.
      await chatReady(app);
      const cls = await readCls(app);
      expect(cls.total, `[${vp.name}] layout shift while the chat opened: ${JSON.stringify(cls.shifts)}`).toBeLessThan(0.01);
      const heights = await app.evaluate(() => (window as unknown as { __chatHeights: number[] }).__chatHeights);
      const settled = await app.locator('#chat').evaluate((el) => Math.round(el.getBoundingClientRect().height));
      expect(heights.length, `[${vp.name}] CONTROL: the chat box's height was recorded`).toBeGreaterThan(0);
      expect(settled, `[${vp.name}] CONTROL: the chat box has a height`).toBeGreaterThan(100);
      expect([...new Set(heights)], `[${vp.name}] the chat box's heights from its first layout to ready`).toEqual([settled]);

      // THE DOCUMENTS: the samples load, their text is read with the kit's
      // pdf.js, and the fields are extracted.
      await app.locator('#load-samples').click();
      const row = app.locator('#doc-list [data-doc-id="invoice-brightfield-pdf"]');
      await expect(row.locator('[data-field="status"]')).toHaveAttribute('data-value', 'done', { timeout: 30_000 });
      await expect(row.locator('[data-field="kind"]')).toHaveAttribute('data-value', 'invoice');
      await expect(row.locator('[data-field="total"]')).toHaveAttribute('data-value', '412.50');
      await expect(row.locator('[data-field="currency"]')).toHaveAttribute('data-value', 'USD');
      await expect(row.locator('[data-field="pages"]')).toHaveAttribute('data-value', '2');
      await expect(row.locator('[data-field="vendor"]')).toHaveAttribute('data-value', /Brightfield/);
      await expect(app.locator('#doc-list [data-doc-id]')).toHaveCount(6);

      // THE SAMPLE IMAGE, READ BY AI: muster's vision model (the fake) reads
      // it once, on the chat's minted key, and its fields are marked as read
      // by a model, not parsed.
      const img = app.locator('#doc-list [data-doc-id="receipt-image-png"]');
      await expect(img.locator('[data-field="status"]')).toHaveAttribute('data-value', 'done', { timeout: 30_000 });
      for (const [k, v] of Object.entries(IMAGE_FIELDS)) {
        await expect(img.locator(`[data-field="${k}"]`)).toHaveAttribute('data-value', v);
        await expect(img.locator(`[data-field="${k}"]`)).toHaveAttribute('data-source', 'ai');
      }
      await expect(img.locator('[data-read-by="ai"]')).toHaveAttribute('data-model', VISION);
      await expect(row.locator('[data-field="total"]')).toHaveAttribute('data-source', 'parsed');
      const reads = seen.images.filter((c) => c.auth === `Bearer ${MINTED}` && c.model === VISION && c.mediaType === 'image/png');
      expect(reads.length, 'the image was read on the minted key, by the vision model').toBeGreaterThanOrEqual(1);

      // A QUESTION THAT NEEDS A TOOL: the model calls the page's
      // search_documents, the page answers it, and the answer cites the hit.
      const f = await chatFrame(app);
      // The chat is muster's own client: the agent chat's log, composer and
      // "working…" row, in the frame.
      await expect(f.locator('#chat-log #chat-working')).toHaveCount(1);
      await expect(f.locator('#chat-form #chat-input')).toHaveCount(1);
      const spentBefore = Number(await f.locator('#pc-spend [data-pc-spent]').getAttribute('data-pc-spent'));
      await streamWatch(f);
      const callsBefore = seen.calls.length;
      await ask(f, 'What is the total of the Brightfield invoice?');
      await expect(f.locator('[data-bubble="user"]').last()).toContainText('Brightfield invoice');
      // The page's tool, drawn by the client as any tool row: running, then
      // answered by the page.
      await expect(f.locator('[data-tool-row]').last()).toHaveAttribute('data-tool-status', 'ok', { timeout: 20_000 });
      await expect(f.locator('[data-tool-row] [data-tool-name]').last()).toHaveText('search_documents');
      await expect(f.locator('[data-bubble="assistant"]').last()).toHaveText(TOOL_CITE, { timeout: 20_000 });
      // STREAMED: the client drew the answer in pieces before its end.
      const streamed = await f.evaluate(() => (window as unknown as { __streamed: number[] }).__streamed);
      expect(new Set(streamed.filter((n) => n > 0)).size, `[${vp.name}] the streamed turn's lengths ${JSON.stringify(streamed)}`).toBeGreaterThan(1);
      const calls = seen.calls.slice(callsBefore);
      expect(calls.length, 'one call that asked for the tool, one that answered').toBe(2);
      for (const c of calls) {
        expect(c.auth, 'every model call is on the minted key').toBe(`Bearer ${MINTED}`);
        expect(c.tools.sort()).toEqual(['get_page', 'list_documents', 'search_documents', 'sum_amounts']);
        expect(c.model, 'a new chat runs on the allowlist\'s first model').toBe(CATALOGUE[0]);
      }

      // TODAY'S SPEND, in the chat's header: what the ledger booked.
      await expect(f.locator('#pc-spend')).toHaveText(/^Today \$0\.0\d{3} of \$1\.00$/);
      expect(Number(await f.locator('#pc-spend [data-pc-spent]').getAttribute('data-pc-spent'))).toBeGreaterThan(0);
      // ...and it moved with the question's two calls.
      await expect.poll(async () => Number(await f.locator('#pc-spend [data-pc-spent]').getAttribute('data-pc-spent'))).toBeGreaterThan(spentBefore);

      // MUSTER'S MODEL PICKER, limited to the allowlist: a pick runs the next
      // question on it.
      await f.locator('#pc-models summary').click();
      await expect(f.locator('#pc-models [data-openrouter-model-pick]')).toHaveCount(CATALOGUE.length);
      await f.locator(`#pc-models [data-openrouter-model-pick="${CATALOGUE[2]}"]`).click();
      await expect(f.locator('#pc-model')).toHaveText(CATALOGUE[2]);
      const before2 = seen.calls.length;
      await ask(f, 'Which documents are loaded?');
      await expect(f.locator('[data-bubble="assistant"]').last()).toContainText(CITE, { timeout: 20_000 });
      expect(seen.calls.slice(before2).map((c) => c.model)).toEqual([CATALOGUE[2]]);

      // THE FRAME REACHED ITS DOOR ONLY: every request it made is one of the
      // preview door's routes, on the chat token, with no cookie; and it opened
      // no socket. CONTROL: each of the four routes was seen (the recorder
      // sees the frame's requests).
      const reqs = await Promise.all(frameReqs);
      for (const r of reqs) {
        expect(r.path, `[${vp.name}] a request of the chat frame`).toMatch(DOOR);
        expect(r.auth, `[${vp.name}] ${r.path} carries the chat token`).toMatch(/^Bearer mpc_[A-Z2-7]{52}$/);
        expect(r.cookie, `[${vp.name}] ${r.path} carries no cookie`).toBe('');
      }
      expect([...new Set(reqs.map((r) => r.path))].sort(), `[${vp.name}] CONTROL: the door's routes were seen`).toEqual(
        ['/embed/preview-chat/api/model', '/embed/preview-chat/api/open', '/embed/preview-chat/api/read-image', '/embed/preview-chat/api/turn'],
      );
      expect(sockets.filter((u) => u.startsWith(origin.replace(/^http/, 'ws'))), `[${vp.name}] sockets to muster from the preview's tab`).toEqual([]);
      // CONTROL: the recorder sees sockets (muster's own tab opens one).
      expect(anySockets.length, `[${vp.name}] CONTROL: a socket was recorded`).toBeGreaterThan(0);
    } finally {
      await ctx.close();
    }
  }
  // The minted key is stored (sealed) in the database, so a database an
  // earlier run of this spec already minted in (a local re-run) mints none:
  // at most one, and every model call above carried the minted key, which
  // only the fake's mint hands out. The mint's own request is pinned in Go
  // (internal/previewchat key_test.go).
  expect(seen.mints.length, 'muster minted at most ONE key').toBeLessThanOrEqual(1);
  for (const m of seen.mints) {
    expect(m.auth, 'the mint is on the management key').toBe(`Bearer ${MGMT}`);
    expect(m.body.limit, 'with the default limit').toBe(5);
  }
});

test('a share link\'s anonymous holder, with no muster account, opens the preview from the link and chats', async ({ browser }) => {
  test.setTimeout(150_000);
  const owner = await browser.newContext({ storageState: { cookies: [], origins: [] }, ignoreHTTPSErrors: true });
  let link = '';
  try {
    const page = await owner.newPage();
    await ready(page);
    // The preview is open (the test above opened it, or open it now).
    const framed = await sessionPage(page);
    await expect(rowOf(framed, A)).toHaveCount(1, { timeout: 30_000 });
    if ((await rowOf(framed, A).getAttribute('data-kind')) === 'offer') {
      const { app } = await openInTab(owner, framed, A);
      await app.close();
    }
    await page.goto(origin + `/session-shares?host=${encodeURIComponent(rig.host)}&session=work&window=${encodeURIComponent('@1')}`);
    await page.locator('#session-share-new button[type="submit"]').click();
    const made = page.locator('#session-share-made input[type="text"]');
    await expect(made).toHaveCount(1);
    link = await made.inputValue();
  } finally {
    await owner.close();
  }
  const anon = await browser.newContext({ storageState: { cookies: [], origins: [] }, ignoreHTTPSErrors: true });
  try {
    const page = await anon.newPage();
    await page.goto(new URL(link, origin).toString());
    await expect(page.locator('#preview-toggle'), allLogs()).toHaveCount(1, { timeout: 30_000 });
    // SHOW HERE, the panel's own frame: the preview runs inside muster's
    // page, and the chat inside the preview (muster → preview → chat).
    await page.locator('#preview-toggle').click();
    const panel = page.frameLocator('#preview-panel [data-preview-frame]');
    await expect(panel.locator('h1'), allLogs()).toHaveText('Previews');
    await expect(rowOf(panel, A)).toHaveAttribute('data-kind', 'preview', { timeout: 20_000 });
    await rowOf(panel, A).locator('button[data-how="here"]').click();
    const { frame: app } = await previewFrame(page);
    await expect(app.locator('h1')).toHaveText('Finance documents');
    await chatReady(app);
    await app.locator('#load-samples').click();
    await expect(app.locator('#doc-list [data-doc-id]')).toHaveCount(6);
    const f = await chatFrame(page);
    await ask(f, 'Which documents are loaded?');
    await expect(f.locator('[data-bubble="assistant"]').last()).toContainText(CITE, { timeout: 20_000 });
    // 🔴 NO MUSTER SESSION: this browser never signed in; it chatted as the
    // share's holder, on the share's preview cookie.
    const mine = (await anon.cookies(origin)).map((c) => c.name);
    expect(mine.filter((n) => /^(__Host-)?muster_(session|at|rt)$/.test(n)), `muster cookies: ${mine}`).toEqual([]);
    const tokenReqs = fs
      .readFileSync(edgeLog, 'utf8')
      .split('\n')
      .filter((l) => l.includes('"/__muster/chat-token"'))
      .map((l) => JSON.parse(l) as { cookies: string[]; status: number });
    expect(tokenReqs.some((r) => r.status === 200 && r.cookies.includes('__Host-mpss') && !r.cookies.includes('__Host-mp')), 'a chat token for the share cookie').toBe(true);
  } finally {
    await anon.close();
  }
});

test('a different preview\'s chat token cannot open or post to this preview\'s chat', async ({ browser }) => {
  test.setTimeout(150_000);
  const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, ignoreHTTPSErrors: true });
  try {
    const page = await ctx.newPage();
    await ready(page);
    const framed = await sessionPage(page);
    await expect(rowOf(framed, A)).toHaveCount(1, { timeout: 30_000 });
    const { app: appA, id: idA } = await openInTab(ctx, framed, A);
    await expect(rowOf(framed, B)).toHaveCount(1, { timeout: 30_000 });
    const { app: appB, id: idB } = await openInTab(ctx, framed, B);
    expect(idB).not.toBe(idA);
    const tokenOf = (p: Page) =>
      p.evaluate(async () => ((await (await fetch('/__muster/chat-token', { method: 'POST' })).json()) as { token: string }).token);
    const tokA = await tokenOf(appA);
    const tokB = await tokenOf(appB);
    await chatReady(appA);
    const fA = await chatFrame(appA);
    const call = (tok: string, p: string, body: Record<string, unknown>) =>
      fA.evaluate(
        async ({ tok, p, body }) => {
          const r = await fetch(p, { method: 'POST', headers: { Authorization: 'Bearer ' + tok, 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
          return { status: r.status, text: await r.text() };
        },
        { tok, p, body },
      );
    const originA = `https://p-${idA}.${ZONE_HOST}`;
    // CONTROL: A's own token opens A's chat in A's frame.
    const own = await call(tokA, '/embed/preview-chat/api/open', { origin: originA });
    expect(own.status, own.text).toBe(200);
    const chat = (JSON.parse(own.text) as { chat: string }).chat;
    // B's token, in A's frame: refused, before any chat or model.
    const callsBefore = seen.calls.length;
    for (const p of ['/embed/preview-chat/api/open', '/embed/preview-chat/api/turn']) {
      const r = await call(tokB, p, { origin: originA, chat, message: 'from another preview' });
      expect([r.status, r.text.includes('wrong_origin')], `${p} with preview B's token`).toEqual([403, true]);
    }
    expect(seen.calls.length, 'nothing reached the model').toBe(callsBefore);
  } finally {
    await ctx.close();
  }
});
