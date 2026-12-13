import { execFileSync } from 'node:child_process';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { chiefSlotsPort, dsn, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE CHIEF'S SLOTS CARD (internal/api/chief_slots_card.go; docs/attention.md
// "The chief's slots card"), in a real browser against a real muster-server
// with task routing on (the chief's ledger) and the noop provisioner (the
// browser Stop's own lifecycle), at a phone (390×844) and a desktop
// (1280×800):
//
//   - the card on the Asks feed lists each agent holding a slot — its name,
//     its task's number and status, its last activity — each with a Stop of
//     at least 44px;
//   - a tap on one row's Stop stops THAT agent (the fixture reads it
//     stopped; the others still run), and the card follows: a slot is free,
//     so it is drawn settled in its place, with no rows left to stop.
//
// The rows are fixture rows (e2e/slotsfix): three running agents the chief
// started (recorded in its ledger), their tasks, and the owner's open card.
//
// 🔴 REGRESSION: on origin/main there is no slots card (attention_asks has no
// chief_slots column), so the fixture itself fails there.

const origin = `http://localhost:${chiefSlotsPort}`;
const stamp = Date.now().toString(36);
const prefix = 'e2e-slots-' + stamp;
let server: Running | undefined;
type Seeded = { card: number; agents: number[]; tasks: number[]; names: string[] };

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/slotsfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, chiefSlotsPort, {
    MUSTER_PLUGINS: '1',
    MUSTER_TASK_ROUTING: '1',
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
  });
});

test.afterAll(async () => {
  try {
    fix('clear', '1', prefix);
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

    test('the card lists the agents holding the slots, and a Stop stops that one', async ({ page }) => {
      const s = JSON.parse(fix('seed', '1', prefix)) as Seeded;
      await signIn(page, origin);
      await page.goto(origin + '/attention');
      const card = page.locator(`#ask-${s.card}`);
      await expect(card).toBeVisible();
      await expect(card).toContainText("Chief's slots");
      // Each of the fixture's agents is a row (the shared database may hold
      // other starts of the operator's chief: they are rows too).
      for (let i = 0; i < 3; i++) {
        const row = card.locator(`[data-chief-slot][data-agent-id="${s.agents[i]}"]`);
        await expect(row.locator('[data-chief-slot-task]')).toHaveText(`Task #${s.tasks[i]}`);
        await expect(row.locator('[data-chief-slot-name]')).toHaveAttribute('href', `/agents/${s.names[i]}`);
      }
      const first = card.locator(`[data-chief-slot][data-agent-id="${s.agents[0]}"]`);
      await expect(first.locator('[data-chief-slot-task-status]')).toHaveText('Ready for review');
      await expect(first.locator('[data-chief-slot-activity]')).toHaveText('Active 3d ago');
      const second = card.locator(`[data-chief-slot][data-agent-id="${s.agents[1]}"]`);
      await expect(second.locator('[data-chief-slot-task-status]')).toHaveText('In progress');
      await expect(second.locator('[data-chief-slot-activity]')).toHaveText('Active 2d ago');

      // The Stop is a real target on either screen (polled: the feed may
      // still be settling its layout).
      const stop = second.locator('[data-chief-slot-stop]');
      await expect(stop).toHaveText('Stop');
      await expect.poll(async () => (await stop.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);

      await stop.click();
      // Back on the feed at the card: settled there once a slot is free (the
      // fixture's three of five), redrawn otherwise.
      await page.waitForURL(new RegExp(`/attention(\\?settled=${s.card})?#ask-${s.card}$`));
      // THAT agent is stopped, the others still run.
      await expect.poll(() => fix('status', '1', String(s.agents[1]))).toBe('stopped');
      expect(fix('status', '1', String(s.agents[0]))).toBe('running');
      expect(fix('status', '1', String(s.agents[2]))).toBe('running');
      // The row follows: the stopped agent holds no slot, so it is no longer
      // on the card, and nothing on the card stops it again.
      const after = page.locator(`#ask-${s.card}`);
      await expect(after).toBeVisible();
      await expect(after.locator(`[data-chief-slot][data-agent-id="${s.agents[1]}"]`)).toHaveCount(0);
      if (new URL(page.url()).searchParams.has('settled')) {
        await expect(after.locator('[data-chief-slot-stop]')).toHaveCount(0);
      }
    });
  });
}
