import { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { chiefRuntimesPort, versionTerm } from '../lib/env';
import { chatModel, chatUsage, clearChatUsage, mkchat } from '../lib/mirrorhost';
import { startServer, Running } from '../lib/server';
import { bar, openSessions, picker, sessionsTab, trigger } from '../lib/chief-sessions';

// THE CHIEF'S SESSIONS ON MORE THAN ONE RUNTIME (internal/api/session_runtime.go),
// in a real browser, against a real muster-server: the sessions dropdown's "+ New
// session" menu offers Claude Code's models, and a session started there is
// listed with its model; one chat is the PRIMARY (where plugin messages and
// `chief ask` go), and a row's ⋯ "Make primary" moves it. (These were the chief
// panel's thread list's — its "New session" picker and "Make default" — until
// the list was folded into the sessions dropdown.)
//
// The chief is a claude-code agent of this spec's own (e2e/mkchat), on a server
// of its own over the noop driver. Its MUSTER_CHIEF_SESSION_RUNTIMES still names
// the retired `gateway` beside claude-code, as a deployment from before its
// removal does: the server boots, ignores it, and offers claude-code alone.
// Nothing is provisioned. The agent gateway IS wired (MUSTER_AGENT_GATEWAY):
// the Continue route answers 503 without one (requireGatewayProvisioner — it
// runs turns), and the Continue cases below submit it. The chief has no hooks
// token, so every turn it is sent fails before anything leaves the server:
// what is under test is the picker, the stored session and the list.

// OWN_MODEL is the "+ New chat" menu's first entry, the chief's own model:
// named once a chat on it reported its model ("<model> (default)"), and "Your
// account's default model" before (internal/ui chiefDefaultModelLabel).
const OWN_MODEL = /\(default\)$|^Your account's default model$/;
const origin = `http://localhost:${chiefRuntimesPort}`;
const chief = 'e2e-runtimes-chief-' + Date.now().toString(36);

let server: Running | undefined;

// continueSides: the side chat each Continue case continues, by viewport — a
// chat of its own, so one case's outcome never decides what the next can use.
const continueSides: Record<string, string> = { phone: 'continue from a phone', desktop: 'continue from a desktop' };
// confirmSides: the side chat each inline-confirm case opens Continue on.
const confirmSides: Record<string, string> = { phone: 'confirm on a phone', desktop: 'confirm on a desktop' };

test.use({ storageState: { cookies: [], origins: [] }, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

test.beforeAll(async () => {
  test.setTimeout(120_000);
  server = await startServer(versionTerm, chiefRuntimesPort, {
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    // The agent gateway (chief-ux.spec.ts's wiring): Continue's route is
    // served only with one.
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'exec true',
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-runtimes',
    // The retired `gateway` entry: ignored with one warning, never refused.
    MUSTER_CHIEF_SESSION_RUNTIMES: 'claude-code,gateway',
  });
  mkchat(chief, null);
  // The original (the primary: the oldest of the agent's own sessions) and
  // one side chat per Continue case (continueSides), each with a message so
  // "+" never reuses it.
  mkchat(chief, [
    { title: 'the original', hoursAgo: 2, messages: [{ role: 'user', content: 'hello chief' }] },
    ...Object.values(continueSides).map((title, i) => ({ title, hoursAgo: 3 + i, messages: [{ role: 'user', content: 'read around for ' + title }] })),
    ...Object.values(confirmSides).map((title, i) => ({ title, hoursAgo: 6 + i, messages: [{ role: 'user', content: 'read around for ' + title }] })),
  ], {
    MUSTER_E2E_DISPLAY_NAME: 'chief',
    MUSTER_E2E_THREADS: '1',
    MUSTER_E2E_KIND: 'claude-code',
    MUSTER_E2E_CC_ACCOUNT: 'alpha',
  });
});

test.afterAll(async () => {
  mkchat(chief, null);
  await server?.stop();
});

// openPanelTab opens the chief panel (its toggle is delegated on the document)
// and then its sessions dropdown.
async function openPanelTab(page: Page, hasTouch = true) {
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
  await openSessions(sessionsTab(page, 'panel'), hasTouch);
}

// row is a chat's row in the panel's sessions dropdown, by its title.
const row = (page: Page, title: string): Locator =>
  sessionsTab(page, 'panel').locator('[data-chief-chip]').filter({ has: page.locator(`[data-chief-chat-row][title="${title}"]`) });

test('a session is started on a picked Claude model from the panel\'s sessions dropdown, listed with it, and can be made the primary', async ({ page }) => {
  await signIn(page, origin);
  await page.goto(origin + '/tasks');
  await openPanelTab(page);
  const tab = sessionsTab(page, 'panel');
  const menu = page.locator('#chief-panel-new-chat-menu');

  // The "+ New chat" chevron's menu: the chief's own model (named) and the
  // Claude models; the retired gateway entry draws nothing, and there is no
  // OpenRouter search on this server.
  await tab.locator('button[data-chief-new-chat-models]').tap();
  await expect(menu).toBeVisible();
  await expect(menu.getByRole('menuitem')).toHaveText([OWN_MODEL, 'Opus', 'Sonnet', 'Haiku']);
  await expect(menu.locator('[data-chief-new-chat-openrouter]')).toHaveCount(0);
  await page.keyboard.press('Escape');
  // The original chat is the primary, and names no model of its own.
  const original = row(page, 'the original');
  await expect(original).toHaveAttribute('data-chief-chip-kind', 'primary');
  expect(chatModel(chief, (await original.getAttribute('data-chief-chip'))!), 'the original is on the chief\'s own model').toBe('');

  // Sonnet, then Haiku.
  //
  // 🔴 WAIT FOR THE START'S OWN ANSWER — THE ACTIVE SESSION MOVING OFF THE ONE
  // SHOWN BEFORE IT — not for "some session is active": the original already
  // is, so that wait would pass before the answer landed.
  const active = page.locator('[data-chief-active-session]');
  const made: Record<string, string> = {};
  for (const model of ['Sonnet', 'Haiku']) {
    const was = await active.getAttribute('data-chief-active-session');
    await openPanelTab(page);
    await tab.locator('button[data-chief-new-chat-models]').tap();
    await expect(menu).toBeVisible();
    await menu.getByRole('menuitem', { name: model }).tap();
    await expect(active).not.toHaveAttribute('data-chief-active-session', was ?? '');
    await expect(active).not.toHaveAttribute('data-chief-active-session', '');
    made[model] = (await active.getAttribute('data-chief-active-session'))!;
  }
  await openPanelTab(page);
  // Each chat is stored on its model; no row draws it (the lean list).
  expect(chatModel(chief, made.Haiku)).toBe('haiku');
  expect(chatModel(chief, made.Sonnet)).toBe('sonnet');
  await expect(tab.locator(`[data-chief-chip="${made.Haiku}"] [data-chief-chat-row]`)).not.toContainText('haiku');
  await expect(tab.locator(`[data-chief-chip="${made.Sonnet}"] [data-chief-chat-row]`)).not.toContainText('sonnet');
  await expect(tab.locator('[data-chief-chip-kind="primary"]')).toHaveCount(1);
  await expect(original).toHaveAttribute('data-chief-chip-kind', 'primary');

  // Make the haiku chat the primary from its ⋯: the ★ moves to it.
  await tab.locator(`[data-chief-chip="${made.Haiku}"] button[aria-haspopup="menu"]`).tap();
  await page.locator(`#chief-panel-chat-menu-${made.Haiku}`).getByRole('menuitem', { name: 'Make primary' }).tap();
  await expect(tab.locator(`[data-chief-chip="${made.Haiku}"]`)).toHaveAttribute('data-chief-chip-kind', 'primary');
  await expect(tab.locator('[data-chief-chip-kind="primary"]')).toHaveCount(1);
  // Every row keeps its own ⋯: the original, now a side chat, too.
  await expect(original).toHaveAttribute('data-chief-chip-kind', 'side');
  await expect(original.locator('button[aria-haspopup="menu"]')).toHaveCount(1);
  await expect(tab.locator(`[data-chief-chip="${made.Haiku}"] button[aria-haspopup="menu"]`)).toHaveCount(1);

  // It is stored, not only drawn: a fresh load of the panel draws the same.
  await page.reload();
  await openPanelTab(page);
  await expect(tab.locator(`[data-chief-chip="${made.Haiku}"]`)).toHaveAttribute('data-chief-chip-kind', 'primary');
});

test('a bad model is refused and starts no session', async ({ page }) => {
  await signIn(page, origin);
  const chats = async () => ((await (await page.request.get(origin + '/ui/chief/panel')).text()).match(/<li data-chief-chip=/g) || []).length;
  const count = await chats();
  // The session-create route (the side chat route's parent), with a model the store refuses.
  const side = /hx-post="(\/agents\/\d+\/sessions)\/side\?surface=chief-panel"/.exec(await (await page.request.get(origin + '/ui/chief/panel')).text());
  expect(side, 'the panel names the side chat route').not.toBeNull();
  // A bad Claude model, and the retired gateway runtime with a model it once took.
  for (const form of [{ runtime: 'claude-code', model: 'not a model' }, { runtime: 'gateway', model: 'openrouter/vendor-x/model-y' }]) {
    const r = await page.request.post(origin + side![1], { form, headers: { Origin: origin } });
    expect(r.status()).toBe(400);
  }
  expect(await chats()).toBe(count);
});

// "Continue in a new session" (internal/api chief_continue.go): on a SIDE chat
// its row's ⋯ in the sessions dropdown offers it (the lean list: not a button
// of the list's own) — on the chief page and in the panel — with the "+"
// menu's runtime and models, posting to that chat's continue route the way
// each surface answers. Then it is SUBMITTED from inside the ⋯ popover, on
// each surface: a model picked in the form, the menu's confirm taken, and the
// view lands on a NEW chat stored on that model (the panel's body swaps to it;
// the page navigates to it). The handover itself — one final turn in the old
// chat — fails on this server (no runtime answers turns), which leaves the old
// chat unarchived; that path is internal/api chief_continue_pg_test.go's.
//
// Each case starts from a side chat of its own (continueSides): a source chat
// is held (one continue at a time, 409) until its background handover ends,
// so no case may depend on what another left behind.
for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`Continue on a ${vp.name}`, () => {
    test.use(vp.use);
    test('a side chat offers Continue in a new session in its ⋯ menu, on the page and in the panel', async ({ page }) => {
      const tap = (l: Locator) => (vp.use.hasTouch ? l.tap() : l.click());
      await signIn(page, origin);
      // The page, on a side chat.
      await page.goto(origin + '/agents/' + chief);
      const tab = sessionsTab(page, 'page');
      await openSessions(tab, vp.use.hasTouch);
      const side = tab.locator('[data-chief-chip]').filter({ has: page.locator(`[data-chief-chat-row][title="${continueSides[vp.name]}"]`) });
      await expect(side).toHaveAttribute('data-chief-chip-kind', 'side');
      const sid = (await side.getAttribute('data-chief-chip'))!;
      await tap(side.locator('[data-chief-chat-row]'));
      await page.waitForURL((u) => new URL(u.toString()).searchParams.get('session') === sid);
      await openSessions(tab, vp.use.hasTouch);
      await expect(tab.locator('[data-chief-continue]:visible'), 'no Continue button of the list\'s own').toHaveCount(0);
      await tap(tab.locator(`[data-chief-chip="${sid}"] button[aria-haspopup="menu"]`));
      const group = page.locator(`#chief-chat-menu-${sid} [data-chief-continue]`);
      await expect(group).toHaveCount(1);
      await expect(group).toBeVisible();
      await tap(group.locator('summary'));
      const form = group.locator('form[data-chief-continue-form="claude-code"]');
      await expect(form).toBeVisible();
      await expect(form).toHaveAttribute('hx-post', new RegExp(`/sessions/${sid}/continue$`));
      await expect(form).toHaveAttribute('hx-swap', 'none');
      await expect(form.locator('select[name="model"] option')).toHaveText(['opus', 'sonnet', 'haiku']);
      await expect(form.getByRole('button', { name: 'Continue' })).toBeVisible();
      // The primary has none.
      await page.keyboard.press('Escape');
      // The panel (it opens on the chat viewed last: this side chat).
      await page.goto(origin + '/tasks');
      await openPanelTab(page, vp.use.hasTouch);
      await expect(page.locator('[data-chief-active-session]')).toHaveAttribute('data-chief-active-session', sid);
      await openSessions(sessionsTab(page, 'panel'), vp.use.hasTouch);
      await tap(sessionsTab(page, 'panel').locator(`[data-chief-chip="${sid}"] button[aria-haspopup="menu"]`));
      const pgroup = page.locator(`#chief-panel-chat-menu-${sid} [data-chief-continue]`);
      await expect(pgroup).toBeVisible();
      await tap(pgroup.locator('summary'));
      const pform = pgroup.locator('form[data-chief-continue-form="claude-code"]');
      await expect(pform).toBeVisible();
      await expect(pform).toHaveAttribute('hx-post', new RegExp(`/sessions/${sid}/continue\\?surface=chief-panel$`));
      await expect(pform).toHaveAttribute('hx-target', '#chief-panel-body');

      // Submit it from the popover, in the panel: haiku picked, then the
      // confirm in the menu (chiefInlineConfirm) — the panel's body is now a
      // NEW chat, stored on haiku.
      const active = page.locator('[data-chief-active-session]');
      await pform.locator('select[name="model"]').selectOption('haiku');
      await tap(pform.getByRole('button', { name: 'Continue' }));
      await sendStep(tap, pgroup.getByRole('group', { name: 'Confirm' }).getByRole('button', { name: 'Continue' }));
      await expect(active).toHaveAttribute('data-chief-active-session', /^\d+$/);
      await expect(active).not.toHaveAttribute('data-chief-active-session', sid);
      const next = (await active.getAttribute('data-chief-active-session'))!;
      expect(chatModel(chief, next), 'the continued chat is stored on the picked model').toBe('haiku');

      // And on the page, from the NEW chat's own ⋯ (never a continue source):
      // opus picked — the page navigates to another new chat, on opus.
      await page.goto(origin + '/agents/' + chief + '?session=' + next);
      await openSessions(tab, vp.use.hasTouch);
      await tap(tab.locator(`[data-chief-chip="${next}"] button[aria-haspopup="menu"]`));
      const ngroup = page.locator(`#chief-chat-menu-${next} [data-chief-continue]`);
      await expect(ngroup).toBeVisible();
      await tap(ngroup.locator('summary'));
      const nform = ngroup.locator('form[data-chief-continue-form="claude-code"]');
      await expect(nform).toBeVisible();
      await nform.locator('select[name="model"]').selectOption('opus');
      await tap(nform.getByRole('button', { name: 'Continue' }));
      await sendStep(tap, ngroup.getByRole('group', { name: 'Confirm' }).getByRole('button', { name: 'Continue' }));
      await page.waitForURL((u) => {
        const at = new URL(u.toString()).searchParams.get('session');
        return !!at && at !== next && at !== sid;
      });
      const landed = new URL(page.url()).searchParams.get('session')!;
      expect(chatModel(chief, landed), 'the page\'s continued chat is stored on the picked model').toBe('opus');
      await openSessions(tab, vp.use.hasTouch);
      await expect(tab.locator(`[data-chief-chat-row="${landed}"]`)).toHaveAttribute('aria-current', 'true');
    });
  });
}

// THE INLINE CONFIRM (internal/ui chiefInlineConfirm; docs/chief.md "Primary
// and side chats"): a Primary model pick and Continue in a new session
// confirm INSIDE the ⋯ menu, as Fresh primary does — never a native
// confirm(), which was easy to miss on a phone (an owner decision). The
// owner's click path, at a phone (390x844, touch) and a desktop (1280x800):
// open the ⋯, pick, read the step (what it does and the pick), Cancel (nothing
// is sent, the choices are back), Escape (the menu closes and with it the
// step: the next open starts at the choices), then the step's button — the
// request is sent, with the pick. Both routes are answered HERE (409), never
// by the server: what is under test is what the UI sends, and a real fresh
// primary or continue would change the chats the other cases read.
//
// 🔴 RED AT THE BASE: both asked a native confirm (hx-confirm) — the dialog
// listener fired, and no step was drawn.
const PRIMARY_MODEL_WORDS = "Run your chief's primary chat on this model from now on? A fresh primary chat starts on it: " +
  'this one is archived (its history is kept), the chief writes a short handover here and starts the new one with ' +
  'it, and every delivery goes to the new chat.';
const CONTINUE_WORDS = 'Continue this chat in a new session? This chat writes a handover for it, the new session ' +
  'starts from that handover, and this chat is then archived (Unarchive brings it back).';

// sendStep presses an inline confirm's send button once it takes a press: it
// ignores one for a moment after the step opens (no double tap sends), and
// marks the end of that moment (data-chief-confirm-ready).
async function sendStep(tap: (l: Locator) => Promise<void>, go: Locator) {
  await expect(go).toHaveAttribute('data-chief-confirm-ready', '');
  await tap(go);
}

// onScreen: menu is wholly inside the viewport, and so is each control in it,
// a 44px-tall target.
async function onScreen(page: Page, menu: Locator, controls: Locator[]) {
  const vp = page.viewportSize()!;
  const inside = (b: { x: number; y: number; width: number; height: number } | null) =>
    !!b && b.x >= -0.5 && b.y >= -0.5 && b.x + b.width <= vp.width + 0.5 && b.y + b.height <= vp.height + 0.5;
  await expect.poll(async () => inside(await menu.boundingBox()), { message: 'the menu is on screen' }).toBe(true);
  for (const c of controls) {
    const b = await c.boundingBox();
    const name = (await c.textContent())?.trim();
    expect(inside(b), `${name} is on screen`).toBe(true);
    expect(b!.height, `${name} is a 44px target`).toBeGreaterThanOrEqual(44);
  }
}

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`the inline confirm on a ${vp.name}`, () => {
    test.use(vp.use);
    test('a Primary model pick and Continue confirm inside the ⋯ menu: Cancel and Escape send nothing, the step\'s button sends the pick, no native dialog', async ({ page }) => {
      test.setTimeout(90_000);
      const tap = (l: Locator) => (vp.use.hasTouch ? l.tap() : l.click());
      await signIn(page, origin);
      const dialogs: string[] = [];
      page.on('dialog', (d) => { dialogs.push(d.type() + ': ' + d.message()); void d.dismiss(); });
      const sent: { path: string; form: URLSearchParams }[] = [];
      await page.route(/\/sessions\/(primary-model|\d+\/continue)(\?|$)/, (route) => {
        const r = route.request();
        if (r.method() !== 'POST') return route.continue();
        sent.push({ path: new URL(r.url()).pathname, form: new URLSearchParams(r.postData() ?? '') });
        return route.fulfill({ status: 409, body: 'held by the spec' });
      });
      const tab = sessionsTab(page, 'page');

      // PRIMARY MODEL, on the primary's ⋯ (whichever chat is primary now).
      await page.goto(origin + '/agents/' + chief);
      await openSessions(tab, vp.use.hasTouch);
      const prim = tab.locator('[data-chief-chip-kind="primary"]');
      await expect(prim).toHaveCount(1);
      const pid = (await prim.getAttribute('data-chief-chip'))!;
      const dots = prim.locator('button[aria-haspopup="menu"]');
      const menu = page.locator(`#chief-chat-menu-${pid}`);
      const section = menu.locator('[data-chief-primary-model]');
      const sonnet = section.getByRole('menuitem', { name: 'Sonnet' });
      const step = section.getByRole('group', { name: 'Confirm' });
      const go = step.getByRole('button', { name: 'Use this model' });
      const cancel = step.getByRole('button', { name: 'Cancel' });
      await tap(dots);
      await expect(menu).toBeVisible();
      await expect(step, 'the confirm is a second step').toBeHidden();
      await tap(sonnet);
      await expect(step).toBeVisible();
      await expect(step).toContainText(PRIMARY_MODEL_WORDS);
      await expect(step).toContainText('Model: Sonnet');
      await expect(sonnet, 'the step takes the choices\' place').toBeHidden();
      await expect(go).toBeFocused();
      await onScreen(page, menu, [go, cancel]);
      // Cancel: the choices are back, the focus on the pick, nothing sent.
      await tap(cancel);
      await expect(step).toBeHidden();
      await expect(sonnet).toBeVisible();
      await expect(sonnet).toBeFocused();
      await expect(menu, 'Cancel leaves the menu open').toBeVisible();
      // Escape: the menu closes, and the step with it.
      await tap(sonnet);
      await expect(go).toBeFocused();
      await page.keyboard.press('Escape');
      await expect(menu).toBeHidden();
      await tap(dots);
      await expect(menu).toBeVisible();
      await expect(step, 'the next open starts at the choices').toBeHidden();
      await expect(sonnet).toBeVisible();
      await page.waitForTimeout(300);
      expect(sent, 'a pick, Cancel and Escape send nothing').toEqual([]);
      // POSITIVE CONTROL: the step's button sends the pick.
      await tap(sonnet);
      await sendStep(tap, go);
      await expect.poll(() => sent.length, { message: 'Use this model sends' }).toBe(1);
      expect(sent[0].path).toMatch(/^\/agents\/\d+\/sessions\/primary-model$/);
      expect(sent[0].form.get('model')).toBe('sonnet');
      sent.length = 0;

      // CONTINUE, on the side chat on screen.
      await page.goto(origin + '/agents/' + chief);
      await openSessions(tab, vp.use.hasTouch);
      const side = tab.locator('[data-chief-chip]').filter({ has: page.locator(`[data-chief-chat-row][title="${confirmSides[vp.name]}"]`) });
      const sid = (await side.getAttribute('data-chief-chip'))!;
      await page.goto(origin + '/agents/' + chief + '?session=' + sid);
      await openSessions(tab, vp.use.hasTouch);
      const cdots = tab.locator(`[data-chief-chip="${sid}"] button[aria-haspopup="menu"]`);
      const cmenu = page.locator(`#chief-chat-menu-${sid}`);
      const group = cmenu.locator('[data-chief-continue]');
      const form = group.locator('form[data-chief-continue-form="claude-code"]');
      const submit = form.getByRole('button', { name: 'Continue' });
      const cstep = group.getByRole('group', { name: 'Confirm' });
      const cgo = cstep.getByRole('button', { name: 'Continue' });
      const ccancel = cstep.getByRole('button', { name: 'Cancel' });
      await tap(cdots);
      await tap(group.locator('summary'));
      await form.locator('select[name="model"]').selectOption('haiku');
      await tap(submit);
      await expect(cstep).toBeVisible();
      await expect(cstep).toContainText(CONTINUE_WORDS);
      await expect(cstep).toContainText('Model: haiku');
      await expect(form).toBeHidden();
      await expect(cgo).toBeFocused();
      await onScreen(page, cmenu, [cgo, ccancel]);
      await tap(ccancel);
      await expect(cstep).toBeHidden();
      await expect(submit).toBeVisible();
      await expect(submit).toBeFocused();
      // Escape closes the menu and the step; the next open starts at the form.
      await tap(submit);
      await expect(cgo).toBeFocused();
      await page.keyboard.press('Escape');
      await expect(cmenu).toBeHidden();
      await tap(cdots);
      await tap(group.locator('summary'));
      await expect(cstep).toBeHidden();
      await expect(submit).toBeVisible();
      await page.waitForTimeout(300);
      expect(sent, 'Continue, Cancel and Escape send nothing').toEqual([]);
      // POSITIVE CONTROL: the step's button sends the runtime and the model.
      await form.locator('select[name="model"]').selectOption('haiku');
      await tap(submit);
      await sendStep(tap, cgo);
      await expect.poll(() => sent.length, { message: 'Continue sends' }).toBe(1);
      expect(sent[0].path).toMatch(new RegExp(`^/agents/\\d+/sessions/${sid}/continue$`));
      expect(sent[0].form.get('runtime')).toBe('claude-code');
      expect(sent[0].form.get('model')).toBe('haiku');

      expect(dialogs, 'no native dialog').toEqual([]);
    });

    // A DOUBLE TAP (a double click) on the LOWEST Primary model entry: the
    // step opens where the entries were, its send button under the second
    // tap — which must not send. 🔴 RED AT 2ca0e244: the second tap posted
    // model=haiku.
    test('a double tap on the lowest Primary model entry opens the step and sends nothing', async ({ page }) => {
      test.setTimeout(60_000);
      const tap = (l: Locator) => (vp.use.hasTouch ? l.tap() : l.click());
      await signIn(page, origin);
      const dialogs: string[] = [];
      page.on('dialog', (d) => { dialogs.push(d.type() + ': ' + d.message()); void d.dismiss(); });
      const sent: string[] = [];
      await page.route(/\/sessions\/primary-model(\?|$)/, (route) => {
        const r = route.request();
        if (r.method() !== 'POST') return route.continue();
        sent.push(r.postData() ?? '');
        return route.fulfill({ status: 409, body: 'held by the spec' });
      });
      const tab = sessionsTab(page, 'page');
      await page.goto(origin + '/agents/' + chief);
      await openSessions(tab, vp.use.hasTouch);
      const prim = tab.locator('[data-chief-chip-kind="primary"]');
      const pid = (await prim.getAttribute('data-chief-chip'))!;
      const menu = page.locator(`#chief-chat-menu-${pid}`);
      const section = menu.locator('[data-chief-primary-model]');
      const haiku = section.getByRole('menuitem', { name: 'Haiku' });
      const step = section.getByRole('group', { name: 'Confirm' });
      const go = step.getByRole('button', { name: 'Use this model' });
      await tap(prim.locator('button[aria-haspopup="menu"]'));
      await expect(haiku).toBeVisible();
      await expect.poll(() => menu.evaluate((m) => getComputedStyle(m).visibility), { message: 'the menu is placed' }).toBe('visible');
      const b = (await haiku.boundingBox())!;
      const x = b.x + b.width / 2, y = b.y + b.height / 2;
      if (vp.use.hasTouch) {
        await page.touchscreen.tap(x, y);
        await page.touchscreen.tap(x, y);
      } else {
        await page.mouse.dblclick(x, y);
      }
      await page.waitForTimeout(800);
      expect(sent, 'a double tap sends nothing').toEqual([]);
      await expect(step).toBeVisible();
      await expect(step).toContainText('Model: Haiku');
      // CONTROL: the send button is where the second tap landed, so this case
      // is the hazard and not a tap on nothing.
      const g = (await go.boundingBox())!;
      expect(x >= g.x && x <= g.x + g.width && y >= g.y && y <= g.y + g.height, `the send button ${JSON.stringify(g)} lies under the tap (${x}, ${y})`).toBe(true);
      expect(dialogs, 'no native dialog').toEqual([]);
    });
  });
}

// THE SIDE CHAT "+" MODEL MENU (internal/ui chiefNewChatControl): with the
// runtimes gate on, the chevron beside "+ New chat" in the chief page's
// sessions dropdown opens a small menu (the chief's own model, named; Opus,
// Sonnet, Haiku), not a modal; "+ New chat" itself opens a chat at once. Sonnet opens a new side chat on
// sonnet: its row is current and carries "sonnet" as its model (so does the
// bar naming the chat on screen; neither draws it), the cursor is in its
// message box, and the model is the STORED one (a reload carries it again). The gate-off
// "+" (a chat at once) is chief-ux.spec.ts's.
test('the "+ New chat" chevron opens a model menu; a chat picked on Sonnet lands focused with a sonnet tag that survives a reload', async ({ page }) => {
  const strip = () => sessionsTab(page, 'page');
  const chipIds = () => strip().locator('[data-chief-chip]').evaluateAll((els) => els.map((e) => e.getAttribute('data-chief-chip') ?? ''));
  const menu = page.locator('#chief-new-chat-menu');
  // pick taps "+", then the entry named name, and returns the chat it landed on.
  const pick = async (name: string | RegExp) => {
    const url0 = page.url();
    const plus = strip().locator('button[data-chief-new-chat-models]');
    await openSessions(strip(), true);
    await expect(plus).toHaveAccessibleName('New chat on another model');
    await plus.tap();
    await expect(menu).toBeVisible();
    await expect(menu.getByRole('menuitem')).toHaveText([OWN_MODEL, 'Opus', 'Sonnet', 'Haiku']);
    // A menu, not a navigation: nothing is opened yet.
    expect(page.url()).toBe(url0);
    await menu.getByRole('menuitem', { name }).tap();
    await page.waitForURL((u) => u.toString() !== url0);
    return new URL(page.url()).searchParams.get('session')!;
  };
  await signIn(page, origin);
  await page.goto(origin + '/agents/' + chief);
  await expect(bar(page, 'page')).toBeVisible();

  // Default first: the specs above leave an EMPTY sonnet chat behind, and "+"
  // reuses the newest side chat while it is empty and on the same model
  // (internal/api openSideChatOn). A Default chat is on another model than any
  // of theirs, so it is new, untagged, and makes the Sonnet pick below a new
  // chat too.
  let before = await chipIds();
  const def = await pick(OWN_MODEL);
  expect(before, 'Default opened a NEW chat').not.toContain(def);
  await expect(strip().locator(`[data-chief-chat-row="${def}"]`)).toHaveAttribute('aria-current', 'true');
  expect(chatModel(chief, def), 'Default is the chief\'s own model').toBe('');

  before = await chipIds();
  const sid = await pick('Sonnet');
  expect(before, 'Sonnet opened a NEW chat').not.toContain(sid);
  await expect(strip().locator(`[data-chief-chat-row="${sid}"]`)).toHaveAttribute('aria-current', 'true');
  expect(chatModel(chief, sid), 'the chat is stored on sonnet').toBe('sonnet');
  await expect(trigger(page, 'page'), 'the trigger does not draw the model').not.toContainText('sonnet');
  await expect(page.locator('#chat-input'), "the cursor is in the new chat's message box").toBeFocused();

  await page.reload();
  await expect(strip().locator(`[data-chief-chat-row="${sid}"]`)).toHaveAttribute('aria-current', 'true');
  expect(chatModel(chief, sid)).toBe('sonnet');
});


// THE HEADER'S CONTEXT CHIP (internal/ui chief_header_info.go), on a model
// whose window muster knows: a sonnet chat (200k) whose latest turn sent
// 150,000 tokens reads "sonnet · 75%" in the warning tint; a tap opens its
// popover, which names the model and the exact tokens and window, and leaves
// the sessions list shut. The turn's usage row is written by the fixture: no
// runtime answers turns on this server.
//
// Then the open popover SURVIVES A REFRESH of the chip: a turn's event re-draws
// the chip (the real trigger, sse:chat.turn for this chief, dispatched on the
// body) with a new reading, and the popover is still open, reading the new one
// — the popover is drawn with the page and only its content is swapped.
test('the header\'s context chip: a tap opens its popover naming the model, and it stays open across a refresh', async ({ page }) => {
  await signIn(page, origin);
  await page.goto(origin + '/agents/' + chief);
  const tab = sessionsTab(page, 'page');
  await openSessions(tab, true);
  const plus = tab.locator('button[data-chief-new-chat-models]');
  const menu = page.locator('#chief-new-chat-menu');
  const url0 = page.url();
  await plus.tap();
  await expect(menu).toBeVisible();
  await menu.getByRole('menuitem', { name: 'Sonnet' }).tap();
  await page.waitForURL((u) => u.toString() !== url0);
  const sid = new URL(page.url()).searchParams.get('session')!;
  expect(chatModel(chief, sid)).toBe('sonnet');
  const chip = page.locator('header #chief-context-chip');
  await expect(chip, 'nothing before a turn reported its usage').toHaveCount(0);
  await expect(bar(page, 'page').locator('[data-chief-context-slot]'), 'no readout on the sessions bar').toHaveCount(0);

  chatUsage(chief, sid, 150_000, 'sonnet');
  await page.reload();
  await expect(chip).toBeVisible({ timeout: 10_000 });
  await expect(chip).toHaveAttribute('data-level', 'warn');
  await expect(chip.locator('[data-ctx-name]')).toHaveText('sonnet');
  await expect(chip.locator('[data-ctx-count]')).toHaveText('75%');
  const pop = page.locator('#chief-context-detail');
  await expect(pop).toBeHidden();

  await chip.tap();
  await expect(pop).toBeVisible();
  await expect(pop.locator('[data-ctx-detail]')).toHaveText('sonnet — 150,000 of 200,000 tokens (75%)');
  await expect(chip).toHaveAttribute('aria-expanded', 'true');
  await page.waitForTimeout(300);
  await expect(picker(page, 'page'), 'the tap does not open the sessions list').not.toHaveAttribute('open', '');
  await expect(tab).toBeHidden();

  // A turn ends: the chip is drawn again, with the new reading, and the
  // popover the operator opened is still open, reading it.
  chatUsage(chief, sid, 160_000, 'sonnet');
  const redrawn = page.waitForResponse((r) => r.url().includes('/chat-context?session=' + sid));
  await page.evaluate((name) => {
    document.body.dispatchEvent(new CustomEvent('sse:chat.turn', { detail: { data: JSON.stringify({ id: name }) } }));
  }, chief);
  await redrawn;
  await expect(chip.locator('[data-ctx-count]')).toHaveText('80%');
  await expect(pop.locator('[data-ctx-detail]')).toHaveText('sonnet — 160,000 of 200,000 tokens (80%)');
  await expect(pop).toBeVisible();

  // The ⓘ names the chat's model and the one its latest turn ran on.
  await page.keyboard.press('Escape');
  await expect(pop).toBeHidden();
  await page.locator('#chief-chat-info-open').tap();
  const info = page.locator('#chief-chat-info');
  await expect(info).toBeVisible();
  await expect(info.locator('[data-chief-info-model]')).toHaveAttribute('data-chief-info-model', 'sonnet');
  await expect(info.locator('[data-chief-info-ran]')).toHaveAttribute('data-chief-info-ran', 'sonnet');
  await expect(info.locator('[data-chief-info-session]')).toHaveAttribute('data-chief-info-session', sid);
  await page.keyboard.press('Escape');

  // The chief PANEL has no such header: its chip is on its sessions bar's
  // trigger, and a tap on it opens its popover, not the list of chats.
  await page.goto(origin + '/tasks');
  await page.evaluate(() => {
    const b = document.createElement('button');
    b.setAttribute('data-chief-panel-toggle', '');
    b.style.cssText = 'position:fixed;left:-9999px;top:0';
    document.body.appendChild(b);
    b.click();
  });
  await expect(page.locator('#chief-panel')).toHaveAttribute('data-chief-panel-open', '1');
  const panelTrigger = trigger(page, 'panel');
  await expect(panelTrigger).toHaveAttribute('data-chief-current-chat', sid, { timeout: 15_000 });
  const panelChip = panelTrigger.locator('#chief-panel-context-chip');
  await expect(panelChip).toBeVisible({ timeout: 10_000 });
  await expect(panelChip.locator('[data-ctx-count]')).toHaveText('80%');
  await panelChip.tap();
  const panelPop = page.locator('#chief-panel-context-detail');
  await expect(panelPop).toBeVisible();
  await expect(panelPop.locator('[data-ctx-detail]')).toHaveText('sonnet — 160,000 of 200,000 tokens (80%)');
  await page.waitForTimeout(300);
  await expect(picker(page, 'panel'), 'the tap does not open the panel\'s sessions list').not.toHaveAttribute('open', '');
});

// THE HEADER CHIP IS THE OPEN CHAT'S, on a claude-code chief (its folded
// header), on a phone and a desktop: the primary at 62,468 tokens on opus
// (31%), a side chat opened from the sessions list with no reading (no chip,
// not the primary's), then 144,123 on sonnet (72%, warn) once a turn of it
// reported; a switch through the sessions list moves the chip each way. The
// readings are the fixture's usage rows (no runtime answers turns here); the
// refresh is the real trigger, sse:chat.turn for this chief.
for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`the header chip on a ${vp.name}`, () => {
    test.use(vp.use);
    test('follows the chat on screen: the side chat\'s own reading or none, never the primary\'s', async ({ page }) => {
      const tap = (l: Locator) => (vp.use.hasTouch ? l.tap() : l.click());
      const tab = sessionsTab(page, 'page');
      const chip = page.locator('header #chief-context-chip');
      const detail = page.locator('#chief-context-detail [data-ctx-detail]');
      const sessionOf = (u: string) => new URL(u).searchParams.get('session');
      await signIn(page, origin);
      await page.goto(origin + '/agents/' + chief);
      await openSessions(tab, vp.use.hasTouch);
      const primary = (await tab.locator('[data-chief-chip-kind="primary"]').getAttribute('data-chief-chip'))!;
      expect(primary).toBeTruthy();
      chatUsage(chief, primary, 62_468, 'opus');
      await page.goto(origin + '/agents/' + chief + '?session=' + primary);
      await expect(detail).toHaveText('opus — 62,468 of 200,000 tokens (31%)', { timeout: 10_000 });
      await expect(chip.locator('[data-ctx-count]')).toHaveText('31%');

      // A side chat with no reading (the fixture clears any an earlier test
      // wrote), opened from the sessions list: no chip.
      await openSessions(tab, vp.use.hasTouch);
      const side = (await tab.locator('[data-chief-chip-kind="side"]').first().getAttribute('data-chief-chip'))!;
      expect(side).toBeTruthy();
      expect(side).not.toBe(primary);
      clearChatUsage(chief, side);
      const answered = page.waitForResponse((r) => r.url().includes('/chat-context?') && !new RegExp(`session=${primary}(&|$)`).test(r.url()));
      await tap(tab.locator(`[data-chief-chat-row="${side}"]`));
      await page.waitForURL((u) => sessionOf(u.toString()) === side);
      expect((await answered).url()).toContain('session=' + side);
      await expect(page.locator('header #chief-context')).toHaveAttribute('data-chief-context-slot', side);
      await expect(chip, 'a chat with no reading shows no chip').toHaveCount(0);

      // A turn of it reports: its own reading.
      chatUsage(chief, side, 144_123, 'sonnet');
      const redrawn = page.waitForResponse((r) => r.url().includes('/chat-context?session=' + side));
      await page.evaluate((name) => {
        document.body.dispatchEvent(new CustomEvent('sse:chat.turn', { detail: { data: JSON.stringify({ id: name }) } }));
      }, chief);
      await redrawn;
      await expect(detail).toHaveText('sonnet — 144,123 of 200,000 tokens (72%)');
      await expect(chip).toHaveAttribute('data-level', 'warn');

      // The sessions list: the primary's, then the side chat's again.
      for (const [sid, want] of [[primary, 'opus — 62,468 of 200,000 tokens (31%)'], [side, 'sonnet — 144,123 of 200,000 tokens (72%)']]) {
        await openSessions(tab, vp.use.hasTouch);
        await tap(tab.locator(`[data-chief-chat-row="${sid}"]`));
        await page.waitForURL((u) => sessionOf(u.toString()) === sid);
        await expect(page.locator('header #chief-context')).toHaveAttribute('data-chief-context-slot', sid);
        await expect(detail).toHaveText(want, { timeout: 10_000 });
      }
      await expect(chip).toBeVisible();
      // Its reading was the fixture's: the chat goes back to having none.
      clearChatUsage(chief, side);
    });
  });
}
