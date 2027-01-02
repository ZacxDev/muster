package ui

import (
	"io"
	"net/url"
	"strconv"
	"strings"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/textplain"
)

// THE CHIEF'S PRIMARY AND SIDE CHATS (internal/agents chief_chats.go;
// docs/chief.md#primary-and-side-chats), as the chief page and the chief panel
// draw them.
//
// 🔴 A DROPDOWN ON THE BAR THAT NAMES THE CHAT ON SCREEN, A SECTION OF ITS OWN
// (an operator ask: the sessions deserve their own place, not a tab beside
// "Your messages" and "What it worked on"). History: a sheet, then a strip of
// pills, then a drawer from the right edge, then the first tab of the sheet
// the list icon opens (chat_index.go) — and now this. The bar over the
// transcript (chiefCurrentChat) is a native <details>: its <summary> is the
// trigger, labelled with the chat on screen and a chevron, and its body — ONE
// list with a titled row per chat, never a collapsible per chat — overlays the
// transcript (absolute, a max height, its own scroll), so nothing under the bar
// moves when it opens. Every chat of the chief's (chiefSessionsPanel):
//
//	[ Search sessions…              ] [Archived (n)]   one line; the toggle
//	                                                   only with an archived chat
//	[+ New session]
//	★ Primary
//	side chats, most recent first…  ●  ⋯   (a ⋯ on every row)
//	archived chats (while the toggle shows them)
//	MATCHES IN MESSAGES   (while a search finds words in a chat's messages)
//	  a chat's title / "…the words around the match…"
//	No sessions match     (only while the search hides every row)
//
// 🔴 A LEAN LIST (an operator ask: the list was too busy). The filter chips
// (All, Unread, one per OpenRouter model) are gone, and the Archived toggle
// sits on the search's line; a row is its title, the unread dot and the ★ —
// no model badge; and "Continue in a new session" is the open chat's ⋯ entry,
// not a button of the list's own.
//
// 🔴 A ⋯ ON EVERY ROW (an owner decision that reverses the lean list's "only
// the OPEN row has a ⋯": opening a chat first, to act on it, cost a whole
// switch). Each row's ⋯ holds that chat's own actions, and acting on a chat
// that is not the one on screen leaves the operator where they are (every
// action names the open chat: ChiefCurrentParam). The ⋯ draws its dots alone,
// muted off the open row, on a 44px target.
//
// The trigger names the chat on screen: ★ "Primary" on the primary, else its
// title ("New chat" until its first line titles it) — in the chief PANEL then
// the chat's context chip (chiefContextSlot; on the page the chip is the
// header's, chief_header_info.go); and it counts the OTHER chats with an
// unread reply (chiefUnreadElsewhere). Escape
// and a click outside close the list (chiefSessionsScript), Escape putting the
// focus back on the trigger, whose aria-expanded follows the <details>.
//
// The order is agents.SwitcherOrder's (the server's chiefChatViews hands the
// sessions over in it); the renderer only places them. A tap on a row switches
// to its chat and shuts the list; the row of the chat on screen is
// aria-current="true". Each row's actions are in its ⋯ menu (a popover,
// floatingMenuScript): Fresh primary (its confirm in the menu, two steps:
// chiefFreshPrimaryStep) and Primary model on the primary; Make primary,
// Archive, Rename and — on the chat on screen — Continue in a new session on
// a side chat; Unarchive and Rename on an archived one. Rename turns the row
// itself into a text box (chiefRenameForm). After an action (Continue aside:
// its answer is a new chat) the list is open again, so the next action is one
// tap away. A
// member in a team's shared room (ChiefChatBar.SharedRoom) gets the rows to
// switch with, and nothing else.
//
// 🔴 THE SEARCH IS TWO SEARCHES. The rows are filtered INSTANTLY in the
// browser, on the rows the page drew: a row's words — its title, "Primary" —
// by textContent, never by markup, archived chats too. The words in the chats' MESSAGES are the server's
// (GET /ui/chief/threads/search, agents.PGStore.SearchSessions: text messages
// only, the chief's own chats, a signed-in session only) — on the viewer's
// OWN chief only (ChiefChatBar.MessageSearch: the route searches that one; a
// team's chief's tab filters titles only) — asked 300ms after the
// typing stops and drawn under the rows as "Matches in messages": each chat
// whose messages hold the words, with the words around the match
// (RenderChiefMessageMatches). A chat whose TITLE matches is already among the
// rows above, so it is listed there only when its messages match too.
//
// 🔴 ONE LIST OF THE CHIEF'S CHATS, ON BOTH SURFACES (an operator decision:
// the chief panel's own thread list, a second list with its own search, "New
// session" picker and "Continue", was folded into this list). Its message search
// is the one above; "+ New session" offers the runtimes and models its picker
// did; "Continue in a new session" is the open side chat's ⋯, "Make primary"
// every side chat's; and a list read that failed says so here.
// 🔴 THE SEARCH APPLIES TO EVERY ROW ALIKE, THE CHAT ON SCREEN'S INCLUDED: the
// bar over the transcript names that chat whatever the search hides.
//
// The data attributes keep their chip-era names (data-chief-chip,
// data-chief-chat-strip, …): they are what both test tiers read, and what they
// name — a chat's row, the bar — did not change.
//
// 🔴 "+" MUST VISIBLY LAND (the operator's "New side chat doesn't work": the
// server opened the chat and the page moved to it, but nothing on screen said
// so). The bar and the dropdown are drawn with the page, so the chat "+" lands on
// is named over the transcript and current in the list from the first paint;
// and the composer is focused on arrival (the side chat route's answer carries
// the flag: ComposerFocusParam), on the new chat or on the empty one the server
// reused.
//
// How much context the chat uses, and on which model, is the context chip: on
// the chief PAGE the header's, beside its ⓘ (an operator ask: the header should
// match a mirrored session's — chief_header_info.go); in the chief PANEL, which
// has no such header, the sessions trigger's. The ⋯ menu carries none.
//
// 🔴 THE SAME ROUTES ON BOTH SURFACES, ANSWERED THE WAY EACH SURFACE NEEDS:
// on the page an action's answer is HX-Redirect to the chat it leaves you on;
// in the panel it is the panel body re-rendered on that chat (?surface=
// chief-panel), so the operator never leaves the grid.

// ChiefChatBar is the chief chat a page or panel is on: set on a chief's chat
// only. (Named for the bar it used to draw; it now feeds the sessions dropdown,
// the bar naming the chat on screen, the context chip and the header's ⓘ, and
// the open side chat's Continue picker.)
type ChiefChatBar struct {
	AgentID   int64
	AgentName string
	SessionID int64
	// Primary: this chat is the chief's primary (its default session).
	Primary bool
	// Archived: this chat is archived (an old primary, or a side chat put away).
	Archived bool
	// Open is this chat's own row as the dropdown would list it (internal/api
	// chiefChatBarFor, through the one sessionViews): what the dropdown draws
	// for the open chat when the read of the list failed or missed it
	// (chiefOpenChat), so its ⋯ stays reachable. Zero: none (the dropdown
	// then draws only the rows the list holds).
	Open SessionView
	// SharedRoom: the viewer is a member on a TEAM's chief, which has ONE
	// shared conversation (internal/api memberOnTeamAgent). The server refuses
	// a member every chat-making and chat-managing route on it (New side chat,
	// Fresh primary, Make primary, Archive, Unarchive, Rename: internal/api
	// teamAgentRoutes), so the chief PAGE's sessions dropdown draws none of them:
	// no "+", no ⋯, no rename form; the rows switch, and that is all. (The
	// chief PANEL never opens a team's chief: it is the viewer's own,
	// chiefAgent.)
	SharedRoom bool
	// NewChatModels are the models the "+" menu offers a new side chat on,
	// after its Default (the chief's own model): agents.ClaudeCodeModels, the
	// list Continue in a new session offers too, where the deployment offers the
	// claude-code session runtime to this chief (MUSTER_CHIEF_SESSION_RUNTIMES,
	// internal/api chiefChatBarFor). None: no menu, "+" opens a chat at once.
	NewChatModels []string
	// OpenRouter: the "+" menu also offers a side chat on any OpenRouter model
	// (the opencode runtime, found by search: openRouterModelField), where the
	// deployment offers it to this chief (internal/api opencodeOffered).
	OpenRouter bool
	// Codex: it also offers one in Codex, on an OpenAI model billed by use
	// (internal/api codexOffered; codex_model_pick.go).
	Codex bool
	// Runtimes are the runtimes a session may be started on (internal/api
	// pickerRuntimes, the gate NewChatModels and OpenRouter come from too):
	// "Continue in a new session"'s forms (chiefContinuePicker, in the open
	// side chat's ⋯), one per runtime, the Claude Code one offering
	// NewChatModels. None: no Continue.
	Runtimes []SessionRuntimeView
	// SessionsFailed: the read of the chief's chats broke (internal/api
	// resolveSessions' error), so the sessions dropdown's rows may be INCOMPLETE.
	// The list says so above them, in the warning colour (chiefSessionsPanel).
	SessionsFailed bool
	// MessageSearch: the chief is the VIEWER'S OWN chief (internal/api
	// chiefChatBarFor: the one GET /ui/chief/threads/search resolves, chiefAgent),
	// so the sessions dropdown's box also searches the chats' messages there. Off —
	// a member in a team's shared room, an admin on another owner's chief — the
	// box filters the rows by title only: that route would answer the VIEWER's
	// chief's messages, not this one's.
	MessageSearch bool
	// DefaultModel is the model the chief's own chats (opened on no model of
	// their own) run on, as the configuration names it (internal/api
	// chiefDefaultModel): what the "+ New chat" menu's first entry names. ""
	// when the configuration does not name it.
	DefaultModel string
	// FallbackModel is the OpenRouter model the "Continue on OpenRouter"
	// card's picker starts on (chief_limit.go): MUSTER_CHIEF_FALLBACK_MODEL,
	// else the chief's most recently used OpenRouter model, else "" (internal/api
	// chiefChatBarFor, chieflimit.DefaultModel). Set only with OpenRouter.
	FallbackModel string
	// ClaudeBack: this chat was opened by "Continue on OpenRouter" and a Claude
	// account this chief can run on is usable again, so the chat offers
	// "Switch back to Claude" (chief_limit.go). Never switched on its own.
	ClaudeBack bool
}

// The chats' data attributes: what both test tiers read.
const (
	// chiefChatsAttr marks the sessions dropdown's panel, chiefChatStripAttr the bar
	// naming the chat on screen; chiefChatKindAttr on both names the chat the
	// view is on.
	chiefChatsAttr       = "data-chief-chats"
	chiefChatKindAttr    = "data-chief-chat-kind"
	chiefChatStripAttr   = "data-chief-chat-strip"
	chiefChipScrollAttr  = "data-chief-chip-scroller"
	chiefChipAttr        = "data-chief-chip"
	chiefChipKindAttr    = "data-chief-chip-kind"
	chiefChatRowAttr     = "data-chief-chat-row"
	chiefChatMenuAttr    = "data-chief-chat-menu"
	chiefMakePrimaryAttr = "data-chief-make-primary"
	// chiefArchivedAttr marks the "Archived (n)" chip (a toggle);
	// chiefArchivedChipAttr each archived chat's chip behind it.
	chiefArchivedAttr     = "data-chief-archived"
	chiefArchivedChipAttr = "data-chief-archived-chip"
	chiefSideChatAttr     = "data-chief-side-chat"
	chiefFreshPrimaryAttr = "data-chief-fresh-primary"
	// chiefFreshPrimaryStepAttr marks Fresh primary's inline confirm
	// (chiefInlineConfirm) in the primary's ⋯.
	chiefFreshPrimaryStepAttr = "data-chief-fresh-primary-step"
	// The inline confirm (chiefInlineConfirm): chiefConfirmAttr marks one,
	// chiefConfirmBodyAttr what it holds (the forms it asks for),
	// chiefConfirmPanelAttr its step (hidden as drawn), chiefConfirmPickedAttr
	// the step's line naming the pick, chiefConfirmChoiceAttr a form's own
	// words for its pick, chiefConfirmGoAttr the step's button that sends the
	// form and chiefConfirmCancelAttr its Cancel.
	chiefConfirmAttr       = "data-chief-confirm"
	chiefConfirmBodyAttr   = "data-chief-confirm-body"
	chiefConfirmPanelAttr  = "data-chief-confirm-panel"
	chiefConfirmPickedAttr = "data-chief-confirm-picked"
	chiefConfirmChoiceAttr = "data-chief-confirm-choice"
	chiefConfirmGoAttr     = "data-chief-confirm-go"
	chiefConfirmCancelAttr = "data-chief-confirm-cancel"
	// chiefConfirmReadyAttr is set on a step's send button once it takes a
	// press (a moment after the step opens: no double tap sends).
	chiefConfirmReadyAttr = "data-chief-confirm-ready"
	// chiefRenameAttr marks a ⋯'s Rename item, valued with its chat's id;
	// chiefRenameFormAttr the row's own rename form it shows, and
	// chiefRenameCancelAttr that form's Cancel.
	chiefRenameAttr       = "data-chief-rename"
	chiefRenameFormAttr   = "data-chief-rename-form"
	chiefRenameCancelAttr = "data-chief-rename-cancel"
	chiefArchiveAttr      = "data-chief-archive"
	chiefUnarchiveAttr    = "data-chief-unarchive"
	chiefUnreadAttr       = "data-chief-unread"
	// chiefNewChatMenuAttr marks the "+" menu; chiefNewChatModelAttr each of its
	// entries, valued with the model it opens a chat on ("" for Default).
	chiefNewChatMenuAttr  = "data-chief-new-chat-menu"
	chiefNewChatModelAttr = "data-chief-new-chat-model"
	// chiefNewChatOpenRouterAttr marks the "+" menu's OpenRouter form.
	chiefNewChatOpenRouterAttr = "data-chief-new-chat-openrouter"
	// chiefPrimaryModelAttr marks the primary ⋯'s Primary model section;
	// chiefPrimaryModelEntryAttr each of its Claude entries (valued with the
	// model, "" Default), chiefPrimaryModelOpenRouterAttr its OpenRouter form.
	chiefPrimaryModelAttr           = "data-chief-primary-model"
	chiefPrimaryModelEntryAttr      = "data-chief-primary-model-entry"
	chiefPrimaryModelOpenRouterAttr = "data-chief-primary-model-openrouter"
)

// The kinds data-chief-chat-kind names, and what each is called.
const (
	ChiefChatKindPrimary  = "primary"
	ChiefChatKindSide     = "side"
	ChiefChatKindArchived = "archived"
)

// ChiefSideChatPath is the side chat route: POST opens a new side chat.
func ChiefSideChatPath(agentID int64) string {
	return agentSessionsPath(agentID) + "/side"
}

// ChiefFreshPrimaryPath is the fresh-primary route.
func ChiefFreshPrimaryPath(agentID int64) string {
	return agentSessionsPath(agentID) + "/fresh-primary"
}

// ChiefFreshPrimaryParam names the primary the Fresh primary action was drawn
// for: the route replaces that chat only, never one that took its place since
// (internal/agents ErrPrimaryMoved).
const ChiefFreshPrimaryParam = "primary"

// ChiefFreshPrimaryPathFor is ChiefFreshPrimaryPath naming the primary it
// replaces (ChiefFreshPrimaryParam).
func ChiefFreshPrimaryPathFor(agentID, primaryID int64) string {
	return ChiefFreshPrimaryPath(agentID) + "?" + ChiefFreshPrimaryParam + "=" + strconv.FormatInt(primaryID, 10)
}

// ChiefArchivePath is the archive (archived true) or unarchive route of chat sid.
func ChiefArchivePath(agentID, sid int64, archived bool) string {
	verb := "/unarchive"
	if archived {
		verb = "/archive"
	}
	return agentSessionsPath(agentID) + "/" + strconv.FormatInt(sid, 10) + verb
}

// ChiefRenamePath is chat sid's rename route (internal/api
// handleChiefChatRename): POST name.
func ChiefRenamePath(agentID, sid int64) string {
	return agentSessionsPath(agentID) + "/" + strconv.FormatInt(sid, 10) + "/rename"
}

// ChiefCurrentParam names the chat the operator is ON when a chip's action
// (archive, unarchive, make primary, rename) acts on another one: the answer leaves
// them on it (internal/api stayOnCurrent) instead of moving them.
const ChiefCurrentParam = "current"

// withCurrent is path with the open chat cur as ChiefCurrentParam.
func withCurrent(path string, cur int64) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + ChiefCurrentParam + "=" + strconv.FormatInt(cur, 10)
}

// ChiefContextPath is the context chip's partial for chat sid of agent name
// (chiefContextSlot, chief_header_info.go).
func ChiefContextPath(name string, sid int64) string {
	return "/ui/agents/" + url.PathEscape(name) + "/chat-context?session=" + strconv.FormatInt(sid, 10)
}

// FreshPrimaryConfirm is the fresh-primary action's confirmation.
const FreshPrimaryConfirm = "Start a fresh primary chat? This one is archived (its history is kept), " +
	"the chief writes a short handover here and starts the new one with it, and every delivery " +
	"goes to the new chat from now on."

// chiefChatKind is the kind of the chat b names.
func chiefChatKind(b ChiefChatBar) (kind, label string) {
	switch {
	case b.Primary:
		return ChiefChatKindPrimary, "Primary chat"
	case b.Archived:
		return ChiefChatKindArchived, "Archived chat"
	}
	return ChiefChatKindSide, "Side chat"
}

// chiefChatPost is how a chat action posts to path on surface: on the page
// hx-swap none (the answer is HX-Redirect, which htmx follows); in the panel the
// panel body re-rendered (?surface=chief-panel), so the grid stays.
func chiefChatPost(surface ChatSurface, path string) g.Node {
	if surface == ChatSurfaceChiefPanel {
		return g.Group{
			hx("hx-post", path),
			hx("hx-target", "#"+chiefPanelBodyID),
			hx("hx-swap", "innerHTML"),
		}
	}
	return g.Group{hx("hx-post", path), hx("hx-swap", "none")}
}

// onSurface is path asking for surface's answer: ?surface=chief-panel in the
// panel, path itself on the page.
func onSurface(surface ChatSurface, path string) string {
	if surface != ChatSurfaceChiefPanel {
		return path
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + ChatSurfaceQueryParam + "=" + string(ChatSurfaceChiefPanel)
}

// ChiefNewChatLabel is a chat's chip label until its first line titles it.
const ChiefNewChatLabel = "New chat"

// chiefArchivedChipText is the "Archived (n)" toggle's text for n archived chats.
func chiefArchivedChipText(n int) string {
	return chiefArchivedLabel + " (" + strconv.Itoa(n) + ")"
}

// The sessions list's own vocabulary.
const (
	// chiefSessionsPickerAttr marks the bar's <details> (the dropdown);
	// chiefSessionsTriggerAttr its <summary>, the trigger; chiefSessionsListAttr
	// the body that overlays the transcript while it is open.
	chiefSessionsPickerAttr  = "data-chief-sessions-picker"
	chiefSessionsTriggerAttr = "data-chief-sessions-trigger"
	chiefSessionsListAttr    = "data-chief-sessions-list"
	// chiefSessionsCountAttr marks the trigger's count of the other chats with
	// an unread reply, valued with it.
	chiefSessionsCountAttr = "data-chief-sessions-count"
	// chiefCurrentChatAttr marks the trigger's name of the chat on screen,
	// valued with its id.
	chiefCurrentChatAttr = "data-chief-current-chat"
	// chiefSessionsSearchAttr marks the dropdown's search box;
	// chiefSessionsNoneAttr the line shown when the search hides every row.
	chiefSessionsSearchAttr = "data-chief-sessions-search"
	chiefSessionsNoneAttr   = "data-chief-sessions-none"
	// chiefMessageMatchesAttr marks the container the message search answers
	// into; chiefMessageMatchesStateAttr on its answer names which answer it is
	// ("rows", "error": a STATE, so neither test tier asserts the words);
	// chiefMessageMatchAttr each match's link, valued with its chat's id.
	chiefMessageMatchesAttr      = "data-chief-message-matches"
	chiefMessageMatchesStateAttr = "data-chief-message-matches-state"
	chiefMessageMatchAttr        = "data-chief-message-match"
	// chiefSessionsFailedAttr marks the dropdown's "may be incomplete" line.
	chiefSessionsFailedAttr = "data-chief-sessions-failed"
)

// chiefSearchSurface is the message search's ?surface= for surface: the
// panel's, or the page's (any other).
func chiefSearchSurface(surface ChatSurface) string {
	if surface == ChatSurfaceChiefPanel {
		return string(ChatSurfaceChiefPanel)
	}
	return "page"
}

// ChiefThreadSearchPath is the message search's route (internal/api
// handleChiefThreadSearch): ?q= the words, ?session= the chat on screen,
// ?surface= the surface the matches link on.
const ChiefThreadSearchPath = "/ui/chief/threads/search"

// ChiefMessageMatchesLabel is the message matches' heading.
const ChiefMessageMatchesLabel = "Matches in messages"

// ChiefSessionsFailedText is the dropdown's line when the read of its chats broke.
const ChiefSessionsFailedText = "Could not read every session just now: this list may be incomplete. Reopen to try again."

// ChiefMessageSearchFailedText is the message search's answer when its read
// broke: not an empty result.
const ChiefMessageSearchFailedText = "Could not search the messages just now — this is not an empty result. Try again."

// ChiefSessionsNoMatch is the list's line when the search hides every row.
const ChiefSessionsNoMatch = "No sessions match"

// chiefIndexID is the chief's sheet's id on surface (chat_index.go): the page's
// #chat-index, the panel's own.
func chiefIndexID(surface ChatSurface) string {
	if surface == ChatSurfaceChiefPanel {
		return chiefPanelIndexID
	}
	return chatIndexPageID
}

// chiefSessionsPickerID is the sessions dropdown's id on surface: the page's
// and the panel's are their own, so a document holding both opens each alone
// (every part's id is built from it).
func chiefSessionsPickerID(surface ChatSurface) string {
	if surface == ChatSurfaceChiefPanel {
		return "chief-panel-sessions-picker"
	}
	return "chief-sessions-picker"
}

// chiefUnreadElsewhere is how many of sessions other than the one on screen
// have an unread reply: the count on the dropdown's trigger.
func chiefUnreadElsewhere(sessions []SessionView) int {
	n := 0
	for _, s := range sessions {
		if s.Unread && !s.Active {
			n++
		}
	}
	return n
}

// chiefSessionsFallbackLabel is the trigger's words when no chat of the list is
// the one on screen (a read that missed it).
const chiefSessionsFallbackLabel = "Sessions"

// chiefCurrentChat is the bar over the transcript on v's surface: the
// sessions dropdown (see the file's header), a native <details> whose
// <summary> names the chat on screen — ★ and "Primary" on the primary, else its
// title — then, in the PANEL only, its context chip (a <button>: a tap on it
// opens its popover and does NOT open the list — a click inside a button
// activates the button, never the summary around it), the count of the other
// chats with an unread reply and a chevron; its body is every chat
// (chiefSessionsPanel). On the page the chip is the header's
// (chiefHeaderInfo). Nothing off a chief's chat.
//
// 🔴 THE BAR IS ITS FINAL HEIGHT FROM ITS OPENING TAG (h-11), AND THE OPEN LIST
// IS OUT OF THE FLOW: absolute under the trigger, over the transcript, at most
// 70dvh (never more than the screen under the bar) with a scroll of its own —
// so nothing under the bar moves when it opens or the search narrows the rows. In
// the panel its containing block chain ends at the panel body's relative,
// overflow-hidden column, which clips it to the panel.
func chiefCurrentChat(v AgentDetailView) g.Node {
	b := v.ChiefChat
	if b == nil {
		return nil
	}
	surface := v.Surface
	kind, _ := chiefChatKind(*b)
	var current *SessionView
	if open, _, ok := chiefOpenChat(b, v.Sessions); ok {
		current = &open
	}
	label, primary, curID := chiefSessionsFallbackLabel, false, ""
	if current != nil {
		label = textplain.Title(current.Title)
		if label == "" {
			label = ChiefNewChatLabel
		}
		primary = current.IsDefault
		if primary {
			label = "Primary"
		}
		curID = strconv.FormatInt(current.ID, 10)
	}
	id := chiefSessionsPickerID(surface)
	var count g.Node
	if n := chiefUnreadElsewhere(v.Sessions); n > 0 {
		ns := strconv.Itoa(n)
		count = Span(
			g.Attr(chiefSessionsCountAttr, ns),
			Class("inline-flex h-5 min-w-[1.25rem] shrink-0 items-center justify-center rounded-full bg-accent px-1.5 text-[11px] font-semibold tabular-nums text-on-accent"),
			Span(g.Attr("aria-hidden", "true"), g.Text(ns)),
			Span(Class("sr-only"), g.Text(", "+ns+" unread in other sessions")),
		)
	}
	pad := "px-2 sm:px-4"
	list := "inset-x-2 sm:inset-x-4"
	if surface == ChatSurfaceChiefPanel {
		pad, list = "px-1", "inset-x-1"
	}
	return Div(
		g.Attr(chiefChatStripAttr, ""),
		g.Attr(chiefChatKindAttr, kind),
		Class("relative flex h-11 min-w-0 flex-none items-center "+pad),
		g.El("details",
			ID(id),
			g.Attr(chiefSessionsPickerAttr, ""),
			Class("group/sessions min-w-0 max-w-full shrink"),
			// A 44px target that fills the 44px bar, its focus ring INSET: nothing
			// of it overhangs the bar, so neither the panel body's overflow-hidden
			// column nor the sticky header above the page's bar clips it.
			g.El("summary",
				ID(id+"-open"),
				g.Attr(chiefSessionsTriggerAttr, ""),
				g.If(curID != "", g.Attr(chiefCurrentChatAttr, curID)),
				// Kept in step with the <details> by chiefSessionsScript.
				g.Attr("aria-expanded", "false"),
				g.Attr("aria-controls", id+"-list"),
				Class("press flex h-11 min-w-[44px] cursor-pointer list-none items-center gap-1.5 whitespace-nowrap rounded-lg px-2 text-sm font-medium text-fg transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus [&::-webkit-details-marker]:hidden"),
				Span(Class("sr-only"), g.Text("Session: ")),
				g.If(primary, Span(g.Attr(sessionDefaultAttr, ""), g.Attr("aria-hidden", "true"), Class("shrink-0 text-accent"), g.Text("★"))),
				// 🔴 THE NAME KEEPS ROOM: at least 4rem (~8 characters) beside the
				// bar's "+ New chat", which is icon-only below sm (chiefBarNewChat).
				Span(g.Attr(chiefCurrentChatNameAttr, ""), Class("min-w-[4rem] truncate"), g.Text(label)),
				g.If(surface == ChatSurfaceChiefPanel, chiefContextSlot(b.AgentName, b.SessionID, surface)),
				count,
				g.Raw(`<svg class="h-4 w-4 shrink-0 text-muted transition group-open/sessions:rotate-180" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 9 6 6 6-6"/></svg>`),
			),
			Div(
				ID(id+"-list"),
				g.Attr(chiefSessionsListAttr, ""),
				Class("absolute top-full z-30 mt-1 flex max-h-[min(70dvh,calc(100dvh-8rem))] flex-col overflow-y-auto overscroll-contain rounded-xl bg-s1 shadow-2xl ring-1 ring-line sm:right-auto sm:w-[28rem] sm:max-w-[calc(100%-2rem)] "+list),
				chiefSessionsPanel(b, v.Name, v.Sessions, surface, id),
			),
		),
		// "+ New chat" on the bar itself, at its end (chiefBarNewChat).
		chiefBarNewChat(b, surface),
		// The panel's chip's popover: beside the <details>, never in it (a
		// closed <details> renders nothing but its summary).
		g.If(surface == ChatSurfaceChiefPanel, chiefContextPopover(surface)),
	)
}

// chiefSessionsPanel is the sessions dropdown's body on surface, in the
// dropdown pickerID: name is the chief's agent name, sessions its chats in
// agents.SwitcherOrder (primary, side chats by activity, archived), b the chat
// the view is on.
func chiefSessionsPanel(b *ChiefChatBar, name string, sessions []SessionView, surface ChatSurface, pickerID string) g.Node {
	kind, _ := chiefChatKind(*b)
	var rows, archived []g.Node
	var archivedIDs []string
	// The open chat's row FIRST when the list does not hold it (chiefOpenChat):
	// a failed or partial read must not take its ⋯ — Make primary, Archive,
	// Continue — away with it.
	if open, listed, ok := chiefOpenChat(b, sessions); ok && !listed {
		rows = append(rows, chiefChip(name, b, open, surface, false))
	}
	for i := range sessions {
		sess := sessions[i]
		// The chat on screen is never hidden behind "Archived (n)", archived or
		// not (chiefChatViews lists an open archived chat with the side ones).
		if sess.Archived && !sess.Active {
			archived = append(archived, chiefChip(name, b, sess, surface, true))
			archivedIDs = append(archivedIDs, chiefChipID(surface, sess.ID))
			continue
		}
		rows = append(rows, chiefChip(name, b, sess, surface, false))
	}
	rows = append(rows, archived...)
	// The one toggle beside the search, where there is an archived chat: it
	// shows (aria-expanded) the archived rows under the others.
	var toggle g.Node
	if len(archived) > 0 {
		toggle = Button(
			Type("button"),
			g.Attr(chiefArchivedAttr, ""),
			g.Attr("aria-expanded", "false"),
			// The rows it shows and hides.
			g.Attr("aria-controls", strings.Join(archivedIDs, " ")),
			g.Attr("title", "Show the archived sessions"),
			Class("press inline-flex min-h-[44px] shrink-0 items-center whitespace-nowrap rounded-lg px-2.5 text-xs font-medium text-fg2 ring-1 ring-inset ring-line transition hover:bg-s2 hover:text-fg aria-expanded:bg-accent/15 aria-expanded:text-fg aria-expanded:ring-accent/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
			g.Text(chiefArchivedChipText(len(archived))),
		)
	}
	searchID := pickerID + "-search"
	listID := pickerID + "-sessions"
	matchesID := pickerID + "-messages"
	return Div(
		g.Attr(chiefChatsAttr, ""),
		g.Attr(chiefChatKindAttr, kind),
		Class("flex flex-col"),
		// 🔴 PINNED OVER THE ROWS (sticky in the dropdown's own scroll), so a long
		// list scrolls under the search and its toggle instead of taking them
		// away. ONE LINE: the search, and the Archived toggle on its right.
		Div(
			Class("sticky top-0 z-10 flex items-center gap-2 border-b border-line bg-s1 px-3 py-2"),
			Label(For(searchID), Class("sr-only"), g.Text("Search sessions")),
			Input(
				ID(searchID),
				Type("search"),
				Name("q"),
				g.Attr(chiefSessionsSearchAttr, ""),
				g.Attr("autocomplete", "off"),
				g.If(!b.MessageSearch, g.Group{g.Attr("aria-controls", listID), Placeholder("Search sessions…")}),
				// The words in the chats' messages, on the viewer's own chief only
				// (ChiefChatBar.MessageSearch): the server's search, after the typing
				// stops (htmx's own delay:), into the matches below; `search` so the
				// box's own clear (×) asks again (a blank query answers nothing). The
				// chat on screen and the surface ride the url: the answer marks
				// nothing current, and links the way this surface switches (a page
				// link, or the panel's body).
				g.If(b.MessageSearch, g.Group{
					g.Attr("aria-controls", listID+" "+matchesID),
					Placeholder("Search sessions and messages…"),
					hx("hx-get", ChiefThreadSearchPath+"?session="+strconv.FormatInt(b.SessionID, 10)+"&"+ChatSurfaceQueryParam+"="+chiefSearchSurface(surface)),
					hx("hx-trigger", "input changed delay:300ms, search"),
					hx("hx-target", "#"+matchesID),
					hx("hx-swap", "innerHTML"),
					hx("hx-sync", "this:replace"),
				}),
				Class("min-h-[40px] w-full min-w-0 flex-1 rounded-lg border-0 bg-bg px-3 py-2 text-sm text-fg ring-1 ring-inset ring-edge placeholder:text-muted focus:outline-none focus:ring-2 focus:ring-focus"),
			),
			toggle,
		),
		Div(
			Class("flex flex-col gap-2 p-2"),
			g.If(b.SessionsFailed, P(
				g.Attr(chiefSessionsFailedAttr, ""),
				g.Attr("role", "status"),
				Class("px-3 py-2 text-xs text-st-warning-fg"),
				g.Text(ChiefSessionsFailedText),
			)),
			g.If(!b.SharedRoom, chiefNewChatChip(b, surface)),
			Nav(
				g.Attr("aria-label", "Chief sessions"),
				Ul(
					ID(listID),
					g.Attr(chiefChipScrollAttr, ""),
					Class("flex flex-col gap-1"),
					g.Group(rows),
				),
			),
			// The message search's answer (RenderChiefMessageMatches): empty
			// until a search finds words in a chat's messages.
			g.If(b.MessageSearch, Div(ID(matchesID), g.Attr(chiefMessageMatchesAttr, ""), g.Attr("aria-live", "polite"))),
			P(
				g.Attr(chiefSessionsNoneAttr, ""),
				g.Attr("hidden", ""),
				g.Attr("role", "status"),
				Class("px-3 py-6 text-center text-sm text-muted"),
				g.Text(ChiefSessionsNoMatch),
			),
		),
		chiefSessionsScript(),
		// The ⋯ menus are placed by floatingMenuScript: the chief page carries
		// it already; the shell the panel lives in does not (it is bound once
		// per document, so a second copy is a no-op).
		g.If(surface == ChatSurfaceChiefPanel && !b.SharedRoom, floatingMenuScript()),
	)
}

// ChiefMessageMatchesView is the message search's answer (internal/api
// handleChiefThreadSearch): the chats whose MESSAGES hold the words, for the
// sessions dropdown on Surface.
type ChiefMessageMatchesView struct {
	// Surface is where the matches link: the panel's body (ChatSurfaceChiefPanel)
	// or the chief's page (any other), whose agent is AgentName.
	Surface   ChatSurface
	AgentName string
	// Matches are the matching chats, best first (agents.PGStore.SearchSessions'
	// rank). Only a chat with a Snippet — its MESSAGES matched — is drawn: a
	// chat matched by its title alone is already a row of the list above.
	Matches []SessionView
	// Failed: the search's read broke, which is not an empty answer; Reason
	// replaces the sentence when a retry cannot help (no database).
	Failed bool
	Reason string
}

// RenderChiefMessageMatches writes the message search's answer: nothing (a
// blank query, or no chat whose messages hold the words), the matches under
// ChiefMessageMatchesLabel, or — a failed read — a sentence saying so.
func RenderChiefMessageMatches(w io.Writer, v ChiefMessageMatchesView) error {
	return chiefMessageMatches(v).Render(w)
}

// chiefMessageMatches is RenderChiefMessageMatches' node.
//
// 🔴 A FAILED READ IS SAID TO BE ONE, IN THE WARNING COLOUR, AND IS NOT AN EMPTY
// ANSWER (the thread list's rule, kept when it was folded in here): a Postgres
// error drawn as "nothing matched" would tell the operator their words are in
// no chat. The STATE is on the element (chiefMessageMatchesStateAttr), so
// neither test tier asserts the words.
func chiefMessageMatches(v ChiefMessageMatchesView) g.Node {
	if v.Failed {
		msg := ChiefMessageSearchFailedText
		if v.Reason != "" {
			msg = v.Reason
		}
		return P(g.Attr(chiefMessageMatchesStateAttr, "error"), g.Attr("role", "status"),
			Class("px-3 py-2 text-xs text-st-warning-fg"), g.Text(msg))
	}
	var rows []g.Node
	for _, sess := range v.Matches {
		if sess.Snippet == "" {
			continue
		}
		title := textplain.Title(sess.Title)
		if title == "" {
			title = ChiefNewChatLabel
		}
		id := strconv.FormatInt(sess.ID, 10)
		inner := g.Group{
			Span(Class("min-w-0 truncate text-sm font-medium text-fg"), g.Text(title)),
			Span(g.Attr("data-chief-message-snippet", ""), Class("line-clamp-2 w-full text-xs leading-snug text-muted [overflow-wrap:anywhere]"), g.Text(sess.Snippet)),
		}
		cls := Class("press flex min-h-[44px] w-full flex-col items-start gap-0.5 rounded-lg px-3 py-2 text-left transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus")
		var link g.Node
		if v.Surface == ChatSurfaceChiefPanel {
			link = Button(Type("button"), g.Attr(chiefMessageMatchAttr, id), cls,
				hx("hx-get", "/ui/chief/panel?session="+id),
				hx("hx-target", "#"+chiefPanelBodyID),
				hx("hx-swap", "innerHTML"),
				inner)
		} else {
			link = A(Href(AgentSessionHref(v.AgentName, sess.ID)), g.Attr(chiefMessageMatchAttr, id), cls, inner)
		}
		rows = append(rows, Li(link))
	}
	if len(rows) == 0 {
		return g.Group{}
	}
	return Div(
		g.Attr(chiefMessageMatchesStateAttr, "rows"),
		Class("flex flex-col gap-1 border-t border-line pt-2"),
		H3(Class("px-3 text-[11px] font-semibold uppercase tracking-wide text-muted"), g.Text(ChiefMessageMatchesLabel)),
		Ul(g.Attr("aria-label", ChiefMessageMatchesLabel), Class("flex flex-col gap-1"), g.Group(rows)),
	)
}

// chiefIndexSheet is the chief's sheet on v's surface (chat_index.go): Your
// messages and What it worked on — the sessions are the bar's dropdown
// (chiefCurrentChat), not a tab here — and its script. The page's is
// #chat-index, fixed over the screen; the panel's is its own, absolute in the
// panel body's column. Nothing off a chief's chat.
func chiefIndexSheet(v AgentDetailView) g.Node {
	if v.ChiefChat == nil {
		return nil
	}
	id := chiefIndexID(v.Surface)
	sp := chatIndexSpec{ID: id, Label: chatIndexLabel, HistoryPath: v.FocusHistory,
		TabsKey: "agent-chats:" + v.Name, Partial: chatIndexPartialPage}
	if v.Surface == ChatSurfaceChiefPanel {
		sp.TabsKey, sp.Partial, sp.InPanel = "chief-panel-chats:"+v.Name, chatIndexPartialPanel, true
	}
	return g.Group{chatIndexSheetOf(sp), chatIndexScript()}
}

// chiefOpenChat is the chat on screen as the sessions dropdown names it: its
// row in sessions (the one marked Active; listed true), or — when the read of
// the list failed, or missed it — the bar's own row of it (ChiefChatBar.Open,
// which internal/api chiefChatBarFor always fills), marked Active (listed
// false). ok false when there is neither.
func chiefOpenChat(b *ChiefChatBar, sessions []SessionView) (open SessionView, listed, ok bool) {
	for _, s := range sessions {
		if s.Active {
			return s, true, true
		}
	}
	if b.Open.ID <= 0 {
		return SessionView{}, false, false
	}
	open = b.Open
	open.Active, open.Unread = true, false
	return open, false, true
}

// chiefChip is one chat's row in the sessions dropdown: a tap switches to it (a boosted
// link on the page, an hx-get of the panel body in the panel), current when it
// is the chat on screen, with the ★ on the primary and the unread dot — and,
// unless the viewer is in a team's shared room, its ⋯ menu BESIDE the link,
// never inside it (a form in a link is not valid HTML, and a tap meant to open
// the chat must not archive it), and its rename form (hidden until its ⋯'s
// Rename). hidden: an archived chat's row, behind "Archived (n)".
func chiefChip(name string, b *ChiefChatBar, sess SessionView, surface ChatSurface, hidden bool) g.Node {
	title := textplain.Title(sess.Title)
	if title == "" {
		title = ChiefNewChatLabel
	}
	kind := ChiefChatKindSide
	switch {
	case sess.IsDefault:
		kind = ChiefChatKindPrimary
	case sess.Archived:
		kind = ChiefChatKindArchived
	}
	label := title
	if kind == ChiefChatKindPrimary {
		label = "Primary"
	}
	id := strconv.FormatInt(sess.ID, 10)
	// 🔴 A ⋯ ON EVERY ROW (an owner decision, reversing the lean list's "the
	// open row's alone"): another chat is archived, renamed or made primary
	// from its own row, without opening it first. None in a team's shared room.
	menu := !b.SharedRoom
	cls := "press flex min-h-[44px] min-w-0 flex-1 items-center gap-1.5 rounded-lg pl-3 text-left text-sm transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus "
	if menu {
		cls += "pr-1 "
	} else {
		cls += "pr-3 "
	}
	if sess.Active {
		cls += "font-semibold text-fg"
	} else {
		cls += "text-fg2 hover:text-fg"
	}
	inner := g.Group{
		g.If(kind == ChiefChatKindPrimary, Span(g.Attr(sessionDefaultAttr, ""), g.Attr("aria-hidden", "true"), Class("shrink-0 text-accent"), g.Text("★"))),
		Span(Class("min-w-0 truncate"), g.Text(label)),
		g.If(sess.Unread, Span(
			g.Attr(chiefUnreadAttr, ""),
			g.Attr("role", "img"),
			g.Attr("aria-label", "Unread reply"),
			Class("h-2 w-2 shrink-0 rounded-full bg-accent"),
		)),
	}
	common := g.Group{
		g.Attr(chiefChatRowAttr, id),
		g.Attr("title", title),
		g.If(sess.Active, g.Attr("aria-current", "true")),
		Class(cls),
	}
	var link g.Node
	if surface == ChatSurfaceChiefPanel {
		// A row of the panel's: an hx-get into the panel body, never a
		// navigation: a navigation would leave the grid the panel is over.
		link = Button(Type("button"), common,
			hx("hx-get", "/ui/chief/panel?session="+id),
			hx("hx-target", "#"+chiefPanelBodyID),
			hx("hx-swap", "innerHTML"),
			inner)
	} else {
		link = A(Href(AgentSessionHref(name, sess.ID)), common, inner)
	}
	ring := "ring-transparent hover:bg-s1"
	if sess.Active {
		ring = "bg-accent/15 ring-accent/60"
	}
	return Li(
		g.Attr(chiefChipAttr, id),
		g.Attr(chiefChipKindAttr, kind),
		g.If(hidden, g.Attr(chiefArchivedChipAttr, "")),
		g.If(hidden, g.Attr("hidden", "")),
		g.If(hidden, ID(chiefChipID(surface, sess.ID))),
		Class("flex min-h-[44px] items-center rounded-lg ring-1 ring-inset transition "+ring),
		link,
		g.If(menu, chiefChipMenu(b, sess, kind, label, surface)),
		g.If(menu && chiefRenamable(kind), chiefRenameForm(b, sess, surface)),
	)
}

// chiefRenamable reports whether a row of kind has Rename in its ⋯: a side
// chat and an archived one. The primary's row is labelled "Primary" whatever
// its title, so a name given there would show nowhere on it.
func chiefRenamable(kind string) bool { return kind != ChiefChatKindPrimary }

// chiefRenameForm is chat sess's row's own rename form (its ⋯'s Rename shows
// it IN PLACE of the row's link and ⋯: chiefSessionsScript), prefilled with
// the chat's stored title (empty for a chat still "New chat") — posting
// name to the chat's rename route with the open chat as ChiefCurrentParam, so
// the answer leaves the operator where they are. Enter or Save submits; Escape
// or Cancel puts the row back. Hidden as drawn.
func chiefRenameForm(b *ChiefChatBar, sess SessionView, surface ChatSurface) g.Node {
	id := "chief-rename-" + strconv.FormatInt(sess.ID, 10)
	if surface == ChatSurfaceChiefPanel {
		id = "chief-panel-rename-" + strconv.FormatInt(sess.ID, 10)
	}
	// The title AS STORED, not as the row draws it (textplain.Title strips
	// markdown): an unchanged Save must keep "C++ *notes*", not rewrite it to
	// "C++ notes".
	title := sess.Title
	return Form(
		g.Attr(chiefRenameFormAttr, strconv.FormatInt(sess.ID, 10)),
		g.Attr("hidden", ""),
		chiefChatPost(surface, withCurrent(onSurface(surface, ChiefRenamePath(b.AgentID, sess.ID)), b.SessionID)),
		hx("hx-disabled-elt", "find button"),
		Class("min-w-0 flex-1"),
		Div(
			Class("flex items-center gap-1.5 p-1"),
			Label(For(id), Class("sr-only"), g.Text("Session name")),
			Input(
				ID(id),
				Type("text"),
				Name("name"),
				Value(title),
				Placeholder(ChiefNewChatLabel),
				g.Attr("autocomplete", "off"),
				g.Attr("maxlength", strconv.Itoa(SessionNameMaxRunes)),
				g.Attr("enterkeyhint", "done"),
				// text-base: 16px, so a phone does not zoom the page on focus.
				Class("min-h-[40px] w-full min-w-0 flex-1 rounded-lg border-0 bg-bg px-3 py-2 text-base text-fg ring-1 ring-inset ring-edge placeholder:text-muted focus:outline-none focus:ring-2 focus:ring-focus"),
			),
			Button(Type("submit"),
				Class("press inline-flex min-h-[44px] shrink-0 items-center justify-center rounded-lg bg-accent px-3 text-sm font-semibold text-on-accent transition hover:bg-accent/90 disabled:opacity-60"),
				g.Text("Save")),
			Button(Type("button"), g.Attr(chiefRenameCancelAttr, ""),
				Class("press inline-flex min-h-[44px] shrink-0 items-center justify-center rounded-lg px-3 text-sm font-medium text-fg2 ring-1 ring-inset ring-edge transition hover:bg-s2"),
				g.Text("Cancel")),
		),
	)
}

// chiefChipID is the element id of chat sid's row on surface: an archived
// row's, which the "Archived (n)" toggle names in aria-controls.
func chiefChipID(surface ChatSurface, sid int64) string {
	if surface == ChatSurfaceChiefPanel {
		return "chief-panel-chip-" + strconv.FormatInt(sid, 10)
	}
	return "chief-chip-" + strconv.FormatInt(sid, 10)
}

// chiefChipMenu is a chip's ⋯ menu: Fresh primary (two steps in the menu:
// chiefFreshPrimaryStep) and Primary model on the primary; Make primary (where
// the deployment offers it), Archive, Rename and — on the chat on screen only —
// Continue in a new session (where a runtime is offered) on a side chat;
// Unarchive and Rename on an archived one. Every action names the chat on
// screen (ChiefCurrentParam), so acting on another chat leaves the operator
// where they are — except where the action is to move: Fresh primary's answer
// is the NEW primary, wherever it was started from. A popover in the top
// layer, placed by floatingMenuScript, so the dropdown's scroller never clips
// it; Escape and a tap outside close it (the browser's).
//
// label is the chip's own (its chat's title, or "Primary"): the ⋯ is named
// "Actions for <label>", so a screen reader tells one chip's ⋯ from another's.
func chiefChipMenu(b *ChiefChatBar, sess SessionView, kind, label string, surface ChatSurface) g.Node {
	name := "Actions for " + label
	prefix := "chief-chat-menu-"
	if surface == ChatSurfaceChiefPanel {
		prefix = "chief-panel-chat-menu-"
	}
	id := prefix + strconv.FormatInt(sess.ID, 10)
	const itemCls = "press flex min-h-[44px] w-full items-center rounded-lg px-3 text-left text-sm font-medium text-fg transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
	action := func(path, attr, label string) g.Node {
		return Form(
			chiefChatPost(surface, withCurrent(onSurface(surface, path), b.SessionID)),
			Class("contents"),
			Button(Type("submit"), g.Attr(attr, ""), g.Attr("role", "menuitem"), Class(itemCls), g.Text(label)),
		)
	}
	// Rename: shows the row's own form (chiefRenameForm) in place of the row,
	// closing the menu as it is picked (data-menu-close, floatingMenuScript).
	rename := Button(Type("button"), g.Attr(chiefRenameAttr, strconv.FormatInt(sess.ID, 10)), g.Attr("role", "menuitem"),
		g.Attr("data-menu-close", ""), Class(itemCls), g.Text("Rename"))
	var items []g.Node
	width := "w-48"
	switch kind {
	case ChiefChatKindPrimary:
		items = append(items, chiefFreshPrimaryStep(b, sess, surface, itemCls))
		width = "w-72"
		// "Primary model": the "+ New session" menu's own choices
		// (chiefModelChoices), each storing the primary's model and starting a
		// fresh primary on it, after the confirm. Where the "+" menu offers a
		// model at all (b.NewChatModels, b.OpenRouter).
		if len(b.NewChatModels) > 0 || b.OpenRouter || b.Codex {
			post := chiefChatPost(surface, withCurrent(onSurface(surface, ChiefPrimaryModelPathFor(b.AgentID, sess.ID)), b.SessionID))
			items = append(items, Div(Class("my-1 border-t border-line")),
				Div(g.Attr(chiefPrimaryModelAttr, ""), Class("flex flex-col gap-1"),
					Span(Class("px-3 pt-1 text-xs font-semibold text-fg2"), g.Text(ChiefPrimaryModelLabel)),
					chiefInlineConfirm(PrimaryModelConfirm, ChiefPrimaryModelGo, true, nil,
						Div(Class("flex flex-col gap-1"),
							g.Group(chiefModelChoices(b, chiefModelChoice{post: post, fieldID: id + "-primary-or",
								modelAttr: chiefPrimaryModelEntryAttr, openRouterAttr: chiefPrimaryModelOpenRouterAttr,
								confirm: true, start: "Use"})))),
				))
			if b.OpenRouter {
				width = "w-80"
			}
		}
	case ChiefChatKindArchived:
		items = append(items, action(ChiefArchivePath(b.AgentID, sess.ID, false), chiefUnarchiveAttr, "Unarchive"), rename)
	default:
		// Not on an OpenRouter chat: the primary's model is chosen only with
		// Primary model (internal/api refuses Make primary there too).
		if sess.DefaultPath != "" && sess.Runtime != OpenRouterRuntime {
			items = append(items, action(sess.DefaultPath, chiefMakePrimaryAttr, "Make primary"))
		}
		items = append(items, action(ChiefArchivePath(b.AgentID, sess.ID, true), chiefArchiveAttr, "Archive"), rename)
		// "Continue in a new session", for the side chat ON SCREEN only (its
		// route continues the chat the bar is on, and its answer is a new chat
		// started from that one's handover): its runtime + model forms make the
		// menu wider, as the "+" menu's OpenRouter search does.
		if sess.ID == b.SessionID {
			if cont := chiefContinuePicker(b, surface); cont != nil {
				items = append(items, Div(Class("my-1 border-t border-line")), cont)
				width = "w-80"
			}
		}
	}
	dots := "text-muted"
	if sess.Active {
		dots = "text-fg2"
	}
	return g.Group{
		Button(
			Type("button"),
			g.Attr("popovertarget", id),
			g.Attr("aria-haspopup", "menu"),
			g.Attr("aria-expanded", "false"),
			g.Attr("aria-label", name),
			g.Attr("title", name),
			// A 44px target that draws little: the dots alone, muted on a row
			// that is not the chat on screen (every row has one now).
			Class("press inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-full transition hover:bg-s2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus "+dots),
			g.Raw(`<svg class="h-4 w-4" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.75"/><circle cx="12" cy="12" r="1.75"/><circle cx="19" cy="12" r="1.75"/></svg>`),
		),
		chiefPopoverMenuWidth(id, chiefChatMenuAttr, name, width, items),
	}
}

// chiefFreshPrimaryStep is the primary's ⋯ "Fresh primary", confirmed INSIDE
// THE MENU (chiefInlineConfirm): its item posts nothing by itself; it opens the
// explanation (FreshPrimaryConfirm) with "Start fresh primary", which sends it,
// and Cancel.
func chiefFreshPrimaryStep(b *ChiefChatBar, sess SessionView, surface ChatSurface, itemCls string) g.Node {
	return chiefInlineConfirm(FreshPrimaryConfirm, ChiefFreshPrimaryGo, false, g.Attr(chiefFreshPrimaryStepAttr, ""),
		Form(
			chiefChatPost(surface, withCurrent(onSurface(surface, ChiefFreshPrimaryPathFor(b.AgentID, sess.ID)), b.SessionID)),
			Class("contents"),
			Method("dialog"),
			Button(Type("submit"), g.Attr(chiefFreshPrimaryAttr, ""), g.Attr("role", "menuitem"), Class(itemCls),
				g.Text("Fresh primary")),
		),
	)
}

// The inline confirms' send buttons (chiefInlineConfirm).
const (
	ChiefFreshPrimaryGo = "Start fresh primary"
	ChiefPrimaryModelGo = "Use this model"
	ChiefContinueGo     = "Continue"
)

// chiefInlineConfirm is THE CONFIRMATION OF THE CHIEF'S CHATS, in place of a
// native confirm() (an owner decision: it was easy to miss on a phone, and a
// standalone PWA may not show one at all): Fresh primary, a Primary model pick
// and Continue in a new session. body holds the forms it asks for; a form in
// it that is sent (a tap, Enter, a picked match) is HELD (htmx:confirm,
// chiefSessionsScript) and the body gives way, in place, to the step: sentence,
// the pick (picked: a "Model: …" line, from the form's chiefConfirmChoiceAttr
// or its model field), go — the only control that sends the held form — and
// Cancel, which puts the body back with the focus on what was tapped. Escape
// is the menu's (the browser closes a ⋯ menu, which closes the step: the next
// open starts at the choices); in a step outside a menu (the budget card's
// Continue) Escape is Cancel. mark, when set, marks the whole.
//
// 🔴 IT FAILS CLOSED WITHOUT ITS SCRIPT. The step is chiefSessionsScript's,
// and a view can draw a confirm without it (the budget card, in a transcript
// drawn before the chat was known to be a chief's). So the body is drawn
// hx-disable — htmx neither binds nor sends anything in it — and each form in
// it is method="dialog", so a native submit outside a <dialog> does nothing:
// a tap posts NOTHING until the script arms the body (removes hx-disable, has
// htmx process it), which it does for every confirm it sees.
//
// Nothing hidden here carries a display class: Tailwind's [hidden] rule would
// lose to it.
func chiefInlineConfirm(sentence, goLabel string, picked bool, mark g.Node, body ...g.Node) g.Node {
	return Div(
		mark,
		g.Attr(chiefConfirmAttr, ""),
		Class("w-full"),
		Div(g.Attr(chiefConfirmBodyAttr, ""), g.Attr("hx-disable", ""), g.Group(body)),
		Div(
			g.Attr(chiefConfirmPanelAttr, ""),
			g.Attr("hidden", ""),
			g.Attr("role", "group"),
			g.Attr("aria-label", "Confirm"),
			Class("space-y-2 rounded-lg bg-bg p-2 ring-1 ring-inset ring-line"),
			P(Class("text-xs leading-snug text-fg2"), g.Text(sentence)),
			g.If(picked, P(g.Attr(chiefConfirmPickedAttr, ""), g.Attr("hidden", ""), Class("break-words text-xs font-semibold text-fg"))),
			Div(
				Class("flex items-center gap-2"),
				Button(Type("button"), g.Attr(chiefConfirmGoAttr, ""),
					Class("press inline-flex min-h-[44px] flex-1 items-center justify-center rounded-lg bg-accent px-3 text-sm font-semibold text-on-accent transition hover:bg-accent/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
					g.Text(goLabel)),
				Button(Type("button"), g.Attr(chiefConfirmCancelAttr, ""),
					Class("press inline-flex min-h-[44px] shrink-0 items-center justify-center rounded-lg px-3 text-sm font-medium text-fg2 ring-1 ring-inset ring-edge transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
					g.Text("Cancel")),
			),
		),
	)
}

// chiefPopoverMenuWidth is the sessions dropdown's popover menu (a chip's ⋯,
// the "+" menu) at width class width (w-48; w-80 with an OpenRouter search or
// Continue in it): in the top layer, placed beside its popovertarget by
// floatingMenuScript, closed by Escape and a tap outside (the browser's). attr
// marks it.
func chiefPopoverMenuWidth(id, attr, name, width string, items []g.Node) g.Node {
	return Div(
		ID(id),
		g.Attr(attr, ""),
		g.Attr("popover", "auto"),
		g.Attr("role", "menu"),
		g.Attr("aria-label", name),
		g.Attr("data-floating-menu", ""),
		Class("invisible hidden [&:popover-open]:flex m-0 "+width+" flex-col gap-1 rounded-xl border border-line bg-s1 p-1.5 text-fg shadow-2xl ring-1 ring-black/20"),
		g.Group(items),
	)
}

// ChiefNewSessionLabel is the sessions dropdown's new-chat control's words (and
// name): "New chat", the name the chat it opens carries until its first line
// titles it (ChiefNewChatLabel) — one name for the control and what it makes
// (it said "New session" and made a "New chat").
const ChiefNewSessionLabel = ChiefNewChatLabel

// chiefNewChatChip is the sessions dropdown's "+ New chat" (chiefNewChatControl,
// full width at the top of the list).
func chiefNewChatChip(b *ChiefChatBar, surface ChatSurface) g.Node {
	id := "chief-new-chat-menu"
	if surface == ChatSurfaceChiefPanel {
		id = "chief-panel-new-chat-menu"
	}
	return chiefNewChatControl(b, surface, id, false)
}

// chiefBarNewChat is the "+ New chat" on the bar over the transcript itself
// (chiefCurrentChat), beside the chat's name: one tap from any chat, not only
// inside the dropdown (an operator ask). The same control as the dropdown's,
// compact, with its own menu id.
func chiefBarNewChat(b *ChiefChatBar, surface ChatSurface) g.Node {
	if b.SharedRoom {
		return nil
	}
	id := "chief-bar-new-chat-menu"
	if surface == ChatSurfaceChiefPanel {
		id = "chief-panel-bar-new-chat-menu"
	}
	return Div(g.Attr(chiefBarNewChatAttr, ""), Class("ml-auto flex shrink-0 items-center"),
		chiefNewChatControl(b, surface, id, true))
}

// chiefNewChatModelsAttr marks the "+ New chat" control's model chevron.
const chiefNewChatModelsAttr = "data-chief-new-chat-models"

// chiefCurrentChatNameAttr marks the bar's name of the chat on screen.
const chiefCurrentChatNameAttr = "data-chief-current-chat-name"

// chiefBarNewChatAttr marks the bar's own "+ New chat".
const chiefBarNewChatAttr = "data-chief-bar-new-chat"

// chiefNewChatControl is "+ New chat": a new side chat (or the newest one,
// reused while it is still empty and on the same model: internal/api
// openSideChatOn). Its answer moves the view to that chat, with the cursor in its
// message box (the route's answer asks for it: ComposerFocusParam).
//
// 🔴 ONE TAP STARTS THE CHAT, ON THE DEFAULT MODEL (an operator decision: the
// "+" used to open a model menu first — a second tap for the usual case).
// Where a model may be picked (b.NewChatModels, b.OpenRouter) a small chevron
// beside it is the SECONDARY control: a menu (not a modal) of the chief's own
// model, named (chiefDefaultModelLabel), and each other model, each entry
// posting it as the route's model. A chat's model is fixed once it is made.
// menuID is the menu's element id (one per place the control is drawn);
// compact draws the bar's size, else the dropdown's full-width row.
func chiefNewChatControl(b *ChiefChatBar, surface ChatSurface, menuID string, compact bool) g.Node {
	post := chiefChatPost(surface, onSurface(surface, ChiefSideChatPath(b.AgentID)))
	cls := "press flex min-h-[44px] w-full items-center gap-2 rounded-lg bg-s1 px-3 text-left text-sm font-medium text-fg ring-1 ring-inset ring-line transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
	wrap := "flex w-full min-w-0 items-stretch gap-1"
	chev := "press inline-flex min-h-[44px] min-w-[44px] shrink-0 items-center justify-center rounded-lg bg-s1 text-muted ring-1 ring-inset ring-line transition hover:bg-s2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
	if compact {
		cls = "press flex h-11 items-center gap-1.5 whitespace-nowrap rounded-lg px-2 text-sm font-medium text-fg transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus"
		wrap = "flex items-center"
		chev = "press inline-flex h-11 min-w-[44px] shrink-0 items-center justify-center rounded-lg text-muted transition hover:bg-s2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus"
	}
	// The name is the visible words, "New chat" — on the bar ICON-ONLY below
	// sm (an audit finding: at 320–360px the words and the chevron squeezed the
	// chat's name to "…"), named by aria-label there.
	words := Span(g.Text(ChiefNewSessionLabel))
	if compact {
		words = Span(Class("hidden sm:inline"), g.Text(ChiefNewSessionLabel))
		cls += " min-w-[44px] justify-center"
	}
	plus := Form(
		post,
		Class("contents"),
		Button(
			Type("submit"),
			g.Attr(chiefSideChatAttr, ""),
			g.If(compact, g.Attr("aria-label", ChiefNewSessionLabel)),
			g.Attr("title", ChiefNewSessionLabel),
			Class(cls),
			Span(g.Attr("aria-hidden", "true"), Class("text-lg leading-none text-accent"), g.Text("+")),
			words,
		),
	)
	if len(b.NewChatModels) == 0 && !b.OpenRouter && !b.Codex {
		if compact {
			return plus
		}
		return Div(Class(wrap), plus)
	}
	items := chiefModelChoices(b, chiefModelChoice{post: post, fieldID: menuID + "-or",
		modelAttr: chiefNewChatModelAttr, openRouterAttr: chiefNewChatOpenRouterAttr, start: "Start"})
	if b.Codex {
		items = append(items, codexNewChatForm(post, "Start"))
	}
	width := "w-56"
	if b.OpenRouter || b.Codex {
		width = "w-80"
	}
	menu := chiefPopoverMenuWidth(menuID, chiefNewChatMenuAttr, "New chat on", width, items)
	return Div(Class(wrap),
		plus,
		Button(
			Type("button"),
			g.Attr(chiefNewChatModelsAttr, ""),
			g.Attr("popovertarget", menuID),
			g.Attr("aria-haspopup", "menu"),
			g.Attr("aria-expanded", "false"),
			g.Attr("aria-label", ChiefNewChatModelsLabel),
			g.Attr("title", ChiefNewChatModelsLabel),
			Class(chev),
			g.Raw(`<svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 9 6 6 6-6"/></svg>`),
		),
		menu,
	)
}

// ChiefNewChatModelsLabel names the "+ New chat" control's chevron.
const ChiefNewChatModelsLabel = "New chat on another model"

// ChiefDefaultModelUnknown is the menu's entry for the chief's own model when
// the configuration does not name it.
const ChiefDefaultModelUnknown = "Default model"

// chiefDefaultModelLabel is the menu's entry for the chief's own model
// (ChiefChatBar.DefaultModel): the model, named, "(default)" after it — never a
// bare "Default", which named nothing.
func chiefDefaultModelLabel(model string) string {
	if strings.TrimSpace(model) == "" {
		return ChiefDefaultModelUnknown
	}
	return agents.SessionModelLabel(model) + " (default)"
}

// chiefModelChoice is how one use of the model choices (chiefModelChoices)
// posts and is marked.
type chiefModelChoice struct {
	// post is the forms' hx-post group (chiefChatPost).
	post g.Node
	// fieldID is the OpenRouter search field's element id (unique per menu).
	fieldID string
	// modelAttr marks each Claude entry (valued with its model, "" Default);
	// openRouterAttr the OpenRouter form.
	modelAttr, openRouterAttr string
	// confirm: the caller asks before any of them posts (chiefInlineConfirm
	// around them); each Claude entry names its pick for the step.
	confirm bool
	// start is the OpenRouter form's button.
	start string
}

// chiefModelChoices is THE MODEL PICKER of the chief's chats, for every use:
// the "+ New session" menu (chiefNewChatChip) and the primary's Primary model
// (chiefChipMenu). Default (the chief's own model), each of b.NewChatModels,
// and — where b.OpenRouter — the OpenRouter search field with its Recent
// models and Start, posting the opencode runtime and the picked model. One
// picker, so the two can never offer different models; the route each posts
// to checks the pick with the same predicate (internal/api sideChatModel).
func chiefModelChoices(b *ChiefChatBar, c chiefModelChoice) []g.Node {
	entry := func(model, label string) g.Node {
		return Form(
			g.If(c.confirm, Method("dialog")),
			c.post,
			g.If(c.confirm, g.Attr(chiefConfirmChoiceAttr, label)),
			Class("contents"),
			g.If(model != "", Input(Type("hidden"), Name("model"), Value(model))),
			Button(Type("submit"), g.Attr(c.modelAttr, model), g.Attr("role", "menuitem"),
				Class("press flex min-h-[44px] w-full items-center rounded-lg px-3 text-left text-sm font-medium text-fg transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
				g.Text(label)),
		)
	}
	items := []g.Node{entry("", chiefDefaultModelLabel(b.DefaultModel))}
	for _, m := range b.NewChatModels {
		items = append(items, entry(m, chiefModelLabel(m)))
	}
	if b.OpenRouter {
		// Any OpenRouter model: a search field and Start, posting the opencode
		// runtime and the picked model to the same route. Start sits beside the
		// field, above its matches, so a long list never pushes it out of
		// reach; typed into on a screen too short for the menu, the menu fills
		// the visible height with the search alone (openRouterPickScript).
		items = append(items,
			Div(Class("my-1 border-t border-line")),
			Form(
				g.If(c.confirm, Method("dialog")),
				c.post,
				g.Attr(c.openRouterAttr, ""),
				Class("flex flex-col gap-1.5 px-1 pb-1"),
				Input(Type("hidden"), Name("runtime"), Value(OpenRouterRuntime)),
				Span(Class("px-1 text-xs font-semibold text-fg2"), g.Text("OpenRouter model")),
				openRouterModelFieldWith(c.fieldID, "", Button(Type("submit"),
					Class("press min-h-[40px] shrink-0 rounded-lg bg-accent px-3 text-xs font-semibold text-on-accent transition hover:bg-accent/90 disabled:opacity-60"),
					g.Text(c.start))),
			),
		)
	}
	return items
}

// ChiefPrimaryModelPath is the primary-model route: POST stores the primary's
// model and starts a fresh primary on it (internal/api handleChiefPrimaryModel).
func ChiefPrimaryModelPath(agentID int64) string {
	return agentSessionsPath(agentID) + "/primary-model"
}

// ChiefPrimaryModelPathFor is ChiefPrimaryModelPath naming the primary it
// replaces (ChiefFreshPrimaryParam), as Fresh primary's does.
func ChiefPrimaryModelPathFor(agentID, primaryID int64) string {
	return ChiefPrimaryModelPath(agentID) + "?" + ChiefFreshPrimaryParam + "=" + strconv.FormatInt(primaryID, 10)
}

// PrimaryModelConfirm is a Primary model pick's confirmation: it starts a
// fresh primary, so it says what Fresh primary's does.
const PrimaryModelConfirm = "Run your chief's primary chat on this model from now on? A fresh primary chat starts on it: " +
	"this one is archived (its history is kept), the chief writes a short handover here and starts the new one with " +
	"it, and every delivery goes to the new chat."

// ChiefPrimaryModelLabel heads the primary's model choices in its ⋯.
const ChiefPrimaryModelLabel = "Primary model"

// chiefModelLabel is a "+" menu entry's label for model: an alias capitalised
// ("sonnet" → "Sonnet"), any other model as it is.
func chiefModelLabel(model string) string {
	if model == "" || strings.ContainsAny(model, "-.[") {
		return model
	}
	return strings.ToUpper(model[:1]) + model[1:]
}

// ComposerFocusParam is the query parameter (value "1") with which the side
// chat route's page answer (HX-Redirect) asks the page it lands on to put the
// cursor in the message box (AgentDetailView.FocusComposer). The panel's answer
// sets the flag on the body it renders instead. Nothing else sets it, so a
// plain load or reload of ?session=N never takes the focus.
const ComposerFocusParam = "focus"

// chiefSessionsReopenKey is the sessionStorage key a ⋯ action sets as its
// request starts, so the answer — a reload of the page (HX-Redirect), a new
// panel body — opens the sessions dropdown again (chiefSessionsScript).
const chiefSessionsReopenKey = "muster.chief.v1.sessions-reopen"

// chiefSessionsScript is the sessions dropdown's behaviour, bound once per
// document (htmx re-executes it on every swap that brings a dropdown; the
// guard leaves it bound once). Opening and closing on the trigger is the
// browser's own (<details>); every handler finds a dropdown from the element
// the event is on (closest), never by a document-wide id, so the page's and the
// panel's on one document each work alone.
//
//   - THE TRIGGER'S aria-expanded FOLLOWS THE <details> (its toggle event,
//     which does not bubble: a capture listener).
//
//   - ESCAPE PRESSED INSIDE AN OPEN DROPDOWN CLOSES IT AND PUTS THE FOCUS ON
//     ITS TRIGGER. A capture listener on document, so it runs before the chief
//     panel's (which shuts the whole panel): it steps aside while a popover is
//     open (a row's ⋯, the "+" menu — the top layer, whose Escape is the
//     browser's), else it takes the key (preventDefault, stopPropagation). An
//     Escape whose target is outside the dropdown is not its own (the
//     composer's slash menu, the chat search), nor is one in an inert ancestor
//     (a shut panel).
//
//   - FOCUS MOVING TO A CONTROL OUTSIDE AN OPEN DROPDOWN SHUTS IT.
//
//   - THE OPEN LIST IS CAPPED AT THE VISUAL VIEWPORT (an on-screen keyboard).
//
//   - A CLICK OUTSIDE AN OPEN DROPDOWN CLOSES IT. A ⋯ menu is a popover in the
//     top layer but a DOM descendant of the dropdown, so a click in it is not
//     outside.
//
//   - THE SEARCH FILTERS THE ROWS (see the file's header): a row is shown when
//     its words hold the search (its link's textContent and its title
//     attribute, in lower case), archived rows included. With no search the
//     archived rows are shown only while "Archived (n)" is expanded. When
//     nothing is left, "No sessions match".
//
//   - A TAP ON THE PANEL'S CONTEXT CHIP (in the <summary>) opens its popover
//     and not the list: the chip is a <button>, and a click inside a button
//     activates the button, never the summary around it.
//
//   - The message search's answer (htmx, into the matches) re-applies the
//     filters, so "No sessions match" shows only when neither the rows nor
//     the messages hold the words — counting only the answer to the words in
//     the box (each request records what it asked, data-asked; its answer,
//     data-answered): a previous query's matches are hidden and count for
//     nothing while the new one is asked, and the line is never drawn beside a
//     failed search's own sentence.
//
//   - A TAP ON A ROW (or a message match) SHUTS THE DROPDOWN as the switch
//     starts (the answer replaces the page or the panel body, whose bar names
//     the new chat; shutting at once is what makes the pick feel immediate).
//
//   - "Archived (n)", on the search's line, toggles the archived rows under
//     the others (aria-expanded).
//
//   - A ⋯'S RENAME TURNS ITS ROW INTO THE ROW'S RENAME FORM (chiefRenameForm):
//     the row's link and ⋯ step aside, the box holds the name as stored,
//     focused and selected. Enter or Save posts it; Escape in the form, or its
//     Cancel, puts the row back (the box reset, the focus on the row's ⋯) and
//     does nothing else — the dropdown stays open.
//
//   - AN INLINE CONFIRM HOLDS ITS FORM (chiefInlineConfirm): a form in one
//     that is sent is held on htmx:confirm (htmx fires it before it sends) and
//     the step takes the body's place, the focus on its send button, which
//     sends the held request (issueRequest) once it has been on screen a
//     moment (no double tap sends); Cancel puts the body back, the
//     focus on what was tapped, and nothing is posted. A ⋯ menu that closes
//     closes its steps; Escape in a step outside a menu is Cancel. Bound on
//     the document, not the dropdown: the budget card's Continue is in the
//     transcript.
//
//   - A ⋯ ACTION'S ANSWER — A RENAME'S TOO — OPENS THE DROPDOWN AGAIN, THE
//     FOCUS ON ITS TRIGGER: the action's request records the dropdown (chiefSessionsReopenKey,
//     sessionStorage, with the time), and the page or panel body that answers
//     opens it. A record
//     older than 15s, or one whose request failed, is dropped, so a later load
//     never opens it unasked.
func chiefSessionsScript() g.Node {
	return Script(g.Raw(`
(function () {
  var TAB = '[` + chiefChatsAttr + `]', PICKER = 'details[` + chiefSessionsPickerAttr + `]', TRIGGER = '` + chiefSessionsTriggerAttr + `';
  var ROW = '` + chiefChatRowAttr + `', CHIP = '` + chiefChipAttr + `';
  var MENU = '` + chiefChatMenuAttr + `', CONT = '` + chiefContinueAttr + `';
  var ARCH = '` + chiefArchivedAttr + `', ARCH_ROW = '` + chiefArchivedChipAttr + `';
  var SEARCH = '` + chiefSessionsSearchAttr + `', NONE = '` + chiefSessionsNoneAttr + `';
  var KEY = '` + chiefSessionsReopenKey + `', LIST = '` + chiefSessionsListAttr + `';
  var MATCH = '` + chiefMessageMatchAttr + `', MATCHES = '` + chiefMessageMatchesAttr + `', STATE = '` + chiefMessageMatchesStateAttr + `';
  var REN = '` + chiefRenameAttr + `', REN_FORM = '` + chiefRenameFormAttr + `', REN_CANCEL = '` + chiefRenameCancelAttr + `';
  var CF = '` + chiefConfirmAttr + `', CF_BODY = '` + chiefConfirmBodyAttr + `', CF_PANEL = '` + chiefConfirmPanelAttr + `';
  var CF_PICKED = '` + chiefConfirmPickedAttr + `', CF_CHOICE = '` + chiefConfirmChoiceAttr + `';
  var CF_GO = '` + chiefConfirmGoAttr + `', CF_CANCEL = '` + chiefConfirmCancelAttr + `', CF_READY = '` + chiefConfirmReadyAttr + `';
  if (window.__musterChiefSessions) return;
  window.__musterChiefSessions = true;
  function ss() { try { return window.sessionStorage; } catch (e) { return null; } }
  function clearReopen() { var s = ss(); if (s) { try { s.removeItem(KEY); } catch (e) {} } }
  function trigger(d) { return d.querySelector('summary[' + TRIGGER + ']'); }
  // shut closes dropdown d; focus: the focus goes back to its trigger.
  function shut(d, focus) {
    d.open = false;
    var s = trigger(d);
    if (s) s.setAttribute('aria-expanded', 'false');
    if (focus && s) { try { s.focus({ preventScroll: true }); } catch (e) {} }
  }
  // fit caps open dropdown d's list at the VISUAL viewport: an on-screen
  // keyboard (iOS) shrinks it while the layout viewport, which the list's own
  // max-height reads, stays put. Nothing without visualViewport.
  function fit(d) {
    var vv = window.visualViewport, l = d.querySelector('[' + LIST + ']');
    if (!vv || !l) return;
    var room = vv.offsetTop + vv.height - l.getBoundingClientRect().top - 8;
    l.style.maxHeight = Math.round(Math.max(120, Math.min(room, vv.height * 0.7))) + 'px';
  }
  function fitOpen() {
    var ds = document.querySelectorAll(PICKER + '[open]');
    for (var i = 0; i < ds.length; i++) fit(ds[i]);
  }
  if (window.visualViewport) {
    window.visualViewport.addEventListener('resize', fitOpen);
    window.visualViewport.addEventListener('scroll', fitOpen);
  }
  document.addEventListener('toggle', function (e) {
    var d = e.target;
    if (!d || !d.matches || !d.matches(PICKER)) return;
    var s = trigger(d);
    if (s) s.setAttribute('aria-expanded', d.open ? 'true' : 'false');
    if (d.open) fit(d);
  }, true);
  // renaming shows (on) or hides row's rename form IN PLACE of its link and
  // its ⋯; shown, the box holds the name as stored, focused and selected;
  // hidden, the box is reset and the focus goes back to the row's ⋯.
  function renaming(row, on) {
    var f = row && row.querySelector('form[' + REN_FORM + ']');
    if (!f) return;
    var link = row.querySelector('[' + ROW + ']'), more = row.querySelector(':scope > button[popovertarget]');
    var box = f.querySelector('input[name="name"]');
    f.hidden = !on;
    if (link) link.style.display = on ? 'none' : '';
    if (more) more.style.display = on ? 'none' : '';
    if (box) box.value = box.defaultValue;
    if (on) {
      if (box) { try { box.focus({ preventScroll: true }); box.select(); } catch (e) {} }
    } else if (more) { try { more.focus({ preventScroll: true }); } catch (e) {} }
  }
  // Escape pressed in a row's rename form cancels the rename and nothing else:
  // registered before the dropdown's own (below), which then sees it prevented.
  document.addEventListener('keydown', function (ev) {
    if (ev.key !== 'Escape' || ev.defaultPrevented) return;
    var rf = ev.target && ev.target.closest ? ev.target.closest('form[' + REN_FORM + ']') : null;
    if (!rf) return;
    ev.preventDefault();
    ev.stopPropagation();
    renaming(rf.closest('[' + CHIP + ']'), false);
  }, true);
  // Escape is the dropdown's only when it is pressed INSIDE it: with the focus
  // elsewhere (the composer's slash menu, the chat search) it is theirs.
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape' || e.defaultPrevented) return;
    var t = e.target;
    var d = t && t.closest ? t.closest(PICKER + '[open]') : null;
    if (!d || d.closest('[inert]')) return;
    try { if (document.querySelector(':popover-open')) return; } catch (err) {}
    e.preventDefault();
    e.stopPropagation();
    shut(d, true);
  }, true);
  // Focus that leaves an open dropdown for a control outside it shuts it (Tab
  // out to the composer). Focus going nowhere (a tap on the list's padding, a
  // confirm dialog) leaves it open: a click outside is the click listener's.
  document.addEventListener('focusout', function (e) {
    var t = e.target, to = e.relatedTarget;
    var d = t && t.closest ? t.closest(PICKER + '[open]') : null;
    if (!d || !to || d.contains(to)) return;
    shut(d, false);
  }, true);
  document.addEventListener('click', function (e) {
    var t = e.target, ds = document.querySelectorAll(PICKER + '[open]');
    for (var i = 0; i < ds.length; i++) if (!(t && t.nodeType === 1 && ds[i].contains(t))) shut(ds[i], false);
  }, true);

  // The inline confirm (chiefInlineConfirm). cfPart is confirm gr's own
  // part attr; cfClose puts its body back and forgets the held request, the
  // focus (focus) on what was tapped, else the body's first control.
  var cfN = 0;
  function cfPart(gr, attr) { return gr.querySelector('[' + attr + ']'); }
  function cfClose(gr, focus) {
    var body = cfPart(gr, CF_BODY), panel = cfPart(gr, CF_PANEL), go = cfPart(gr, CF_GO), back = gr.__cfBack;
    clearTimeout(gr.__cfT);
    gr.__cfIssue = null;
    gr.__cfBack = null;
    if (go) go.removeAttribute(CF_READY);
    if (body) body.hidden = false;
    if (panel) panel.hidden = true;
    if (!focus) return;
    var to = back && body && body.contains(back) ? back : body && body.querySelector('button, input, select');
    if (to) { try { to.focus({ preventScroll: true }); } catch (e) {} }
  }
  // arm hands every confirm body under root (root included) to htmx: drawn
  // hx-disable, so that without this script nothing in it posts. htmx not
  // loaded yet (a full load runs this first) processes it on its own start.
  function arm(root) {
    if (!root || !root.querySelectorAll) return;
    var sel = '[' + CF_BODY + '][hx-disable]', bs = [].slice.call(root.querySelectorAll(sel));
    if (root.matches && root.matches(sel)) bs.push(root);
    for (var i = 0; i < bs.length; i++) {
      bs[i].removeAttribute('hx-disable');
      if (window.htmx && window.htmx.process) { try { window.htmx.process(bs[i]); } catch (e) {} }
    }
  }
  arm(document);
  document.addEventListener('htmx:load', function (e) { arm(e.target); });
  // A form sent from a body not armed yet (a swap htmx:load did not name) is
  // stopped, its body armed, and sent again: then it is held as any other.
  document.addEventListener('submit', function (e) {
    var f = e.target, bd = f && f.closest ? f.closest('[' + CF_BODY + '][hx-disable]') : null;
    if (!bd) return;
    e.preventDefault();
    e.stopPropagation();
    if (!window.htmx) return;
    arm(bd);
    var sub = e.submitter && e.submitter.form === f ? e.submitter : undefined;
    setTimeout(function () { try { f.requestSubmit(sub); } catch (err) {} }, 0);
  }, true);
  document.addEventListener('htmx:confirm', function (ev) {
    var f = ev.target;
    if (!f || f.tagName !== 'FORM' || !f.closest) return;
    var gr = f.closest('[' + CF + ']');
    if (!gr) return;
    // Held whatever follows: a form in a confirm never posts unasked.
    ev.preventDefault();
    var body = cfPart(gr, CF_BODY), panel = cfPart(gr, CF_PANEL), d = ev.detail || {};
    if (!body || !panel || !d.issueRequest) return;
    // One step open at a time in a menu (Fresh primary, Primary model).
    var scope = gr.closest('[popover]') || gr.parentNode, others = scope ? scope.querySelectorAll('[' + CF + ']') : [];
    for (var i = 0; i < others.length; i++) if (others[i] !== gr) cfClose(others[i], false);
    var te = d.triggeringEvent;
    gr.__cfIssue = d.issueRequest;
    gr.__cfBack = (te && te.submitter) || (document.activeElement && f.contains(document.activeElement) ? document.activeElement : null);
    var pk = cfPart(gr, CF_PICKED);
    if (pk) {
      var m = f.querySelector('[name="model"]');
      var w = f.getAttribute(CF_CHOICE) || (m && m.value ? m.value.trim() : '');
      pk.textContent = w ? 'Model: ' + w : '';
      pk.hidden = !w;
    }
    var go = cfPart(gr, CF_GO), says = panel.querySelector('p');
    if (says) {
      if (!says.id) says.id = 'chief-confirm-says-' + (++cfN);
      panel.setAttribute('aria-describedby', says.id);
      if (go) go.setAttribute('aria-describedby', says.id);
    }
    // The send button opens where the pick was tapped: a double tap (or a
    // double Enter) would send at once. It takes no press until it has been
    // on screen a moment (CF_READY).
    if (go) {
      go.removeAttribute(CF_READY);
      clearTimeout(gr.__cfT);
      gr.__cfT = setTimeout(function () { go.setAttribute(CF_READY, ''); }, 500);
    }
    // Shown and focused before the body goes, so the focus never drops to
    // <body> on the way.
    panel.hidden = false;
    if (go) { try { go.focus({ preventScroll: true }); } catch (e) {} }
    body.hidden = true;
  });
  document.addEventListener('click', function (e) {
    var t = e.target;
    if (!t || !t.closest) return;
    var go = t.closest('[' + CF_GO + ']'), cancel = !go && t.closest('[' + CF_CANCEL + ']');
    var gr = (go || cancel) && (go || cancel).closest('[' + CF + ']');
    if (!gr) return;
    if (cancel) { cfClose(gr, true); return; }
    if (!go.hasAttribute(CF_READY)) return;
    var issue = gr.__cfIssue;
    cfClose(gr, false);
    if (issue) issue(true);
  });
  // Escape in a step outside any popover (the budget card) is its Cancel; in
  // a ⋯ menu it is the browser's, closing the menu (and so the step, below).
  document.addEventListener('keydown', function (ev) {
    if (ev.key !== 'Escape' || ev.defaultPrevented) return;
    var pn = ev.target && ev.target.closest ? ev.target.closest('[' + CF_PANEL + ']') : null;
    if (!pn || pn.hidden || pn.closest('[popover]')) return;
    ev.preventDefault();
    ev.stopPropagation();
    cfClose(pn.closest('[' + CF + ']'), true);
  }, true);
  // A menu (or a <details>: Continue's group) that closes, by any route,
  // closes its steps: the next open starts at the choices, and a held request
  // is never sent later.
  document.addEventListener('toggle', function (e) {
    var m = e.target;
    if (!m || !m.matches) return;
    if (m.matches('details')) { if (m.open) return; }
    else if (!m.matches('[popover]')) return;
    else { try { if (m.matches(':popover-open')) return; } catch (err) { return; } }
    var gs = m.querySelectorAll('[' + CF + ']');
    for (var i = 0; i < gs.length; i++) cfClose(gs[i], false);
  }, true);

  // words: what a row's search matches — its link's text and its title (the
  // chat's own, which the primary's "Primary" label hides), by textContent
  // and an attribute's value: never markup.
  function words(r) {
    var a = r.querySelector('[' + ROW + ']');
    if (!a) return '';
    return ((a.textContent || '') + ' ' + (a.getAttribute('title') || '')).toLowerCase();
  }
  // apply shows tab's rows by its search and its Archived toggle.
  function apply(tab) {
    var box = tab.querySelector('[' + SEARCH + ']');
    var q = box ? (box.value || '').trim().toLowerCase() : '';
    var tg = tab.querySelector('button[' + ARCH + ']');
    var expanded = !!tg && tg.getAttribute('aria-expanded') === 'true';
    var rows = tab.querySelectorAll('[' + CHIP + ']'), n = 0;
    for (var i = 0; i < rows.length; i++) {
      var r = rows[i], ok;
      if (!q) ok = !r.hasAttribute(ARCH_ROW) || expanded;
      else ok = words(r).indexOf(q) >= 0;
      r.hidden = !ok;
      if (ok) n++;
    }
    // A message match is an answer too: "No sessions match" only when neither
    // the rows nor the messages hold the words. 🔴 ONLY THE ANSWER TO THE WORDS
    // IN THE BOX COUNTS: until the message search answers them (the debounce,
    // the round trip) the last answer is another query's, so it is hidden and
    // counts for nothing, and the line waits for the answer rather than
    // flashing. Nor is the line drawn beside a failed search's own sentence.
    var mc = tab.querySelector('[' + MATCHES + ']');
    var fresh = !!mc && !!q && mc.getAttribute('data-answered') === q;
    var pending = !!mc && !!q && !fresh;
    if (mc) mc.hidden = pending;
    var failed = fresh && !!mc.querySelector('[' + STATE + '="error"]');
    if (fresh) n += mc.querySelectorAll('[' + MATCH + ']').length;
    var none = tab.querySelector('[' + NONE + ']');
    if (none) none.hidden = n > 0 || pending || failed;
  }
  // norm is a query as apply compares it.
  function norm(v) { return (v || '').trim().toLowerCase(); }
  function onSearch(e) {
    var t = e.target;
    if (!t || !t.matches || !t.matches('[' + SEARCH + ']')) return;
    var tab = t.closest(TAB);
    if (tab) apply(tab);
  }
  document.addEventListener('input', onSearch);
  // The search box's own clear (×) fires 'search', which does not bubble.
  document.addEventListener('search', onSearch, true);
  document.addEventListener('click', function (e) {
    var t = e.target;
    if (!t || !t.closest) return;
    var tab = t.closest(TAB);
    if (!tab) return;
    // A ⋯'s Rename: its row's form, in place (the menu closes itself:
    // data-menu-close). The form's Cancel puts the row back.
    var rn = t.closest('[' + REN + ']');
    if (rn) { renaming(rn.closest('[' + CHIP + ']'), true); return; }
    var rc = t.closest('[' + REN_CANCEL + ']');
    if (rc) { renaming(rc.closest('[' + CHIP + ']'), false); return; }
    var a = t.closest('button[' + ARCH + ']');
    if (a) {
      a.setAttribute('aria-expanded', a.getAttribute('aria-expanded') === 'true' ? 'false' : 'true');
      apply(tab);
      return;
    }
    if (t.closest('[' + ROW + '], [' + MATCH + ']')) {
      var d = t.closest(PICKER);
      if (d) shut(d, false);
    }
  });
  // The message search: the words each request asks for, and — when its answer
  // lands — that the answer is theirs; the none line follows it.
  function matchesOf(el) { var tab = el && el.closest && el.closest(TAB); return tab ? tab.querySelector('[' + MATCHES + ']') : null; }
  document.addEventListener('htmx:beforeRequest', function (e) {
    var el = e.target;
    if (!el || !el.matches || !el.matches('[' + SEARCH + ']')) return;
    var mc = matchesOf(el);
    if (mc) mc.setAttribute('data-asked', norm(el.value));
  });
  function answered(mc, clear) {
    if (clear) mc.textContent = '';
    mc.setAttribute('data-answered', mc.getAttribute('data-asked') || '');
    var tab = mc.closest(TAB);
    if (tab) apply(tab);
  }
  document.addEventListener('htmx:afterSwap', function (e) {
    var t = e.target;
    if (!t || !t.matches || !t.matches('[' + MATCHES + ']')) return;
    answered(t, false);
  });
  // A request that got no answer at all (the network): nothing to show for it.
  function noAnswer(e) {
    var el = e.target;
    if (!el || !el.matches || !el.matches('[' + SEARCH + ']')) return;
    var mc = matchesOf(el);
    if (mc) answered(mc, true);
  }
  document.addEventListener('htmx:sendError', noAnswer);
  document.addEventListener('htmx:responseError', noAnswer);
  // reopen: a ⋯ action's answer has landed; its dropdown opens again. evt: the
  // settle that brought it, when one did — only a settle whose target holds the
  // dropdown is the answer (a transcript refresh settling meanwhile is not, and
  // must not spend the record on the dropdown about to be replaced).
  function reopen(evt) {
    var s = ss(), raw = null;
    if (s) { try { raw = s.getItem(KEY); } catch (e) {} }
    if (!raw) return;
    var v = null;
    try { v = JSON.parse(raw); } catch (e) {}
    if (!v || !(Date.now() - v.t < 15000)) { clearReopen(); return; }
    var d = v.id && document.getElementById(v.id);
    if (!d || !d.matches(PICKER)) return;
    var t = evt && evt.target;
    if (t && t !== document && t !== document.body && !(t.contains && t.contains(d))) return;
    clearReopen();
    d.open = true;
    var s = trigger(d);
    if (s) s.setAttribute('aria-expanded', 'true');
    // The action's menu item went with the swap, and the focus with it: give
    // it to the trigger, so the keys (Escape, Tab) are the dropdown's again.
    if (s) { try { s.focus({ preventScroll: true }); } catch (e) {} }
  }
  document.addEventListener('htmx:beforeRequest', function (e) {
    var el = e.target;
    if (!el || !el.closest || !el.closest('[' + MENU + '], form[' + REN_FORM + ']')) return;
    // Continue's answer is a NEW chat: nothing to reopen the list for.
    if (el.closest('[' + CONT + ']')) return;
    var d = el.closest(PICKER);
    var s = ss();
    if (!d || !s) return;
    try { s.setItem(KEY, JSON.stringify({ id: d.id, t: Date.now() })); } catch (err) {}
  });
  document.addEventListener('htmx:responseError', clearReopen);
  document.addEventListener('htmx:sendError', clearReopen);
  // A swapped-in dropdown is opened once the swap has settled (afterSettle,
  // whose target says which swap it was), so a transcript refresh settling
  // meanwhile cannot spend the record; a full load, DOMContentLoaded. (htmx's
  // settle itself restores only class, style, width and height, never open.)
  document.addEventListener('htmx:afterSettle', reopen);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', function () { reopen(); });
})();
`))
}

// chiefPageStrip is the chief PAGE's bar: a row of its own under the header,
// in the chat column's width — the sessions dropdown, its trigger naming the
// chat on screen (chiefCurrentChat). Nothing off a chief's chat.
func chiefPageStrip(v AgentDetailView) g.Node {
	if v.ChiefChat == nil || v.Surface != ChatSurfacePage {
		return nil
	}
	return Div(
		g.Attr("data-chief-strip-row", ""),
		Class("flex-none border-b border-line bg-bg lg:pl-72"),
		Div(Class(chatColumnMaxW()), chiefCurrentChat(v)),
	)
}

// ChiefContinuePath is the continue route of side chat sid: POST runtime +
// model continues it in a new session (internal/api chief_continue.go).
func ChiefContinuePath(agentID, sid int64) string {
	return agentSessionsPath(agentID) + "/" + strconv.FormatInt(sid, 10) + "/continue"
}

// chiefContinueAttr marks the Continue picker; chiefContinueFormAttr each of
// its forms, valued with the runtime it continues on.
const (
	chiefContinueAttr     = "data-chief-continue"
	chiefContinueFormAttr = "data-chief-continue-form"
)

// ContinueConfirm is the Continue action's confirmation.
const ContinueConfirm = "Continue this chat in a new session? This chat writes a handover for it, the new session " +
	"starts from that handover, and this chat is then archived (Unarchive brings it back)."

// chiefContinuePicker is "Continue in a new session" for the side chat b is
// on, in its row's ⋯ menu on surface: a collapsed group (a native <details>,
// so it opens without script) holding a runtime + model form per runtime the
// deployment offers (b.Runtimes; the Claude Code one offering b.NewChatModels,
// the "+" menu's), each posting to the chat's continue route. Nothing where no
// runtime is offered. (It was a button of the sessions list's own; the lean
// list moved it into the open chat's ⋯.)
//
// PENDING AND FAILED ARE VISIBLE: the form's controls are disabled while its
// request is in flight (hx-disabled-elt); the answer is the NEW chat — the page
// moved to it (HX-Redirect), or the panel body on it — drawn "working…" while
// the old chat writes its handover; a refusal (409 while one is already
// running, 400 for a model the server refuses) is toasted by the
// htmx:responseError handler; and a handover that failed says so in the new
// chat's first turn.
func chiefContinuePicker(b *ChiefChatBar, surface ChatSurface) g.Node {
	return chiefContinueGroup(b, b.Runtimes, b.NewChatModels, surface)
}

// chiefContinueGroup is chiefContinuePicker on runtimes and claudeModels (the
// budget card's: Claude Code alone, spendCapCard).
func chiefContinueGroup(b *ChiefChatBar, runtimes []SessionRuntimeView, claudeModels []string, surface ChatSurface) g.Node {
	forms := runtimeModelForms(runtimes, claudeModels, surface, ChiefContinuePath(b.AgentID, b.SessionID), chiefContinueFormAttr, "Continue")
	if len(forms) == 0 {
		return nil
	}
	return g.El("details",
		g.Attr(chiefContinueAttr, ""),
		Class("group w-full"),
		g.El("summary",
			Class("press inline-flex min-h-[44px] cursor-pointer list-none items-center gap-1 whitespace-nowrap rounded-lg bg-s1 px-2.5 py-1 text-xs font-medium text-fg2 ring-1 ring-inset ring-line transition hover:bg-s2 hover:text-fg [&::-webkit-details-marker]:hidden"),
			g.Text("Continue in a new session"),
		),
		Div(
			Class("mt-2 rounded-lg bg-s1 p-2 ring-1 ring-inset ring-line"),
			chiefInlineConfirm(ContinueConfirm, ChiefContinueGo, true, nil,
				Div(Class("flex flex-col gap-2"),
					P(Class("text-xs text-muted"), g.Text("A new side chat on the model you pick starts from this chat's handover; this chat is then archived.")),
					g.Group(forms),
				)),
		),
	)
}

// chiefContextSlotAttr marks the context chip's slot (chiefContextSlot,
// chief_header_info.go), valued with its chat's id.
const chiefContextSlotAttr = "data-chief-context-slot"

// chiefChatRowExtras is what a chief chat's switcher row adds after its title:
// the primary badge (sessionDefaultBadge) and the unread dot.
func chiefChatRowExtras(sess SessionView) g.Node {
	return g.Group{
		sessionDefaultBadge(sess),
		g.If(sess.Unread, Span(
			g.Attr(chiefUnreadAttr, ""),
			g.Attr("role", "img"),
			g.Attr("aria-label", "Unread reply"),
			Class("h-2 w-2 shrink-0 rounded-full bg-accent"),
		)),
	}
}

// chiefArchivedLabel is the heading over the archived chats in a list.
const chiefArchivedLabel = "Archived"
