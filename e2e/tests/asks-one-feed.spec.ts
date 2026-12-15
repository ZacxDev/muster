import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import type { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { asksOneFeedPort, dsn, repoRoot } from '../lib/env';
import { writeFileAtomic } from '../lib/atomic';
import { cc, MirrorRig } from '../lib/mirrorhost';

// THE ASKS PAGE, AS THE OWNER WORKS THROUGH IT (operator decisions: fill the
// width; address every ask from the page; one feed and a History link), on a
// real muster-server and a real muster-mirror (`-tags e2emirror`, tmux faked
// by files), at a wide desktop (1504×900, the window the owner measured) and
// a phone (390×844, touch):
//
//   - the feed fills the width: three columns of cards at 1504px (two in a
//     1152px column before), one on a phone with nothing scrolling sideways;
//   - a waiting window's card shows what it waits on (the pending command),
//     and its reply is QUEUED in place: the card says Queued, nothing is
//     typed into the prompt, and once the prompt is answered in the session
//     the reply lands in THAT window (the host's paste record), once, the
//     page never navigating; another window's queued reply is cancelled from
//     its card and never sent, and its Done takes the card off the feed for
//     good (a reload does not bring it back while it waits the same wait);
//   - a reply draft is a card of the same feed;
//   - History, at the top of the page, reaches Done.
//
// 🔴 RED AT THE BASE: two columns in a capped column, no reply box, no Done,
// the draft on a tab of its own, no History link — and, before the queue, a
// reply posted to the send route, which the hub's prompt guard refused.

const rig = new MirrorRig(asksOneFeedPort, 'e2e-onefeed', {
  MUSTER_PLUGINS: '1',
  MUSTER_TASK_ROUTING: '1',
  MUSTER_FOCUS_INTERVAL: '0',
  // The send queue sends after 1 s idle (its minimum), so a queued reply
  // lands within the test's wait once the prompt is answered.
  MUSTER_SEND_QUEUE_IDLE: '1s',
});
const origin = rig.origin;
const stamp = Date.now().toString(36);
const agent = 'e2e-onefeed-' + stamp;
type Ids = { deploy: number; freetext: number; rotate: number; notice: number; answered: number; draft: number; task: number };
let ids: Ids;
let seeded = false;
// The two waiting windows: plum is replied to, kiwi is marked Done. Their
// session names carry the stamp, so another spec's windows never match.
const PLUM = 'plum' + stamp, KIWI = 'kiwi' + stamp;
const transcripts: Record<string, string> = {};

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/asksfeedfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

// waiting puts window name's Claude Code at its prompt, waiting on the owner
// (its sessions file's status), since at (ms).
const waiting = (name: string, at: number) =>
  writeFileAtomic(transcripts[name] + '.status', JSON.stringify({ status: 'waiting', statusUpdatedAt: at }));

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(240_000);
  await rig.start();
  const now = Math.floor(Date.now() / 1000);
  const lines: string[] = [];
  [PLUM, KIWI].forEach((s, i) => {
    // Each waits on a Bash command's permission prompt: the call has no
    // result yet (what the host reads as the window's Pending).
    transcripts[s] = rig.transcript(
      cc.prompt(`the prompt of ${s}`) + cc.reply(`Finished the work in ${s}. Publishing now.`) + cc.toolUse('t-' + s, 'Bash', { command: `npm publish --tag ${s}` }),
      'w' + i,
    );
    waiting(s, Date.now() - 60_000 * (i + 1));
    lines.push(`${s}|@${i + 1}|1|1|claude|${now - 60 * (i + 1)}|${transcripts[s]}`);
  });
  await rig.startHost({ MUSTER_MIRROR_INTERACTIVE: '1', MUSTER_MIRROR_E2E_WINDOWS_FILE: rig.transcript(lines.join('\n') + '\n', 'windows'), MUSTER_MIRROR_E2E_REFRESH: '300ms' });
  ids = JSON.parse(fix('seed', '1', agent)) as Ids;
  seeded = true;
});

test.afterAll(async () => {
  try {
    if (seeded) fix('clear', '1', agent);
  } finally {
    await rig.stop();
  }
});

// sessionCard is window name's waiting card on the feed.
const sessionCard = (page: Page, name: string) => page.locator('#attention-items > li[data-kind="session"]').filter({ hasText: name });

async function openFeed(page: Page) {
  await rig.login(page);
  await rig.waitListed(page, PLUM);
  await page.goto(origin + '/attention');
  await expect(sessionCard(page, PLUM)).toBeVisible({ timeout: 20_000 });
  await expect(sessionCard(page, KIWI)).toBeVisible();
}

// columns is the feed grid's laid-out column count, its right edge, and the
// document's sideways overflow.
const layout = (page: Page) =>
  page.evaluate(() => {
    // The feed's grid: its wrapper (the one feed), else the queue's list
    // itself (a page from before it, where the list was the grid).
    const g = (document.querySelector('[data-asks-feed-grid]') ?? document.getElementById('attention-items')) as HTMLElement | null;
    if (!g) return { cols: 0, right: 0, overflow: -1 };
    const cols = getComputedStyle(g).gridTemplateColumns.split(' ').filter(Boolean).length;
    return { cols, right: Math.round(g.getBoundingClientRect().right), overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth };
  });

test.describe('wide desktop 1504×900', () => {
  test.use({ viewport: { width: 1504, height: 900 } });

  test('the feed fills the width in three columns; a waiting window is replied to and another marked Done in place; a draft is a card; History reaches Done', async ({ page }) => {
    await openFeed(page);

    // WIDTH: three columns, the grid reaching the window's right gutter.
    const l = await layout(page);
    expect(l.cols, 'columns at 1504px').toBe(3);
    expect(l.right, 'the feed reaches the right of the window (its 16px gutter)').toBeGreaterThanOrEqual(1504 - 24);
    expect(l.overflow, 'nothing scrolls sideways').toBeLessThanOrEqual(0);
    // Three cards share the first row (measured, not read from the CSS).
    const lefts = await page.locator('#attention-items > li[data-asks-card]').evaluateAll((els) => {
      const top = Math.min(...els.map((e) => Math.round(e.getBoundingClientRect().top)));
      return [...new Set(els.filter((e) => Math.abs(e.getBoundingClientRect().top - top) < 2).map((e) => Math.round(e.getBoundingClientRect().left)))];
    });
    expect(lefts.length, `cards side by side in the first row: ${lefts}`).toBe(3);

    // A WAITING WINDOW'S CARD SAYS WHAT IT WAITS ON: the command at its
    // permission prompt, read by its host.
    const plum = sessionCard(page, PLUM);
    await expect(plum.locator('[data-attention-text]')).toContainText(`npm publish --tag ${PLUM}`);
    // ITS REPLY IS QUEUED, IN PLACE. The prompt is answered in the session,
    // never here: the reply waits in the session's send queue, the card says
    // so, and nothing is typed into the prompt.
    const box = plum.locator('textarea[name="text"]');
    await expect(box).toBeVisible();
    const url0 = page.url();
    const pasted = transcripts[PLUM] + '.pasted';
    const pastedNow = () => (fs.existsSync(pasted) ? fs.readFileSync(pasted, 'utf8') : '');
    const before = pastedNow();
    await box.fill('Ship it, then stop.');
    const queued = page.waitForResponse((r) => new URL(r.url()).pathname === '/send-queue' && r.request().method() === 'POST');
    await plum.locator('[data-asks-reply-send]').click();
    expect((await queued).status(), 'the queue took it').toBe(204);
    const row = plum.locator('[data-asks-queued]');
    await expect(row, 'the card says the reply is queued').toHaveCount(1);
    await expect(row.locator('[data-asks-queued-state]')).toHaveText('Queued');
    await expect(row).toContainText('Ship it, then stop.');
    await expect(row.locator('[data-asks-queued-cancel]')).toBeVisible();
    await expect(box, 'the box is empty again').toHaveValue('');
    expect(page.url(), 'the page never navigated').toBe(url0);
    await page.waitForTimeout(2_500);
    expect(pastedNow().slice(before.length), 'nothing was typed into the prompt').toBe('');
    // The prompt is answered in the terminal (the command ran: Claude Code
    // back at its idle prompt), and the queued reply lands in THAT window.
    fs.appendFileSync(transcripts[PLUM], cc.toolResult('t-' + PLUM, 'published'));
    writeFileAtomic(transcripts[PLUM] + '.status', JSON.stringify({ status: 'idle', statusUpdatedAt: Date.now() }));
    await expect.poll(() => pastedNow().slice(before.length), { message: 'the window took the queued reply', timeout: 20_000 }).toContain('Ship it, then stop.');
    // Once: later passes of the queue send nothing more.
    await page.waitForTimeout(3_000);
    expect(pastedNow().slice(before.length).split('Ship it, then stop.').length - 1, 'the reply was sent exactly once').toBe(1);
    expect(page.url(), 'the page never navigated').toBe(url0);
    // The window no longer waits: its card leaves the feed.
    await expect(sessionCard(page, PLUM)).toHaveCount(0, { timeout: 15_000 });
    // The other window got nothing.
    const kiwiPasted = transcripts[KIWI] + '.pasted';
    expect(fs.existsSync(kiwiPasted) ? fs.readFileSync(kiwiPasted, 'utf8') : '', 'the reply went to its own window only').not.toContain('Ship it');

    // A QUEUED REPLY IS CANCELLED FROM ITS CARD, and never sent.
    const kiwi = sessionCard(page, KIWI);
    await kiwi.locator('textarea[name="text"]').fill('Never mind.');
    const queued2 = page.waitForResponse((r) => new URL(r.url()).pathname === '/send-queue' && r.request().method() === 'POST');
    await kiwi.locator('[data-asks-reply-send]').click();
    expect((await queued2).status()).toBe(204);
    await expect(kiwi.locator('[data-asks-queued]')).toHaveCount(1);
    const cancelled = page.waitForResponse((r) => /^\/send-queue\/\d+\/cancel$/.test(new URL(r.url()).pathname));
    await kiwi.locator('[data-asks-queued-cancel]').click();
    expect((await cancelled).status(), 'the queue cancelled it').toBe(204);
    await expect(kiwi.locator('[data-asks-queued]'), 'the card no longer lists it').toHaveCount(0);
    expect(page.url(), 'Cancel never navigated').toBe(url0);

    // DONE: the card leaves, and a reload does not bring it back.
    const done = page.waitForResponse((r) => new URL(r.url()).pathname === '/attention/sessions/done');
    await kiwi.locator('[data-asks-done]').click();
    expect((await done).status()).toBe(204);
    await expect(sessionCard(page, KIWI)).toHaveCount(0);
    expect(page.url(), 'Done never navigated').toBe(url0);
    await page.reload();
    await expect(page.locator(`#ask-${ids.deploy}`)).toBeVisible();
    await expect(sessionCard(page, KIWI), 'a reload brought the Done card back').toHaveCount(0);
    // The cancelled reply was never sent, the window still waiting or not.
    expect(fs.existsSync(kiwiPasted) ? fs.readFileSync(kiwiPasted, 'utf8') : '', 'the cancelled reply was never sent').not.toContain('Never mind.');

    // A DRAFT IS A CARD OF THE FEED (its drafts list, in the same grid).
    const draft = page.locator(`[data-asks-feed-grid] #asks-drafts-pending #draft-${ids.draft}`);
    await expect(draft).toBeVisible();
    await expect(draft.locator('[data-draft-approve]')).toBeVisible();
    await expect(page.locator('#asks-tabs'), 'no tabs').toHaveCount(0);
    await expect(page.locator('[data-asks-chips]'), 'no filter chips').toHaveCount(0);

    // HISTORY reaches Done.
    await page.locator('[data-asks-history-link]').click();
    await expect(page).toHaveURL(origin + '/attention/history');
    await expect(page.locator('#asks-tabs [role="tab"][aria-selected="true"]')).toHaveAttribute('data-tab', 'done');
    await expect(page.locator(`#answered-${ids.answered}`)).toBeVisible();
  });
});

test.describe('phone 390×844', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('one column, nothing scrolling sideways, and the waiting card has its reply box', async ({ page }) => {
    // The windows wait again (the desktop test may have run first).
    waiting(PLUM, Date.now() - 30_000);
    waiting(KIWI, Date.now() - 20_000);
    await openFeed(page);
    const l = await layout(page);
    expect(l.cols, 'columns on a phone').toBe(1);
    expect(l.overflow, 'nothing scrolls sideways').toBeLessThanOrEqual(0);
    const plum = sessionCard(page, PLUM);
    await expect(plum.locator('textarea[name="text"]')).toBeVisible();
    await expect(plum.locator('[data-asks-done]')).toBeVisible();
    const b = (await plum.boundingBox())!;
    expect(b.x + b.width, 'the card fits the screen').toBeLessThanOrEqual(390);
  });
});
