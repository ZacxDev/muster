import http from 'node:http';
import { execFileSync } from 'node:child_process';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { createFakeRuntime } from '../lib/fakeruntime';
import { signIn } from '../lib/signin';
import { chiefReplyFakePort, chiefReplyPort, dsn, repoRoot, versionTerm } from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';

// "YOUR CHIEF REPLIED" (internal/api chief_reply_push.go; docs/push.md), in a
// real browser on a real server: the operator gives the chief a long task in
// its chat and walks away; when the chief's turn ends they get a push — and
// they do NOT while the chat is on their screen.
//
//   - the chat page tells the server it is showing (POST
//     /ui/agents/{name}/chat-presence visible=1) and, the moment the tab is
//     hidden, that it is not (visible=0);
//   - a reply that ends while the chat shows is not pushed; one that ends after
//     the tab went hidden is, exactly once, tagged with that chat;
//   - Account → Notifications has the toggle, on by default.
//
// ⚠ WHAT IS PLAYED: the model (a fake /v1/responses runtime: the e2eterm
// build's MUSTER_E2E_AGENT_ENDPOINT points the chief at it), the tab's
// visibility (headless pages are always visible, so document.visibilityState
// reads a value the spec sets and a visibilitychange is dispatched), and the
// owner's push device (a subscription whose keys cannot encrypt, so nothing
// leaves this machine: the push is observed where muster sends it, its
// `push: delivered tag=…` line). The chat, its socket, the turn, the presence
// reports and the push decision are muster's own.

const origin = `http://localhost:${chiefReplyPort}`;
const stamp = Date.now().toString(36);
const chiefName = 'e2e-reply-chief-' + stamp;
const chiefToken = 'e2e-reply-chief-token-not-a-real-one-' + stamp;
let server: Running | undefined;
let runtime: http.Server | undefined;
let chiefMade = false;

// A gate the test opens: a held turn waits on it.
const gates = new Map<string, { open: boolean; waiters: (() => void)[] }>();
const gate = (k: string) => {
  if (!gates.has(k)) gates.set(k, { open: false, waiters: [] });
  return gates.get(k)!;
};
const release = (k: string) => {
  const g = gate(k);
  g.open = true;
  for (const w of g.waiters.splice(0)) w();
};
const held = (k: string) => (gate(k).open ? Promise.resolve() : new Promise<void>((r) => gate(k).waiters.push(r)));

const sse = (type: string, data: Record<string, unknown>) => `event: ${type}\ndata: ${JSON.stringify({ type, ...data })}\n\n`;

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

test.beforeAll(async ({ browser }) => {
  test.setTimeout(180_000);
  runtime = createFakeRuntime((req, res) => {
    let body = '';
    req.on('data', (d) => (body += d));
    req.on('end', async () => {
      if (req.method === 'GET' && (req.url || '') === '/models') {
        res.setHeader('Content-Type', 'application/json');
        return res.end(JSON.stringify({ data: [{ id: 'deepseek/deepseek-v3', name: 'deepseek/deepseek-v3' }] }));
      }
      if (req.method !== 'POST' || !(req.url || '').endsWith('/v1/responses')) {
        res.statusCode = 404;
        return res.end();
      }
      const first = (JSON.parse(body).input ?? []).find((i: { type?: string }) => i.type === 'message')?.content ?? '';
      const hold = /HOLD-(\w+)/.exec(first);
      let text = 'ok';
      if (hold) {
        await held(hold[1]);
        text = `REPLY-${hold[1]}: the long job is done.`;
      }
      res.setHeader('Content-Type', 'text/event-stream');
      res.write(sse('response.output_text.delta', { delta: text, output_index: 0 }));
      res.end(sse('response.completed', { response: { status: 'completed', output: [{ type: 'message', role: 'assistant', content: [{ type: 'output_text', text }] }] } }));
    });
  });
  await new Promise<void>((r) => runtime!.listen(chiefReplyFakePort, '127.0.0.1', () => r()));
  const vapid: Record<string, string> = { MUSTER_VAPID_SUBJECT: 'mailto:e2e@example.com' };
  const out = execFileSync(serverBinary(versionTerm), ['vapid', 'generate'], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] });
  for (const line of out.trim().split('\n')) {
    const i = line.indexOf('=');
    vapid[line.slice(0, i)] = line.slice(i + 1);
  }
  server = await startServer(versionTerm, chiefReplyPort, {
    ...vapid,
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'exec true',
    MUSTER_AGENT_OPENROUTER_KEY: 'sk-or-v1-FAKE-e2e-not-a-real-key',
    MUSTER_E2E_AGENT_ENDPOINT: `http://127.0.0.1:${chiefReplyFakePort}`,
    MUSTER_E2E_OPENROUTER_MODELS: `http://127.0.0.1:${chiefReplyFakePort}/models`,
  });
  // 🔴 THE FORM SIGN-IN HAPPENS HERE, BEFORE THE CHIEF EXISTS, AND THAT IS THE
  // POINT. lib/signin.ts drives the form once per server and lands on home,
  // which opens the chief's chat — and a chat page says "showing" to the
  // server (chat-presence) until it says "hidden" or 2*ping+5s lapse. Signing
  // in inside a test left that landing page on the very chat the last test
  // judges; when its "hidden" beacon (sent as the page unloads, best effort)
  // was lost, its stale "showing" held the push back for the whole window and
  // the reply was never pushed. With the session already cached, no test
  // loads the chief's chat but the one that judges it.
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
  }
});

test.afterEach(async ({}, info) => {
  if (info.status === info.expectedStatus) return;
  console.log('server log (tail):', (server?.log() ?? '').split('\n').slice(-40).join('\n'));
});

// replyPushes counts the "your chief replied" pushes muster sent for chat sid.
const replyPushes = (sid: string) =>
  (server!.log().match(new RegExp(`push: delivered tag=chief-reply-${sid} owner=\\d+ to \\d+/1 device`, 'g')) ?? []).length;

// chiefChatLoads counts the documents of the chief's chat page this server has
// served (the page's access-log line; the 303 that precedes it is not one).
const chiefChatLoads = () => (server!.log().match(new RegExp(`GET /agents/${chiefName} 200 `, 'g')) ?? []).length;

// withDevice runs body with the owner's push device subscribed, and removes it
// after, pass or fail: the e2e database is shared, and a device left behind is
// counted by tests/push.spec.ts's account page.
const device = 'https://fcm.googleapis.com/fcm/send/e2e-chief-reply-device';
async function withDevice(page: Page, body: () => Promise<void>) {
  const r = await page.request.post(origin + '/api/push/subscribe', {
    data: { endpoint: device, keys: { p256dh: 'BStubClientKeyForE2E', auth: 'stubauthsecret' } },
    headers: { Origin: origin },
  });
  expect(r.status(), await r.text()).toBe(200);
  try {
    await body();
  } finally {
    const u = await page.request.post(origin + '/api/push/unsubscribe', { data: { endpoint: device }, headers: { Origin: origin } });
    expect(u.status(), await u.text()).toBe(200);
  }
}

test.use({ viewport: { width: 1280, height: 900 }, hasTouch: false, isMobile: false, storageState: { cookies: [], origins: [] } });

test('Account → Notifications has the chief-reply toggle, on by default', async ({ page }) => {
  await signIn(page, origin);
  await page.goto(origin + '/account');
  const box = page.locator('[data-testid="push-preferences"] input[type=checkbox][value="chief_reply"]');
  await expect(box).toBeChecked();
  await expect(page.locator('[data-testid="push-preferences"]')).toContainText('Your chief replied while you were away from its chat');
});

test('a reply is pushed only once its chat is off screen, and the chat says when it is', async ({ page }) => {
  test.setTimeout(90_000);
  // The tab's visibility, played by the spec: document.visibilityState reads
  // window.__vis.
  await page.addInitScript(() => {
    (window as any).__vis = 'visible';
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => (window as any).__vis });
  });
  const setVis = (v: string) => page.evaluate((v) => { (window as any).__vis = v; document.dispatchEvent(new Event('visibilitychange')); }, v);
  const reports: string[] = [];
  page.on('request', (r) => {
    if (r.method() === 'POST' && new URL(r.url()).pathname.endsWith('/chat-presence')) {
      reports.push(new URLSearchParams(r.postData() || '').get('visible') || '?');
    }
  });

  await signIn(page, origin);
  await withDevice(page, async () => {
    await page.goto(origin + '/agents/' + chiefName);
    const form = page.locator('#chat-form');
    await expect(form).toBeVisible();
    // Presence is per chat, and a page that unloaded without its "hidden"
    // still counts as showing for 2*ping+5s: this page must be the only one
    // that has shown the chief's chat, or the push below can be held back by
    // another's stale report (see beforeAll). Polled: the access-log line
    // reaches this process through a pipe and can land after the form renders;
    // a second load keeps the count at 2, so polling cannot pass it.
    await expect.poll(chiefChatLoads, { message: 'this page is the only document that has shown the chief chat' }).toBe(1);
    const sid = (await form.getAttribute('data-session')) || '';
    expect(sid, 'the chat names its session').toMatch(/^\d+$/);
    await expect(form).toHaveAttribute('data-chat-presence', `/ui/agents/${chiefName}/chat-presence?session=${sid}`);
    await expect.poll(() => reports.includes('1'), { message: 'the open chat says it is showing' }).toBe(true);

    // On screen: the reply lands, and nothing is pushed.
    const input = page.locator('#chat-input');
    await input.fill(`run the long job HOLD-seen${stamp}`);
    await input.press('Enter');
    release('seen' + stamp);
    await expect(page.locator('#chat-log')).toContainText(`REPLY-seen${stamp}`);
    // The decision is at the turn's end, before the reply is drawn; a beat for
    // a push that would have been sent to reach the log.
    await page.waitForTimeout(1500);
    expect(replyPushes(sid), 'a reply that ended while its chat showed').toBe(0);

    // Off screen: the tab is hidden mid-turn, the chat says so, and the reply
    // is pushed once.
    await input.fill(`run another HOLD-away${stamp}`);
    await input.press('Enter');
    const before = reports.length;
    await setVis('hidden');
    await expect.poll(() => reports.slice(before).includes('0'), { message: 'the hidden chat says it is not showing' }).toBe(true);
    release('away' + stamp);
    await expect.poll(() => replyPushes(sid), { message: 'the reply after the tab was hidden is pushed', timeout: 15_000 }).toBe(1);
    await page.waitForTimeout(1000);
    expect(replyPushes(sid), 'exactly once').toBe(1);
    await setVis('visible');
  });
});
