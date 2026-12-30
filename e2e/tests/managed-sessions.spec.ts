import { Page, TestInfo } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { headerEntry, openHeaderMenu } from '../lib/agent-menu';
import { writeFileAtomic } from '../lib/atomic';
import { clsInit, readCls, settle } from '../lib/cls';
import { managedSessionsPort } from '../lib/env';
import { cc, entryMatches, mirroredEntries, MirrorRig } from '../lib/mirrorhost';

// KEEPING A SESSION GOING (internal/api managed_sessions_ui.go), against a REAL
// muster-server with MUSTER_MANAGED_SESSIONS=1 and a REAL muster-mirror built
// with `-tags e2emirror`: from a session's ⋯ menu to the settings page, turned
// on from a link that filled the form in, its line and Pause on the session's
// own page, its mark in the sidebar, the list, and off. There is no chief here,
// so the line says so and nothing is ever sent; what is sent, and when, is
// managed_sessions_pg_test.go's. Every name and line is invented.
test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

const rig = new MirrorRig(managedSessionsPort, 'e2e-managed', { MUSTER_MANAGED_SESSIONS: '1' });
const origin = rig.origin;
const host = rig.host;
const at = `host=${encodeURIComponent(host)}&session=main&window=${encodeURIComponent('@1')}`;

test.beforeAll(async () => {
  await rig.start();
});

test.afterAll(async () => {
  await rig.stop();
});

async function hostReady(page: Page, interactive: boolean) {
  const transcript = rig.transcript(cc.prompt('Watch how fast the pages load') + cc.reply('The new cache is live and the pages load faster.'), 'e2e-managed');
  // One window, addressed by its id, idle since a minute ago.
  writeFileAtomic(transcript + '.status', JSON.stringify({ status: 'idle', statusUpdatedAt: Date.now() - 60_000 }));
  await rig.startHost({
    MUSTER_MIRROR_E2E_WINDOWS_FILE: rig.transcript(`main|@1|1|1|claude|${Math.floor(Date.now() / 1000)}|${transcript}\n`, 'windows'),
    MUSTER_MIRROR_E2E_REFRESH: '300ms',
    ...(interactive ? { MUSTER_MIRROR_INTERACTIVE: '1' } : {}),
  });
  await signIn(page, origin);
  await expect
    .poll(
      async () => {
        if (!rig.log.includes('muster-mirror: connected to ')) return 'muster-mirror not connected yet';
        const rows = mirroredEntries(await (await page.request.get(origin + '/ui/nav/agents')).text()).filter((e) => entryMatches(e.markup, 'data-mirror-claude'));
        if (!rows.length) return 'main not reported as a Claude pane';
        return rows.some((e) => e.state === 'offline') ? 'the host is listed offline' : 'ready';
      },
      { message: `this test's muster-mirror connected (muster-mirror log:\n${rig.log})`, timeout: 20_000 },
    )
    .toBe('ready');
}

async function shot(page: Page, info: TestInfo, name: string) {
  const path = info.outputPath(name + '.png');
  await page.screenshot({ path, fullPage: true });
  await info.attach(name, { path, contentType: 'image/png' });
}

// noSideways: a phone's page never scrolls sideways.
async function noSideways(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
}

test('a session is kept going from its own page: filled in, turned on, paused, resumed, turned off', async ({ page }, info) => {
  await hostReady(page, true);
  await page.goto(origin + '/mirror/view?' + at);
  await expect(page.locator('#mv-managed'), 'no line before it is turned on').toHaveCount(0);

  // ⋯ → Keep this session going: the defaults, and nothing on yet.
  await openHeaderMenu(page);
  await headerEntry(page, 'managed').click();
  await expect(page.locator('#managed-form')).toBeVisible();
  await expect(page.locator('#managed-gap')).toHaveValue('120');
  await expect(page.locator('#managed-daily')).toHaveValue('6');
  await expect(page.locator('#managed-prefilled')).toHaveCount(0);
  await expect(page.locator('#managed-state')).toHaveCount(0);
  await shot(page, info, 'managed-form');

  // A link fills the form in and says so; it turns nothing on.
  const words = 'Keep going: pick the next idea, try it, and check the result.';
  await page.goto(origin + `/managed-sessions?${at}&gap=240&daily=3&prompt=${encodeURIComponent(words)}`);
  await expect(page.locator('#managed-prefilled')).toContainText('nothing is on yet');
  await expect(page.locator('#managed-prompt')).toHaveValue(words);
  await expect(page.locator('#managed-gap')).toHaveValue('240');
  await expect(page.locator('#managed-daily')).toHaveValue('3');
  await expect(page.locator('#managed-state')).toHaveCount(0);
  await noSideways(page);
  await shot(page, info, 'managed-filled-in');

  // One press turns it on.
  await page.locator('#managed-save').click();
  await expect(page.locator('#managed-done')).toHaveText('Saved.');
  await expect(page.locator('#managed-state [data-managed-line]')).toContainText('Nothing is sent: your chief is off');
  await expect(page.locator('#managed-prompt')).toHaveValue(words);
  await shot(page, info, 'managed-on');

  // A link on a session that is on says so, shows what is sent now beside the
  // proposed text, and cannot claim something was saved. A long prompt is all on
  // the page: no line of it below the box's edge.
  const long = Array.from({ length: 60 }, (_, i) => `Step ${i + 1}: look at the slowest page and write down why.`).join('\n');
  await page.goto(origin + `/managed-sessions?${at}&done=on&prompt=${encodeURIComponent(long)}`);
  await expect(page.locator('#managed-prefilled')).toContainText('already on');
  await expect(page.locator('#managed-current-prompt')).toHaveText(words);
  await expect(page.locator('#managed-prompt')).toHaveValue(long);
  await expect(page.locator('#managed-prompt-length')).toHaveText(`${long.length} of 4000 characters`);
  await expect(page.locator('#managed-done')).toHaveCount(0);
  const box = await page.locator('#managed-prompt').evaluate((t) => [t.scrollHeight, t.clientHeight]);
  expect(box[0], 'no text hidden below the box').toBeLessThanOrEqual(box[1]);
  await noSideways(page);
  await shot(page, info, 'managed-proposed');

  // The session's own page: the line, and Pause in one press.
  await page.goto(origin + '/mirror/view?' + at);
  const strip = page.locator('#mv-managed');
  await expect(strip).toContainText('your chief is off');
  const pause = strip.getByRole('button', { name: 'Pause' });
  expect((await pause.boundingBox())!.height, 'a 44px target').toBeGreaterThanOrEqual(44);
  await noSideways(page);
  await shot(page, info, 'managed-session-line');
  await expect
    .poll(async () => (await page.request.get(origin + '/ui/nav/agents')).text(), { message: 'the sidebar row says Managed' })
    .toContain('data-nav-managed="active"');
  await pause.click();
  await expect(strip).toContainText('Paused: you paused it');

  // Neither page moves as it loads (cls.spec.ts names them here: its servers
  // run with managed sessions off).
  await page.addInitScript(clsInit);
  for (const [path, ready] of [['/managed-sessions?' + at, '#managed-form'], ['/managed-sessions', '#managed-sessions']]) {
    await page.goto(origin + path);
    await expect(page.locator(ready)).toBeVisible();
    await settle(page);
    const cls = await readCls(page);
    expect(cls.total, `layout shift on ${path}: ${JSON.stringify(cls.shifts)}`).toBeLessThan(0.01);
  }

  // The list says the same, and resumes it.
  await page.goto(origin + '/managed-sessions');
  const row = page.locator('[data-managed-session]');
  await expect(row).toHaveCount(1);
  await expect(row).toContainText('Paused: you paused it');
  await shot(page, info, 'managed-list');
  await row.getByRole('button', { name: 'Resume' }).click();
  await expect(row).toContainText('your chief is off');
  await row.getByRole('button', { name: 'Turn off' }).click();
  await expect(page.locator('#managed-done')).toContainText('Turned off');
  await expect(row).toHaveCount(0);
  await page.goto(origin + '/mirror/view?' + at);
  await expect(strip).toHaveCount(0);
});

test('a computer that takes no typing says why, and offers nothing to turn on', async ({ page }) => {
  await hostReady(page, false);
  await page.goto(origin + '/managed-sessions?' + at);
  await expect(page.locator('#managed-refusal')).toContainText('does not take typing');
  await expect(page.locator('#managed-form')).toHaveCount(0);
});
