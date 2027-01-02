import { execFileSync, spawn, ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { BrowserContext, Page } from '@playwright/test';
import { headerEntry, openHeaderMenu } from '../lib/agent-menu';
import { clsInit, readCls, resetCls, settle } from '../lib/cls';
import { revealBox } from '../lib/composer';
import { test, expect } from '../lib/fixtures';
import { binDir, dsn, e2eRoot, gotrueSecret, repoRoot, guestBrowserPort, guestGotruePort, guestMainPort, versionA } from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';
import { landedHome } from '../lib/nav';
import { mirroredEntries } from '../lib/mirrorhost';

// A FULL-ACCESS SESSION LINK, end to end (internal/api session_guest.go),
// against a gotrue-mode muster-server, the real GoTrue image
// (e2e/gotrue/compose.yml) and a REAL muster-mirror built with
// `-tags e2emirror`, -interactive: session main is a Claude Code pane whose
// transcript this spec writes; a message sent to it is appended to
// <transcript>.pasted by the fake host (internal/cmd/host/e2emirror.go).
//
// The owner claims the admin account, opens main, ⋯ → Share → Watch and type
// → Make a link. Its join page is ONE card of three choices — Sign up, Log in,
// Continue as guest — measured at a phone and a desktop size, and Sign up /
// Back switch the card in place without moving its heading. Someone holding
// it continues as a guest (read-only, binding nothing). A stranger's browser
// opens the link, signs up in the card, lands on the shared session, reads
// its conversation and types into it; the message reaches the pane. The
// guest's home is their shared session, and the board is not theirs (404).
// Then, on further links: the guest logs in from a join page and comes back
// to it to continue as themselves (desktop), and a browser without
// JavaScript signs up through the page's own links. Every name is invented.

const compose = path.join(e2eRoot, 'gotrue', 'compose.yml');
const project = `muster-e2e-gotrue-${guestGotruePort}`;
const composeEnv = {
  ...process.env,
  MUSTER_E2E_GOTRUE_PROJECT: project,
  MUSTER_E2E_GOTRUE_PORT: String(guestGotruePort),
  MUSTER_E2E_GOTRUE_SITE: `http://localhost:${guestBrowserPort}`,
};
const browserURL = `http://localhost:${guestBrowserPort}`;
const machineURL = `http://localhost:${guestMainPort}`;
const gotrueURL = `http://127.0.0.1:${guestGotruePort}`;
const host = 'guest-' + Date.now().toString(36);
const mirrorBin = path.join(binDir, 'muster-mirror-e2e-guest');
const adminEmail = `guest-owner-${Date.now()}@example.com`;
const adminPW = 'e2e-guest-owner-password-not-real';
const guestEmail = `guest-${Date.now()}@example.com`;
const guestPW = 'e2e-guest-password-not-a-real-one';

let server: Running | undefined;
let mirrorProc: ChildProcess | undefined;
let mirrorLog = '';
const transcriptDir = fs.mkdtempSync(path.join(os.tmpdir(), 'muster-e2e-guest-cc-'));
const transcript = path.join(transcriptDir, 'e2e-guest-0001.jsonl');
fs.writeFileSync(
  transcript,
  JSON.stringify({ type: 'user', promptId: 'p', message: { role: 'user', content: 'Fix the login page' } }) + '\n' +
    JSON.stringify({ type: 'assistant', message: { content: [{ type: 'text', text: 'Guest-visible reply about the login page' }] } }) + '\n',
);

test.use({ viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(300_000);
  execFileSync('docker', ['compose', '-f', compose, 'up', '-d', '--wait'], { env: composeEnv, stdio: 'inherit' });
  execFileSync('go', ['run', './e2e/seed', '--accounts-only'], { cwd: repoRoot, stdio: 'inherit', env: { ...process.env, DATABASE_URL: dsn } });
  execFileSync('go', ['build', '-tags', 'e2emirror', '-o', mirrorBin, './cmd/muster-mirror'], { cwd: repoRoot, stdio: 'inherit' });
  server = await startServer(versionA, guestMainPort, {
    MUSTER_AUTH_MODE: 'gotrue',
    MUSTER_GOTRUE_URL: gotrueURL,
    MUSTER_GOTRUE_JWT_SECRET: gotrueSecret,
    MUSTER_BROWSER_PORT: String(guestBrowserPort),
    MUSTER_PUBLIC_URL: browserURL,
    MUSTER_TRUSTED_PROXIES: '127.0.0.1/32,::1/128',
    MUSTER_CLIENT_IP_HEADER: 'CF-Connecting-IP',
    MUSTER_MIRROR: '1',
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
  });
});

test.afterAll(async () => {
  if (mirrorProc && mirrorProc.exitCode === null) {
    const done = new Promise((r) => mirrorProc!.once('exit', r));
    mirrorProc.kill('SIGTERM');
    await done;
  }
  await server?.stop();
  execFileSync('docker', ['compose', '-f', compose, 'down', '-v'], { env: composeEnv, stdio: 'inherit' });
  fs.rmSync(transcriptDir, { recursive: true, force: true });
});

const serverEnv = () => ({ ...process.env, DATABASE_URL: dsn, MUSTER_PUBLIC_URL: browserURL, MUSTER_GOTRUE_URL: gotrueURL, MUSTER_GOTRUE_JWT_SECRET: gotrueSecret });

async function claimAndSignIn(page: Page) {
  const link = execFileSync(serverBinary(versionA), ['invite', '--claim-admin'], { env: serverEnv() }).toString().trim();
  await page.goto(link);
  await page.fill('#claim-email', adminEmail);
  await page.fill('#claim-password', adminPW);
  await page.fill('#claim-password2', adminPW);
  await Promise.all([page.waitForURL(landedHome(browserURL)), page.click('button[type=submit]')]);
}

function startMirror(): ChildProcess {
  const token = execFileSync(serverBinary(versionA), ['mirror', 'token', 'create', host], { env: serverEnv() }).toString().trim();
  const p = spawn(mirrorBin, [], {
    env: {
      ...process.env,
      MUSTER_MIRROR_URL: machineURL,
      MUSTER_MIRROR_ALLOW_HTTP: '1',
      MUSTER_MIRROR_TOKEN: token,
      MUSTER_MIRROR_HOST: host,
      MUSTER_MIRROR_E2E_SESSIONS: 'main',
      MUSTER_MIRROR_INTERACTIVE: '1',
      MUSTER_MIRROR_E2E_CLAUDE: 'main=' + transcript,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  const hear = (d: Buffer) => {
    mirrorLog += d;
  };
  p.stdout?.on('data', hear);
  p.stderr?.on('data', hear);
  return p;
}

const viewPath = `/mirror/view?host=${encodeURIComponent(host)}&session=main`;

// The tests below run in order: the later ones use the owner, the host and
// the guest account the first one makes.
test.describe.configure({ mode: 'serial' });
let ownerState: Awaited<ReturnType<BrowserContext['storageState']>> | undefined;
// A desktop: the phone emulation test.use sets (touch, mobile) off.
const desktop = { viewport: { width: 1280, height: 800 }, isMobile: false, hasTouch: false };
const BAR = 0.01;

// makeFullLink is the owner's ⋯ → Share → Watch and type → Make a link, on
// the mirrored session: the link's absolute URL.
async function makeFullLink(page: Page): Promise<string> {
  await page.goto(browserURL + viewPath);
  await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 15_000 });
  await openHeaderMenu(page);
  await headerEntry(page, 'share').click();
  await page.locator('input[name="kind"][value="full"]').check();
  await page.locator('#session-share-new button[type="submit"]').click();
  const made = page.locator('#session-share-made');
  await expect(made).toContainText('Only the first person to open this link can watch and type in this session.');
  await made.locator('summary').click();
  const link = await made.locator('input[type="text"]').inputValue();
  return link.startsWith('/') ? browserURL + link : link;
}

// expectOneCardOfThree: the join page, signed out, is one card — its heading
// and exactly three choices, each an icon and its words — with no sign-up
// field showing, and the small line under Continue as guest.
async function expectOneCardOfThree(p: Page) {
  await expect(p.locator('main > :not(script)')).toHaveCount(1);
  await expect(p.locator('main > #shared-join')).toBeVisible();
  await expect(p.locator('#shared-join h1')).toHaveText("You've been invited to a session");
  const shown = p.locator('#shared-join :is(a, button):visible');
  await expect(shown).toHaveText(['Sign up', 'Log in', 'Continue as guest']);
  for (const id of ['#shared-signup', '#shared-login', '#shared-watch']) {
    await expect(p.locator(`${id} svg.mu-icon`), `${id} draws its icon`).toHaveCount(1);
  }
  await expect(p.locator('#shared-join input:visible')).toHaveCount(0);
  await expect(p.locator('#shared-watch-words')).toHaveText("Watch only: you can't type or answer.");
}

// toggleWithoutShift: Sign up opens the form in the card and Back returns to
// the choices, IN PLACE (no page load), and neither moves the card's heading
// or shifts the layout. The page must have been loaded with clsInit. Each
// switch is clicked by SCRIPT, which is not input, so every shift it causes
// is counted (a tap's would be excluded). The positive control then makes a
// real shift on the same page and watches the meter move; the page is
// reloaded after it.
async function toggleWithoutShift(p: Page, label: string) {
  await settle(p);
  await p.evaluate(() => ((window as any).__joinLoaded = 1));
  const heading = p.locator('#shared-join h1');
  const at = (await heading.boundingBox())!;
  for (const [press, shows, hides] of [
    ['#shared-signup', '#shared-join-form', '#shared-join-choices'],
    ['#shared-join-back', '#shared-join-choices', '#shared-join-form'],
  ]) {
    await resetCls(p);
    await p.locator(press).evaluate((a) => (a as HTMLElement).click());
    await expect(p.locator(shows), `${label}: ${press} shows ${shows}`).toBeVisible();
    await expect(p.locator(hides), `${label}: ${press} hides ${hides}`).toBeHidden();
    expect(await p.evaluate(() => (window as any).__joinLoaded), `${label}: ${press} switched in place`).toBe(1);
    if (press === '#shared-signup') await expect(p.locator('#join-name'), `${label}: Sign up focuses the name field`).toBeFocused();
    await settle(p, 500);
    expect(await heading.boundingBox(), `${label}: ${press} moved the heading`).toEqual(at);
    const c = await readCls(p);
    expect(c.total, `${label}: ${press} shifted the layout ${JSON.stringify(c.shifts)}`).toBeLessThan(BAR);
  }
  await expect(p.locator('#shared-signup')).toBeFocused();
  // Positive control: the meter sees a shift on this page.
  await resetCls(p);
  await p.evaluate(() => {
    const d = document.createElement('div');
    d.style.height = '300px';
    document.getElementById('shared-join')!.before(d);
  });
  await settle(p, 500);
  const c = await readCls(p);
  console.log(`[join card ${label}] positive control ${c.total}`);
  expect(c.total, `${label}: the positive control (an injected shift) is seen`).toBeGreaterThan(BAR);
  await p.reload();
}

test('a full-access link: a stranger makes a guest account, watches the session and types into it', async ({ page, browser }) => {
  test.setTimeout(180_000);
  await claimAndSignIn(page);
  mirrorProc = startMirror();
  await expect
    .poll(async () => mirroredEntries(await (await page.request.get(browserURL + '/ui/nav/agents')).text()).some((e) => e.state === 'online' && e.markup.includes(`host=${encodeURIComponent(host)}&`)), {
      message: `the host's session is listed online (log:\n${mirrorLog})`,
      timeout: 30_000,
    })
    .toBe(true);
  await page.goto(browserURL + viewPath);
  await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 15_000 });

  // ⋯ → Share → Watch and type.
  await openHeaderMenu(page);
  await headerEntry(page, 'share').click();
  await page.locator('input[name="kind"][value="full"]').check();
  // The Share dialog says plainly what full access means, beside the choice.
  await expect(page.locator('#session-share-full-warning')).toHaveText(
    'Whoever opens this link can type anything into this window on your computer, like you can, until the link stops working.');
  await page.locator('#session-share-new button[type="submit"]').click();
  const made = page.locator('#session-share-made');
  await expect(made).toContainText('Only the first person to open this link can watch and type in this session.');
  await expect(made).toContainText('Whoever opens this link can type anything into this window on your computer, like you can, until');
  await made.locator('summary').click();
  let link = await made.locator('input[type="text"]').inputValue();
  if (link.startsWith('/')) link = browserURL + link;

  // Someone else holding the link, with no account. Its join page is one
  // card of three choices (at this phone size; the desktop size below), and
  // Sign up / Back switch the card in place without a shift. "Continue as
  // guest" watches the session READ-ONLY and binds nothing — the link is
  // still there for the stranger below to claim.
  const watcher = await browser.newContext({ storageState: { cookies: [], origins: [] } });
  await watcher.addInitScript(clsInit);
  const wp = await watcher.newPage();
  await wp.goto(link);
  await expectOneCardOfThree(wp);
  await toggleWithoutShift(wp, 'phone');
  await expectOneCardOfThree(wp);
  await wp.locator('#shared-watch').click();
  await expect(wp).toHaveURL(/\/w\/[A-Za-z0-9_-]{43}\/watch$/);
  await expect(wp.locator('#mv-log')).toContainText('Guest-visible reply about the login page', { timeout: 15_000 });
  await expect(wp.locator('#mv-input, #mv-send, textarea, #shared-asks')).toHaveCount(0);
  await expect(wp.locator('#share-note')).toContainText('You can watch this session until');
  await expect(wp.locator('#share-join')).toContainText('Make an account to type');
  // The owner's Share page tells that watcher apart from an account.
  const sharesPage = browserURL + `/session-shares?host=${encodeURIComponent(host)}&session=main`;
  await page.goto(sharesPage);
  await expect(page.locator('#session-share-links [data-share-link]')).toContainText('1 person is watching without an account', { timeout: 15_000 });

  // The stranger: no cookie. The link opens its join page, not the session.
  // Sign up opens the form in the card; Back returns to the three choices;
  // Sign up again, and the account is made.
  const stranger = await browser.newContext({ storageState: { cookies: [], origins: [] } });
  const gp = await stranger.newPage();
  await gp.goto(link);
  await expectOneCardOfThree(gp);
  await gp.locator('#shared-signup').tap();
  await expect(gp.locator('#shared-join #join-name')).toBeVisible();
  await expect(gp.locator('#shared-join-choices')).toBeHidden();
  await expect(gp).toHaveURL(link);
  await gp.locator('#shared-join-back').tap();
  await expectOneCardOfThree(gp);
  await gp.locator('#shared-signup').tap();
  await gp.fill('#join-name', 'Example Guest');
  await gp.fill('#join-email', guestEmail);
  await gp.fill('#join-password', guestPW);
  await gp.fill('#join-password2', guestPW);
  await Promise.all([gp.waitForURL(/\/shared\/\d+$/), gp.locator('#shared-join-form button[type="submit"]').tap()]);

  // The shared session: its conversation, and a message box.
  await expect(gp.locator('#mv-log')).toContainText('Guest-visible reply about the login page', { timeout: 15_000 });
  await expect(gp.locator('#share-note')).toContainText('You can watch and type in this session until');
  await expect(gp.locator('#sidebar, #sidebar-open, #mv-menu-open')).toHaveCount(0);
  // Layout shift of the guest's pages (cls.spec.ts names them as measured
  // here): /shared, which sends a guest with one link on to its page, and
  // that page, loaded fresh.
  const sharedURL = gp.url();
  await gp.addInitScript(clsInit);
  await gp.goto(new URL('/shared', sharedURL).toString());
  await expect(gp).toHaveURL(sharedURL);
  await expect(gp.locator('#mv-log')).toContainText('Guest-visible reply about the login page', { timeout: 15_000 });
  await settle(gp);
  expect((await readCls(gp)).total, 'the shared session does not shift on load').toBeLessThan(0.01);
  await expect(gp.locator('#mv-send')).toBeVisible();
  await revealBox(gp);
  await gp.locator('#mv-input').fill('hello from the guest');
  await gp.locator('#mv-send').tap();
  await expect
    .poll(() => (fs.existsSync(transcript + '.pasted') ? fs.readFileSync(transcript + '.pasted', 'utf8') : ''), {
      message: 'the guest\'s message reached the pane', timeout: 20_000,
    })
    .toContain('hello from the guest');

  // Nothing else is theirs: home is their shared session, the board is 404.
  const board = await gp.request.get(browserURL + '/tasks');
  expect(board.status(), "the guest's board").toBe(404);
  // A notice drawn for the guest — here, a link that does not work, redeemed
  // with their account — has no side nav: its Account link and every other
  // one would be a 404 to them. Its one way on is their shared sessions.
  await gp.evaluate(() => {
    const f = document.createElement('form');
    f.method = 'post';
    f.action = '/shared/redeem';
    const i = document.createElement('input');
    i.name = 'token';
    i.value = 'not-a-working-link';
    f.appendChild(i);
    document.body.appendChild(f);
    f.submit();
  });
  await expect(gp.getByRole('heading', { name: 'This link no longer works' })).toBeVisible();
  await expect(gp.locator('#notice-back-shared')).toBeVisible();
  await expect(gp.locator('#sidebar-root, #sidebar-account, a[href="/account"]')).toHaveCount(0);

  // A second stranger cannot take the link.
  const other = await browser.newContext({ storageState: { cookies: [], origins: [] } });
  const op = await other.newPage();
  await op.goto(link);
  await op.locator('#shared-signup').click();
  await op.fill('#join-name', 'Another Person');
  await op.fill('#join-email', 'another-' + guestEmail);
  await op.fill('#join-password', guestPW);
  await op.fill('#join-password2', guestPW);
  await op.locator('#shared-join-form button[type="submit"]').click();
  await expect(op.locator('body')).toContainText('already in use by someone else');
  await other.close();

  // Once claimed, the link still lets anyone holding it watch without an
  // account — read-only, and no longer offering to make an account.
  await wp.reload();
  await expect(wp.locator('#mv-log')).toContainText('Guest-visible reply about the login page', { timeout: 15_000 });
  await expect(wp.locator('#share-join, #mv-send, textarea')).toHaveCount(0);
  await page.goto(sharesPage);
  const row = page.locator('#session-share-links [data-share-link]');
  await expect(row).toContainText('Example Guest');
  await expect(row).toContainText('1 person is watching without an account', { timeout: 15_000 });
  await watcher.close();
  await stranger.close();
  ownerState = await page.context().storageState();
});

test('a join page at a desktop size: Log in comes back to it, to continue as yourself; Continue as guest watches', async ({ browser }) => {
  test.setTimeout(120_000);
  const owner = await browser.newContext({ storageState: ownerState });
  const link = await makeFullLink(await owner.newPage());

  // The guest from the test above, at a desktop size, signed out.
  const ctx = await browser.newContext({ ...desktop, storageState: { cookies: [], origins: [] } });
  await ctx.addInitScript(clsInit);
  const dp = await ctx.newPage();
  await dp.goto(link);
  await expectOneCardOfThree(dp);
  await toggleWithoutShift(dp, 'desktop');

  // Log in → the sign-in page, whose next is this join page.
  await Promise.all([dp.waitForURL(/\/login\?next=/), dp.locator('#shared-login').click()]);
  expect(new URL(dp.url()).searchParams.get('next')).toBe(new URL(link).pathname);
  await dp.fill('#muster-email', guestEmail);
  await dp.fill('#muster-password', guestPW);
  await Promise.all([dp.waitForURL(link), dp.click('button[type=submit]')]);

  // Back on the join page, signed in: Continue as them, and the guest choice.
  await expect(dp.locator('#shared-join :is(a, button):visible')).toHaveText(['Continue as Example Guest', 'Continue as guest']);
  await expect(dp.locator('#shared-login, #shared-signup, #shared-join-form')).toHaveCount(0);
  await Promise.all([dp.waitForURL(/\/shared\/\d+$/), dp.locator('#shared-continue').click()]);
  await expect(dp.locator('#mv-log')).toContainText('Guest-visible reply about the login page', { timeout: 15_000 });
  await expect(dp.locator('#share-note')).toContainText('You can watch and type in this session until');

  // Continue as guest, at this size too: the read-only watch page.
  const anon = await browser.newContext({ ...desktop, storageState: { cookies: [], origins: [] } });
  const ap = await anon.newPage();
  await ap.goto(link);
  await Promise.all([ap.waitForURL(/\/w\/[A-Za-z0-9_-]{43}\/watch$/), ap.locator('#shared-watch').click()]);
  await expect(ap.locator('#mv-log')).toContainText('Guest-visible reply about the login page', { timeout: 15_000 });
  await expect(ap.locator('#mv-input, #mv-send, textarea')).toHaveCount(0);
  await anon.close();
  await ctx.close();
  await owner.close();
});

test('a join page without JavaScript: Sign up and Back are links, and the account is made', async ({ browser }) => {
  test.setTimeout(120_000);
  const owner = await browser.newContext({ storageState: ownerState });
  const link = await makeFullLink(await owner.newPage());

  const ctx = await browser.newContext({ javaScriptEnabled: false, storageState: { cookies: [], origins: [] } });
  const np = await ctx.newPage();
  await np.goto(link);
  await expectOneCardOfThree(np);
  await Promise.all([np.waitForURL(link + '?signup=1'), np.locator('#shared-signup').click()]);
  await expect(np.locator('#shared-join #join-name')).toBeVisible();
  await expect(np.locator('#shared-join-choices')).toBeHidden();
  await Promise.all([np.waitForURL(link), np.locator('#shared-join-back').click()]);
  await expectOneCardOfThree(np);
  await Promise.all([np.waitForURL(link + '?signup=1'), np.locator('#shared-signup').click()]);
  await np.fill('#join-name', 'Example Scriptless');
  await np.fill('#join-email', 'noscript-' + guestEmail);
  await np.fill('#join-password', guestPW);
  await np.fill('#join-password2', guestPW);
  await Promise.all([np.waitForURL(/\/shared\/\d+$/), np.locator('#shared-join-form button[type="submit"]').click()]);
  await expect(np.locator('#share-note')).toContainText('You can watch and type in this session until');

  // The owner's Share page names them as the link's account.
  const op = await owner.newPage();
  await op.goto(browserURL + `/session-shares?host=${encodeURIComponent(host)}&session=main`);
  await expect(op.locator('#session-share-links [data-share-link]', { hasText: 'Example Scriptless' })).toHaveCount(1);
  await ctx.close();
  await owner.close();
});
