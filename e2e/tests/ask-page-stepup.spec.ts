import { execFileSync } from 'node:child_process';
import crypto from 'node:crypto';
import path from 'node:path';
import { BrowserContext, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { askStepUpBrowserPort, askStepUpGotruePort, askStepUpMainPort, dsn, e2eRoot, gotrueSecret, repoRoot, versionA } from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';
import { authenticator, credentialIds } from '../lib/webauthn';
import { landedHome } from '../lib/nav';

// A CHIEF'S APPROVAL CARD ANSWERED ON ITS OWN PAGE (/asks/asks/<id>) ON A STALE
// SIGN-IN, confirmed with a PASSKEY, against a gotrue-mode muster and its own
// real GoTrue with passkeys on, in a phone-sized browser with a virtual
// authenticator.
//
// The card's answer needs a fresh sign-in (internal/api dispatch_approval.go),
// so its page draws the answer form data-step-up-form and the "Confirm it's
// you" dialog. A tap on "Approve and start" must open the dialog and run the
// passkey ceremony WITHOUT the page navigating — nothing is posted until the
// passkey confirms — and then the answer lands, once.
//
// 🔴 REGRESSION TEST: before the fix, the ask page's own submit listener
// (askPageScript) posted the answer in place at the same moment the step-up
// form script opened the dialog; the server refused it with a redirect to the
// step-up notice, the page followed that redirect, and the reload killed the
// passkey ceremony — every tap posted an answer and fetched passkey options,
// and the card could never be approved from its page.
//
// The card is a fixture row (e2e/askstepupfix); every value is invented.

const compose = path.join(e2eRoot, 'gotrue', 'compose.yml');
const project = `muster-e2e-gotrue-${askStepUpGotruePort}`;
const composeEnv = {
  ...process.env,
  MUSTER_E2E_GOTRUE_PROJECT: project,
  MUSTER_E2E_GOTRUE_PORT: String(askStepUpGotruePort),
  MUSTER_E2E_GOTRUE_SITE: `http://localhost:${askStepUpBrowserPort}`,
  MUSTER_E2E_GOTRUE_PASSKEYS: 'true',
};
const browserURL = `http://localhost:${askStepUpBrowserPort}`;
const gotrueURL = `http://127.0.0.1:${askStepUpGotruePort}`;
const stamp = Date.now().toString(36);
const adminEmail = `askstepup-admin-${stamp}@example.com`;
const adminPW = 'e2e-askstepup-password-not-a-real-one';
const approve = 'Approve and start';

let server: Running | undefined;
let cardID = '';

test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

const dbEnv = () => ({ ...process.env, DATABASE_URL: dsn });
const serverEnv = () => ({ ...dbEnv(), MUSTER_PUBLIC_URL: browserURL, MUSTER_GOTRUE_URL: gotrueURL, MUSTER_GOTRUE_JWT_SECRET: gotrueSecret });
const fix = (...args: string[]) => execFileSync('go', ['run', './e2e/askstepupfix', ...args], { cwd: repoRoot, env: dbEnv() }).toString().trim();

test.beforeAll(async () => {
  test.setTimeout(300_000);
  execFileSync('docker', ['compose', '-f', compose, 'up', '-d', '--wait'], { env: composeEnv, stdio: 'inherit' });
  execFileSync('go', ['run', './e2e/seed', '--accounts-only'], { cwd: repoRoot, stdio: 'inherit', env: dbEnv() });
  server = await startServer(versionA, askStepUpMainPort, {
    MUSTER_AUTH_MODE: 'gotrue',
    MUSTER_DIRECT_CLIENTS: '1', // the browser reaches muster directly
    MUSTER_GOTRUE_URL: gotrueURL,
    MUSTER_GOTRUE_JWT_SECRET: gotrueSecret,
    MUSTER_BROWSER_PORT: String(askStepUpBrowserPort),
    MUSTER_PUBLIC_URL: browserURL,
    // The chief's dispatch store (approval cards and their holds).
    MUSTER_PLUGINS: '1',
    MUSTER_TASK_ROUTING: '1',
  });
});

test.afterAll(async () => {
  try {
    if (cardID) fix('clear', '1', cardID);
    await server?.stop();
    execFileSync('docker', ['compose', '-f', compose, 'down', '-v'], { env: composeEnv, stdio: 'inherit' });
  } finally {
    // The admin (user 1) ends this file having had a passkey, which the
    // account keeps as a record (migration 0189); cleared, then the accounts
    // reset, so the next spec sharing the e2e database starts clean.
    execFileSync('go', ['run', './e2e/stepupfix', 'unmark', '1'], { cwd: repoRoot, env: dbEnv() });
    execFileSync('go', ['run', './e2e/seed', '--accounts-only'], { cwd: repoRoot, stdio: 'inherit', env: dbEnv() });
  }
});

// makeStale re-signs the access cookie as the same session signed in 13 hours
// ago (mirror-stepup.spec.ts explains why this IS the token GoTrue would mint).
async function makeStale(ctx: BrowserContext) {
  const c = (await ctx.cookies(browserURL)).find((k) => k.name === 'muster_at');
  expect(c, 'a session cookie').toBeTruthy();
  const claims = JSON.parse(Buffer.from(c!.value.split('.')[1], 'base64url').toString('utf8'));
  const now = Math.floor(Date.now() / 1000);
  claims.amr = [{ method: 'password', timestamp: now - 13 * 3600 }];
  claims.exp = now + 600;
  const h = Buffer.from(JSON.stringify({ alg: 'HS256', typ: 'JWT' })).toString('base64url');
  const p = Buffer.from(JSON.stringify(claims)).toString('base64url');
  const s = crypto.createHmac('sha256', gotrueSecret).update(h + '.' + p).digest('base64url');
  await ctx.addCookies([{ name: 'muster_at', value: `${h}.${p}.${s}`, url: browserURL, httpOnly: true, secure: true, sameSite: 'Lax' }]);
}

async function claimAndSignIn(page: Page) {
  const link = execFileSync(serverBinary(versionA), ['invite', '--claim-admin'], { env: serverEnv() }).toString().trim();
  await page.goto(link);
  await page.fill('#claim-email', adminEmail);
  await page.fill('#claim-password', adminPW);
  await page.fill('#claim-password2', adminPW);
  await Promise.all([page.waitForURL(landedHome(browserURL)), page.click('button[type=submit]')]);
}

test('a stale tap on an approval card\'s page asks for the passkey without leaving the page, then the answer lands once', async ({ page, context }) => {
  test.setTimeout(180_000);
  const auth = await authenticator(page);
  await claimAndSignIn(page);
  // A fresh sign-in adds the account's first passkey.
  await page.goto(browserURL + '/account/passkeys');
  await page.locator('#passkey-add').click();
  await expect(page.locator('#passkey-list [data-passkey-id]'), 'the new passkey is listed').toHaveCount(1);
  expect(await credentialIds(auth), 'the authenticator holds the passkey').toHaveLength(1);

  cardID = fix('card', '1');
  expect(cardID).toMatch(/^\d+$/);
  const askPath = `/asks/asks/${cardID}`;
  await makeStale(context);

  // Every answer post and every passkey-options request, in order.
  const seen: string[] = [];
  page.on('request', (r) => {
    const u = new URL(r.url());
    if (r.method() !== 'POST') return;
    if (u.pathname === askPath + '/answer') seen.push('answer');
    if (u.pathname === '/auth/confirm/passkey/options') seen.push('options');
  });

  await page.goto(browserURL + askPath);
  const form = page.locator('form#ask-answer');
  await expect(form, 'the card\'s answer form is a step-up form').toHaveAttribute('data-step-up-form', '');
  // A mark on THIS document: a navigation (a reload included) drops it.
  await page.evaluate(() => { (window as unknown as { __askStepUpMark: string }).__askStepUpMark = 'kept'; });

  const options = page.waitForResponse((r) => new URL(r.url()).pathname === '/auth/confirm/passkey/options');
  await form.locator(`[name="option"][value="${approve}"]`).tap();
  const dialog = page.locator('#term-confirm');
  await expect(dialog, 'the stale tap asks "Confirm it\'s you" in place').toBeVisible();
  await options;
  const passkey = page.locator('#term-confirm-passkey');
  await expect(passkey, 'the dialog offers the passkey').toBeVisible();
  await expect(passkey).not.toHaveAttribute('aria-disabled', 'true');
  // 🔴 THE BUG'S OBSERVABLES: nothing was posted while the dialog asks, and
  // the page did not navigate under it.
  expect(seen, 'no answer was posted before the passkey confirmed').toEqual(['options']);
  expect(await page.evaluate(() => (window as unknown as { __askStepUpMark?: string }).__askStepUpMark), 'the page did not navigate').toBe('kept');
  expect(new URL(page.url()).pathname).toBe(askPath);

  // The passkey confirms; the SAME answer is then posted, once.
  const answered = page.waitForResponse((r) => new URL(r.url()).pathname === askPath + '/answer' && r.request().method() === 'POST');
  await passkey.tap();
  const res = await answered;
  expect(res.status(), 'the answer is taken (the redirect to the settled card)').toBe(303);
  await expect(dialog).toBeHidden();
  await expect.poll(() => JSON.parse(fix('ask', '1', cardID)), { message: 'the card is answered with the tapped option' }).toEqual({ status: 'answered', answer: approve });
  expect(seen.filter((s) => s === 'answer'), 'one answer post in all').toHaveLength(1);
});
