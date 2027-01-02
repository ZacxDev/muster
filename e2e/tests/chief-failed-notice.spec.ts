import http from 'node:http';
import { execFileSync } from 'node:child_process';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { createFakeRuntime } from '../lib/fakeruntime';
import { signIn } from '../lib/signin';
import { chiefNoticeFakePort, chiefNoticePort, dsn, repoRoot, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE CHIEF'S FAILED-TURN NOTICE (internal/api agent_outcome_dismiss.go;
// internal/ui agent_outcome.go), in a real browser on a real server:
//
//   - a chief turn the provider fails (a rate limit) draws a "failed" notice
//     above the chief's chat, live;
//   - its × is a plain form: it dismisses the notice WITHOUT script, from the
//     keyboard WITH it, and the dismissal survives a reload;
//   - a NEW failure shows a notice again;
//   - a later turn that answers clears the notice by itself, live, with no
//     reload and no ×.
//
// ⚠ WHAT IS PLAYED: the model (a fake /v1/responses runtime: the e2eterm
// build's MUSTER_E2E_AGENT_ENDPOINT points the chief at it; a message carrying
// CHIEF-FAIL is answered with the provider's failure, any other with a reply).
// The chat, the turn, the outcome tracker, the notice and the × are muster's.

const origin = `http://localhost:${chiefNoticePort}`;
const stamp = Date.now().toString(36);
const chiefName = 'e2e-notice-chief-' + stamp;
const chiefToken = 'e2e-notice-chief-token-not-a-real-one-' + stamp;
const FAILURE = 'API Error: 429 rate limited (synthetic)';
let server: Running | undefined;
let runtime: http.Server | undefined;
let chiefMade = false;

const sse = (type: string, data: Record<string, unknown>) => `event: ${type}\ndata: ${JSON.stringify({ type, ...data })}\n\n`;

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

test.beforeAll(async ({ browser }) => {
  test.setTimeout(180_000);
  runtime = createFakeRuntime((req, res) => {
    let body = '';
    req.on('data', (d) => (body += d));
    req.on('end', () => {
      if (req.method === 'GET' && (req.url || '') === '/models') {
        res.setHeader('Content-Type', 'application/json');
        return res.end(JSON.stringify({ data: [{ id: 'deepseek/deepseek-v3', name: 'deepseek/deepseek-v3' }] }));
      }
      if (req.method !== 'POST' || !(req.url || '').endsWith('/v1/responses')) {
        res.statusCode = 404;
        return res.end();
      }
      const first = (JSON.parse(body).input ?? []).find((i: { type?: string }) => i.type === 'message')?.content ?? '';
      const said = typeof first === 'string' ? first : JSON.stringify(first);
      res.setHeader('Content-Type', 'text/event-stream');
      if (said.includes('CHIEF-FAIL')) {
        res.write(sse('response.created', { response: { status: 'in_progress' } }));
        return res.end(sse('response.failed', { response: { status: 'failed', error: { code: 'rate_limit', message: FAILURE } } }));
      }
      const text = 'All good again.';
      res.write(sse('response.output_text.delta', { delta: text, output_index: 0 }));
      res.end(sse('response.completed', { response: { status: 'completed', output: [{ type: 'message', role: 'assistant', content: [{ type: 'output_text', text }] }] } }));
    });
  });
  await new Promise<void>((r) => runtime!.listen(chiefNoticeFakePort, '127.0.0.1', () => r()));
  server = await startServer(versionTerm, chiefNoticePort, {
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'exec true',
    MUSTER_AGENT_OPENROUTER_KEY: 'sk-or-v1-FAKE-e2e-not-a-real-key',
    MUSTER_E2E_AGENT_ENDPOINT: `http://127.0.0.1:${chiefNoticeFakePort}`,
    MUSTER_E2E_OPENROUTER_MODELS: `http://127.0.0.1:${chiefNoticeFakePort}/models`,
  });
  // Sign in once, before the chief exists (chief-reply-push.spec.ts's reason:
  // the landing page would otherwise open the chief's chat).
  const signer = await browser.newContext({ storageState: { cookies: [], origins: [] } });
  try {
    await signIn(await signer.newPage(), origin);
  } finally {
    await signer.close();
  }
  fix('chief', '1', chiefName, chiefToken);
  chiefMade = true;
});

test.afterAll(async () => {
  try {
    if (chiefMade) fix('rmagent', '1', chiefName);
  } finally {
    await server?.stop();
    await new Promise<void>((r) => (runtime ? runtime.close(() => r()) : r()));
  }
});

test.afterEach(async ({}, info) => {
  if (info.status === info.expectedStatus) return;
  console.log('server log (tail):', (server?.log() ?? '').split('\n').slice(-40).join('\n'));
});

// Every trace of the outcome: the notice, the strip's badge and the sidebar's
// marker (three attributes, so one attribute selector would see one of them).
const TRACES = '[data-agent-outcome-notice], [data-agent-outcome], [data-nav-outcome]';
// The chief's page, with or without the query its redirect may add.
const chiefPage = new RegExp(`/agents/${chiefName}(\\?.*)?$`);
const notice = (page: Page) => page.locator('#agent-notices [data-agent-outcome-notice="failed"]');
const dismiss = (page: Page) => notice(page).getByRole('button', { name: 'Dismiss this notice' });

// say types a line into the chief's chat and sends it.
async function say(page: Page, text: string) {
  const input = page.locator('#chat-input');
  await input.fill(text);
  await input.press('Enter');
}

test.use({ viewport: { width: 1280, height: 900 }, hasTouch: false, isMobile: false, storageState: { cookies: [], origins: [] } });

test("the chief's failed-turn notice: dismissed with or without script, back on a new failure, cleared by a turn that answers", async ({ page, browser }) => {
  test.setTimeout(120_000);
  await signIn(page, origin);
  await page.goto(origin + '/agents/' + chiefName);
  await expect(page.locator('#chat-form')).toBeVisible();
  // Control: a chief that has not failed draws no notice.
  await expect(page.locator(TRACES)).toHaveCount(0);

  // 1. A failed turn draws the notice, live, with the provider's words.
  await say(page, `please look at the queue CHIEF-FAIL ${stamp}-1`);
  await expect(notice(page)).toBeVisible({ timeout: 20_000 });
  await expect(notice(page).locator('[data-agent-outcome-reason]')).toContainText(FAILURE);
  await expect(dismiss(page)).toBeVisible();

  // 2. WITHOUT SCRIPT: the × is a form post, answered by a reload of the page.
  const noJS = await browser.newContext({ javaScriptEnabled: false, storageState: await page.context().storageState() });
  try {
    const p = await noJS.newPage();
    await p.goto(origin + '/agents/' + chiefName);
    await expect(dismiss(p)).toBeVisible();
    await dismiss(p).click();
    await expect(p).toHaveURL(chiefPage);
    await expect(p.locator(TRACES)).toHaveCount(0);
  } finally {
    await noJS.close();
  }
  // Stored, not a page state: this page, reloaded, draws none either.
  await page.reload();
  await expect(page.locator('#chat-form')).toBeVisible();
  await expect(page.locator(TRACES)).toHaveCount(0);

  // 3. A NEW failure shows a notice again, live.
  await say(page, `and again CHIEF-FAIL ${stamp}-2`);
  await expect(notice(page)).toBeVisible({ timeout: 20_000 });

  // 4. A later turn that answers clears it by itself: no reload, no ×.
  await say(page, `are you back? ${stamp}`);
  await expect(page.locator('#chat-log')).toContainText('All good again.');
  await expect(page.locator(TRACES)).toHaveCount(0, { timeout: 20_000 });

  // 5. WITH SCRIPT, FROM THE KEYBOARD: focus the ×, press Enter.
  await say(page, `one more CHIEF-FAIL ${stamp}-3`);
  await expect(notice(page)).toBeVisible({ timeout: 20_000 });
  await dismiss(page).focus();
  await expect(dismiss(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(chiefPage);
  await expect(page.locator('#chat-form')).toBeVisible();
  await expect(page.locator(TRACES)).toHaveCount(0);
  await page.reload();
  await expect(page.locator('#chat-form')).toBeVisible();
  await expect(page.locator(TRACES)).toHaveCount(0);
});
