import { execFileSync } from 'node:child_process';
import http from 'node:http';
import { Request } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, hookToken, officerChatUiConnectPort, officerChatUiPort, officerChatUiSttPort, repoRoot, sttToken, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// AN OFFICER'S CHAT IS THE AGENT CHAT: the same message bubbles (the
// server's one markdown renderer), the same composer with the microphone
// (dictation) and the paperclip, and a Send drawn at once in the
// conversation, as a pending bubble, then settled by the row the server
// draws for it. In a real Chromium with its FAKE microphone, against a real
// muster-server whose MUSTER_STT_* point at a FAKE speech-to-text service
// played here (dictation.spec.ts's), at a phone (390×844, touch) and a
// desktop (1280×800), each set explicitly.
//
// The officer is MUSTER_OFFICERS's (a builtin pod officer), its type and def
// put through the admin API; its first exchange with the person is the
// fixture's (e2e/officerfix chat: its instance's agent row and the person's
// chat session on it, as the chat lane leaves them), since the harness runs
// no officer instance. The noop provisioner starts nothing, so a Send's turn
// is still waiting for its instance (or has failed) when it is read back: the
// message must show either way.
//
// 🔴 RED at origin/main 796e93729: the officer's composer had no microphone
// (#mv-dictate) and no paperclip, its Send carried no nonce, and a Send drew
// nothing in the conversation (only "Sending…" under the box) — the message
// came back only once the officer's lane stored it.

const origin = `http://localhost:${officerChatUiPort}`;
const stamp = Date.now().toString(36);
const FAKE_TEXT = 'hello from the fake mic';
// The fixture's first exchange (e2e/officerfix: pinned there too).
const CHAT_ASK = 'What waits on me today?';
const vps = [
  { name: 'phone 390×844 touch', key: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop 1280×800', key: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
];
const typeOf = (key: string) => `e2eocu${key}${stamp}`;
const idOf = (key: string) => `${typeOf(key)}:main`;
// The pane test's officer (its own chat: the first test's turn may still run).
const paneTypeOf = (key: string) => `e2eocp${key}${stamp}`;
const paneIdOf = (key: string) => `${paneTypeOf(key)}:main`;
// e2e/officerfix chattools' turn and chatask's question (pinned there too).
const TOOLS_REPLY = 'The launch draft is ready for you.';
const CHAT_QUESTION = 'Post the launch plan this week?';
const STARTERS = ['What are you working on right now?', 'Which drafts are waiting on me?', 'Summarise what you did since Monday.'];
let server: Running | undefined;

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/officerfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

// --- the fake speech-to-text service (dictation.spec.ts's) --------------------
let sttCalls = 0;
const stt = http.createServer((req, res) => {
  req.resume();
  req.on('end', () => {
    sttCalls++;
    if (req.url !== '/v1/audio/transcriptions' || req.method !== 'POST' || req.headers.authorization !== 'Bearer ' + sttToken) {
      res.writeHead(401).end();
      return;
    }
    res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ text: ` ${FAKE_TEXT} `, duration_s: 1.0, elapsed_s: 0.1 }));
  });
});

async function api(method: string, path: string, body?: unknown) {
  return fetch(`${origin}${path}`, {
    method,
    headers: { Authorization: `Bearer ${hookToken}`, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}

test.use({
  storageState: { cookies: [], origins: [] },
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'] },
  permissions: ['microphone'],
});

test.beforeAll(async () => {
  test.setTimeout(180_000);
  await new Promise<void>((r) => stt.listen(officerChatUiSttPort, '127.0.0.1', () => r()));
  const roster = vps.flatMap((v) => [
    { id: idOf(v.key), backend: 'builtin' },
    { id: paneIdOf(v.key), backend: 'builtin' },
  ]);
  server = await startServer(versionA, officerChatUiPort, {
    MUSTER_OFFICERS: JSON.stringify(roster),
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x4f).toString('base64'),
    MUSTER_CONNECT_PORT: String(officerChatUiConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://localhost:${officerChatUiConnectPort}`,
    // A provisioner that starts nothing: the officer is declared, never run.
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-officer-chat-ui',
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'true',
    MUSTER_STT_URL: `http://127.0.0.1:${officerChatUiSttPort}`,
    MUSTER_STT_TOKEN: sttToken,
  });
});

test.afterAll(async () => {
  try {
    for (const v of vps) {
      fix('rmchat', '1', idOf(v.key));
      fix('rmchat', '1', paneIdOf(v.key));
    }
  } finally {
    await server?.stop();
    await new Promise((r) => stt.close(r));
  }
});

for (const vp of vps) {
  test.describe(vp.name, () => {
    test.use(vp.use);
    const id = idOf(vp.key);
    const type = typeOf(vp.key);

    test("an officer's chat has the agent chat's bubbles, microphone and pending Send, and sends to the officer", async ({ page }, testInfo) => {
      test.setTimeout(120_000);
      const t = await api('PUT', `/api/officers/types/${type}`, { name: `Chat ${vp.key}`, charter: 'Read the queue each morning.', policy: { starter_prompts: STARTERS } });
      expect(t.status, `the type is put: ${await t.text()}`).toBeLessThan(300);
      const d = await api('PUT', `/api/officers/defs/${encodeURIComponent(id)}`, { enabled: true });
      expect(d.status, `the def is put: ${await d.text()}`).toBeLessThan(300);
      fix('chat', '1', id, '1');

      // Every POST to the officer's chat route, decoded (the form's action
      // spells the id's ':' raw, a goto spells it %3A).
      const chatPath = `/officers/${id}/chat`;
      const sends: string[] = [];
      page.on('request', (r: Request) => {
        if (r.method() === 'POST' && decodeURIComponent(new URL(r.url()).pathname) === chatPath) sends.push(r.postData() ?? '');
      });

      await signIn(page, origin);
      await page.goto(`${origin}/officers/${encodeURIComponent(id)}?tab=chat`);
      const log = page.locator('#chat-log');

      // 1. The agent chat's bubbles: the person's words (muster's header cut
      // off) on the right, the officer's reply drawn by the server's markdown
      // renderer. (An invariant guard: the log already drew ui.ChatLogBody.)
      const asked = log.locator('[data-bubble="user"]');
      await expect(asked).toHaveCount(1);
      await expect(asked).toHaveText(CHAT_ASK);
      const reply = log.locator('[data-bubble="assistant"]');
      await expect(reply).toHaveCount(1);
      await expect(reply.locator('strong')).toHaveText('Two drafts');
      await expect(reply.locator('code')).toHaveText('release-notes');
      await expect(reply.locator('li')).toHaveCount(2);
      await expect(reply.locator('a[href="https://example.com/thread"]')).toHaveText('reply');
      const ab = (await asked.boundingBox())!;
      const rb = (await reply.boundingBox())!;
      expect(ab.x + ab.width, 'the person’s bubble is on the right').toBeGreaterThan(rb.x + rb.width);
      await page.screenshot({ path: testInfo.outputPath(`officer-chat-${vp.key}.png`) });

      // 2. The composer's microphone and paperclip, as on every agent box.
      // Uploads are not configured here: the paperclip is the muted one.
      const box = page.locator('#mv-input');
      const mic = page.locator('#mv-dictate');
      await expect(mic, 'the officer chat has the microphone').toBeVisible();
      await expect(page.locator('#mv-attach-off'), 'the officer chat has the (muted) paperclip').toBeVisible();
      const mb = (await mic.boundingBox())!;
      expect(mb.width, 'a 40px target').toBeGreaterThanOrEqual(40);
      expect(mb.x + mb.width, 'the mic fits the viewport').toBeLessThanOrEqual(vp.use.viewport.width);

      // 3. Dictation: the transcript lands at the caret, and sends nothing.
      await box.fill('please now');
      await box.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(7, 7));
      const calls = sttCalls;
      const posted = page.waitForResponse((r) => new URL(r.url()).pathname === '/transcribe');
      await mic.click();
      await expect(mic).toHaveAttribute('data-state', 'recording');
      await page.waitForTimeout(1300);
      await mic.click();
      expect((await posted).status(), 'the transcription answered').toBe(200);
      const said = `please ${FAKE_TEXT} now`;
      await expect(box).toHaveValue(said);
      await expect(mic).toHaveAttribute('data-state', 'idle');
      expect(sttCalls - calls, 'one transcription per recording').toBe(1);
      expect(sends, 'dictation sent nothing by itself').toEqual([]);

      // 4. Send, with its POST HELD (so nothing the server draws can stand in
      // for the bubble): it is drawn at once at the end of the conversation
      // as a pending bubble, "Sending…", and the box empties. A re-read of
      // the log while it is out (an event, the poll) swaps the conversation
      // whole — the bubble is drawn again in the new one, not lost.
      let releasePost: () => void = () => {};
      const held = new Promise<void>((r) => (releasePost = r));
      await page.route(
        (u) => decodeURIComponent(u.pathname) === chatPath,
        async (route) => {
          if (route.request().method() === 'POST') await held;
          await route.continue();
        },
      );
      const reRead = async () => {
        const swapped = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/chat-log'));
        await page.evaluate(() => (window as unknown as { htmx: { trigger: (e: Element, n: string) => void } }).htmx.trigger(document.body, 'htmx:sseOpen'));
        await swapped;
        await page.waitForTimeout(200);
      };
      await page.locator('#mv-send').click();
      const pending = page.locator('#chat-log > [data-pending-send]', { hasText: said });
      const row = log.locator('[data-bubble="user"]', { hasText: said });
      await expect(pending, 'the Send is in the conversation at once').toBeVisible({ timeout: 2_000 });
      await expect(pending).toHaveAttribute('data-pending-send', 'sending');
      await expect(pending.locator('[data-pending-status]')).toHaveText('Sending…');
      await expect(box).toHaveValue('');
      expect(await row.count(), 'no row of it yet: the POST is held').toBe(0);
      await reRead();
      await expect(pending, 'a re-read of the log keeps the pending Send').toBeVisible();
      await expect(pending).toHaveCount(1);
      expect(await row.count()).toBe(0);
      // Then the POST goes: to the OFFICER's chat route, with its nonce, and
      // the bubble is settled by the row the server draws for the message —
      // one message on screen, never two.
      releasePost();
      await expect.poll(() => sends.length, { message: 'the Send posted to the officer’s chat route' }).toBe(1);
      const form = new URLSearchParams(sends[0]);
      expect(form.get('text')).toBe(said);
      expect(form.get('nonce') ?? '', 'the message carries its nonce').toMatch(/^[0-9a-f]{32}$/);
      await expect(row, 'the server’s row for the message').toHaveCount(1, { timeout: 15_000 });
      await expect(page.locator('[data-pending-send]'), 'the pending bubble settled into its row').toHaveCount(0);
      // It stays after the next re-read of the log (the person's message is
      // not lost while the officer's instance is coming up).
      await reRead();
      await expect(row).toHaveCount(1);
      await expect(asked.first()).toHaveText(CHAT_ASK);
      await page.screenshot({ path: testInfo.outputPath(`officer-chat-${vp.key}-sent.png`) });
    });

    // THE PANE IS THE AGENT CHAT'S (officer mode): the officer's tool calls
    // as the agent page draws them (chips, folded into one "2 tool calls"
    // group), the "New messages" button when something arrives while the
    // reader is scrolled up, the working row drawn by the server (so it
    // survives a reload), and the questions in their own slot above the
    // conversation with the composer still on screen.
    //
    // RED at origin/main 2f1346c58: the log was #officer-chat-log (no
    // #chat-log, no "New messages", no working row the server draws: it said
    // "Answering…" and only in the partial), and the questions were inside
    // the re-read log.
    test("an officer's chat is the agent chat pane: tool chips, New messages, a working row that survives a reload, questions above", async ({ page }, testInfo) => {
      test.setTimeout(120_000);
      const pid = paneIdOf(vp.key);
      const ptype = paneTypeOf(vp.key);
      const t = await api('PUT', `/api/officers/types/${ptype}`, { name: `Pane ${vp.key}`, charter: 'Read the queue each morning.', policy: { starter_prompts: STARTERS } });
      expect(t.status, `the type is put: ${await t.text()}`).toBeLessThan(300);
      const d = await api('PUT', `/api/officers/defs/${encodeURIComponent(pid)}`, { enabled: true });
      expect(d.status, `the def is put: ${await d.text()}`).toBeLessThan(300);
      fix('chat', '1', pid, '1');
      fix('chattools', '1', pid, '1', '12');
      fix('chatask', '1', pid, CHAT_QUESTION);

      await signIn(page, origin);
      await page.goto(`${origin}/officers/${encodeURIComponent(pid)}?tab=chat`);
      const log = page.locator('#chat-log');
      await expect(log.locator('[data-bubble="assistant"]', { hasText: TOOLS_REPLY })).toBeVisible();

      // 1. The tool calls: one group of two, each a tool row, before the reply.
      const group = log.locator('[data-tool-group]').last();
      await expect(group.locator('[data-tool-group-count]')).toHaveAttribute('data-tool-group-count', '2');
      await expect(group.locator('[data-tool-row]')).toHaveCount(2);
      await group.locator('summary').first().click();
      await expect(group.locator('[data-tool-row]').first()).toBeVisible();
      const gb = (await group.boundingBox())!;
      const rb = (await log.locator('[data-bubble="assistant"]', { hasText: TOOLS_REPLY }).boundingBox())!;
      expect(gb.y, 'the tool calls are drawn before the reply').toBeLessThan(rb.y);

      // 2. The questions: their own slot ABOVE the conversation, the composer
      // on screen, and #chat-log the scroller.
      const questions = page.locator('#officer-chat-questions');
      await expect(questions.locator('[data-chat-ask]', { hasText: CHAT_QUESTION })).toBeVisible();
      const qb = (await questions.boundingBox())!;
      const lb = (await log.boundingBox())!;
      expect(qb.y + qb.height, 'the questions are above the conversation').toBeLessThanOrEqual(lb.y + 1);
      const onScreen = async (what: string) => {
        const vh = page.viewportSize()!.height;
        for (const sel of ['#mv-input', '#mv-send']) {
          const b = (await page.locator(sel).boundingBox())!;
          expect(b.y + b.height, `${what}: ${sel} is on screen`).toBeLessThanOrEqual(vh + 1);
          expect(b.y, `${what}: ${sel} is on screen`).toBeGreaterThanOrEqual(0);
        }
      };
      await onScreen('opened');
      expect(await log.evaluate((el) => el.scrollHeight > el.clientHeight + 10), 'the conversation scrolls inside #chat-log').toBe(true);
      expect(await log.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight), 'it opens at its newest message').toBeLessThan(48);
      await page.screenshot({ path: testInfo.outputPath(`officer-chat-pane-${vp.key}.png`) });

      // 3. "New messages": scrolled up, a reply that arrives shows the button;
      // a press goes back to the end and hides it.
      const newBtn = page.locator('#chat-new-messages');
      await expect(newBtn).toBeHidden();
      await log.evaluate((el) => { el.scrollTop = 0; el.dispatchEvent(new Event('scroll')); });
      await page.waitForTimeout(200);
      fix('chatsay', '1', pid, '1', 'A new reply arrived while you read.');
      const swapped = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/chat-log') && r.status() === 200);
      await page.evaluate(() => (window as unknown as { htmx: { trigger: (e: Element, n: string) => void } }).htmx.trigger(document.body, 'htmx:sseOpen'));
      await swapped;
      await expect(newBtn, 'the button shows for a reply that arrived while scrolled up').toBeVisible();
      expect(await log.evaluate((el) => el.scrollTop), 'the reader is left where they were').toBeLessThan(100);
      await newBtn.click();
      await expect(newBtn).toBeHidden();
      await expect.poll(() => log.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThan(48);

      // 4. Send: the working row shows, and a reload (the server's count of
      // the chat's turns, not this page) still shows it. The harness runs no
      // officer instance, so the turn waits for one.
      await page.locator('#mv-input').fill('Is anything else waiting?');
      await page.locator('#mv-send').click();
      const working = page.locator('#chat-working');
      await expect(working, 'working after the Send').toBeVisible({ timeout: 10_000 });
      await page.reload();
      await expect(page.locator('#chat-working'), 'still working after a reload').toBeVisible({ timeout: 10_000 });
      await expect(page.locator('#chat-working')).toHaveAttribute('data-turn-in-flight', '');
      await onScreen('reloaded mid-turn');

      // 5. A phone's keyboard up (the viewport shortened): the column is
      // fitted again, the composer still on screen.
      if (vp.key === 'phone') {
        await page.setViewportSize({ width: 390, height: 520 });
        await page.waitForTimeout(300);
        await onScreen('the keyboard up');
      }
      await page.screenshot({ path: testInfo.outputPath(`officer-chat-pane-${vp.key}-working.png`) });
    });
  });
}
