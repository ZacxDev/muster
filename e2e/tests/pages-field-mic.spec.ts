import { execFileSync } from 'node:child_process';
import http from 'node:http';
import type { Browser, Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, pagesFieldMicConnectPort, pagesFieldMicPort, pagesFieldMicSttPort, repoRoot, sttToken, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE PAGE'S OWN TEXT BOXES' MICROPHONE (internal/pages field_dictate.go;
// docs/pages.md "Dictating an answer"), in a real Chromium with its FAKE
// microphone, against a real muster-server whose MUSTER_STT_* point at a fake
// speech-to-text service played here, on the dictation pages (e2e/pagesfix
// dictate): in the owner's view of the page with no html block, a mic under
// the chat's Feedback note, the form's textarea and the approval's comment —
// tap, speak, tap: the transcript lands AT THE CARET, is edited, and ONE tap
// of the component's own Send / Approve records it (no Send as you? bar).
// While a box's mic records, the box's own Send reads "Transcribe & send":
// one tap stops, transcribes and sends; the mic's own second tap still only
// inserts. A share link's viewer, and the owner's view of the page with an
// html block, have no mic at all.
//
// At a phone's size (390×844, touch) and a desktop's (1440×900), both set
// here.
//
// ⚠ WHAT THIS CANNOT SHOW: a real phone's safe-area insets (Chromium's are
// 0), a real microphone, or Safari's recorder (audio/mp4).
//
// Every value below is an obvious fake.

const origin = `http://localhost:${pagesFieldMicPort}`;
const KEY = Buffer.alloc(32, 0x5d).toString('base64');
const FAKE_TEXT = 'words from the fake mic';
// RATE_LIMITED is api.TranscribeRateLimited: the server's 429 sentence.
const RATE_LIMITED = 'Too many recordings in a short time. Wait a moment and try again.';
let server: Running | undefined;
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

const fix = (cmd: 'dictate' | 'dictate-clear') =>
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
  await new Promise<void>((r) => stt.listen(pagesFieldMicSttPort, '127.0.0.1', () => r()));
  server = await startServer(versionA, pagesFieldMicPort, {
    MUSTER_PAGES: '1',
    MUSTER_PUBLIC_URL: origin,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
    // A link key is the connector key, and that one needs its listener.
    MUSTER_CONNECT_PORT: String(pagesFieldMicConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${pagesFieldMicConnectPort}`,
    MUSTER_STT_URL: `http://127.0.0.1:${pagesFieldMicSttPort}`,
    MUSTER_STT_TOKEN: sttToken,
  });
  const d = JSON.parse(fix('dictate')) as { page: number; html: number; token: string };
  dictateID = d.page;
  dictateHTMLID = d.html;
  dictateToken = d.token;
  expect(dictateToken.length, 'the dictation fixture made a live link').toBeGreaterThan(20);
});

test.afterAll(async () => {
  if (server) fix('dictate-clear');
  await server?.stop();
  await new Promise<void>((r) => stt.close(() => r()));
});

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

// ownerReads is the stored response id of page pid, read through the
// owner's own responses route (the raw download, JSON).
async function ownerReads(browser: Browser, id: number, pid: number): Promise<Record<string, unknown>> {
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
      // spend four per viewport as the one signed-in owner, phone and desktop
      // inside about a minute. The real route is what those tests drive; this
      // one checks the page — the relabel, the order of transcribe and send,
      // the payload stored — and so spends none of the budget. Each answer is
      // played from plan: the transcript as the server sends it (text/plain),
      // or the server's own 429 (TranscribeRateLimited).
      const plan: Array<'ok' | '429'> = ['ok', '429', 'ok'];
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
        if (r.method() === 'POST' && (p === '/transcribe' || p.endsWith('/submit'))) order.push(p === '/transcribe' ? 'transcribe' : 'submit');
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
      expect(plan, 'every planned answer was played').toEqual([]);
      expect(sttCalls.length, "none of the owner's transcription budget was spent").toBe(calls);
    });

    test("a script's click on a field mic records nothing; the person's own tap records and inserts", async ({ page }) => {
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
