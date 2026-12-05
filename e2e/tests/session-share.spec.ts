import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { headerEntry, openHeaderMenu } from '../lib/agent-menu';
import { sessionSharePort } from '../lib/env';
import { entryMatches, mirroredEntries, MirrorRig } from '../lib/mirrorhost';

// SHARING ONE MIRRORED SESSION (internal/api session_share.go), against a REAL
// muster-server and a REAL muster-mirror built with `-tags e2emirror`: session
// main is a Claude Code pane whose transcript this spec writes. The owner makes
// a read-only link on the session's Share page (⋯ → Share), a SECOND browser
// context with no cookie at all opens it and reads the conversation — with no
// navigation and no message box — and the owner's Revoke ends that page. Every
// name and line is invented.
test.use({ viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

const rig = new MirrorRig(sessionSharePort, 'e2e-share');
const origin = rig.origin;
const host = rig.host;

test.beforeAll(async () => {
  await rig.start();
});

test.afterEach(async () => {
  await rig.stopHost();
});

test.afterAll(async () => {
  await rig.stop();
});

const rec = (o: object) => JSON.stringify(o) + '\n';
const prompt = (t: string) => rec({ type: 'user', promptId: 'p', origin: { kind: 'human' }, message: { role: 'user', content: t } });
const reply = (t: string) => rec({ type: 'assistant', message: { content: [{ type: 'text', text: t }] } });

function newTranscript(body: string): string {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'muster-e2e-share-'));
  const p = path.join(dir, 'e2e-share-0001.jsonl');
  fs.writeFileSync(p, body);
  return p;
}

const viewPath = `/mirror/view?host=${encodeURIComponent(host)}&session=main`;

// openView waits for THIS test's own host connection (mirror-chat.spec.ts's
// openView says why), then opens the session's Rendered view, live.
async function openView(page: Page, transcript: string) {
  await rig.startHost({ MUSTER_MIRROR_E2E_SESSIONS: 'main', MUSTER_MIRROR_E2E_CLAUDE: 'main=' + transcript });
  await signIn(page, origin);
  await expect
    .poll(
      async () => {
        if (!rig.log.includes('muster-mirror: connected to ')) return 'muster-mirror not connected yet';
        const rows = mirroredEntries(await (await page.request.get(origin + '/ui/nav/agents')).text()).filter((e) => entryMatches(e.markup, 'data-mirror-claude'));
        if (!rows.length) return 'main not reported as a Claude pane';
        if (rows.some((e) => e.state === 'offline')) return 'the host is listed offline';
        return 'ready';
      },
      { message: `this test's muster-mirror connected, main online as a Claude pane (muster-mirror log:\n${rig.log})`, timeout: 20_000 },
    )
    .toBe('ready');
  await page.goto(origin + viewPath);
  expect(new URL(page.url()).pathname, 'the rendered view opened, not the terminal').toBe('/mirror/view');
  await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 15_000 });
}

test('the owner shares a session; someone with no account watches it; Revoke ends their page', async ({ page, browser }) => {
  const line = 'Shared reply about the login page';
  await openView(page, newTranscript(prompt('Fix the login page') + reply(line)));
  await expect(page.locator('#mv-log')).toContainText(line);

  // ⋯ → Share: the session's Share page.
  await openHeaderMenu(page);
  await headerEntry(page, 'share').click();
  await expect(page.locator('#session-shares')).toBeVisible();
  await expect(page.locator('#session-share-links')).toHaveCount(0);
  await page.locator('input[name="lifetime"][value="1h"]').check();
  await page.locator('#session-share-new button[type="submit"]').click();
  const made = page.locator('#session-share-made');
  await expect(made).toContainText('Anyone with this link can watch this session');
  // The address is behind "Show the link", never in the top layer.
  await made.locator('summary').click();
  let link = await made.locator('input[type="text"]').inputValue();
  if (link.startsWith('/')) link = origin + link;
  expect(link).toMatch(/\/w\/[A-Za-z0-9_-]{43}$/);

  // A stranger: a browser context with no cookie and no storage.
  const stranger = await browser.newContext({ storageState: { cookies: [], origins: [] } });
  const sp = await stranger.newPage();
  await sp.goto(link);
  await expect(sp.locator('#mv-log')).toContainText(line, { timeout: 15_000 });
  await expect(sp.locator('#mv-log')).toContainText('Fix the login page');
  // Nothing of the owner's estate: no navigation, no message box, no menu.
  await expect(sp.locator('#sidebar, #sidebar-open, textarea, #mv-menu-open')).toHaveCount(0);
  await expect(sp.locator('#share-note')).toContainText('You can watch this session until');
  // The page's own redraw of a day that is not today or yesterday: "until
  // Dec 5 at …", never "until on Dec 5" — and a time without the flag keeps
  // its "on". (This link's hour is usually today, so two days out is drawn
  // here by the same script; an htmx:load redraws every <time>.)
  const words = await sp.evaluate(() => {
    const at = String(Date.now() + 2 * 24 * 3600 * 1000);
    const bare = document.createElement('time');
    bare.setAttribute('data-plain-when', at); bare.setAttribute('data-plain-when-prefix', 'until '); bare.setAttribute('data-plain-when-bare', '');
    const plain = document.createElement('time');
    plain.setAttribute('data-plain-when', at); plain.setAttribute('data-plain-when-prefix', 'expires ');
    document.body.append(bare, plain);
    document.dispatchEvent(new Event('htmx:load'));
    return [bare.textContent, plain.textContent];
  });
  expect(words[0]).toMatch(/^until (?!on )\S+ \d+.* at /);
  expect(words[1]).toMatch(/^expires on \S+ \d+.* at /);

  // The owner sees it watched, and revokes it. (A navigation, not a reload:
  // the page that showed the new link was a POST's answer.)
  await page.goto(origin + `/session-shares?host=${encodeURIComponent(host)}&session=main`);
  const row = page.locator('#session-share-links [data-share-link]');
  await expect(row).toHaveCount(1);
  await expect(row).toContainText('watching now');
  await row.getByRole('button', { name: 'Revoke' }).click();
  await expect(page.locator('#session-share-links [data-share-link]')).toHaveCount(0);

  // The stranger's page notices (it asks every 15 s) and says so.
  await expect(sp.locator('main')).toContainText('This link no longer works', { timeout: 30_000 });
  const again = await stranger.newPage();
  const resp = await again.goto(link);
  expect(resp?.status(), 'the revoked link').toBe(404);
  await stranger.close();
});
