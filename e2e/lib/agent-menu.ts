// A header's ⋯ menu is the suite's ONE way to reach the row's tools. A
// claude-code agent's page (internal/ui agent_header_folded.go) and a mirrored
// session's Rendered view (internal/ui header_menu.go) draw ONE header row whose
// tools are entries of a ⋯ menu: on an agent page #agent-actions (trigger
// #agent-actions-open), on a Rendered view #mv-menu (trigger #mv-menu-open).
// Each entry carries data-header-entry (search, new-chat, chat-history,
// worked-on, index, terminal); an agent page's menu also holds its Claude
// account, its failover line and its worker pool. A GATEWAY agent's page keeps
// its tools in its first row ([data-header-tools]); its ⋯ (#agent-actions) has
// Search. These helpers work on both headers, so a spec says "open the menu,
// then …" rather than each re-deriving the menu's ids.
//
// 🔴 An entry inside a closed popover is neither visible nor clickable: open
// the menu first (every helper below does).
import { expect, FrameLocator, Locator, Page } from '@playwright/test';

type Root = Page | FrameLocator;
type How = 'click' | 'tap';

const press = (l: Locator, how: How) => (how === 'tap' ? l.tap() : l.click());

// headerMenuTrigger is whichever header ⋯ the page draws (an agent page's or a
// Rendered view's).
export const headerMenuTrigger = (page: Root) => page.locator('#agent-actions-open, #mv-menu-open');

// headerMenu is that ⋯'s menu.
export const headerMenu = (page: Root) => page.locator('#agent-actions, #mv-menu');

// headerEntry is the menu's entry for one of the row's tools (its
// data-header-entry), shown only while the menu is open.
export const headerEntry = (page: Root, name: 'search' | 'new-chat' | 'chat-history' | 'worked-on' | 'index' | 'terminal' | 'share') =>
  headerMenu(page).locator(`[data-header-entry="${name}"]`);

// openHeaderMenu opens the page's header ⋯ (a tap with touch, else a click)
// and waits for its menu to be shown.
export async function openHeaderMenu(page: Root, how: How = 'click'): Promise<void> {
  await press(headerMenuTrigger(page), how);
  await expect(headerMenu(page)).toBeVisible();
}

// openAgentMenu opens an agent page's ⋯ menu (#agent-actions).
export async function openAgentMenu(page: Root, how: How = 'click'): Promise<void> {
  const open = page.locator('#agent-actions-open');
  await press(open, how);
  await expect(page.locator('#agent-actions')).toBeVisible();
}

// agentMenu is an agent page's ⋯ menu's element.
export const agentMenu = (page: Root) => page.locator('#agent-actions');

// pressEntry opens the header ⋯ and presses one of its entries.
async function pressEntry(page: Root, name: Parameters<typeof headerEntry>[1], how: How): Promise<void> {
  await openHeaderMenu(page, how);
  await press(headerEntry(page, name), how);
}

// toTerminal opens the header ⋯ and presses its Terminal entry (#view-terminal,
// the same view-swap link the terminal page's Rendered | Terminal switch
// draws) — on an agent page and on a Rendered view alike.
export async function toTerminal(page: Root, how: How = 'click'): Promise<void> {
  await openHeaderMenu(page, how);
  await press(headerMenu(page).locator('#view-terminal'), how);
}

// openMessageIndex opens the message index sheet (#chat-index) from its ⋯
// entry (#chat-index-open): a Rendered view's "Your messages", a claude-code
// chief's Sessions sheet. A gateway chief's header keeps its list icon: press
// #chat-index-open there directly.
export async function openMessageIndex(page: Root, how: How = 'click'): Promise<void> {
  await openHeaderMenu(page, how);
  await press(headerMenu(page).locator('#chat-index-open'), how);
  await expect(page.locator('#chat-index')).toBeVisible();
}

// openChatSearch opens Search this chat from the ⋯ and returns its bar
// (#chat-search), shown.
export async function openChatSearch(page: Root, how: How = 'click'): Promise<Locator> {
  await pressEntry(page, 'search', how);
  const bar = page.locator('#chat-search');
  await expect(bar).toBeVisible();
  return bar;
}

// newChat presses a claude-code agent's New chat (the ⋯ entry, a form that
// POSTs a new session).
export async function newChat(page: Root, how: How = 'click'): Promise<void> {
  await pressEntry(page, 'new-chat', how);
}

// openChatHistory presses a claude-code agent's Chat history (the ⋯ entry, the
// label for the #session-drawer checkbox).
export async function openChatHistory(page: Root, how: How = 'click'): Promise<void> {
  await pressEntry(page, 'chat-history', how);
}

// openWorkedOn presses a claude-code agent's What it worked on (the ⋯ entry,
// #focus-history-open).
export async function openWorkedOn(page: Root, how: How = 'click'): Promise<void> {
  await pressEntry(page, 'worked-on', how);
}
