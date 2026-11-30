import { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { chatSearchPort } from '../lib/env';
import { cc, entryMatches, mirroredEntries, MirrorRig, mkchat } from '../lib/mirrorhost';
import { headerMenu, headerMenuTrigger, openChatSearch } from '../lib/agent-menu';

// SEARCH THIS CHAT (internal/ui chat_search.go), on the operator's click path:
// the header's ⋯, its "Search this chat" entry, then typing — on a mirrored
// session's Rendered view (a REAL muster-server and a REAL muster-mirror built
// with `-tags e2emirror`, whose Claude Code transcript this spec writes) and on
// a claude-code agent's page (an agent of this spec's own, e2e/mkchat). The
// matcher itself (folding, gaps, typos, ranking) is unit-tested in node
// (e2e/chat-search.test.mjs); this spec pins what the page does with it:
//
//   jump      the count says "1 of N" for the NEWEST match, that bubble is
//             marked current and scrolled into the log's view, and the
//             current highlight's range starts inside it; ↑ / Enter step to
//             OLDER bubbles, ↓ / Shift+Enter newer, with no wrap;
//   close     Escape clears both highlights and the mark, empties the input,
//             hides the bar and gives focus back to the ⋯;
//   earlier   a prompt the host's index names but the page never loaded is
//             listed under the bar, marked "earlier — not loaded";
//   clamp     a clamped bubble whose match is in its hidden part is opened;
//   layout    at 390×844 the header row (the ⋯ holding the tools it used to)
//             does not overflow, the title keeps room, every control is 44px;
//   agent     the same on an agent's #chat-log, which has no host index: the
//             bar says only the page is searched.
//
// Folding is exercised on the page too: the query "cafe" matches "Café" and
// "CAFE", and "creme brulee" matches "Crème Brûlée". Every value is invented
// fixture data.
//
// 🔴 THE VIEWPORT IS SET HERE, not inherited: a phone with touch, so every
// menu press is a real tap and the layout case measures the narrow row.
test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

// decimalHost: the host's name (drawn in the header) carries no letter a query
// here types.
const rig = new MirrorRig(
  chatSearchPort,
  'e2e-find',
  {
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-find-alpha',
  },
  { decimalHost: true },
);
const AGENT = `e2e-find-cc-${Date.now().toString(36)}`;

test.beforeAll(async () => {
  test.setTimeout(180_000);
  await rig.start();
  // A dispatched claude-code agent: its page draws the folded one-row header.
  mkchat(
    AGENT,
    [
      { role: 'user', content: 'Add a crème brûlée to the order for the offsite.' },
      { role: 'assistant', content: 'Added the Crème Brûlée; the order is ready to send.' },
      { role: 'user', content: 'Thanks, send it.' },
      { role: 'assistant', content: 'Sent.' },
    ],
    { MUSTER_E2E_KIND: 'claude-code', MUSTER_E2E_CC_ACCOUNT: 'alpha' },
  );
});

test.afterEach(async () => {
  await rig.stopHost();
});

test.afterAll(async () => {
  try {
    mkchat(AGENT, null);
  } finally {
    await rig.stop();
  }
});

// openView (re)starts the host with session main writing transcript and opens
// its Rendered view, waiting for THIS host process's connection (mirror-chat's
// openView says why a listed entry alone is not readiness).
async function openView(page: Page, transcript: string, extra: NodeJS.ProcessEnv = {}): Promise<void> {
  await rig.startHost({ ...extra, MUSTER_MIRROR_E2E_SESSIONS: 'main', MUSTER_MIRROR_E2E_CLAUDE: 'main=' + transcript });
  await rig.login(page);
  await expect
    .poll(
      async () => {
        if (!rig.log.includes('muster-mirror: connected to ')) return 'muster-mirror not connected yet';
        const rows = mirroredEntries(await (await page.request.get(rig.origin + '/ui/nav/agents')).text()).filter((e) => entryMatches(e.markup, 'data-mirror-claude'));
        if (!rows.length) return 'main not reported as a Claude pane';
        if (rows.some((e) => e.state === 'offline')) return 'the host is listed offline';
        return 'ready';
      },
      { message: `this test's muster-mirror connected, main online as a Claude pane (muster-mirror log:\n${rig.log})`, timeout: 20_000 },
    )
    .toBe('ready');
  await page.goto(rig.origin + rig.viewPath('main'));
  expect(new URL(page.url()).pathname, 'the rendered view opened, not the terminal').toBe('/mirror/view');
  await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 15_000 });
}

async function openAgent(page: Page): Promise<void> {
  await rig.login(page);
  await page.goto(rig.origin + '/agents/' + AGENT);
  await expect(page.locator('header[data-folded-header]')).toBeVisible();
  await expect(page.locator('#chat-form')).toBeVisible();
}

const part = (bar: Locator, name: string) => bar.locator(`[data-chat-search-part="${name}"]`);

// current is what the page shows of the current match, read in one go: the
// marked bubble(s), its index among the log's bubbles, the two highlights'
// sizes, whether the current range starts inside the marked bubble and its
// text, and whether the range and the bubble are inside the log's box.
type Current = { marked: number; index: number; ranges: number; others: number; inBubble: boolean; text: string; rangeInView: boolean; bubbleInView: boolean };
const current = (page: Page, logSel: string): Promise<Current> =>
  page.evaluate((sel) => {
    const log = document.querySelector(sel)!;
    const bubbles = Array.from(log.querySelectorAll('[data-bubble]'));
    const marked = Array.from(document.querySelectorAll('[data-chat-search-current]'));
    const reg = (CSS as unknown as { highlights?: Map<string, Iterable<Range> & { size: number }> }).highlights;
    const cur = reg?.get('chat-search-current');
    const all = reg?.get('chat-search');
    const r = cur ? Array.from(cur)[0] : undefined;
    const lr = log.getBoundingClientRect();
    const inside = (b: DOMRect) => b.height > 0 && b.top >= lr.top - 1 && b.bottom <= lr.bottom + 1;
    return {
      marked: marked.length,
      index: marked[0] ? bubbles.indexOf(marked[0]) : -1,
      ranges: cur ? cur.size : 0,
      others: all ? all.size : 0,
      inBubble: !!(r && marked[0] && marked[0].contains(r.startContainer)),
      text: r ? r.toString() : '',
      rangeInView: !!r && inside(r.getBoundingClientRect()),
      bubbleInView: !!marked[0] && inside(marked[0].getBoundingClientRect()),
    };
  }, logSel);

const highlightsGone = (page: Page) =>
  page.evaluate(() => {
    const reg = (CSS as unknown as { highlights: Map<string, unknown> }).highlights;
    return { all: reg.has('chat-search'), current: reg.has('chat-search-current') };
  });

// A filler reply long enough to take a few lines on a phone, carrying no
// letter run any query here types.
const filler = (i: number) => cc.prompt(`Filler question ${i}: is the weekly report unchanged?`) + cc.reply(`Filler note ${i}: the weekly report is unchanged.\n\nNothing to do this week.\n\nChecked again later.`);
const fillers = (from: number, n: number) => Array.from({ length: n }, (_, i) => filler(from + i)).join('');

// THE THREE MATCHES of "cafe", oldest first, each in its own bubble, the case
// and accent of each pairwise distinct — so the current range's text names
// WHICH bubble it is in: an assistant's "Café", the reader's "cafe", an
// assistant's "CAFE". Fillers between and after them, so the newest is out of
// the log's view when the page opens at its bottom.
const OLDEST = 'The Café on Main has room for twelve.';
const MIDDLE = 'Book the cafe for Friday, please.';
const NEWEST = 'Yes: the CAFE confirmed by email.';
const MATCHES = 3;
const searchTranscript = () =>
  cc.prompt('Where should the team lunch be?') +
  cc.reply(OLDEST) +
  fillers(1, 8) +
  cc.prompt(MIDDLE) +
  cc.reply('Booked for Friday.') +
  fillers(20, 8) +
  cc.prompt('Did they confirm?') +
  cc.reply(NEWEST) +
  fillers(40, 10);

test('Rendered view: ⋯ → Search jumps to the newest match, ↑ / Enter step older, Shift+Enter newer, Escape clears it all and returns focus to the ⋯', async ({ page }) => {
  await openView(page, rig.transcript(searchTranscript(), 'find'));
  const log = page.locator('#mv-log');
  // 1 + 1 + 8×2 + 1 + 1 + 8×2 + 1 + 1 + 10×2 bubbles.
  await expect(log.locator('[data-bubble]')).toHaveCount(58);
  const bar = page.locator('#chat-search');
  await expect(bar).toBeHidden();
  const newest = log.locator('[data-bubble]', { hasText: NEWEST });
  const middle = log.locator('[data-bubble]', { hasText: MIDDLE });
  const oldest = log.locator('[data-bubble]', { hasText: OLDEST });
  await expect(newest).toHaveCount(1);
  // CONTROL: the newest match starts out of the log's view (the jump is what
  // brings it in).
  expect(await newest.evaluate((b) => {
    const l = document.getElementById('mv-log')!.getBoundingClientRect(), r = b.getBoundingClientRect();
    return r.bottom > l.top && r.top < l.bottom;
  }), 'the newest match starts out of view').toBe(false);

  await openChatSearch(page, 'tap');
  await expect(headerMenu(page), 'the pick shut the menu').toBeHidden();
  const input = part(bar, 'input');
  await expect(input).toBeFocused();
  await expect(page.locator('#chat-search-open')).toHaveAttribute('aria-expanded', 'true');
  await input.fill('cafe');
  // Debounced 200 ms, then the jump: well inside the default timeout.
  await expect(part(bar, 'count')).toHaveText(`1 of ${MATCHES}`, { timeout: 5_000 });
  await expect(newest).toHaveAttribute('data-chat-search-current', '');
  await expect.poll(() => current(page, '#mv-log'), { message: 'the newest match is current, highlighted and in view' }).toMatchObject({
    marked: 1, ranges: 1, others: MATCHES - 1, inBubble: true, text: 'CAFE', rangeInView: true, bubbleInView: true,
  });
  const first = await current(page, '#mv-log');
  await expect(part(bar, 'newer'), 'no newer match than the newest').toBeDisabled();
  await expect(part(bar, 'older')).toBeEnabled();
  // An index exists on a Rendered view: the "only this page" line is not shown.
  await expect(part(bar, 'page-only')).toBeHidden();

  // ↑ (Older match): the reader's "cafe", in an EARLIER bubble.
  await part(bar, 'older').tap();
  await expect(part(bar, 'count')).toHaveText(`2 of ${MATCHES}`);
  await expect(middle).toHaveAttribute('data-chat-search-current', '');
  await expect.poll(() => current(page, '#mv-log')).toMatchObject({ marked: 1, inBubble: true, text: 'cafe', rangeInView: true });
  const second = await current(page, '#mv-log');
  expect(second.index, 'Older moved to an earlier bubble').toBeLessThan(first.index);

  // Enter steps older too: the assistant's "Café", the oldest — and stops.
  await input.press('Enter');
  await expect(part(bar, 'count')).toHaveText(`3 of ${MATCHES}`);
  await expect(oldest).toHaveAttribute('data-chat-search-current', '');
  await expect.poll(() => current(page, '#mv-log')).toMatchObject({ marked: 1, inBubble: true, text: 'Café', rangeInView: true });
  expect((await current(page, '#mv-log')).index, 'Enter moved to an earlier bubble still').toBeLessThan(second.index);
  await expect(part(bar, 'older'), 'no older match than the oldest').toBeDisabled();
  await input.press('Enter');
  await expect(part(bar, 'count'), 'no wrap past the oldest').toHaveText(`3 of ${MATCHES}`);

  // Shift+Enter steps newer.
  await input.press('Shift+Enter');
  await expect(part(bar, 'count')).toHaveText(`2 of ${MATCHES}`);
  await expect(middle).toHaveAttribute('data-chat-search-current', '');

  // Escape: everything it drew is gone, and focus is back on the ⋯.
  await input.press('Escape');
  await expect(bar).toBeHidden();
  expect(await highlightsGone(page), 'both highlights deleted').toEqual({ all: false, current: false });
  await expect(page.locator('[data-chat-search-current]')).toHaveCount(0);
  await expect(input).toHaveValue('');
  await expect(headerMenuTrigger(page), 'focus is back on the ⋯').toBeFocused();
  await expect(page.locator('#chat-search-open')).toHaveAttribute('aria-expanded', 'false');
});

// A transcript of n prompt/reply pairs after one EARLY prompt: 2n + 2 events,
// so with n > 150 the view's backfill (the newest 300 events, mirror-chat's
// message index case) does not load the early prompt; the host's index names
// it.
const EARLY = 'Ask the bakery about VEGAN options for the offsite.';
const withEarly = (n: number) => {
  let body = cc.prompt(EARLY) + cc.reply('Will do.');
  for (let i = 1; i <= n; i++) body += cc.prompt(`message number ${i}`) + cc.reply(`reply to ${i}`);
  return body;
};

test('a prompt only the host\'s index holds is listed under the bar, marked "earlier — not loaded"', async ({ page }) => {
  await openView(page, rig.transcript(withEarly(199), 'early'));
  const log = page.locator('#mv-log');
  await expect(log.locator('[data-bubble="user"]')).toHaveCount(150);
  await expect(log.locator('[data-bubble]', { hasText: EARLY }), 'the early prompt is not on the page').toHaveCount(0);
  // The host's index has arrived (what the earlier list is read from).
  await expect.poll(() => page.evaluate(() => !!(window as unknown as { muMirrorIndex?: { items?: unknown[] } }).muMirrorIndex?.items?.length), { timeout: 15_000 }).toBe(true);

  const bar = await openChatSearch(page, 'tap');
  await part(bar, 'input').fill('vegan');
  await expect(part(bar, 'count'), 'nothing on the page matches').toHaveText('No matches', { timeout: 5_000 });
  const earlier = part(bar, 'earlier');
  await expect(earlier).toBeVisible();
  await expect(part(bar, 'earlier-count')).toHaveText('1 earlier message matches');
  const items = part(bar, 'earlier-list').locator('li[data-chat-search-unloaded]');
  await expect(items).toHaveCount(1);
  await expect(items.first().locator('[data-chat-index-mark]')).toHaveText('earlier — not loaded');
  await expect(items.first()).toContainText(EARLY);
  await expect(part(bar, 'page-only'), 'an index exists: not "only this page"').toBeHidden();
  // A query nothing earlier matches empties the list (the control that it
  // follows the query, not the page).
  await part(bar, 'input').fill('reply to 199');
  await expect(part(bar, 'count')).toHaveText('1 of 1', { timeout: 5_000 });
  await expect(earlier).toBeHidden();
  await expect(part(bar, 'earlier-list').locator('li')).toHaveCount(0);
});

// A reply long enough to be clamped (mirror-chat's clamp case: 40 paragraphs),
// whose one match sits in its MIDDLE — hidden whichever end a clamp shows.
const clampReply = Array.from({ length: 40 }, (_, i) => (i === 19 ? 'the pistachio paragraph sits here' : `checklist paragraph ${i + 1}`)).join('\n\n');

test('a clamped bubble whose match is in its hidden part is opened by the jump', async ({ page }) => {
  await openView(page, rig.transcript(cc.prompt('Paste the full checklist.') + cc.reply(clampReply) + cc.prompt('Thanks.') + cc.reply('Any time.'), 'clamp'));
  const log = page.locator('#mv-log');
  const long = log.locator('[data-bubble="assistant"]', { hasText: 'checklist paragraph 1' });
  await expect(long).toHaveAttribute('data-clamp', 'closed');
  const bar = await openChatSearch(page, 'tap');
  await part(bar, 'input').fill('pistachio');
  await expect(part(bar, 'count')).toHaveText('1 of 1', { timeout: 5_000 });
  await expect(long).toHaveAttribute('data-chat-search-current', '');
  await expect(long, 'the jump opened the clamp').not.toHaveAttribute('data-clamp', 'closed');
  await expect.poll(() => current(page, '#mv-log'), { message: 'the match itself is in view' }).toMatchObject({ inBubble: true, text: 'pistachio', rangeInView: true });
});

// rowOf measures the header row holding the ⋯ (the Rendered view's <header>,
// an agent page's first header row): its overflow, its title box's width and
// every control of the row that is not the title's own column (the title and
// its status line, measured as session-open.spec.ts measures them).
const rowOf = (page: Page) =>
  headerMenuTrigger(page).evaluate((trigger) => {
    const row = trigger.parentElement!.closest('header > div, header') as HTMLElement;
    const title = row.querySelector('[data-agent-title]') as HTMLElement;
    let col: Element = title;
    while (col.parentElement && col.parentElement !== row) col = col.parentElement;
    const shown = (el: Element) => {
      const r = el.getBoundingClientRect();
      return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== 'hidden';
    };
    const controls = Array.from(row.querySelectorAll('button, a, label[role="button"], [role="button"]'))
      .filter((el) => !el.closest('[popover]') && !col.contains(el) && shown(el))
      .map((el) => {
        // Its tap target: the box, or a ::before hit area laid over it (as
        // session-open.spec.ts counts the status ⓘ), whichever is taller.
        const bf = getComputedStyle(el, '::before');
        const hit = bf.content && bf.content !== 'none' && bf.position === 'absolute' ? parseFloat(bf.height) || 0 : 0;
        return { what: el.id || el.getAttribute('aria-label') || (el.textContent || '').trim().slice(0, 20), h: Math.max(el.getBoundingClientRect().height, hit) };
      });
    return { scroll: row.scrollWidth, client: row.clientWidth, title: title.getBoundingClientRect().width, controls };
  });

for (const surface of ['rendered view', 'claude-code agent'] as const) {
  test(`at 390×844 the ${surface}'s header row does not overflow, keeps the title room, and every control is 44px`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    if (surface === 'rendered view') await openView(page, rig.transcript(cc.prompt('Where should the team lunch be?') + cc.reply(OLDEST), 'row'));
    else await openAgent(page);
    expect(page.viewportSize(), 'the phone viewport').toEqual({ width: 390, height: 844 });
    const m = await rowOf(page);
    const info = JSON.stringify(m);
    expect(m.scroll, `the row does not overflow (${info})`).toBeLessThanOrEqual(m.client + 1);
    // A FLOOR, not a measurement: room for a handful of the title's words.
    expect(m.title, `the title keeps its room (${info})`).toBeGreaterThanOrEqual(100);
    // POSITIVE CONTROL: the row's controls were found — the ☰ and the ⋯ at least.
    expect(m.controls.map((c) => c.what), `the row's controls (${info})`).toEqual(expect.arrayContaining(['sidebar-open', surface === 'rendered view' ? 'mv-menu-open' : 'agent-actions-open']));
    for (const c of m.controls) expect(c.h, `${c.what} is 44px tall (${info})`).toBeGreaterThanOrEqual(44);
    // The row holds none of the tools it used to: they are the ⋯'s entries.
    await expect(page.locator('header nav[aria-label="View"], header [data-header-tools]')).toHaveCount(0);
    await expect(headerMenu(page).locator('[data-header-entry="search"]')).toHaveCount(1);
  });
}

test('a claude-code agent\'s page: ⋯ → Search finds the match in #chat-log and says only this page is searched', async ({ page }) => {
  await openAgent(page);
  const log = page.locator('#chat-log');
  await expect(log.locator('[data-bubble]')).toHaveCount(4);
  const bar = await openChatSearch(page, 'tap');
  await expect(page.locator('#agent-actions'), 'the pick shut the menu').toBeHidden();
  await part(bar, 'input').fill('creme brulee');
  await expect(part(bar, 'count')).toHaveText('1 of 2', { timeout: 5_000 });
  // The newest: the assistant's reply, with its own case and accents.
  await expect(log.locator('[data-bubble]', { hasText: 'Added the Crème Brûlée' })).toHaveAttribute('data-chat-search-current', '');
  // A two-word query highlights each word on its own (the matcher's spans: the
  // words may stand apart), so each match is two ranges, the first 'Crème'.
  await expect.poll(() => current(page, '#chat-log')).toMatchObject({ marked: 1, ranges: 2, others: 2, inBubble: true, text: 'Crème' });
  // No host index on an agent's page: the bar says so.
  await expect(part(bar, 'page-only')).toBeVisible();
  await expect(part(bar, 'page-only')).toHaveText('Only the messages on this page are searched.');
  await expect(part(bar, 'earlier')).toBeHidden();
  await part(bar, 'older').tap();
  await expect(part(bar, 'count')).toHaveText('2 of 2');
  await expect(log.locator('[data-bubble]', { hasText: 'Add a crème brûlée' })).toHaveAttribute('data-chat-search-current', '');
  // Escape (focus in the bar) closes it and focus is back on the ⋯.
  await part(bar, 'input').press('Escape');
  await expect(bar).toBeHidden();
  expect(await highlightsGone(page)).toEqual({ all: false, current: false });
  await expect(page.locator('#agent-actions-open'), 'focus is back on the ⋯').toBeFocused();
});
