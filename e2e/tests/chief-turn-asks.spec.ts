import http from 'node:http';
import { execFileSync } from 'node:child_process';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { createFakeRuntime } from '../lib/fakeruntime';
import { signIn } from '../lib/signin';
import { chiefTurnAsksFakePort, chiefTurnAsksPort, dsn, repoRoot, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';

// A CHIEF'S ASK IS IN ITS CHAT WHILE IT STILL WAITS, AND ITS NOTIFICATION
// OPENS THAT CHAT AT THE CARD (internal/api chat_turn_asks.go,
// attention_push_target.go chiefChatAskPath), in a real browser on a real
// server, at a phone (390×844) and a desktop (1280×800).
//
//   - the owner types in the chief's chat; the chief files a question with
//     attention_ask and goes on waiting (its turn is held open). The ask's
//     card is drawn in the chat at once, at its end, while "working…" still
//     shows — before the turn's rows (the call that raised it) are stored;
//   - once the turn ends, the card stays in the chat;
//   - the ask's notification URL (/asks/open/ask-<id>, what the push
//     carries) opens THAT chat — not the ask page — scrolled to the card,
//     though the chat has moved on below it since.
//
// ⚠ WHAT IS PLAYED: the model (a fake /v1/responses runtime: the e2eterm
// build's MUSTER_E2E_AGENT_ENDPOINT points the chief at it), which calls
// attention_ask and then holds its next answer open until the spec releases
// it. The tool call, the ask, the chat, its socket and event stream, and the
// tap's redirect are muster's own.
//
// 🔴 RED AT origin/main: the card appeared only after the turn ended (no call
// to draw it under before), and the tap opened the ask's page.

const origin = `http://localhost:${chiefTurnAsksPort}`;
const stamp = Date.now().toString(36);
const chiefName = 'e2e-turnasks-chief-' + stamp;
const chiefToken = 'e2e-turnasks-chief-token-not-a-real-one-' + stamp;
let server: Running | undefined;
let runtime: http.Server | undefined;
let chiefMade = false;

// A gate the spec opens: a held answer waits on it.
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
const question = (k: string) => `Which build should ship today? (${k})`;
const ownerQuestion = (k: string) => `Which box runs the nightly scan? (${k})`;
// A long reply: the chat moves on well past one screen below the card.
const filler = (k: string) => `FILLED-${k}\n\n` + Array.from({ length: 30 }, (_, i) => `- line ${i + 1} of a long reply`).join('\n');

type Input = { type?: string; content?: string; output?: string; call_id?: string }[];

// waiting: the asks whose turn the fake chief holds open right now.
const waiting = new Set<string>();

async function script(body: { input?: Input }): Promise<{ text?: string; call?: { id: string; name: string; args: Record<string, unknown> } }> {
  const input = body.input ?? [];
  // ask_owner's result comes back on the turn's next request (it ends the
  // turn: no tool after it runs): held open, so the question is filed and the
  // turn's rows are not stored yet, until released.
  const owned = input.find((i) => i.type === 'function_call_output' && (i.call_id ?? '').startsWith('call_owner_'));
  if (owned) {
    const k = (owned.call_id ?? '').slice('call_owner_'.length);
    waiting.add(k);
    await held(k);
    waiting.delete(k);
    return { text: `OWNER-ASKED-${k}: pick one.` };
  }
  // The tool's result comes back on the turn's next request: the chief now
  // waits on its question, and this turn stays open until released.
  const answered = input.find((i) => i.type === 'function_call_output' && (i.call_id ?? '').startsWith('call_ask_'));
  if (answered) {
    const k = (answered.call_id ?? '').slice('call_ask_'.length);
    waiting.add(k);
    await held(k);
    waiting.delete(k);
    return { text: `ASKED-${k}: waiting for your answer.` };
  }
  const first = input.find((i) => i.type === 'message')?.content ?? '';
  const owner = /OWNER-(\w+)/.exec(first);
  if (owner) {
    return { call: { id: 'call_owner_' + owner[1], name: 'ask_owner', args: { question: ownerQuestion(owner[1]), options: [{ label: 'Amber box' }, { label: 'Basalt box' }] } } };
  }
  const ask = /ASK-(\w+)/.exec(first);
  if (ask) {
    return { call: { id: 'call_ask_' + ask[1], name: 'attention_ask', args: { question: question(ask[1]), headline: 'Build to ship', options: ['Stable', 'Beta'] } } };
  }
  const fill = /FILL-(\w+)/.exec(first);
  if (fill) return { text: filler(fill[1]) };
  return { text: 'ok' };
}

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
      const out = await script(JSON.parse(body));
      res.setHeader('Content-Type', 'text/event-stream');
      const output: unknown[] = [];
      if (out.text) {
        res.write(sse('response.output_text.delta', { delta: out.text, output_index: 0 }));
        output.push({ type: 'message', role: 'assistant', content: [{ type: 'output_text', text: out.text }] });
      }
      if (out.call) output.push({ type: 'function_call', call_id: out.call.id, name: out.call.name, arguments: JSON.stringify(out.call.args) });
      res.end(sse('response.completed', { response: { status: 'completed', output } }));
    });
  });
  await new Promise<void>((r) => runtime!.listen(chiefTurnAsksFakePort, '127.0.0.1', () => r()));
  server = await startServer(versionTerm, chiefTurnAsksPort, {
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'exec true',
    MUSTER_AGENT_OPENROUTER_KEY: 'sk-or-v1-FAKE-e2e-not-a-real-key',
    MUSTER_E2E_AGENT_ENDPOINT: `http://127.0.0.1:${chiefTurnAsksFakePort}`,
    MUSTER_E2E_OPENROUTER_MODELS: `http://127.0.0.1:${chiefTurnAsksFakePort}/models`,
  });
  // Signed in once per server before the chief exists (chief-reply-push's
  // reason: the landing page opens the chief's chat).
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
    for (const k of gates.keys()) release(k);
    await server?.stop();
    await new Promise<void>((r) => (runtime ? runtime.close(() => r()) : r()));
  }
});

test.afterEach(async ({}, info) => {
  if (info.status === info.expectedStatus) return;
  console.log('server log (tail):', (server?.log() ?? '').split('\n').slice(-40).join('\n'));
});

test.use({ storageState: { cookies: [], origins: [] } });

// send types text in the chief's chat and sends it.
async function send(page: Page, text: string) {
  const input = page.locator('#chat-input');
  await input.fill(text);
  await input.press('Enter');
}

// askWhileWaiting sends a line the fake chief answers with attention_ask,
// and returns the ask's card row — asserted drawn while the turn still runs.
async function askWhileWaiting(page: Page, k: string) {
  const log = page.locator('#chat-log');
  await send(page, `Before you start, ask me which build. ASK-${k}`);
  const card = log.locator('[data-ask-card-row]', { hasText: question(k) });
  // The card is in the chat, at its end, while the turn is still running:
  // the fake chief holds it open (its request is waiting on the gate) and
  // its reply has not come.
  await expect.poll(() => waiting.has(k), { message: 'the chief is waiting on its question' }).toBe(true);
  await expect(card).toBeVisible();
  await expect(log.locator('[data-turn-asks] [data-ask-card-row]', { hasText: question(k) })).toHaveCount(1);
  await expect(card.locator('[data-ask-card-option]')).toHaveText(['Stable', 'Beta']);
  expect(waiting.has(k), 'still waiting when the card was seen').toBe(true);
  await expect(log).not.toContainText(`ASKED-${k}`);
  return card;
}

const sizes: [string, { width: number; height: number }][] = [
  ['phone', { width: 390, height: 844 }],
  ['desktop', { width: 1280, height: 800 }],
];

for (const [label, viewport] of sizes) {
  test.describe(label, () => {
    test.use({ viewport });

    test("the chief's ask is in its chat while the chief still waits on it", async ({ page }) => {
      test.setTimeout(90_000);
      const k = 'wait' + label + stamp;
      await signIn(page, origin);
      await page.goto(origin + '/agents/' + chiefName);
      await expect(page.locator('#chat-form')).toBeVisible();
      const card = await askWhileWaiting(page, k);
      const id = await card.getAttribute('data-ask-card-row');
      expect(id).toMatch(/^\d+$/);

      // The turn ends: its reply lands, and the card is still in the chat
      // (now under the call that raised it), once.
      release(k);
      const log = page.locator('#chat-log');
      await expect(log).toContainText(`ASKED-${k}`);
      await expect(log.locator(`[data-ask-card-row="${id}"]`)).toHaveCount(1);
      await expect(log.locator(`[data-ask-card-row="${id}"]`)).toBeVisible();
    });

    // THE CHIEF'S ask_owner QUESTION, LIVE, ONCE. The chat stays open the
    // whole time (no reload): the question is in the chat while the turn
    // that asked it is still running (its rows not stored), and once the
    // turn's rows land it is the question card under its call — exactly one
    // card for the ask, nothing left at the chat's end.
    // 🔴 AN INVARIANT GUARD, NOT REGRESSION COVERAGE: this passes on the tree
    // before the fix as well (the turn is still counted while held, and the
    // in-process result names the card). It pins the live path end to end
    // in a browser: in view while the turn runs, one card after it.
    // ⚠ The in-process gateway route stores a result naming the ask; the
    // gateway chief whose results are stored EMPTY, and the moment between the
    // turn's end and its rows (internal/api chat_turn_asks.go "THE ROWS
    // DECIDE"), are the Go tests' (chat_turn_asks_chief_test.go): that moment
    // is too short to hold from here.
    test("the chief's ask_owner question is in its chat at once, and drawn once after its turn", async ({ page }) => {
      test.setTimeout(90_000);
      const k = 'owner' + label + stamp;
      await signIn(page, origin);
      await page.goto(origin + '/agents/' + chiefName);
      await expect(page.locator('#chat-form')).toBeVisible();
      const log = page.locator('#chat-log');
      await send(page, `Pick a box for the scan. OWNER-${k}`);
      await expect.poll(() => waiting.has(k), { message: 'the turn is held after the question was filed' }).toBe(true);
      const live = log.locator('[data-turn-asks] [data-ask-card-row]', { hasText: ownerQuestion(k) });
      await expect(live).toHaveCount(1);
      await expect(live).toBeVisible();
      expect(waiting.has(k), 'still held when the card was seen').toBe(true);
      const id = (await live.getAttribute('data-ask-card-row')) || '';
      expect(id).toMatch(/^\d+$/);

      release(k);
      const card = log.locator(`[data-owner-ask-id="${id}"]`);
      await expect(card).toHaveCount(1, { timeout: 20_000 });
      await expect(card).toBeVisible();
      await expect(card).toHaveAttribute('data-owner-ask-state', 'waiting');
      await expect(card.getByRole('button', { name: /Amber box/ })).toBeVisible();
      // One card for the ask: no inline copy left at the chat's end or pinned.
      await expect(log.locator(`[data-ask-card-row="${id}"]`)).toHaveCount(0);
      await expect(log.locator(`[data-ask-card-id="${id}"]`)).toHaveCount(0);
    });

    test("the notification of the chief's ask opens its chat at the card", async ({ page }) => {
      test.setTimeout(120_000);
      const k = 'tap' + label + stamp;
      await signIn(page, origin);
      await page.goto(origin + '/agents/' + chiefName);
      const form = page.locator('#chat-form');
      await expect(form).toBeVisible();
      const sid = (await form.getAttribute('data-session')) || '';
      expect(sid).toMatch(/^\d+$/);
      const card = await askWhileWaiting(page, k);
      const id = (await card.getAttribute('data-ask-card-row')) || '';
      release(k);
      const log = page.locator('#chat-log');
      await expect(log).toContainText(`ASKED-${k}`);
      // The chat moves on: three long replies below the card.
      for (let i = 0; i < 3; i++) {
        await send(page, `More context please FILL-${k}${i}`);
        await expect(log).toContainText(`FILLED-${k}${i}`);
      }
      // The positive control: opened plainly, the chat is at its end and the
      // card is out of view.
      await page.goto(`${origin}/agents/${chiefName}?session=${sid}`);
      await expect(log).toContainText(`FILLED-${k}2`);
      await expect(log.locator(`[data-ask-card-row="${id}"]`)).not.toBeInViewport();

      // The notification's URL: that chat, at the card.
      await page.goto(`${origin}/asks/open/ask-${id}`);
      await expect(page).toHaveURL(`${origin}/agents/${chiefName}?session=${sid}#ask-card-${id}`);
      const target = page.locator(`#chat-log [data-ask-card-row="${id}"]`);
      await expect(target).toBeVisible();
      await expect(target).toBeInViewport();
      await expect(target.locator('[data-ask-card-option]')).toHaveText(['Stable', 'Beta']);
    });
  });
}
