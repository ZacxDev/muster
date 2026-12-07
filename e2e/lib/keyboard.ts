import { Page } from '@playwright/test';

// A SOFT KEYBOARD, EMULATED. Playwright cannot open a phone's keyboard, so a
// spec makes the viewport do what one does, in either of the two ways a phone
// does it (internal/ui keyboard_viewport.go):
//
//   'resize'   the keyboard RESIZES the page: the Android shell (its WebView
//              shrinks; docs/design/switcher-dock.md "The Android shell") and
//              the documents that declare interactive-widget=resizes-content.
//              The layout viewport (and the visual one) become h tall: the
//              same emulation agents-switcher.spec.ts's keyboard case uses.
//   'overlay'  the keyboard only OVERLAYS the page (iOS Safari, a browser on
//              the agent page): the layout viewport keeps its height, and
//              visualViewport reports h, panned to the layout's foot
//              (offsetTop = innerHeight - h), as the browser pans it to keep
//              a focused box at the bottom of the page above the keyboard.
//              Needs installKeyboard before the page loads (the page's
//              scripts read window.visualViewport once).
export type KeyboardMode = 'resize' | 'overlay';

// installKeyboard replaces window.visualViewport, before the page's scripts,
// with one that reports the real viewport until keyboardUp sets a height (the
// switcher-dock.spec.ts 13k fake, with offsetTop settable too).
export async function installKeyboard(page: Page): Promise<void> {
  await page.addInitScript(() => {
    const real = window.visualViewport;
    if (!real) return;
    const w = window as any;
    const fake = new EventTarget() as any;
    for (const k of ['width', 'offsetLeft', 'pageLeft', 'pageTop', 'scale']) Object.defineProperty(fake, k, { get: () => (real as any)[k] });
    Object.defineProperty(fake, 'height', { get: () => w.__kbH ?? real.height });
    Object.defineProperty(fake, 'offsetTop', { get: () => w.__kbTop ?? real.offsetTop });
    real.addEventListener('resize', () => fake.dispatchEvent(new Event('resize')));
    real.addEventListener('scroll', () => fake.dispatchEvent(new Event('scroll')));
    Object.defineProperty(window, 'visualViewport', { value: fake, configurable: true });
  });
}

// Region is the part of the page a reader sees above the keyboard, in the
// layout viewport's pixels (what boundingBox reports).
export type Region = { top: number; bottom: number };

// keyboardUp opens the emulated keyboard, leaving h px of the screen visible,
// and returns what is visible.
export async function keyboardUp(page: Page, mode: KeyboardMode, h: number): Promise<Region> {
  if (mode === 'resize') {
    const vp = page.viewportSize()!;
    await page.setViewportSize({ width: vp.width, height: h });
    return { top: 0, bottom: h };
  }
  const top = await page.evaluate((h) => {
    const w = window as any;
    w.__kbH = h;
    w.__kbTop = window.innerHeight - h;
    window.visualViewport!.dispatchEvent(new Event('resize'));
    window.visualViewport!.dispatchEvent(new Event('scroll'));
    return w.__kbTop as number;
  }, h);
  return { top, bottom: top + h };
}

// keyboardDown closes it again: back to height full ('resize'), or the real
// visual viewport ('overlay').
export async function keyboardDown(page: Page, mode: KeyboardMode, full: number): Promise<void> {
  if (mode === 'resize') {
    const vp = page.viewportSize()!;
    await page.setViewportSize({ width: vp.width, height: full });
    return;
  }
  await page.evaluate(() => {
    const w = window as any;
    delete w.__kbH;
    delete w.__kbTop;
    window.visualViewport!.dispatchEvent(new Event('resize'));
    window.visualViewport!.dispatchEvent(new Event('scroll'));
  });
}
