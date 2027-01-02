import { Page } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import path from 'node:path';
import { test, expect } from '../lib/fixtures';
import { chiefChatWidthPort, dsn, repoRoot } from '../lib/env';
import { entryMatches, mirroredEntries, MirrorRig } from '../lib/mirrorhost';
import { signIn } from '../lib/signin';

// THE CHIEF'S CHAT, AND A DISPATCHED AGENT'S, FILL THEIR COLUMN AS A MIRRORED
// SESSION'S DOES (an owner report: the chief's chat did not use the window's
// width the way other sessions' chats do). Below lg the agent page's chat
// column was capped at max-w-xl (576px): in a 749px window its log was 544px,
// a mirrored session's Rendered view about 725. From lg up the page keeps its
// persistent sidebar, so the column there is the one right of it.
//
// What each viewport asserts, as relationships read off the page (no pixel
// value is pinned):
//   - each chat log (the chief's, a dispatched agent's) is its column's width
//     less the column's own horizontal padding: no cap inside the column;
//   - the mirrored view's log is likewise its column (the window) less its
//     padding, and the two paddings are one spacing step apart at most;
//   - the chief's log and composer are the dispatched agent's, within 1px.
//
// Every value here is invented fixture data: the agents are e2e/ccfix rows,
// their transcripts e2e/mkchat's, the mirrored window a fake host's.

const rig = new MirrorRig(chiefChatWidthPort, 'e2e-ccw', {
  MUSTER_AGENT_KINDS: 'gateway,claude-code',
  MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
  MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
  MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-alpha',
});
const origin = rig.origin;
const stamp = Date.now().toString(36);
const OWNER = '1';
const CHIEF = `e2e-ccw-chief-${stamp}`;
const AGENT = `e2e-ccw-agent-${stamp}`;
// Long enough that a bubble reaches its max width at every viewport.
const LONG = 'The nightly fleet check flagged one node as not ready; it rebooted once this week and its metrics came back after the gap. '.repeat(6);

const go = (pkg: string, args: string[], env: NodeJS.ProcessEnv = {}, input?: string) =>
  execFileSync('go', ['run', pkg, ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn, ...env }, input }).toString().trim();
const rec = (o: object) => JSON.stringify(o) + '\n';

test.beforeAll(async () => {
  test.setTimeout(240_000);
  await rig.start();
  go('./e2e/ccfix', ['agent', OWNER, CHIEF, 'alpha', `e2e-ccw-chief-token-${stamp}`, 'chief']);
  go('./e2e/ccfix', ['agent', OWNER, AGENT, 'alpha', `e2e-ccw-agent-token-${stamp}`]);
  for (const name of [CHIEF, AGENT]) {
    go('./e2e/mkchat', [], { MUSTER_E2E_AGENT: name, MUSTER_E2E_APPEND: '1' }, JSON.stringify([
      { role: 'user', content: LONG },
      { role: 'assistant', content: LONG },
    ]));
  }
  const tr = rig.transcript(
    rec({ type: 'user', promptId: 'p', origin: { kind: 'human' }, message: { role: 'user', content: LONG } }) +
      rec({ type: 'assistant', message: { content: [{ type: 'text', text: LONG }] } }),
  );
  await rig.startHost({ MUSTER_MIRROR_E2E_SESSIONS: 'main', MUSTER_MIRROR_E2E_CLAUDE: 'main=' + tr });
});

test.afterAll(async () => {
  try {
    go('./e2e/ccfix', ['rmagent', OWNER, CHIEF]);
    go('./e2e/ccfix', ['rmagent', OWNER, AGENT]);
  } finally {
    await rig.stop();
  }
});

// shot saves a screenshot when MUSTER_E2E_CHIEF_SHOTS names a directory (the
// before/after images a reviewer compares); a generator, never an assertion.
async function shot(page: Page, name: string) {
  const dir = process.env.MUSTER_E2E_CHIEF_SHOTS;
  if (dir) await page.screenshot({ path: path.join(dir, name) });
}

type Fit = { column: number; log: number; pad: number; form: number };

// agentFit reads an agent page's chat: the column the chat sits in (the
// <main>'s parent's content box: the window below lg, the room right of the
// sidebar from lg up), the log's width, the <main>'s own horizontal padding,
// and the composer's width.
async function agentFit(page: Page, name: string, chief: boolean): Promise<Fit> {
  await page.goto(origin + '/agents/' + name);
  await expect(page.locator('#chat-form')).toBeVisible();
  await expect(page.locator('#chat-log .rounded-2xl').first()).toBeVisible();
  // The chief's page is the chief's (its sessions strip), the agent's is not.
  await expect(page.locator('[data-chief-strip-row]')).toHaveCount(chief ? 1 : 0);
  return page.evaluate(() => {
    const log = document.querySelector('#chat-log')!;
    const main = log.closest('main')!;
    const wrap = main.parentElement!;
    const px = (el: Element) => {
      const s = getComputedStyle(el);
      return parseFloat(s.paddingLeft) + parseFloat(s.paddingRight);
    };
    return {
      column: wrap.getBoundingClientRect().width - px(wrap),
      log: log.getBoundingClientRect().width,
      pad: px(main),
      form: document.querySelector('#chat-form')!.getBoundingClientRect().width,
    };
  });
}

// mirrorFit reads a mirrored session's Rendered view the same way: its log is
// the column itself (the window), and its content box is the conversation.
async function mirrorFit(page: Page): Promise<Fit> {
  await expect
    .poll(async () => {
      if (!rig.log.includes('muster-mirror: connected to ')) return 'not connected';
      const rows = mirroredEntries(await (await page.request.get(origin + '/ui/nav/agents')).text()).filter((e) => entryMatches(e.markup, 'data-mirror-claude'));
      if (!rows.length || rows.some((e) => e.state === 'offline')) return 'main not online';
      return 'ready';
    }, { timeout: 20_000 })
    .toBe('ready');
  await page.goto(origin + `/mirror/view?host=${encodeURIComponent(rig.host)}&session=main`);
  await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 15_000 });
  await expect(page.locator('#mv-log .rounded-2xl').first()).toBeVisible();
  return page.evaluate(() => {
    const log = document.querySelector('#mv-log')!;
    const s = getComputedStyle(log);
    const pad = parseFloat(s.paddingLeft) + parseFloat(s.paddingRight);
    const w = log.getBoundingClientRect().width;
    return { column: w, log: w - pad, pad, form: document.querySelector('#mv-form')!.getBoundingClientRect().width };
  });
}

// One spacing step a side (px-3 against px-4): the most the two gutters may
// differ by and still be "the same padding".
const STEP = 8;

for (const w of [390, 749, 768, 1023, 1280, 1920]) {
  test.describe(`${w}px`, () => {
    test.use({ viewport: { width: w, height: 900 }, storageState: { cookies: [], origins: [] } });

    test('the chief chat and a dispatched agent chat fill their column as a mirrored session does', async ({ page }) => {
      await signIn(page, origin);
      const agent = await agentFit(page, AGENT, false);
      const chief = await agentFit(page, CHIEF, true);
      await shot(page, `chief-chat-${w}.png`);
      const mirror = await mirrorFit(page);
      const info = JSON.stringify({ chief, agent, mirror });
      // The measurements, in the report: what a reviewer compares.
      test.info().annotations.push({ type: 'fit', description: info });

      // The reference: the mirrored view's log is its column less its padding.
      expect(mirror.column, `the mirrored view's log is the window ${info}`).toBeCloseTo(w, 0);
      expect(Math.abs(chief.pad - mirror.pad), `the chat's gutter is the mirrored view's, within a step ${info}`).toBeLessThanOrEqual(STEP);

      for (const [who, fit] of [['the chief', chief], ['a dispatched agent', agent]] as const) {
        expect.soft(Math.abs(fit.column - fit.log - fit.pad), `${who}'s chat log fills its column less its padding ${info}`).toBeLessThanOrEqual(1);
        expect.soft(Math.abs(fit.column - fit.log - (mirror.column - mirror.log)), `${who}'s chat leaves no more room than the mirrored view's ${info}`).toBeLessThanOrEqual(STEP);
        expect.soft(Math.abs(fit.form - fit.log), `${who}'s composer is its log's width ${info}`).toBeLessThanOrEqual(1);
      }
      expect.soft(Math.abs(chief.log - agent.log), `the chief's log is the agent's ${info}`).toBeLessThanOrEqual(1);
      expect.soft(Math.abs(chief.form - agent.form), `the chief's composer is the agent's ${info}`).toBeLessThanOrEqual(1);
    });
  });
}
