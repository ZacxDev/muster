package ui

import (
	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/agents"
)

// A CLAUDE-CODE AGENT'S PAGE, IN THE LAYOUT OF A MIRRORED SESSION.
//
// An operator report (a phone screenshot of the chief at 390px): an agent's
// page looked and felt like a different app from a mirrored session's Rendered
// view. Its header had a second STATUS ROW — the status dot, the ⋯, the Claude
// account, "↻ switched" and a large Terminal button — a floating "● N waiting"
// pill sat above the thread, the thread was a bordered card with a divider above
// the composer, and the working indicator was a bubble. A mirrored session has
// one header row, its messages straight on the page and a one-line "working…".
//
// So a claude-code agent's page — the chief's and every dispatched one's — draws
// (foldedHeader):
//
//   - ONE header row: ☰, the status dot, the title (and the viewer's tags on
//     it), the asks badge, the Open button (its pages and asks,
//     plugin_chip.go) and the ⋯ — at the row's END, where a mirrored session's
//     last control is. Nothing else: the row was out of room (operator ask),
//     so its tools are entries of the ⋯ (header_menu.go), and a mirrored
//     session's Rendered view has the same row and the same kind of menu;
//   - IN THE ⋯ MENU (foldedMenuItems), first the row's tools: Search this chat
//     (chat_search.go); a dispatched agent's New chat, Chat history and — when
//     it has focus history — What it worked on; the CHIEF's message index
//     instead (the sheet with its Sessions first, chief_chats.go), whose unread
//     dot is on its entry and over the ⋯; and Terminal (the same view-swap link
//     the Rendered | Terminal switch draws, so the terminal still opens in the
//     kept frame). Then the status row's statements: the Claude account, the
//     failover ("Account switched" and its whole line — in the menu itself, no
//     second popover) and the worker pool; and a chief's chat's memory line
//     when its context is high (chiefMemorySlot);
//   - the search bar the Search entry opens, under the row, in the header;
//   - the agent's open asks as a count badge in the header (AskerAsksBadge),
//     which opens the Asks page filtered to them; the page draws no asks block.
//
// The transcript, the composer, the working row and the relay rows are every
// agent page's, whatever its kind (agentChatPane, chatLogInner).
//
// 🔴 EVERY CLAUDE-CODE AGENT, NOT ONLY THE CHIEF (operator decision on PR #527,
// which first folded the chief alone). A GATEWAY agent's page — chief or not —
// keeps the two-row header: it has no account, failover or terminal to fold,
// and its second row is the model picker, which a menu cannot hold. Its first
// row keeps New chat, Chat history and What it worked on (agentHeaderTools);
// its ⋯ has Search too, since its chat is the same #chat-log.

// headerFolded reports whether v's page draws the folded header: a claude-code
// agent's. It is the ONLY header a claude-code agent's page has (round 0 D1
// deleted the two-row one it used to fall back to without a card); a view with
// no card (a minimal test view — every page the server draws has one) draws
// the row without the status strip and the ⋯ menu, which both need the card —
// and so without the tools the menu holds.
func headerFolded(v AgentDetailView) bool {
	return agents.ResolveKind(v.Kind) == agents.KindClaudeCode
}

// foldedHeader is a claude-code agent's page header: one row (see above).
//
// ⚠ IT KEEPS THE PAGE HEADER'S FRAME — sticky, the sidebar offset, the column's
// width ladder (contentMaxW) — so from `sm` up its left edge is the chat
// column's, as agentDetailHeader's is.
//
// 🔴 BELOW `sm` ITS GUTTER IS px-2 AND ITS GAPS gap-1, AND THAT IS MEASURED
// ROOM, NOT TASTE. The row holds the ☰, the 12px status dot, the title, the
// asks badge while asks are open, the Open button and the ⋯. With the page
// header's px-4 and the three tools it used to hold, at 390px the badge left
// the title 0px: "chief" drew as its "…" alone (the e2e chief-fold-in shot);
// the tools are the ⋯'s entries now (header_menu.go). A mirrored session's
// header is px-2 for the same reason.
func foldedHeader(v AgentDetailView) g.Node {
	return Header(
		g.Attr("data-folded-header", ""),
		Class(StickyHeaderClass+" lg:pl-72"),
		Div(
			// py-1.5: a mirrored session's header's (MirrorViewPage) — the row is
			// its 44px controls, so the two headers are one height.
			// gap-1 below `sm` (headerPhoneTools: the row's room at 390px).
			Class(contentMaxW()+" flex items-center gap-1 px-2 py-1.5 sm:gap-2 sm:px-4"),
			sidebarOpenButton(),
			// The status dot (and any badge the strip carries), live: the same
			// strip the second row drew, refreshing itself (agentStrip).
			g.If(v.Card.ID != 0, agentStrip(v.Card)),
			foldedTitle(v),
			sessionTagsHeadNode(SessionTagTarget{AgentID: v.ID}, v.Tags),
			g.If(v.AsksSrc != "", agentAsksBadge(v.Asks, v.Open)),
			// The agent's Open button (its pages), while it has any
			// (plugin_chip.go).
			previewButtonSlot(v.Open),
			// The ⋯, LAST: every other tool of the row is an entry of it
			// (foldedMenuItems). relative: the chief's unread dot sits over it.
			g.If(v.Card.ID != 0, Span(ID(AgentMenuSlot), Class("relative inline-flex shrink-0"),
				agentActionsMenuWith(v.Card, "", foldedMenuItems(v)),
				g.If(foldedIndexUnread(v), headerMenuUnreadDot()))),
		),
		// The search bar the ⋯'s Search opens (chat_search.go), closed: under
		// the row, in the header, so it stays in view over the transcript.
		Div(Class(contentMaxW()+" px-2 sm:px-4"), chatSearchBar("chat-log")),
		// The Terminal item is a view-swap link (viewToggle's): the script that
		// opens it in the kept frame travels with whatever draws such a link.
		viewFrameScript(),
		updatingChip("agent-updating", "right-3 top-full mt-1 z-10"),
	)
}

// foldedTitle is the folded header's title: agentTitle. A chief's chat drew
// its context chip under it before #871; how much context the chat uses is
// in the ⋯ menu now, and only when it is high (chiefMemorySlot).
func foldedTitle(v AgentDetailView) g.Node { return agentTitle(v) }

// foldedChiefMemory is a claude-code chief's ⋯ memory slot, among the
// menu's other extras (so not its divider's peer); nil off a chief's chat page.
func foldedChiefMemory(v AgentDetailView) g.Node {
	if v.ChiefChat == nil || v.Surface != ChatSurfacePage {
		return nil
	}
	return chiefMemorySlot(v.ChiefChat.AgentName, v.ChiefChat.SessionID, false)
}

// foldedMenuItems is what the status row held, as the ⋯ menu's first items.
//
// The account, the failover and the pool are STATEMENTS, not actions, so they
// are a group of text rather than menu items: the failover's whole line ("from
// <account> · <reason> · resets …") is drawn under its marker, in the menu —
// the second row's "↻ switched" opened it in a popover of its own, which inside
// a menu would be a popover in a popover. Terminal is the action.
func foldedMenuItems(v AgentDetailView) g.Node {
	return g.Group{
		// The row's tools, first: Search, then a dispatched agent's New chat,
		// Chat history and What it worked on — or the chief's list icon, the
		// sheet of its Sessions, messages and what it worked on — then Terminal
		// (header_menu.go).
		chatSearchMenuItem(),
		foldedToolItems(v),
		// The Rendered | Terminal switch's link (viewToggle), as a menu item
		// (terminalMenuItem): the Terminal of THIS chat session
		// (AgentTerminalHref) — the CLI its turns run in, not the pod's first.
		terminalMenuItem(AgentTerminalHref(v.Name, v.ActiveSessionID)),
		Div(Class("my-0.5 border-t border-line")),
		Div(
			g.Attr("role", "group"),
			g.Attr("aria-label", "Claude account"),
			Class("flex flex-col gap-1 px-3 py-2 text-xs"),
			Div(
				Class("flex min-w-0 items-center gap-2"),
				Span(Class("shrink-0 text-muted"), g.Text("Claude account")),
				Span(g.Attr("data-cc-account", v.CCAccount), g.Attr("title", "Claude account: "+v.CCAccount),
					Class("ml-auto min-w-0 truncate font-medium text-fg2"), g.Text(v.CCAccount)),
			),
			g.If(v.LastFailover != "", Div(
				g.Attr("data-failover", ""),
				Class("flex items-center gap-1 font-medium text-st-warning-fg"),
				Span(g.Attr("aria-hidden", "true"), g.Text("↻")),
				g.Text("Account switched"),
			)),
			g.If(v.LastFailover != "", P(g.Attr("data-failover-detail", ""), Class("[overflow-wrap:anywhere] text-fg2"), g.Text(v.LastFailover))),
			g.If(v.WorkerPool != "", Div(
				Class("flex min-w-0 items-center gap-2"),
				Span(Class("shrink-0 text-muted"), g.Text("Worker pool")),
				Span(g.Attr("data-worker-pool", v.WorkerPool), Class("ml-auto min-w-0 truncate text-fg2"), g.Text(v.WorkerPool)),
			)),
		),
		// A chief's chat: its memory line, when its context is high
		// (chiefMemorySlot).
		foldedChiefMemory(v),
	}
}

// foldedToolItems is the row's former tools as menu entries: a chief chat's
// message index (the sheet with its Sessions first, chiefIndexSheet), or every
// other agent's New chat, Chat history and — when it has focus history — What
// it worked on. Each is the control the row drew, with its id and wiring.
func foldedToolItems(v AgentDetailView) g.Node {
	if v.ChiefChat != nil {
		return chatIndexMenuItem(chatIndexPageID, "chat-log", chiefIndexLabel, foldedIndexUnread(v))
	}
	return g.Group{
		newChatMenuItem(v.ID),
		chatHistoryMenuItem(sessionDrawerID),
		g.If(v.FocusHistory != "", focusHistoryMenuItem()),
	}
}

// foldedIndexUnread: a chief chat's other chats have an unread reply — the
// dot its list icon carried, now on its menu entry and over the ⋯.
func foldedIndexUnread(v AgentDetailView) bool {
	return v.ChiefChat != nil && chiefUnreadElsewhere(v.Sessions) > 0
}
