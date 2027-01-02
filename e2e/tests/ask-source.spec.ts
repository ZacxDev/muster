import { execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { askSourcePort, dsn, hookToken, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// WHERE AN ASK CAME FROM (internal/api ask_source.go), in a real browser
// against a real muster-server, at a phone (390×844, touch) and a desktop
// (1280×800, mouse), on the ask's own page and on the Asks feed:
//
//   - a source row right under who is asking, above the question: the
//     officer's page, "Follows ask #<earlier>" (a link to that ask's page) and
//     one chip per piece of officer work ("Plan · waiting", "Note ·
//     waiting") — the item the ask was raised from FIRST, though the ask
//     references only the note — each a 44px target, no sideways scroll;
//   - on the desktop, a mouse resting on a work chip opens it as a hover
//     card under the chip that dims nothing, stays open while the pointer is
//     on the chip or the card and closes when it leaves both; a click pins
//     it as the ordinary sheet;
//   - a tap on a work chip (or a click) opens its popover: the work's own first line — never the kind's words, "A
//     note from its plugin", which both items used to read as — its state in
//     words, and a link to the work on the officer's Activity tab, which
//     opens that tab; on the feed the tap never expands the card;
//   - the item is not named again in a Details fold.
//
// The officer is declared through the admin API; its items and asks are the
// fixture's (e2e/officerfix sourceask), because the harness runs no officer
// instance. Every ask it files is deleted after the test (pluginfix rmask):
// the leg's database is shared, and push.spec.ts taps literal ask ids.
//
// 🔴 RED at origin/main: no source row; the two items were two identical
// cards titled "A note from its plugin".

const origin = `http://localhost:${askSourcePort}`;
const stamp = Date.now().toString(36);
let server: Running | undefined;
let bin = '';

// Pinned in e2e/officerfix (SourcePlanLine, SourceNoteLine, SourceQuestion).
const PLAN_LINE = 'Plan for Monday: three short posts about the new board';
const NOTE_LINE = 'Reply to the question about exports';
const QUESTION = "Post the first of Monday's three posts now?";

const fixture = (name: string, ...args: string[]) =>
  execFileSync(path.join(bin, name), args, { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

const vps = [
  { name: 'phone 390×844', key: 'phone', touch: true, use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop 1280×800', key: 'desktop', touch: false, use: { viewport: { width: 1280, height: 800 } } },
];

async function declare(id: string) {
  const r = await fetch(`${origin}/api/officers/declared`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${hookToken}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ policy: { starter_prompts: ['What are you working on?', 'What is waiting on me?', 'What did you do today?'] }, id, name: `Source ${id.split(':')[0].slice(-6)}`, charter: 'Draft posts for approval. Never post by any other means.',
      runtime: 'host', host: 'e2e-laptop', mode: 'shadow' }),
  });
  expect(r.status, `officer ${id} is declared: ${await r.text()}`).toBe(201);
}

async function remove(id: string) {
  await fetch(`${origin}/api/officers/declared/${encodeURIComponent(id)}`, { method: 'DELETE', headers: { Authorization: `Bearer ${hookToken}` } });
}

async function noSidewaysScroll(page: Page, where: string) {
  const { sw, iw } = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, iw: window.innerWidth }));
  expect(sw, `${where}: no horizontal scroll`).toBeLessThanOrEqual(iw);
}

// checkRow asserts card's source row: above the question, its links and
// chips, each a 44px target.
async function checkRow(card: Locator, question: Locator, officer: string, earlier: string, where: string) {
  const row = card.locator('[data-ask-part="source"]');
  await expect(row, `${where}: the source row`).toBeVisible();
  const rb = (await row.boundingBox())!;
  const qb = (await question.boundingBox())!;
  expect(rb.y, `${where}: the source row is above the question`).toBeLessThan(qb.y);
  await expect(row.locator('[data-ask-officer-page]')).toHaveAttribute('href', `/officers/${officer}`);
  await expect(row.locator('[data-ask-follows]')).toHaveText(`Follows ask #${earlier}`);
  await expect(row.locator('[data-ask-follows]')).toHaveAttribute('href', `/asks/asks/${earlier}`);
  const chips = row.locator('[data-ask-work-chip]');
  await expect(chips).toHaveText(['Plan · waiting', 'Note · waiting']);
  for (const el of [row.locator('[data-ask-officer-page]'), row.locator('[data-ask-follows]'), chips.nth(0), chips.nth(1)]) {
    const b = (await el.boundingBox())!;
    expect(b.height, `${where}: a chip is a 44px target`).toBeGreaterThanOrEqual(44);
  }
  // No item card, and no Details naming the item again (the fixture's asks
  // carry no outside message, so there is nothing left to fold).
  await expect(card.locator('[data-ask-ref="item"]')).toHaveCount(0);
  await expect(card.locator('[data-ask-part="details"]')).toHaveCount(0);
  return chips;
}

// openWork opens chip's popover (a tap, or a click) and asserts what it says.
async function openWork(page: Page, chip: Locator, line: string, officer: string, touch: boolean, where: string) {
  if (touch) await chip.tap();
  else await chip.click();
  const sheet = page.locator(`#${await chip.getAttribute('popovertarget')}`);
  await expect(sheet, `${where}: the work's popover`).toBeVisible();
  await expect(sheet.locator('[data-ask-work-line]')).toHaveText(line);
  await expect(sheet).not.toContainText('A note from its plugin');
  await expect(sheet.locator('[data-ask-work-state]')).toHaveText('Waiting on an answer');
  // the work link opens THAT item: the Activity page starting at it, at its entry
  await expect(sheet.locator('[data-ask-work-link]')).toHaveAttribute('href', new RegExp(`^/officers/${officer}\\?activity_before=[^&]+&tab=activity#item-\\d+$`));
  return sheet;
}

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(240_000);
  bin = mkdtempSync(path.join(tmpdir(), 'ask-source-'));
  for (const name of ['officerfix', 'pluginfix']) {
    execFileSync('go', ['build', '-o', path.join(bin, name), `./e2e/${name}`], { cwd: repoRoot, stdio: 'inherit' });
  }
  server = await startServer(versionA, askSourcePort, { MUSTER_FOCUS_INTERVAL: '0' });
});

test.afterAll(async () => {
  await server?.stop();
  if (bin) rmSync(bin, { recursive: true, force: true });
});

for (const vp of vps) {
  test.describe(vp.name, () => {
    test.use(vp.use);
    const officer = `e2e-src-${vp.key}-${stamp}:main`;
    const asks: string[] = [];
    test.afterEach(async () => {
      try {
        for (const a of asks.splice(0)) fixture('pluginfix', 'rmask', '1', a);
      } finally {
        // The officer's items go with it.
        await remove(officer);
      }
    });

    test('the ask page and the Asks feed show where the ask came from, and what its work is', async ({ page }) => {
      test.setTimeout(120_000);
      await declare(officer);
      const ids = JSON.parse(fixture('officerfix', 'sourceask', '1', officer)) as { plan: number; note: number; earlier: number; ask: number };
      asks.push(String(ids.ask), String(ids.earlier));
      await signIn(page, origin);

      // THE ASK'S OWN PAGE.
      await page.goto(`${origin}/asks/asks/${ids.ask}`);
      const card = page.locator('[data-asks-page-card]');
      await expect(card.locator('[data-ask-question]')).toHaveText(QUESTION);
      const chips = await checkRow(card, card.locator('[data-ask-question]'), officer, String(ids.earlier), `${vp.key} ask page`);
      await noSidewaysScroll(page, `${vp.key} ask page`);
      let sheet = await openWork(page, chips.nth(0), PLAN_LINE, officer, vp.touch, `${vp.key} ask page, the plan`);
      await page.keyboard.press('Escape');
      await expect(sheet).toBeHidden();
      if (!vp.touch) {
        // A mouse resting on a chip opens it as a HOVER CARD: under the chip,
        // the page not dimmed; leaving closes it, moving onto it keeps it.
        const note = chips.nth(1);
        sheet = page.locator(`#${await note.getAttribute('popovertarget')}`);
        await note.hover();
        await expect(sheet, 'desktop: hovering the note opens its popover').toBeVisible();
        await expect(sheet).toHaveAttribute('data-hover-open', '');
        await expect(sheet.locator('[data-ask-work-line]')).toHaveText(NOTE_LINE);
        const nb = (await note.boundingBox())!, sb = (await sheet.boundingBox())!;
        expect(Math.abs(sb.y - (nb.y + nb.height)) <= 12 || Math.abs(sb.y + sb.height - nb.y) <= 12, `the hover card sits against the chip (chip ${JSON.stringify(nb)}, card ${JSON.stringify(sb)})`).toBe(true);
        expect(await sheet.evaluate((el) => getComputedStyle(el, '::backdrop').backgroundColor), 'a hover-open dims nothing').toBe('rgba(0, 0, 0, 0)');
        // Onto the card: it stays open.
        await page.mouse.move(sb.x + sb.width / 2, sb.y + sb.height / 2, { steps: 4 });
        await page.waitForTimeout(600);
        await expect(sheet, 'moving onto the hover card keeps it open').toBeVisible();
        // Away from both: it closes.
        await page.mouse.move(5, 795, { steps: 4 });
        await expect(sheet, 'leaving the chip and the card closes it').toBeHidden();
        // A click pins it: the ordinary sheet, which leaving does not close.
        await note.hover();
        await expect(sheet).toBeVisible();
        await note.click();
        await expect(sheet).not.toHaveAttribute('data-hover-open', '');
        await page.mouse.move(5, 795, { steps: 4 });
        await page.waitForTimeout(600);
        await expect(sheet, 'a pinned sheet stays open when the pointer leaves').toBeVisible();
        await page.keyboard.press('Escape');
        await expect(sheet).toBeHidden();
      } else {
        sheet = await openWork(page, chips.nth(1), NOTE_LINE, officer, vp.touch, `${vp.key} ask page, the note`);
        await page.keyboard.press('Escape');
      }
      // The link to the work opens the officer's Activity tab.
      sheet = await openWork(page, chips.nth(0), PLAN_LINE, officer, vp.touch, `${vp.key} ask page, the plan again`);
      await Promise.all([page.waitForURL(/\/officers\/.*tab=activity/), sheet.locator('[data-ask-work-link]').click()]);
      await expect(page.locator('#officer-tabs-tab-activity')).toHaveAttribute('aria-selected', 'true');

      // THE ASKS FEED.
      await page.goto(`${origin}/asks`);
      const li = page.locator(`#ask-${ids.ask}`);
      await expect(li).toBeVisible();
      const feedChips = await checkRow(li, li.locator('[data-attention-text]'), officer, String(ids.earlier), `${vp.key} Asks feed`);
      await noSidewaysScroll(page, `${vp.key} Asks feed`);
      const drawn = await li.getAttribute('data-expanded');
      sheet = await openWork(page, feedChips.nth(0), PLAN_LINE, officer, vp.touch, `${vp.key} Asks feed, the plan`);
      expect(await li.getAttribute('data-expanded'), 'a tap on a work chip never toggles the card').toBe(drawn);
      await page.keyboard.press('Escape');
      await expect(sheet).toBeHidden();
    });
  });
}
