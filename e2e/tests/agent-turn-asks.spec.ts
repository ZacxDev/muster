import { execFileSync } from 'node:child_process';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { agentTurnAsksConnectPort, agentTurnAsksPort, dsn, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// A DISPATCHED AGENT'S ASK IS IN ITS CHAT WHILE ITS TURN RUNS (internal/api
// chat_turn_asks.go, ui/turn_asks.go; docs/attention.md "Asks in the chat"),
// the owner's click path in a real browser against a real muster-server, at
// a phone (390×844) and a desktop (1280×800):
//
//   the owner has the agent's chat open → the agent asks over its real /mcp
//   door (attention_ask) and blocks on the answer (attention_wait): its turn
//   has stored nothing yet → the card appears at the end of the chat, with
//   no reload → the owner answers it there → the card turns answered in
//   place, the page never leaves the chat, and the agent's wait returns the
//   answer → a reload still draws it answered, with the answer.
//
// ⚠ WHAT IS PLAYED: the agent's runtime. The agent is a fixture row
// (e2e/pluginfix agent) and its calls are made here with its token, as its
// runtime would make them. The ask, the chat, the slot's re-read, the answer
// route and the wait are muster's own.
//
// 🔴 REGRESSION: before this change the chat drew no card for an ask whose
// turn was not stored — the slot does not exist there, so the first
// expectation on the card fails.

const origin = `http://localhost:${agentTurnAsksPort}`;
const connectURL = `http://127.0.0.1:${agentTurnAsksConnectPort}`;
const stamp = Date.now().toString(36);
let server: Running | undefined;
const made: string[] = [];

const plugin = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, agentTurnAsksPort, {
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x3d).toString('base64'),
    MUSTER_CONNECT_PORT: String(agentTurnAsksConnectPort),
    MUSTER_AGENT_CONNECT_URL: connectURL,
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
  });
});

test.afterAll(async () => {
  try {
    for (const name of made) plugin('rmagent', '1', name);
  } finally {
    await server?.stop();
  }
});

async function mcpCall(token: string, name: string, args: Record<string, unknown>): Promise<{ text: string; isError: boolean }> {
  const r = await fetch(connectURL + '/mcp', {
    method: 'POST',
    headers: { 'X-Muster-Token': token, 'Content-Type': 'application/json', Accept: 'application/json, text/event-stream' },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } }),
  });
  expect(r.status, 'the /mcp door answered').toBe(200);
  const j = (await r.json()) as { result?: { content: { text: string }[]; isError?: boolean }; error?: unknown };
  expect(j.error, JSON.stringify(j.error)).toBeUndefined();
  return { text: j.result!.content[0].text, isError: !!j.result!.isError };
}

const sizes: [string, { width: number; height: number }][] = [
  ['phone', { width: 390, height: 844 }],
  ['desktop', { width: 1280, height: 800 }],
];

for (const [label, viewport] of sizes) {
  test.describe(label, () => {
    test.use({ viewport });

    test("the agent's ask appears in its chat mid-turn, is answered there, and stays answered after a reload", async ({ page }) => {
      test.setTimeout(120_000);
      const name = `e2e-turn-asks-${label}-${stamp}`;
      const token = `e2e-turn-asks-token-not-a-real-one-${label}-${stamp}`;
      plugin('agent', '1', name, token);
      made.push(name);

      await signIn(page, origin);
      // The chat first: opening it makes the agent's chat, the one its turn
      // runs in.
      await page.goto(`${origin}/agents/${name}`);
      const log = page.locator('#chat-log');
      await expect(log).toBeVisible();
      await expect(log.locator('#chat-turn-asks')).toHaveCount(1);
      const chatURL = page.url();
      let navigated = 0;
      page.on('framenavigated', (f) => {
        if (f === page.mainFrame()) navigated++;
      });

      // The agent asks, then blocks on the answer: its turn stores nothing.
      const question = 'Merge the parser branch now?';
      const asked = await mcpCall(token, 'attention_ask', { question, options: ['Merge', 'Wait for review'] });
      expect(asked.isError, asked.text).toBe(false);
      const id = (JSON.parse(asked.text) as { id: number }).id;
      expect(id).toBeGreaterThan(0);
      const waited = mcpCall(token, 'attention_wait', { id, wait_seconds: 90 });

      // The card appears at the end of the chat, with no reload.
      const card = log.locator(`#chat-turn-asks [data-ask-card-id="${id}"]`);
      await expect(card).toHaveAttribute('data-ask-card', 'open', { timeout: 15_000 });
      await expect(card.locator('[data-ask-card-title]')).toHaveText(question);
      await expect(card.locator('[data-ask-card-option]')).toHaveText(['Merge', 'Wait for review']);
      const option = card.locator('[data-ask-card-option]', { hasText: 'Wait for review' });
      await expect.poll(async () => (await option.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);

      // Answered in the chat: the card turns answered in place.
      await option.click();
      const answered = log.locator(`[data-ask-card-id="${id}"]`);
      await expect(answered).toHaveAttribute('data-ask-card', 'answered');
      await expect(answered.locator('[data-ask-card-answer-text]')).toHaveText('Wait for review');
      expect(page.url()).toBe(chatURL);
      expect(navigated).toBe(0);

      // The agent's wait returns the answer.
      expect(JSON.parse((await waited).text)).toMatchObject({ id, status: 'answered', answer: 'Wait for review' });

      // A reload draws it answered, with the answer, once.
      await page.reload();
      await expect(log.locator(`[data-ask-card-id="${id}"]`)).toHaveCount(1);
      await expect(log.locator(`[data-ask-card-id="${id}"]`)).toHaveAttribute('data-ask-card', 'answered');
      await expect(log.locator(`[data-ask-card-id="${id}"] [data-ask-card-answer-text]`)).toHaveText('Wait for review');
      await expect(log.locator(`[data-ask-card-id="${id}"] [data-ask-card-option]`)).toHaveCount(0);
    });
  });
}
