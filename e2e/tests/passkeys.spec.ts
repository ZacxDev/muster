import { execFileSync } from 'node:child_process';
import crypto from 'node:crypto';
import path from 'node:path';
import type { BrowserContext, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import {
  dsn, e2eRoot, gotrueSecret, passkeysBrowserPort, passkeysGotruePort, passkeysMainPort, repoRoot, versionA, versionTerm,
} from '../lib/env';
import { gotrueSkewEnv, outliveAccessToken } from '../lib/gotrue';
import { serverBinary, startServer, Running } from '../lib/server';
import { authenticator, credentialCount, credentialIds, recordWebAuthn, setUserVerified, toB64url, WebAuthnRecord } from '../lib/webauthn';
import { landedHome } from '../lib/nav';

// expectAgentPageHome: a sign-in landed on `/`, which — with no chief, and the
// Agents list page retired — opens an agent's own page (the session the user
// opened last, else the sidebar's first row; internal/api/nav_agents.go
// homeTarget). Asserted on the page the redirect produced, before any
// navigation: the page must DRAW that agent's conversation, not a blank main
// area.
async function expectAgentPageHome(page: Page, why: string) {
  await expect(page, why).toHaveURL(/\/agents\/[^/?]+(\?session=\d+(&from=list)?)?$/);
  await expect(page.locator('#chat-log'), `${why}: the agent's conversation is drawn`).toBeVisible();
}


// Passkeys, end to end: Chromium's VIRTUAL AUTHENTICATOR (CDP WebAuthn domain)
// against the REAL GoTrue image with GOTRUE_PASSKEY_ENABLED, through muster's
// proxy. Unlike the Go tests' fake, every signature here is real and GoTrue
// verifies it — this is where the cryptography is exercised.
//
// The authenticator is an internal (platform) CTAP2 one with resident keys and
// user verification, auto-confirming presence — a phone's or laptop's built-in
// passkey store, minus the human. Each browser context gets its own, so the
// admin's and the member's passkeys never meet.
//
// ⚠ One step outlives an access token (JWT_EXP 5 s + the e2e build's 1 s
// verifier skew, as gotrue-login.spec.ts; e2e/lib/gotrue.ts) to prove a PASSKEY
// session refreshes like a password one. muster's refresh code is the same for
// both (resolveGoTrueSession does not ask how a session began); what only this
// spec covers is the refresh token's provenance: the one GoTrue's passkey grant
// issued, which passkeys.go wrote into muster_rt.

const compose = path.join(e2eRoot, 'gotrue', 'compose.yml');
const project = `muster-e2e-gotrue-${passkeysGotruePort}`;
const browserURL = `http://localhost:${passkeysBrowserPort}`;
const gotrueURL = `http://127.0.0.1:${passkeysGotruePort}`;
const composeEnv = {
  ...process.env,
  MUSTER_E2E_GOTRUE_PROJECT: project,
  MUSTER_E2E_GOTRUE_PORT: String(passkeysGotruePort),
  MUSTER_E2E_GOTRUE_SITE: browserURL,
  MUSTER_E2E_GOTRUE_PASSKEYS: 'true',
};
const viewport = { width: 412, height: 915 };
const adminEmail = `pk-admin-${Date.now()}@example.com`;
const adminPW = 'e2e-admin-password-not-a-real-one';
const noUV = 'did not verify you';
// The sign-in page's words (internal/api: PasskeyNotUsedNote, PasskeyUnknownRefusal).
const notUsed = 'No passkey was used. You can try again, use a passkey from your phone, or sign in with your password. ' +
  'If a password manager opened instead, choose its option to use your browser, a phone or a security key.';
const unknownCred = 'That passkey is no longer registered here. Sign in with your password, then add a new passkey under Account → Passkeys.';

let server: Running | undefined;

test.use({ viewport, storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(240_000);
  execFileSync('docker', ['compose', '-f', compose, 'up', '-d', '--wait'], { env: composeEnv, stdio: 'inherit' });
  const health = await fetch(gotrueURL + '/health');
  expect(health.status, 'the real GoTrue is up').toBe(200);
  expect(((await health.json()) as { version?: string }).version).toBe('v2.197.0');
  const settings = (await (await fetch(gotrueURL + '/settings')).json()) as { passkeys_enabled?: boolean };
  expect(settings.passkeys_enabled, 'GoTrue has passkeys on (GOTRUE_PASSKEY_ENABLED)').toBe(true);
  execFileSync('go', ['run', './e2e/seed', '--accounts-only'], {
    cwd: repoRoot, stdio: 'inherit', env: { ...process.env, DATABASE_URL: dsn },
  });
  server = await startServer(versionTerm, passkeysMainPort, {
    ...gotrueSkewEnv,
    MUSTER_AUTH_MODE: 'gotrue',
    // This rig's GoTrue allows 1000 passkey prompts per address (e2e/gotrue/compose.yml); so does muster.
    MUSTER_PASSKEY_SIGNIN_OPTIONS_LIMIT: '1000',
    MUSTER_DIRECT_CLIENTS: '1', // the browser reaches muster directly
    MUSTER_GOTRUE_URL: gotrueURL,
    MUSTER_GOTRUE_JWT_SECRET: gotrueSecret,
    MUSTER_BROWSER_PORT: String(passkeysBrowserPort),
    MUSTER_PUBLIC_URL: browserURL,
  });
});

test.afterAll(async () => {
  await server?.stop();
  execFileSync('docker', ['compose', '-f', compose, 'down', '-v'], { env: composeEnv, stdio: 'inherit' });
});

async function session(ctx: BrowserContext): Promise<{ at?: string; rt?: string }> {
  const cs = await ctx.cookies(browserURL);
  return { at: cs.find((c) => c.name === 'muster_at')?.value, rt: cs.find((c) => c.name === 'muster_rt')?.value };
}

async function addPasskey(page: Page): Promise<void> {
  await expect(page.locator('#passkey-add')).toBeVisible();
  const before = await page.locator('#passkey-list [data-passkey-id]').count();
  await page.locator('#passkey-add').click();
  await expect(page.locator('#passkey-list [data-passkey-id]'), 'the new passkey is listed').toHaveCount(before + 1);
}

// The WebAuthn user handle GoTrue registers: the base64url of the subject's text.
function userHandleOf(ctxCookies: { name: string; value: string }[]): string {
  const at = ctxCookies.find((c) => c.name === 'muster_at')!.value;
  const sub = String(JSON.parse(Buffer.from(at.split('.')[1], 'base64url').toString()).sub);
  return Buffer.from(sub).toString('base64url');
}

// signals is the Signal API calls named name the page made since event from.
function signals(rec: WebAuthnRecord, name: string, from = 0): unknown[] {
  return rec.events.slice(from).filter((e) => e.kind === 'signal' && e.name === name).map((e) => e.arg);
}

// adminGetsAFreshPasskey gives the signed-in admin a passkey on this page's
// authenticator. The admin's passkey from the first test lives on an
// authenticator that is gone, and an account that has a passkey adds another
// only with a proof (internal/api passkey_enrol.go): so the old ones are
// removed straight at GoTrue's admin API (a service_role token signed with the
// e2e secret, as muster's own admin calls are) and the account's record
// cleared as a password reset would (stepupfix unmark), then the password
// adds this one as the account's first factor. A passkey the password added
// cannot vouch for an admin page's change (internal/api admin_proof.go), so
// its record is then marked vouched at GoTrue, as a passkey the admin's phone
// confirmed would be.
async function adminGetsAFreshPasskey(page: Page): Promise<void> {
  const at = (await page.context().cookies(browserURL)).find((c) => c.name === 'muster_at')!.value;
  const claims = JSON.parse(Buffer.from(at.split('.')[1], 'base64url').toString());
  const now = Math.floor(Date.now() / 1000);
  const enc = (o: unknown) => Buffer.from(JSON.stringify(o)).toString('base64url');
  const head = enc({ alg: 'HS256', typ: 'JWT' });
  const body = enc({ sub: 'muster-server', iss: claims.iss, role: 'service_role', iat: now, exp: now + 60 });
  const admin = `${head}.${body}.${crypto.createHmac('sha256', gotrueSecret).update(head + '.' + body).digest('base64url')}`;
  const base = `${gotrueURL}/admin/users/${encodeURIComponent(String(claims.sub))}/passkeys`;
  const list = await fetch(base, { headers: { Authorization: 'Bearer ' + admin } });
  expect(list.status, "GoTrue's admin passkey list").toBe(200);
  for (const p of (await list.json()) as { id: string }[]) {
    await fetch(`${base}/${encodeURIComponent(p.id)}`, { method: 'DELETE', headers: { Authorization: 'Bearer ' + admin } });
  }
  // muster's records of the removed passkeys go with them, as a reset's do.
  const cleared = await fetch(`${gotrueURL}/admin/users/${encodeURIComponent(String(claims.sub))}`, {
    method: 'PUT',
    headers: { Authorization: 'Bearer ' + admin, 'Content-Type': 'application/json' },
    body: JSON.stringify({ app_metadata: { muster_passkeys: null } }),
  });
  expect(cleared.status, "the removed passkeys' records cleared").toBe(200);
  execFileSync('go', ['run', './e2e/stepupfix', 'unmark', '1'], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } });
  await page.goto(browserURL + '/account/passkeys');
  await addPasskey(page);
  const user = `${gotrueURL}/admin/users/${encodeURIComponent(String(claims.sub))}`;
  const got = await fetch(user, { headers: { Authorization: 'Bearer ' + admin } });
  expect(got.status, "GoTrue's admin user read").toBe(200);
  const records = (((await got.json()) as { app_metadata?: Record<string, unknown> }).app_metadata?.muster_passkeys ?? {}) as Record<string, Record<string, unknown>>;
  expect(Object.keys(records).length, 'the added passkey is recorded').toBe(1);
  for (const id of Object.keys(records)) records[id] = { ...records[id], vouched: true };
  const put = await fetch(user, {
    method: 'PUT',
    headers: { Authorization: 'Bearer ' + admin, 'Content-Type': 'application/json' },
    body: JSON.stringify({ app_metadata: { muster_passkeys: records } }),
  });
  expect(put.status, 'the record marked vouched').toBe(200);
}

// adminProves confirms with the admin's passkey on Account → Passkeys
// (?confirm=1): the proof the admin pages take for a sensitive change
// (internal/api admin_proof.go). The options are fetched when the button is
// reached for, and the prompt runs in the tap.
async function adminProves(page: Page): Promise<void> {
  await page.goto(browserURL + '/account/passkeys?confirm=1');
  const btn = page.locator('#passkey-proof-passkey');
  await expect(btn).toBeVisible();
  const opts = page.waitForResponse((r) => new URL(r.url()).pathname === '/account/passkeys/proof/options');
  await btn.dispatchEvent('pointerdown');
  await opts;
  await btn.click();
  await expect(page.locator('#passkey-status')).toContainText('Confirmed.');
}

async function signOut(page: Page): Promise<void> {
  await page.goto(browserURL + '/account');
  await Promise.all([page.waitForURL(/\/login$/), page.getByRole('button', { name: 'Sign out', exact: true }).click()]);
}

test('add a passkey, sign in with it, outlive the access token, sign out everywhere (real GoTrue, virtual authenticator)', async ({ page, browser }) => {
  test.setTimeout(180_000);
  const auth = await authenticator(page);

  // The admin claims the account (password: it stays mandatory).
  const claim = execFileSync(serverBinary(versionA), ['invite', '--claim-admin'], {
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_PUBLIC_URL: browserURL, MUSTER_GOTRUE_URL: gotrueURL, MUSTER_GOTRUE_JWT_SECRET: gotrueSecret },
  }).toString().trim();
  await page.goto(claim);
  await page.fill('#claim-email', adminEmail);
  await page.fill('#claim-password', adminPW);
  await page.fill('#claim-password2', adminPW);
  await Promise.all([page.waitForURL(landedHome(browserURL)), page.click('button[type=submit]')]);

  // Account → Passkeys → add one on this device (the sign-in was just now:
  // no password re-ask).
  await page.goto(browserURL + '/account');
  await Promise.all([page.waitForURL(browserURL + '/account/passkeys'), page.locator('#account-passkeys').click()]);
  await expect(page.locator('#passkey-none')).toBeVisible();
  await addPasskey(page);
  await expect(page.locator('#passkey-reauth')).toBeHidden();
  expect(await credentialCount(auth), 'the authenticator holds one (resident) credential').toBe(1);
  // The virtual authenticator's credential is not backed up: device-only.
  await expect(page.locator('#passkey-list [data-passkey-synced]')).toHaveText('this device only');

  // Sign out, then sign in with the passkey: no email, no password.
  await signOut(page);
  await expect(page.locator('#passkey-signin')).toBeVisible();
  await Promise.all([page.waitForURL(landedHome(browserURL)), page.locator('#passkey-signin').click()]);
  await expectAgentPageHome(page, 'landing on / after a passkey sign-in (no chief: an agent page)');
  const cs = await page.context().cookies(browserURL);
  for (const name of ['muster_at', 'muster_rt']) {
    const c = cs.find((x) => x.name === name);
    expect(c && c.httpOnly && c.secure && c.sameSite === 'Lax', `${name} is set HttpOnly + Secure + Lax`).toBeTruthy();
  }

  // Outlive the access token: the PASSKEY session refreshes server-side.
  await page.goto(browserURL + '/tasks');
  const before = (await session(page.context())).at;
  await outliveAccessToken(before!);
  await page.reload();
  await expect(page).toHaveURL(browserURL + '/tasks');
  await expect(page.locator('#fab-tasks')).toBeVisible();
  expect((await session(page.context())).at, 'served on a REFRESHED access token').not.toBe(before);

  // Sign out everywhere ends the passkey session: its cookies, replayed, open nothing.
  const held = await page.context().cookies(browserURL);
  await page.goto(browserURL + '/account');
  await Promise.all([page.waitForURL(/\/login$/), page.getByRole('button', { name: 'Sign out everywhere' }).click()]);
  const replay = await browser.newContext({ viewport });
  await replay.addCookies(held);
  const rp = await replay.newPage();
  await rp.goto(browserURL + '/tasks');
  await expect(rp, 'the passkey session after sign-out-everywhere').toHaveURL(/\/login/);
  await replay.close();
});

test('a member: invite → passkey offer; no-UV and disabled refused; a reset keeps the passkey unless the box is ticked (real GoTrue)', async ({ page, browser }) => {
  test.setTimeout(180_000);
  const memberEmail = `pk-member-${Date.now()}@example.com`;
  const memberPW = 'e2e-member-password-not-a-real-one';

  // The admin (claimed by the test above) signs in with the password, and
  // gets a passkey on this test's authenticator: a reset link for the member
  // (who adds a passkey below) takes the admin's proof.
  await authenticator(page);
  await page.goto(browserURL + '/login');
  await page.fill('#muster-email', adminEmail);
  await page.fill('#muster-password', adminPW);
  await Promise.all([page.waitForURL(landedHome(browserURL)), page.click('button[type=submit]')]);
  await adminGetsAFreshPasskey(page);
  await page.goto(browserURL + '/admin/invites');
  await page.getByRole('button', { name: 'Create link' }).click();
  const link = await page.locator('#once-link').inputValue();

  // The member redeems it in its own browser, and lands on the passkey offer.
  const mctx = await browser.newContext({ viewport });
  const mp = await mctx.newPage();
  const rec = await recordWebAuthn(mp, 'stub');
  const mauth = await authenticator(mp);
  await mp.goto(link);
  await mp.fill('#invite-email', memberEmail);
  await mp.fill('#invite-password', memberPW);
  await mp.fill('#invite-password2', memberPW);
  await Promise.all([mp.waitForURL(browserURL + '/account/passkeys?welcome=1'), mp.getByRole('button', { name: 'Create account' }).click()]);
  await expect(mp.locator('#passkey-welcome')).toBeVisible();
  await expect(mp.locator('#passkey-skip')).toHaveAttribute('href', '/');
  await addPasskey(mp);
  await signOut(mp);

  // 🔴 muster's UV GUARD, with real crypto. The options are rewritten in
  // flight to userVerification "discouraged" and the authenticator stops
  // verifying, so the browser makes a correctly SIGNED assertion with UV=0 —
  // which GoTrue (UV "preferred") would accept. muster refuses it.
  await mauth.cdp.send('WebAuthn.setUserVerified', { authenticatorId: mauth.id, isUserVerified: false });
  let inFlight = 0, handled = 0;
  await mp.route('**/auth/passkey/options', async (route) => {
    inFlight++;
    try {
      const resp = await route.fetch();
      const body = await resp.json();
      body.options.userVerification = 'discouraged';
      await route.fulfill({ response: resp, json: body });
    } finally {
      inFlight--; handled++;
    }
  });
  const beforeReload = rec.events.length;
  await mp.reload(); // the page prefetches its options: fetch them through the route
  await expect.poll(() => rec.events.slice(beforeReload).some((e) => e.kind === 'get' && e.mediation === 'conditional'),
    'the reloaded page armed autofill').toBe(true);
  await expect.poll(() => inFlight, 'the reloaded page\'s options handlers finished').toBe(0);
  const beforeClick = rec.events.length, handledAtClick = handled;
  await mp.locator('#passkey-signin').click();
  await expect(mp.locator('#passkey-signin-status')).toContainText(noUV);
  await expect(mp).toHaveURL(/\/login/);
  expect((await session(mctx)).at, 'no session for a no-UV assertion').toBeUndefined();
  // The refused verify spent the challenge, so the page re-arms with a new
  // prefetch through the route, which the restarted autofill request waits
  // on. A reload while a handler is mid-fetch cancels its request, and the
  // handler's fulfill then throws "Route is already handled". So wait for the
  // new autofill request to be pending (its options were answered) and for
  // every handler to finish, then unroute.
  await expect.poll(() => rec.events.slice(beforeClick).some((e) => e.kind === 'get' && e.mediation === 'conditional'),
    'the page re-armed autofill').toBe(true);
  await expect.poll(() => handled - handledAtClick, 'the new prefetch went through the route').toBeGreaterThanOrEqual(1);
  await expect.poll(() => inFlight, 'every options handler finished').toBe(0);
  await mp.unrouteAll({ behavior: 'wait' });

  // With muster's own options (UV required) a non-verifying authenticator
  // cannot even produce an assertion: refused in the browser.
  // The browser's NotAllowedError is worded neutrally — no "cancelled".
  await mp.reload();
  await mp.locator('#passkey-signin').click();
  await expect(mp.locator('#passkey-signin-status')).toHaveText(notUsed);
  await expect(mp).toHaveURL(/\/login/);
  expect((await session(mctx)).at).toBeUndefined();

  // CONTROL: verifying again, the same passkey signs in.
  await mauth.cdp.send('WebAuthn.setUserVerified', { authenticatorId: mauth.id, isUserVerified: true });
  await mp.reload();
  await Promise.all([mp.waitForURL(landedHome(browserURL)), mp.locator('#passkey-signin').click()]);
  await signOut(mp);

  // The admin disables the member: the passkey is refused.
  await page.goto(browserURL + '/admin/users');
  const row = page.locator(`[data-user-email="${memberEmail}"]`);
  await row.getByRole('button', { name: 'Disable' }).click();
  await expect(page.locator(`[data-user-email="${memberEmail}"] [data-user-state]`)).toHaveText('disabled');
  await mp.reload();
  await mp.locator('#passkey-signin').click();
  await expect(mp.locator('#passkey-signin-status')).toContainText('not accepted');
  await expect(mp).toHaveURL(/\/login/);

  // Enabled again, then a reset with "Also remove all my passkeys" left
  // unticked (the default): the passkey is KEPT, and still signs in against
  // the real GoTrue (whose admin password change does not touch passkeys).
  await page.locator(`[data-user-email="${memberEmail}"]`).getByRole('button', { name: 'Enable' }).click();
  await expect(page.locator(`[data-user-email="${memberEmail}"] [data-user-state]`)).toHaveText('active');
  await adminProves(page);
  await page.goto(browserURL + '/admin/users');
  await page.locator(`[data-user-email="${memberEmail}"]`).getByRole('button', { name: 'Reset link' }).click();
  await mp.goto(await page.locator('#once-link').inputValue());
  await expect(mp.locator('#reset-remove-passkeys'), 'the box is offered, unticked').not.toBeChecked();
  await mp.fill('#reset-password', 'e2e-member-kept-password-not-real');
  await mp.fill('#reset-password2', 'e2e-member-kept-password-not-real');
  await Promise.all([mp.waitForURL(browserURL + '/account?reset=1&passkeys=kept'), mp.getByRole('button', { name: 'Set password' }).click()]);
  await expect(mp.getByRole('status')).toContainText('Your passkeys were kept and still sign you in.');
  await mp.goto(browserURL + '/account/passkeys');
  await expect(mp.locator('[data-passkey-id]'), 'an unticked reset kept the passkey').toHaveCount(1);
  await signOut(mp);
  await Promise.all([mp.waitForURL(landedHome(browserURL)), mp.locator('#passkey-signin').click()]);
  await signOut(mp);

  // Reset again WITH the box ticked: the reset deletes the member's passkeys,
  // so the credential still on the device is refused by GoTrue.
  await page.goto(browserURL + '/admin/users');
  await adminProves(page);
  await page.goto(browserURL + '/admin/users');
  await page.locator(`[data-user-email="${memberEmail}"]`).getByRole('button', { name: 'Reset link' }).click();
  const resetLink = await page.locator('#once-link').inputValue();
  await mp.goto(resetLink);
  await mp.fill('#reset-password', 'e2e-member-new-password-not-real');
  await mp.fill('#reset-password2', 'e2e-member-new-password-not-real');
  await mp.check('#reset-remove-passkeys');
  const beforeReset = rec.events.length;
  await Promise.all([mp.waitForURL(browserURL + '/account?reset=1&passkeys=1'), mp.getByRole('button', { name: 'Set password' }).click()]);
  await expect(mp.getByRole('status')).toContainText('Your passkey was removed.');
  // The page the reset lands on tells the password manager the account has
  // no passkeys now (signalAllAcceptedCredentials with the empty set).
  await expect.poll(() => signals(rec, 'signalAllAcceptedCredentials', beforeReset)).toEqual([
    { rpId: 'localhost', userId: userHandleOf(await mctx.cookies(browserURL)), allAcceptedCredentialIds: [] },
  ]);
  await mp.goto(browserURL + '/account/passkeys');
  await expect(mp.locator('#passkey-none'), 'the reset removed the passkey').toBeVisible();
  await signOut(mp);
  expect(await credentialCount(mauth), 'CONTROL: the device still holds the credential').toBe(1);
  // GoTrue refuses it, and muster can show it is not the account's (it has
  // none): the page says so and tells the password manager to drop it.
  const beforeUnknown = rec.events.length;
  await mp.locator('#passkey-signin').click();
  await expect(mp.locator('#passkey-signin-status')).toHaveText(unknownCred);
  await expect(mp).toHaveURL(/\/login/);
  await expect.poll(() => signals(rec, 'signalUnknownCredential', beforeUnknown)).toEqual([
    { rpId: 'localhost', credentialId: toB64url((await credentialIds(mauth))[0]) },
  ]);
  await mctx.close();
});

test('autofill signs in; a button or the password form aborts a pending autofill; the phone button asks for hybrid; the Signal API hears every change, and its absence breaks nothing (real GoTrue, virtual authenticator)', async ({ page, browser }) => {
  test.setTimeout(180_000);
  const email = `pk-autofill-${Date.now()}@example.com`;
  const pw = 'e2e-autofill-password-not-a-real-one';

  // The admin (claimed by the first test) makes an invite — and gets a
  // passkey on this test's authenticator: removing the member's passkeys
  // below takes the admin's proof (internal/api admin_proof.go).
  await authenticator(page);
  await page.goto(browserURL + '/login');
  await page.fill('#muster-email', adminEmail);
  await page.fill('#muster-password', adminPW);
  await Promise.all([page.waitForURL(landedHome(browserURL)), page.click('button[type=submit]')]);
  await adminGetsAFreshPasskey(page);
  await page.goto(browserURL + '/admin/invites');
  await page.getByRole('button', { name: 'Create link' }).click();
  const link = await page.locator('#once-link').inputValue();

  const mctx = await browser.newContext({ viewport });
  const mp = await mctx.newPage();
  const rec = await recordWebAuthn(mp, 'stub');
  const mauth = await authenticator(mp);
  await mp.goto(link);
  await mp.fill('#invite-email', email);
  await mp.fill('#invite-password', pw);
  await mp.fill('#invite-password2', pw);
  await Promise.all([mp.waitForURL(browserURL + '/account/passkeys?welcome=1'), mp.getByRole('button', { name: 'Create account' }).click()]);
  await addPasskey(mp);

  // The passkeys page tells the password manager the account's whole set and
  // its name: rpId, the user handle GoTrue registered, the one credential id.
  const handle = userHandleOf(await mctx.cookies(browserURL));
  const cred = toB64url((await credentialIds(mauth))[0]);
  await expect.poll(() => signals(rec, 'signalAllAcceptedCredentials').at(-1)).toEqual(
    { rpId: 'localhost', userId: handle, allAcceptedCredentialIds: [cred] });
  await expect.poll(() => signals(rec, 'signalCurrentUserDetails').at(-1)).toEqual(
    { rpId: 'localhost', userId: handle, name: email, displayName: email });

  // 1. AUTOFILL. The sign-in page's email field asks for passkeys, and its
  //    conditional request — answered at once by the virtual authenticator —
  //    signs in with no tap at all.
  rec.autofill = 'real';
  let from = rec.events.length;
  await signOut(mp);
  await mp.waitForURL(landedHome(browserURL));
  let gets = rec.events.slice(from).filter((e) => e.kind === 'get');
  expect(gets.map((g) => g.mediation), 'one request, the conditional one: no button was involved').toEqual(['conditional']);
  expect(gets[0].hasSignal, 'the conditional request can be aborted').toBe(true);
  expect(rec.events.slice(from).find((e) => e.kind === 'settle' && e.n === gets[0].n)).toMatchObject({ outcome: 'ok', id: cred });
  rec.autofill = 'hold';

  // 2. THE BUTTON DURING A PENDING AUTOFILL: the page aborts the conditional
  //    request BEFORE it starts the modal one, shows nothing for its own
  //    abort, and signs in.
  from = rec.events.length;
  await signOut(mp);
  await expect.poll(() => rec.events.slice(from).filter((e) => e.kind === 'get' && e.mediation === 'conditional').length,
    'the autofill request is pending').toBe(1);
  rec.statuses.length = 0;
  await Promise.all([mp.waitForURL(landedHome(browserURL)), mp.locator('#passkey-signin').click()]);
  let ev = rec.events.slice(from);
  const cond = ev.find((e) => e.kind === 'get' && e.mediation === 'conditional');
  const modalAt = ev.findIndex((e) => e.kind === 'get' && e.mediation === '');
  const abortAt = ev.findIndex((e) => e.kind === 'abort' && e.n === cond.n);
  expect(abortAt, 'the conditional request was aborted').toBeGreaterThanOrEqual(0);
  expect(modalAt, 'a modal request followed').toBeGreaterThan(abortAt);
  expect(ev[modalAt].conditionalPending, 'no conditional request was pending when the modal one began').toBe(false);
  expect(ev[modalAt].hints, 'the plain button sends no hints').toBeNull();
  // The abort showed nothing of its own: the status said only where the
  // button's sign-in had got to, in order (passkeySignInJS's stage notes).
  expect(rec.statuses.filter((t) => t !== ''), 'the abort showed nothing; the stages showed in order').toEqual([
    'Waiting for your passkey…',
    'Checking your passkey…',
    'Signed in. Opening muster…',
  ]);

  // 3. THE PHONE BUTTON: the same request, with hints ['hybrid'].
  await signOut(mp);
  from = rec.events.length;
  await Promise.all([mp.waitForURL(landedHome(browserURL)), mp.locator('#passkey-signin-phone').click()]);
  ev = rec.events.slice(from);
  const phoneGet = ev.find((e) => e.kind === 'get' && e.mediation === '');
  expect(phoneGet.hints).toEqual(['hybrid']);
  expect(phoneGet.conditionalPending, 'the phone button aborts the autofill request too').toBe(false);

  // 4. DISMISSED (the authenticator will not verify: NotAllowedError) — the
  //    neutral words, and still on the sign-in page.
  //    🔴 THE EDGE BUDGET: the edge rate-limits /login and the passkey routes
  //    together with the password POST, so one /login view plus one dismissed
  //    sheet makes ONE options request. Autofill and the button share the
  //    prefetched challenge (only one of them ever verifies it), and a sheet
  //    dismissed before any verify leaves it unspent, so the re-armed
  //    autofill reuses it.
  let optionsRequests = 0;
  const countOptions = (r: { method(): string; url(): string }) => {
    if (r.method() === 'POST' && new URL(r.url()).pathname === '/auth/passkey/options') optionsRequests++;
  };
  mp.on('request', countOptions);
  from = rec.events.length;
  await signOut(mp);
  await expect.poll(() => rec.events.slice(from).filter((e) => e.kind === 'get' && e.mediation === 'conditional').length,
    'the view armed autofill').toBeGreaterThanOrEqual(1);
  await setUserVerified(mauth, false);
  from = rec.events.length;
  await mp.locator('#passkey-signin').click();
  await expect(mp.locator('#passkey-signin-status')).toHaveText(notUsed);
  await expect(mp).toHaveURL(/\/login/);
  await expect.poll(() => rec.events.slice(from).some((e) => e.kind === 'get' && e.mediation === 'conditional'),
    'the dismissal re-armed autofill').toBe(true);
  mp.off('request', countOptions);
  expect(optionsRequests, 'options requests for one /login view plus one dismissed sheet').toBe(1);
  await setUserVerified(mauth, true);

  // 5. A PASSKEY THE ACCOUNT NO LONGER HAS: the admin removes the member's
  //    passkeys; signing in with the one still on the device is refused as
  //    unknown, and the page tells the password manager to drop it.
  await adminProves(page);
  await page.goto(browserURL + '/admin/users');
  await page.locator(`[data-user-email="${email}"]`).getByRole('button', { name: 'Remove passkeys' }).click();
  await expect(page.locator('#admin-passkeys-removed')).toBeVisible();
  from = rec.events.length;
  await mp.locator('#passkey-signin').click();
  await expect(mp.locator('#passkey-signin-status')).toHaveText(unknownCred);
  await expect.poll(() => signals(rec, 'signalUnknownCredential', from)).toEqual([{ rpId: 'localhost', credentialId: cred }]);
  await mctx.close();

  // 6. NO SIGNAL API (older browsers): the pages that call it work, and throw
  //    nothing.
  const actx = await browser.newContext({ viewport });
  const ap = await actx.newPage();
  const errors: string[] = [];
  ap.on('pageerror', (e) => errors.push(e.message));
  const arec = await recordWebAuthn(ap, 'absent');
  await authenticator(ap);
  await ap.goto(browserURL + '/login');
  expect(await ap.evaluate(() => typeof (window as any).PublicKeyCredential.signalAllAcceptedCredentials), 'CONTROL: the API is gone').toBe('undefined');
  await ap.fill('#muster-email', email);
  await ap.fill('#muster-password', pw);
  // 7. THE PASSWORD FORM'S SUBMIT aborts the pending autofill request. The
  //    double reports an abort only from the request's AbortSignal, which a
  //    navigation does not fire, so the abort seen is the page's own; it is
  //    reported synchronously in the submit, before the POST leaves.
  await expect.poll(() => arec.events.filter((e) => e.kind === 'get' && e.mediation === 'conditional').length,
    'the autofill request is pending').toBe(1);
  const pending = arec.events.find((e) => e.kind === 'get' && e.mediation === 'conditional');
  await Promise.all([ap.waitForURL(landedHome(browserURL)), ap.click('button[type=submit]')]);
  await expect.poll(() => arec.events.some((e) => e.kind === 'abort' && e.n === pending.n),
    'the submit aborted the autofill request').toBe(true);
  await ap.goto(browserURL + '/account/passkeys');
  await expect(ap.locator('#passkey-signal'), 'the page has a signal to send').toHaveCount(1);
  await expect(ap.locator('#passkey-none')).toBeVisible();
  expect(errors, 'no page error without the Signal API').toEqual([]);
  await actx.close();
});
