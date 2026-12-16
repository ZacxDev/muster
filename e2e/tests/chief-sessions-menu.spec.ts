import { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { mkchat } from '../lib/mirrorhost';
import { openSessions, sessionsTab, trigger } from '../lib/chief-sessions';

// THE CHIEF'S SESSIONS DROPDOWN, EVERY ROW'S ⋯ (docs/chief.md "Primary and
// side chats"; internal/ui chief_chats.go chiefChipMenu), the owner's three
// asks from a UX walkthrough, at a phone (390x844, touch) and a desktop
// (1280x800):
//
//   1. Rename in the ⋯: the row itself becomes a text box holding the chat's
//      title; Enter or Save names it (the list and, on that chat, the bar say
//      the new name), Escape puts the row back. A chat that is NOT open is
//      renamed without leaving the one you are on.
//   2. A ⋯ on every row: a chat that is not open is archived from its own ⋯,
//      and you stay on the chat you were on. (Before: open it, then its ⋯.)
//   3. Fresh primary confirms INSIDE the menu (no native confirm()): Cancel
//      posts nothing; Start fresh primary is what posts.
//   4. Every row's menu is fully on screen, on top, and beside its ⋯ — on a
//      list long enough that the lowest rows' menus must open ABOVE their ⋯.
//
// 🔴 RED AT origin/main: only the open row had a ⋯ (1, 2, 4 find no ⋯ on
// another row), no menu had Rename (1), and Fresh primary asked a native
// confirm (3).
//
// The chief is an agent of this spec's own (display name "chief", e2e/mkchat's
// threads mode, the primary elected as the oldest), made per test and removed
// afterwards: "the chief" is the lowest-id agent carrying the display name, so
// one chief at a time.

const sessionOf = (u: string) => new URL(u).searchParams.get('session');

let seq = 0;
const made: string[] = [];
test.afterAll(() => {
  for (const n of made) mkchat(n, null);
});

type Chief = { name: string; agentID: string; ids: Record<string, string> };

// makeChief creates the chief with the primary, "side alpha", "side beta" and
// `extra` more side chats ("side 1".."side N", older than alpha), and reads
// the chats' ids and the chief's agent id off its page.
async function makeChief(page: Page, extra = 0): Promise<Chief> {
  for (const n of made.splice(0)) mkchat(n, null);
  const name = `e2e-menu-chief-${Date.now().toString(36)}-${++seq}`;
  mkchat(name, null);
  const msg = (tag: string) => [{ role: 'user', content: `${tag} says hello` }, { role: 'assistant', content: `${tag} answers` }];
  const threads = [
    { title: 'the primary', hoursAgo: 80, messages: msg('primary') },
    { title: 'side alpha', hoursAgo: 2, messages: msg('alpha') },
    { title: 'side beta', hoursAgo: 1, messages: msg('beta') },
  ];
  for (let i = 1; i <= extra; i++) threads.push({ title: `side ${i}`, hoursAgo: 10 + i, messages: msg(`side ${i}`) });
  mkchat(name, threads, { MUSTER_E2E_DISPLAY_NAME: 'chief', MUSTER_E2E_THREADS: '1' });
  made.push(name);
  const html = await (await page.request.get('/agents/' + name)).text();
  const ids: Record<string, string> = {};
  for (const m of html.matchAll(/data-chief-chat-row="(\d+)" title="([^"]*)"/g)) ids[m[2]] = m[1];
  for (const t of threads) expect(ids[t.title], `the sessions dropdown names "${t.title}"`).toBeTruthy();
  const agentID = /\/agents\/(\d+)\/sessions\/side/.exec(html)?.[1] ?? '';
  expect(agentID, "the page names the chief's side chat route").not.toBe('');
  return { name, agentID, ids };
}

async function onPage(page: Page, path: string) {
  await page.goto(path);
  await expect(page.locator('#chat-form')).toBeVisible();
}

const rowOf = (page: Page, sid: string) => sessionsTab(page, 'page').locator(`[data-chief-chip="${sid}"]`);
const dotsOf = (page: Page, sid: string) => rowOf(page, sid).locator(':scope > button[aria-haspopup="menu"]');
const menuOf = (page: Page, sid: string) => page.locator(`#chief-chat-menu-${sid}`);

// menuReport is what is wrong with chat sid's open ⋯ menu, [] when nothing:
// open and painted; its box inside the viewport; every control of it (items,
// buttons, a field) hit-tests to itself at its centre — so nothing clips or
// covers it; and beside its ⋯ (right edges aligned, or clamped at the edge,
// just below or just above it). Read in the page, polled by the caller:
// placement runs in the browser's rendering steps.
async function menuReport(page: Page, sid: string): Promise<string[]> {
  return page.evaluate((sid) => {
    const m = document.getElementById('chief-chat-menu-' + sid);
    const t = document.querySelector(`[popovertarget="chief-chat-menu-${sid}"]`);
    if (!m || !t) return ['no menu or no ⋯'];
    if (!m.matches(':popover-open')) return ['closed'];
    if (getComputedStyle(m).visibility !== 'visible') return ['not painted yet'];
    const out: string[] = [];
    const vw = document.documentElement.clientWidth, vh = window.innerHeight;
    const r = m.getBoundingClientRect();
    const box = (b: DOMRect) => `${Math.round(b.left)},${Math.round(b.top)},${Math.round(b.right)},${Math.round(b.bottom)}`;
    if (r.left < 0 || r.top < 0 || r.right > vw || r.bottom > vh) out.push(`menu ${box(r)} leaves the ${vw}x${vh} viewport`);
    let n = 0;
    for (const el of Array.from(m.querySelectorAll('[role="menuitem"], button, input')) as HTMLElement[]) {
      // Only what is drawn: a closed <details>' content still has a box in
      // Chromium (content-visibility), so a box alone is not "drawn".
      if (!el.checkVisibility()) continue;
      const b = el.getBoundingClientRect();
      if (b.width === 0 || b.height === 0) continue;
      n++;
      const hit = document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2);
      if (!hit || !(hit === el || el.contains(hit))) out.push(`"${(el.textContent || '').trim()}" ${box(b)} is covered by ${hit ? hit.tagName.toLowerCase() : 'nothing'}`);
    }
    if (n === 0) out.push('no control of the menu is drawn');
    const tr = t.getBoundingClientRect();
    const aligned = Math.abs(r.right - tr.right) <= 1 || r.left <= 8.5 || r.right >= vw - 8.5;
    const adjacent = Math.abs(r.top - tr.bottom) <= 8 || Math.abs(tr.top - r.bottom) <= 8;
    if (!aligned || !adjacent) out.push(`menu ${box(r)} is not beside its ⋯ ${box(tr)}`);
    return out;
  }, sid);
}

// placementOf is 'below' or 'above' its ⋯ (an open, placed menu).
async function placementOf(page: Page, sid: string): Promise<string> {
  return page.evaluate((sid) => {
    const m = document.getElementById('chief-chat-menu-' + sid)!.getBoundingClientRect();
    const t = document.querySelector(`[popovertarget="chief-chat-menu-${sid}"]`)!.getBoundingClientRect();
    return m.top >= t.bottom - 1 ? 'below' : m.bottom <= t.top + 1 ? 'above' : 'over';
  }, sid);
}

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`on a ${vp.name}`, () => {
    test.use(vp.use);

    test('rename a chat from its row: the list and the bar say the new name; Escape puts the row back', async ({ page }) => {
      test.setTimeout(90_000);
      let taps = 0;
      const tap = (l: Locator) => { taps++; return vp.use.hasTouch ? l.tap() : l.click(); };
      const c = await makeChief(page);
      const alpha = c.ids['side alpha'], beta = c.ids['side beta'];
      await onPage(page, `/agents/${c.name}?session=${alpha}`);
      const tab = sessionsTab(page, 'page');
      const tr = trigger(page, 'page');
      await expect(tr).toHaveAccessibleName(/^Session: side alpha\b/);

      // The chat on screen: dropdown → its ⋯ → Rename → type → Enter.
      taps = 0;
      await tap(tr);
      await expect(tab).toBeVisible();
      await tap(dotsOf(page, alpha));
      await expect(menuOf(page, alpha)).toBeVisible();
      await tap(menuOf(page, alpha).getByRole('menuitem', { name: 'Rename' }));
      await expect(menuOf(page, alpha), 'Rename closes the menu').toBeHidden();
      const box = rowOf(page, alpha).getByRole('textbox', { name: 'Session name' });
      await expect(box, 'the row is a text box').toBeVisible();
      await expect(box).toHaveValue('side alpha');
      await expect(box).toBeFocused();
      await expect(rowOf(page, alpha).locator('[data-chief-chat-row]'), 'the row\'s link steps aside').toBeHidden();
      await box.fill('Release notes');
      const reloaded = page.waitForEvent('load');
      await page.keyboard.press('Enter');
      await reloaded;
      expect(taps, 'renaming the open chat: 3 taps, then the name and Enter').toBe(3);
      expect(sessionOf(page.url()), 'still on the chat').toBe(alpha);
      await expect(tr, 'the bar says the new name').toHaveAccessibleName(/^Session: Release notes\b/);
      await expect(tab, 'the list is open again on the answer').toBeVisible();
      await expect(rowOf(page, alpha).locator('[data-chief-chat-row]')).toHaveText('Release notes');
      await expect(rowOf(page, alpha).locator('[data-chief-chat-row]')).toHaveAttribute('title', 'Release notes');

      // Another chat, NOT open, by its Save: the page stays on alpha.
      await tap(dotsOf(page, beta));
      await tap(menuOf(page, beta).getByRole('menuitem', { name: 'Rename' }));
      const bbox = rowOf(page, beta).getByRole('textbox', { name: 'Session name' });
      await expect(bbox).toHaveValue('side beta');
      await bbox.fill('Ship list');
      const again = page.waitForEvent('load');
      await tap(rowOf(page, beta).getByRole('button', { name: 'Save' }));
      await again;
      expect(sessionOf(page.url()), 'renaming another chat does not switch to it').toBe(alpha);
      await expect(rowOf(page, beta).locator('[data-chief-chat-row]')).toHaveText('Ship list');
      await expect(tr, 'the bar still names the chat on screen').toHaveAccessibleName(/^Session: Release notes\b/);

      // Escape cancels: the row is back, nothing is posted, the list stays.
      let posted = 0;
      const onRequest = (r: { method(): string; url(): string }) => { if (r.method() === 'POST' && r.url().includes('/rename')) posted++; };
      page.on('request', onRequest);
      await openSessions(tab, vp.use.hasTouch);
      await tap(dotsOf(page, beta));
      await tap(menuOf(page, beta).getByRole('menuitem', { name: 'Rename' }));
      await expect(bbox).toBeFocused();
      await bbox.fill('never saved');
      await page.keyboard.press('Escape');
      await expect(bbox).toBeHidden();
      await expect(rowOf(page, beta).locator('[data-chief-chat-row]')).toBeVisible();
      await expect(rowOf(page, beta).locator('[data-chief-chat-row]')).toHaveText('Ship list');
      await expect(dotsOf(page, beta), 'the focus is back on the row\'s ⋯').toBeFocused();
      await expect(tab, 'Escape in the box leaves the list open').toBeVisible();
      // …and Cancel does the same.
      await tap(dotsOf(page, beta));
      await tap(menuOf(page, beta).getByRole('menuitem', { name: 'Rename' }));
      await bbox.fill('never saved either');
      await tap(rowOf(page, beta).getByRole('button', { name: 'Cancel' }));
      await expect(bbox).toBeHidden();
      await expect(rowOf(page, beta).locator('[data-chief-chat-row]')).toHaveText('Ship list');
      await page.waitForTimeout(300);
      expect(posted, 'Escape and Cancel post nothing').toBe(0);
      page.off('request', onRequest);
      expect(sessionOf(page.url())).toBe(alpha);
    });

    test('archive a chat that is not open, from its own ⋯, staying on the chat you are on', async ({ page }) => {
      test.setTimeout(90_000);
      let taps = 0;
      const tap = (l: Locator) => { taps++; return vp.use.hasTouch ? l.tap() : l.click(); };
      const c = await makeChief(page);
      const primary = c.ids['the primary'], beta = c.ids['side beta'];
      await onPage(page, `/agents/${c.name}?session=${primary}`);
      const tab = sessionsTab(page, 'page');
      taps = 0;
      await tap(trigger(page, 'page'));
      await expect(tab).toBeVisible();
      await expect(dotsOf(page, beta), 'a row that is not open has its own ⋯').toHaveCount(1);
      await tap(dotsOf(page, beta));
      const reloaded = page.waitForEvent('load');
      await tap(menuOf(page, beta).getByRole('menuitem', { name: 'Archive' }));
      await reloaded;
      expect(taps, 'archiving another chat: 3 taps (was 5: open it, reopen the list, ⋯, Archive)').toBe(3);
      expect(sessionOf(page.url()), 'still on the primary').toBe(primary);
      await expect(tab, 'the list is open again').toBeVisible();
      await expect(rowOf(page, beta)).toHaveAttribute('data-chief-chip-kind', 'archived');
      await expect(rowOf(page, beta)).toBeHidden();
      await expect(tab.locator('button[data-chief-archived]')).toHaveText('Archived (1)');
      await expect(trigger(page, 'page')).toHaveAccessibleName(/^Session: Primary\b/);

      // And back, from the archived row's own ⋯, still on the primary.
      await tap(tab.locator('button[data-chief-archived]'));
      await expect(rowOf(page, beta)).toBeVisible();
      await tap(dotsOf(page, beta));
      const back = page.waitForEvent('load');
      await tap(menuOf(page, beta).getByRole('menuitem', { name: 'Unarchive' }));
      await back;
      expect(sessionOf(page.url()), 'unarchiving another chat does not switch to it').toBe(primary);
      await expect(rowOf(page, beta)).toHaveAttribute('data-chief-chip-kind', 'side');
    });

    test('Fresh primary confirms inside its menu: Cancel does nothing, Start fresh primary is what posts', async ({ page }) => {
      test.setTimeout(90_000);
      const tap = (l: Locator) => (vp.use.hasTouch ? l.tap() : l.click());
      const c = await makeChief(page);
      const primary = c.ids['the primary'], alpha = c.ids['side alpha'];
      const dialogs: string[] = [];
      page.on('dialog', (d) => { dialogs.push(d.type()); void d.dismiss(); });
      // The fresh-primary route is answered here, never by the server: this
      // spec asserts what the UI SENDS (a real fresh primary needs a runtime
      // that answers its handover).
      let posted = 0;
      await page.route('**/sessions/fresh-primary**', (route) => {
        if (route.request().method() === 'POST') posted++;
        return route.fulfill({ status: 409, body: 'held by the spec' });
      });
      for (const on of [primary, alpha]) {
        await onPage(page, `/agents/${c.name}?session=${on}`);
        const here = page.url();
        await openSessions(sessionsTab(page, 'page'), vp.use.hasTouch);
        await tap(dotsOf(page, primary));
        const menu = menuOf(page, primary);
        const item = menu.getByRole('menuitem', { name: 'Fresh primary' });
        const go = menu.getByRole('button', { name: 'Start fresh primary' });
        await expect(item).toBeVisible();
        await expect(go, 'the confirm is a second step').toBeHidden();
        await tap(item);
        await expect(go).toBeVisible();
        await expect(menu).toContainText('Start a fresh primary chat? This one is archived (its history is kept)');
        await expect.poll(() => menuReport(page, primary), { timeout: 3000, message: 'the grown menu is fully on screen' }).toEqual([]);
        await tap(menu.getByRole('button', { name: 'Cancel' }));
        await expect(go).toBeHidden();
        await expect(menu, 'Cancel leaves the menu open').toBeVisible();
        await page.waitForTimeout(300);
        expect(posted, 'Fresh primary and Cancel post nothing').toBe(0);
        expect(page.url()).toBe(here);
        // POSITIVE CONTROL: the second step's button is what posts.
        await tap(item);
        // It takes a press a moment after it opens (no double tap sends).
        await expect(go).toHaveAttribute('data-chief-confirm-ready', '');
        await tap(go);
        await expect.poll(() => posted, { message: 'Start fresh primary posts' }).toBe(1);
        posted = 0;
        expect(dialogs, 'no native dialog').toEqual([]);
      }
    });

    test('every row\'s menu is fully on screen, on top and beside its ⋯, a 44px target', async ({ page }) => {
      test.setTimeout(150_000);
      const tap = (l: Locator) => (vp.use.hasTouch ? l.tap() : l.click());
      const c = await makeChief(page, 9);
      // One archived chat, so its row's menu is checked too.
      const gone = c.ids['side 9'];
      const alpha = c.ids['side alpha'];
      await onPage(page, `/agents/${c.name}?session=${alpha}`);
      const r = await page.request.post(`/agents/${c.agentID}/sessions/${gone}/archive`, { headers: { Origin: new URL(page.url()).origin }, maxRedirects: 0 });
      expect(r.status(), 'archived').toBeLessThan(400);
      await onPage(page, `/agents/${c.name}?session=${alpha}`);
      const tab = sessionsTab(page, 'page');
      await openSessions(tab, vp.use.hasTouch);
      await tap(tab.locator('button[data-chief-archived]'));
      const order = await tab.locator('[data-chief-chip]').evaluateAll((els) => els.map((e) => e.getAttribute('data-chief-chip')!));
      expect(order.length, 'every chat is a row').toBe(Object.keys(c.ids).length);
      const sides: Record<string, number> = { below: 0, above: 0 };
      for (const sid of order) {
        const dots = dotsOf(page, sid);
        await expect(dots, `row ${sid} has a ⋯`).toHaveCount(1);
        await dots.scrollIntoViewIfNeeded();
        await expect.poll(async () => {
          const b = await dots.boundingBox();
          return b ? [Math.round(b.width), Math.round(b.height)] : null;
        }, { message: `row ${sid}'s ⋯ is a 44px target` }).toEqual([44, 44]);
        await tap(dots);
        await expect.poll(() => menuReport(page, sid), { timeout: 3000, message: `row ${sid}'s menu` }).toEqual([]);
        sides[await placementOf(page, sid)]++;
        await page.keyboard.press('Escape');
        await expect(menuOf(page, sid)).toBeHidden();
      }
      // POSITIVE CONTROL of the placement rule: the list is long enough that
      // a low row's menu had to open ABOVE its ⋯, and a high one's below.
      expect(sides.below, 'some menu opened below its ⋯').toBeGreaterThan(0);
      if (vp.name === 'phone') expect(sides.above, 'some menu opened above its ⋯').toBeGreaterThan(0);
      // NEGATIVE CONTROL of menuReport: a menu shifted off the right edge is
      // reported. Shifted by a transform, which the placement never writes
      // and which changes no layout size (no ResizeObserver), so nothing puts
      // it back before the read (moving its `left` raced the placement in CI).
      await tap(dotsOf(page, alpha));
      await expect.poll(() => menuReport(page, alpha), { timeout: 3000 }).toEqual([]);
      await page.evaluate((sid) => {
        const m = document.getElementById('chief-chat-menu-' + sid)!;
        m.style.transform = `translateX(${document.documentElement.clientWidth}px)`;
      }, alpha);
      const broken = await menuReport(page, alpha);
      expect(broken.some((p) => p.includes('leaves the')), `the report sees a menu off the edge: ${JSON.stringify(broken)}`).toBe(true);
      await page.keyboard.press('Escape');
      // The page does not scroll sideways with every row's ⋯.
      const [sw, cw] = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
      expect(sw).toBeLessThanOrEqual(cw);
    });
  });
}
