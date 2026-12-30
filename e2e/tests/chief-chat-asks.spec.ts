import { execFileSync } from 'node:child_process';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { chiefChatAsksPort, dsn, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// EVERY ASK THE CHIEF RAISES IS ANSWERED IN ITS CHAT (internal/api
// chief_chat_asks.go; docs/chief.md "Asks in the chief's chat"), in a real
// browser against a real muster-server, at a phone (390×844) and a desktop
// (1280×800). An operator report: the chief requested a call invite and said
// "Muster is waiting for your approval", and the approval was on the Asks page
// alone — its chat drew no ask card at all.
//
//   - the call invite's approval card and the "Task #N needs you" card are
//     drawn in the chat, each under the call that raised it, and each is
//     answered there with one tap: the card turns answered, the page never
//     leaves the chat, and the ask is answered through the owner's browser;
//   - an ask still open from an earlier primary (a fresh primary replaced it)
//     is drawn in neither the new primary nor a side chat: it is on the Asks
//     page and counted there, and answered there it closes;
//   - a side chat that raised nothing draws no ask, not even after a message.
//
// The chief, its chats and its asks are fixture rows (e2e/pluginfix chief,
// e2e/chiefaskfix): the rows a turn's call_invite and task_route_attention
// leave behind. What the chat draws of them, and the answer, are the server's.
//
// 🔴 REGRESSION: before #1430 the chat drew no card for either call. While every
// chief chat pinned the chief's open asks, the last test's side chat drew three.

const origin = `http://localhost:${chiefChatAsksPort}`;
const stamp = Date.now().toString(36);
const chiefName = 'e2e-asks-chief-' + stamp;
const chiefToken = 'e2e-asks-chief-token-not-a-real-one-' + stamp;
let server: Running | undefined;
let chiefMade = false;
type Seeded = { primary: number; invite: number; task: number; task_id: number; old: number; old_ask: number; side: number };

const run = (cmd: string, ...args: string[]) =>
  execFileSync('go', ['run', cmd, ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();
const fix = (...args: string[]) => run('./e2e/chiefaskfix', ...args);
const plugin = (...args: string[]) => run('./e2e/pluginfix', ...args);

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, chiefChatAsksPort, { MUSTER_TASK_ROUTING: '1' });
  plugin('chief', '1', chiefName, chiefToken);
  chiefMade = true;
});

test.afterAll(async () => {
  try {
    if (chiefMade) {
      fix('clear', '1', chiefName);
      plugin('rmagent', '1', chiefName);
    }
  } finally {
    await server?.stop();
  }
});

const sizes: [string, { width: number; height: number }][] = [
  ['phone', { width: 390, height: 844 }],
  ['desktop', { width: 1280, height: 800 }],
];

for (const [label, viewport] of sizes) {
  test.describe(label, () => {
    test.use({ viewport });

    test("the chief's call invite and task card are answered in its chat, and no other chat's ask is in it", async ({ page }) => {
      const s = JSON.parse(fix('seed', '1', chiefName)) as Seeded;
      await signIn(page, origin);
      const chatURL = `${origin}/agents/${chiefName}?session=${s.primary}`;
      await page.goto(chatURL);
      const log = page.locator('#chat-log');
      let navigated = 0;
      page.on('framenavigated', (f) => {
        if (f === page.mainFrame()) navigated++;
      });

      // The call invite's approval, under its call, with its two buttons.
      const invite = log.locator(`[data-ask-card-id="${s.invite}"]`);
      await expect(invite).toBeVisible();
      await expect(invite.locator('[data-ask-card-title]')).toHaveText(
        'Not confirmed as asked by you: your chief wants to pull one of your sessions into the HQ call. Invite it?');
      await expect(invite.locator('[data-ask-card-option]')).toHaveText(['Invite to the call', "Don't invite"]);
      await expect(invite.locator('[data-ask-card-details]')).toHaveAttribute('href', `/asks/asks/${s.invite}`);
      const decline = invite.locator('[data-ask-card-option]', { hasText: "Don't invite" });
      // A real target on either screen (polled: the log may still be laying out).
      await expect.poll(async () => (await decline.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
      await decline.click();
      await expect(log.locator(`[data-ask-card-id="${s.invite}"]`)).toHaveAttribute('data-ask-card', 'answered');
      await expect(log.locator(`[data-ask-card-id="${s.invite}"] [data-ask-card-answer-text]`)).toHaveText("Don't invite");
      expect(JSON.parse(fix('ask', '1', String(s.invite)))).toEqual({ status: 'answered', answer: "Don't invite", via: 'browser' });

      // The task's card, under its own call: answered with one tap.
      const task = log.locator(`[data-ask-card-id="${s.task}"]`);
      await expect(task.locator('[data-ask-card-title]')).toHaveText(`Task #${s.task_id} needs you: chief-asks: Lantern queue stalls`);
      await expect(task.locator('[data-ask-card-option]')).toHaveText([
        'agent_dispatch on pod/gateway: start a new agent on it',
        'agent_dispatch on pod/claude-code: start a new agent on it',
      ]);
      await task.locator('[data-ask-card-option]', { hasText: 'pod/claude-code' }).click();
      await expect(log.locator(`[data-ask-card-id="${s.task}"]`)).toHaveAttribute('data-ask-card', 'answered');
      expect(JSON.parse(fix('ask', '1', String(s.task)))).toEqual({
        status: 'answered', answer: 'agent_dispatch on pod/claude-code: start a new agent on it', via: 'browser' });

      // The earlier primary's open question is not in this chat.
      await expect(log.locator(`[data-ask-card-id="${s.old_ask}"]`)).toHaveCount(0);

      // Never left the chat.
      expect(page.url()).toBe(chatURL);
      expect(navigated).toBe(0);
      // And a reload draws the same: the two answered cards alone.
      await page.reload();
      await expect(log.locator(`[data-ask-card-id="${s.invite}"]`)).toHaveAttribute('data-ask-card', 'answered');
      await expect(log.locator(`[data-ask-card-id="${s.task}"]`)).toHaveAttribute('data-ask-card', 'answered');
      await expect(log.locator('[data-ask-card-row]')).toHaveCount(2);
    });

    test("a side chat draws none of the primary's asks; the Asks page has them all", async ({ page }) => {
      const s = JSON.parse(fix('seed', '1', chiefName)) as Seeded;
      await signIn(page, origin);
      await page.goto(`${origin}/agents/${chiefName}?session=${s.side}`);
      const log = page.locator('#chat-log');
      await expect(log).toContainText('The ferry leaves on the hour.');
      await expect(log.locator('[data-ask-card-row]')).toHaveCount(0);

      // Every one of them is on the Asks page, the earlier primary's included.
      await page.goto(`${origin}/asks`);
      for (const id of [s.task, s.invite, s.old_ask]) {
        await expect(page.locator(`#ask-${id}`)).toBeVisible();
      }

      // The earlier primary's is still in its own chat, answerable there.
      await page.goto(`${origin}/agents/${chiefName}?session=${s.old}`);
      const card = log.locator(`[data-ask-card-id="${s.old_ask}"]`);
      await expect(card.locator('[data-ask-card-title]')).toHaveText('Keep the night build on?');
      const off = card.locator('[data-ask-card-option]', { hasText: 'Turn it off' });
      await expect.poll(async () => (await off.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
      await off.click();
      await expect.poll(() => JSON.parse(fix('ask', '1', String(s.old_ask)))).toEqual({ status: 'answered', answer: 'Turn it off', via: 'browser' });
      await page.goto(`${origin}/asks`);
      await expect(page.locator(`#ask-${s.task}`)).toBeVisible();
      await expect(page.locator(`#ask-${s.old_ask}`)).toHaveCount(0);
    });
  });
}
