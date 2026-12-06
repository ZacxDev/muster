import { execFileSync } from 'node:child_process';
import http from 'node:http';
import type { Browser, Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, pagesFeedbackConnectPort, pagesFeedbackPort, pagesFeedbackSttPort, repoRoot, sttToken, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE PAGE VIEWER'S FEEDBACK PILL (internal/pages feedback.go, internal/api
// page_feedback.go; docs/pages.md#feedback), in a real Chromium with its FAKE
// microphone, against a real muster-server whose MUSTER_STT_* point at a fake
// speech-to-text service played here. The page (e2e/pagesfix feedback) was
// made by a mirrored session on a host that does not mirror to this server,
// so a message is stored and its sender is told the session is not reachable
// (the wake itself is the Go tests' page_feedback_pg_test.go).
//
// At a phone's size (390×844, touch) and a desktop's (1440×900), both set
// here:
//   - a share link's viewer: the pill pinned bottom right; tapped, the panel
//     opens below the header — at phone width the full width, the textarea on
//     its own row and Send beneath it — with NO microphone; Escape folds it
//     back with the draft kept; Send clears the box and thanks them (the
//     same words whether or not the session is reachable), the panel still
//     open; the owner then reads the message, kind
//     "feedback", through their responses route;
//   - the owner's own view: the same pill with the microphone, which records
//     (the shell's Permissions-Policy grants it) and inserts the transcript;
//     Send, told the session is not reachable; the owner's response is theirs
//     (by_owner).
//
// And the page's OWN text boxes' microphone (internal/pages field_dictate.go;
// docs/pages.md "Dictating an answer"), on the dictation pages (e2e/pagesfix
// dictate): in the owner's view of the page with no html block, a mic under
// the chat's feedback note, the form's textarea and the approval's comment —
// tap, speak, tap: the transcript lands AT THE CARET, is edited, and ONE tap
// of the component's own Send / Approve records it (no Send as you? bar).
// While a box's mic records, the box's own Send (and the Feedback panel's)
// reads "Transcribe & send": one tap stops, transcribes and sends; the mic's
// own second tap still only inserts.
// A share link's viewer, and the owner's view of the page with an html
// block, have no mic at all.
//
// ⚠ WHAT THIS CANNOT SHOW: a real phone's safe-area insets (Chromium's are
// 0), a real microphone, Safari's recorder (audio/mp4), or the session's
// wake.
//
// Every value below is an obvious fake.

const origin = `http://localhost:${pagesFeedbackPort}`;
const KEY = Buffer.alloc(32, 0x5d).toString('base64');
const FAKE_TEXT = 'feedback from the fake mic';
// TAKEN is ui.DictateTakenOver: a mic whose recording another mic took.
const TAKEN = 'Stopped: another mic started, so this recording was not transcribed.';
const NEUTRAL = 'Sent. Thanks for the feedback.';
// RATE_LIMITED is api.TranscribeRateLimited: the server's 429 sentence.
const RATE_LIMITED = 'Too many recordings in a short time. Wait a moment and try again.';
const UNREACHABLE = "Saved with this page's responses, but the session that made this page isn't reachable, so it was not sent to it.";
let server: Running | undefined;
let token = '';
let pageID = 0;
let dictateID = 0;
let dictateHTMLID = 0;
let dictateToken = '';

const sttCalls: string[] = [];
const stt = http.createServer((req, res) => {
  req.on('data', () => {});
  req.on('end', () => {
    sttCalls.push(req.headers.authorization ?? '');
    if (req.url !== '/v1/audio/transcriptions' || req.headers.authorization !== 'Bearer ' + sttToken) {
      res.writeHead(401).end();
      return;
    }
    res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ text: ` ${FAKE_TEXT} `, duration_s: 1.0, elapsed_s: 0.1 }));
  });
});

const fix = (cmd: 'feedback' | 'feedback-clear' | 'dictate' | 'dictate-clear') =>
  execFileSync('go', ['run', './e2e/pagesfix', cmd, '1'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY },
  }).toString();

test.use({
  storageState: { cookies: [], origins: [] },
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'] },
  permissions: ['microphone'],
});

test.beforeAll(async () => {
  test.setTimeout(180_000);
  await new Promise<void>((r) => stt.listen(pagesFeedbackSttPort, '127.0.0.1', () => r()));
  server = await startServer(versionA, pagesFeedbackPort, {
    MUSTER_PAGES: '1',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
    // A link key is the connector key, and that one needs its listener.
    MUSTER_CONNECT_PORT: String(pagesFeedbackConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${pagesFeedbackConnectPort}`,
    MUSTER_STT_URL: `http://127.0.0.1:${pagesFeedbackSttPort}`,
    MUSTER_STT_TOKEN: sttToken,
  });
  const out = JSON.parse(fix('feedback')) as { page: number; token: string };
  token = out.token;
  pageID = out.page;
  expect(token.length, 'the fixture made a live link').toBeGreaterThan(20);
  const d = JSON.parse(fix('dictate')) as { page: number; html: number; token: string };
  dictateID = d.page;
  dictateHTMLID = d.html;
  dictateToken = d.token;
  expect(dictateToken.length, 'the dictation fixture made a live link').toBeGreaterThan(20);
});

test.afterAll(async () => {
  if (server) {
    fix('feedback-clear');
    fix('dictate-clear');
  }
  await server?.stop();
  await new Promise<void>((r) => stt.close(() => r()));
});

type Box = { x: number; y: number; width: number; height: number };
const box = async (page: Page, sel: string): Promise<Box> => {
  const b = await page.locator(sel).boundingBox();
  expect(b, `${sel} is laid out`).not.toBeNull();
  return b!;
};

// openPanel taps the pill and checks the panel's place: pinned at the bottom,
// below the header, and at phone width the screen's full width with the
// textarea on its own row and Send beneath it.
async function openPanel(page: Page, width: number, height: number) {
  const pill = page.locator('[data-feedback-pill]');
  await expect(pill).toBeVisible();
  const pb = await box(page, '[data-feedback-pill]');
  expect(pb.x + pb.width, 'the pill is at the right edge').toBeGreaterThan(width - 40);
  expect(pb.y + pb.height, 'the pill is at the bottom').toBeGreaterThan(height - 40);
  expect(pb.height, 'the pill is a 44px target').toBeGreaterThanOrEqual(44);
  // 🔴 The pill sits below the page's frame, never over it: a tap meant for
  // the page's own bottom-right corner (a gallery's Save bar) must reach it.
  const fr = await box(page, 'iframe#page');
  expect(pb.y, 'the pill does not cover the page').toBeGreaterThanOrEqual(fr.y + fr.height - 0.5);
  await expect(page.locator('#page-feedback')).toBeHidden();
  await pill.click();
  await expect(page.locator('#page-feedback')).toBeVisible();
  await expect(pill).toBeHidden();
  await expect(page.locator('#page-feedback-text')).toBeFocused();
  const panel = await box(page, '#page-feedback');
  const header = await box(page, 'header');
  expect(panel.y, 'the panel does not cover the header').toBeGreaterThanOrEqual(header.y + header.height);
  expect(Math.round(panel.y + panel.height), 'the panel is pinned to the bottom').toBeGreaterThanOrEqual(height - 20);
  const ta = await box(page, '#page-feedback-text');
  const send = await box(page, '[data-feedback-send]');
  expect(send.y, 'Send is on a row beneath the textarea').toBeGreaterThanOrEqual(ta.y + ta.height);
  if (width < 640) {
    expect(Math.round(panel.x), 'the panel is the full width').toBe(0);
    expect(Math.round(panel.width), 'the panel is the full width').toBe(width);
    expect(ta.width, 'the textarea fills its own row').toBeGreaterThan(width - 40);
  } else {
    expect(panel.width, 'a card on a desktop').toBeLessThan(500);
    expect(panel.x + panel.width, 'at the right').toBeGreaterThan(width - 40);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'no sideways scroll').toBe(true);
}

// send presses Send and returns the recorded response's id, once the panel
// says where it went and the box is empty.
async function send(page: Page, said: string): Promise<number> {
  const answered = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/feedback') && r.request().method() === 'POST');
  await page.locator('[data-feedback-send]').click();
  const r = await answered;
  expect(r.status(), 'the message was recorded').toBe(200);
  const body = (await r.json()) as { id: number; delivery: string; message: string };
  await expect(page.locator('[data-feedback-status]')).toHaveText(said);
  await expect(page.locator('#page-feedback-text')).toHaveValue('');
  await expect(page.locator('#page-feedback'), 'the panel stays open for another message').toBeVisible();
  return body.id;
}

const isSubmit = (r: { url(): string; request(): { method(): string } }) =>
  r.request().method() === 'POST' && new URL(r.url()).pathname.endsWith('/submit');

// dictate records into the box whose mic is mic: tap, about a second of the
// fake microphone, tap again; the transcription answers and the mic is idle.
async function dictate(page: Page, mic: Locator, touch: boolean) {
  const posted = page.waitForResponse((r) => new URL(r.url()).pathname === '/transcribe');
  const calls = sttCalls.length;
  await (touch ? mic.tap() : mic.click());
  await expect(mic).toHaveAttribute('data-state', 'recording');
  await expect(mic).toHaveAttribute('aria-pressed', 'true');
  await page.waitForTimeout(1300);
  await (touch ? mic.tap() : mic.click());
  expect((await posted).status(), 'the transcription answered').toBe(200);
  await expect(mic).toHaveAttribute('data-state', 'idle');
  expect(sttCalls.length, 'the fake service was called once').toBe(calls + 1);
}

// ownerReads is the stored response id of page pid (the feedback page's by
// default), read through the owner's own responses route (the raw download,
// JSON).
async function ownerReads(browser: Browser, id: number, pid = pageID): Promise<Record<string, unknown>> {
  const ctx = await browser.newContext();
  try {
    const p = await ctx.newPage();
    await signIn(p, origin);
    const r = await p.request.get(`${origin}/pages/${pid}/responses/${id}/raw`);
    expect(r.status(), 'the owner reads the response').toBe(200);
    return (await r.json()) as Record<string, unknown>;
  } finally {
    await ctx.close();
  }
}

for (const vp of [
  { name: 'phone', width: 390, height: 844, touch: true },
  { name: 'desktop', width: 1440, height: 900, touch: false },
]) {
  test.describe(vp.name, () => {
    test.use({ viewport: { width: vp.width, height: vp.height }, hasTouch: vp.touch, isMobile: vp.touch });

    test("a share link's viewer types feedback (no microphone), and the owner reads it", async ({ page, browser }) => {
      const resp = await page.goto(`${origin}/s/${token}`);
      expect(resp?.headers()['permissions-policy'], "the link's shell grants no microphone").toContain('microphone=()');
      await expect(page.frameLocator('iframe#page').locator('main h1')).toHaveText('Feedback check');
      await openPanel(page, vp.width, vp.height);
      await expect(page.locator('#page-feedback-mic'), "a link's viewer has no microphone").toHaveCount(0);
      await expect(page.locator('[data-dictate]')).toHaveCount(0);

      const msg = `share-${vp.name}-${Date.now().toString(36)}: the second paragraph repeats`;
      await page.locator('#page-feedback-text').fill(msg);
      // Escape folds it back to the pill; the draft is still there.
      await page.keyboard.press('Escape');
      await expect(page.locator('#page-feedback')).toBeHidden();
      await expect(page.locator('[data-feedback-pill]')).toBeVisible();
      await page.locator('[data-feedback-pill]').click();
      await expect(page.locator('#page-feedback-text')).toHaveValue(msg);

      // A stranger is told nothing of the session's reach: the neutral words.
      const id = await send(page, NEUTRAL);
      const stored = await ownerReads(browser, id);
      expect(stored.kind).toBe('feedback');
      expect(stored.part).toBe('__feedback');
      expect(stored.by_owner).toBe(false);
      expect(Number(stored.link_id)).toBeGreaterThan(0);
      expect((stored.data as { text: string }).text).toBe(msg);
      // The close button folds it too.
      await page.locator('[data-feedback-close]').click();
      await expect(page.locator('#page-feedback')).toBeHidden();
    });

    test("the owner's own view has the microphone: dictate, then Send", async ({ page, browser }) => {
      await signIn(page, origin);
      const resp = await page.goto(`${origin}/pages/${pageID}/view`);
      expect(resp?.headers()['permissions-policy'], "the owner's shell grants its own origin the microphone").toContain('microphone=(self)');
      await openPanel(page, vp.width, vp.height);
      const mic = page.locator('#page-feedback-mic');
      await expect(mic, 'the owner has the microphone').toBeVisible();
      const mb = await box(page, '#page-feedback-mic');
      const ta = await box(page, '#page-feedback-text');
      expect(mb.y, 'the microphone is beneath the textarea').toBeGreaterThanOrEqual(ta.y + ta.height);
      expect(mb.width, 'a 44px target').toBeGreaterThanOrEqual(44);

      await page.locator('#page-feedback-text').fill('owner says: ');
      const calls = sttCalls.length;
      const posted = page.waitForResponse((r) => new URL(r.url()).pathname === '/transcribe');
      await mic.click();
      await expect(mic).toHaveAttribute('data-state', 'recording');
      await expect(mic.locator('svg[data-dictate-check]')).toBeVisible();
      await page.waitForTimeout(1300);
      await mic.click();
      expect((await posted).status(), 'the transcription answered').toBe(200);
      await expect(page.locator('#page-feedback-text')).toHaveValue(new RegExp(FAKE_TEXT));
      await expect(mic).toHaveAttribute('data-state', 'idle');
      expect(sttCalls.length, 'the fake service was called once').toBe(calls + 1);
      const typed = await page.locator('#page-feedback-text').inputValue();

      const id = await send(page, UNREACHABLE);
      const stored = await ownerReads(browser, id);
      expect(stored.kind).toBe('feedback');
      expect(stored.by_owner).toBe(true);
      expect((stored.data as { text: string }).text).toBe(typed);
    });

    test("the owner dictates into a page's own boxes, edits, and one tap sends", async ({ page, browser }) => {
      await signIn(page, origin);
      const submits: string[] = [];
      page.on('request', (r) => {
        if (r.method() === 'POST' && new URL(r.url()).pathname.endsWith('/submit')) submits.push(r.postData() ?? '');
      });
      const resp = await page.goto(`${origin}/pages/${dictateID}/view`);
      expect(resp?.headers()['permissions-policy'], "the owner's shell grants its own origin the microphone").toContain('microphone=(self)');
      const f = page.frameLocator('iframe#page');
      const sec = (id: string) => f.locator(`section[data-muster-component="${id}"]`);
      await expect(f.locator('main h1')).toHaveText('Dictation check');
      // A mic under each of the three boxes (the chat's is folded with its note).
      await expect(f.locator('[data-muster-mic]'), 'one mic per text box').toHaveCount(3);
      const why = sec('notes').locator('textarea[name="why"]');
      const whyMic = sec('notes').locator('[data-muster-mic]');
      await expect(whyMic).toBeVisible();
      const mb = await whyMic.boundingBox();
      const tb = await why.boundingBox();
      expect(mb && tb && mb.y >= tb.y + tb.height, 'the mic is under its box').toBe(true);
      expect(mb!.width, 'a 44px target').toBeGreaterThanOrEqual(44);
      expect(mb!.height, 'a 44px target').toBeGreaterThanOrEqual(44);

      // 1. The form's textarea: the transcript lands AT THE CARET.
      await why.fill('first last');
      await why.evaluate((el: HTMLTextAreaElement) => {
        el.focus();
        el.setSelectionRange(5, 5);
      });
      await dictate(page, whyMic, vp.touch);
      await expect(why).toHaveValue(`first ${FAKE_TEXT} last`);
      await expect(page.locator('[data-send-confirm]'), 'no Send as you? bar').toHaveCount(0);
      // Nothing was sent by the dictation itself.
      expect(submits, 'dictating sends nothing').toEqual([]);
      await why.fill(`first ${FAKE_TEXT} last, edited`);
      let answered = page.waitForResponse(isSubmit);
      await sec('notes').locator('button[type="submit"]').click();
      let r = await answered;
      expect(r.status(), 'one tap is recorded').toBe(200);
      let stored = await ownerReads(browser, ((await r.json()) as { id: number }).id, dictateID);
      expect(stored.by_owner).toBe(true);
      expect(stored.data).toEqual({ fields: { why: `first ${FAKE_TEXT} last, edited` } });

      // 2. The chat's feedback note, then its own Send.
      await page.waitForTimeout(700);
      const ana = sec('ana');
      await ana.locator('[data-muster-chat-feedback]').click();
      const note = ana.locator('textarea[name="feedback"]');
      await expect(note).toBeVisible();
      await note.fill('Ask her:');
      await dictate(page, ana.locator('[data-muster-mic]'), vp.touch);
      await expect(note).toHaveValue(`Ask her: ${FAKE_TEXT}`);
      await note.press('End');
      await note.pressSequentially(' please');
      answered = page.waitForResponse(isSubmit);
      await ana.locator('button[name="decision"][value="feedback"]').click();
      r = await answered;
      expect(r.status(), 'one tap is recorded').toBe(200);
      stored = await ownerReads(browser, ((await r.json()) as { id: number }).id, dictateID);
      expect(stored.data).toEqual({ decision: 'feedback', feedback: `Ask her: ${FAKE_TEXT} please` });

      // 3. The approval's comment, then one tap of Approve.
      await page.waitForTimeout(700);
      const ship = sec('ship');
      await dictate(page, ship.locator('[data-muster-mic]'), vp.touch);
      await expect(ship.locator('textarea[name="comment"]')).toHaveValue(FAKE_TEXT);
      answered = page.waitForResponse(isSubmit);
      await ship.locator('button[value="approve"]').click();
      r = await answered;
      expect(r.status(), 'one tap is recorded').toBe(200);
      stored = await ownerReads(browser, ((await r.json()) as { id: number }).id, dictateID);
      expect(stored.data).toEqual({ decision: 'approve', comment: FAKE_TEXT });
      await expect(page.locator('[data-send-confirm]'), 'no Send as you? bar').toHaveCount(0);
      expect(submits.length, 'one submit per tap').toBe(3);
    });

    test("Transcribe & send: while a box's mic records its Send says so, and one tap transcribes and sends; a refused transcription sends nothing; the mic's own tap still only inserts", async ({ page, browser }) => {
      await signIn(page, origin);
      // 🔴 /transcribe IS ANSWERED HERE, not by the server (dictation.spec.ts's
      // pattern): the route allows twelve recordings per user per minute
      // (internal/api/transcribe.go), and the other tests in this file already
      // spend five per viewport as the one signed-in owner, phone and desktop
      // inside about a minute. The real route is what those tests drive; this
      // one checks the page — the relabel, the order of transcribe and send,
      // the payload stored — and so spends none of the budget. Each answer is
      // played from plan: the transcript as the server sends it (text/plain),
      // or the server's own 429 (TranscribeRateLimited).
      const plan: Array<'ok' | '429'> = ['ok', '429', 'ok', '429', 'ok'];
      await page.route('**/transcribe', async (route) => {
        const a = plan.shift();
        expect(a, 'more transcriptions than planned').toBeDefined();
        if (a === '429') {
          await route.fulfill({ status: 429, headers: { 'Retry-After': '60' }, contentType: 'text/plain; charset=utf-8', body: RATE_LIMITED });
          return;
        }
        await route.fulfill({ status: 200, contentType: 'text/plain; charset=utf-8', body: FAKE_TEXT });
      });
      const calls = sttCalls.length;
      const order: string[] = [];
      page.on('request', (r) => {
        const p = new URL(r.url()).pathname;
        if (r.method() === 'POST' && (p === '/transcribe' || p.endsWith('/submit') || p.endsWith('/feedback'))) order.push(p === '/transcribe' ? 'transcribe' : p.endsWith('/submit') ? 'submit' : 'feedback');
      });
      await page.goto(`${origin}/pages/${dictateID}/view`);
      const f = page.frameLocator('iframe#page');
      const sec = (id: string) => f.locator(`section[data-muster-component="${id}"]`);
      await expect(f.locator('main h1')).toHaveText('Dictation check');

      // 1. The chat's note: its own label ("Send feedback") while idle, and
      // back after; "Transcribe & send" while it records.
      const ana = sec('ana');
      await ana.locator('[data-muster-chat-feedback]').click();
      const note = ana.locator('textarea[name="feedback"]');
      const send = ana.locator('button[name="decision"][value="feedback"]');
      await expect(send).toHaveText('Send feedback');
      await note.fill('Ask her:');
      const mic = ana.locator('[data-muster-mic]');
      await (vp.touch ? mic.tap() : mic.click());
      await expect(mic).toHaveAttribute('data-state', 'recording');
      await expect(send).toHaveText('Transcribe & send');
      await page.waitForTimeout(1300);
      const transcribed = page.waitForResponse((r) => new URL(r.url()).pathname === '/transcribe');
      const answered = page.waitForResponse(isSubmit);
      await (vp.touch ? send.tap() : send.click());
      expect((await transcribed).status(), 'the transcription answered').toBe(200);
      const r = await answered;
      expect(r.status(), 'the note was sent').toBe(200);
      const stored = await ownerReads(browser, ((await r.json()) as { id: number }).id, dictateID);
      expect(stored.by_owner).toBe(true);
      expect(stored.data).toEqual({ decision: 'feedback', feedback: `Ask her: ${FAKE_TEXT}` });
      await expect(mic).toHaveAttribute('data-state', 'idle');
      await expect(send).toHaveText('Send feedback');
      await expect(page.locator('[data-send-confirm]'), 'no Send as you? bar').toHaveCount(0);
      expect(order, 'transcribed first, then ONE send').toEqual(['transcribe', 'submit']);

      // 2. The form's box, the transcription refused (429): nothing is sent,
      // Send gets its own words back, and the mic's note says why.
      await page.waitForTimeout(700);
      const notes = sec('notes');
      const formSend = notes.locator('button[type="submit"]');
      await expect(formSend).toHaveText('Send');
      const whyMic = notes.locator('[data-muster-mic]');
      await (vp.touch ? whyMic.tap() : whyMic.click());
      await expect(whyMic).toHaveAttribute('data-state', 'recording');
      await expect(formSend).toHaveText('Transcribe & send');
      await page.waitForTimeout(1300);
      const refused = page.waitForResponse((r) => new URL(r.url()).pathname === '/transcribe');
      await (vp.touch ? formSend.tap() : formSend.click());
      expect((await refused).status(), 'the planned refusal').toBe(429);
      await expect(notes.locator('[data-muster-mic-note]')).toHaveText(RATE_LIMITED);
      await expect(whyMic).toHaveAttribute('data-state', 'idle');
      await expect(formSend).toHaveText('Send');
      await expect(formSend).toBeEnabled();
      await expect(notes.locator('textarea[name="why"]')).toHaveValue('');
      await page.waitForTimeout(500);
      expect(order, 'a refused transcription sent nothing').toEqual(['transcribe', 'submit', 'transcribe']);

      // 3. The same box: the mic's own second tap inserts and sends nothing.
      await (vp.touch ? whyMic.tap() : whyMic.click());
      await expect(whyMic).toHaveAttribute('data-state', 'recording');
      await expect(formSend).toHaveText('Transcribe & send');
      await page.waitForTimeout(1300);
      const posted = page.waitForResponse((r) => new URL(r.url()).pathname === '/transcribe');
      await (vp.touch ? whyMic.tap() : whyMic.click());
      expect((await posted).status()).toBe(200);
      await expect(notes.locator('textarea[name="why"]')).toHaveValue(FAKE_TEXT);
      await expect(whyMic).toHaveAttribute('data-state', 'idle');
      await expect(formSend).toHaveText('Send');
      await page.waitForTimeout(500);
      expect(order, "the mic's own tap sent nothing").toEqual(['transcribe', 'submit', 'transcribe', 'transcribe']);

      // 4. The Feedback panel, refused (429): nothing is posted, Send's own
      // label is back, the panel's note says why.
      await page.locator('[data-feedback-pill]').click();
      const fbMic = page.locator('#page-feedback-mic');
      const fbSend = page.locator('[data-feedback-send]');
      await expect(fbSend).toHaveText('Send');
      await expect(fbSend, 'an empty box has no Send').toBeDisabled();
      await (vp.touch ? fbMic.tap() : fbMic.click());
      await expect(fbMic).toHaveAttribute('data-state', 'recording');
      await expect(fbSend).toHaveText('Transcribe & send');
      await page.waitForTimeout(1300);
      const fbRefused = page.waitForResponse((r) => new URL(r.url()).pathname === '/transcribe');
      await (vp.touch ? fbSend.tap() : fbSend.click());
      expect((await fbRefused).status(), 'the planned refusal').toBe(429);
      await expect(page.locator('#page-feedback-note')).toHaveText(RATE_LIMITED);
      await expect(fbMic).toHaveAttribute('data-state', 'idle');
      await expect(fbSend).toHaveText('Send');
      await expect(fbSend, 'still an empty box').toBeDisabled();
      await page.waitForTimeout(500);
      expect(order, 'a refused transcription posted nothing').toEqual(['transcribe', 'submit', 'transcribe', 'transcribe', 'transcribe']);

      // 5. The Feedback panel: Transcribe & send on its own Send.
      await (vp.touch ? fbMic.tap() : fbMic.click());
      await expect(fbMic).toHaveAttribute('data-state', 'recording');
      await expect(fbSend).toHaveText('Transcribe & send');
      await expect(fbSend).toBeEnabled();
      await page.waitForTimeout(1300);
      const fbAnswered = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/feedback') && r.request().method() === 'POST');
      await (vp.touch ? fbSend.tap() : fbSend.click());
      const fr = await fbAnswered;
      expect(fr.status(), 'the panel posted').toBe(200);
      expect(JSON.parse(fr.request().postData() ?? '{}')).toEqual({ text: FAKE_TEXT });
      await expect(fbSend).toHaveText('Send');
      await expect(page.locator('#page-feedback-text')).toHaveValue('');
      expect(order, 'the panel transcribed, then posted once').toEqual(['transcribe', 'submit', 'transcribe', 'transcribe', 'transcribe', 'transcribe', 'feedback']);
      expect(plan, 'every planned answer was played').toEqual([]);
      expect(sttCalls.length, "none of the owner's transcription budget was spent").toBe(calls);
    });

    test("a script's click on a field mic records nothing; another mic taking the recorder says so", async ({ page }) => {
      await signIn(page, origin);
      const transcribes: string[] = [];
      page.on('request', (r) => {
        if (new URL(r.url()).pathname === '/transcribe') transcribes.push(r.method());
      });
      await page.goto(`${origin}/pages/${dictateID}/view`);
      const f = page.frameLocator('iframe#page');
      const mic = f.locator('section[data-muster-component="ship"] [data-muster-mic]');
      await expect(mic).toHaveAttribute('data-state', 'idle');
      // Every state the SHELL's hidden recorder control passes through.
      await page.evaluate((id) => {
        const w = window as unknown as { __seen: string[] };
        w.__seen = [];
        const b = document.getElementById(id)!;
        new MutationObserver(() => w.__seen.push(String(b.getAttribute('data-state')))).observe(b, { attributes: true, attributeFilter: ['data-state'] });
      }, 'page-field-dictate-mic');
      const seen = () => page.evaluate(() => (window as unknown as { __seen: string[] }).__seen.slice());

      // A synthetic click (isTrusted false) from the page's own realm: the
      // frame posts nothing, so the shell's recorder never moves.
      await mic.evaluate((el: HTMLElement) => el.click());
      await page.waitForTimeout(800);
      expect(await seen(), 'a synthetic click reached the recorder').toEqual([]);
      await expect(mic).toHaveAttribute('data-state', 'idle');
      expect(transcribes, 'nothing was transcribed').toEqual([]);
      // CONTROL: the person's own tap does move it.
      await (vp.touch ? mic.tap() : mic.click());
      await expect(mic).toHaveAttribute('data-state', 'recording');
      expect(await seen(), 'a real tap reaches the recorder').toContain('recording');

      // The Feedback panel's mic takes the recorder: the page mic stops,
      // says why, and nothing of its audio is transcribed.
      await page.locator('[data-feedback-pill]').click();
      const fbMic = page.locator('#page-feedback-mic');
      await (vp.touch ? fbMic.tap() : fbMic.click());
      await expect(fbMic).toHaveAttribute('data-state', 'recording');
      await expect(mic).toHaveAttribute('data-state', 'idle');
      await expect(f.locator('section[data-muster-component="ship"] [data-muster-mic-note]')).toHaveText(TAKEN);
      await expect(f.locator('section[data-muster-component="ship"] textarea[name="comment"]')).toHaveValue('');
      // And the reverse: the page mic takes it back from the Feedback mic.
      // The panel is set aside by hand, NOT closed: closing it stops its
      // recording and transcribes it (feedbackScript's shut), and on a phone
      // the open panel covers the page's bottom.
      await page.evaluate(() => {
        document.getElementById('page-feedback')!.hidden = true;
      });
      await (vp.touch ? mic.tap() : mic.click());
      await expect(mic).toHaveAttribute('data-state', 'recording');
      await expect(fbMic).toHaveAttribute('data-state', 'idle');
      await expect(page.locator('#page-feedback-note')).toHaveText(TAKEN);
      expect(transcribes, 'no abandoned recording was transcribed').toEqual([]);
      // Stop it: this one is transcribed, into its own box.
      const posted = page.waitForResponse((r) => new URL(r.url()).pathname === '/transcribe');
      await page.waitForTimeout(1000);
      await (vp.touch ? mic.tap() : mic.click());
      expect((await posted).status()).toBe(200);
      await expect(f.locator('section[data-muster-component="ship"] textarea[name="comment"]')).toHaveValue(FAKE_TEXT);
    });

    test("a link's viewer, and the owner's view of a page with an html block, have no field mic", async ({ page }) => {
      await page.goto(`${origin}/s/${dictateToken}`);
      let f = page.frameLocator('iframe#page');
      await expect(f.locator('main h1')).toHaveText('Dictation check');
      await expect(f.locator('section[data-muster-component="ship"] textarea[name="comment"]')).toBeVisible();
      await expect(f.locator('[data-muster-mic]'), "a link's viewer has no mic").toHaveCount(0);
      await expect(page.locator('[data-field-dictate]')).toHaveCount(0);

      await signIn(page, origin);
      await page.goto(`${origin}/pages/${dictateHTMLID}/view`);
      f = page.frameLocator('iframe#page');
      await expect(f.locator('section[data-muster-component="ship"] textarea[name="comment"]')).toBeVisible();
      await expect(f.locator('[data-muster-mic]'), 'a page with an html block has no field mic').toHaveCount(0);
      await expect(page.locator('[data-field-dictate]')).toHaveCount(0);
      // CONTROL: the same owner on the script-free page has them.
      await page.goto(`${origin}/pages/${dictateID}/view`);
      await expect(page.frameLocator('iframe#page').locator('[data-muster-mic]')).toHaveCount(3);
    });
  });
}
