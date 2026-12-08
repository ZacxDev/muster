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
//	[ Search sessions…                     ]
//	(All) (Unread) (Archived) (qwen3-coder) …  filter chips, one pressed
//	[+ New session]
//	[Continue in a new session ›]   (on a side chat, where runtimes are offered)
//	★ Primary                                 ⋯
//	side chats, most recent first…  ● sonnet  ⋯
//	Archived (n) ›   (expands inline)
//	MATCHES IN MESSAGES   (while a search finds words in a chat's messages)
//	  a chat's title / "…the words around the match…"
//	No sessions match     (only while the filters hide every row)
//
// The trigger names the chat on screen: ★ "Primary" on the primary, else its
// title ("New chat" until its first line titles it), and its model tag; and it
// counts the OTHER chats with an unread reply (chiefUnreadElsewhere). Escape
// and a click outside close the list (chiefSessionsScript), Escape putting the
// focus back on the trigger, whose aria-expanded follows the <details>.
//
// The order is agents.SwitcherOrder's (the server's chiefChatViews hands the
// sessions over in it); the renderer only places them. A tap on a row switches
// to its chat and shuts the list; the row of the chat on screen is
// aria-current="true". Each row's actions are in its ⋯ menu (a popover,
// floatingMenuScript): Fresh primary (with its confirm) on the primary; Make
// primary and Archive on a side chat; Unarchive on an archived one — and after
// one of them the list is open again, so the next action is one tap away. A
// member in a team's shared room (ChiefChatBar.SharedRoom) gets the rows to
// switch with, and nothing else.
//
// 🔴 THE SEARCH IS TWO SEARCHES, AND THE CHIPS ARE THE BROWSER'S. The rows
// are filtered INSTANTLY in the browser, on the rows the page drew: a row's
// words — its title, "Primary", its model — by textContent, never by markup,
// archived chats too. The words in the chats' MESSAGES are the server's
// (GET /ui/chief/threads/search, agents.PGStore.SearchSessions: text messages
// only, the chief's own chats, a signed-in session only) — on the viewer's
// OWN chief only (ChiefChatBar.MessageSearch: the route searches that one; a
// team's chief's tab filters titles only) — asked 300ms after the
// typing stops and drawn under the rows as "Matches in messages": each chat
// whose messages hold the words, with the words around the match
// (RenderChiefMessageMatches). A chat whose TITLE matches is already among the
// rows above, so it is listed there only when its messages match too. The
// chips are All, Unread, Archived (where there is one) and one per OpenRouter
// model a chat was opened on (a Claude model gets none); they narrow the rows,
// not the message matches (a search through every chat's messages).
//
// 🔴 ONE LIST OF THE CHIEF'S CHATS, ON BOTH SURFACES (an operator decision:
// the chief panel's own thread list, a second list with its own search, "New
// session" picker and "Continue", was folded into this list). Its message search
// is the one above; "+ New session" offers the runtimes and models its picker
// did; "Continue in a new session" is here for the side chat on screen; "Make
// primary" is each row's ⋯; and a list read that failed says so here.
// 🔴 THEY APPLY TO EVERY ROW ALIKE, THE CHAT ON SCREEN'S INCLUDED: the bar over
// the transcript names that chat whatever the filters hide, so a filter that
// made an exception for it would only make the list disagree with its own
// chips.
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
// How much context the chat uses is in the header's ⋯ menu, and only when it
// is high (chiefMemorySlot); the header carries no chip.
//
// 🔴 THE SAME ROUTES ON BOTH SURFACES, ANSWERED THE WAY EACH SURFACE NEEDS:
// on the page an action's answer is HX-Redirect to the chat it leaves you on;
// in the panel it is the panel body re-rendered on that chat (?surface=
// chief-panel), so the operator never leaves the grid.

// ChiefChatBar is the chief chat a page or panel is on: set on a chief's chat
// only. (Named for the bar it used to draw; it now feeds the sessions dropdown, the
// bar naming the chat on screen, the header's memory line and the panel's
// Continue picker.)
type ChiefChatBar struct {
	AgentID   int64
	AgentName string
	SessionID int64
	// Primary: this chat is the chief's primary (its default session).
	Primary bool
	// Archived: this chat is archived (an old primary, or a side chat put away).
	Archived bool
	// SharedRoom: the viewer is a member on a TEAM's chief, which has ONE
	// shared conversation (internal/api memberOnTeamAgent). The server refuses
	// a member every chat-making and chat-managing route on it (New side chat,
	// Fresh primary, Make primary, Archive, Unarchive: internal/api
	// teamAgentRoutes), so the chief PAGE's sessions dropdown draws none of them:
	// no "+", no ⋯; the rows switch, and that is all. (The chief PANEL never opens a
	// team's chief: it is the viewer's own, chiefAgent.)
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
	// Runtimes are the runtimes a session may be started on (internal/api
	// pickerRuntimes, the gate NewChatModels and OpenRouter come from too):
	// "Continue in a new session"'s forms (chiefContinuePicker), one per
	// runtime, the Claude Code one offering NewChatModels. None: no Continue.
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
	chiefArchiveAttr      = "data-chief-archive"
	chiefUnarchiveAttr    = "data-chief-unarchive"
	chiefUnreadAttr       = "data-chief-unread"
	// chiefNewChatMenuAttr marks the "+" menu; chiefNewChatModelAttr each of its
	// entries, valued with the model it opens a chat on ("" for Default).
	chiefNewChatMenuAttr  = "data-chief-new-chat-menu"
	chiefNewChatModelAttr = "data-chief-new-chat-model"
	// chiefNewChatOpenRouterAttr marks the "+" menu's OpenRouter form.
	chiefNewChatOpenRouterAttr = "data-chief-new-chat-openrouter"
	// chiefChipModelAttr marks a chip's model tag, valued with the model.
	chiefChipModelAttr = "data-chief-chip-model"
	chiefContextID     = "chief-context"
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

// ChiefArchivePath is the archive (archived true) or unarchive route of chat sid.
func ChiefArchivePath(agentID, sid int64, archived bool) string {
	verb := "/unarchive"
	if archived {
		verb = "/archive"
	}
	return agentSessionsPath(agentID) + "/" + strconv.FormatInt(sid, 10) + verb
}

// ChiefCurrentParam names the chat the operator is ON when a chip's action
// (archive, unarchive, make primary) acts on another one: the answer leaves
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

// ChiefContextPath is the ⋯ menu's memory line's partial for chat sid of agent
// name (chiefMemorySlot).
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
	// chiefSessionsSearchAttr marks the dropdown's search box; chiefSessionsFilterAttr
	// each filter chip, valued with its filter ("all", "unread", "archived",
	// "model:<model>"); chiefSessionsNoneAttr the line shown when they hide
	// every row.
	chiefSessionsSearchAttr = "data-chief-sessions-search"
	chiefSessionsFilterAttr = "data-chief-filter"
	chiefSessionsNoneAttr   = "data-chief-sessions-none"
	// chiefArchivedToggleRowAttr marks the "Archived (n)" toggle's row (hidden
	// while a search or a chip lists the archived chats among the others).
	chiefArchivedToggleRowAttr = "data-chief-archived-row"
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

// ChiefSessionsNoMatch is the list's line when the search and chips hide every
// row.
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
// title, and its model tag — then the count of the other chats with an unread
// reply and a chevron; its body is every chat (chiefSessionsPanel). Nothing off
// a chief's chat.
//
// 🔴 THE BAR IS ITS FINAL HEIGHT FROM ITS OPENING TAG (h-11), AND THE OPEN LIST
// IS OUT OF THE FLOW: absolute under the trigger, over the transcript, at most
// 70dvh (never more than the screen under the bar) with a scroll of its own —
// so nothing under the bar moves when it opens or a filter narrows the rows. In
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
	for i := range v.Sessions {
		if v.Sessions[i].Active {
			current = &v.Sessions[i]
		}
	}
	label, primary, curID := chiefSessionsFallbackLabel, false, ""
	var model g.Node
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
		model = chiefChipModelTag(*current)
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
			Class("group/sessions min-w-0 max-w-full"),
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
				Span(Class("min-w-0 truncate"), g.Text(label)),
				model,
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
	)
}

// chiefSessionsPanel is the sessions dropdown's body on surface, in the
// dropdown pickerID: name is the chief's agent name, sessions its chats in
// agents.SwitcherOrder (primary, side chats by activity, archived), b the chat
// the view is on.
func chiefSessionsPanel(b *ChiefChatBar, name string, sessions []SessionView, surface ChatSurface, pickerID string) g.Node {
	kind, _ := chiefChatKind(*b)
	var rows, archived []g.Node
	var archivedIDs, models []string
	seen := map[string]bool{}
	anyArchived := false
	for i := range sessions {
		sess := sessions[i]
		// 🔴 OPENROUTER MODELS ONLY (the operator's option: "a per-model chip
		// when you have OpenRouter sessions"): a chat on a Claude model gets no
		// chip. agents.SessionOnOpenRouter is the one predicate for it.
		if agents.SessionOnOpenRouter(sess.Model) && !seen[sess.Model] {
			seen[sess.Model] = true
			models = append(models, sess.Model)
		}
		if sess.Archived {
			anyArchived = true
		}
		// The chat on screen is never hidden behind "Archived (n)", archived or
		// not (chiefChatViews lists an open archived chat with the side ones).
		if sess.Archived && !sess.Active {
			archived = append(archived, chiefChip(name, b, sess, surface, true))
			archivedIDs = append(archivedIDs, chiefChipID(surface, sess.ID))
			continue
		}
		rows = append(rows, chiefChip(name, b, sess, surface, false))
	}
	if len(archived) > 0 {
		rows = append(rows, Li(
			g.Attr(chiefArchivedToggleRowAttr, ""),
			Class("flex items-center pt-1"),
			Button(
				Type("button"),
				g.Attr(chiefArchivedAttr, ""),
				g.Attr("aria-expanded", "false"),
				// The rows it shows and hides.
				g.Attr("aria-controls", strings.Join(archivedIDs, " ")),
				Class("group press inline-flex min-h-[44px] items-center gap-1 whitespace-nowrap rounded-lg px-3 text-xs font-semibold uppercase tracking-wide text-muted transition hover:bg-s2 hover:text-fg aria-expanded:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
				g.Text(chiefArchivedChipText(len(archived))),
				g.Raw(`<svg class="h-3.5 w-3.5 shrink-0 transition group-aria-expanded:rotate-90" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 18l6-6-6-6"/></svg>`),
			),
		))
		rows = append(rows, archived...)
	}
	// The chips: All (pressed as drawn), Unread, Archived where there is an
	// archived chat, and one per OpenRouter model a chat was opened on, in the
	// order the chats first name them.
	chip := func(value, label, title string, pressed bool) g.Node {
		p := "false"
		if pressed {
			p = "true"
		}
		return Button(
			Type("button"),
			g.Attr(chiefSessionsFilterAttr, value),
			g.Attr("aria-pressed", p),
			g.If(title != "", g.Attr("title", title)),
			Class("press inline-flex min-h-[36px] max-w-[10rem] shrink-0 items-center truncate rounded-full px-3 text-xs font-medium text-fg2 ring-1 ring-inset ring-line transition hover:bg-s2 hover:text-fg aria-pressed:bg-accent/15 aria-pressed:text-fg aria-pressed:ring-accent/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
			g.Text(label),
		)
	}
	chips := []g.Node{chip("all", "All", "", true), chip("unread", "Unread", "", false)}
	if anyArchived {
		chips = append(chips, chip("archived", chiefArchivedLabel, "", false))
	}
	for _, m := range models {
		chips = append(chips, chip("model:"+m, chipModelText(m), "Model: "+strings.TrimPrefix(m, OpenRouterModelPrefix), false))
	}
	searchID := pickerID + "-search"
	listID := pickerID + "-sessions"
	matchesID := pickerID + "-messages"
	return Div(
		g.Attr(chiefChatsAttr, ""),
		g.Attr(chiefChatKindAttr, kind),
		Class("flex flex-col"),
		// 🔴 PINNED OVER THE ROWS (sticky in the dropdown's own scroll), so a long
		// list scrolls under the search and the chips instead of taking them
		// away.
		Div(
			Class("sticky top-0 z-10 flex flex-col gap-2 border-b border-line bg-s1 px-3 py-2"),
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
				Class("min-h-[40px] w-full rounded-lg border-0 bg-bg px-3 py-2 text-sm text-fg ring-1 ring-inset ring-edge placeholder:text-muted focus:outline-none focus:ring-2 focus:ring-focus"),
			),
			Div(
				g.Attr("role", "group"),
				g.Attr("aria-label", "Show sessions"),
				Class("flex flex-wrap gap-1.5"),
				g.Group(chips),
			),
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
			// "Continue in a new session", for the side chat on screen.
			g.If(!b.SharedRoom && kind == ChiefChatKindSide, chiefContinuePicker(b, surface)),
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

// chiefChip is one chat's row in the sessions dropdown: a tap switches to it (a boosted
// link on the page, an hx-get of the panel body in the panel), current when it
// is the chat on screen, with the ★ on the primary, its model tag and the
// unread dot — and, unless the viewer is in a team's shared room, its ⋯ menu
// BESIDE the link, never inside it: a form in a link is not valid HTML, and a
// tap meant to open the chat must not archive it. hidden: an archived chat's
// row, behind "Archived (n)".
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
	cls := "press flex min-h-[44px] min-w-0 flex-1 items-center gap-1.5 rounded-lg pl-3 text-left text-sm transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus "
	if b.SharedRoom {
		cls += "pr-3 "
	} else {
		cls += "pr-1 "
	}
	if sess.Active {
		cls += "font-semibold text-fg"
	} else {
		cls += "text-fg2 hover:text-fg"
	}
	inner := g.Group{
		g.If(kind == ChiefChatKindPrimary, Span(g.Attr(sessionDefaultAttr, ""), g.Attr("aria-hidden", "true"), Class("shrink-0 text-accent"), g.Text("★"))),
		Span(Class("min-w-0 truncate"), g.Text(label)),
		chiefChipModelTag(sess),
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
		g.If(!b.SharedRoom, chiefChipMenu(b, sess, kind, label, surface)),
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

// chiefChipMenu is a chip's ⋯ menu: Fresh primary (with its confirm) on the
// primary; Make primary (where the deployment offers it) and Archive on a side
// chat; Unarchive on an archived one. Every action names the chat on screen
// (ChiefCurrentParam), so acting on another chat leaves the operator where they
// are. A popover in the top layer, placed by floatingMenuScript, so the dropdown's
// scroller never clips it; Escape and a tap outside close it (the browser's).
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
	action := func(path, attr, label, confirm string) g.Node {
		return Form(
			chiefChatPost(surface, withCurrent(onSurface(surface, path), b.SessionID)),
			g.If(confirm != "", hx("hx-confirm", confirm)),
			Class("contents"),
			Button(Type("submit"), g.Attr(attr, ""), g.Attr("role", "menuitem"),
				Class("press flex min-h-[44px] w-full items-center rounded-lg px-3 text-left text-sm font-medium text-fg transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
				g.Text(label)),
		)
	}
	var items []g.Node
	switch kind {
	case ChiefChatKindPrimary:
		items = append(items, action(ChiefFreshPrimaryPath(b.AgentID), chiefFreshPrimaryAttr, "Fresh primary", FreshPrimaryConfirm))
	case ChiefChatKindArchived:
		items = append(items, action(ChiefArchivePath(b.AgentID, sess.ID, false), chiefUnarchiveAttr, "Unarchive", ""))
	default:
		if sess.DefaultPath != "" {
			items = append(items, action(sess.DefaultPath, chiefMakePrimaryAttr, "Make primary", ""))
		}
		items = append(items, action(ChiefArchivePath(b.AgentID, sess.ID, true), chiefArchiveAttr, "Archive", ""))
	}
	return g.Group{
		Button(
			Type("button"),
			g.Attr("popovertarget", id),
			g.Attr("aria-haspopup", "menu"),
			g.Attr("aria-expanded", "false"),
			g.Attr("aria-label", name),
			g.Attr("title", name),
			Class("press inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-full text-fg2 transition hover:bg-s2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
			g.Raw(`<svg class="h-4 w-4" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.75"/><circle cx="12" cy="12" r="1.75"/><circle cx="19" cy="12" r="1.75"/></svg>`),
		),
		chiefPopoverMenu(id, chiefChatMenuAttr, name, items),
	}
}

// chiefPopoverMenu is the sessions dropdown's popover menu (a chip's ⋯, the "+" menu): in
// the top layer, placed beside its popovertarget by floatingMenuScript, closed
// by Escape and a tap outside (the browser's). attr marks it.
func chiefPopoverMenu(id, attr, name string, items []g.Node) g.Node {
	return chiefPopoverMenuWidth(id, attr, name, "w-48", items)
}

// chiefPopoverMenuWidth is chiefPopoverMenu at width class width (the "+"
// menu with its OpenRouter search is wider).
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

// chiefChipModelTag is a chip's model tag ("sonnet"): the model a side chat was
// opened on from the "+" menu, fixed for its life. Nothing for a chat on the
// chief's own model (Model "", the "+" menu's Default and every chat made
// before the menu). Compact, so it barely widens the chip.
func chiefChipModelTag(sess SessionView) g.Node {
	if sess.Model == "" {
		return nil
	}
	return Span(
		g.Attr(chiefChipModelAttr, sess.Model),
		g.Attr("title", "Model: "+strings.TrimPrefix(sess.Model, OpenRouterModelPrefix)),
		Class("max-w-[5.5rem] shrink-0 truncate rounded px-1 text-[10px] font-medium leading-4 text-muted ring-1 ring-inset ring-line"),
		g.Text(chipModelText(sess.Model)),
	)
}

// chipModelText is a chip's model tag text: an OpenRouter model's own name,
// the catalogue id's last part ("openrouter/deepseek/deepseek-v4.1-flash" →
// "deepseek-v4.1-flash"), so the narrow tag shows the model rather than the
// route prefix; any other model as it is.
func chipModelText(model string) string {
	if rest, ok := strings.CutPrefix(model, OpenRouterModelPrefix); ok && rest != "" {
		return rest[strings.LastIndex(rest, "/")+1:]
	}
	return model
}

// ChiefNewSessionLabel is the sessions dropdown's new-chat control's words (and name).
const ChiefNewSessionLabel = "New session"

// chiefNewChatChip is the sessions dropdown's "+ New session": a new side chat (or the newest one,
// reused while it is still empty and on the same model: internal/api
// openSideChat). Its answer moves the view to that chat, with the cursor in its
// message box (the route's answer asks for it: ComposerFocusParam).
//
// 🔴 WHERE A MODEL MAY BE PICKED (b.NewChatModels), "+" OPENS A SMALL MENU, NOT
// A MODAL (the operator's ask: chief side chats on different models, picked
// when the chat is made): Default (the chief's own model, what "+" opened
// before) and each model, each entry posting it as the route's model. A chat's
// model is fixed once it is made. Elsewhere "+" opens a chat at once, as
// before.
func chiefNewChatChip(b *ChiefChatBar, surface ChatSurface) g.Node {
	post := chiefChatPost(surface, onSurface(surface, ChiefSideChatPath(b.AgentID)))
	cls := "press flex min-h-[44px] w-full items-center gap-2 rounded-lg bg-s1 px-3 text-left text-sm font-medium text-fg ring-1 ring-inset ring-line transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
	// The name is the visible words, "New session".
	plus := g.Group{
		Span(g.Attr("aria-hidden", "true"), Class("text-lg leading-none text-accent"), g.Text("+")),
		Span(g.Text(ChiefNewSessionLabel)),
	}
	if len(b.NewChatModels) == 0 && !b.OpenRouter {
		return Form(
			post,
			Class("contents"),
			Button(
				Type("submit"),
				g.Attr(chiefSideChatAttr, ""),
				g.Attr("title", ChiefNewSessionLabel),
				Class(cls),
				plus,
			),
		)
	}
	id := "chief-new-chat-menu"
	if surface == ChatSurfaceChiefPanel {
		id = "chief-panel-new-chat-menu"
	}
	entry := func(model, label string) g.Node {
		return Form(
			post,
			Class("contents"),
			g.If(model != "", Input(Type("hidden"), Name("model"), Value(model))),
			Button(Type("submit"), g.Attr(chiefNewChatModelAttr, model), g.Attr("role", "menuitem"),
				Class("press flex min-h-[44px] w-full items-center rounded-lg px-3 text-left text-sm font-medium text-fg transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
				g.Text(label)),
		)
	}
	items := []g.Node{entry("", "Default")}
	for _, m := range b.NewChatModels {
		items = append(items, entry(m, chiefModelLabel(m)))
	}
	menu := chiefPopoverMenu(id, chiefNewChatMenuAttr, "New side chat on", items)
	if b.OpenRouter {
		// Any OpenRouter model: a search field and Start, posting the opencode
		// runtime and the picked model to the same route.
		items = append(items,
			Div(Class("my-1 border-t border-line")),
			Form(
				post,
				g.Attr(chiefNewChatOpenRouterAttr, ""),
				Class("flex flex-col gap-1.5 px-1 pb-1"),
				Input(Type("hidden"), Name("runtime"), Value(OpenRouterRuntime)),
				Span(Class("px-1 text-xs font-semibold text-fg2"), g.Text("OpenRouter model")),
				openRouterModelField(id+"-or"),
				Button(Type("submit"),
					Class("press min-h-[40px] rounded-lg bg-accent px-3 text-xs font-semibold text-on-accent transition hover:bg-accent/90 disabled:opacity-60"),
					g.Text("Start")),
			),
		)
		menu = chiefPopoverMenuWidth(id, chiefNewChatMenuAttr, "New side chat on", "w-80", items)
	}
	return g.Group{
		Button(
			Type("button"),
			g.Attr(chiefSideChatAttr, ""),
			g.Attr("popovertarget", id),
			g.Attr("aria-haspopup", "menu"),
			g.Attr("aria-expanded", "false"),
			g.Attr("title", ChiefNewSessionLabel),
			Class(cls),
			plus,
		),
		menu,
	}
}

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
//   - THE SEARCH AND THE CHIPS FILTER THE ROWS (see the file's header): a row
//     is shown when its words hold the search (its link's textContent and its
//     title attribute, in lower case) and it passes the pressed chip. With no
//     search and All pressed the archived rows are behind "Archived (n)" as
//     before; with either they are listed with the others and the toggle's row
//     is hidden. When nothing is left, "No sessions match".
//
//   - A chip is a toggle (aria-pressed), one pressed at a time: pressing the
//     pressed one (other than All) goes back to All.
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
//   - "Archived (n)" toggles its chats' rows inline (aria-expanded).
//
//   - A ⋯ ACTION'S ANSWER OPENS THE DROPDOWN AGAIN, THE FOCUS ON ITS TRIGGER:
//     the action's request records the dropdown (chiefSessionsReopenKey,
//     sessionStorage, with the time), and the page or panel body that answers
//     opens it. A record
//     older than 15s, or one whose request failed, is dropped, so a later load
//     never opens it unasked.
func chiefSessionsScript() g.Node {
	return Script(g.Raw(`
(function () {
  var TAB = '[` + chiefChatsAttr + `]', PICKER = 'details[` + chiefSessionsPickerAttr + `]', TRIGGER = '` + chiefSessionsTriggerAttr + `';
  var ROW = '` + chiefChatRowAttr + `', CHIP = '` + chiefChipAttr + `', KIND = '` + chiefChipKindAttr + `';
  var MENU = '` + chiefChatMenuAttr + `', UNREAD = '` + chiefUnreadAttr + `', MODEL = '` + chiefChipModelAttr + `';
  var ARCH = '` + chiefArchivedAttr + `', ARCH_ROW = '` + chiefArchivedChipAttr + `', ARCH_LI = '` + chiefArchivedToggleRowAttr + `';
  var SEARCH = '` + chiefSessionsSearchAttr + `', FILTER = '` + chiefSessionsFilterAttr + `', NONE = '` + chiefSessionsNoneAttr + `';
  var KEY = '` + chiefSessionsReopenKey + `', LIST = '` + chiefSessionsListAttr + `';
  var MATCH = '` + chiefMessageMatchAttr + `', MATCHES = '` + chiefMessageMatchesAttr + `', STATE = '` + chiefMessageMatchesStateAttr + `';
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

  // words: what a row's search matches — its link's text and its title (the
  // chat's own, which the primary's "Primary" label hides), by textContent
  // and an attribute's value: never markup.
  function words(r) {
    var a = r.querySelector('[' + ROW + ']');
    if (!a) return '';
    return ((a.textContent || '') + ' ' + (a.getAttribute('title') || '')).toLowerCase();
  }
  function passes(r, f) {
    if (f === 'unread') return !!r.querySelector('[' + UNREAD + ']');
    if (f === 'archived') return r.getAttribute(KIND) === 'archived';
    if (f.indexOf('model:') === 0) {
      var tag = r.querySelector('[' + MODEL + ']');
      return !!tag && tag.getAttribute(MODEL) === f.slice(6);
    }
    return true;
  }
  // apply shows tab's rows by its search and its pressed chip.
  function apply(tab) {
    var box = tab.querySelector('[' + SEARCH + ']');
    var q = box ? (box.value || '').trim().toLowerCase() : '';
    var on = tab.querySelector('[' + FILTER + '][aria-pressed="true"]');
    var f = on ? on.getAttribute(FILTER) : 'all';
    var plain = !q && f === 'all';
    var tg = tab.querySelector('button[' + ARCH + ']');
    var expanded = !!tg && tg.getAttribute('aria-expanded') === 'true';
    var rows = tab.querySelectorAll('[' + CHIP + ']'), n = 0;
    for (var i = 0; i < rows.length; i++) {
      var r = rows[i], ok;
      if (plain) ok = !r.hasAttribute(ARCH_ROW) || expanded;
      else ok = (!q || words(r).indexOf(q) >= 0) && passes(r, f);
      r.hidden = !ok;
      if (ok) n++;
    }
    var li = tab.querySelector('[' + ARCH_LI + ']');
    if (li) li.hidden = !plain;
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
    var chip = t.closest('[' + FILTER + ']');
    if (chip) {
      var all = tab.querySelector('[' + FILTER + '="all"]');
      var pick = chip.getAttribute('aria-pressed') === 'true' && chip !== all ? all : chip;
      var cs = tab.querySelectorAll('[' + FILTER + ']');
      for (var i = 0; i < cs.length; i++) cs[i].setAttribute('aria-pressed', cs[i] === pick ? 'true' : 'false');
      apply(tab);
      return;
    }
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
    if (!el || !el.closest || !el.closest('[' + MENU + ']')) return;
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
		Div(Class(contentMaxW()), chiefCurrentChat(v)),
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
// on, in the sessions dropdown on surface: a collapsed group (a native <details>,
// so it opens without script) holding a runtime + model form per runtime the
// deployment offers (b.Runtimes; the Claude Code one offering b.NewChatModels,
// the "+" menu's), each posting to the chat's continue route. Nothing where no
// runtime is offered. (It was under the chief panel's thread list, the panel
// only; the list was folded into the sessions dropdown, so the page has it too.)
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
	forms := runtimeModelForms(runtimes, claudeModels, surface, ChiefContinuePath(b.AgentID, b.SessionID), chiefContinueFormAttr, "Continue",
		hx("hx-confirm", ContinueConfirm))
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
			Class("mt-2 flex flex-col gap-2 rounded-lg bg-s1 p-2 ring-1 ring-inset ring-line"),
			P(Class("text-xs text-muted"), g.Text("A new side chat on the model you pick starts from this chat's handover; this chat is then archived.")),
			g.Group(forms),
		),
	)
}

// THE CHIEF'S MEMORY IN THE ⋯ MENU, ONLY WHEN IT IS HIGH (operator decision,
// #871). The header used to carry a raw token-count chip ("45k") under
// the chief's title, always. It is gone from the header and from the panel's
// title bar; the chief page's ⋯ menu says "Memory used: 362k" in plain words
// — and only while the chat's latest turn sent more than ChiefMemoryShowAbove
// tokens, the point where a fresh chat is worth thinking about.
//
// The menu holds an empty slot (chiefMemorySlot) that loads its line
// (RenderChiefMemoryLine, internal/api handleChiefChatContext) on load and
// again whenever a turn of the chief starts or ends or a reply is stored, so
// the line follows the turn that just ended without a reload. innerHTML into
// the slot: the slot keeps its triggers.

// ChiefMemoryShowAbove is the context, in tokens, past which the ⋯ menu says
// how much of it the chief's chat uses. At or below it, nothing.
const ChiefMemoryShowAbove int64 = 350_000

// ChiefMemoryAttr marks the menu's memory line.
const ChiefMemoryAttr = "data-chief-memory"

// chiefMemorySlot is the ⋯ menu's slot for chat sid's memory line. peer: the
// slot is the menu's only extra item, so the divider under the extras hides
// while it is empty (agentActionsMenuWith's peer-empty:hidden).
func chiefMemorySlot(name string, sid int64, peer bool) g.Node {
	quoted := strconv.Quote(name)
	cls := "block empty:hidden"
	if peer {
		cls += " peer"
	}
	return Div(
		ID(chiefContextID),
		Class(cls),
		hx("hx-get", ChiefContextPath(name, sid)),
		hx("hx-trigger", "load, sse:chat.turn[JSON.parse(detail.data).id==="+quoted+"] from:body, "+
			"sse:chat.reply[JSON.parse(detail.data).id==="+quoted+"] from:body"),
		// 🔴 ITS OWN TARGET, SPELLED: an inherited hx-target would put the line's
		// answer over whatever declared it.
		hx("hx-target", "this"),
		hx("hx-swap", "innerHTML"),
	)
}

// RenderChiefMemoryLine writes the ⋯ menu's memory line for a chat whose
// latest turn sent tokens of context — nothing at or below
// ChiefMemoryShowAbove.
func RenderChiefMemoryLine(w io.Writer, tokens int64) error {
	if tokens <= ChiefMemoryShowAbove {
		return nil
	}
	return P(
		g.Attr(ChiefMemoryAttr, strconv.FormatInt(tokens, 10)),
		Class("px-3 py-2 text-xs text-fg2"),
		g.Text("Memory used: "+chiefMemoryWords(tokens)),
	).Render(w)
}

// chiefMemoryWords is tokens in thousands, rounded: "362k".
func chiefMemoryWords(tokens int64) string {
	return strconv.FormatInt((tokens+500)/1000, 10) + "k"
}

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
