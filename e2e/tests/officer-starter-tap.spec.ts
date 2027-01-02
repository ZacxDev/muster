import { Page, Request } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { hookToken, officerStarterTapConnectPort, officerStarterTapPort, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// A TAP ON AN OFFICER'S STARTER PROMPT FILLS ITS CHAT BOX, in a real browser
// against a real muster-server, at a phone (390×844, touch) and a desktop
// (1440×900), each set explicitly:
//
//   - on the officer's Chat tab (/officers/<id>?tab=chat), with its type's
//     starter prompts, a tap on one puts exactly that prompt in #mv-input and
//     focuses it — and sends nothing (no POST to its chat route, the empty
//     chat still drawn);
//   - a half-typed draft is kept: a tap appends the prompt on its own line;
//   - a whitespace-only box counts as empty: a tap replaces it;
//   - CONTROL for "sends nothing": the request listener does see the POST
//     once the person presses Send themselves.
//
// The officer is MUSTER_OFFICERS's (a builtin pod officer), its type and def
// put through the admin API; the noop provisioner starts nothing, and the
// Chat tab needs no running instance to draw its empty chat.
//
// 🔴 RED at c41a2ee3f7: the officer page is a nav document, and the tap
// handler lived only in the chief panel's script, which only the tabs shell
// loads — #mv-input stayed empty.

const origin = `http://localhost:${officerStarterTapPort}`;
const stamp = Date.now().toString(36);
const vps = [
  { name: 'phone 390×844', key: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop 1440×900', key: 'desktop', use: { viewport: { width: 1440, height: 900 } } },
];
const typeOf = (key: string) => `e2est${key}${stamp}`;
const idOf = (key: string) => `${typeOf(key)}:main`;
// A second officer of the same type, whose chat stays empty (the tap test
// sends a message in its own).
const emptyIdOf = (key: string) => `${typeOf(key)}:quiet`;
let server: Running | undefined;

// Three prompts, pairwise distinct and none a prefix of another, so a fill
// of the wrong button cannot read as the right one.
const STARTERS = ['What are you working on right now?', 'Which drafts are waiting on me?', 'Summarise what you did since Monday.'];
const DRAFT = 'Before that, a note: skip the release queue';

async function api(method: string, path: string, body?: unknown) {
  return fetch(`${origin}${path}`, {
    method,
    headers: { Authorization: `Bearer ${hookToken}`, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}

test.use({ storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  const roster = vps.flatMap((v) => [{ id: idOf(v.key), backend: 'builtin' }, { id: emptyIdOf(v.key), backend: 'builtin' }]);
  server = await startServer(versionA, officerStarterTapPort, {
    MUSTER_OFFICERS: JSON.stringify(roster),
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x53).toString('base64'),
    MUSTER_CONNECT_PORT: String(officerStarterTapConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://localhost:${officerStarterTapConnectPort}`,
    // A provisioner that starts nothing: the officer is declared, never run.
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-officer-starter-tap',
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'true',
  });
});

test.afterAll(async () => {
  await server?.stop();
});

for (const vp of vps) {
  test.describe(vp.name, () => {
    test.use(vp.use);
    const id = idOf(vp.key);
    const type = typeOf(vp.key);

    // AN EMPTY CHAT SITS UNDER ITS QUESTIONS: its line and starter prompts
    // at the TOP of #chat-log, not at the foot of the fixed-height column
    // under a tall blank gap (every chat log is bottom-aligned; input.css
    // lets the spacer take no room while the log holds the empty line); and
    // the composer is on screen.
    // 🔴 RED at 0283b9e83: the line sat at the log's foot, hundreds of px down.
    test("an officer's empty chat sits at the top of its log, the composer on screen", async ({ page }) => {
      const quiet = emptyIdOf(vp.key);
      const t = await api('PUT', `/api/officers/types/${type}`, { name: `Starter ${vp.key}`, charter: 'Read the queue each morning.', policy: { starter_prompts: STARTERS } });
      expect(t.status, `the type is put: ${await t.text()}`).toBeLessThan(300);
      const d = await api('PUT', `/api/officers/defs/${encodeURIComponent(quiet)}`, { enabled: true });
      expect(d.status, `the def is put: ${await d.text()}`).toBeLessThan(300);

      await signIn(page, origin);
      await page.goto(`${origin}/officers/${encodeURIComponent(quiet)}?tab=chat`);
      const log = page.locator('#chat-log');
      const line = page.locator('#chat-log > [data-officer-chat-empty]');
      const starters = page.locator('#chat-log > [data-officer-starters]');
      await expect(line).toBeVisible();
      await expect(starters).toBeVisible();
      // The log is taller than its content (the gap would be there to see).
      const lb = (await log.boundingBox())!;
      const eb = (await line.boundingBox())!;
      const sb = (await starters.boundingBox())!;
      expect(lb.height, 'the log fills the column').toBeGreaterThan(sb.y + sb.height - lb.y + 100);
      // The line at the log's top (its py-1 aside), the starters right under it.
      expect(eb.y - lb.y, 'the empty line sits at the top of the log').toBeLessThan(16);
      expect(sb.y - (eb.y + eb.height), 'the starters follow the line').toBeLessThan(24);
      // The composer is on screen.
      const vh = page.viewportSize()!.height;
      const fb = (await page.locator('#mv-form').boundingBox())!;
      expect(fb.y + fb.height, 'the composer is on screen').toBeLessThanOrEqual(vh + 1);
    });

    test("a starter tap fills the officer's chat box, keeps a draft, and sends nothing", async ({ page }) => {
      const t = await api('PUT', `/api/officers/types/${type}`, { name: `Starter ${vp.key}`, charter: 'Read the queue each morning.', policy: { starter_prompts: STARTERS } });
      expect(t.status, `the type is put: ${await t.text()}`).toBeLessThan(300);
      const d = await api('PUT', `/api/officers/defs/${encodeURIComponent(id)}`, { enabled: true });
      expect(d.status, `the def is put: ${await d.text()}`).toBeLessThan(300);

      // Every POST to the officer's chat route: a send. Compared DECODED: the
      // form's action spells the id's ':' raw (Go's url.PathEscape), the
      // goto below spells it %3A — an encoded comparison saw no send at all
      // (this spec's own Send control caught it).
      const chatPath = `/officers/${id}/chat`;
      const sends: string[] = [];
      page.on('request', (r: Request) => {
        if (r.method() === 'POST' && decodeURIComponent(new URL(r.url()).pathname) === chatPath) sends.push(r.postData() ?? '');
      });

      await signIn(page, origin);
      await page.goto(`${origin}/officers/${encodeURIComponent(id)}?tab=chat`);
      const box = page.locator('#mv-input');
      await expect(box).toBeVisible();
      await expect(box).toHaveValue('');
      const starters = page.locator('[data-officer-starters] button[data-quick-action]');
      await expect(starters).toHaveCount(STARTERS.length);

      const press = async (p: Page, text: string) => {
        const b = p.locator('[data-officer-starters] button[data-quick-action]', { hasText: text });
        await expect(b).toHaveAttribute('data-quick-action-target', 'mv-input');
        if (vp.use.hasTouch) await b.tap();
        else await b.click();
      };

      // 1. An empty box: the tap puts exactly the prompt there, focused.
      await press(page, STARTERS[1]);
      await expect(box).toHaveValue(STARTERS[1]);
      await expect(box).toBeFocused();

      // 2. A half-typed draft is kept; the prompt goes on its own line.
      await box.fill(DRAFT);
      await press(page, STARTERS[2]);
      await expect(box).toHaveValue(`${DRAFT}\n${STARTERS[2]}`);

      // 3. A whitespace-only box counts as empty.
      await box.fill('   \n  ');
      await press(page, STARTERS[0]);
      await expect(box).toHaveValue(STARTERS[0]);

      // Nothing was sent: no POST to the chat route, and the chat is still
      // the empty one, its starters still offered.
      await page.waitForTimeout(500);
      expect(sends, 'a starter tap sent a message').toEqual([]);
      await expect(page.locator('[data-chat-empty]')).toBeVisible();
      await expect(starters).toHaveCount(STARTERS.length);

      // CONTROL: the listener does see a send — the person's own press of
      // Send posts the filled prompt.
      await page.locator('#mv-send').click();
      await expect.poll(() => sends.length, { message: 'the Send press is seen' }).toBe(1);
      // (Its body carries the filled prompt — "working" is in no other prompt.)
      expect(sends[0], 'the Send press posts the filled prompt').toMatch(/working/);
    });
  });
}
