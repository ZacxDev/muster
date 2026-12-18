import http from 'node:http';
import { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { openSessions, sessionsTab } from '../lib/chief-sessions';
import { signIn } from '../lib/signin';
import { chiefOpenRouterCatalogPort, chiefOpenRouterConnectPort, chiefOpenRouterPort, versionTerm } from '../lib/env';
import { chatModel, mkchat } from '../lib/mirrorhost';
import { startServer, Running } from '../lib/server';

// A CHIEF SIDE CHAT ON ANY OPENROUTER MODEL (the opencode runtime,
// docs/chief.md "OpenRouter sessions on opencode"), in a real browser, against
// a real muster-server with the spend door on: the sessions dropdown's "+ New
// session" menu offers OpenRouter with a search of the catalogue (the chief
// panel's thread list had a picker of its own until it was folded into the
// tab); a model is found by part of its name, picked with a tap, and the
// session it starts is on that model — its Sessions row says so — and stored as
// it (a reload draws the same). A near miss starts nothing.
//
// The chief is a claude-code agent of this spec's own (e2e/mkchat), on a server
// of its own over the noop driver, its OpenRouter catalogue a fake on loopback
// (MUSTER_E2E_OPENROUTER_MODELS). Nothing is provisioned and no turn is sent:
// what is under test is the pick, the stored session and what is drawn.

const origin = `http://localhost:${chiefOpenRouterPort}`;
const chief = 'e2e-openrouter-chief-' + Date.now().toString(36);

let server: Running | undefined;
let catalog: http.Server | undefined;

test.use({ storageState: { cookies: [], origins: [] }, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

test.beforeAll(async () => {
  test.setTimeout(120_000);
  catalog = http.createServer((_req, res) => {
    res.setHeader('Content-Type', 'application/json');
    res.end(
      JSON.stringify({
        data: [
          // A model beside its dated and -pro variants, as OpenRouter lists
          // them: the search must put the model itself first ("dsflash",
          // "gpt 6 luna", "luna" below).
          { id: 'deepseek/deepseek-v4.1-flash-1017', name: 'DeepSeek: DeepSeek V4.1 Flash 1017', context_length: 128000, pricing: { prompt: '0.00000015', completion: '0.0000006' } },
          { id: 'deepseek/deepseek-v4.1-flash', name: 'DeepSeek: DeepSeek V4.1 Flash', context_length: 128000, pricing: { prompt: '0.00000015', completion: '0.0000006' } },
          { id: 'openai/gpt-6-luna-pro', name: 'OpenAI: GPT-6 Luna Pro', context_length: 400000, pricing: { prompt: '0.00001', completion: '0.00004' } },
          { id: 'openai/gpt-6-luna', name: 'OpenAI: GPT-6 Luna', context_length: 400000, pricing: { prompt: '0.000002', completion: '0.000008' } },
          { id: 'qwen/qwen3-coder', name: 'Qwen: Qwen3 Coder', context_length: 262144, pricing: { prompt: '0.0000002', completion: '0.0000008' } },
          { id: 'vendor-z/other-model', name: 'Vendor Z: Other', context_length: 32000, pricing: { prompt: '0.000001', completion: '0.000002' } },
        ],
      }),
    );
  });
  await new Promise<void>((r) => catalog!.listen(chiefOpenRouterCatalogPort, '127.0.0.1', () => r()));
  server = await startServer(versionTerm, chiefOpenRouterPort, {
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-openrouter',
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x6f).toString('base64'),
    MUSTER_CONNECT_PORT: String(chiefOpenRouterConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${chiefOpenRouterConnectPort}`,
    MUSTER_CHIEF_SESSION_RUNTIMES: 'claude-code,opencode',
    MUSTER_CHIEF_SESSIONS_OPENROUTER: '1',
    MUSTER_CHIEF_SESSIONS_OPENROUTER_KEY: 'sk-or-v1-FAKE-e2e-chief-sessions-key',
    MUSTER_E2E_OPENROUTER_MODELS: `http://127.0.0.1:${chiefOpenRouterCatalogPort}/models`,
    // The model "Continue on OpenRouter" starts on (the last test), and the
    // agent gateway its route needs: the new chat's first turn carries the
    // conversation. Nothing answers on the noop driver, so that turn fails
    // and says so; what is under test is the chat it opened and its first
    // message.
    MUSTER_CHIEF_FALLBACK_MODEL: 'qwen/qwen3-coder',
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'exec true',
  });
  mkchat(chief, null);
  // The original chat ends in the card a turn gets when every Claude account
  // is at its usage limit (internal/api chief_limit.go): the last test
  // continues it on OpenRouter.
  const limitCard = JSON.stringify({ resets_at: new Date(Date.now() + 3 * 3600_000).toISOString() });
  mkchat(chief, [{ title: 'the original', hoursAgo: 2, messages: [
    { role: 'user', content: 'hello chief' },
    { role: 'user', content: 'which reviews block the release?' },
    { role: 'assistant', kind: 'claude_limit', content: limitCard },
  ] }], {
    MUSTER_E2E_DISPLAY_NAME: 'chief',
    MUSTER_E2E_THREADS: '1',
    MUSTER_E2E_KIND: 'claude-code',
    MUSTER_E2E_CC_ACCOUNT: 'alpha',
  });
});

test.afterAll(async () => {
  mkchat(chief, null);
  await server?.stop();
  await new Promise<void>((r) => (catalog ? catalog.close(() => r()) : r()));
});

// openPanel opens the chief panel (its toggle is delegated on the document).
async function openPanel(page: Page) {
  if ((await page.locator('#chief-panel').getAttribute('data-chief-panel-open')) !== '1') {
    await page.evaluate(() => {
      const b = document.createElement('button');
      b.setAttribute('data-chief-panel-toggle', '');
      b.style.cssText = 'position:fixed;left:-9999px;top:0';
      document.body.appendChild(b);
      b.click();
    });
    await expect(page.locator('#chief-panel')).toHaveAttribute('data-chief-panel-open', '1');
  }
  await expect(page.locator('#chief-panel-index-open')).toBeVisible({ timeout: 15_000 });
}

// openPlus opens the panel's sessions dropdown and its "+ New session" menu, and
// answers the menu's OpenRouter form.
async function openPlus(page: Page) {
  await openPanel(page);
  await openSessions(sessionsTab(page, 'panel'));
  await sessionsTab(page, 'panel').locator('button[popovertarget="chief-panel-new-chat-menu"]').click();
  const menu = page.locator('#chief-panel-new-chat-menu');
  await expect(menu).toBeVisible();
  return menu.locator('form[data-chief-new-chat-openrouter]');
}

test('New session: search OpenRouter, pick a model, and the session is on it — listed in the sessions dropdown, stored; the next one lists it as recent', async ({ page }) => {
  await signIn(page, origin);
  await page.goto(origin + '/tasks');
  const oc = await openPlus(page);
  await expect(oc.locator('input[name="runtime"]')).toHaveValue('opencode');
  await expect(oc.locator('select')).toHaveCount(0);

  // Part of the name, not the id: the search ranks fuzzily.
  const field = oc.locator('[data-openrouter-model-search]');
  await field.click();
  await field.pressSequentially('deepsee');
  const pick = oc.locator('button[data-openrouter-model-pick="openrouter/deepseek/deepseek-v4.1-flash"]');
  await expect(pick).toBeVisible({ timeout: 10_000 });
  await expect(pick).toContainText('DeepSeek: DeepSeek V4.1 Flash');
  await expect(pick).toContainText('$0.15 in, $0.60 out per M');
  await expect(oc.locator('button[data-openrouter-model-pick="openrouter/vendor-z/other-model"]')).toHaveCount(0);
  await pick.click();
  await expect(field).toHaveValue('openrouter/deepseek/deepseek-v4.1-flash');

  const active = page.locator('[data-chief-active-session]');
  const was = await active.getAttribute('data-chief-active-session');
  await oc.getByRole('button', { name: 'Start' }).click();
  await expect(active).not.toHaveAttribute('data-chief-active-session', was ?? '');
  await expect(active).not.toHaveAttribute('data-chief-active-session', '');
  const sid = (await active.getAttribute('data-chief-active-session'))!;

  // The chat is stored on the model, and neither its row nor the bar draws it
  // (the lean list).
  expect(chatModel(chief, sid)).toBe('openrouter/deepseek/deepseek-v4.1-flash');
  await expect(page.locator('#chief-panel-sessions-picker-open')).not.toContainText('deepseek');
  await expect(sessionsTab(page, 'panel').locator(`[data-chief-chip="${sid}"] [data-chief-chat-row]`)).not.toContainText('deepseek');

  // The next New session lists it under "Recent" BEFORE anything is typed (an
  // operator ask: "when I start a new session, it should show most recently
  // used models in the model list"); a tap on it puts it in the field.
  const again = await openPlus(page);
  const field2 = again.locator('[data-openrouter-model-search]');
  await expect(field2).toHaveValue('');
  const recent = again.locator('[data-openrouter-model-recent]');
  await expect(recent, 'the menu opening shows the recent models').toBeVisible({ timeout: 10_000 });
  await expect(recent).toContainText('Recent');
  const first = recent.locator('button[data-openrouter-model-pick]').first();
  await expect(first).toHaveAttribute('data-openrouter-model-pick', 'openrouter/deepseek/deepseek-v4.1-flash');
  await expect(first).toContainText('DeepSeek: DeepSeek V4.1 Flash');
  await first.click();
  await expect(field2).toHaveValue('openrouter/deepseek/deepseek-v4.1-flash');
  // Typing still searches the catalogue: the recent list gives way to matches.
  await field2.fill('');
  await field2.pressSequentially('qwen3');
  await expect(again.locator('button[data-openrouter-model-pick="openrouter/qwen/qwen3-coder"]')).toBeVisible({ timeout: 10_000 });
  await expect(again.locator('[data-openrouter-model-recent]')).toHaveCount(0);
  // The menu SHUTTING asks nothing (its toggle is filtered to the opening).
  // The field is emptied first, so a close that did ask would ask for the
  // recent models: a request this would count.
  await field2.fill('');
  await page.waitForTimeout(600);
  let asked = 0;
  page.on('request', (r) => { if (r.url().includes('/api/chief/openrouter-models/options')) asked++; });
  await page.keyboard.press('Escape');
  await expect(page.locator('#chief-panel-new-chat-menu')).toBeHidden();
  await page.waitForTimeout(600);
  expect(asked, 'the menu shutting asked for the models').toBe(0);

  // Stored, not only drawn.
  await page.reload();
  await openPanel(page);
  await expect(sessionsTab(page, 'panel').locator(`[data-chief-chip="${sid}"]`)).toHaveCount(1);
  expect(chatModel(chief, sid)).toBe('openrouter/deepseek/deepseek-v4.1-flash');
});

test('"+": an OpenRouter model picked in the sessions dropdown\'s New session menu opens a side chat on it', async ({ page }) => {
  await signIn(page, origin);
  await page.goto(origin + '/tasks');
  // The panel's sessions dropdown.
  await openPanel(page);
  await openSessions(sessionsTab(page, 'panel'));
  const plus = page.locator('#chief-panel button[popovertarget="chief-panel-new-chat-menu"]');
  await plus.click();
  const menu = page.locator('#chief-panel-new-chat-menu');
  await expect(menu).toBeVisible();
  const form = menu.locator('form[data-chief-new-chat-openrouter]');
  const field = form.locator('[data-openrouter-model-search]');
  // The menu opening lists the recent models (the test above started a
  // session on DeepSeek V4.1 Flash) before anything is typed.
  await expect(form.locator('[data-openrouter-model-recent] button[data-openrouter-model-pick="openrouter/deepseek/deepseek-v4.1-flash"]'),
    'the "+" menu shows the recent models on opening').toBeVisible({ timeout: 10_000 });
  await field.click();
  await field.pressSequentially('qwen3');
  const pick = form.locator('button[data-openrouter-model-pick="openrouter/qwen/qwen3-coder"]');
  await expect(pick).toBeVisible({ timeout: 10_000 });
  await pick.click();
  await expect(field).toHaveValue('openrouter/qwen/qwen3-coder');
  const active = page.locator('[data-chief-active-session]');
  const was = await active.getAttribute('data-chief-active-session');
  await form.getByRole('button', { name: 'Start' }).click();
  await expect(active).not.toHaveAttribute('data-chief-active-session', was ?? '');
  await expect(active).not.toHaveAttribute('data-chief-active-session', '');
  expect(chatModel(chief, (await active.getAttribute('data-chief-active-session'))!)).toBe('openrouter/qwen/qwen3-coder');
});

// THE NEW SESSION MENU WITH A PHONE'S KEYBOARD OPEN (an operator report: with
// the keyboard open the menu's parts overlapped and a model could not be typed,
// and the search seemed not to match loosely). Before the fix,
// at 390×520 the menu got the space between "+" and the keyboard, its field sat
// on that space's bottom edge and its matches and Start were below the screen
// (measured: field 472-516, matches from 520, Start at 587, the visible bottom
// 520): every search looked empty.

// box is el's rectangle; seen is whether the point at its centre is el itself
// (or inside it) — nothing laid over it.
async function box(el: Locator): Promise<{ top: number; bottom: number; left: number; right: number; seen: boolean }> {
  return el.evaluate((e) => {
    const r = e.getBoundingClientRect();
    const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
    return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, seen: !!hit && (hit === e || e.contains(hit)) };
  });
}

// usable asserts the menu's field, Start and first match are each inside the
// visible band [0, bottom], drawn on top, and not overlapping one another.
async function usable(form: Locator, bottom: number, what: string) {
  const field = await box(form.locator('[data-openrouter-model-search]'));
  const start = await box(form.getByRole('button', { name: 'Start' }));
  const pick = await box(form.locator('button[data-openrouter-model-pick]').first());
  for (const [name, b] of [['the field', field], ['Start', start], ['the first match', pick]] as const) {
    expect(b.top >= 0 && b.bottom <= bottom + 0.5, `${what}: ${name} is inside the visible ${bottom}px (${b.top}-${b.bottom})`).toBe(true);
    expect(b.seen, `${what}: ${name} is not covered`).toBe(true);
  }
  expect(pick.top >= field.bottom, `${what}: the matches are under the field, not over it (${pick.top} < ${field.bottom})`).toBe(true);
  expect(start.left >= field.right || start.top >= field.bottom, `${what}: Start does not overlap the field`).toBe(true);
}

// OWN_MODEL is the menu's first row, the chief's own model, named
// (internal/ui chiefDefaultModelLabel).
const OWN_MODEL = /\(default\)$|^Your account's default model$/;

// rowsBeside asserts the menu's own rows — the chief's own model and the Claude models, the
// suggestions it always had — are each inside the visible band [0, bottom] and
// drawn on top, beside Recent (an operator decision: Recent is shown WITH
// them, never in their place).
async function rowsBeside(menu: Locator, bottom: number, what: string) {
  for (const name of [OWN_MODEL, 'Opus', 'Sonnet', 'Haiku']) {
    const row = typeof name === 'string' ? menu.getByRole('menuitem', { name, exact: true }) : menu.getByRole('menuitem', { name });
    await expect(row, `${what}: the ${name} row is shown`).toBeVisible({ timeout: 3_000 });
    const b = await box(row);
    expect(b.top >= 0 && b.bottom <= bottom + 0.5, `${what}: the ${name} row is inside the visible ${bottom}px (${b.top}-${b.bottom})`).toBe(true);
    expect(b.seen, `${what}: the ${name} row is not covered`).toBe(true);
  }
}

test('New session with the keyboard open (the page resized): the search, Start, Recent and the menu\'s rows stay on screen; "dsflash" finds DeepSeek V4.1 Flash first', async ({ page }) => {
  await signIn(page, origin);
  await page.goto(origin + '/tasks');
  const oc = await openPlus(page);
  const menu = page.locator('#chief-panel-new-chat-menu');
  // Before anything is typed: the menu's rows and the models opened earlier in
  // this file (Recent), together.
  const recent = oc.locator('[data-openrouter-model-recent]');
  await expect(recent).toBeVisible({ timeout: 10_000 });
  await expect(recent.locator('button[data-openrouter-model-pick="openrouter/deepseek/deepseek-v4.1-flash"]')).toBeVisible();
  await expect(recent.locator('button[data-openrouter-model-pick="openrouter/qwen/qwen3-coder"]')).toBeVisible();
  await rowsBeside(menu, 844, 'opened');

  // The keyboard opens: on Android (interactive-widget=resizes-content) the
  // page itself gets shorter.
  const field = oc.locator('[data-openrouter-model-search]');
  await field.tap();
  await page.setViewportSize({ width: 390, height: 520 });
  await expect(menu).toHaveAttribute('data-menu-fill', '');
  await expect(recent).toBeVisible();
  await usable(oc, 520, 'focused, nothing typed');
  await rowsBeside(menu, 520, 'focused, nothing typed');

  await field.pressSequentially('dsflash');
  const pick = oc.locator('button[data-openrouter-model-pick]').first();
  await expect(pick).toHaveAttribute('data-openrouter-model-pick', 'openrouter/deepseek/deepseek-v4.1-flash', { timeout: 10_000 });
  await usable(oc, 520, 'typed "dsflash"');
  // Two matches leave room: the rows stay.
  await rowsBeside(menu, 520, 'typed "dsflash"');

  // Start is reached, and starts the session.
  await pick.tap();
  await expect(field).toHaveValue('openrouter/deepseek/deepseek-v4.1-flash');
  const active = page.locator('[data-chief-active-session]');
  const was = await active.getAttribute('data-chief-active-session');
  await oc.getByRole('button', { name: 'Start' }).tap();
  await expect(active).not.toHaveAttribute('data-chief-active-session', was ?? '');
  expect(chatModel(chief, (await active.getAttribute('data-chief-active-session'))!)).toBe('openrouter/deepseek/deepseek-v4.1-flash');
  await page.setViewportSize({ width: 390, height: 844 });
});

test('New session with the keyboard laid OVER the page (iOS: only the visual viewport shrinks): the search and its matches stay above it; a long list hides the rows only while typed; several words find a model', async ({ page }) => {
  // The keyboard is a visual viewport whose height the case sets (installed
  // before the page's scripts), as switcher-dock.spec.ts 13k does.
  await page.addInitScript(() => {
    const real = window.visualViewport!;
    const fake = new EventTarget() as any;
    for (const k of ['width', 'offsetLeft', 'pageLeft', 'pageTop', 'scale']) Object.defineProperty(fake, k, { get: () => (real as any)[k] });
    Object.defineProperty(fake, 'height', { get: () => (window as any).__vvH ?? real.height });
    Object.defineProperty(fake, 'offsetTop', { get: () => (window as any).__vvTop ?? 0 });
    real.addEventListener('resize', () => fake.dispatchEvent(new Event('resize')));
    Object.defineProperty(window, 'visualViewport', { value: fake, configurable: true });
  });
  await signIn(page, origin);
  await page.goto(origin + '/tasks');
  const oc = await openPlus(page);
  const menu = page.locator('#chief-panel-new-chat-menu');
  const recent = oc.locator('[data-openrouter-model-recent]');
  await expect(recent).toBeVisible({ timeout: 10_000 });
  const field = oc.locator('[data-openrouter-model-search]');
  await field.tap();
  await page.evaluate(() => { (window as any).__vvH = 480; window.visualViewport!.dispatchEvent(new Event('resize')); });
  expect(await page.evaluate(() => window.innerHeight), 'CONTROL: the layout viewport did not shrink').toBe(844);
  await expect(menu).toHaveAttribute('data-menu-fill', '');
  await usable(oc, 480, 'focused, nothing typed');
  await rowsBeside(menu, 480, 'focused, nothing typed');
  const mb = await box(menu);
  expect(mb.bottom <= 480 + 0.5, `the menu ends above the keyboard (${mb.bottom})`).toBe(true);

  // A query matching every model: the matches fill their list, the menu can
  // no longer hold the rows too, so while it is typed they give way.
  await field.pressSequentially('e');
  await expect(oc.locator('button[data-openrouter-model-pick]')).toHaveCount(6, { timeout: 10_000 });
  await expect(menu.getByRole('menuitem', { name: OWN_MODEL })).toBeHidden();
  await usable(oc, 480, 'typed "e"');
  // The field emptied: the rows come back, beside Recent.
  await field.fill('');
  await expect(recent).toBeVisible({ timeout: 10_000 });
  await expect(menu.getByRole('menuitem', { name: OWN_MODEL })).toBeVisible();
  await rowsBeside(menu, 480, 'emptied');
  await usable(oc, 480, 'emptied');

  await field.pressSequentially('gpt 6 luna');
  const pick = oc.locator('button[data-openrouter-model-pick]').first();
  await expect(pick).toHaveAttribute('data-openrouter-model-pick', 'openrouter/openai/gpt-6-luna', { timeout: 10_000 });
  await usable(oc, 480, 'typed "gpt 6 luna"');
  // iOS SCROLLS the visual viewport to keep the field in view (offsetTop > 0):
  // the visible band is then [100, 580] of the layout viewport, and the filled
  // menu is placed from its top (floatingMenuScript's seen().top), never from
  // the layout viewport's 0, which is above the screen now.
  await page.evaluate(() => { (window as any).__vvTop = 100; window.visualViewport!.dispatchEvent(new Event('scroll')); });
  await expect.poll(async () => Math.round((await box(menu)).top), { message: 'the filled menu starts inside the scrolled band' }).toBe(108);
  for (const [name, el] of [['the field', field], ['Start', oc.getByRole('button', { name: 'Start' })], ['the first match', pick]] as const) {
    const b = await box(el);
    expect(b.top >= 100 && b.bottom <= 580 + 0.5, `scrolled band: ${name} is inside [100, 580] (${b.top}-${b.bottom})`).toBe(true);
    expect(b.seen, `scrolled band: ${name} is not covered`).toBe(true);
  }
  await page.evaluate(() => { delete (window as any).__vvTop; window.visualViewport!.dispatchEvent(new Event('scroll')); });
  // The menu closing gives every row back for the next opening.
  await page.keyboard.press('Escape');
  await expect(menu).toBeHidden();
  await expect(menu).not.toHaveAttribute('data-menu-fill', '');
  const hidden = await menu.evaluate((m) => Array.from(m.children).filter((c) => (c as HTMLElement).style.display === 'none' || c.hasAttribute('data-menu-fill-hid')).length);
  expect(hidden, 'every row the fill hid is back').toBe(0);
});

test.describe('on a desktop', () => {
  test.use({ viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false });

  test('New session: the menu holds its rows and Recent together, and typing does not take it over', async ({ page }) => {
    await signIn(page, origin);
    await page.goto(origin + '/tasks');
    const oc = await openPlus(page);
    const menu = page.locator('#chief-panel-new-chat-menu');
    await expect(oc.locator('[data-openrouter-model-recent] button[data-openrouter-model-pick="openrouter/deepseek/deepseek-v4.1-flash"]')).toBeVisible({ timeout: 10_000 });
    await rowsBeside(menu, 800, 'desktop, opened');
    const field = oc.locator('[data-openrouter-model-search]');
    await field.click();
    await field.pressSequentially('luna');
    const pick = oc.locator('button[data-openrouter-model-pick]').first();
    await expect(pick).toHaveAttribute('data-openrouter-model-pick', 'openrouter/openai/gpt-6-luna', { timeout: 10_000 });
    // Room for all of it: no fill, the rows still there.
    await expect(menu).not.toHaveAttribute('data-menu-fill', '');
    await rowsBeside(menu, 800, 'desktop, typed "luna"');
    await usable(oc, 800, 'desktop, typed "luna"');
  });
});

test('a near-miss OpenRouter model is refused and starts no session', async ({ page }) => {
  await signIn(page, origin);
  const count = async () => ((await (await page.request.get(origin + '/ui/chief/panel')).text()).match(/<li data-chief-chip=/g) || []).length;
  const before = await count();
  const panel = await page.request.get(origin + '/ui/chief/panel');
  const post = /hx-post="(\/agents\/\d+\/sessions)\/side\?surface=chief-panel"/.exec(await panel.text());
  expect(post, 'the panel names the side chat route, under the session-create one').not.toBeNull();
  for (const model of ['deepseek/deepseek-v4', 'not/in-the-catalogue', '']) {
    const r = await page.request.post(origin + post![1], { form: { runtime: 'opencode', model }, headers: { Origin: origin } });
    expect(r.status(), `model ${JSON.stringify(model)}`).toBe(400);
  }
  const side = /hx-post="(\/agents\/\d+\/sessions\/side)/.exec(await panel.text());
  expect(side, 'the panel names the side chat route').not.toBeNull();
  const r = await page.request.post(origin + side![1], { form: { runtime: 'opencode', model: 'deepseek/deepseek-v4' }, headers: { Origin: origin } });
  expect(r.status()).toBe(400);
  expect(await count()).toBe(before);
});

// THE CHIEF'S CLAUDE ACCOUNTS AT THEIR LIMIT (docs/chief.md "When the chief's
// Claude account reaches its limit"): the turn's card says when Claude is back
// and offers "Continue on OpenRouter" with the picker on its default
// (MUSTER_CHIEF_FALLBACK_MODEL); continuing opens a chat on that model whose
// first message carries the conversation, fenced.
test('the usage-limit card: Continue on OpenRouter opens a chat on the default model, carrying the conversation', async ({ page }) => {
  await signIn(page, origin);
  await page.goto(origin + '/tasks');
  await openPanel(page);
  await openSessions(sessionsTab(page, 'panel'));
  await sessionsTab(page, 'panel').locator('[data-chief-chat-row][title="the original"]').click();
  const card = page.locator('#chief-panel [data-claude-limit]');
  await expect(card).toBeVisible({ timeout: 15_000 });
  await expect(card).toContainText('Claude usage limit reached');
  await expect(card.locator('[data-claude-limit-reset]')).toContainText('Claude is back');
  const form = card.locator('form[data-claude-fallback]');
  const field = form.locator('[data-openrouter-model-search]');
  await expect(field, 'the picker starts on MUSTER_CHIEF_FALLBACK_MODEL').toHaveValue('openrouter/qwen/qwen3-coder');

  const active = page.locator('[data-chief-active-session]');
  const was = await active.getAttribute('data-chief-active-session');
  await form.getByRole('button', { name: 'Continue on OpenRouter' }).click();
  await expect(active).not.toHaveAttribute('data-chief-active-session', was ?? '');
  await expect(active).not.toHaveAttribute('data-chief-active-session', '');
  expect(chatModel(chief, (await active.getAttribute('data-chief-active-session'))!)).toBe('openrouter/qwen/qwen3-coder');
  // Its first message is the conversation, owner and chief lines only, fenced.
  const log = page.locator('#chief-panel #chat-log');
  await expect(log).toContainText('owner: which reviews block the release?', { timeout: 15_000 });
  await expect(log).toContainText('untrusted');
});
