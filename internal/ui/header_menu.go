package ui

import (
	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE HEADERS' TOOLS ARE ENTRIES OF ONE ⋯ MENU (operator ask: the header row
// was out of room, and more tools are coming).
//
// A claude-code agent's page (foldedHeader — the chief's and every dispatched
// one's) and a mirrored session's Rendered view (MirrorViewPage) draw the same
// row: ☰, the status, the title, the asks badge, the Open button and the ⋯.
// Everything else the row held is an entry of that ⋯ menu, each the same
// control it was — the same id, the same href or htmx, the same sheet:
//
//   - Search this chat (chatSearchMenuItem, chat_search.go) — new, both;
//   - New chat, Chat history and What it worked on — a dispatched agent's;
//   - the message index (the chief's Sessions sheet, a mirrored session's "Your
//     messages") — chatIndexMenuItem;
//   - Terminal — the Rendered | Terminal switch's view-swap link, so the
//     terminal still opens in the kept frame (view_swap.go).
//
// The menu is the agent page's (agentActionsMenu) or, on a mirrored view,
// mirrorHeaderMenu, built the same way: popover="auto" in the top layer, so
// Escape and a tap outside close it and the browser gives focus back to the
// ⋯ (its invoker); placed by floatingMenuScript under its trigger, right edges
// aligned. Its entries are Tab-reachable from the trigger (the existing menu
// has no arrow-key roving, so neither has this). An entry that opens a sheet,
// a dialog or the search bar closes the menu as it is picked (data-menu-close),
// and what it opened gives focus back to the ⋯ when it closes
// (window.__musterFocusBack).

// MirrorMenuID is the Rendered view's header ⋯ menu.
const MirrorMenuID = "mv-menu"

// HeaderEntryAttr marks each tool a header's ⋯ menu holds for the row, valued
// by which tool it is (the HeaderEntry* names): what the tests count the
// menu's tools by.
const HeaderEntryAttr = "data-header-entry"

// The header tools' names (HeaderEntryAttr).
const (
	HeaderEntrySearch   = "search"
	HeaderEntryNewChat  = "new-chat"
	HeaderEntryHistory  = "chat-history"
	HeaderEntryWorkedOn = "worked-on"
	HeaderEntryIndex    = "index"
	HeaderEntryTerminal = "terminal"
	// HeaderEntryShare: the owner's own mirrored session's Share page.
	HeaderEntryShare = "share"
)

// headerMenuItemClass is one item's look in a header ⋯ menu (the agent
// menu's items'), 44px tall.
const headerMenuItemClass = "press flex min-h-[44px] w-full items-center gap-2 rounded-lg px-3 text-left text-sm font-medium text-fg transition hover:bg-s2 focus:bg-s2 focus:outline-none"

// headerMenuIcon is an entry's 16px icon (its paths).
func headerMenuIcon(paths string) g.Node {
	return g.Raw(`<svg class="h-4 w-4 shrink-0 text-fg2" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">` + paths + `</svg>`)
}

// The ⋯ trigger's dots.
const headerMenuDots = `<svg class="h-5 w-5" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true"><circle cx="4" cy="10" r="1.6"/><circle cx="10" cy="10" r="1.6"/><circle cx="16" cy="10" r="1.6"/></svg>`

// mirrorHeaderMenu is a mirrored view's ⋯ trigger and its menu: Search, the
// message index of the log logID, and Terminal (terminalHref).
func mirrorHeaderMenu(logID, terminalHref string, share ...string) g.Node {
	shareHref := ""
	if len(share) > 0 {
		shareHref = share[0]
	}
	return g.Group{
		Button(
			Type("button"),
			ID(MirrorMenuID+"-open"),
			g.Attr("aria-label", "More actions"),
			g.Attr("title", "More actions"),
			g.Attr("aria-haspopup", "menu"),
			g.Attr("aria-expanded", "false"),
			g.Attr("aria-controls", MirrorMenuID),
			g.Attr("popovertarget", MirrorMenuID),
			Class("press inline-flex h-11 w-11 shrink-0 cursor-pointer items-center justify-center rounded-lg text-fg2 transition hover:bg-s2 aria-expanded:bg-s2"),
			g.Raw(headerMenuDots),
		),
		Div(
			ID(MirrorMenuID),
			g.Attr("popover", "auto"),
			g.Attr("role", "menu"),
			g.Attr("aria-label", "More actions"),
			g.Attr("data-floating-menu", ""),
			Class("invisible hidden [&:popover-open]:flex m-0 w-72 max-w-[calc(100vw-16px)] flex-col gap-1 rounded-xl border border-line bg-s1 p-1.5 text-fg shadow-2xl ring-1 ring-black/20"),
			chatSearchMenuItem(),
			chatIndexMenuItem(chatIndexPageID, logID, chatIndexLabel, false),
			terminalMenuItem(terminalHref),
			shareMenuItem(shareHref),
		),
	}
}

// shareMenuItem is the ⋯'s Share entry on the owner's own mirrored session:
// its Share page (internal/api session_share.go), a plain link. None for "".
func shareMenuItem(href string) g.Node {
	if href == "" {
		return nil
	}
	return A(
		ID("view-share"),
		Href(href),
		hx("hx-boost", "false"),
		g.Attr("role", "menuitem"),
		g.Attr(HeaderEntryAttr, HeaderEntryShare),
		Class(headerMenuItemClass),
		headerMenuIcon(`<circle cx="18" cy="5" r="3"/><circle cx="6" cy="12" r="3"/><circle cx="18" cy="19" r="3"/><path d="M8.6 13.5l6.8 4M15.4 6.5l-6.8 4"/>`),
		g.Text("Share"),
	)
}

// terminalMenuItem is the Rendered | Terminal switch's link (viewToggle) as a
// menu entry: the same id and data-view-swap, so the terminal opens in the
// kept frame (view_swap.go) and is a plain link without script. The view
// swap's click handler closes the menu first — it is in the top layer, over
// the frame it opens (viewFrameScript).
func terminalMenuItem(href string) g.Node {
	return A(
		ID("view-terminal"),
		Href(href),
		hx("hx-boost", "false"),
		g.Attr("data-view-swap", ViewTerminal),
		g.Attr("data-view-toggle", ""),
		g.Attr("role", "menuitem"),
		g.Attr(HeaderEntryAttr, HeaderEntryTerminal),
		Class(headerMenuItemClass),
		headerMenuIcon(`<path d="M4 17l6-5-6-5"/><path d="M12 19h8"/>`),
		g.Text("Terminal"),
	)
}

// newChatMenuItem is newChatButton as a menu entry: the same form POSTing to
// the agent's sessions route (agentSessionsPath). The request closes the menu
// as it starts (floatingMenuScript's htmx:beforeRequest).
func newChatMenuItem(agentID int64) g.Node {
	return Form(
		hx("hx-post", agentSessionsPath(agentID)),
		hx("hx-swap", "none"),
		Class("contents"),
		Button(
			Type("submit"),
			g.Attr("role", "menuitem"),
			g.Attr(HeaderEntryAttr, HeaderEntryNewChat),
			g.Attr("aria-label", "New chat session"),
			Class(headerMenuItemClass+" cursor-pointer"),
			headerMenuIcon(`<path d="M12 5v14M5 12h14"/>`),
			Span(g.Text("New chat")),
		),
	)
}

// chatHistoryMenuItem is chatHistoryButton as a menu entry: the same <label
// for> the drawer's checkbox (Enter and Space press it: appScript's
// label[role="menuitem"] handler), and it closes the menu as it is picked
// (data-menu-close), so the drawer is not drawn under a menu still in the top
// layer.
func chatHistoryMenuItem(forID string) g.Node {
	return Label(
		g.Attr("for", forID),
		g.Attr("role", "menuitem"),
		g.Attr("tabindex", "0"),
		g.Attr("data-menu-close", ""),
		g.Attr(HeaderEntryAttr, HeaderEntryHistory),
		g.Attr("aria-label", "Chat history"),
		Class(headerMenuItemClass+" cursor-pointer"),
		headerMenuIcon(`<path d="M3 3v5h5"/><path d="M3.05 13A9 9 0 1 0 6 5.3L3 8"/><path d="M12 7v5l3 2"/>`),
		Span(g.Text("Chat history")),
	)
}

// focusHistoryMenuItem is focusHistoryButton as a menu entry: the same id and
// wiring, so focusHistoryScript opens the same dialog; it closes the menu as it
// is picked.
func focusHistoryMenuItem() g.Node {
	return Button(
		Type("button"),
		ID("focus-history-open"),
		g.Attr("role", "menuitem"),
		g.Attr("data-menu-close", ""),
		g.Attr(HeaderEntryAttr, HeaderEntryWorkedOn),
		g.Attr("data-focus-history-open", "focus-history"),
		g.Attr("aria-haspopup", "dialog"),
		g.Attr("aria-controls", "focus-history"),
		g.Attr("aria-expanded", "false"),
		Class(headerMenuItemClass),
		headerMenuIcon(`<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="5"/><circle cx="12" cy="12" r="1"/>`),
		Span(g.Text(FocusHistoryLabel)),
	)
}

// chatIndexMenuItem is the list icon (chatIndexOpener) as a menu entry: the
// same id, aria-controls and log, so chatIndexScript opens the same sheet; it
// closes its menu as it is picked. label is what it says and is named;
// unread (the chief's: another chat has an unread reply) adds the dot and the
// words that say so.
func chatIndexMenuItem(sheetID, logID, label string, unread bool) g.Node {
	name := label
	var dot g.Node
	if unread {
		name += chiefIndexUnreadName
		dot = Span(
			g.Attr(chiefSessionsUnreadAttr, ""),
			g.Attr("aria-hidden", "true"),
			Class("ml-auto h-2 w-2 shrink-0 rounded-full bg-accent"),
		)
	}
	return Button(
		Type("button"),
		ID(sheetID+"-open"),
		g.Attr("role", "menuitem"),
		g.Attr("data-menu-close", ""),
		g.Attr(HeaderEntryAttr, HeaderEntryIndex),
		g.Attr(chatIndexOpenAttr, ""),
		g.Attr("data-chat-index-log", logID),
		g.Attr("aria-label", name),
		g.Attr("aria-haspopup", "dialog"),
		g.Attr("aria-controls", sheetID),
		g.Attr("aria-expanded", "false"),
		Class(headerMenuItemClass),
		headerMenuIcon(`<path d="M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01"/>`),
		Span(Class("min-w-0"), g.Text(label)),
		dot,
	)
}

// headerMenuUnreadDot is the dot over a header's ⋯ while an entry inside it
// carries one (the chief's message index: another chat has an unread reply),
// so the row still says it with the list icon in the menu. Placed over the
// trigger by its relative slot.
func headerMenuUnreadDot() g.Node {
	return Span(
		g.Attr("data-header-menu-unread", ""),
		g.Attr("aria-hidden", "true"),
		Class("pointer-events-none absolute right-2 top-2 h-2 w-2 rounded-full bg-accent ring-2 ring-bg"),
	)
}
