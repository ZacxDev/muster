// UI ledger capture: visits every HTML view at desktop (1440×900) and mobile
// (390×844, isMobile, hasTouch), screenshots each meaningful state reachable from
// the seeded fixture. Runs under MUSTER_E2E_CAPTURE=1 only — never in CI.
//
//   MUSTER_E2E_DATABASE_URL=postgres://root@127.0.0.1:55491/muster_e2e?sslmode=disable
//   MUSTER_UI_LEDGER_RUN_DIR=$HOME/workspace/muster-ui-runs/<ts>
//   MUSTER_E2E_CAPTURE=1 nice -n19 ionice -c3 \
//     npx playwright test e2e/capture/ui-ledger.spec.ts --workers=1
//
// Screenshots go to $MUSTER_UI_LEDGER_RUN_DIR/<view-slug>/<state>-<desktop|mobile>.png.

import fs from 'node:fs';
import path from 'node:path';
import { test, expect } from '../lib/fixtures';
import { dsn } from '../lib/env';

const runDir = process.env.MUSTER_UI_LEDGER_RUN_DIR;
if (!runDir) throw new Error('MUSTER_UI_LEDGER_RUN_DIR is required');

// --- helpers ---------------------------------------------------------------

function viewDir(slug: string): string {
  const d = path.join(runDir, slug);
  fs.mkdirSync(d, { recursive: true });
  return d;
}

/** Hide the push-status line (true of harness, not of app) and caret. */
const STYLE = '#push-status{display:none!important} *{caret-color:transparent!important}';

async function snap(page: any, file: string) {
  await page.addStyleTag({ content: STYLE });
  await page.waitForTimeout(400);
  await page.screenshot({ path: file, fullPage: true });
}

// --- view definitions ------------------------------------------------------

interface View {
  slug: string;
  route: string;
  waitFor?: string;     // CSS selector — wait for visible before shooting
  of?: string[];        // extra states to capture beyond default/focus/error
}

const VIEWS: View[] = [
  { slug: 'login', route: '/login', waitFor: '#muster-password' },
  { slug: 'agents-home', route: '/agents', waitFor: '#agent-strip' },
  { slug: 'tasks', route: '/tasks', waitFor: '#tasks-list' },
  { slug: 'agents-docs-sweeper', route: '/agents/docs-sweeper', waitFor: '#agent-strip' },
  { slug: 'account', route: '/account' },
  { slug: 'account-credentials', route: '/account/credentials' },
  { slug: 'account-passkeys', route: '/account/passkeys' },
  { slug: 'account-tokens', route: '/account/tokens' },
  { slug: 'account-apps', route: '/account/apps' },
  { slug: 'account-teams', route: '/account/teams' },
  { slug: 'account-features', route: '/account/features' },
  { slug: 'account-hosts', route: '/account/hosts' },
  { slug: 'attention', route: '/attention' },
  { slug: 'answers', route: '/answers' },
  { slug: 'pages', route: '/pages' },
  { slug: 'flows', route: '/flows' },
  { slug: 'plugins', route: '/plugins' },
  { slug: 'officers', route: '/officers' },
  { slug: 'usage', route: '/usage' },
  { slug: 'rules', route: '/rules' },
  { slug: 'send-queue', route: '/send-queue' },
  { slug: 'morning', route: '/morning' },
];

// --- tests -----------------------------------------------------------------

test.describe('desktop 1440×900', () => {
  test.use({ viewport: { width: 1440, height: 900 }, isMobile: false, hasTouch: false });

  for (const v of VIEWS) {
    // Login page is signed-out, others are signed-in via the global-setup's storageState
    const needsSignOut = v.slug === 'login';

    test(v.slug, async ({ page }) => {
      // pgx connects to ?dbname= / ?database= over the path
      const u = new URL(dsn);
      const names = [u.pathname.slice(1), ...u.searchParams.getAll('dbname'), ...u.searchParams.getAll('database')];
      for (const name of names) expect(name, 'captures run only against the seeded *_e2e database').toMatch(/_e2e$/);

      const outDir = viewDir(v.slug);

      if (needsSignOut) {
        // Clear session so we see the login page
        await page.context().clearCookies();
      }

      await page.goto(v.route, { waitUntil: 'networkidle' }).catch(() => {});
      await page.waitForTimeout(1000);

      if (v.waitFor) {
        try {
          await page.waitForSelector(v.waitFor, { timeout: 8_000 });
        } catch {
          // continue — the page may be a 404/503
        }
      }

      // default
      await snap(page, path.join(outDir, 'default-desktop.png'));

      // focus: Tab to first control
      await page.keyboard.press('Tab');
      await page.waitForTimeout(300);
      await snap(page, path.join(outDir, 'focus-desktop.png'));

      // error state: intercept api with 500
      await page.route('**/api/**', (route: any) => route.fulfill({ status: 500, body: '{"error":"internal"}' }));
      await page.reload({ waitUntil: 'networkidle' }).catch(() => {});
      await page.waitForTimeout(800);
      await snap(page, path.join(outDir, 'error-desktop.png'));
      await page.unroute('**/api/**');
      // Reload back to normal
      await page.reload({ waitUntil: 'networkidle' }).catch(() => {});
      await page.waitForTimeout(500);
    });
  }
});

test.describe('mobile 390×844', () => {
  test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });

  for (const v of VIEWS) {
    const needsSignOut = v.slug === 'login';

    test(v.slug, async ({ page }) => {
      const u = new URL(dsn);
      const names = [u.pathname.slice(1), ...u.searchParams.getAll('dbname'), ...u.searchParams.getAll('database')];
      for (const name of names) expect(name, 'captures run only against the seeded *_e2e database').toMatch(/_e2e$/);

      const outDir = viewDir(v.slug);

      if (needsSignOut) {
        await page.context().clearCookies();
      }

      await page.goto(v.route, { waitUntil: 'networkidle' }).catch(() => {});
      await page.waitForTimeout(1000);

      if (v.waitFor) {
        try {
          await page.waitForSelector(v.waitFor, { timeout: 8_000 });
        } catch {}
      }

      // default
      await snap(page, path.join(outDir, 'default-mobile.png'));

      // error state
      await page.route('**/api/**', (route: any) => route.fulfill({ status: 500, body: '{"error":"internal"}' }));
      await page.reload({ waitUntil: 'networkidle' }).catch(() => {});
      await page.waitForTimeout(800);
      await snap(page, path.join(outDir, 'error-mobile.png'));
      await page.unroute('**/api/**');
    });
  }
});
