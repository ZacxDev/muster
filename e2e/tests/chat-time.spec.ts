import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { chatTimePort } from '../lib/env';
import { entryMatches, mirroredEntries, MirrorRig } from '../lib/mirrorhost';

// A CHAT MESSAGE'S TIME (internal/ui chat_time.go), in a mirrored window's
// Rendered view, against a REAL muster-server and a REAL muster-mirror built
// with `-tags e2emirror`, whose one window runs Claude Code over a transcript
// this spec writes, with the CLI's own record timestamps.
//
// The page's clock is Playwright's (clock.install), set to a fixed instant a
// few minutes after the messages; the server's clock is the real one, years
// later, so the "3m ago" a test reads can only be the PAGE's drawing (the
// server's own text for those messages is their date). The zone is UTC, so
// the title's local time is a literal.
test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, timezoneId: 'UTC', storageState: { cookies: [], origins: [] } });

const rig = new MirrorRig(chatTimePort, 'e2e-ctime');
const origin = rig.origin;
const viewOf = (win: string) => `/mirror/view?host=${encodeURIComponent(rig.host)}&session=work&window=${encodeURIComponent(win)}`;

// Records as the CLI writes them, with their timestamps.
const rec = (o: object) => JSON.stringify(o) + '\n';
const PROMPT_AT = '2000-06-15T11:57:00.000Z';
const REPLY_AT = '2000-06-15T11:58:00.000Z';
const PAGE_NOW = new Date('2000-06-15T12:00:00Z');

test.beforeAll(async () => {
  test.setTimeout(180_000);
  await rig.start();
  const tr = rig.transcript(
    rec({ type: 'user', promptId: 'p', origin: { kind: 'human' }, timestamp: PROMPT_AT, message: { role: 'user', content: 'when was this asked' } }) +
      rec({ type: 'assistant', timestamp: REPLY_AT, message: { content: [{ type: 'text', text: 'A minute later.' }] } }) +
      rec({ type: 'assistant', timestamp: REPLY_AT, message: { content: [{ type: 'tool_use', id: 'tu_1', name: 'Bash', input: { command: 'ls' } }] } }) +
      rec({ type: 'user', promptId: 'p', timestamp: REPLY_AT, message: { content: [{ type: 'tool_result', tool_use_id: 'tu_1', content: 'a', is_error: false }] } }),
    'one',
  );
  const now = Math.floor(Date.now() / 1000);
  const windows = rig.transcript(`work|@1|1|1|claude|${now - 60}|${tr}\n`, 'windows');
  await rig.startHost({ MUSTER_MIRROR_INTERACTIVE: '1', MUSTER_MIRROR_E2E_WINDOWS_FILE: windows, MUSTER_MIRROR_E2E_REFRESH: '300ms' });
});

test.afterAll(async () => {
  await rig.stopHost();
  await rig.stop();
});

async function openView(page: Page): Promise<void> {
  await rig.login(page);
  await expect.poll(() => rig.log.includes('connected to '), { message: `the host connected (log:\n${rig.log})`, timeout: 20_000 }).toBe(true);
  await expect
    .poll(async () => mirroredEntries(await (await page.request.get(origin + '/ui/nav/agents')).text()).filter((e) => e.state === 'online' && entryMatches(e.markup, 'data-mirror-claude')).length, {
      message: `the window is listed as Claude Code (muster-mirror log:\n${rig.log})`,
      timeout: 20_000,
    })
    .toBe(1);
  await page.clock.install({ time: PAGE_NOW });
  await page.goto(origin + viewOf('@1'));
  await expect(page.locator('#mv-log [data-bubble="user"]')).toContainText('when was this asked');
  await expect(page.locator('#mv-status')).toHaveText('Live');
}

// The label right after a bubble.
const timeAfter = (page: Page, role: string) => page.locator(`#mv-log [data-bubble="${role}"] + time[data-chat-time]`);

test('each message carries its time, by the page clock, with the absolute time in its title; a tool row carries none', async ({ page }) => {
  await openView(page);
  const asked = timeAfter(page, 'user');
  const said = timeAfter(page, 'assistant');
  await expect(asked).toHaveText('3m ago');
  await expect(asked).toHaveAttribute('datetime', '2000-06-15T11:57:00Z');
  await expect(asked).toHaveAttribute('title', '15 Jun 2000, 11:57 am');
  await expect(said).toHaveText('2m ago');
  await expect(said).toHaveAttribute('title', '15 Jun 2000, 11:58 am');
  // Two messages, two labels: the tool call and its result have none.
  await expect(page.locator('#mv-log [data-tool-row]')).toHaveCount(1);
  await expect(page.locator('#mv-log time[data-chat-time]')).toHaveCount(2);
  // Under its own bubble, on its side, inside the phone's width.
  for (const [role, side] of [['user', 'right'], ['assistant', 'left']] as const) {
    const b = (await page.locator(`#mv-log [data-bubble="${role}"]`).boundingBox())!;
    const l = (await timeAfter(page, role).boundingBox())!;
    expect(l.y, `${role}: the label is under its bubble`).toBeGreaterThanOrEqual(b.y + b.height - 1);
    expect(l.y - (b.y + b.height), `${role}: and close under it`).toBeLessThan(12);
    if (side === 'right') expect(Math.abs(l.x + l.width - (b.x + b.width)), 'right-aligned with the bubble').toBeLessThan(6);
    else expect(Math.abs(l.x - b.x), 'left-aligned with the bubble').toBeLessThan(6);
    expect(l.height, `${role}: one line`).toBeLessThan(20);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth), 'no sideways scroll').toBe(0);
  // A touch screen has no hover: a tap shows the date and time, another
  // how long ago.
  await asked.tap();
  await expect(asked).toHaveText('15 Jun 2000, 11:57 am');
  await expect(said, 'only the tapped one').toHaveText('2m ago');
  await asked.tap();
  await expect(asked).toHaveText('3m ago');
});

test('the labels move with the clock, with no reload', async ({ page }) => {
  await openView(page);
  const asked = timeAfter(page, 'user');
  await expect(asked).toHaveText('3m ago');
  await page.evaluate(() => ((window as unknown as { __sameDoc: number }).__sameDoc = 1));
  // Every layout shift from here on, with what moved.
  await page.evaluate(() => {
    const w = window as unknown as { __shifts: string[] };
    w.__shifts = [];
    new PerformanceObserver((l) => {
      for (const e of l.getEntries() as unknown as { value: number; sources?: { node?: Node }[] }[]) {
        w.__shifts.push(`${e.value.toFixed(5)}:${(e.sources || []).map((s) => (s.node && (s.node as Element).tagName) || '?').join(',')}`);
      }
    }).observe({ type: 'layout-shift' });
  });
  // 31 minutes on: the page's ticker (every 30 s) redraws every label.
  await page.clock.fastForward('31:00');
  await expect(asked).toHaveText('34m ago');
  await expect(timeAfter(page, 'assistant')).toHaveText('33m ago');
  // A redraw to a longer text moves nothing (the label's box is fixed).
  // REGRESSION TEST: "3m ago" → "34m ago" moved the right-aligned label's
  // left edge — a layout shift on every tick.
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
  expect(await page.evaluate(() => (window as unknown as { __shifts: string[] }).__shifts), 'no layout shift from the redraw').toEqual([]);
  // And a day on.
  await page.clock.fastForward('24:00:00');
  await expect(asked).toHaveText('1d ago');
  expect(await page.evaluate(() => (window as unknown as { __sameDoc?: number }).__sameDoc), 'the same document: no reload').toBe(1);
});
