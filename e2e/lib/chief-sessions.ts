import { Locator, Page, expect } from '@playwright/test';

// THE CHIEF'S SESSIONS DROPDOWN (internal/ui chief_chats.go chiefCurrentChat),
// on either surface: a native <details> on the bar over the transcript, its
// <summary> the trigger naming the chat on screen — the chief page's
// #chief-sessions-picker, the chief panel's #chief-panel-sessions-picker. It
// replaced the Sessions tab of the list icon's sheet (which had replaced the
// Sessions drawer), so the specs that drove the tab read the dropdown through
// these. The sheet the list icon opens (#chat-index, #chief-panel-index) is
// Your messages and What it worked on only.

export type ChiefSurface = 'page' | 'panel';

export const sheetID = (s: ChiefSurface) => (s === 'panel' ? 'chief-panel-index' : 'chat-index');
export const pickerID = (s: ChiefSurface) => (s === 'panel' ? 'chief-panel-sessions-picker' : 'chief-sessions-picker');
// sheet is the surface's index sheet and icon its list icon; picker the
// sessions dropdown, trigger its <summary>; sessionsTab the dropdown's list of
// chats (its rows, New session, the search and the chips) — named for the tab
// it was; bar the bar over the transcript that holds the dropdown.
export const sheet = (page: Page, s: ChiefSurface) => page.locator('#' + sheetID(s));
export const icon = (page: Page, s: ChiefSurface) => page.locator('#' + sheetID(s) + '-open');
export const picker = (page: Page, s: ChiefSurface) => page.locator('#' + pickerID(s));
export const trigger = (page: Page, s: ChiefSurface) => page.locator('#' + pickerID(s) + '-open');
export const sessionsTab = (page: Page, s: ChiefSurface) => page.locator(`#${pickerID(s)} [data-chief-chats]`);
export const bar = (page: Page, s: ChiefSurface) =>
  s === 'panel' ? page.locator('#chief-panel [data-chief-chat-strip]') : page.locator('body > [data-chief-strip-row] [data-chief-chat-strip]');

// surfaceOf is the surface whose dropdown holds tab (a sessionsTab locator).
async function surfaceOf(tab: Locator): Promise<ChiefSurface> {
  const id = await tab.evaluate((el) => el.closest('[data-chief-sessions-picker]')?.id ?? '');
  expect(id, 'the sessions list is inside a dropdown').not.toBe('');
  return id === 'chief-panel-sessions-picker' ? 'panel' : 'page';
}

// openSessions opens the dropdown that holds tab (unless it is open already —
// after a row's ⋯ action the answer opens it again), the way a person does:
// the trigger on the bar.
export async function openSessions(tab: Locator, hasTouch?: boolean): Promise<void> {
  const page = tab.page();
  const s = await surfaceOf(tab);
  const t = trigger(page, s);
  if (!(await tab.isVisible())) await (hasTouch ? t.tap() : t.click());
  await expect(t).toHaveAttribute('aria-expanded', 'true');
  await expect(tab).toBeVisible();
}
