import { execFileSync } from 'node:child_process';
import type { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { asksFeedPort, dsn, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { touchDrag } from '../lib/touch';

// THE ASKS CARD FEED (internal/ui/asks_card.go, internal/api/asks_feed.go;
// docs/attention.md "The card feed"), in a real browser against a real
// muster-server with plugins, task routing and chief nudges on — so the Open,
// Done, Drafts, Nudges and Log tabs are all drawn — at a phone (390×844)
// and a desktop (1280×800), both with touch:
//
//   - a sideways swipe on the feed switches tabs, in its direction, and the
//     address follows; a vertical scroll never does (with a positive control:
//     the page DID scroll);
//   - a tap on a card expands it in place, and again collapses it; its
//     "View in session" is the asking agent's page, the first chip of its
//     source row, above the question;
//   - tapping an option answers it: the card STAYS, settled in place (its
//     outcome, "View in session", its page), the next card takes focus, the
//     open count drops, and the server has the answer; a reload takes it off
//     the Open feed and it is on the Done tab;
//   - every answerable card carries the dictation mic;
//   - the keyboard: j/k move focus between cards (visibly), Enter expands, a
//     focuses the answer box, d starts the mic, Esc leaves the box, then
//     collapses;
//   - Dismiss is sent at once (an htmx post answered with the settled card),
//     the card settles in place and the next card takes focus; a live refresh
//     waits while a post is in flight and then keeps the settled card;
//   - prefers-reduced-motion: reduce turns every card transition off.
//
// The queue is fixture rows (e2e/asksfeedfix) written through the real store
// and re-seeded before every test.
//
// 🔴 REGRESSION: on origin/main the page is grouped lists with no swipe, no
// expand, no Answered tab and no keys — every test here is red there.

const origin = `http://localhost:${asksFeedPort}`;
const stamp = Date.now().toString(36);
const agent = 'e2e-feed-' + stamp;
let server: Running | undefined;
type Ids = { deploy: number; freetext: number; rotate: number; notice: number; answered: number; draft: number; task: number };
let ids: Ids;

// A fake microphone (a tone), so d's recording starts without a prompt.
test.use({ launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'] } });

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/asksfeedfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

test.beforeAll(async () => {
  test.setTimeout(180_000);
  server = await startServer(versionA, asksFeedPort, {
    MUSTER_PLUGINS: '1',
    MUSTER_TASK_ROUTING: '1',
    MUSTER_CHIEF_NUDGES: '1',
    MUSTER_FOCUS_INTERVAL: '0',
    // Dictation ON (the mic is drawn); nothing here records to the end, so
    // the service is never reached.
    MUSTER_STT_URL: 'http://127.0.0.1:9',
    MUSTER_STT_TOKEN: 'e2e-stt-token-not-a-real-one',
  });
});

test.beforeEach(async () => {
  ids = JSON.parse(fix('seed', '1', agent)) as Ids;
});

test.afterAll(async () => {
  try {
    fix('clear', '1', agent);
  } finally {
    await server?.stop();
  }
});

const selectedTab = (page: Page) => page.locator('#asks-tabs [role="tab"][aria-selected="true"]');

// TabSwipeMaxPx (internal/ui/tab_swipe.go): the most travel a tab swipe ever
// needs, however wide its area. Written here as the literal, not read from the
// page: the test pins the contract.
const SWIPE_CAP_PX = 120;

// swipePoints picks where a sideways drag across the feed starts and ends,
// BY ELEMENT, never by a fraction of the area's width: on a wide screen the
// area is a grid of cards, and a point picked by width landed beside a card's
// answer box — close enough that the browser's touch targeting put the
// touch IN the box (CI, 1280×800: the touchstart's target was
// textarea#answer-…, with elementFromPoint at the same point naming the
// card's text), and a drag that starts in a text field is the field's,
// never a tab swipe (tab_swipe.go; the last check in the swipe test below
// pins that rule).
//
// The start is the middle of a line of the shown tab's own text — an element
// with a text node of its own, inside no link, button, form or field — that
// is at least FIELD_CLEARANCE_PX from every field, control and answer row on
// the page, inside the viewport, and has room for the drag in its direction.
// travel is the drag's length; without it, the drag runs to 20px short of
// the far side of the area's on-screen part. Layout coordinates are mapped through the visual
// viewport (offset, scale) to the window coordinates a touch is given in, so
// a zoomed page's drag starts on the same text.
const FIELD_CLEARANCE_PX = 40;
const swipePoints = (page: Page, dir: 'left' | 'right', travel?: number) =>
  page.locator('[data-asks-swipe]').evaluate(
    (area, { dir, travel, clear }) => {
      const a = area.getBoundingClientRect(), v = window.visualViewport!;
      const panel = area.querySelector(':scope > [role="tabpanel"]:not([hidden])');
      const fields = Array.from(document.querySelectorAll('input,textarea,select,button,[contenteditable],[data-asks-answer-row],[data-asks-media],[data-own-swipe]'))
        .map((e) => e.getBoundingClientRect())
        .filter((r) => r.width > 0 && r.height > 0);
      const gap = (x: number, y: number, r: DOMRect) => Math.hypot(Math.max(r.left - x, 0, x - r.right), Math.max(r.top - y, 0, y - r.bottom));
      // What is on screen, in layout coordinates (visualViewport's offset and
      // size are in CSS px): the start and the end must both be on it.
      const lo = Math.max(a.top, v.offsetTop + 120), hi = Math.min(a.bottom, v.offsetTop + v.height - 60);
      const left = Math.max(a.left + 10, v.offsetLeft + 10), right = Math.min(a.right - 10, v.offsetLeft + v.width - 10);
      for (const el of Array.from(panel?.querySelectorAll('*') ?? [])) {
        if (el.closest('a,button,form,label,input,textarea,select,[contenteditable],[data-asks-media],[data-asks-answer-row],[data-own-swipe]')) continue;
        if (!Array.from(el.childNodes).some((n) => n.nodeType === Node.TEXT_NODE && (n.textContent ?? '').trim())) continue;
        const r = el.getBoundingClientRect();
        const x0 = r.left + r.width / 2, y = r.top + Math.min(r.height / 2, 10);
        if (r.width === 0 || y < lo || y > hi) continue;
        if (fields.some((f) => gap(x0, y, f) < clear)) continue;
        const x1 = dir === 'left' ? (travel ? x0 - travel : left + 10) : travel ? x0 + travel : right - 10;
        if (x0 < left || x0 > right || x1 < left || x1 > right || Math.abs(x1 - x0) < 140) continue;
        const at = (x: number, yy: number) => ({ x: (x - v.offsetLeft) * v.scale, y: (yy - v.offsetTop) * v.scale });
        return { from: at(x0, y), to: at(x1, y + (dir === 'left' ? 6 : -4)) };
      }
      return null;
    },
    { dir, travel, clear: FIELD_CLEARANCE_PX },
  );
const openCount = (page: Page) => page.locator('[data-asks-open-count]');
// The open count as a number. The suite's database is shared within a leg, so
// an earlier spec's open asks may be on the page too: counts are asserted
// relative to the one read here, never as absolutes.
const openN = async (page: Page) => Number(((await openCount(page).textContent()) ?? '').replace(' open', ''));

async function openFeed(page: Page, path = '/attention') {
  await signIn(page, origin);
  await page.goto(origin + path);
  await expect(page.locator(`#ask-${ids.deploy}`)).toBeVisible();
}

for (const vp of [
  { name: 'phone 390×844', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop 1280×800', use: { viewport: { width: 1280, height: 800 }, hasTouch: true } },
]) {
  test.describe(vp.name, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] }, permissions: ['microphone'] });

    test('a sideways swipe switches tabs and the address; a vertical scroll does not', async ({ page }) => {
      await openFeed(page);
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'open');
      // swipe drags across the feed as it is NOW (measured each time: a tab
      // change moves the page), from a line of the shown tab's own text clear
      // of every field (swipePoints). travel, when given, is the drag's
      // length in px; otherwise it runs to near the area's far side.
      const swipe = async (dir: 'left' | 'right', travel?: number) => {
        const pts = await swipePoints(page, dir, travel);
        expect(pts, `a line of the shown tab's text, clear of every field, to start a ${dir} swipe on`).not.toBeNull();
        await touchDrag(page, pts!.from, pts!.to);
      };
      // Leftwards: the next tab.
      await swipe('left');
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'done');
      await expect(page).toHaveURL(`${origin}/attention?tab=done`);
      await expect(page.locator(`#answered-${ids.answered}`)).toBeVisible();
      // Again: Drafts.
      await swipe('left');
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'drafts');
      await expect(page).toHaveURL(`${origin}/attention?tab=drafts`);
      // Rightwards twice: back to Open, its address bare.
      await swipe('right');
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'done');
      await swipe('right');
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'open');
      await expect(page).toHaveURL(`${origin}/attention`);
      // On the first tab a rightwards swipe goes nowhere.
      await swipe('right');
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'open');

      // A SHORT swipe switches too, however wide the area: the travel needed
      // is capped (TabSwipeMaxPx, 120px). 30px over the cap — at 1280×800 the
      // area is ~960px wide, so an uncapped 18% asked for ~173px and this
      // drag switched nothing; on a phone (358px, 64px) it always did.
      await swipe('left', SWIPE_CAP_PX + 30);
      await expect(selectedTab(page), `a ${SWIPE_CAP_PX + 30}px swipe`).toHaveAttribute('data-tab', 'done');
      await swipe('right', SWIPE_CAP_PX + 30);
      await expect(selectedTab(page), `a ${SWIPE_CAP_PX + 30}px swipe`).toHaveAttribute('data-tab', 'open');
      await expect(page).toHaveURL(`${origin}/attention`);

      // A VERTICAL scroll, drifting LEFT by more than a swipe's minimum (as
      // a thumb does): it is locked vertical at its first moves, so no tab
      // change — and the page did scroll (the gesture was real, not ignored).
      await page.evaluate(() => window.scrollTo(0, 0));
      const before = await page.evaluate(() => window.scrollY);
      const area = (await page.locator('[data-asks-swipe]').boundingBox())!;
      const x0 = area.x + area.width * 0.75;
      await touchDrag(page, { x: x0, y: vp.use.viewport.height - 120 }, { x: x0 - Math.max(110, area.width * 0.25), y: 160 }, 16);
      await page.waitForTimeout(300);
      await expect(selectedTab(page), 'a vertical scroll changed the tab').toHaveAttribute('data-tab', 'open');
      await expect(page).toHaveURL(`${origin}/attention`);
      await expect.poll(() => page.evaluate(() => window.scrollY), { message: 'the vertical drag scrolled the page' }).toBeGreaterThan(before);

      // The same, DOWNWARDS at the page's top, where there is nothing to scroll:
      // the browser never takes the gesture (no touchcancel), so only the axis
      // lock keeps this mostly-vertical drag from switching the tab.
      await expect
        .poll(async () => {
          await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'instant' }));
          await page.waitForTimeout(250);
          return page.evaluate(() => window.scrollY);
        }, { timeout: 15_000 })
        .toBe(0);
      const top = (await page.locator('[data-asks-swipe]').boundingBox())!;
      const tx = top.x + top.width * 0.75;
      await touchDrag(page, { x: tx, y: top.y + 20 }, { x: tx - Math.max(110, top.width * 0.25), y: top.y + 520 }, 16);
      await page.waitForTimeout(300);
      await expect(selectedTab(page), 'a downward drag at the top changed the tab').toHaveAttribute('data-tab', 'open');

      // A sideways swipe that starts in the answer box is the box's (measured
      // once the page has settled at the top: a snap may still be moving it).
      // (The drag above ends in a fling, which keeps scrolling for a while.)
      await expect
        .poll(async () => {
          await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'instant' }));
          await page.waitForTimeout(250);
          return page.evaluate(() => window.scrollY);
        }, { timeout: 15_000 })
        .toBe(0);
      const box = (await page.locator(`#answer-${ids.freetext}`).boundingBox())!;
      await touchDrag(page, { x: box.x + box.width - 10, y: box.y + box.height / 2 }, { x: box.x + 10 - box.width * 0.2, y: box.y + box.height / 2 });
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'open');
    });

    test('a card is drawn open; the chevron folds it in place and opens it again; View in session is in its source row, above the question', async ({ page }) => {
      await openFeed(page);
      const card = page.locator(`#ask-${ids.deploy}`);
      const toggle = card.locator('[data-asks-toggle]');
      const question = card.locator('[data-ask-headline]');
      // DRAWN OPEN (operator decision: a long card's full text is readable
      // in place, never behind a tap that leaves the page).
      await expect(card).toHaveAttribute('data-expanded', 'true');
      await expect(toggle).toHaveAttribute('aria-expanded', 'true');
      // A tap on the chevron folds it in place, and opens it again (a tap
      // on the rest of an ask's card opens its page: "a card with a page",
      // below).
      await toggle.tap();
      await expect(card).toHaveAttribute('data-expanded', 'false');
      await expect(page).toHaveURL(`${origin}/attention`);
      await expect(toggle).toHaveAttribute('aria-expanded', 'false');
      await toggle.tap();
      await expect(card).toHaveAttribute('data-expanded', 'true');
      await expect(toggle).toHaveAttribute('aria-expanded', 'true');
      // View in session: the asking agent's page, the first chip of the
      // card's source row, right under who and above the question
      // (internal/api ask_source.go) — and nowhere else on the card.
      const row = card.locator('[data-ask-part="source"]');
      const view = row.locator('[data-asks-view-session]');
      await expect(view).toHaveText('View in session');
      await expect(view).toHaveAttribute('href', `/agents/${agent}`);
      await expect(card.locator('[data-asks-view-session]'), 'View in session is drawn once').toHaveCount(1);
      const viewBox = (await view.boundingBox())!, qBox = (await question.boundingBox())!;
      expect(viewBox.y + viewBox.height, 'View in session sits above the question').toBeLessThanOrEqual(qBox.y);
      // The task link is the row's next chip.
      await expect(row.locator('[data-asks-task]')).toHaveAttribute('href', `/tasks/${ids.task}`);
      await expect(card.locator('[data-asks-task]'), 'the task link is drawn once').toHaveCount(1);
      // A tap on the chevron collapses it again.
      await toggle.tap();
      await expect(card).toHaveAttribute('data-expanded', 'false');
      // A tap on an option does NOT expand (it answers): covered below; the
      // link goes where it says.
      await view.tap();
      await expect(page).toHaveURL(new RegExp(`/agents/${agent}(\\?|$)`));
    });

    // THE SENDER LINE AND THE HEADLINE (internal/api ask_headline.go;
    // docs/attention.md "The sender line", "The headline"): an ask's card
    // leads with who asks in its notification's own words, bold, with its
    // kind's icon, then ONE line of what it needs above its options; the full
    // question is behind the card's own expand (its "Read more"). The ask's
    // page leads with the same sender as its heading and the same headline,
    // the full question behind its Read more disclosure.
    // RED at origin/main: no sender line, no headline.
    test('a card leads with its sender line and headline; its expand shows the full question', async ({ page }) => {
      await openFeed(page);
      const card = page.locator(`#ask-${ids.deploy}`);
      await expect(card.locator('[data-ask-sender]')).toHaveText(`${agent} asks`);
      await expect(card.locator('[data-ask-sender-kind="agent"]')).toBeVisible();
      const headline = card.locator('[data-ask-headline]');
      await expect(headline).toHaveText('Deploy the importer to staging now?');
      const full = card.locator('[data-ask-full-question]');
      // Drawn open: the full question is readable in place.
      await expect(full, 'drawn open, the full question is shown').toBeVisible();
      const chevron = card.locator('[data-asks-toggle]');
      await chevron.click();
      await expect(card).toHaveAttribute('data-expanded', 'false');
      await expect(full, 'folded, the full question is not shown').toBeHidden();
      // The headline is above the options.
      const hBox = (await headline.boundingBox())!;
      const oBox = (await card.getByRole('button', { name: 'Deploy now', exact: true }).boundingBox())!;
      expect(hBox.y + hBox.height).toBeLessThanOrEqual(oBox.y + 1);
      await chevron.click();
      await expect(card).toHaveAttribute('data-expanded', 'true');
      await expect(page, 'the expand opened the page').toHaveURL(`${origin}/attention`);
      await expect(full).toBeVisible();
      await expect(full).toContainText('A rollback is one command.');
      // ... and the full question sits right under the headline, above the options.
      const fBox = (await full.boundingBox())!;
      expect(fBox.y).toBeGreaterThanOrEqual(hBox.y + hBox.height - 1);
      await chevron.click();
      await expect(card).toHaveAttribute('data-expanded', 'false');
      // The ask's page: the same sender as its heading, the same headline,
      // the full question behind its Read more.
      await page.goto(`${origin}/attention/asks/${ids.deploy}`);
      await expect(page.locator('h1').first()).toHaveText(`${agent} asks`);
      await expect(page.locator('[data-ask-headline]')).toHaveText('Deploy the importer to staging now?');
      const q = page.locator('[data-ask-question]');
      await expect(q).toBeHidden();
      await page.locator('[data-ask-read-more] summary').click();
      await expect(q).toBeVisible();
      await expect(q).toContainText('A rollback is one command.');
    });

    // NOTHING MORE TO SHOW, NO CHEVRON (the asks audit, #15): a card whose
    // question fits its clamp and that has no more region draws no chevron,
    // and a tap or Enter does not "expand" it to the same thing; a card whose
    // question the clamp cuts keeps both, and expanding shows the cut line.
    // RED before: every card drew the chevron and toggled.
    test('a card with nothing more to show draws no chevron and does not expand', async ({ page }) => {
      await openFeed(page);
      const short = page.locator(`#ask-${ids.rotate}`), long = page.locator(`#ask-${ids.deploy}`);
      await expect(short).toHaveAttribute('data-asks-nomore', '');
      await expect(short.locator('.asks-chevron')).toBeHidden();
      // The chevron is its own button on an ask's card: not drawn at all.
      const toggle = short.locator('[data-asks-toggle]');
      await expect(toggle).toBeHidden();
      await expect(toggle).toHaveAttribute('aria-disabled', 'true');
      await expect(toggle).not.toHaveAttribute('aria-expanded', /.*/);
      await toggle.evaluate((el) => (el as HTMLElement).click());
      await expect(short).toHaveAttribute('data-expanded', 'false');
      await short.focus();
      await page.keyboard.press('Enter');
      await expect(short).toHaveAttribute('data-expanded', 'false');
      // Control: a card whose question says more than its headline keeps its
      // chevron, and expanding shows the full question.
      await expect(long).not.toHaveAttribute('data-asks-nomore', /.*/);
      await expect(long.locator('.asks-chevron')).toBeVisible();
      const q = long.locator('[data-ask-full-question]');
      await expect(q, 'drawn open, the full question is shown').toBeVisible();
      await long.locator('[data-asks-toggle]').click();
      await expect(long).toHaveAttribute('data-expanded', 'false');
      await expect(q, 'folded, the full question is not shown').toBeHidden();
      await long.locator('[data-asks-toggle]').click();
      await expect(long).toHaveAttribute('data-expanded', 'true');
      await expect(q).toBeVisible();
      await expect(q).toContainText('A rollback is one command.');
    });

    // 🔴 A DECIDED CARD STAYS PUT (operator report: a decided card vanished
    // at once, leaving no way back to it). CHANGED: this
    // test pinned "the card leaves"; the card now settles in place.
    // RED at the branch base: the card was removed.
    test('tapping an option answers it: the card settles in place and the next card takes focus', async ({ page }) => {
      await openFeed(page);
      const n0 = await openN(page);
      expect(n0, 'the fixture\u2019s five cards are counted').toBeGreaterThanOrEqual(5);
      const rotate = page.locator(`#ask-${ids.rotate}`);
      // The card after it in the feed (with only the fixture open: the notice,
      // questions coming first; an older open question from another spec on
      // the shared database would sit between them).
      const nextId = await rotate.locator('xpath=following-sibling::li[1]').getAttribute('id');
      expect(nextId, 'a card follows the one answered').toBeTruthy();
      const next = page.locator(`[id="${nextId}"]`);
      // Where it is on the PAGE (not the viewport: focus moving on to the
      // next card may scroll).
      const pageTop = () => rotate.evaluate((el) => Math.round(el.getBoundingClientRect().top + window.scrollY));
      const top0 = await pageTop();
      const posted = page.waitForResponse((r) => new URL(r.url()).pathname === `/attention/asks/${ids.rotate}/answer` && r.request().method() === 'POST');
      await rotate.getByRole('button', { name: 'Rotate it', exact: true }).click();
      expect((await posted).status(), 'the answer is taken, with the settled card').toBe(200);
      // Still on screen, in its place, settled: its outcome, no answer row.
      await expect(rotate).toBeVisible();
      await expect(rotate).toHaveAttribute('data-asks-settled', '');
      await expect(rotate.locator('[data-asks-outcome-state]')).toHaveText('Answered');
      await expect(rotate.locator('[data-attention-answer-text]')).toHaveText('Your answer: Rotate it');
      await expect(rotate.getByRole('button', { name: 'Rotate it', exact: true })).toHaveCount(0);
      await expect(rotate.locator('[data-asks-view-session]')).toHaveAttribute('href', `/agents/${agent}`);
      await expect(rotate.locator('[data-asks-ask-link]')).toHaveAttribute('href', `/attention/asks/${ids.rotate}`);
      expect(Math.abs((await pageTop()) - top0), 'it stayed where it was').toBeLessThan(8);
      await expect(next).toBeFocused();
      await expect(openCount(page)).toHaveText(`${n0 - 1} open`);
      await expect.poll(async () => (await page.request.get(`${origin}/attention/asks/${ids.rotate}`)).text()).toContain('Your answer: Rotate it');
      // A reload takes it off the Open feed; it is on the Done tab.
      await page.reload();
      await expect(page.locator(`#attention-items #ask-${ids.rotate}`)).toHaveCount(0);
      await page.getByRole('tab', { name: 'Done', exact: true }).click();
      await expect(page.locator(`#answered-${ids.rotate}`)).toBeVisible();
      await expect(page.locator(`#answered-${ids.rotate} [data-asks-view-session]`)).toHaveAttribute('href', `/agents/${agent}`);
    });

    // 🔴 THE CARD NEVER LEAVES THE SCREEN (a frame probe). CHANGED: this
    // probe pinned a fade-out and removal ("the card plays its fade before it
    // is removed"); a decided card now settles in place. Sampled per frame
    // from the click to well past the POST: on EVERY frame a card with the
    // answered card's id is on the page, shown, at least half opaque, and
    // its top stays where it was — never faded off, never gone for a frame.
    // RED at the branch base: it faded out and was removed.
    test('an answered card is on screen on every frame until it settles (frame probe)', async ({ page }) => {
      await page.emulateMedia({ reducedMotion: 'no-preference' });
      await openFeed(page);
      const id = `ask-${ids.rotate}`;
      const rotate = page.locator('#' + id);
      await rotate.scrollIntoViewIfNeeded();
      await page.evaluate((id) => {
        const el = document.getElementById(id)!;
        const out: { t: number; on: boolean; o: number; top: number; settled: boolean }[] = [];
        (window as unknown as { __probe: typeof out }).__probe = out;
        el.addEventListener('click', () => {
          const t0 = performance.now();
          (function f() {
            const t = performance.now() - t0;
            const c = document.getElementById(id);
            const cs = c && c.isConnected ? getComputedStyle(c) : null;
            out.push({ t, on: !!cs && cs.display !== 'none' && cs.visibility !== 'hidden', o: cs ? parseFloat(cs.opacity) : 0,
              top: c ? c.getBoundingClientRect().top + window.scrollY : -1, settled: !!c && c.hasAttribute('data-asks-settled') });
            if (t < 900) requestAnimationFrame(f);
          })();
        }, { capture: true, once: true });
      }, id);
      const top0 = await rotate.evaluate((el) => el.getBoundingClientRect().top + window.scrollY);
      const posted = page.waitForResponse((r) => new URL(r.url()).pathname === `/attention/asks/${ids.rotate}/answer` && r.request().method() === 'POST');
      await rotate.getByRole('button', { name: 'Rotate it', exact: true }).click();
      expect((await posted).status(), 'the answer is taken (200, the settled card)').toBe(200);
      const frames = await page.waitForFunction(() => {
        const p = (window as unknown as { __probe: { t: number }[] }).__probe;
        return p.length && p[p.length - 1].t >= 900 ? p : null;
      }).then((h) => h.jsonValue() as Promise<{ t: number; on: boolean; o: number; top: number; settled: boolean }[]>);
      expect(frames.length, 'frames were sampled').toBeGreaterThan(10);
      for (const f of frames) {
        expect(f.on, `at ${Math.round(f.t)}ms the card is on the page: ${JSON.stringify(frames)}`).toBe(true);
        expect(f.o, `at ${Math.round(f.t)}ms it is not faded off`).toBeGreaterThanOrEqual(0.5);
        expect(Math.abs(f.top - top0), `at ${Math.round(f.t)}ms it stayed in its place`).toBeLessThan(8);
      }
      expect(frames[frames.length - 1].settled, 'and it ends settled').toBe(true);
    });

    // An INVARIANT GUARD (green at the branch base too, for the reverse
    // reason: it left at once): under reduced motion nothing waits on a
    // transition — the card settles as soon as the POST lands.
    test('under reduced motion an answered card settles at once', async ({ page }) => {
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await openFeed(page);
      const rotate = page.locator(`#ask-${ids.rotate}`);
      await rotate.getByRole('button', { name: 'Rotate it', exact: true }).click();
      await expect(rotate).toHaveAttribute('data-asks-settled', '', { timeout: 1500 });
      await expect(rotate).toBeVisible();
    });

    // AN ACCEPTED ANSWER SAYS WHERE IT WENT: window.toast's info tone, "Sent
    // to <the card's session name>" (role=status, not the error toast). A
    // dismissal says nothing. RED at origin/main d1ff2dbe: no confirmation.
    test('an accepted answer shows "Sent to <session>"; a dismissal does not', async ({ page }) => {
      await openFeed(page);
      const rotate = page.locator(`#ask-${ids.rotate}`);
      // The session's name as the toast says it (data-asks-who: the card's
      // sender line is "<name> asks").
      const name = ((await rotate.getAttribute('data-asks-who')) ?? '').trim();
      expect(name, 'the card is titled').toBeTruthy();
      const info = page.locator('#action-toasts [data-toast-tone="info"]');
      await expect(info).toHaveCount(0);
      await rotate.getByRole('button', { name: 'Rotate it', exact: true }).click();
      await expect(info).toHaveCount(1);
      await expect(info).toHaveText(`Sent to ${name}`);
      await expect(info).toHaveAttribute('role', 'status');
      await expect(page.locator('#action-toasts [role="alert"]'), 'not drawn as an error').toHaveCount(0);
      // A dismissal of a question (a card that HAS a session name to say):
      // no new toast (the info one is removed first; it fades on its own clock).
      await info.evaluate((el) => el.remove());
      const freetext = page.locator(`#ask-${ids.freetext}`);
      expect(((await freetext.getAttribute('data-asks-who')) ?? '').trim(), 'the dismissed card has a name a toast could say').toBeTruthy();
      const sent = page.waitForResponse((r) => new URL(r.url()).pathname === `/attention/asks/${ids.freetext}/cancel`);
      await freetext.getByRole('button', { name: 'Dismiss without answering' }).click();
      expect((await sent).status()).toBe(200);
      await page.waitForTimeout(500);
      // Read once, NOT retried: a toast fades by itself after 5s, so a retried
      // toHaveCount(0) passes on a toast that WAS shown (it did, mutation-tested).
      expect(await page.locator('#action-toasts [data-toast-tone="info"]').count(), 'a dismissal shows no "Sent to" toast').toBe(0);
    });

    // "SENT TO" NAMES THE SESSION IT WENT TO (audit of #787, 🟡3): the
    // error toasts coalesce by a digit-blind 40-character key, so two answers
    // to sessions whose names differ only in a digit read "Sent to … fern:1
    // (×2)". An info toast is never merged with a different message. RED
    // before: one toast, the first name, ×2.
    test('two "Sent to" toasts for names that differ in a digit are both shown, each exact', async ({ page }) => {
      await openFeed(page);
      await page.evaluate(() => {
        const t = (window as unknown as { toast: (m: string, o: object) => void }).toast;
        t('Sent to Rate-limit the public API fern:1', { tone: 'info' });
        t('Sent to Rate-limit the public API fern:2', { tone: 'info' });
      });
      const info = page.locator('#action-toasts [data-toast-tone="info"]');
      await expect(info).toHaveText(['Sent to Rate-limit the public API fern:1', 'Sent to Rate-limit the public API fern:2']);
    });

    // THE COUNT'S EMPTY STATE IS THE FEED'S OWN (🟢): count() looked for the
    // first [data-asks-empty] anywhere in the feed, so a nested empty line (the
    // stalled rows' "could not be read") was taken for All clear and deleted
    // when a card left. RED before.
    test('answering a card keeps a nested "could not be read" line', async ({ page }) => {
      await openFeed(page);
      await page.evaluate(() => {
        const list = document.getElementById('attention-items')!;
        const li = document.createElement('li');
        li.setAttribute('data-asks-episodes', '');
        li.innerHTML = '<ul><li data-asks-empty="episodes-error" data-attention-episodes-error>The stalled and waiting sessions could not be read.</li></ul>';
        list.appendChild(li);
      });
      // The answer's POST is held, so no live refresh redraws the feed: what
      // is on the page is what count() left (it runs as the card leaves).
      let release!: () => void;
      const gate = new Promise<void>((r) => (release = r));
      await page.route(`**/attention/asks/${ids.rotate}/answer`, async (route) => { await gate; await route.continue(); });
      await page.locator(`#ask-${ids.rotate}`).getByRole('button', { name: 'Rotate it', exact: true }).click();
      // In flight: out of the count (count() has run), still on screen.
      await expect(page.locator(`#ask-${ids.rotate}`)).toHaveAttribute('aria-busy', 'true');
      await page.waitForTimeout(500);
      expect(await page.locator('[data-attention-episodes-error]').count(), 'the nested line was taken for the empty state and removed').toBe(1);
      release();
    });

    // ONE OPEN COUNT, AS THE PAGE KEEPS IT (asks_count.go; the Go test
    // TestEverySurfaceShowsTheSameOpenCount pins the server's): the header's
    // "N open", the sidebar's Asks tab badge (on More's header before Asks
    // became a tab) and the ☰ badge agree on load and
    // again after a card leaves. RED at origin/main d1ff2dbe: the header left
    // the fixture's reply draft out and the ☰ counted sidebar rows.
    test('the header, the Asks tab badge and the menu badge show one count', async ({ page }) => {
      await openFeed(page);
      const more = page.locator('#attention-badge');
      const menu = page.locator('#nav-waiting-badge');
      // The ☰ is the phone's (beside the desktop rail it is hidden and never
      // loads its count): there the third surface is the Asks tab badge again.
      const phone = !!vp.use.isMobile;
      const three = async () => [await openN(page), Number(await more.getAttribute('data-count')), Number(await (phone ? menu : more).getAttribute('data-count'))];
      await expect.poll(async () => { const [a, b, c] = await three(); return a === b && b === c ? a : `${a}/${b}/${c}`; }, { timeout: 10_000 }).toBeGreaterThanOrEqual(5);
      const n0 = await openN(page);
      await page.locator(`#ask-${ids.rotate}`).getByRole('button', { name: 'Rotate it', exact: true }).click();
      await expect(openCount(page)).toHaveText(`${n0 - 1} open`);
      await expect.poll(three, { timeout: 15_000 }).toEqual([n0 - 1, n0 - 1, n0 - 1]);
    });

    // DENSITY (the design review, 8): with the fixture's fleet of asks open,
    // a phone shows at least 2 cards (2.5 before the answer box's own line) above the fold (each card's visible
    // fraction of its own height, summed, at the page's top) — no footer of a
    // lone ✕, no empty slot, no "Question" badge. RED at origin/main (about 2
    // cards: a ✕-only footer band, two empty slots and a badge on every card).
    if (vp.use.isMobile) {
      test('a phone shows at least 2 cards above the fold', async ({ page }) => {
        // Suggested replies OFF, their default (suggest.DefaultDisabled) and the
        // review's fleet: another spec on this leg's database may have turned
        // them on for this user, which adds the chip row to the first card.
        await signIn(page, origin);
        const off = await page.request.post(origin + '/account/suggest', { form: { on: '0' }, headers: { Origin: origin }, maxRedirects: 0 });
        expect(off.status(), await off.text()).toBe(204);
        await openFeed(page);
        await expect(page.locator('#attention-items [data-asks-suggestions]'), 'no chip row').toHaveCount(0);
        await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'instant' }));
        await page.waitForTimeout(300);
        const m = await page.evaluate(() => {
          // 🔴 THE FILTER CHIPS' ROW IS NOT CHARGED TO THE FEED (operator
          // decision: "One-tap chips in the URL", a row under the search box).
          // It costs 44px at 390×844 — measured: 2.54 cards without it, 2.35
          // with it — and any row there costs more than this gate's 9px of
          // slack, so the fold is the screen's height plus the row's (and the
          // gap above it): the density of the FEED is what is gated, as before.
          const chips = document.querySelector('nav[data-asks-chips]');
          const head = document.querySelector('form[data-asks-search]');
          const row = chips && head ? Math.max(0, chips.getBoundingClientRect().bottom - head.getBoundingClientRect().bottom) : 0;
          const vh = window.innerHeight + row;
          let sum = 0;
          const cards = [...document.querySelectorAll('#attention-items > [data-asks-card]')];
          for (const c of cards) {
            const r = c.getBoundingClientRect();
            sum += r.height ? Math.max(0, Math.min(r.bottom, vh) - Math.max(r.top, 0)) / r.height : 0;
          }
          return {
            sum: Math.round(sum * 100) / 100,
            cards: cards.length,
            tops: cards.map((c) => { const r = c.getBoundingClientRect(); return `${c.id}@${Math.round(r.top)}+${Math.round(r.height)}`; }).join(' '),
            chipRow: Math.round(row),
            // A footer whose one control is the icon-only ✕ (no words of its own).
            loneX: cards.filter((c) => { const f = c.querySelector('[data-asks-footer]'); return f && !f.querySelector('a') && [...f.querySelectorAll('button')].every((b) => !b.textContent!.trim()); }).length,
            emptySlots: cards.filter((c) => { const e = c.querySelector('[data-asks-card-error]'); return e && !e.textContent!.trim(); }).length,
            questionBadges: document.querySelectorAll('#attention-items [data-asks-badge="question"]').length,
          };
        });
        console.log(`asks density at 390×844: ${JSON.stringify(m)}`);
        expect(m.cards, 'the fixture\u2019s cards are on the feed').toBeGreaterThanOrEqual(5);
        expect(m.loneX, 'a footer holding only ✕').toBe(0);
        expect(m.emptySlots, 'an empty error slot').toBe(0);
        expect(m.questionBadges, 'a "Question" badge').toBe(0);
        // 🔴 2.0, NOT 2.5, SINCE THE ANSWER BOX HAS A LINE OF ITS OWN (operator
        // decision: "put the your answer text area on its own line", the Asks
        // page included). That line is one more 44px row per card: measured on
        // this fixture, 2.54 cards before and 2.05 after, so the gate holds the
        // new layout's density and still fails a card that grows again.
        expect(m.sum, `cards above the fold at 390×844: ${JSON.stringify(m)}`).toBeGreaterThanOrEqual(2.0);
      });
    }

    test('every answerable card carries the dictation mic', async ({ page }) => {
      await openFeed(page);
      // The fixture agent's question cards (another spec's may be open too).
      const answerable = page.locator('#attention-items [data-asks-card][data-kind="ask"]').filter({ has: page.locator('[data-attention-title]', { hasText: agent }) });
      await expect(answerable).toHaveCount(3);
      for (const card of await answerable.all()) {
        await expect(card.locator('button[data-dictate]'), `${await card.getAttribute('id')} has its mic`).toHaveCount(1);
        await expect(card.locator('textarea[name="answer"]')).toHaveCount(1);
      }
      // A notice has nothing to answer: no box, no mic.
      await expect(page.locator(`#ask-${ids.notice} button[data-dictate]`)).toHaveCount(0);
    });

    test('the keyboard moves between cards, expands, answers and collapses', async ({ page }) => {
      await openFeed(page);
      const first = page.locator(`#ask-${ids.deploy}`), second = page.locator(`#ask-${ids.freetext}`);
      await page.locator('h1').click();
      await page.keyboard.press('j');
      await expect(first).toBeFocused();
      expect(await first.evaluate((el) => el.matches(':focus-visible')), 'the focus is visible').toBe(true);
      await page.keyboard.press('j');
      await expect(second).toBeFocused();
      await page.keyboard.press('ArrowDown');
      await expect(page.locator(`#ask-${ids.rotate}`)).toBeFocused();
      await page.keyboard.press('k');
      await page.keyboard.press('ArrowUp');
      await expect(first).toBeFocused();
      await page.keyboard.press('Enter');
      await expect(first).toHaveAttribute('data-expanded', 'true');
      await page.keyboard.press('a');
      await expect(page.locator(`#answer-${ids.deploy}`)).toBeFocused();
      await page.keyboard.type('hold');
      await expect(page.locator(`#answer-${ids.deploy}`), 'a typed a, then the text; no shortcut fired').toHaveValue('hold');
      await page.keyboard.press('Escape');
      await expect(first).toBeFocused();
      await page.keyboard.press('Escape');
      await expect(first).toHaveAttribute('data-expanded', 'false');
      // d: the card's mic starts (the fake device answers).
      const mic = first.locator('button[data-dictate]');
      await expect(mic).toHaveAttribute('data-state', 'idle');
      await page.keyboard.press('d');
      await expect(mic).not.toHaveAttribute('data-state', 'idle');
    });

    // CHANGED: this test pinned "the card leaves"; a dismissed card now
    // settles in place, saying it was dismissed.
    test('Dismiss is sent at once: the card settles in place and the next takes focus', async ({ page }) => {
      await openFeed(page);
      const card = page.locator(`#ask-${ids.freetext}`);
      const nextId = await card.locator('xpath=following-sibling::li[1]').getAttribute('id');
      const n0 = await openN(page);
      const sent = page.waitForResponse((r) => new URL(r.url()).pathname === `/attention/asks/${ids.freetext}/cancel` && r.request().method() === 'POST');
      await card.getByRole('button', { name: 'Dismiss without answering' }).click();
      expect((await sent).status(), 'the card post is answered with the settled card').toBe(200);
      await expect(card).toHaveAttribute('data-status', 'cancelled');
      await expect(card.locator('[data-asks-outcome-state]')).toHaveText('Dismissed');
      await expect(card.getByRole('button', { name: 'Dismiss without answering' })).toHaveCount(0);
      await expect(page.locator(`[id="${nextId}"]`)).toBeFocused();
      await expect(openCount(page)).toHaveText(`${n0 - 1} open`);
      await expect(page.locator('[data-asks-toast]'), 'no Undo toast').toHaveCount(0);
      expect((await page.request.get(`${origin}/attention/asks/${ids.freetext}`)).ok()).toBe(true);
      await expect.poll(async () => (await page.request.get(`${origin}/attention/asks/${ids.freetext}`)).text()).toContain('Dismissed');
    });

    // 🔴 A LIVE REFRESH WAITS FOR A POST IN FLIGHT, THEN KEEPS THE SETTLED
    // CARD. The answer's POST is held in the network while the queue changes
    // elsewhere: the page hears the event, but the refresh waits (it would
    // replace the very card the answer settles), and the card stays on
    // screen, busy. Once the POST lands the card is settled in place, the
    // held refresh runs — the other card it no longer lists goes — and the
    // settled card, which the server no longer lists, is KEPT where it was.
    // CHANGED: this test pinned "the leaving card stays gone".
    test('a refresh waits for a card in flight, then keeps it settled', async ({ page }) => {
      await openFeed(page);
      const rotate = page.locator(`#ask-${ids.rotate}`);
      let release!: () => void;
      const gate = new Promise<void>((r) => (release = r));
      await page.route(`**/attention/asks/${ids.rotate}/answer`, async (route) => {
        await gate;
        await route.continue();
      });
      let refreshes = 0;
      page.on('response', (r) => {
        const u = new URL(r.url());
        if (u.pathname === '/attention/items' && u.search === '') refreshes++;
      });
      await rotate.getByRole('button', { name: 'Rotate it', exact: true }).click();
      await expect(rotate).toHaveAttribute('aria-busy', 'true');
      const dismissed = await page.request.post(`${origin}/attention/asks/${ids.notice}/cancel`, { headers: { Origin: origin }, form: { x: '' } });
      expect(dismissed.status(), await dismissed.text()).toBeLessThan(400);
      await page.waitForTimeout(600);
      expect(refreshes, 'no refresh ran while the post was in flight').toBe(0);
      await expect(rotate, 'the card in flight is still on screen').toBeVisible();
      await expect(page.locator(`#ask-${ids.notice}`), 'the held refresh has not run').toHaveCount(1);
      const refreshed = page.waitForResponse((r) => {
        const u = new URL(r.url());
        return u.pathname === '/attention/items' && u.search === '' && r.status() === 200;
      });
      release();
      // Positive control: the held refresh runs, and no longer lists the card.
      const body = await (await refreshed).text();
      expect(body, 'the refresh no longer lists the answered card').not.toContain(`id="ask-${ids.rotate}"`);
      await expect(page.locator(`#ask-${ids.notice}`), 'the refresh was applied').toHaveCount(0);
      await expect(rotate, 'the settled card is kept through the refresh').toHaveAttribute('data-asks-settled', '');
      await expect(rotate).toBeVisible();
      await expect.poll(async () => (await page.request.get(`${origin}/attention/asks/${ids.rotate}`)).text()).toContain('Your answer: Rotate it');
    });

    // 🔴 A CHANGE MADE WHILE THE PAGE LOADS IS CAUGHT UP ONCE ITS STREAM
    // OPENS (ui.AttentionLiveScript's mark). The list is drawn before the
    // page's /events stream subscribes, and an event published in between
    // reached neither: the page kept the stale list until the minute's
    // backstop (routing-rules.spec's phone variant, which opens /attention as
    // the chief's proposal is filed, failed on it in CI). Here the stream is
    // held in the network while the queue changes, then let through: the
    // stream's hello names a later mark than the page was drawn at, and the
    // list is re-read. RED before the fix: the dismissed card stayed.
    test('a change made while the page loads is caught up once its stream opens', async ({ page }) => {
      await signIn(page, origin);
      let release!: () => void;
      const gate = new Promise<void>((r) => (release = r));
      let held = 0;
      await page.route((u) => u.pathname === '/events', async (route) => {
        held++;
        await gate;
        await route.continue();
      });
      await page.goto(origin + '/attention');
      await expect(page.locator(`#ask-${ids.notice}`), 'drawn before the change').toBeVisible();
      await expect.poll(() => held, { message: 'the page asked for its stream, and it is held' }).toBe(1);
      const dismissed = await page.request.post(`${origin}/attention/asks/${ids.notice}/cancel`, { headers: { Origin: origin }, form: { x: '' } });
      expect(dismissed.status(), await dismissed.text()).toBeLessThan(400);
      // Bounded well inside the page's 60 s backstop, which would re-read the
      // list with no catch-up at all.
      const refreshed = page.waitForResponse((r) => {
        const u = new URL(r.url());
        return u.pathname === '/attention/items' && u.search === '' && r.status() === 200;
      }, { timeout: 15_000 });
      release();
      expect(await (await refreshed).text(), 'the catch-up no longer lists the dismissed card').not.toContain(`id="ask-${ids.notice}"`);
      await expect(page.locator(`#ask-${ids.notice}`), 'the catch-up was applied').toHaveCount(0);
      await expect(page.locator(`#ask-${ids.deploy}`), 'the rest of the list is still drawn').toBeVisible();
    });

    test('reduced motion turns the card transitions off', async ({ page }) => {
      const durations = () =>
        page.evaluate(() => {
          // A card with a more region (an Answered card always has one; an
          // Open card only when there is something to show expanded).
          const more = document.querySelector('[data-asks-card] .asks-more')!, card = more.closest('[data-asks-card]')!;
          return [getComputedStyle(card).transitionDuration, getComputedStyle(more).transitionDuration];
        });
      // Positive control: with motion allowed the card and its more region move.
      await page.emulateMedia({ reducedMotion: 'no-preference' });
      await openFeed(page);
      const moving = await durations();
      expect(moving.some((d) => d.split(',').some((x) => parseFloat(x) > 0)), `motion allowed: ${moving}`).toBe(true);
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await page.reload();
      const still = await durations();
      for (const d of still) for (const x of d.split(',')) expect(parseFloat(x), `reduced: ${still}`).toBe(0);
    });

    test('every old ?tab= value and a draft deep link still land', async ({ page }) => {
      await signIn(page, origin);
      for (const [q, tab] of [
        ['', 'open'],
        ['?tab=ask', 'open'],
        ['?tab=open', 'open'],
        // The Done tab's old name still opens it.
        ['?tab=answered', 'done'],
        ['?tab=done', 'done'],
        ['?tab=drafts', 'drafts'],
        ['?tab=archived', 'drafts'],
        ['?tab=nudges', 'nudges'],
        // No ask log on this server: no Log tab, so its address opens Open.
        ['?tab=log', 'open'],
        ['?tab=nonsense', 'open'],
      ]) {
        await page.goto(`${origin}/attention${q}`);
        await expect(selectedTab(page), q || '(none)').toHaveAttribute('data-tab', tab);
      }
      // archived: the Drafts tab with its archived list shown (no second tab
      // strip); the toggle shuts it and the address follows, and back.
      await page.goto(`${origin}/attention?tab=archived`);
      await expect(page.locator('#asks-drafts-tabs')).toHaveCount(0);
      const toggle = page.locator('[data-drafts-show-archived]');
      await expect(toggle).toHaveAttribute('aria-expanded', 'true');
      await expect(page.locator('#asks-drafts-archived-section')).toBeVisible();
      await toggle.click();
      await expect(page.locator('#asks-drafts-archived-section')).toBeHidden();
      await expect(toggle).toHaveText('Show archived');
      await expect(page).toHaveURL(`${origin}/attention?tab=drafts`);
      await toggle.click();
      await expect(page).toHaveURL(`${origin}/attention?tab=archived`);
      await page.goto(`${origin}/attention?tab=drafts`);
      await expect(toggle).toHaveAttribute('aria-expanded', 'false');
      await expect(page.locator('#asks-drafts-archived-section')).toBeHidden();
      // The push deep link of a pending draft: the Drafts tab, on its card.
      await page.goto(`${origin}/attention?tab=drafts#draft-${ids.draft}`);
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'drafts');
      await expect(page.locator(`#draft-${ids.draft}`)).toBeVisible();
    });

    // THE COUNT IS THE OPEN FEED'S, WHATEVER TAB SHOWS (round 1, Y1): a live
    // refresh while Drafts is shown keeps "N open", and a feed of stalled rows
    // only is not "All clear".
    test('a refresh while another tab shows keeps the open count; stalled rows alone are not All clear', async ({ page }) => {
      await openFeed(page);
      const n0 = await openN(page);
      await page.getByRole('tab', { name: /^Drafts/ }).click();
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'drafts');
      const refreshed = page.waitForResponse((r) => {
        const u = new URL(r.url());
        return u.pathname === '/attention/items' && u.search === '' && r.status() === 200;
      });
      const r = await page.request.post(`${origin}/attention/asks/${ids.notice}/cancel`, { headers: { Origin: origin }, form: { x: '' } });
      expect(r.status()).toBeLessThan(400);
      await refreshed;
      await expect(page.locator(`#ask-${ids.notice}`), 'the refresh was applied').toHaveCount(0);
      await expect(openCount(page)).toHaveText(`${n0 - 1} open`);
      await expect(page.locator('#attention-items [data-asks-empty]')).toHaveCount(0);
      // A feed of ONE stalled row (session state's), redrawn while hidden.
      await page.evaluate((ev) => {
        const list = document.getElementById('attention-items')!;
        list.innerHTML = '<li class="min-w-0" data-asks-episodes><ul><li id="episode-990" data-attention-episode><a href="#">stalled</a></li></ul></li>';
        list.dispatchEvent(new Event(ev, { bubbles: true }));
      }, 'muster:dictate-reveal');
      await expect(page.locator('#attention-items [data-asks-empty]'), 'All clear beside a stalled row').toHaveCount(0);
      await expect(openCount(page)).toHaveText('1 open');
      // Positive control: truly empty IS All clear.
      await page.evaluate((ev) => {
        const list = document.getElementById('attention-items')!;
        list.innerHTML = '';
        list.dispatchEvent(new Event(ev, { bubbles: true }));
      }, 'muster:dictate-reveal');
      await expect(page.locator('#attention-items [data-asks-empty]')).toHaveCount(1);
      await expect(openCount(page)).toHaveText('0 open');
    });

    // A REFUSED CARD COMES BACK SAYING WHY (round 1, Y4, N1). Text typed in a
    // card holds the live refresh back (an answer being typed is never
    // replaced), so the card is still on screen when its ask is dismissed
    // elsewhere: Answer is refused by the server, and the card returns with
    // the server's fragment. A 403 (JSON) and a network failure each show a
    // plain sentence, never the raw body or an empty slot.
    test('a refused card comes back with the reason in its error slot', async ({ page }) => {
      await openFeed(page);
      const card = page.locator(`#ask-${ids.freetext}`);
      const box = page.locator(`#answer-${ids.freetext}`);
      const slot = card.locator('[data-asks-card-error]');
      // Answer is DISABLED while the box is blank; typing enables it.
      await expect(card.getByRole('button', { name: 'Answer', exact: true })).toBeDisabled();
      await box.fill('main, please');
      await expect(card.getByRole('button', { name: 'Answer', exact: true })).toBeEnabled();
      const r = await page.request.post(`${origin}/attention/asks/${ids.freetext}/cancel`, { headers: { Origin: origin }, form: { x: '' } });
      expect(r.status()).toBeLessThan(400);
      const refused = page.waitForResponse((x) => new URL(x.url()).pathname === `/attention/asks/${ids.freetext}/answer`);
      await card.getByRole('button', { name: 'Answer', exact: true }).click();
      expect((await refused).status(), 'the server refuses the answer').toBe(409);
      await expect(card).toBeVisible();
      await expect(slot.locator('[data-asks-card-refusal]')).toHaveText('That question is no longer open (it is cancelled).');
      await expect(slot.locator('[role="alert"]')).toHaveCount(1);

      // Not the server's fragment: a 403 with JSON, then a dropped connection.
      // (A 401 is the shell's auth gate's: it navigates to the sign-in.)
      const rotate = page.locator(`#ask-${ids.rotate}`), rslot = rotate.locator('[data-asks-card-error]');
      await page.route(`**/attention/asks/${ids.rotate}/answer`, (route) =>
        route.fulfill({ status: 403, contentType: 'application/json', body: '{"error":"forbidden"}' }),
      );
      await rotate.getByRole('button', { name: 'Rotate it', exact: true }).click();
      await expect(rslot).toHaveText('Not sent: muster refused it. Reload the page and try again.');
      await expect(rslot).not.toContainText('{');
      await page.unroute(`**/attention/asks/${ids.rotate}/answer`);
      await page.route(`**/attention/asks/${ids.rotate}/answer`, (route) => route.abort('connectionfailed'));
      await rotate.getByRole('button', { name: 'Leave it', exact: true }).click();
      await expect(rslot).toHaveText('Not sent: muster could not be reached. Try again.');
      await expect(rotate).toBeVisible();
    });

    // A POST THAT FAILS WHILE A REFRESH WOULD TAKE THE CARD AWAY (round 1,
    // N2): the ask is dismissed elsewhere while the answer is in flight; the
    // refresh waits for the post (it is in flight), the answer is refused,
    // and the refresh that then runs no longer lists the card: the refusal is
    // said in the feed's notice, never silently.
    test('a card refused after a refresh took it away is reported, not silent', async ({ page }) => {
      await openFeed(page);
      const rotate = page.locator(`#ask-${ids.rotate}`);
      let release!: () => void;
      const gate = new Promise<void>((r) => (release = r));
      await page.route(`**/attention/asks/${ids.rotate}/answer`, async (route) => {
        await gate;
        await route.continue();
      });
      await rotate.getByRole('button', { name: 'Rotate it', exact: true }).click();
      await expect(rotate).toHaveAttribute('aria-busy', 'true');
      const refreshed = page.waitForResponse((r) => {
        const u = new URL(r.url());
        return u.pathname === '/attention/items' && u.search === '' && r.status() === 200;
      });
      const r = await page.request.post(`${origin}/attention/asks/${ids.rotate}/cancel`, { headers: { Origin: origin }, form: { x: '' } });
      expect(r.status()).toBeLessThan(400);
      release();
      expect(await (await refreshed).text(), 'the refresh no longer lists it').not.toContain(`id="ask-${ids.rotate}"`);
      const notice = page.locator('[data-asks-feed-notice]');
      await expect(notice).toBeVisible();
      await expect(notice).toHaveText(/^Your answer was not recorded \(“Rotate the staging key\?”\): That question is no longer open \(it is cancelled\)\.$/);
      await expect(rotate, 'no card comes back for a closed ask').toHaveCount(0);
    });

    // THE KEYS STAND DOWN UNDER AN OVERLAY (round 1, N3).
    test('the feed keys stand down while a modal overlay is open', async ({ page }) => {
      await openFeed(page);
      const first = page.locator(`#ask-${ids.deploy}`);
      await page.locator('h1').click();
      await page.evaluate(() => {
        const d = document.createElement('div');
        d.id = 'e2e-modal';
        d.setAttribute('role', 'dialog');
        d.setAttribute('aria-modal', 'true');
        d.textContent = 'an overlay';
        document.body.appendChild(d);
      });
      await page.keyboard.press('j');
      await expect(first, 'j moved focus under an aria-modal overlay').not.toBeFocused();
      await page.evaluate(() => document.getElementById('e2e-modal')!.remove());
      // Positive control: the same key, the overlay gone.
      await page.keyboard.press('j');
      await expect(first).toBeFocused();
    });

    // THE DONE FEED'S REFRESH KEEPS WHAT YOU HAD (round 1, N4).
    test('the Done refresh keeps an expanded card and its focus', async ({ page }) => {
      await openFeed(page);
      await page.getByRole('tab', { name: 'Done', exact: true }).click();
      const card = page.locator(`#answered-${ids.answered}`);
      await card.locator('[data-asks-toggle]').click();
      await expect(card).toHaveAttribute('data-expanded', 'true');
      await page.locator('h1').click();
      await page.keyboard.press('j');
      await expect(card).toBeFocused();
      await card.evaluate((el) => ((el as unknown as { __old: boolean }).__old = true));
      const refreshed = page.waitForResponse((r) => {
        const u = new URL(r.url());
        return u.pathname === '/attention/items' && u.search === '?part=done' && r.status() === 200;
      });
      const r = await page.request.post(`${origin}/attention/asks/${ids.notice}/cancel`, { headers: { Origin: origin }, form: { x: '' } });
      expect(r.status()).toBeLessThan(400);
      await refreshed;
      await expect.poll(() => card.evaluate((el) => !!(el as unknown as { __old?: boolean }).__old), { message: 'the card was redrawn' }).toBe(false);
      await expect(card).toHaveAttribute('data-expanded', 'true');
      await expect(card).toBeFocused();
    });

    // PINCH-ZOOMED IN, A SIDEWAYS DRAG PANS (round 1, Y3): the page scale is
    // emulated (CDP Emulation.setPageScaleFactor, which visualViewport.scale
    // reports); a swipe then changes no tab, and the swipe area leaves
    // touch-action to the browser so it can pan sideways.
    test('a pinch-zoomed page takes a sideways drag as a pan, not a tab swipe', async ({ page }) => {
      await openFeed(page);
      expect(await page.locator('[data-asks-swipe]').evaluate((el) => getComputedStyle(el).touchAction)).toBe('auto');
      const cdp = await page.context().newCDPSession(page);
      // drag across the feed from a line of the shown tab's own text, clear
      // of every field (swipePoints: picked by element, mapped through the
      // visual viewport to the window coordinates a touch is given in — so a
      // zoomed drag starts on the same text, on the swipe area, and its "no
      // switch" is the zoom guard's, never a field's).
      const drag = async (dir: 'left' | 'right') => {
        const pts = await swipePoints(page, dir);
        expect(pts, `a line of the shown tab's text, clear of every field, to start a ${dir} drag on`).not.toBeNull();
        await touchDrag(page, pts!.from, pts!.to);
        await page.waitForTimeout(300);
      };
      const zoom = async (f: number) => {
        await cdp.send('Emulation.setPageScaleFactor', { pageScaleFactor: f });
        await expect.poll(() => page.evaluate(() => Math.round(window.visualViewport!.scale * 100) / 100)).toBe(f);
      };
      // At scale 1, to the Done tab (the positive control: a drag here
      // IS a swipe).
      await drag('left');
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'done');
      // Zoomed in, the visual viewport at its left edge: a drag RIGHTWARDS has
      // nothing to pan towards, so the browser does not take the gesture —
      // only the feed's zoom guard keeps it from swiping back to Open.
      await zoom(1.3);
      expect(await page.evaluate(() => window.visualViewport!.offsetLeft), 'the zoomed view is at its left edge').toBe(0);
      await drag('right');
      await expect(selectedTab(page), 'a zoomed sideways drag switched the tab').toHaveAttribute('data-tab', 'done');
      // A leftward one pans the zoomed page instead of switching.
      await drag('left');
      await expect(selectedTab(page), 'a zoomed sideways drag switched the tab').toHaveAttribute('data-tab', 'done');
      // Back at scale 1, the same rightward drag swipes.
      await zoom(1);
      await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'instant' }));
      await drag('right');
      await expect(selectedTab(page)).toHaveAttribute('data-tab', 'open');
      await cdp.detach();
    });
  });
}

// A CARD WITH A PAGE (#948, operator decision "Tap opens page, chevron
// expands"): an ask's card is ONE real link to its page (its head,
// data-asks-card-link), and a tap anywhere else on it that is not a control
// follows that link; its chevron is a button of its own that expands it in
// place. At a phone (390×844, touch) and a desktop (1440×900, a mouse).
//
// 🔴 RED at origin/main: a tap on the card expanded it, no card had a link to
// its page, and a question's URL was plain text.
for (const vp of [
  { name: 'phone 390×844', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop 1440×900', use: { viewport: { width: 1440, height: 900 } } },
]) {
  test.describe(`a card with a page, ${vp.name}`, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] } });
    const press = (l: ReturnType<Page['locator']>, position?: { x: number; y: number }) =>
      vp.use.hasTouch ? l.tap({ position }) : l.click({ position });

    test('a tap on the card opens its page; its chevron expands it in place', async ({ page }) => {
      await openFeed(page);
      const card = page.locator(`#ask-${ids.deploy}`);
      const link = card.locator('[data-asks-card-link]');
      // One real link to the page, reachable by Tab.
      await expect(link).toHaveCount(1);
      await expect(link).toHaveAttribute('href', `/attention/asks/${ids.deploy}`);
      expect(await link.evaluate((el) => (el as HTMLElement).tabIndex), 'the link is in the tab order').toBe(0);
      // The chevron folds and opens the card (drawn open), and goes nowhere.
      const toggle = card.locator('[data-asks-toggle]');
      await expect(toggle).toHaveAccessibleName('Expand');
      await expect(card).toHaveAttribute('data-expanded', 'true');
      await press(toggle);
      await page.waitForTimeout(400);
      await expect(page, 'the chevron navigated').toHaveURL(`${origin}/attention`);
      await expect(card).toHaveAttribute('data-expanded', 'false');
      await press(toggle);
      await expect(card).toHaveAttribute('data-expanded', 'true');
      // A tap on the headline (not a control) opens the ask's page.
      await press(card.locator('[data-ask-headline]'), { x: 6, y: 6 });
      await expect(page).toHaveURL(`${origin}/attention/asks/${ids.deploy}`);
      await expect(page.locator('[data-ask-headline]')).toBeVisible();
      // The keyboard: the link focused, Enter opens it.
      await page.goto(origin + '/attention');
      await link.focus();
      await page.keyboard.press('Enter');
      await expect(page).toHaveURL(`${origin}/attention/asks/${ids.deploy}`);
      // The Done tab's card (opened by its old name) opens its page the same way.
      await page.goto(origin + '/attention?tab=answered');
      const answered = page.locator(`#answered-${ids.answered}`);
      await expect(answered).toBeVisible();
      await press(answered.locator('[data-attention-text]'), { x: 6, y: 6 });
      await expect(page).toHaveURL(`${origin}/attention/asks/${ids.answered}`);
    });

    test('a link in the question, the reply box, the id chip and an option never open the card', async ({ page }) => {
      await openFeed(page);
      await page.context().route('https://youtu.be/**', (r) => r.fulfill({ status: 200, contentType: 'text/html', body: '<title>clip</title>' }));
      const free = page.locator(`#ask-${ids.freetext}`);
      // The question's link is an anchor, its clip range after it — in the
      // full question, which the card's expand shows (its headline is plain
      // words).
      await press(free.locator('[data-asks-toggle]'));
      await expect(free).toHaveAttribute('data-expanded', 'true');
      const qlink = free.locator('[data-attention-text] a');
      await expect(qlink).toHaveAttribute('href', 'https://youtu.be/dQw4w9WgXcQ?t=120');
      await expect(qlink).toHaveAttribute('target', '_blank');
      await expect(free.locator('[data-ask-clip]')).toHaveText('2:00');
      const [tab] = await Promise.all([page.context().waitForEvent('page'), press(qlink)]);
      await tab.close();
      await expect(page, 'the question’s link opened the card').toHaveURL(`${origin}/attention`);
      // The reply box takes the tap.
      const box = free.locator('textarea');
      await press(box);
      await expect(box).toBeFocused();
      // The id chip copies; it does not open the card.
      await press(free.locator('[data-id-copy]'));
      // An option answers; the card settles in place and the page stays.
      const rotate = page.locator(`#ask-${ids.rotate}`);
      await press(rotate.getByRole('button', { name: 'Leave it', exact: true }));
      await expect(rotate).toHaveAttribute('data-asks-settled', '');
      await page.waitForTimeout(400);
      await expect(page, 'a control opened the card').toHaveURL(`${origin}/attention`);
      // Control: a tap on the same card's words (not its link) does open it.
      await press(free.locator('[data-ask-headline]'), { x: 6, y: 6 });
      await expect(page).toHaveURL(`${origin}/attention/asks/${ids.freetext}`);
    });

    test('a text selection on the card does not open it; a click does', async ({ page }) => {
      await openFeed(page);
      const q = page.locator(`#ask-${ids.deploy} [data-ask-headline]`);
      const b = (await q.boundingBox())!;
      await page.mouse.move(b.x + 4, b.y + 8);
      await page.mouse.down();
      await page.mouse.move(b.x + Math.min(180, b.width - 8), b.y + 8, { steps: 10 });
      await page.mouse.up();
      await page.waitForTimeout(400);
      await expect(page, 'ending a selection opened the card').toHaveURL(`${origin}/attention`);
      // ... and the drag did select text (so the guard above was reached).
      expect(await page.evaluate(() => String(window.getSelection())), 'the drag selected text').not.toBe('');
      // Control: with no selection, a plain click at the same point opens it.
      await page.evaluate(() => window.getSelection()!.removeAllRanges());
      await page.mouse.click(b.x + 4, b.y + 8);
      await expect(page).toHaveURL(`${origin}/attention/asks/${ids.deploy}`);
    });

    if (!vp.use.hasTouch) {
      test('a ctrl/cmd click and a middle click on the card open its page in a new tab', async ({ page }) => {
        await openFeed(page);
        const q = page.locator(`#ask-${ids.deploy} [data-ask-headline]`);
        for (const click of [{ modifiers: ['ControlOrMeta' as const] }, { button: 'middle' as const }]) {
          const [tab] = await Promise.all([page.context().waitForEvent('page'), q.click({ position: { x: 6, y: 6 }, ...click })]);
          await tab.waitForURL(`${origin}/attention/asks/${ids.deploy}`);
          await tab.close();
          await expect(page, `${JSON.stringify(click)} moved this tab`).toHaveURL(`${origin}/attention`);
        }
      });
    }

    test('without JavaScript the card’s link still opens its page', async ({ page, browser }) => {
      await signIn(page, origin);
      const state = await page.context().storageState();
      const ctx = await browser.newContext({ ...vp.use, javaScriptEnabled: false, storageState: state });
      try {
        const p = await ctx.newPage();
        await p.goto(origin + '/attention');
        const link = p.locator(`#ask-${ids.deploy} [data-asks-card-link]`);
        await expect(link).toBeVisible();
        await (vp.use.hasTouch ? link.tap() : link.click());
        await expect(p).toHaveURL(`${origin}/attention/asks/${ids.deploy}`);
      } finally {
        await ctx.close();
      }
    });
  });
}

// THE CATCH-UP ON THE STREAM'S HELLO (ui.AttentionLiveScript), measured in the
// page: every fetch of the live region and every hello of the page's stream,
// each with its time. The hello is counted by a listener added when the
// stream is made, so it runs BEFORE the page's own and records the hello's
// time first; `hellos` moves a task later, once the page's own listener (and
// any fetch it issues at once) has run. So when `hellos` reads n, every
// catch-up the n-th hello issued at once has been counted.
async function instrument(page: Page, live: string) {
  await page.addInitScript((live) => {
    const w = window as any;
    w.__fetchAt = [] as number[];
    w.__helloAt = [] as number[];
    w.__hellos = 0;
    w.__streams = [] as EventSource[];
    const f = window.fetch;
    window.fetch = function (this: unknown, input: RequestInfo | URL, init?: RequestInit) {
      const u = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, location.href);
      if (u.pathname + u.search === live) w.__fetchAt.push(performance.now());
      return f.call(this, input, init);
    } as typeof fetch;
    const ES = window.EventSource;
    const Wrapped = function (url: string | URL, cfg?: EventSourceInit) {
      const es = new ES(url, cfg);
      w.__streams.push(es);
      es.addEventListener('muster.hello', () => {
        w.__helloAt.push(performance.now());
        setTimeout(() => (w.__hellos += 1), 0);
      });
      return es;
    } as unknown as typeof EventSource;
    Wrapped.prototype = ES.prototype;
    w.EventSource = Wrapped;
  }, live);
  const read = () =>
    page.evaluate(() => {
      const w = window as any;
      return { fetchAt: w.__fetchAt as number[], helloAt: w.__helloAt as number[], hellos: w.__hellos as number };
    });
  // reconnect closes the page's stream as a dropped connection would, and
  // lets the page's wake reopen it (restore.go: an `online` wake reopens a
  // closed stream).
  const reconnect = async () => {
    const n = (await read()).hellos;
    await page.evaluate(() => {
      const w = window as any;
      w.__streams[w.__streams.length - 1].close();
      window.dispatchEvent(new Event('online'));
    });
    await expect.poll(async () => (await read()).hellos, { message: 'the reopened stream said hello' }).toBe(n + 1);
  };
  return { read, reconnect };
}

test.describe('the catch-up on the stream hello', () => {
  test.use({ viewport: { width: 1280, height: 800 }, storageState: { cookies: [], origins: [] } });

  // 🔴 AN EQUAL MARK SKIPS THE RE-READ; A RECONNECT ALWAYS RE-READS. A load
  // with nothing changed draws the list at the mark its stream then says
  // hello with, so the hello fetches nothing; a later stream (a reconnect)
  // may have missed anything, so its hello re-reads with nothing changed too.
  // RED with a catch-up on every hello: the first hello fetched the list.
  test('a load with no change fetches nothing on its hello; a reconnect with no change re-reads', async ({ page }) => {
    const m = await instrument(page, '/attention/items');
    await signIn(page, origin);
    await page.goto(origin + '/attention');
    await expect(page.locator(`#ask-${ids.deploy}`)).toBeVisible();
    await expect.poll(async () => (await m.read()).hellos, { message: 'the stream said hello' }).toBe(1);
    expect((await m.read()).fetchAt, 'the first hello, at the drawn mark, fetched the list').toEqual([]);
    await m.reconnect();
    await expect.poll(async () => (await m.read()).fetchAt.length, { message: 'the reconnect re-read the list' }).toBe(1);
  });

  // The same on an ask's page: its live region is drawn at the mark read
  // before the ask (handleAskPage), so a load with nothing changed does not
  // swap #ask-live on its hello. RED with the page drawn at no mark.
  test("an ask's page with no change does not re-read its live region on the hello", async ({ page }) => {
    const m = await instrument(page, `/attention/asks/${ids.deploy}?part=live`);
    await signIn(page, origin);
    await page.goto(origin + `/attention/asks/${ids.deploy}`);
    await expect(page.locator('#ask-live')).toHaveCount(1);
    await expect.poll(async () => (await m.read()).hellos, { message: 'the stream said hello' }).toBe(1);
    expect((await m.read()).fetchAt, 'the first hello, at the drawn mark, fetched the live region').toEqual([]);
    await m.reconnect();
    await expect.poll(async () => (await m.read()).fetchAt.length, { message: 'the reconnect re-read the live region' }).toBe(1);
  });

  // A stream that opens and never says hello catches up all the same, past
  // the 3 s the board waits for its hello too. RED without the bound: the
  // list waited for the minute's backstop.
  test('a stream that never says hello still catches up', async ({ page }) => {
    const m = await instrument(page, '/attention/items');
    await signIn(page, origin);
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    await page.route((u) => u.pathname === '/events', async (route) => {
      await gate;
      await route.abort();
    });
    await page.goto(origin + '/attention');
    await expect(page.locator(`#ask-${ids.deploy}`)).toBeVisible();
    await expect.poll(async () => (await m.read()).fetchAt.length, { message: 'the list was re-read with no hello', timeout: 15_000 }).toBe(1);
    expect((await m.read()).hellos, 'control: no hello reached the page').toBe(0);
    release();
  });

  // 🔴 A FLAPPING STREAM CANNOT FAN OUT. Each reconnect's hello asks for a
  // catch-up; they are throttled to one per 2 s window, and the last of a
  // burst still runs. Asserted on the page's own clock, whatever the host's
  // speed: no two catch-ups closer than the window (less a margin for timer
  // slop), and one at or after the last hello. RED with a catch-up on every
  // hello (two within milliseconds), and with a throttle that drops the
  // burst's end (none after the last hello).
  test('a stream that keeps reconnecting re-reads at most once per window, and the last time after its last hello', async ({ page }) => {
    const m = await instrument(page, '/attention/items');
    await signIn(page, origin);
    await page.goto(origin + '/attention');
    await expect(page.locator(`#ask-${ids.deploy}`)).toBeVisible();
    await expect.poll(async () => (await m.read()).hellos, { message: 'the stream said hello' }).toBe(1);
    for (let i = 0; i < 4; i++) await m.reconnect();
    await expect
      .poll(async () => {
        const { fetchAt, helloAt } = await m.read();
        return fetchAt.length > 0 && fetchAt[fetchAt.length - 1] >= helloAt[helloAt.length - 1];
      }, { message: 'a catch-up ran at or after the last hello', timeout: 10_000 })
      .toBe(true);
    const { fetchAt, helloAt } = await m.read();
    expect(helloAt.length, 'control: five hellos, four of them reconnects').toBe(5);
    expect(fetchAt.length, `control: the burst asked for catch-ups: ${JSON.stringify(fetchAt)}`).toBeGreaterThanOrEqual(2);
    for (let i = 1; i < fetchAt.length; i++) {
      expect(fetchAt[i] - fetchAt[i - 1], `catch-ups ${i - 1} and ${i}: ${JSON.stringify(fetchAt)}`).toBeGreaterThanOrEqual(1_900);
    }
  });
});
