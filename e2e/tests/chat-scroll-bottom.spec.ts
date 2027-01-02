import { Locator, Page, WebSocketRoute } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { mkchat } from '../lib/mirrorhost';

// A CHAT OPENS AT ITS NEWEST MESSAGE AND FOLLOWS IT (owner decision), in a real
// browser on the shared server, on a phone and a desktop:
//
//   - the chief's chat opens at its end — however it was left, and with content
//     that grows after it was drawn (a late image in the newest message, and
//     one in an older message still on screen);
//   - growth the READER causes (opening a <details> in the newest message) is
//     not followed: the log stays where they are;
//   - at the end, a new message and a streamed reply keep it there;
//   - scrolled up to read, a new message or a streamed reply does NOT move it,
//     and the "New messages" button (ui.ChatNewMessagesID) shows; a press goes
//     back to the end at once (as opening does) and follows again; keyboard
//     focus on it moves to the composer as it hides, and a polite live region
//     says when it appears;
//   - the same on the chief panel and on a worker agent's chat, which share the
//     pane and its script (agentChatPane, agentChatScript).
//
// 🔴 REGRESSION. The FIRST assertion (the reopened chief chat is at its end)
// fails on main: there a chief's #chat-log carried a scroll memory
// (data-chat-scroll-memory), which saved the reader's place a beat after they
// scrolled and on leaving, and restored it on the next open — part-way up.
// The late-image step fails on main too: its only follow was a ResizeObserver
// on #chat-log's BOX, which a message growing inside it never fires. The
// button steps fail there because there was no button.
//
// Messages arrive the two ways the page takes them: stored (e2e/mkchat's
// append, then the log's own refetch event, as chat.reply would fire it) and
// streamed (the chat's WebSocket, routed here to a fake that sends the
// socket's own `delta` frames). Every value is invented fixture data.

const ID = 'chat-new-messages';
const SAYS = 'chat-new-messages-status';

// lateImage routes /e2e-scroll-late-<h>.svg: an image <h>px tall, answered only
// after the chat has been drawn and scrolled.
async function lateImages(page: Page) {
  await page.route(/\/e2e-scroll-late-\d+\.svg$/, async (r) => {
    const h = Number(/late-(\d+)\.svg$/.exec(r.request().url())![1]);
    await new Promise((res) => setTimeout(res, 1200));
    await r.fulfill({
      contentType: 'image/svg+xml',
      body: `<svg xmlns="http://www.w3.org/2000/svg" width="300" height="${h}"><rect width="300" height="${h}" fill="#777"/></svg>`,
    });
  });
}

// growLate puts a late image of h px into a message: the newest one, or (older)
// the first one wholly on screen that is not the newest. It returns how much
// the message grew, and whether its bottom was still on screen the moment the
// image laid out (before anything could follow it).
async function growLate(log: Locator, older: boolean, h: number) {
  return log.evaluate(async (el, a) => {
    const lr = el.getBoundingClientRect();
    const ms = Array.from(el.querySelectorAll('[data-msg-id]')) as HTMLElement[];
    const m = a.older
      ? ms.slice(0, -1).find((x) => x.getBoundingClientRect().top >= lr.top && x.getBoundingClientRect().bottom <= lr.bottom)
      : ms[ms.length - 1];
    if (!m) return { grew: -1, bottomOnScreen: false, found: false };
    const h0 = m.getBoundingClientRect().height;
    const img = document.createElement('img');
    img.src = `/e2e-scroll-late-${a.h}.svg`;
    img.alt = '';
    let bottomOnScreen = false;
    await new Promise<void>((res) => {
      img.onload = () => { bottomOnScreen = m.getBoundingClientRect().bottom <= el.getBoundingClientRect().bottom; res(); };
      img.onerror = () => res();
      m.appendChild(img);
    });
    await new Promise((res) => requestAnimationFrame(() => requestAnimationFrame(res)));
    return { grew: m.getBoundingClientRect().height - h0, bottomOnScreen, found: true };
  }, { older, h });
}

// toEndByHand scrolls the log to its end as a reader would.
async function toEndByHand(log: Locator) {
  await log.evaluate((el) => { el.scrollTop = el.scrollHeight; el.dispatchEvent(new Event('scroll')); });
}

const talk = (tag: string, n: number) =>
  Array.from({ length: n }, (_, i) => ({
    role: i % 2 ? 'assistant' : 'user',
    content: `${tag} line ${i + 1}. ` + 'A long enough line to wrap across the chat column more than once. '.repeat(3),
  }));

let seq = 0;
const made: string[] = [];
test.afterAll(() => {
  for (const n of made.splice(0)) mkchat(n, null);
});

// makeAgent makes an agent of this spec's own with a 40-message chat; with
// chief set, its display name is "chief" (the lowest-id one is the chief, so
// any earlier one of this spec's is removed first).
function makeAgent(chief: boolean): string {
  if (chief) for (const n of made.splice(0)) mkchat(n, null);
  const name = `e2e-scroll-${chief ? 'chief' : 'agent'}-${Date.now().toString(36)}-${++seq}`;
  mkchat(name, null);
  mkchat(name, talk(name, 40), chief ? { MUSTER_E2E_DISPLAY_NAME: 'chief' } : {});
  made.push(name);
  return name;
}

// A fake chat socket: every /agents/<name>/ws the page opens is answered here,
// never by the server; the latest is where a test streams from.
async function fakeSocket(page: Page) {
  const s: { ws: WebSocketRoute | null } = { ws: null };
  await page.routeWebSocket(/\/agents\/[^/]+\/ws/, (ws) => {
    s.ws = ws;
    ws.onMessage(() => {});
  });
  return s;
}

// The log's place: how far from its end (px), its scrollTop, whether the last
// stored message is on screen, and whether the transcript scrolls at all.
async function place(log: Locator) {
  return log.evaluate((el) => {
    const lr = el.getBoundingClientRect();
    const ms = el.querySelectorAll('[data-msg-id]');
    const last = ms.length ? ms[ms.length - 1].getBoundingClientRect() : null;
    return {
      gap: el.scrollHeight - el.clientHeight - el.scrollTop,
      top: el.scrollTop,
      lastInView: !!last && last.bottom <= lr.bottom + 2 && last.bottom > lr.top,
      scrollable: el.scrollHeight > el.clientHeight + 200,
    };
  });
}
const atEnd = async (log: Locator) => (await place(log)).gap <= 4;

// readBack scrolls the log up as a reader would (a scroll event).
async function readBack(log: Locator) {
  await log.evaluate((el) => {
    el.scrollTop = Math.round((el.scrollHeight - el.clientHeight) * 0.4);
    el.dispatchEvent(new Event('scroll'));
  });
}

// arrive stores a new message and has the log fetch it, as chat.reply does.
async function arrive(page: Page, name: string, log: Locator, text: string) {
  mkchat(name, [{ role: 'assistant', content: text }], { MUSTER_E2E_APPEND: '1' });
  await log.evaluate((el) => (window as any).htmx.trigger(el, 'muster:chat-refetch'));
  await expect(log).toContainText(text, { timeout: 15_000 });
}

// stream sends a reply over the fake socket, in parts.
async function stream(page: Page, s: { ws: WebSocketRoute | null }, log: Locator, tag: string, parts = 6) {
  expect(s.ws, 'the page opened its chat socket').toBeTruthy();
  for (let i = 0; i < parts; i++) {
    s.ws!.send(JSON.stringify({ type: 'delta', content: `${tag} part ${i + 1}. ` + 'Streamed words that wrap the column. '.repeat(8) + '\n\n' }));
    await page.waitForTimeout(60);
  }
  await expect(log).toContainText(`${tag} part ${parts}.`);
}

// The checks every chat shares once it is open and at its end: follows a
// stored and a streamed message; read back, neither moves it and the button
// shows; the button goes back to the end and follows again.
async function followsAndOffersTheButton(page: Page, name: string, log: Locator, scope: Locator, s: { ws: WebSocketRoute | null }, touch: boolean) {
  const btn = scope.locator('#' + ID);
  await expect(btn, 'the button starts hidden').toBeHidden();

  await arrive(page, name, log, `${name} stored while at the end`);
  await expect.poll(() => atEnd(log), { message: 'a stored message at the end keeps it at the end' }).toBe(true);
  await stream(page, s, log, `${name} stream at end`);
  await expect.poll(() => atEnd(log), { message: 'a streamed reply at the end keeps it at the end' }).toBe(true);
  s.ws!.send(JSON.stringify({ type: 'done' }));
  await expect(btn).toBeHidden();

  await readBack(log);
  await page.waitForTimeout(300);
  const before = await place(log);
  expect(before.gap, 'control: read back, away from the end').toBeGreaterThan(200);
  await expect(btn, 'control: reading back alone does not show the button').toBeHidden();
  await arrive(page, name, log, `${name} stored while reading back`);
  await expect(btn, 'a new message while reading back shows the button').toBeVisible();
  expect(Math.abs((await place(log)).top - before.top), 'a new message does not move a reader who scrolled up').toBeLessThanOrEqual(1);

  // The same for a streamed reply, from a hidden button: back to the end (it
  // hides), read back again (still hidden), and only then the stream.
  await toEndByHand(log);
  await expect(btn, 'reaching the end by hand hides the button').toBeHidden();
  await readBack(log);
  await page.waitForTimeout(300);
  const before2 = await place(log);
  expect(before2.gap, 'control: read back again').toBeGreaterThan(200);
  await expect(btn, 'control: hidden before the stream').toBeHidden();
  await stream(page, s, log, `${name} stream while reading`, 3);
  await expect(btn, 'a streamed reply while reading back shows the button').toBeVisible();
  expect(Math.abs((await place(log)).top - before2.top), 'a streamed reply does not move them either').toBeLessThanOrEqual(1);

  // Where the press left the log, read in the same click dispatch, right after
  // the page's own handler (a listener added later runs later): at the end at
  // once, as opening is. (A tap's click is synthesized after tap() returns, so
  // reading it from here would race it.)
  await btn.evaluate((b, logEl) => {
    (window as any).__e2eGapAtClick = undefined;
    b.addEventListener('click', () => {
      const l = logEl as HTMLElement;
      (window as any).__e2eGapAtClick = l.scrollHeight - l.clientHeight - l.scrollTop;
    }, { once: true });
  }, await log.elementHandle());
  await (touch ? btn.tap() : btn.click());
  await expect.poll(() => page.evaluate(() => (window as any).__e2eGapAtClick), { message: 'the press reached the button' }).not.toBeUndefined();
  const gapAtClick = await page.evaluate(() => (window as any).__e2eGapAtClick as number);
  expect(gapAtClick, 'the jump is instant').toBeLessThanOrEqual(4);
  await expect.poll(() => atEnd(log), { message: 'the button goes back to the end' }).toBe(true);
  await expect(btn).toBeHidden();
  await stream(page, s, log, `${name} stream after the button`, 3);
  await expect.poll(() => atEnd(log), { message: 'and follows again' }).toBe(true);
  s.ws!.send(JSON.stringify({ type: 'done' }));
}

const panel = (page: Page) => page.locator('#chief-panel');
async function openPanel(page: Page) {
  await page.waitForLoadState('load');
  if ((await panel(page).getAttribute('data-chief-panel-open')) !== '1') {
    await page.evaluate(() => {
      const b = document.createElement('button');
      b.setAttribute('data-chief-panel-toggle', '');
      b.style.cssText = 'position:fixed;left:-9999px;top:0';
      document.body.appendChild(b);
      b.click();
      b.remove();
    });
  }
  await expect(panel(page)).toHaveAttribute('data-chief-panel-open', '1');
  await expect(panel(page).locator('#chat-form[data-cg-chat]')).toHaveCount(1, { timeout: 15_000 });
}

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`on a ${vp.name}`, () => {
    test.use(vp.use);

    test('the chief chat opens at its newest message, follows it, and offers New messages when read back', async ({ page }) => {
      test.setTimeout(120_000);
      const s = await fakeSocket(page);
      await lateImages(page);
      const name = makeAgent(true);
      const log = page.locator('#chat-log');
      const ready = () => page.waitForSelector('#chat-form[data-cg-chat]');

      // The owner reads the chat back, leaves, and opens it again. (No
      // assertion before the reopen: the first one is the regression's.)
      await page.goto('/agents/' + name);
      await ready();
      await readBack(log);
      await page.waitForTimeout(600);
      await page.goto('/tasks');
      await page.goto('/agents/' + name);
      await ready();
      await expect.poll(() => atEnd(log), { message: 'the reopened chief chat is at its end' }).toBe(true);
      const opened = await place(log);
      expect(opened.scrollable, 'control: the transcript is taller than its log').toBe(true);
      expect(opened.lastInView, 'the newest message is on screen').toBe(true);

      // Content that grows after the open, in an OLDER message still on
      // screen whose own end stays on screen: the transcript's end is pushed
      // away all the same. (First: the newest message's tall image below
      // fills the screen, leaving no older message wholly on it.)
      // 100px: small enough that the bubble stays under the clamp's 15 lines
      // (bubble_clamp.go), which would otherwise fold the growth away.
      const g2 = await growLate(log, true, 100);
      expect(g2.found, 'control: an older message is wholly on screen').toBe(true);
      expect(g2.grew, 'control: the older message grew').toBeGreaterThan(60);
      expect(g2.bottomOnScreen, 'control: its own end stayed on screen as it grew').toBe(true);
      await expect.poll(() => atEnd(log), { message: 'growth in an older message is followed too' }).toBe(true);

      // …and in the newest message.
      const g1 = await growLate(log, false, 900);
      expect(g1.grew, 'control: the newest message grew after the open').toBeGreaterThan(200);
      await expect.poll(() => atEnd(log), { message: 'content that grew after the open is followed' }).toBe(true);
      expect((await place(log)).lastInView).toBe(true);

      // Growth the READER causes is not followed: a <details> in the newest
      // message, opened by them, stays where they opened it.
      await log.evaluate((el) => {
        const ms = el.querySelectorAll('[data-msg-id]');
        const d = document.createElement('details');
        d.setAttribute('data-e2e-reader', '');
        d.innerHTML = '<summary style="min-height:44px">Open me</summary><div style="height:600px">opened</div>';
        ms[ms.length - 1].appendChild(d);
      });
      await expect.poll(() => atEnd(log), { message: 'control: at the end with the closed details' }).toBe(true);
      const summary = log.locator('[data-e2e-reader] > summary');
      await summary.scrollIntoViewIfNeeded();
      const beforeOpen = await place(log);
      await (vp.use.hasTouch ? summary.tap() : summary.click());
      await expect(log.locator('[data-e2e-reader]')).toHaveAttribute('open', '');
      await page.waitForTimeout(400);
      const afterOpen = await place(log);
      expect(afterOpen.gap, 'control: opening it grew the log below the reader').toBeGreaterThan(200);
      expect(Math.abs(afterOpen.top - beforeOpen.top), 'a details the reader opened does not move the log').toBeLessThanOrEqual(1);
      await toEndByHand(log);

      await followsAndOffersTheButton(page, name, log, page.locator('body'), s, !!vp.use.hasTouch);

      // The chief panel: the same chat, opened at its end, the same follow.
      await page.goto('/tasks');
      await openPanel(page);
      const plog = panel(page).locator('#chat-log');
      await expect.poll(() => atEnd(plog), { message: 'the panel opens at the end' }).toBe(true);
      expect((await place(plog)).lastInView).toBe(true);
      await followsAndOffersTheButton(page, name, plog, panel(page), s, !!vp.use.hasTouch);
    });

    test('an agent chat that shares the pane: opens at its end, follows, offers New messages when read back', async ({ page }) => {
      test.setTimeout(90_000);
      const s = await fakeSocket(page);
      const name = makeAgent(false);
      const log = page.locator('#chat-log');
      await page.goto('/agents/' + name);
      await page.waitForSelector('#chat-form[data-cg-chat]');
      await expect.poll(() => atEnd(log), { message: 'the agent chat opens at its end' }).toBe(true);
      const opened = await place(log);
      expect(opened.scrollable, 'control: the transcript is taller than its log').toBe(true);
      expect(opened.lastInView).toBe(true);
      await followsAndOffersTheButton(page, name, log, page.locator('body'), s, !!vp.use.hasTouch);

      // By keyboard: the button says it appeared (a polite live region), and
      // pressed with the focus on it, the focus goes to the composer as it
      // hides rather than falling to the page.
      const btn = page.locator('#' + ID);
      const says = page.locator('#' + SAYS);
      await readBack(log);
      await page.waitForTimeout(300);
      await expect(btn).toBeHidden();
      await expect(says, 'control: says nothing while hidden').toHaveText('');
      await arrive(page, name, log, `${name} stored for the keyboard`);
      await expect(btn).toBeVisible();
      await expect(says, 'the live region says it appeared').toHaveText('New messages');
      await btn.focus();
      await page.keyboard.press('Enter');
      await expect(btn).toBeHidden();
      await expect.poll(() => atEnd(log)).toBe(true);
      const focused = await page.evaluate(() => document.activeElement && document.activeElement.id);
      expect(['chat-input', 'chat-log'], `the focus went to the composer (or the log), not the page: ${focused}`).toContain(focused);
      await expect(says).toHaveText('');
    });
  });
}
