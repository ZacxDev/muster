import { execFileSync } from 'node:child_process';
import crypto from 'node:crypto';
import path from 'node:path';
import zlib from 'node:zlib';
import type { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { startServer, Running } from '../lib/server';
import { landedHome } from '../lib/nav';
import {
  brandingBrowserPort, brandingGotruePort, brandingMainPort, brandingPort, dsn, e2eRoot, gotrueSecret, repoRoot, versionA,
} from '../lib/env';

// INSTANCE BRANDING (internal/api/branding.go; docs/branding.md), in a real
// browser against a real muster-server.
//
// 1. The ADMIN (password mode: the operator, user 1) uploads a logo and a name
//    on Account → Server appearance (then marks the logo as showing the name,
//    and gives the server an app icon of its own, and removes it). The header draws the logo (and it LOADS:
//    naturalWidth > 0) and the name; the shell's favicon and the manifest's
//    icons are the logo's; the sign-in page, opened with no session, draws the
//    logo and name; GET /api/instance names both. An SVG upload is refused
//    and the page says why. Reset logo, then an empty name, restore every
//    default: muster's lockup, its favicon and its manifest icons.
// 2. A MEMBER (gotrue mode, the real GoTrue) has no branding section on their
//    Account page and no link to Server appearance, that page refuses them,
//    and the write route refuses them.
//
// 🔴 REGRESSION TEST: on origin/main there is no branding section, no
// /api/instance and no /brand/ route. The branding is the SERVER's row in the
// leg's shared database, so it is cleared before and after (pluginfix branding
// clear) and every other spec sees nothing set; this spec's servers are its
// own, so no other server cached the logo.

const origin = `http://localhost:${brandingPort}`;
let server: Running | undefined;

const clearBranding = () =>
  execFileSync('go', ['run', './e2e/pluginfix', 'branding', 'clear'], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } });

// A w×h RGBA PNG whose pixels are a gradient, built here so the spec carries no
// binary fixture.
const crcTable = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();
function crc32(b: Buffer): number {
  let c = 0xffffffff;
  for (const x of b) c = crcTable[(c ^ x) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}
function chunk(type: string, data: Buffer): Buffer {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length);
  const td = Buffer.concat([Buffer.from(type, 'ascii'), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(td));
  return Buffer.concat([len, td, crc]);
}
function makePNG(w: number, h: number): Buffer {
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 6; // RGBA
  const raw = Buffer.alloc(h * (1 + 4 * w));
  for (let y = 0; y < h; y++) {
    const row = y * (1 + 4 * w);
    for (let x = 0; x < w; x++) {
      const p = row + 1 + 4 * x;
      raw[p] = (x * 5) & 0xff;
      raw[p + 1] = (y * 9) & 0xff;
      raw[p + 2] = 160;
      raw[p + 3] = 255;
    }
  }
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr),
    chunk('IDAT', zlib.deflateSync(raw)),
    chunk('IEND', Buffer.alloc(0)),
  ]);
}

// A w×h PNG of one opaque colour (an app icon fixture distinct from the
// gradient logo).
function makeSolidPNG(w: number, h: number, [r, g, b]: [number, number, number]): Buffer {
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr[8] = 8;
  ihdr[9] = 6;
  const raw = Buffer.alloc(h * (1 + 4 * w));
  for (let y = 0; y < h; y++) {
    for (let x = 0; x < w; x++) {
      const p = y * (1 + 4 * w) + 1 + 4 * x;
      raw[p] = r;
      raw[p + 1] = g;
      raw[p + 2] = b;
      raw[p + 3] = 255;
    }
  }
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr),
    chunk('IDAT', zlib.deflateSync(raw)),
    chunk('IEND', Buffer.alloc(0)),
  ]);
}

// pixel: the [r, g, b, a] the browser decodes at (x, y) of the image at url.
const pixel = (page: Page, url: string, x: number, y: number) =>
  page.evaluate(async ([u, px, py]) => {
    const img = new Image();
    img.src = u as string;
    await img.decode();
    const c = document.createElement('canvas');
    c.width = img.naturalWidth;
    c.height = img.naturalHeight;
    const ctx = c.getContext('2d')!;
    ctx.drawImage(img, 0, 0);
    return Array.from(ctx.getImageData(px as number, py as number, 1, 1).data);
  }, [url, x, y] as const);

// loaded: the <img> really decoded an image (not a broken-image box).
const loaded = (page: Page, sel: string) =>
  page.locator(sel).first().evaluate((el) => (el as HTMLImageElement).complete && (el as HTMLImageElement).naturalWidth > 0);

// The page's first favicon: the 192 px one, the logo's or muster's. With no
// logo, muster's SVG and 32 px favicons follow it; with one, they are absent.
const iconHref = (page: Page) => page.locator('link[rel="icon"]').first().getAttribute('href');

test.describe('the admin', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test.beforeAll(async () => {
    clearBranding();
    server = await startServer(versionA, brandingPort, { MUSTER_PUBLIC_URL: origin });
  });

  test.afterAll(async () => {
    await server?.stop();
    clearBranding();
  });

  test('uploads a logo and a name: header, favicon, manifest and sign-in page show them; reset restores the defaults', async ({ page, browser }) => {
    test.setTimeout(90_000);
    await signIn(page, origin);

    // Nothing set: muster's lockup, muster's icons.
    await page.goto(origin + '/tasks');
    await expect(page.locator('header [data-brand-logo]')).toHaveCount(0);
    expect(await iconHref(page)).toContain('/static/icons/icon-192.png');
    await expect(page.locator('link[rel="icon"][type="image/svg+xml"]')).toHaveCount(1);

    await page.goto(origin + '/account/appearance');
    const section = page.locator('[data-testid="branding"]');
    await expect(section).toBeVisible();
    await expect(section.locator('[data-testid="branding-default"]')).toBeVisible();

    // An SVG, named and typed as a PNG, is refused by its bytes, and the page says why.
    await page.setInputFiles('#branding-logo', {
      name: 'logo.png', mimeType: 'image/png',
      buffer: Buffer.from('<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>'),
    });
    await Promise.all([page.waitForURL(origin + '/account/appearance?branding_error=svg_refused#branding'), page.click('#branding-save')]);
    await expect(section.getByText('SVG is not accepted')).toBeVisible();

    // The real upload.
    await page.fill('#branding-name', 'Team Example');
    await page.setInputFiles('#branding-logo', { name: 'logo.png', mimeType: 'image/png', buffer: makePNG(300, 120) });
    await Promise.all([page.waitForURL(origin + '/account/appearance?branding=saved#branding'), page.click('#branding-save')]);
    await expect(section.getByText('Branding saved.')).toBeVisible();
    await expect(section.locator('[data-testid="branding-preview"] img')).toHaveCount(2);
    expect(await loaded(page, '[data-testid="branding-preview"] img')).toBe(true);

    const instance = await (await page.request.get(origin + '/api/instance')).json();
    expect(instance.name).toBe('Team Example');
    const etag: string = instance.logo.etag;
    expect(etag).toMatch(/^[0-9a-f]{16}$/);
    expect(instance.logo.url).toBe('/brand/logo.png?v=' + etag);
    expect(instance.logo.icon192).toBe('/brand/icon-192.png?v=' + etag);
    expect(instance.logo.icon512).toBe('/brand/icon-512.png?v=' + etag);

    // The header (and the sidebar) draw the logo — loaded — and the name.
    await page.goto(origin + '/tasks');
    const logo = page.locator('header [data-brand-logo]').first();
    await expect(logo).toBeVisible();
    expect(await logo.getAttribute('src')).toBe('/brand/logo.png?v=' + etag);
    expect(await loaded(page, 'header [data-brand-logo]')).toBe(true);
    await expect(page.locator('header [data-brand-name]').first()).toHaveText('Team Example');
    // The sidebar draws the logo alone, as the server switcher's button: no
    // name on screen (the button is named for it), the monogram hidden.
    await expect(page.locator('#sidebar [data-brand-logo]')).toHaveCount(1);
    const toggle = page.locator('#server-switcher-toggle');
    await expect(toggle.locator('[data-brand-logo]')).toBeVisible();
    expect(await loaded(page, '#server-switcher-toggle [data-brand-logo]')).toBe(true);
    await expect(toggle.locator('[data-server-monogram]')).toBeHidden();
    await expect(toggle.locator('[data-server-dot]')).toHaveCount(0);
    await expect(toggle).toHaveAccessibleName('Switch server, current: Team Example');
    expect((await toggle.innerText()).trim()).toBe('');
    // A logo that fails to load gives way to the monogram ("TE").
    await page.route('**/brand/logo.png*', (r) => r.abort());
    await page.reload();
    await expect(toggle.locator('[data-brand-logo]')).toBeHidden();
    await expect(toggle.locator('[data-server-monogram]')).toBeVisible();
    await expect(toggle.locator('[data-server-monogram]')).toHaveText('TE');
    await page.unroute('**/brand/logo.png*');
    await page.reload();
    // The favicon and touch icon are the logo's.
    expect(await iconHref(page)).toBe('/brand/icon-192.png?v=' + etag);
    expect(await page.locator('link[rel="apple-touch-icon"]').getAttribute('href')).toBe('/brand/icon-192.png?v=' + etag);
    await expect(page.locator('link[rel="icon"]')).toHaveCount(1);
    // The manifest's icons are the logo's.
    const manifest = await (await page.request.get(origin + '/manifest.webmanifest')).json();
    expect(manifest.icons.map((i: { src: string }) => i.src)).toEqual(['/brand/icon-192.png?v=' + etag, '/brand/icon-512.png?v=' + etag]);
    const icon = await page.request.get(origin + '/brand/icon-512.png?v=' + etag);
    expect(icon.status()).toBe(200);
    expect(icon.headers()['content-type']).toBe('image/png');
    expect(icon.headers()['cache-control']).toBe('public, max-age=2592000, immutable');
    // An unversioned URL must be revalidated, so a CDN never serves an old logo.
    const bare = await page.request.get(origin + '/brand/icon-512.png');
    expect(bare.status()).toBe(200);
    expect(bare.headers()['cache-control']).toBe('no-cache');

    // The sign-in page, with no session at all, draws the logo and the name.
    const anon = await browser.newContext({ storageState: { cookies: [], origins: [] } });
    const lp = await anon.newPage();
    await lp.goto(origin + '/login');
    await expect(lp.locator('[data-testid="login-brand"] [data-brand-name]')).toHaveText('Team Example');
    expect(await loaded(lp, '[data-testid="login-brand"] [data-brand-logo]')).toBe(true);
    await anon.close();

    // The logo already shows the name: tick the box, and the header, the
    // sidebar and the sign-in page draw the logo ALONE, its alt the name;
    // GET /api/instance still names the server.
    await page.goto(origin + '/account/appearance');
    await expect(page.locator('#branding-logo-shows-name')).not.toBeChecked();
    await page.check('#branding-logo-shows-name');
    await Promise.all([page.waitForURL(origin + '/account/appearance?branding=saved#branding'), page.click('#branding-save')]);
    await expect(page.locator('#branding-logo-shows-name')).toBeChecked();
    await page.goto(origin + '/tasks');
    await expect(page.locator('header [data-brand-logo]').first()).toHaveAttribute('alt', 'Team Example');
    // The sidebar's logo is the server switcher's button, named by its
    // aria-label: its own alt is empty.
    await expect(page.locator('#sidebar [data-brand-logo]')).toHaveAttribute('alt', '');
    await expect(page.locator('#server-switcher-toggle')).toHaveAccessibleName('Switch server, current: Team Example');
    await expect(page.locator('[data-brand-name]')).toHaveCount(0);
    expect((await (await page.request.get(origin + '/api/instance')).json()).name).toBe('Team Example');
    const anon2 = await browser.newContext({ storageState: { cookies: [], origins: [] } });
    const lp2 = await anon2.newPage();
    await lp2.goto(origin + '/login');
    await expect(lp2.locator('[data-testid="login-brand"] [data-brand-logo]')).toHaveAttribute('alt', 'Team Example');
    await expect(lp2.locator('[data-testid="login-brand"] [data-brand-name]')).toHaveCount(0);
    await anon2.close();
    // Untick it: the name is drawn beside the logo again, and the logo's alt is empty.
    await page.goto(origin + '/account/appearance');
    await page.uncheck('#branding-logo-shows-name');
    await Promise.all([page.waitForURL(origin + '/account/appearance?branding=saved#branding'), page.click('#branding-save')]);
    await page.goto(origin + '/tasks');
    await expect(page.locator('header [data-brand-name]').first()).toHaveText('Team Example');
    await expect(page.locator('header [data-brand-logo]').first()).toHaveAttribute('alt', '');

    // An app icon of its own: a solid green square. The icons become IT (green
    // at the corner, where the wide logo's icon is transparent), the ETag rolls
    // and the favicon follows; removing it brings the logo's icons back.
    const green: [number, number, number] = [20, 200, 60];
    await page.goto(origin + '/account/appearance');
    await page.setInputFiles('#branding-app-icon', { name: 'icon.png', mimeType: 'image/png', buffer: makeSolidPNG(512, 512, green) });
    await Promise.all([page.waitForURL(origin + '/account/appearance?branding=saved#branding'), page.click('#branding-save')]);
    const withIcon = await (await page.request.get(origin + '/api/instance')).json();
    const iconEtag: string = withIcon.logo.etag;
    expect(iconEtag).not.toBe(etag);
    expect(withIcon.logo.icon192).toBe('/brand/icon-192.png?v=' + iconEtag);
    await page.goto(origin + '/tasks');
    expect(await iconHref(page)).toBe('/brand/icon-192.png?v=' + iconEtag);
    const corner = await pixel(page, '/brand/icon-192.png?v=' + iconEtag, 0, 0);
    expect(corner[3]).toBe(255);
    expect(Math.abs(corner[0] - green[0]) + Math.abs(corner[1] - green[1]) + Math.abs(corner[2] - green[2])).toBeLessThan(12);
    await page.goto(origin + '/account/appearance');
    await Promise.all([page.waitForURL(origin + '/account/appearance?branding=icon_removed#branding'), page.click('#branding-icon-remove')]);
    await expect(section.getByText('App icon removed')).toBeVisible();
    await expect(page.locator('#branding-icon-remove')).toHaveCount(0);
    expect((await (await page.request.get(origin + '/api/instance')).json()).logo.etag).toBe(etag);
    expect((await pixel(page, '/brand/icon-192.png?v=' + etag, 0, 0))[3]).toBe(0);

    // Reset the logo: the name stays, the icons go back to muster's.
    await page.goto(origin + '/account/appearance');
    await Promise.all([page.waitForURL(origin + '/account/appearance?branding=reset#branding'), page.click('#branding-reset')]);
    await expect(section.locator('[data-testid="branding-default"]')).toBeVisible();
    await page.goto(origin + '/tasks');
    await expect(page.locator('header [data-brand-logo]')).toHaveCount(0);
    await expect(page.locator('header [data-brand-name]').first()).toHaveText('Team Example');
    // A name and no logo: the switcher's button is the name's monogram.
    await expect(page.locator('#server-switcher-toggle [data-server-monogram]')).toBeVisible();
    await expect(page.locator('#server-switcher-toggle [data-server-monogram]')).toHaveText('TE');
    await expect(page.locator('#server-switcher-toggle img')).toHaveCount(0);
    expect(await iconHref(page)).toContain('/static/icons/icon-192.png');
    expect((await page.request.get(origin + '/brand/logo.png')).status()).toBe(404);

    // Clear the name: muster's lockup is back, and the manifest is muster's own.
    await page.goto(origin + '/account/appearance');
    await page.fill('#branding-name', '');
    await Promise.all([page.waitForURL(origin + '/account/appearance?branding=saved#branding'), page.click('#branding-save')]);
    await page.goto(origin + '/tasks');
    await expect(page.locator('header [data-brand-name]')).toHaveCount(0);
    await expect(page.locator('header a[aria-label="muster home"] img[data-brand-mark]').first()).toBeVisible();
    const after = await (await page.request.get(origin + '/manifest.webmanifest')).json();
    expect(after.icons.map((i: { src: string }) => i.src)).toContain('/static/icons/maskable-512.png');
    // The whole document, deliberately: nothing set is no name, no logo, and
    // the default theme (docs/ui-kit.md#the-theme: brass, no accent, theme.css
    // versioned by its own etag).
    const reset = await (await page.request.get(origin + '/api/instance')).json();
    expect(reset.theme?.etag).toMatch(/^[0-9a-f]{16}$/);
    expect(reset).toEqual({
      name: null, logo: null,
      theme: { preset: 'brass', accent: null, etag: reset.theme.etag, css: '/ui-kit/v1/theme.css?v=' + reset.theme.etag },
    });
  });

  // A WIDE logo (6:1) on a 375 px phone: the logo shrinks inside the server
  // switcher's button, so the chevron is drawn inside the button's box (its
  // hover and focus ring) and the button inside the row. 🔴 REGRESSION TEST:
  // before, the logo kept its 8rem and pushed the chevron out of the button.
  test('a wide logo at 375 px: the switcher button holds its chevron', async ({ page }) => {
    await signIn(page, origin);
    await page.goto(origin + '/account/appearance');
    await page.fill('#branding-name', 'Team Example');
    await page.setInputFiles('#branding-logo', { name: 'logo.png', mimeType: 'image/png', buffer: makePNG(600, 100) });
    await Promise.all([page.waitForURL(origin + '/account/appearance?branding=saved#branding'), page.click('#branding-save')]);
    try {
      await page.setViewportSize({ width: 375, height: 812 });
      await page.goto(origin + '/tasks');
      await page.locator('#sidebar-open').click();
      await expect(page.locator('#sidebar-root')).toHaveAttribute('data-open', 'true');
      const toggle = page.locator('#server-switcher-toggle');
      await expect(toggle.locator('[data-brand-logo]')).toBeVisible();
      expect(await loaded(page, '#server-switcher-toggle [data-brand-logo]')).toBe(true);
      await page.waitForTimeout(400); // the slide-out's transition
      const btn = (await toggle.boundingBox())!;
      const chev = (await toggle.locator('svg').boundingBox())!;
      const logo = (await toggle.locator('[data-brand-logo]').boundingBox())!;
      const row = (await page.locator('#server-switcher > div').first().boundingBox())!;
      const inside = (a: { x: number; y: number; width: number; height: number }, b: typeof a) =>
        a.x >= b.x - 0.5 && a.y >= b.y - 0.5 && a.x + a.width <= b.x + b.width + 0.5 && a.y + a.height <= b.y + b.height + 0.5;
      expect(inside(chev, btn), `chevron ${JSON.stringify(chev)} inside button ${JSON.stringify(btn)}`).toBe(true);
      expect(inside(logo, btn), `logo ${JSON.stringify(logo)} inside button ${JSON.stringify(btn)}`).toBe(true);
      expect(inside(btn, row), `button ${JSON.stringify(btn)} inside row ${JSON.stringify(row)}`).toBe(true);
      // Search and close stay on screen, beside it.
      for (const sel of ['#sidebar-search', '#sidebar-close']) {
        const b = (await page.locator(sel).boundingBox())!;
        expect(b.x, sel).toBeGreaterThanOrEqual(btn.x + btn.width);
        expect(inside(b, row), sel).toBe(true);
      }
    } finally {
      await page.goto(origin + '/account/appearance');
      await Promise.all([page.waitForURL(origin + '/account/appearance?branding=reset#branding'), page.click('#branding-reset')]);
      await page.fill('#branding-name', '');
      await Promise.all([page.waitForURL(origin + '/account/appearance?branding=saved#branding'), page.click('#branding-save')]);
    }
  });
});

// A member against the real GoTrue: its own compose project and ports, so it
// shares neither with gotrue-login, byo-credentials or invites.
test.describe('a member', () => {
  const compose = path.join(e2eRoot, 'gotrue', 'compose.yml');
  const project = `muster-e2e-branding-${brandingGotruePort}`;
  const browserURL = `http://localhost:${brandingBrowserPort}`;
  const gotrueURL = `http://127.0.0.1:${brandingGotruePort}`;
  const composeEnv = {
    ...process.env,
    MUSTER_E2E_GOTRUE_PROJECT: project,
    MUSTER_E2E_GOTRUE_PORT: String(brandingGotruePort),
    MUSTER_E2E_GOTRUE_SITE: browserURL,
  };
  let gtServer: Running | undefined;

  test.use({ viewport: { width: 412, height: 915 }, storageState: { cookies: [], origins: [] } });

  test.beforeAll(async () => {
    test.setTimeout(240_000);
    execFileSync('docker', ['compose', '-f', compose, 'up', '-d', '--wait'], { env: composeEnv, stdio: 'inherit' });
    gtServer = await startServer(versionA, brandingMainPort, {
      MUSTER_AUTH_MODE: 'gotrue',
      MUSTER_DIRECT_CLIENTS: '1', // the browser reaches muster directly
      MUSTER_GOTRUE_URL: gotrueURL,
      MUSTER_GOTRUE_JWT_SECRET: gotrueSecret,
      MUSTER_BROWSER_PORT: String(brandingBrowserPort),
      MUSTER_PUBLIC_URL: browserURL,
    });
  });

  test.afterAll(async () => {
    await gtServer?.stop();
    execFileSync('docker', ['compose', '-f', compose, 'down', '-v'], { env: composeEnv, stdio: 'inherit' });
  });

  // A 60 s service_role token for GoTrue's admin API (byo-credentials.spec.ts).
  function serviceRoleJWT(): string {
    const now = Math.floor(Date.now() / 1000);
    const b64 = (v: string) => Buffer.from(v).toString('base64url');
    const head = b64(JSON.stringify({ alg: 'HS256', typ: 'JWT' }));
    const body = b64(JSON.stringify({ role: 'service_role', aud: 'authenticated', iss: 'muster-auth', iat: now, exp: now + 60 }));
    const sig = crypto.createHmac('sha256', gotrueSecret).update(`${head}.${body}`).digest('base64url');
    return `${head}.${body}.${sig}`;
  }

  test('sees no branding section, and the write route refuses them', async ({ page }) => {
    test.setTimeout(90_000);
    const email = `branding-member-${Date.now()}@example.com`;
    const password = 'e2e-member-password-not-a-real-one';
    const r = await fetch(gotrueURL + '/admin/users', {
      method: 'POST',
      headers: { Authorization: `Bearer ${serviceRoleJWT()}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ email, password, email_confirm: true }),
    });
    const created = (await r.json()) as { id?: string };
    expect(r.status, JSON.stringify(created)).toBeLessThan(300);
    execFileSync('go', ['run', './e2e/mkmember'], {
      cwd: repoRoot,
      env: { ...process.env, DATABASE_URL: dsn, MUSTER_E2E_SUB: created.id!, MUSTER_E2E_EMAIL: email },
    });

    await page.goto(browserURL + '/login');
    await page.fill('#muster-email', email);
    await page.fill('#muster-password', password);
    await Promise.all([page.waitForURL(landedHome(browserURL)), page.click('button[type=submit]')]);

    await page.goto(browserURL + '/account');
    // The control: this IS the member's Account page.
    await expect(page.getByRole('heading', { name: 'Account', exact: true })).toBeVisible();
    await expect(page.locator('[data-testid="branding"]')).toHaveCount(0);
    await expect(page.getByText('Server name and logo')).toHaveCount(0);
    // Nor a way to the admin's Server appearance page, which refuses them.
    await expect(page.locator('#account-appearance')).toHaveCount(0);
    await page.goto(browserURL + '/account/appearance');
    await expect(page.getByRole('heading', { name: 'Admins only' })).toBeVisible();
    await expect(page.locator('[data-testid="branding"]')).toHaveCount(0);

    // The route refuses the member's own session from muster's own origin.
    const put = await page.request.fetch(browserURL + '/api/instance/branding', {
      method: 'PUT',
      headers: { Origin: browserURL },
      multipart: { name: 'Hijacked' },
    });
    expect(put.status()).toBe(403);
    expect((await (await page.request.get(browserURL + '/api/instance')).json()).name).toBeNull();
  });
});
