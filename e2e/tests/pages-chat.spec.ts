import { execFileSync } from 'node:child_process';
import type { Browser, FrameLocator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, pagesChatConnectPort, pagesChatPort, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE CHAT BLOCK (internal/pages chat.go; docs/pages.md#chat), in a real
// Chromium against a real muster-server. The page (e2e/pagesfix chat) is a
// markdown block and two chats with EN and ES variants: "ana" (a header, four
// messages — theirs with an EN variant, a voice note, ours — and a draft in
// both languages; Approve and Feedback relabelled) and "ben" (one message and
// a draft; Approve and Don't reply only). Every text names its chat and
// language ("Ana EN 1" / "Ana ES 1").
//
//   - bubbles: theirs on the left, ours on the right, the draft dashed on our
//     side; the header folded; only ONE language shown, and the page's one
//     switch flips both chats at once; a reload keeps the choice;
//   - THE OWNER'S VIEW: the page is script-free, so ONE tap of Approve records
//     ONE response, by_owner, with no "Send as you?" bar — and a double tap
//     still records one;
//   - Feedback unfolds a note that takes the keyboard; its Send refuses an
//     empty note (nothing sent); Ctrl+Enter in the note sends the feedback,
//     never Approve;
//   - on a phone nothing is wider than the screen and the buttons are 44px.
//
// ⚠ WHAT THIS CANNOT SHOW: a real phone's keyboard, or a screen reader.

const origin = `http://localhost:${pagesChatPort}`;
const KEY = Buffer.alloc(32, 0x63).toString('base64');
let server: Running | undefined;
let token = '';
let pageID = 0;

const fix = (cmd: 'chat' | 'chat-clear') =>
  execFileSync('go', ['run', './e2e/pagesfix', cmd, '1'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY },
  }).toString();

test.use({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 720 } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, pagesChatPort, {
    MUSTER_PAGES: '1',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
    MUSTER_CONNECT_PORT: String(pagesChatConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${pagesChatConnectPort}`,
  });
  const out = JSON.parse(fix('chat')) as { page: number; token: string };
  token = out.token;
  pageID = out.page;
  expect(token.length, 'the fixture made a live link').toBeGreaterThan(20);
});

test.afterAll(async () => {
  if (server) fix('chat-clear');
  await server?.stop();
});

const chat = (f: FrameLocator, id: string) => f.locator(`section[data-muster-component="${id}"]`);
const isSubmit = (url: string, method: string) => method === 'POST' && new URL(url).pathname.endsWith('/submit');

// openLink is the link's page, once both chats are drawn.
async function openLink(page: Page): Promise<FrameLocator> {
  await page.goto(`${origin}/s/${token}`);
  const f = page.frameLocator('iframe#page');
  await expect(f.locator('section[data-muster-kind="chat"]')).toHaveCount(2);
  return f;
}

// visibleTexts is the chat's message and draft texts a reader sees, in order.
const visibleTexts = (f: FrameLocator, id: string) =>
  chat(f, id).locator('.mp-chat-text').evaluateAll((els) => els.filter((e) => (e as HTMLElement).offsetParent !== null).map((e) => e.textContent ?? ''));

// ownerReads is a stored response, through the owner's own raw route.
async function ownerReads(browser: Browser, id: number): Promise<Record<string, unknown>> {
  const ctx = await browser.newContext();
  try {
    const p = await ctx.newPage();
    await signIn(p, origin);
    const r = await p.request.get(`${origin}/pages/${pageID}/responses/${id}/raw`);
    expect(r.status(), 'the owner reads the response').toBe(200);
    return (await r.json()) as Record<string, unknown>;
  } finally {
    await ctx.close();
  }
}

test('bubbles by side, the draft dashed, one language shown, and the one switch flips both chats and survives a reload', async ({ page }) => {
  let f = await openLink(page);
  const ana = chat(f, 'ana');
  expect(await visibleTexts(f, 'ana'), 'EN first, one text per message').toEqual(['Ana EN 1', 'Ana us 1', 'Ana EN 2\nsecond line', 'Ana draft EN']);
  expect(await visibleTexts(f, 'ben')).toEqual(['Ben EN 1', 'Ben draft EN']);
  await expect(ana.locator('[data-muster-media="audio"]')).toHaveText('Audio');
  // Sides: theirs hugs the left edge, ours the right.
  const box = async (sel: string) => (await ana.locator(sel).first().locator('.mp-chat-bubble').boundingBox())!;
  const col = (await ana.boundingBox())!;
  const them = await box('[data-muster-from="them"]');
  const us = await box('[data-muster-from="us"]');
  const draft = await box('[data-muster-draft]');
  expect(them.x - col.x, 'theirs starts at the left').toBeLessThan(4);
  expect(col.x + col.width - (us.x + us.width), 'ours ends at the right').toBeLessThan(4);
  expect(col.x + col.width - (draft.x + draft.width), 'the draft is on our side').toBeLessThan(4);
  expect(await ana.locator('[data-muster-draft] .mp-chat-bubble').evaluate((e) => getComputedStyle(e).borderTopStyle)).toBe('dashed');
  expect(await ana.locator('[data-muster-from="us"] .mp-chat-bubble').evaluate((e) => getComputedStyle(e).borderTopStyle)).toBe('solid');
  // The header is folded until tapped.
  await expect(ana.locator('.mp-chat-header .mp-markdown')).toBeHidden();
  await ana.locator('.mp-chat-header summary').click();
  await expect(ana.locator('.mp-chat-header .mp-markdown')).toContainText('runs a bakery');

  await f.locator('[data-muster-chat-lang-btn="ES"]').click();
  await expect(f.locator('[data-muster-chat-lang-btn="ES"]')).toHaveAttribute('aria-pressed', 'true');
  await expect.poll(() => visibleTexts(f, 'ana'), 'ana flips to ES').toEqual(['Ana ES 1', 'Ana us 1', 'Ana ES 2\nsegunda línea', 'Ana draft ES']);
  expect(await visibleTexts(f, 'ben'), 'and so does ben, from the one switch').toEqual(['Ben ES 1', 'Ben draft ES']);
  await page.reload();
  f = page.frameLocator('iframe#page');
  await expect.poll(() => visibleTexts(f, 'ben'), 'the reload keeps ES').toEqual(['Ben ES 1', 'Ben draft ES']);
  await expect(f.locator('[data-muster-chat-lang-btn="ES"]')).toHaveAttribute('aria-pressed', 'true');
});

test("the owner's view: one tap of Approve records one response, with no bar — and a double tap still records one", async ({ browser }) => {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 720 } });
  try {
    const page = await ctx.newPage();
    await signIn(page, origin);
    const submits: string[] = [];
    page.on('request', (r) => {
      if (isSubmit(r.url(), r.method())) submits.push(r.postData() ?? '');
    });
    await page.goto(`${origin}/pages/${pageID}/view`);
    const f = page.frameLocator('iframe#page');
    const ana = chat(f, 'ana');
    await expect(ana.locator('button[value="approve"]')).toHaveText('Approve & send');
    const answered = page.waitForResponse((r) => isSubmit(r.url(), r.request().method()));
    await ana.locator('button[value="approve"]').click();
    const r = await answered;
    expect(r.status(), 'one tap is recorded').toBe(200);
    await expect(page.locator('[data-send-confirm]'), 'no Send as you? bar').toBeHidden();
    await expect(ana.locator('[data-muster-status]')).toHaveText('Sent: Approve & send.');
    const { id } = (await r.json()) as { id: number };
    const stored = await ownerReads(browser, id);
    expect(stored.part).toBe('ana');
    expect(stored.by_owner).toBe(true);
    expect(stored.data).toEqual({ decision: 'approve' });

    // A double tap on ben's Don't reply: one response.
    const ben = chat(f, 'ben');
    await page.waitForTimeout(700);
    await ben.locator('button[value="dont_reply"]').dblclick();
    await expect(ben.locator('[data-muster-status]')).toHaveText("Sent: Don't reply.");
    await page.waitForTimeout(900);
    expect(submits.map((s) => JSON.parse(s)), 'one submit per decision').toEqual([
      { component: 'ana', data: { decision: 'approve' } },
      { component: 'ben', data: { decision: 'dont_reply' } },
    ]);
  } finally {
    await ctx.close();
  }
});

test('Feedback unfolds its note, refuses an empty one, and Ctrl+Enter in it sends the feedback (never Approve)', async ({ page, browser }) => {
  const submits: string[] = [];
  page.on('request', (r) => {
    if (isSubmit(r.url(), r.method())) submits.push(r.postData() ?? '');
  });
  const f = await openLink(page);
  const ana = chat(f, 'ana');
  const note = ana.locator('textarea[name="feedback"]');
  await expect(note).toBeHidden();
  await ana.locator('[data-muster-chat-feedback]').click();
  await expect(ana.locator('[data-muster-chat-feedback]')).toHaveAttribute('aria-expanded', 'true');
  await expect(note, 'the note takes the keyboard').toBeFocused();
  await ana.locator('button[value="feedback"]').click();
  await expect(ana.locator('[data-muster-status]')).toHaveText('Write your feedback first.');
  expect(submits, 'nothing was sent').toHaveLength(0);
  await note.fill('Say the price first.');
  const answered = page.waitForResponse((r) => isSubmit(r.url(), r.request().method()));
  await page.keyboard.press('Control+Enter');
  const r = await answered;
  expect(r.status()).toBe(200);
  await expect(ana.locator('[data-muster-status]')).toHaveText('Sent: Feedback / question.');
  await expect(note, 'the note folds after it is sent').toBeHidden();
  expect(submits.map((s) => JSON.parse(s).data)).toEqual([{ decision: 'feedback', feedback: 'Say the price first.' }]);
  const { id } = (await r.json()) as { id: number };
  const stored = await ownerReads(browser, id);
  expect(stored.by_owner).toBe(false);
  expect(stored.data).toEqual({ decision: 'feedback', feedback: 'Say the price first.' });
});

// ONE TAP SETTLES (render.go decided). The owner once tapped Approve four
// times in 13 s on one chat — four responses — because after the first the
// chat looked as before: the "Sending…" line was under the fold, and the
// buttons came back unchanged half a second after "Sent". Now the tapped
// decision itself reads "Sending…", then the buttons give way to a large
// "Sent: …" and a Change; a tap where Approve was records nothing. /submit is
// held back 1.5 s here, as a slow phone's network would.
for (const [name, opts] of [
  ['phone', { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true }],
  ['desktop', { viewport: { width: 1280, height: 720 } }],
] as const) {
  test(`${name}: one tap of Approve settles the chat — Sending…, then Sent and Change — and a second tap records nothing`, async ({ browser }) => {
    const ctx = await browser.newContext(opts);
    try {
      const page = await ctx.newPage();
      await signIn(page, origin);
      const submits: string[] = [];
      await page.route('**/submit', async (route) => {
        submits.push(route.request().postData() ?? '');
        await new Promise((r) => setTimeout(r, 1500));
        await route.continue();
      });
      await page.goto(`${origin}/pages/${pageID}/view`);
      const f = page.frameLocator('iframe#page');
      const ana = chat(f, 'ana');
      const approve = ana.locator('button[value="approve"]');
      const form = ana.locator('form[data-muster-form]');
      await approve.scrollIntoViewIfNeeded();
      const where = (await approve.boundingBox())!;
      const box0 = (await form.boundingBox())!;
      // Approve's centre, relative to its form: where a repeat tap lands.
      const dx = where.x + where.width / 2 - box0.x;
      const dy = where.y + where.height / 2 - box0.y;
      const tapAt = async () => {
        const b = (await form.boundingBox())!;
        if ('hasTouch' in opts) await page.touchscreen.tap(b.x + dx, b.y + dy);
        else await page.mouse.click(b.x + dx, b.y + dy);
      };
      await tapAt();
      // Pending, at the tap itself.
      await expect(approve, 'the tapped decision says it is sending').toHaveText('Sending…');
      await expect(approve).toBeDisabled();
      await expect(ana.locator('button[value="dont_reply"]')).toBeDisabled();
      // Settled.
      const status = ana.locator('[data-muster-status]');
      await expect(status).toHaveText('Sent: Approve & send.');
      await expect(ana.locator('.mp-buttons'), 'the decision buttons give way').toBeHidden();
      const change = ana.locator('[data-muster-change]');
      await expect(change).toBeVisible();
      await expect(status).toBeInViewport();
      expect(await status.evaluate((e) => parseFloat(getComputedStyle(e).fontSize)), 'the Sent line is body-sized, not a footnote').toBeGreaterThanOrEqual(16);
      // A second tap where Approve was, seconds later: nothing.
      await page.waitForTimeout(2000);
      await form.scrollIntoViewIfNeeded();
      await tapAt();
      await page.waitForTimeout(2000);
      await expect(change, 'the repeat tap did not land on Change either').toBeVisible();
      expect(submits.map((s) => JSON.parse(s)), 'exactly one response').toEqual([{ component: 'ana', data: { decision: 'approve' } }]);
      await expect(status).toHaveText('Sent: Approve & send.');
      // Change gives the buttons back; a deliberate press records another.
      await change.click();
      await expect(ana.locator('.mp-buttons')).toBeVisible();
      await expect(approve).toBeEnabled();
      await expect(approve).toHaveText('Approve & send');
      await ana.locator('button[value="dont_reply"]').click();
      await expect(status).toHaveText("Sent: Don't reply.");
      expect(submits.map((s) => JSON.parse(s).data), 'Change, then another decision: a second response').toEqual([{ decision: 'approve' }, { decision: 'dont_reply' }]);
    } finally {
      await ctx.close();
    }
  });
}

test('a refused send gives the decision its words and buttons back at once, says why, and a retry sends', async ({ browser }) => {
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  try {
    const page = await ctx.newPage();
    await signIn(page, origin);
    let refuse = true;
    const submits: string[] = [];
    await page.route('**/submit', async (route) => {
      submits.push(route.request().postData() ?? '');
      if (refuse) return route.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"down for a moment"}' });
      return route.continue();
    });
    await page.goto(`${origin}/pages/${pageID}/view`);
    const f = page.frameLocator('iframe#page');
    const ben = chat(f, 'ben');
    const approve = ben.locator('button[value="approve"]');
    await approve.tap();
    const status = ben.locator('[data-muster-status]');
    await expect(status).toHaveClass(/mp-bad/);
    await expect(approve).toBeEnabled();
    await expect(approve).toHaveText('Approve');
    await expect(ben.locator('.mp-buttons')).toBeVisible();
    await expect(ben.locator('[data-muster-change]')).toBeHidden();
    refuse = false;
    await approve.tap();
    await expect(status).toHaveText('Sent: Approve.');
    expect(submits, 'the refused send, then the retry').toHaveLength(2);
  } finally {
    await ctx.close();
  }
});

test.describe('phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  test('nothing is wider than the screen, and every decision is a 44px tap target', async ({ page }) => {
    const f = await openLink(page);
    const wide = await f.locator('main.mp').evaluate((m) => m.scrollWidth - m.clientWidth);
    expect(wide, 'no horizontal scroll').toBeLessThanOrEqual(0);
    const ana = chat(f, 'ana');
    const bubble = (await ana.locator('[data-muster-draft] .mp-chat-bubble').boundingBox())!;
    expect(bubble.x + bubble.width, 'the draft fits the screen').toBeLessThanOrEqual(390);
    for (const sel of ['button[value="approve"]', '[data-muster-chat-feedback]', 'button[value="dont_reply"]']) {
      const b = (await ana.locator(sel).boundingBox())!;
      expect(b.height, `${sel} is 44px tall`).toBeGreaterThanOrEqual(44);
    }
    await ana.locator('button[value="approve"]').tap();
    await expect(ana.locator('[data-muster-status]')).toHaveText('Sent: Approve & send.');
  });
});
