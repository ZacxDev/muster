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
//     stopped; the others still run); the card stays open, that row reads
//     Stopped with no button, and the others keep their Stop, so a second
//     agent is stopped in the same sitting.
//
// And a SLEEPING AGENT'S PAGE (internal/ui/agent_sleep.go): it says Asleep and
// what wakes it in one plain line, with a Wake button of at least 44px, fits
// the screen, and Wake wakes it.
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

    test('the card lists the agents holding the slots, and stops two of them in one sitting', async ({ page }) => {
      const s = JSON.parse(fix('seed', '1', prefix)) as Seeded;
      await signIn(page, origin);
      await page.goto(origin + '/asks');
      const card = page.locator(`#ask-${s.card}`);
      await expect(card).toBeVisible();
      await expect(card).toContainText('Your agents: 3 of ');
      // Each agent the card lists is a row.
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

      // Two stops in one sitting: the card stays open after each, the stopped
      // row reads Stopped with no button, and every other row keeps its Stop.
      const row = (i: number) => page.locator(`#ask-${s.card} [data-chief-slot][data-agent-id="${s.agents[i]}"]`);
      await stop.click();
      await page.waitForURL(new RegExp(`/asks#ask-${s.card}$`));
      await expect(row(1).locator('[data-chief-slot-stopped]')).toHaveText('Stopped');
      await expect(row(1).locator('[data-chief-slot-stop]')).toHaveCount(0);
      await expect(row(0).locator('[data-chief-slot-stop]')).toHaveText('Stop');
      await expect(row(2).locator('[data-chief-slot-stop]')).toHaveText('Stop');

      await row(2).locator('[data-chief-slot-stop]').click();
      await page.waitForURL(new RegExp(`/asks#ask-${s.card}$`));
      await expect(row(2).locator('[data-chief-slot-stopped]')).toHaveText('Stopped');
      await expect(row(1).locator('[data-chief-slot-stopped]')).toHaveText('Stopped');
      await expect(row(0).locator('[data-chief-slot-stop]')).toHaveText('Stop');

      // THOSE two agents are stopped, the third still runs.
      expect(fix('status', '1', String(s.agents[1]))).toBe('stopped');
      expect(fix('status', '1', String(s.agents[2]))).toBe('stopped');
      expect(fix('status', '1', String(s.agents[0]))).toBe('running');
    });

    test('a sleeping agent says so, and wakes from its page', async ({ page }) => {
      const a = JSON.parse(fix('asleep', '1', `${prefix}-${label}`)) as { id: number; name: string };
      await signIn(page, origin);
      await page.goto(origin + '/agents/' + a.name);
      await expect(page.locator('#agent-strip [data-agent-sleep]')).toHaveText('Asleep');
      await expect(page.locator('#agent-status')).toHaveAttribute('data-agent-status', 'asleep');
      const notice = page.locator('#agent-notices [data-agent-sleep-notice="asleep"]');
      await expect(notice).toContainText('Asleep. Wakes when you message it.');
      const wake = notice.locator('[data-agent-wake]');
      await expect(wake).toHaveText('Wake');
      await expect.poll(async () => (await wake.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);

      await wake.click();
      await page.waitForURL(new RegExp(`/agents/${a.name}`));
      await expect(page.locator('[data-agent-wake]')).toHaveCount(0);
      await expect.poll(() => fix('status', '1', String(a.id)), { timeout: 30_000 }).toBe('running');
    });
  });
}
