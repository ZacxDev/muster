import path from 'node:path';
import { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { mkchat } from '../lib/mirrorhost';
import { bar, icon, openSessions, picker, sessionsTab, sheet, trigger, triggerVisible } from '../lib/chief-sessions';

// THE CHIEF'S SESSIONS, AS THE OPERATOR ASKED FOR THEM (docs/chief.md
// "Primary and side chats"), in a real browser on the shared server:
//
//   1. "Reopening the Chief tab should return it to the Chief session that I
//      was most recently on." — the chief page (bare), its sidebar row, home
//      `/` and the chief panel all open on the chat viewed last, on either
//      surface; an explicit ?session= still wins; an archived one falls back
//      to the primary.
//   2. The sessions in a section of their own (an operator ask; they were the
//      first tab of the list icon's sheet, beside "Your messages" and "What it
//      worked on"): a dropdown on the bar naming the chat on screen, on the
//      page and in the panel. The trigger names the chat and counts the unread
//      ones elsewhere; the open list OVERLAYS the transcript (its top does not
//      move); every chat, a search and filter chips, a pick that switches,
//      shuts the list and renames the trigger, a ⋯ action whose answer opens
//      it again; Escape shuts it and puts the focus back on the trigger (but an
//      open ⋯ menu's Escape is the menu's, and the list's is not the panel's),
//      and a click outside shuts it. The list icon's sheet keeps two tabs. On a
//      phone (390x844) and a desktop (1280x800).
//   3. Superseded by a later owner decision: every chat opens at its newest
//      message, however it was left — on the page and in the panel (the per-chat
//      scroll memory that answered "restore my scroll position" opened the
//      chief part-way up; chat-scroll-bottom.spec.ts holds the rest).
//
// 🔴 REGRESSION: tests 1 and 3 move between chats only by ways that exist on
// main too (a URL, the sidebar row, home, a row of the panel's list of chats,
// closing and reopening the panel), so each fails there for its own reason: main opened
// the sidebar row and home on the chat touched last, the bare page and the
// panel on the primary. Test 3 fails on the scroll memory this replaced: a chat
// read back to its middle reopened there. The dropdown tests fail on main
// because the bar was plain text and the chats were the sheet's first tab
// (three tabs). The message-search tests fail before the fold of the panel's
// thread list into the chief's one list: its search filtered titles only.
//
// The chief is an agent of this spec's own (display name "chief", e2e/mkchat's
// threads mode, the primary elected as the oldest), removed afterwards. Each
// test makes its own, so the server-side memory one test leaves cannot reach
// another.

const sessionOf = (u: string) => new URL(u).searchParams.get('session');

// shot saves a screenshot when MUSTER_E2E_CHIEF_SHOTS names a directory (the
// images a reviewer looks at, as chief-ux.spec.ts's); a generator, never an
// assertion.
async function shot(page: Page, name: string) {
  const dir = process.env.MUSTER_E2E_CHIEF_SHOTS;
  if (dir) await page.screenshot({ path: path.join(dir, name) });
}

// A tall transcript: 40 numbered turns, so the log scrolls on every viewport.
const talk = (tag: string, n: number) =>
  Array.from({ length: n }, (_, i) => ({
    role: i % 2 ? 'assistant' : 'user',
    content: `${tag} line ${i + 1}. ` + 'This is a long enough line to wrap across the chat column more than once. '.repeat(3),
  }));

let seq = 0;
type Chief = { name: string; primary: string; alpha: string; beta: string };

// makeChief creates the chief and reads its chats' ids off its page (opening
// the primary, which is what a never-opened chief opens on).
async function makeChief(page: Page): Promise<Chief> {
  // 🔴 ONE CHIEF AT A TIME: "the chief" is the lowest-id agent carrying the
  // display name, so an earlier test's would still be it.
  for (const n of made.splice(0)) mkchat(n, null);
  const name = `e2e-sessions-chief-${Date.now().toString(36)}-${++seq}`;
  mkchat(name, null);
  mkchat(
    name,
    [
      { title: 'the primary', hoursAgo: 50, messages: talk('primary', 6) },
      { title: 'side alpha', hoursAgo: 30, messages: talk('alpha', 40) },
      { title: 'side beta', hoursAgo: 1, messages: talk('beta', 40) },
    ],
    { MUSTER_E2E_DISPLAY_NAME: 'chief', MUSTER_E2E_THREADS: '1' },
  );
  made.push(name);
  // The ids, from the chief page's sessions dropdown: each row links its chat and
  // carries its title. (The bare page opens — and so views — the primary, which
  // is what a never-opened chief opens on anyway.)
  const html = await (await page.request.get('/agents/' + name)).text();
  const rows = Array.from(html.matchAll(/data-chief-chat-row="(\d+)" title="([^"]*)"/g));
  const idOf = (title: string) => {
    const row = rows.find((r) => r[2] === title);
    expect(row, `the sessions dropdown names "${title}"`).toBeTruthy();
    return row![1];
  };
  return { name, primary: idOf('the primary'), alpha: idOf('side alpha'), beta: idOf('side beta') };
}
const made: string[] = [];
test.afterAll(() => {
  for (const n of made) mkchat(n, null);
});

async function onPage(page: Page, path: string) {
  await page.goto(path);
  await expect(page.locator('#chat-form')).toBeVisible();
}

// The panel: its toggle is delegated on the document, so a launcher's markup
// clicked by script opens and shuts it.
async function togglePanel(page: Page) {
  await page.evaluate(() => {
    const b = document.createElement('button');
    b.setAttribute('data-chief-panel-toggle', '');
    b.style.cssText = 'position:fixed;left:-9999px;top:0';
    document.body.appendChild(b);
    b.click();
    b.remove();
  });
}
const panel = (page: Page) => page.locator('#chief-panel');
const panelOn = (page: Page) => panel(page).locator('[data-chief-active-session]');
async function openPanel(page: Page) {
  // The panel remembers it was open (its localStorage): a page loaded after
  // it was left open restores it open, and a toggle then would SHUT it.
  await page.waitForLoadState('load');
  if ((await panel(page).getAttribute('data-chief-panel-open')) !== '1') await togglePanel(page);
  await expect(panel(page)).toHaveAttribute('data-chief-panel-open', '1');
  await expect(panel(page).locator('#chat-form')).toBeVisible({ timeout: 15_000 });
}
async function closePanel(page: Page) {
  await togglePanel(page);
  await expect(panel(page)).toHaveAttribute('data-chief-panel-open', '0');
}

// The first message on screen in a chat log, and whether the log is at its end.
async function place(log: Locator) {
  return log.evaluate((el) => {
    const top = el.getBoundingClientRect().top;
    let first = '';
    for (const b of Array.from(el.querySelectorAll('[data-msg-id]'))) {
      if (b.getBoundingClientRect().bottom > top + 1) { first = b.getAttribute('data-msg-id') || ''; break; }
    }
    return { first, atEnd: el.scrollHeight - el.scrollTop - el.clientHeight < 48, scrollable: el.scrollHeight > el.clientHeight + 100 };
  });
}
// scrollToMiddle scrolls a log as a reader would (a scroll event), and lets
// a beat pass.
async function scrollToMiddle(page: Page, log: Locator) {
  await log.evaluate((el) => {
    el.scrollTop = Math.round((el.scrollHeight - el.clientHeight) * 0.4);
    el.dispatchEvent(new Event('scroll'));
  });
  await page.waitForTimeout(500);
  const p = await place(log);
  expect(p.scrollable, 'the transcript is taller than its log').toBe(true);
  expect(p.atEnd, 'scrolled away from the end').toBe(false);
  expect(p.first).not.toBe('');
  return p.first;
}

test.describe('reopening the chief', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('the page, its sidebar row, home and the panel open on the chat viewed last; ?session= wins; archived falls back', async ({ page }) => {
    const c = await makeChief(page);
    // Never opened: the primary.
    await onPage(page, '/agents/' + c.name);
    expect(sessionOf(page.url()), 'a chief nobody has opened opens on its primary').toBe(c.primary);

    // The owner reads side alpha on the page.
    await onPage(page, `/agents/${c.name}?session=${c.alpha}`);
    // …and comes back by each way in that names no chat.
    await page.goto('/tasks');
    await page.locator('a[data-nav-chief]').first().click();
    await page.waitForURL((u) => u.pathname === '/agents/' + c.name);
    await expect(page.locator('#chat-form')).toBeVisible();
    expect(sessionOf(page.url()), 'the sidebar row opens the chat viewed last').toBe(c.alpha);
    await onPage(page, '/');
    expect(sessionOf(page.url()), 'home opens the chat viewed last').toBe(c.alpha);
    await onPage(page, '/agents/' + c.name);
    expect(sessionOf(page.url()), 'the bare page opens the chat viewed last').toBe(c.alpha);

    // The panel opens on it too, though it was viewed on the page.
    await page.goto('/tasks');
    await openPanel(page);
    await expect(panelOn(page), 'the panel opens on the chat viewed on the page').toHaveAttribute('data-chief-active-session', c.alpha);
    // Picked in the panel (its sessions dropdown): beta.
    await openSessions(sessionsTab(page, 'panel'));
    await sessionsTab(page, 'panel').locator(`[data-chief-chat-row="${c.beta}"]`).click();
    await expect(panelOn(page)).toHaveAttribute('data-chief-active-session', c.beta);
    // Shut and reopened: beta.
    await closePanel(page);
    await openPanel(page);
    await expect(panelOn(page), 'a reopened panel is on the chat picked in it').toHaveAttribute('data-chief-active-session', c.beta);
    // And the page follows the panel.
    await onPage(page, '/agents/' + c.name);
    expect(sessionOf(page.url()), 'the page opens on the chat picked in the panel').toBe(c.beta);

    // A link that names a chat still wins, and is then the one viewed last.
    await onPage(page, `/agents/${c.name}?session=${c.primary}`);
    expect(sessionOf(page.url())).toBe(c.primary);
    await onPage(page, `/agents/${c.name}?session=${c.alpha}`);
    expect(sessionOf(page.url()), 'an explicit ?session= wins').toBe(c.alpha);

    // Archived while it is the one viewed last: the primary.
    const agentID = /\/agents\/(\d+)\/sessions\/side/.exec(await page.content())?.[1];
    expect(agentID, 'the page names the chief\'s side chat route').toBeTruthy();
    const r = await page.request.post(`/agents/${agentID}/sessions/${c.alpha}/archive`, { headers: { Origin: new URL(page.url()).origin }, maxRedirects: 0 });
    expect(r.status(), 'archived').toBeLessThan(400);
    await onPage(page, '/agents/' + c.name);
    expect(sessionOf(page.url()), 'an archived chat viewed last falls back to the primary').toBe(c.primary);
    await page.goto('/tasks');
    await openPanel(page);
    await expect(panelOn(page)).toHaveAttribute('data-chief-active-session', c.primary);
  });
});

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`on a ${vp.name}`, () => {
    test.use(vp.use);

    test('a chat read back to its middle reopens at its end — on the page and in the panel', async ({ page }) => {
      test.setTimeout(90_000);
      const c = await makeChief(page);
      const log = page.locator('#chat-log');

      // The page: alpha read back to its middle, then left for beta.
      await onPage(page, `/agents/${c.name}?session=${c.alpha}`);
      await scrollToMiddle(page, log);
      await onPage(page, `/agents/${c.name}?session=${c.beta}`);
      expect((await place(log)).atEnd, 'a chat never scrolled opens at its end').toBe(true);
      // Back to alpha: at its end, not where it was left.
      await onPage(page, `/agents/${c.name}?session=${c.alpha}`);
      await expect.poll(async () => (await place(log)).atEnd, { message: 'alpha reopens at its end' }).toBe(true);
      // Left by a full navigation while read back: at its end again.
      await scrollToMiddle(page, log);
      await page.goto('/tasks');
      await onPage(page, `/agents/${c.name}?session=${c.alpha}`);
      await expect.poll(async () => (await place(log)).atEnd, { message: 'a chat left read back opens at its end' }).toBe(true);

      // The panel: beta (the chat viewed last) read back, the panel shut and
      // reopened.
      await page.goto('/tasks');
      await onPage(page, `/agents/${c.name}?session=${c.beta}`);
      await page.goto('/tasks');
      await openPanel(page);
      const plog = panel(page).locator('#chat-log');
      await expect(panelOn(page)).toHaveAttribute('data-chief-active-session', c.beta);
      await expect.poll(async () => (await place(plog)).atEnd).toBe(true);
      await scrollToMiddle(page, plog);
      await closePanel(page);
      await openPanel(page);
      await expect.poll(async () => (await place(plog)).atEnd, { message: 'the reopened panel is at its end' }).toBe(true);
      // And the page, on the same chat, too.
      await onPage(page, `/agents/${c.name}?session=${c.beta}`);
      await expect.poll(async () => (await place(log)).atEnd, { message: 'the page is at its end, wherever the panel was left' }).toBe(true);
    });

    test('the sessions dropdown on the page: the bar opens it over the transcript, search, chips, a pick switches and renames it, a ⋯ action reopens it, Escape and a click outside shut it', async ({ page }) => {
      test.setTimeout(120_000);
      const tap = (l: Locator) => (vp.use.hasTouch ? l.tap() : l.click());
      const c = await makeChief(page);
      // A reply lands in beta (the newest chat) after it was last read: beta is
      // unread while the owner is on the primary.
      mkchat(c.name, [{ role: 'assistant', content: 'a reply while you were away' }], { MUSTER_E2E_APPEND: '1' });
      await onPage(page, `/agents/${c.name}`);
      expect(sessionOf(page.url())).toBe(c.primary);
      const b = bar(page, 'page');
      const tr = trigger(page, 'page');
      const dd = picker(page, 'page');
      const tab = sessionsTab(page, 'page');
      const list = dd.locator('[data-chief-sessions-list]');
      const log = page.locator('#chat-log');
      // The bar is the dropdown's trigger, named for the chat on screen and
      // counting the unread chat elsewhere; shut as drawn.
      await expect(tr).toHaveAccessibleName(/^Session: Primary\b/);
      await expect(tr).toHaveAccessibleName(/1 unread in other sessions/);
      await expect(tr).toHaveAttribute('aria-expanded', 'false');
      await expect(tr.locator('[data-chief-sessions-count]')).toHaveAttribute('data-chief-sessions-count', '1');
      await expect(tab).toBeHidden();
      await expect(page.locator('button[data-chief-sessions-open], [data-chief-sessions-drawer]')).toHaveCount(0);
      // The list icon holds its svg alone and says nothing of sessions.
      await expect(icon(page, 'page').locator(':scope > *')).toHaveCount(1);
      await expect(icon(page, 'page').locator(':scope > svg')).toHaveCount(1);
      await expect(icon(page, 'page')).toHaveAccessibleName('Your messages and what it worked on');
      const barBox = (await b.boundingBox())!;
      const logTop = (await log.boundingBox())!.y;
      await shot(page, `sessions-dropdown-page-shut-${vp.name}.png`);

      // Open, from the title bar.
      await tap(tr);
      await expect(tr).toHaveAttribute('aria-expanded', 'true');
      await expect(dd).toHaveAttribute('open', '');
      await expect(tab).toBeVisible();
      const ids = await tab.locator('[data-chief-chip]').evaluateAll((els) => els.map((e) => e.getAttribute('data-chief-chip')));
      expect(ids).toEqual([c.primary, c.beta, c.alpha]);
      await expect(tab.locator(`[data-chief-chat-row="${c.primary}"]`)).toContainText('★Primary');
      await expect(tab.locator(`[data-chief-chip="${c.beta}"] [data-chief-unread]`)).toHaveCount(1);
      await expect(tab.getByRole('button', { name: 'New session' })).toBeVisible();
      const [sw, cw] = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
      expect(sw, 'the page does not scroll sideways').toBeLessThanOrEqual(cw);
      // 🔴 IT OVERLAYS: the bar and the transcript's top did not move, the list
      // lies over the transcript, on top of it, and ends on the screen.
      expect((await b.boundingBox())!, 'opening the list moves nothing under the bar').toEqual(barBox);
      expect((await log.boundingBox())!.y, 'the transcript\'s top does not move').toBeCloseTo(logTop, 0);
      const lb = (await list.boundingBox())!;
      expect(lb.y + lb.height, 'the list lies over the transcript').toBeGreaterThan(logTop + 20);
      expect(lb.y + lb.height, 'the list ends on the screen').toBeLessThanOrEqual(page.viewportSize()!.height);
      expect(await list.evaluate((el) => {
        const r = el.getBoundingClientRect();
        const at = document.elementFromPoint(r.left + r.width / 2, r.bottom - 8);
        return !!at && el.contains(at);
      }), 'the list is painted over the transcript').toBe(true);
      await shot(page, `sessions-dropdown-page-open-${vp.name}.png`);

      // The search: by title, instant; the chips: toggle buttons.
      const search = tab.getByRole('searchbox', { name: 'Search sessions' });
      const visibleRows = () => tab.locator('[data-chief-chip]:visible').evaluateAll((els) => els.map((e) => e.getAttribute('data-chief-chip')));
      await search.fill('ALPHA');
      await expect.poll(visibleRows).toEqual([c.alpha]);
      await search.fill('no such chat at all');
      await expect.poll(visibleRows).toEqual([]);
      await expect(tab.getByText('No sessions match')).toBeVisible();
      expect((await log.boundingBox())!.y, 'a filter moves nothing under the list').toBeCloseTo(logTop, 0);
      await search.fill('');
      await expect.poll(visibleRows).toEqual([c.primary, c.beta, c.alpha]);
      await expect(tab.getByText('No sessions match')).toBeHidden();
      const unreadChip = tab.getByRole('button', { name: 'Unread', exact: true });
      const allChip = tab.getByRole('button', { name: 'All', exact: true });
      await expect(allChip).toHaveAttribute('aria-pressed', 'true');
      await tap(unreadChip);
      await expect(unreadChip).toHaveAttribute('aria-pressed', 'true');
      await expect(allChip).toHaveAttribute('aria-pressed', 'false');
      await expect.poll(visibleRows, { message: 'Unread: the unread chat alone (filters apply to the chat on screen too)' }).toEqual([c.beta]);
      // Pressed again: back to All.
      await tap(unreadChip);
      await expect(allChip).toHaveAttribute('aria-pressed', 'true');
      await expect.poll(visibleRows).toEqual([c.primary, c.beta, c.alpha]);

      // A row's ⋯ menu layers over the list and works; Escape on it closes the
      // MENU, the next shuts the list, the focus back on the trigger.
      await tap(tab.locator(`[data-chief-chip="${c.alpha}"] button[aria-haspopup="menu"]`));
      const menu = page.locator(`#chief-chat-menu-${c.alpha}`);
      await expect(menu).toBeVisible();
      expect(await menu.evaluate((el) => {
        const r = el.getBoundingClientRect();
        const at = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
        return !!at && el.contains(at);
      }), 'the ⋯ menu is on top').toBe(true);
      await page.keyboard.press('Escape');
      await expect(menu).toBeHidden();
      await expect(tab, 'Escape on a menu leaves the list open').toBeVisible();
      await page.keyboard.press('Escape');
      await expect(tab).toBeHidden();
      await expect(tr).toHaveAttribute('aria-expanded', 'false');
      await expect(tr).toBeFocused();

      // A click outside shuts it.
      await tap(tr);
      await expect(tab).toBeVisible();
      await page.locator('#chat-input').click();
      await expect(tab).toBeHidden();
      await expect(tr).toHaveAttribute('aria-expanded', 'false');

      // 🔴 ESCAPE IS THE DROPDOWN'S ONLY WHEN PRESSED INSIDE IT. With the list
      // open, an Escape aimed at the composer (as its own handlers, or the chat
      // search's, receive one) is not taken: it reaches the composer, not
      // prevented, and the list stays as it was. (The chief's composer has no
      // slash menu — that is the mirrored view's — so the key is sent at the
      // composer itself, without moving the focus, which would shut the list.)
      await tap(tr);
      await expect(tab).toBeVisible();
      const esc = await page.locator('#chat-input').evaluate((el) => {
        let reached = false;
        const mine = () => { reached = true; };
        el.addEventListener('keydown', mine);
        const ev = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true });
        el.dispatchEvent(ev);
        el.removeEventListener('keydown', mine);
        return { reached, prevented: ev.defaultPrevented };
      });
      expect(esc, 'an Escape outside the dropdown is the composer\'s').toEqual({ reached: true, prevented: false });
      await expect(tab, 'and the list is left as it was').toBeVisible();
      // Focus that leaves for a control outside (Tab on to the composer) shuts it.
      await tab.getByRole('searchbox', { name: 'Search sessions' }).focus();
      await page.locator('#chat-input').focus();
      await expect(tab).toBeHidden();
      await expect(tr).toHaveAttribute('aria-expanded', 'false');

      // A pick switches through the same link, shuts the list and renames the
      // trigger.
      await tap(tr);
      await tap(tab.locator(`[data-chief-chat-row="${c.alpha}"]`));
      await page.waitForURL((u) => sessionOf(u.toString()) === c.alpha);
      await expect(tr).toHaveAccessibleName(/^Session: side alpha\b/);
      await expect(tr).toHaveAttribute('aria-expanded', 'false');
      await expect(tab).toBeHidden();

      // A row's ⋯ action (Archive beta) answers with the list open again,
      // beta behind "Archived (1)" — and the Archived chip and the search both
      // reach it.
      await tap(tr);
      await tap(tab.locator(`[data-chief-chip="${c.beta}"] button[aria-haspopup="menu"]`));
      const reloaded = page.waitForEvent('load');
      await page.locator(`#chief-chat-menu-${c.beta}`).getByRole('menuitem', { name: 'Archive' }).click();
      await reloaded;
      await expect(tab).toBeVisible();
      await expect(tr).toHaveAttribute('aria-expanded', 'true');
      expect(sessionOf(page.url()), 'archiving another chat leaves you on yours').toBe(c.alpha);
      const toggle = tab.locator('button[data-chief-archived]');
      await expect(toggle).toHaveText('Archived (1)');
      await expect(tab.locator(`[data-chief-chip="${c.beta}"]`)).toBeHidden();
      await tap(tab.getByRole('button', { name: 'Archived', exact: true }));
      await expect.poll(visibleRows, { message: 'the Archived chip lists the archived chat' }).toEqual([c.beta]);
      await expect(toggle).toBeHidden();
      await tap(allChip);
      await expect(tab.locator(`[data-chief-chip="${c.beta}"]`)).toBeHidden();
      await search.fill('beta');
      await expect.poll(visibleRows, { message: 'the search reaches an archived chat' }).toEqual([c.beta]);
      await search.fill('');
      await tap(toggle);
      await expect(toggle).toHaveAttribute('aria-expanded', 'true');
      await expect(tab.locator(`[data-chief-chip="${c.beta}"]`)).toHaveAttribute('data-chief-chip-kind', 'archived');
      await expect(tab.locator(`[data-chief-chip="${c.beta}"]`)).toBeVisible();
      await shot(page, `sessions-dropdown-page-archived-${vp.name}.png`);
      await page.keyboard.press('Escape');
      await expect(tab).toBeHidden();

      // The list icon's sheet: two tabs, and none of the chats.
      const sh = sheet(page, 'page');
      await tap(icon(page, 'page'));
      await expect(sh).toBeVisible();
      await expect(sh.locator('[role="tab"]')).toHaveText(['Your messages', 'What it worked on']);
      await expect(sh.locator('[data-chief-chats], [data-chief-chip]')).toHaveCount(0);
      await page.keyboard.press('Escape');
      await expect(sh).toBeHidden();
    });

    test('the sessions dropdown in the panel: the bar opens it over the panel\'s transcript, a pick and a ⋯ action stay in the grid, Escape shuts the list and not the panel', async ({ page }) => {
      test.setTimeout(120_000);
      const tap = (l: Locator) => (vp.use.hasTouch ? l.tap() : l.click());
      const c = await makeChief(page);
      await page.goto('/tasks');
      await openPanel(page);
      const grid = page.url();
      const tr = trigger(page, 'panel');
      const tab = sessionsTab(page, 'panel');
      const list = picker(page, 'panel').locator('[data-chief-sessions-list]');
      const plog = panel(page).locator('#chat-log');
      await expect(panel(page).locator('button[data-chief-sessions-open], [data-chief-sessions-drawer]')).toHaveCount(0);
      await expect(tr).toHaveAccessibleName(/^Session: Primary\b/);
      await expect(tr).toHaveAttribute('aria-expanded', 'false');
      // 🔴 THE PANEL BODY'S COLUMN CLIPS ITS OVERFLOW: the whole 44px trigger is
      // inside it, nothing laid over its edges.
      // (Polled: the panel may still be sliding in.)
      await expect.poll(async () => {
        const tv = await triggerVisible(page, 'panel');
        return tv.h >= 44 && tv.topOwn && tv.bottomOwn;
      }, { message: 'the panel\'s trigger is a 44px target, unclipped, nothing over its edges' }).toBe(true);
      // The panel slides in sideways, so the bar's own vertical place and
      // height are what an overlay must not move.
      const barBox = (await bar(page, 'panel').boundingBox())!;
      const logTop = (await plog.boundingBox())!.y;
      await tap(tr);
      await expect(tr).toHaveAttribute('aria-expanded', 'true');
      await expect(tab).toBeVisible();
      await shot(page, `sessions-dropdown-panel-open-${vp.name}.png`);
      // It overlays the panel's transcript, inside the panel.
      const barNow = (await bar(page, 'panel').boundingBox())!;
      expect({ y: barNow.y, h: barNow.height }, 'opening the list moves nothing under the bar').toEqual({ y: barBox.y, h: barBox.height });
      expect((await plog.boundingBox())!.y, 'the panel\'s transcript does not move').toBeCloseTo(logTop, 0);
      const pb = (await panel(page).boundingBox())!;
      const lb = (await list.boundingBox())!;
      expect(lb.x, 'inside the panel').toBeGreaterThanOrEqual(pb.x - 0.5);
      expect(lb.x + lb.width, 'inside the panel').toBeLessThanOrEqual(pb.x + pb.width + 0.5);
      expect(lb.y + lb.height, 'the list lies over the transcript').toBeGreaterThan(logTop + 20);
      // The search, in the panel too.
      const search = tab.getByRole('searchbox', { name: 'Search sessions' });
      await search.fill('beta');
      await expect.poll(() => tab.locator('[data-chief-chip]:visible').evaluateAll((els) => els.map((e) => e.getAttribute('data-chief-chip')))).toEqual([c.beta]);
      await search.fill('');
      // Escape: the list shuts, the focus on its trigger, the panel stays.
      await page.keyboard.press('Escape');
      await expect(tab).toBeHidden();
      await expect(tr).toHaveAttribute('aria-expanded', 'false');
      await expect(tr).toBeFocused();
      await page.waitForTimeout(300);
      await expect(panel(page), 'Escape on the list leaves the panel open').toHaveAttribute('data-chief-panel-open', '1');
      // A pick switches the panel's chat, in the grid, and renames the trigger.
      await tap(tr);
      await tap(tab.locator(`[data-chief-chat-row="${c.alpha}"]`));
      await expect(panelOn(page)).toHaveAttribute('data-chief-active-session', c.alpha);
      await expect(tr).toHaveAccessibleName(/^Session: side alpha\b/);
      await expect(tr).toHaveAttribute('aria-expanded', 'false');
      await expect(tab).toBeHidden();
      expect(page.url(), 'the grid stays').toBe(grid);
      // A ⋯ action (Archive beta): the panel body answers, the list open again,
      // the panel on alpha.
      await tap(tr);
      await tap(tab.locator(`[data-chief-chip="${c.beta}"] button[aria-haspopup="menu"]`));
      await page.locator(`#chief-panel-chat-menu-${c.beta}`).getByRole('menuitem', { name: 'Archive' }).click();
      await expect(tab.locator(`[data-chief-chip="${c.beta}"]`)).toHaveAttribute('data-chief-chip-kind', 'archived');
      await expect(tab, 'the list is open again').toBeVisible();
      await expect(tr).toHaveAttribute('aria-expanded', 'true');
      await expect(tr, 'the focus is back on the trigger, so Escape is the list\'s').toBeFocused();
      await expect(panelOn(page)).toHaveAttribute('data-chief-active-session', c.alpha);
      expect(page.url(), 'the grid stays').toBe(grid);
      // Escape with the list open is the list's; then the panel's again.
      await page.keyboard.press('Escape');
      await expect(tab).toBeHidden();
      await expect(panel(page)).toHaveAttribute('data-chief-panel-open', '1');
      // The panel's sheet: two tabs, none of the chats.
      const sh = sheet(page, 'panel');
      await tap(icon(page, 'panel'));
      await expect(sh).toBeVisible();
      await expect(sh.locator('[role="tab"]')).toHaveText(['Your messages', 'What it worked on']);
      await expect(sh.locator('[data-chief-chats], [data-chief-chip]')).toHaveCount(0);
      await page.keyboard.press('Escape');
      await expect(sh).toBeHidden();
      await page.keyboard.press('Escape');
      await expect(panel(page)).toHaveAttribute('data-chief-panel-open', '0');
    });

    // THE MESSAGE SEARCH, folded in from the chief panel's thread list (an
    // operator decision: one list of the chief's chats). The list's box filters
    // the rows by title at once, and the words in the chats' MESSAGES come from
    // the server under "Matches in messages" — a chat whose title matches is a
    // row already, so it is listed there only when its messages match too.
    test('the sessions dropdown searches the chats\' messages too, on the page and in the panel; a match switches', async ({ page }) => {
      test.setTimeout(90_000);
      const tap = (l: Locator) => (vp.use.hasTouch ? l.tap() : l.click());
      for (const n of made.splice(0)) mkchat(n, null);
      const name = `e2e-msgsearch-chief-${Date.now().toString(36)}-${++seq}`;
      mkchat(name, null);
      mkchat(
        name,
        [
          { title: 'Kestrel notes', hoursAgo: 50, messages: [{ role: 'user', content: 'first words here' }] },
          { title: 'about the kestrel', hoursAgo: 30, messages: [{ role: 'user', content: 'third' }] },
          { title: 'unrelated', hoursAgo: 10, messages: [{ role: 'user', content: 'the kestrel came back at dawn' }] },
          { title: 'nothing here', hoursAgo: 1, messages: [{ role: 'user', content: 'nope' }] },
        ],
        { MUSTER_E2E_DISPLAY_NAME: 'chief', MUSTER_E2E_THREADS: '1' },
      );
      made.push(name);

      // The page.
      await onPage(page, `/agents/${name}`);
      const tab = sessionsTab(page, 'page');
      await openSessions(tab, vp.use.hasTouch);
      const search = tab.getByRole('searchbox', { name: 'Search sessions' });
      const titles = () => tab.locator('[data-chief-chip]:visible [data-chief-chat-row]').evaluateAll((els) => els.map((e) => e.getAttribute('title')));
      const matches = tab.locator('[data-chief-message-match]');
      const none = tab.getByText('No sessions match');
      await search.fill('kestrel');
      await expect.poll(titles, { message: 'the rows whose title holds the words, at once' }).toEqual(['Kestrel notes', 'about the kestrel']);
      await expect(matches, 'the one chat whose MESSAGES hold them').toHaveCount(1, { timeout: 10_000 });
      await expect(matches).toContainText('unrelated');
      await expect(matches).toContainText('kestrel came back');
      await expect(tab.getByRole('heading', { name: 'Matches in messages' })).toBeVisible();
      // Words only a message holds: no row, a match, and "No sessions match" stays away.
      await search.fill('came back');
      await expect.poll(titles).toEqual([]);
      await expect(matches).toHaveCount(1, { timeout: 10_000 });
      await expect(none).toBeHidden();
      await shot(page, `message-search-page-${vp.name}.png`);
      // Words nowhere: no row, no match, the line.
      await search.fill('zqxj-nowhere');
      await expect(matches).toHaveCount(0, { timeout: 10_000 });
      await expect(none).toBeVisible();
      // A match switches through its link, and shuts the list.
      await search.fill('came back');
      await expect(matches).toHaveCount(1, { timeout: 10_000 });
      const unrelated = (await matches.getAttribute('data-chief-message-match'))!;
      await tap(matches);
      await page.waitForURL((u) => sessionOf(u.toString()) === unrelated);
      await expect(tab).toBeHidden();
      await expect(trigger(page, 'page')).toHaveAccessibleName(/^Session: unrelated\b/);

      // The panel: the same search, and a match switches the panel's chat, in the grid.
      await page.goto('/tasks');
      await openPanel(page);
      const grid = page.url();
      const ptab = sessionsTab(page, 'panel');
      await openSessions(ptab, vp.use.hasTouch);
      const psearch = ptab.getByRole('searchbox', { name: 'Search sessions' });
      await psearch.fill('first words');
      const pmatch = ptab.locator('[data-chief-message-match]');
      await expect(pmatch).toHaveCount(1, { timeout: 10_000 });
      await expect(pmatch).toContainText('Kestrel notes');
      const kestrel = (await pmatch.getAttribute('data-chief-message-match'))!;
      await shot(page, `message-search-panel-${vp.name}.png`);
      await tap(pmatch);
      await expect(panelOn(page)).toHaveAttribute('data-chief-active-session', kestrel);
      await expect(ptab).toBeHidden();
      expect(page.url(), 'the grid stays').toBe(grid);
    });
  });
}

// 🔴 AN INVARIANT GUARD, NOT REGRESSION COVERAGE: TWO SHEETS ON ONE DOCUMENT
// EACH OPEN THEIR OWN. No page muster serves holds the page's sheet and the
// panel's together today (the chief page and the mirrored view are their own
// documents; the panel is the home shell's), so no served path has hit this.
// It pins the opener-scoped (aria-controls) lookup so a future document holding
// both works, by building that document on purpose: the chief page, with the
// panel's body — its sheet and its title bar's icon — fetched and put beside
// it. Each icon opens its own sheet, the other stays shut, and the page's
// "Your messages" is still built into the page's sheet.
// ONLY THE ANSWER TO THE WORDS IN THE BOX COUNTS. While the message search is
// asked (the debounce, the round trip — held here by the test), the previous
// query's matches are hidden and "No sessions match" waits; and a failed
// search's own sentence is never joined by "No sessions match". The route is
// fulfilled by the test for the held and the failed queries, so the timing is
// the test's, not the network's.
test.describe('the message search\'s answers', () => {
  test.use({ viewport: { width: 1280, height: 800 } });
  test('a stale answer counts for nothing, and a failure is not "No sessions match"', async ({ page }) => {
    for (const n of made.splice(0)) mkchat(n, null);
    const name = `e2e-msgstale-chief-${Date.now().toString(36)}-${++seq}`;
    mkchat(name, null);
    mkchat(name, [
      { title: 'the primary', hoursAgo: 5, messages: [{ role: 'user', content: 'hello' }] },
      { title: 'unrelated', hoursAgo: 1, messages: [{ role: 'user', content: 'the kestrel came back at dawn' }] },
    ], { MUSTER_E2E_DISPLAY_NAME: 'chief', MUSTER_E2E_THREADS: '1' });
    made.push(name);
    let release: () => void = () => {};
    const held = new Promise<void>((r) => { release = r; });
    await page.route('**/ui/chief/threads/search**', async (route) => {
      const q = new URL(route.request().url()).searchParams.get('q') || '';
      if (q === 'zqxj held') {
        await held;
        return route.fulfill({ status: 200, contentType: 'text/html', body: '' });
      }
      if (q === 'zqxj broken') {
        return route.fulfill({ status: 200, contentType: 'text/html',
          body: '<p data-chief-message-matches-state="error" role="status">Could not search the messages just now — this is not an empty result. Try again.</p>' });
      }
      return route.continue();
    });
    await onPage(page, `/agents/${name}`);
    const tab = sessionsTab(page, 'page');
    await openSessions(tab);
    const search = tab.getByRole('searchbox', { name: 'Search sessions' });
    const matches = tab.locator('[data-chief-message-match]');
    const none = tab.getByText('No sessions match');
    await search.fill('came back');
    await expect(matches).toHaveCount(1, { timeout: 10_000 });
    await expect(matches).toBeVisible();
    // A new query, its answer held: the old match is not shown or counted,
    // and the line waits.
    await search.fill('zqxj held');
    await page.waitForTimeout(800);
    await expect(matches, 'the previous query\'s match is not shown').toBeHidden();
    await expect(none, '"No sessions match" waits for the answer').toBeHidden();
    release();
    await expect(none, 'answered with nothing: the line').toBeVisible({ timeout: 10_000 });
    // A failed search says so, and only that.
    await search.fill('zqxj broken');
    await expect(tab.locator('[data-chief-message-matches-state="error"]')).toBeVisible({ timeout: 10_000 });
    await expect(none, 'no "No sessions match" beside the failure').toBeHidden();
  });
});

// 🔴 SHUTTING THE PANEL SHUTS ITS SHEET AND ITS SESSIONS DROPDOWN. The panel's
// sheet left open inside a panel shut by its toggle (or ✕) was still "open" to
// the sheet's keyboard handling: Tab was trapped into the now-inert panel
// (focus stuck) and the first Escape was taken. Shut with the sheet open, the
// page's Tab moves the focus out, and Escape is nobody's; shut with the
// dropdown open, Escape is nobody's either, and the dropdown is shut.
test.describe('the panel shut with its sheet open', () => {
  test.use({ viewport: { width: 1280, height: 800 } });
  test('Tab and Escape are the page\'s again', async ({ page }) => {
    await makeChief(page);
    await page.goto('/tasks');
    await openPanel(page);
    await icon(page, 'panel').click();
    await expect(sheet(page, 'panel')).toBeVisible();
    await closePanel(page);
    await page.evaluate(() => {
      window.addEventListener('keydown', (e) => { if (e.key === 'Escape') (window as any).__esc = e; }, true);
      (document.activeElement as HTMLElement | null)?.blur();
    });
    await page.keyboard.press('Tab');
    const at = await page.evaluate(() => {
      const a = document.activeElement;
      return { body: !a || a === document.body, inPanel: !!a?.closest('#chief-panel') };
    });
    expect(at.body, 'Tab moved the focus').toBe(false);
    expect(at.inPanel, 'Tab moved the focus outside the shut panel').toBe(false);
    await page.keyboard.press('Escape');
    expect(await page.evaluate(() => (window as any).__esc?.defaultPrevented), 'Escape was not taken').toBe(false);
    await expect(sheet(page, 'panel'), 'the shut panel\'s sheet is shut too').toBeHidden();
    // The dropdown, the same way.
    await openPanel(page);
    await trigger(page, 'panel').click();
    await expect(sessionsTab(page, 'panel')).toBeVisible();
    await closePanel(page);
    await page.evaluate(() => { (window as any).__esc = null; });
    await page.keyboard.press('Escape');
    expect(await page.evaluate(() => (window as any).__esc?.defaultPrevented), 'Escape was not taken by the shut panel\'s dropdown').toBe(false);
    await expect(picker(page, 'panel'), 'the shut panel\'s dropdown is shut too').not.toHaveAttribute('open', '');
  });
});

test.describe('two sheets (invariant guard)', () => {
  test.use({ viewport: { width: 1280, height: 800 } });
  test('invariant: the page\'s sheet and the panel\'s, on one document, each open their own', async ({ page }) => {
  const c = await makeChief(page);
  await onPage(page, `/agents/${c.name}?session=${c.alpha}`);
  await page.evaluate(async () => {
    const html = await (await fetch('/ui/chief/panel')).text();
    const box = document.createElement('div');
    box.id = 'e2e-panel-copy';
    box.style.cssText = 'position:fixed;left:0;top:0;width:420px;height:700px;display:flex;flex-direction:column;z-index:60';
    box.innerHTML = html;
    document.body.appendChild(box);
  });
  const pageSheet = sheet(page, 'page');
  const panelSheet = sheet(page, 'panel');
  await expect(panelSheet).toHaveCount(1);
  await page.locator('#chief-panel-index-open').click();
  await expect(panelSheet).toBeVisible();
  await expect(pageSheet, 'the panel\'s icon opens the panel\'s sheet only').toBeHidden();
  await page.keyboard.press('Escape');
  await expect(panelSheet).toBeHidden();
  await page.evaluate(() => document.getElementById('e2e-panel-copy')!.style.setProperty('z-index', '0'));
  await page.locator('header #chat-index-open').click();
  await expect(pageSheet).toBeVisible();
  await expect(panelSheet, 'the page\'s icon opens the page\'s sheet only').toBeHidden();
  await pageSheet.locator('[role="tab"][data-tab="messages"]').click();
  await expect(pageSheet.locator('#chat-index-list > li').first(), 'the page\'s messages are built into the page\'s sheet').toBeVisible();
  await page.keyboard.press('Escape');
  await expect(pageSheet).toBeHidden();
  // The two sessions dropdowns, each its own.
  const pagePicker = picker(page, 'page');
  const panelPicker = picker(page, 'panel');
  await page.evaluate(() => document.getElementById('e2e-panel-copy')!.style.setProperty('z-index', '60'));
  await trigger(page, 'panel').click();
  await expect(trigger(page, 'panel')).toHaveAttribute('aria-expanded', 'true');
  await expect(pagePicker, 'the panel\'s trigger opens the panel\'s dropdown only').not.toHaveAttribute('open', '');
  await page.keyboard.press('Escape');
  await expect(panelPicker).not.toHaveAttribute('open', '');
  await expect(trigger(page, 'panel')).toBeFocused();
  // The copy covers the page's bar: take it off the screen (its dropdown stays in the document).
  await page.evaluate(() => document.getElementById('e2e-panel-copy')!.style.setProperty('display', 'none'));
  await trigger(page, 'page').click();
  await expect(trigger(page, 'page')).toHaveAttribute('aria-expanded', 'true');
  await expect(panelPicker, 'the page\'s trigger opens the page\'s dropdown only').not.toHaveAttribute('open', '');
  });
});
