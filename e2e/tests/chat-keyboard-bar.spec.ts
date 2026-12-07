import { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { chatKeyboardBarPort } from '../lib/env';
import { revealBox } from '../lib/composer';
import { cc, MirrorRig, mkchat } from '../lib/mirrorhost';
import { installKeyboard, keyboardDown, keyboardUp, KeyboardMode, Region } from '../lib/keyboard';

// THE RECENT-SESSIONS STRIP NEVER COVERS THE MESSAGE BOX WHILE A PERSON TYPES
// (an operator report, on the chief's chat: a long prompt typed with the
// phone keyboard open sat under the strip at the bottom of the screen).
//
// On EVERY chat screen that wears the shared composer (composerInputClass:
// #chat-input, #mv-input) — an agent's chat page, the chief's chat page, the
// chief panel over the shell, a mirrored window's Rendered view and its
// Terminal view — at 390×844, touch: the box focused, the keyboard up (both
// ways a phone does it: resizing the page, and overlaying it), a prompt of 18
// lines typed, so the box grows to its cap:
//
//   - the strip (#session-switcher: the pane's, the composer's, or the
//     global bar) is hidden, and no part of it intersects the box or Send;
//   - the box's foot and Send are inside what is visible above the keyboard;
//   - the keyboard closed, the strip is back, below the box.
//
// The cause (internal/ui agents_detail.go, agentChatPane): the agent chat
// pane's bar was the one bar whose room carried no mark, so <html
// data-keyboard> never hid it; with a keyboard that resizes the page, the
// column outgrew the page and the bar painted over the composer's foot.
//
// Every value here is invented fixture data.

test.use({ storageState: { cookies: [], origins: [] }, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

const rig = new MirrorRig(chatKeyboardBarPort, 'e2e-kbb', {
  MUSTER_AGENT_KINDS: 'gateway,claude-code',
  MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
  MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
  MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-kbb',
});
const origin = rig.origin;
const stamp = Date.now().toString(36);
const AGENT = `e2e-kbb-agent-${stamp}`;
const CHIEF = `e2e-kbb-chief-${stamp}`;
const FULL = 844;
const PROMPT = Array.from({ length: 18 }, (_, i) => `Line ${i + 1}: check the rollout of the ledger service and report what changed.`).join('\n');

test.beforeAll(async () => {
  test.setTimeout(180_000);
  await rig.start();
  const now = Math.floor(Date.now() / 1000);
  const tr = rig.transcript(cc.prompt('the prompt of mango') + cc.reply('Answered in mango.'), 'mango');
  await rig.startHost({
    MUSTER_MIRROR_INTERACTIVE: '1',
    MUSTER_MIRROR_E2E_WINDOWS_FILE: rig.transcript(`mango|@1|1|1|claude|${now - 60}|${tr}\n`, 'windows'),
    MUSTER_MIRROR_E2E_REFRESH: '300ms',
  });
  mkchat(AGENT, [{ role: 'user', content: 'hello' }], { MUSTER_E2E_DISPLAY_NAME: 'Rotate the ledger' });
  mkchat(CHIEF, null);
  mkchat(CHIEF, [{ title: 'the original', hoursAgo: 2, messages: [{ role: 'user', content: 'hello chief' }] }], {
    MUSTER_E2E_DISPLAY_NAME: 'chief',
    MUSTER_E2E_THREADS: '1',
    MUSTER_E2E_KIND: 'claude-code',
    MUSTER_E2E_CC_ACCOUNT: 'alpha',
  });
});

test.afterAll(async () => {
  try {
    mkchat(AGENT, null);
    mkchat(CHIEF, null);
  } finally {
    await rig.stop();
  }
});

type Composer = { input: Locator; send: Locator };

// The screens. Each opens its chat and returns its box and Send, the box
// focused the way a person focuses it (a tap; the Rendered view's "Type a
// message").
const SCREENS: { name: string; open: (page: Page) => Promise<Composer> }[] = [
  {
    name: "an agent's chat page",
    open: async (page) => {
      await page.goto(origin + '/agents/' + AGENT);
      await page.waitForURL((u) => u.pathname === '/agents/' + AGENT && u.searchParams.has('session'));
      const c = { input: page.locator('#chat-input'), send: page.locator('#chat-send') };
      await c.input.tap();
      return c;
    },
  },
  {
    name: "the chief's chat page",
    open: async (page) => {
      await page.goto(origin + '/agents/' + CHIEF);
      await page.waitForURL((u) => u.pathname === '/agents/' + CHIEF && u.searchParams.has('session'));
      // REACHED: this is the chief's page (its strip naming the chat on screen).
      await expect(page.locator('body > [data-chief-strip-row]'), "the chief's page").toHaveCount(1);
      const c = { input: page.locator('#chat-input'), send: page.locator('#chat-send') };
      await c.input.tap();
      return c;
    },
  },
  {
    name: 'the chief panel over the shell',
    open: async (page) => {
      // The shell's Tasks tab: the shell document is what draws the panel
      // (components.go), and "/" is not that document.
      await page.goto(origin + '/tasks');
      await page.waitForLoadState('load');
      await expect(page.locator('#chief-panel'), 'the shell draws the chief panel').toHaveCount(1);
      if ((await page.locator('#chief-panel').getAttribute('data-chief-panel-open')) !== '1') {
        await page.evaluate(() => {
          const b = document.createElement('button');
          b.setAttribute('data-chief-panel-toggle', '');
          b.style.cssText = 'position:fixed;left:-9999px;top:0';
          document.body.appendChild(b);
          b.click();
        });
      }
      await expect(page.locator('#chief-panel')).toHaveAttribute('data-chief-panel-open', '1');
      const c = { input: page.locator('#chief-panel #chat-input'), send: page.locator('#chief-panel #chat-send') };
      await expect(c.input).toBeVisible({ timeout: 15_000 });
      await c.input.tap();
      return c;
    },
  },
  {
    name: "a mirrored window's Rendered view",
    open: async (page) => {
      await page.goto(origin + rig.viewPath('mango') + '&window=' + encodeURIComponent('@1'));
      await revealBox(page);
      return { input: page.locator('#mv-input'), send: page.locator('#mv-send') };
    },
  },
  {
    name: "a mirrored window's Terminal view",
    open: async (page) => {
      await page.goto(origin + rig.terminalPath('mango') + '&window=' + encodeURIComponent('@1'));
      await expect(page.locator('#term .xterm-rows')).toContainText('FAKE-MIRROR session=mango');
      const c = { input: page.locator('#mv-input'), send: page.locator('#mv-send') };
      await c.input.tap();
      return c;
    },
  },
];

type Box = { x: number; y: number; width: number; height: number };
// overlap is the area two boxes share (0 when either is absent: hidden).
const overlap = (a: Box | null, b: Box | null) =>
  !a || !b ? 0 : Math.max(0, Math.min(a.x + a.width, b.x + b.width) - Math.max(a.x, b.x)) * Math.max(0, Math.min(a.y + a.height, b.y + b.height) - Math.max(a.y, b.y));

async function expectInside(l: Locator, what: string, r: Region) {
  const b = (await l.boundingBox())!;
  expect(b, `${what} is drawn`).not.toBeNull();
  expect(b.y + b.height, `${what}'s foot (${JSON.stringify(b)}) is above the keyboard (${r.bottom})`).toBeLessThanOrEqual(r.bottom + 0.5);
  expect(b.y + b.height, `${what}'s foot (${JSON.stringify(b)}) is on screen (from ${r.top})`).toBeGreaterThan(r.top);
}

const strip = (page: Page) => page.locator('#session-switcher');

// uncovered asserts that what is PAINTED at the foot of l (three points along
// its bottom edge, and its middle) is l itself — never the strip. A bounding
// box cannot say this alone: the chief panel (z-40) is laid over the global
// bar (z-20), so the two boxes intersect while the panel's composer is on top.
async function uncovered(l: Locator, what: string) {
  const hits = await l.evaluate((el) => {
    const r = el.getBoundingClientRect();
    const pts = [
      [r.left + 8, r.bottom - 4],
      [r.left + r.width / 2, r.bottom - 4],
      [r.right - 8, r.bottom - 4],
      [r.left + r.width / 2, r.top + r.height / 2],
    ];
    return pts.map(([x, y]) => {
      const at = document.elementFromPoint(x, y);
      return { x, y, self: !!at && (at === el || el.contains(at)), strip: !!at && !!at.closest('#session-switcher'), at: at ? at.tagName + (at.id ? '#' + at.id : '') : null };
    });
  });
  for (const hit of hits) {
    expect(hit.strip, `${what} at (${hit.x}, ${hit.y}) is under the strip: ${JSON.stringify(hits)}`).toBe(false);
    expect(hit.self, `${what} at (${hit.x}, ${hit.y}) is what is painted there: ${JSON.stringify(hits)}`).toBe(true);
  }
}

for (const mode of ['resize', 'overlay'] as KeyboardMode[]) {
  test.describe(`the keyboard ${mode === 'resize' ? 'resizes the page' : 'overlays the page'}`, () => {
    for (const screen of SCREENS) {
      test(`${screen.name}: a long prompt typed with the keyboard up is never under the recent-sessions strip, and the strip comes back`, async ({ page }) => {
        test.setTimeout(90_000);
        await rig.login(page);
        await rig.waitListed(page, 'mango');
        await installKeyboard(page);
        const c = await screen.open(page);
        await expect(c.input, 'the box has focus').toBeFocused();

        // CONTROL: the screen draws exactly one strip, shown with no keyboard
        // (focus alone does not hide it), so "hidden" below is the keyboard's.
        await expect(strip(page)).toHaveCount(1);
        await expect(strip(page), 'the strip is shown before the keyboard').toBeVisible();
        await expect(page.locator('html')).not.toHaveAttribute('data-keyboard', /.*/);

        const h = mode === 'resize' ? 500 : 420;
        const region = await keyboardUp(page, mode, h);
        await c.input.fill(PROMPT);
        await expect(c.input).toHaveValue(PROMPT);
        // REACHED: the box grew to its cap (40% of the visible height,
        // composer_fit.go) — the tall composer of the report.
        await expect.poll(async () => (await c.input.boundingBox())!.height, { message: 'the box grows to its cap' }).toBeGreaterThanOrEqual(Math.round(0.4 * h) - 6);
        await expect(page.locator('html'), 'the keyboard is detected').toHaveAttribute('data-keyboard', '');

        await expect(strip(page), 'the strip steps aside while the keyboard is up').toBeHidden();
        const s = await strip(page).boundingBox();
        expect(overlap(s, await c.input.boundingBox()), `the strip (${JSON.stringify(s)}) covers none of the box`).toBe(0);
        expect(overlap(s, await c.send.boundingBox()), `the strip (${JSON.stringify(s)}) covers none of Send`).toBe(0);
        await expectInside(c.input, 'the box', region);
        await expectInside(c.send, 'Send', region);
        await uncovered(c.input, 'the box');
        await uncovered(c.send, 'Send');

        // The keyboard gone, the strip is back, below the box (not over it).
        await keyboardDown(page, mode, FULL);
        await expect(page.locator('html')).not.toHaveAttribute('data-keyboard', /.*/);
        await expect(strip(page), 'the strip comes back when the keyboard closes').toBeVisible();
        await uncovered(c.input, 'the box, the keyboard closed');
        await uncovered(c.send, 'Send, the keyboard closed');

        // Leave no draft behind for the next case.
        await c.input.fill('');
      });
    }
  });
}

// A FIELD INSIDE THE STRIP KEEPS ITS STRIP. The ⋯ menu's Tags… editor (and
// its Rename dialog) are drawn inside #session-switcher: were the keyboard to
// hide the strip while its own field has focus, the field would lose its box
// and its focus, the keyboard mark would clear, the strip would come back,
// and round again. With the keyboard up the field stays focused and shown.
test('a field inside the strip (⋯ → Tags…) stays focused and shown with the keyboard up', async ({ page }) => {
  test.setTimeout(90_000);
  await rig.login(page);
  await page.goto(origin + '/agents/' + AGENT);
  await page.waitForURL((u) => u.pathname === '/agents/' + AGENT && u.searchParams.has('session'));
  await expect(strip(page)).toBeVisible();
  await page.locator('#switcher-more-btn').tap();
  await expect(page.locator('#switcher-more')).toBeVisible();
  await page.locator('#switcher-tags').tap();
  const field = page.locator('#session-tags-input');
  await expect(field).toBeFocused();
  // REACHED: the field is inside the strip (the case the hiding rule meets).
  expect(await field.evaluate((el) => !!el.closest('#session-switcher')), 'the Tags field is inside the strip').toBe(true);
  await keyboardUp(page, 'resize', 500);
  // Let a hide/blur/show cycle, were there one, run a few rounds.
  await page.waitForTimeout(500);
  await expect(field, 'the Tags field keeps focus with the keyboard up').toBeFocused();
  await expect(field, 'the Tags field is still shown').toBeVisible();
  await expect(strip(page), 'the strip holding it is shown').toBeVisible();
  await keyboardDown(page, 'resize', FULL);
  await page.keyboard.press('Escape');
});

// NO SOFT KEYBOARD WITHOUT A TOUCH SCREEN. With a fine pointer, a focused box
// and a same-width height drop of 150px or more is a window split or docked
// developer tools: the strip stays. (The touch cases above are the positive
// control: there the same kind of drop sets the mark.)
test.describe('a fine pointer', () => {
  test.use({ viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false });

  test("a height drop with the box focused is not a keyboard: the agent page's strip stays", async ({ page }) => {
    test.setTimeout(90_000);
    await rig.login(page);
    await page.goto(origin + '/agents/' + AGENT);
    await page.waitForURL((u) => u.pathname === '/agents/' + AGENT && u.searchParams.has('session'));
    expect(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), 'CONTROL: a fine pointer').toBe(false);
    await expect(strip(page)).toBeVisible();
    await page.locator('#chat-input').click();
    await expect(page.locator('#chat-input')).toBeFocused();
    await page.setViewportSize({ width: 1280, height: 560 });
    await expect.poll(() => page.evaluate(() => window.innerHeight), { message: 'the window is 240px shorter' }).toBe(560);
    await page.waitForTimeout(300);
    await expect(page.locator('html'), 'no keyboard mark with a fine pointer').not.toHaveAttribute('data-keyboard', /.*/);
    await expect(strip(page), 'the strip stays').toBeVisible();
    await page.setViewportSize({ width: 1280, height: 800 });
  });
});
