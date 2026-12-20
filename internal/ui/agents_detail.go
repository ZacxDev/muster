package ui

import (
	"github.com/ZacxDev/muster/internal/sessionname"

	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/web"
)

// ChatLine is one persisted chat message rendered in the detail transcript. For
// a structured assistant turn (0.7.64) a line is one PART: Kind 'text' renders a
// bubble; 'tool_call'/'tool_result' render the same collapsed tool chip the live
// stream shows (Content = args / output). Legacy rows carry an EMPTY Kind, or
// "text".
//
// ⚠ THE EMPTY CASE IS SPELLED OUT IN WORDS ON PURPOSE. It used to name the
// empty string with a pair of adjacent ASCII single quotes, and gofmt's
// doc-comment reformatting rewrites that pair into a closing curly DOUBLE
// quote — so the line silently stopped naming the empty string at all. Nothing
// errors and nothing fails; the comment just quietly means something else, and
// the only tell is a character that looks almost identical to what was typed.
type ChatLine struct {
	Role     string // "user" | "assistant"
	Content  string
	Kind     string // "" | "text" | "tool_call" | "tool_result"
	ToolID   string
	ToolName string
	ToolOK   bool
	// ToolMS is a tool_result line's duration in milliseconds (the stored
	// row's tool_ms, migration 0242); 0 when not measured. Its row shows it,
	// and a run's group its total (tool_groups.go).
	ToolMS int64
	// ToolTarget is a tool_call's one-line summary (the file, the command). ""
	// derives it from Content (the args) with cctranscript.ToolTarget — what a
	// persisted row does; the mirrored view sets it from the host's own reading.
	ToolTarget string
	// ID is the persisted message's row id (0 = none): a bubble's
	// data-msg-id, the same after the chat-log refresh redraws the transcript,
	// so the bubble clamp keeps a message the reader opened open (bubble_clamp.go).
	ID int64
	// Typed: a person typed this user line into muster's chat (the stored row's
	// typed_by) — not a plugin message, a hand-back or muster's own note. Only a
	// typed line answers a question card (chiefToolCard).
	Typed bool
	// TypedBy is the user who typed it (typed_by), 0 for none: what the api
	// names the line by (Typer). Never drawn itself.
	TypedBy int64
	// Typer is the name drawn over a typed user line in a TEAM's shared chat
	// (chat_typer.go): the member who typed it, "You" for the viewer's own.
	// "" draws no label — every personal chat, and every line nobody typed.
	// Set only by internal/api chatTypers.
	Typer string
	// Relay is set on a user line muster wrote to relay a plugin message (or a
	// task event) to the chief: drawn as a collapsed system row (relayRow),
	// never as the person's bubble. nil for every other line — internal/api
	// chatLinesOf (relayOf) sets it only on an untyped user row that carries a
	// stored plugin-message link (migration 0096), or — a row from before
	// 0096 — whose text is muster's own relay preface (plugins.ParseRelayTurn).
	Relay *ChatRelay
	// Terminal: this line is part of a turn the operator typed into an
	// opencode chat's Terminal (the TUI) rather than into this chat — the
	// stored row's terminal_turn (migration 0197). Its user line is drawn
	// with a "Typed in the Terminal" label (terminalLabel).
	Terminal bool
	// At is when the message was written (the stored row's created_at): its
	// time label under the bubble (chat_time.go). Zero draws none.
	At time.Time
}

// ChatRelay is what a relay row names: the plugin it came through and the
// message's subject (a task event's title), "" for none. Task marks a task
// event.
type ChatRelay struct {
	Source, Subject string
	Task            bool
	// MessageID is the plugin message's id (the row's stored link, or the id
	// its preface names); Source "" draws "a plugin" and, with no Subject, the
	// id names it.
	MessageID int64
}

// ChatSurface names WHERE a chat pane is being rendered.
//
// 🔴 IT EXISTS BECAUSE agentChatPane IS RE-MOUNTED IN A TRANSFORMED ANCESTOR AND
// ONE OF ITS CHILDREN IS `position: fixed`. sessionDrawer is `fixed inset-y-0
// right-0`, which resolves against the nearest ancestor that establishes a
// containing block — and ChiefPanel carries `translate-x-full` +
// `transition-transform`, so a transform on it makes the PANEL that ancestor.
// Inside the panel the drawer therefore sits at the panel's own right edge, and
// when the panel is shut it is translated off-screen and `inert` along with it:
// unreachable, with nothing on screen saying so. The panel draws no drawer: its
// chats are its own sessions dropdown, absolute in its own column
// (chiefCurrentChat), which is what this field selects.
//
// ⚠ THE ZERO VALUE IS THE PAGE, DELIBERATELY. AgentDetailPage and OperatorPage
// construct this view in several places and none of them may change behaviour;
// a surface that had to be set explicitly would silently re-route one of them.
type ChatSurface string

const (
	// ChatSurfacePage is a standalone document — AgentDetailPage or OperatorPage.
	ChatSurfacePage ChatSurface = ""
	// ChatSurfaceChiefPanel is the chief slide-out inside the home shell.
	ChatSurfaceChiefPanel ChatSurface = "chief-panel"
	// ChatSurfaceViewStrip is the chief strip on a mirrored session's Rendered
	// view (view_chief.go): the chief's chat about that session, log only — no
	// form, no drawer — served by internal/api handleViewChiefLog.
	ChatSurfaceViewStrip ChatSurface = "view-strip"
	// ChatSurfaceOfficer is an officer page's Chat tab (internal/api
	// officer_chat_tab.go): a person's chat with the officer, log only — its
	// composer is the page's own form, which posts through the officer's chat
	// lane — with its own empty line (OfficerChatEmpty).
	ChatSurfaceOfficer ChatSurface = "officer"
)

// OfficerChatEmpty is an officer's empty chat (ChatSurfaceOfficer).
const OfficerChatEmpty = "Ask it what it is doing, what waits on you, or to get something ready for you to approve. It answers here, and it can read and act on its own work."

// AgentDetailView is the data the agent detail page renders.
type AgentDetailView struct {
	ID int64
	// Open is the header's Open button and its panel: the agent's pages
	// (plugin_chip.go — an agent has no previews); nil with pages off.
	Open *PluginChips
	// Tags is the viewer's own tags on the agent (internal/sessiontags), drawn
	// in the header after the title (sessionTagsHead); nil for none.
	Tags        []string
	Name        string
	DisplayName string
	// SessionName is the agent's name (internal/sessionname): the header and
	// the <title> draw it (agentTitle, agentDocTitle).
	SessionName sessionname.Name
	// Drift is the page's rename offer (driftBanner), nil for none.
	Drift  *SessionDrift
	Status string
	Repo   string
	Model  string // OpenRouter slug; "" = cluster default
	// Kind is the agent's kind. A claude-code agent shows its kind and account
	// instead of the model picker: it has no per-agent model (the server refuses
	// one), so a picker there would be a control that can only fail.
	Kind      string
	CCAccount string
	// LastFailover is the agent's latest Claude account failover, one line
	// ("from north · rate_limited · resets …"); "" when it has none.
	LastFailover string
	// WorkerPool is the agent's machine-job worker pool; "" for none.
	WorkerPool string
	Messages   []ChatLine
	// Sessions are the agent's chat sessions for the switcher (most-recently-active
	// first); ActiveSessionID is the one whose transcript Messages holds.
	Sessions        []SessionView
	ActiveSessionID int64
	// MomentID is the moment the page opens at (?at=, AgentMomentHref): the
	// prompt row of a turn; its marker is drawn before it. 0: none. The
	// caller sets it only when that row is among Messages.
	MomentID int64
	// MomentGone: a moment was asked for and its row is not on the page (past
	// the read-back window, deleted, expired): no marker, a plain note.
	MomentGone bool
	// DraftUser is the signed-in user, the first part of the chat box's draft
	// key (composer_draft.go).
	DraftUser int64
	// Surface is where this pane is being rendered. See ChatSurface.
	Surface ChatSurface
	// TurnInFlight: a turn is running in this conversation right now (internal/api
	// sessionTurnCount), so #chat-working is drawn SHOWING. A page opened or
	// reloaded mid-turn then says the agent is working, and the chat.reply
	// refetch that brings the reply draws it hidden again.
	TurnInFlight bool
	// ChiefChat is the chief chat's bar (chief_chats.go): set on the chief's
	// chat only, nil on every other agent's — which keeps the header's ＋ and
	// draws no bar.
	ChiefChat *ChiefChatBar
	// FocusComposer: the server asks for the cursor in #chat-input on arrival
	// (the side chat route's answer: ComposerFocusParam, chief_chats.go).
	FocusComposer bool
	// UnfoldNewest: the conversation is the chief's, and its NEWEST reply is
	// drawn whole — never folded under "Show more" (data-clamp-never,
	// bubble_clamp.go); older replies fold as before (operator decision,
	// #871). Set by internal/api withChatLogLive, so the page, the
	// panel and the chat-log refetch agree.
	UnfoldNewest bool
	// Now is the clock the messages' time labels are drawn against
	// (chat_time.go); zero is time.Now(). A test's fixed clock.
	Now time.Time
	// DispatchCards is each agent_dispatch call's card, by its tool id
	// (internal/api dispatchCardsFor); a call with none draws as a plain tool row.
	DispatchCards map[string]DispatchCard
	// PageCards is each muster page tool call's page card, by its tool id,
	// read from the page itself under the viewer's principal (internal/api
	// pageCardsFor); a call whose page the viewer cannot see has none.
	PageCards map[string]PageCardView
	// RouteAnswers is each stored row (by its ID) that carries sessions'
	// answers to routed requests, as internal/api read them from each route's
	// own record (routeAnswerCardsFor): drawn as "From <session>" cards
	// (routed_card.go). A row with none is drawn as before.
	RouteAnswers map[int64][]RouteAnswerCard
	// OwnerCards is each STORED ask_owner card's state — its attention ask —
	// by the call's tool id (internal/api ownerCardsFor). A call whose result
	// names no stored ask draws from the transcript alone (a server with no
	// attention store).
	OwnerCards map[string]OwnerCardState
	// AskCards is each attention_ask call's ask, as its inline card (ask_card.go),
	// by the call's tool id (internal/api askCardsForChat): drawn under the
	// call, where it was asked. A call with none draws its plain row alone. In
	// the chief's chat it also holds the ask every other raising call of the
	// chief's names (internal/api chiefRaisedCards: call_invite,
	// task_route_attention, a proposal, a page share, a dispatch hold …).
	AskCards map[string]AskCard
	// PinnedAsks are the chief's asks still OPEN that no call in this chat
	// draws, whichever chat raised them: another chat of the chief's (live,
	// or archived when a fresh primary replaced it), none (a task's card, a
	// page share), or muster for it with no call at all (the slots card).
	// Drawn first in EVERY chief chat, primary and side, as "Open asks"
	// (internal/api chiefPinnedAsks); empty draws nothing.
	PinnedAsks []AskCard
	// TurnAsks are the asks this chat's agent filed IN THIS CHAT since its
	// newest stored REPLY row — during the turn that is still running, whose
	// rows (and so whose calls) are stored only when it ends — open or
	// answered, drawn at the end of the chat, so an agent (the chief or a
	// dispatched one) still waiting on its question shows it here
	// (internal/api chatTurnAsks). TurnAsksLive draws their slot, which
	// re-reads them whenever an ask changes (TurnAsksSlot), even mid-turn.
	TurnAsks     []AskCard
	TurnAsksLive bool
	// Starters are an officer's starter prompts (its type's: internal/officers/
	// builtin PolicyStarterPrompts), drawn as quick actions (QuickActions) in
	// its EMPTY chat, each filling the box StarterTarget names (its id) —
	// never sending. ChatSurfaceOfficer only; nil draws none (a type written
	// before they were required).
	Starters      []string
	StarterTarget string

	// Source task (Task 6): when this agent was dispatched from a Task, NoteID is
	// its task id and TaskStatus its current lifecycle status. Both are populated
	// best-effort by the handler; NoteID == nil (or a non-terminal status) means
	// no completion banner is rendered.
	NoteID     *int64
	TaskStatus string

	// SendNonce names one message for the chat form's FALLBACK post (see
	// agentChatPane and ComposerView.Nonce); "" = none. SendNotice is the
	// outcome of such a post, drawn above the form when the page was reached by
	// the redirect that answered it; SendNoticeOK says it is good news.
	SendNonce    string
	SendNotice   string
	SendNoticeOK bool
	// Dictate is where the chat form's microphone posts a recording
	// (TranscribePath), or "" for none. See dictate.go.
	Dictate string
	// DictateOff: the server has no dictation, so the chat form draws the
	// muted mic linking to its Features ⓘ sheet (dictateOffControl) instead.
	DictateOff bool
	// Upload is where the chat form's paperclip posts a file (UploadPath), or
	// "" for none; UploadOff draws the muted paperclip in its place (the
	// feature is off on this server). attach.go, on the chat form's own
	// elements (chatAttach). 🔴 internal/api sets them on the CHIEF's chat
	// only, and only for the chief's own owner (chiefAttach): nobody else's
	// chat with it — a team's members', anyone's on another agent — draws a
	// paperclip. That owner-only paperclip is a deliberate departure from an
	// agent's composer; what a sent line carries is the same as there.
	Upload    string
	UploadOff bool
	// FocusHistory is the agent's focus history, the newest page
	// (FocusHistoryPath); "" = no focus store, and no header control for it.
	FocusHistory string
	// Asks is the header's asks badge (AskerAsksBadgeHTML: the count of the
	// agent's OPEN attention asks, linking to the Asks page filtered to them;
	// internal/api attention_asker.go), "" for none; AsksSrc is the badge's
	// fragment URL, "" when the queue is not served (no badge).
	Asks    string
	AsksSrc string
	// Switcher is the session switcher below the chat form (switcher.go), on
	// the page surface only; nil for none.
	Switcher *Switcher
	// Mentions links the sessions, agents and tasks an assistant's reply names
	// (mentions.go); nil links none.
	Mentions *MentionIndex
	// Card is the agent as its card was composed (internal/api's
	// cardViewIndexed, the one composer): what the page's status strip, its ⋯
	// menu and its notices draw (agent_actions.go). Zero (Card.ID 0) draws
	// none of them — the chief panel's pane, and a minimal test view.
	Card AgentCardView
	// StepUp is the "Confirm it's you" dialog the page's step-up gated forms
	// ask with before they submit (StepUpFormScript): the ⋯ menu's Rotate
	// credentials (agentRotateConfirm). The server sets it only for a page
	// that can draw such a form. nil: none.
	StepUp *StepUpView
	// Officer draws the pane in OFFICER MODE (officer_chat_pane.go): an
	// officer's Chat tab, THIS pane — the same #chat-log, its follow and "New
	// messages", the tool rows and their groups, the working row — with the
	// officer's own composer, log route and questions; nil on every agent's.
	Officer *OfficerChatMode
	// Tail is drawn at the end of the conversation, inside #chat-log just
	// before the working row (and so in the log's version): an officer's
	// confirm cards and why its last turn failed. nil draws nothing.
	Tail g.Node
	// Split, when set, is drawn inside #chat-log before Messages[SplitAt]
	// (after the last message when SplitAt is past them): an officer's run
	// opened as a chat draws the line between the run's conversation and
	// the person's follow-up on it there. nil draws nothing.
	Split   g.Node
	SplitAt int
}

// SessionView is one chat session in the switcher.
type SessionView struct {
	ID int64
	// Runtime and Model are the session's (chief_sessions.go): Runtime "" is a
	// session on the agent's own runtime, and draws no runtime line.
	// RuntimeLabel is what the line calls the runtime.
	Runtime, RuntimeLabel, Model string
	// IsDefault marks the agent's default session; DefaultPath, when set, is
	// where a non-default session's "Make default" control posts.
	IsDefault   bool
	DefaultPath string
	// Title is the session's name, derived by the store from its first user message.
	//
	// 🔴 AN EMPTY TITLE RENDERS AS "New chat" WHEREVER THESE ROWS ARE DRAWN:
	// sessionDrawer (the agent-detail and operator pages), and the chief's sessions
	// dropdown on its page and in its panel (chiefChip, chiefCurrentChat,
	// chiefMessageMatches: ChiefNewChatLabel). The chief panel's thread list, which
	// rendered "New thread" to match its own "Threads" heading, was folded into the
	// chief's one list of sessions, so no surface names an untitled chat differently any more. This
	// comment is the only written answer to "what does an untitled session show";
	// the renderers are pinned by ui.TestAnUntitledSessionsPlaceholderIsPerSurfaceAndLedgered.
	//
	// 🔴 THAT GUARD DERIVES THE RENDERER SET FROM THE PACKAGE'S OWN AST rather than
	// enumerating the two it knows about — but its reach is ONE SYNTACTIC SHAPE, and
	// this comment is where that limit has to be stated because this is where the
	// promise is made. What it matches is exactly the shape both renderers are written
	// in: `title := x.Title`, then `if title == "" { title = "<word>" }`, inside a
	// FuncDecl of package `ui`. MEASURED to pass it, i.e. NOT caught: a fallback keyed
	// on the field directly (`if s.Title == "" { return "…" }`), one assigning a named
	// constant instead of a literal, and one testing `len(title) == 0`. So a third
	// renderer copying either of these two keeps the sentence honest; a third renderer
	// written differently does not, and nothing here would say so.
	//
	// ⚠ THE EARLIER CLAIM WAS WIDER THAN THE CODE, TWICE OVER. Before round 2 this
	// comment credited the guard with catching a third renderer while the test
	// hard-coded two surfaces and two literals; round 2 derived the set but the comment
	// then said the derivation "is what makes the promise true rather than merely
	// intended", which the measurement above does not support. Widening the scan to
	// every possible fallback shape is a parser nobody should own — the limit is worth
	// naming, not closing.
	Title      string
	Active     bool
	LastActive time.Time // session's last-active time (UpdatedAt), rendered relative
	// Snippet is a short excerpt around a SEARCH match in this thread's message
	// bodies. Empty on the plain list, and empty for a result matched by TITLE
	// alone — the title is already on screen, so repeating it as a snippet would
	// claim a body match that does not exist.
	Snippet string
	// Unread (a chief's chat, agents.ChatListing): a reply arrived since the
	// chat was last opened — the switcher's unread dot. Archived: the chat is
	// archived, listed apart under "Archived".
	Unread, Archived bool
}

// AgentDetailPage renders the full agent detail document: live logs (SSE) and a
// chat box (WebSocket) to inject messages.
func AgentDetailPage(v AgentDetailView, feat Features) g.Node {
	return Doctype(
		HTML(Class("dark"), Lang("en"),
			Head(
				Meta(Charset("utf-8")),
				Meta(Name("viewport"), Content("width=device-width, initial-scale=1, viewport-fit=cover")),
				Meta(Name("color-scheme"), Content("dark light")),
				ThemeHead(),
				docHead(feat.Brand),
				// The sidebar's in-place router (nav_inplace.go): in the head, so its
				// popstate listener is bound before htmx's.
				navInPlaceScript(),
				// Stripped too: it is the same string on the same document, and a tab
				// title reading `**fix** the `+"`chip`"+` row · muster` is the same defect in
				// a third place.
				TitleEl(g.Text(agentDocTitle(v))),
				UserMarker(feat),
				Link(Rel("stylesheet"), Href(web.Asset("/static/app.css"))),
				Script(Src(web.Asset("/static/vendor/htmx.min.js")), Defer()),
				Script(Src(web.Asset("/static/vendor/sse.js")), Defer()),
				faroHead(),
			),
			Body(
				// h-dvh (a DEFINITE height, not min-h-dvh) + overflow-hidden makes the
				// page a fixed-height app shell so #chat-log is the ACTUAL scroll
				// container (via the flex-1 + min-h-0 chain). With min-h-dvh the body
				// had no definite height, so the flex children grew with content and the
				// WINDOW scrolled instead — making logEl.scrollTop a no-op (autoscroll
				// silently did nothing). The input bar is an IN-FLOW flex-none child at
				// the bottom of the chat pane (agentChatPane) — it is not position:fixed.
				Class("flex h-dvh flex-col overflow-hidden bg-bg text-fg antialiased"),
				// SPA navigation: boost the sidebar tabs + any internal links into AJAX
				// body-swaps. The chat WebSocket is made boost-safe (torn down on the
				// outgoing full-body swap, re-connected via htmx:load on arrival) in
				// agentChatScript so navigating here via boost still connects.
				hx("hx-boost", "true"),
				// The shell's slide-out sidebar (position:fixed overlay; it doesn't
				// affect document flow). Its hamburger lives in agentDetailHeader and
				// its tabs are boosted <a>s that navigate to the shell, so the detail
				// page gets the same chrome as the home shell.
				//
				// No nav entry is current: the Agents section this page used to be
				// a child of (the list page) is retired. The page's own ROW in the
				// sidebar's agent list is marked instead (navAgentRow).
				sidebar("", "", false, feat),
				// Content column: offset right of the persistent desktop sidebar (lg+),
				// mirroring Page's content column. The header and the main column each
				// carry lg:pl-72 so nothing sits under the sidebar.
				agentDetailHeader(v),
				// A chief's chat on screen, named under the header — the trigger of
				// its sessions dropdown (chief_chats.go chiefCurrentChat).
				chiefPageStrip(v),
				// 🔴 BEFORE THE CHAT PANE, NOT AT THE END OF <body>: the pane calls
				// window.__cgLayoutLog (agentChatScript) right after #chat-form, so
				// the (server-rendered) transcript is clamped and scrolled to its end
				// before its first paint. The clamp script's MutationObserver must
				// already be watching when the bubbles are parsed. Neither script
				// needs anything later in the document:
				// agentChatScript's start() still waits for DOMContentLoaded.
				bubbleClampScript(),
				// The messages' time labels, kept current (chat_time.go).
				chatTimeScript(),
				agentChatScript(v.Name),
				DispatchCardGuard(),
				// The detail page IS the chat: a single full-height chat pane between the
				// header and the input bar at its bottom (flex-1 + min-h-0 so it fills + scrolls).
				// 🔴 TWO ELEMENTS, NOT ONE, AND THAT IS THE FIX RATHER THAN A TIDY-UP.
				// This used to be a single <main class="mx-auto w-full max-w-xl … lg:pl-72">:
				// one box 576px wide with 288px of LEFT PADDING inside it. Measured on a
				// 2256px screen, #chat-log came out 272px wide — narrower than a phone —
				// with ~800px of dead space on either side, because max-w-xl caps the
				// BORDER box and lg:pl-72 is subtracted from the same 576px.
				//
				// The shell (components.go Page) already had the right shape and this
				// page was the odd one out: the sidebar offset goes on an OUTER column,
				// and the width ladder — chatColumnWidth(), contentWidth()'s ladder
				// without its 576px base step (components.go) — goes on the element
				// inside it. Using the helper rather than re-spelling a ladder here is
				// what stops this page drifting away from the shell a second time.
				//
				// The flex chain is preserved through BOTH elements (flex-1 + min-h-0 on
				// each): body is `h-dvh flex flex-col overflow-hidden`, and #chat-log is
				// the real scroll container only while every ancestor between them is a
				// definite-height flex item. A wrapper without flex-1/min-h-0 would grow
				// with content and silently hand the scroll back to the window, which is
				// the failure the Body comment above describes.
				Div(
					Class("flex flex-1 flex-col min-h-0 lg:pl-72"),
					// The skip link's target (skip_link.go).
					mainTargetBefore(),
					Main(
						// pb-3 (not pb-28): the input bar is an IN-FLOW flex child at the
						// bottom of the chat pane, so #chat-log fills right down to it — no
						// reserved-space gap between the transcript and the input.
						Class(chatColumnWidth()+" flex flex-1 flex-col gap-4 pb-3 pt-4 min-h-0"),
						agentChatPane(v),
					),
				),
				// Empty mount for the task-detail modal (populated by the header title's
				// hx-get /ui/agents/{name}/task). position:fixed inside overflow-hidden
				// body is fine — fixed escapes overflow clipping (no ancestor transform).
				Div(ID("task-modal")),
				// The agent's focus history (focus_history.go): a dialog the header's
				// focusHistoryButton opens. The chief's page has the mirrored
				// session's sheet instead (chat_index.go): Your messages and Focus
				// history (its chats are the dropdown under the header).
				g.If(v.ChiefChat == nil && v.FocusHistory != "", focusHistoryDialog(v.FocusHistory)),
				g.If(v.ChiefChat == nil && v.FocusHistory != "", focusHistoryScript()),
				chiefIndexSheet(v),
				// The Open button's panel, closed (plugin_chip.go): the agent's
				// pages.
				previewPanel(v.Open),
				// The rename form the header's ⋯ menu opens (agent_actions.go).
				g.If(v.Card.ID != 0, agentRenamePopover(v.Card)),
				// The model picker the ⋯ menu's "Change model" opens.
				g.If(!headerFolded(v), agentModelPopover(v)),
				// Rotate credentials' "Confirm it's you" (agentRotateConfirm).
				g.If(v.StepUp != nil, g.Group{StepUpDialog(v.StepUp), g.Raw(StepUpFormScript)}),
				// Places the header's full-title popover (agentTitle) beside its "…"
				// and keeps that button's aria-expanded in step, and places the ⋯
				// menu (agentActionsMenu).
				floatingMenuScript(),
				// The header's Search this chat (chat_search.go).
				chatSearchScript(),
				// Shows that "…" whenever the title is visibly clipped, not only
				// when the server clamped it (agentTitle).
				agentTitleFitScript(),
				// appScript wires the sidebar open/close + the SPA tab router AND the
				// model combobox (its combobox copy supports the hidden-mode autosave
				// used by the header model form). It is now the SINGLE combobox
				// implementation — the old standalone comboboxScript was deleted,
				// retiring the two-copies-of-the-combobox-JS debt.
				appScripts(feat),
				// The mirrored views' snapshot store, which warms the likely-next
				// windows from here (mirror_snap.go).
				SnapScript(feat),
				// The worker, update toast and app badge — on every document, not
				// just the shell, so an update is offered wherever the operator is.
				pwaChrome(),
			),
		),
	)
}

func agentDetailHeader(v AgentDetailView) g.Node {
	if headerFolded(v) {
		return foldedHeader(v)
	}
	return Header(
		// lg:pl-72 clears the persistent desktop sidebar (mirrors Page's content
		// column); on mobile the sidebar is a slide-out overlay so no offset.
		Class(StickyHeaderClass+" lg:pl-72"),
		Div(
			// chatColumnWidth() — the SAME helper the <main> below it uses, so the
			// header's left edge and the chat column's left edge cannot drift apart.
			// This used to be its own `max-w-xl` spelling, which is exactly how the
			// two ended up disagreeing with the shell.
			Class(chatColumnWidth()+" flex flex-col gap-1.5 py-2"),
			Div(
				// gap-2 below `sm` (headerPhoneTools: the row's room at 390px).
				Class("flex items-center gap-2 sm:gap-3"),
				// Hamburger: opens the shared slide-out sidebar (appScript's initPage
				// binds #sidebar-open). Replaces the old back-arrow — the sidebar's
				// boosted tabs are how you leave this page now. Same markup/classes as
				// the shell header()'s hamburger.
				sidebarOpenButton(),
				// Compact title: the DisplayName carries the whole "#<n> · <title>",
				// plained (textplain.Title) and clamped to ONE line — a long one ends
				// in a "…" that opens it whole (agentTitle). When the agent is
				// task-linked, the title is a button that opens the full task detail
				// in a modal (hx-loads /ui/agents/{name}/task into #task-modal).
				agentTitle(v),
				// The viewer's tags on the agent (session_tags.go), after the title.
				sessionTagsHeadNode(SessionTagTarget{AgentID: v.ID}, v.Tags),
				// The agent's open asks, a count that opens the Asks page
				// filtered to them (AskerAsksBadge), as the folded header's.
				g.If(v.AsksSrc != "", agentAsksBadge(v.Asks, v.Open)),
				// The agent's Open button (its pages), while it has any.
				previewButtonSlot(v.Open),
				agentHeaderTools(v),
			),
			// 🔴 THE SECOND ROW CARRIES WHAT THE RETIRED AGENTS LIST'S CARD DID
			// (agent_actions.go): the live status strip and the ⋯ menu, at the
			// row's START — the first row stays the title's, and the row's right
			// end keeps what it had: the update pill (pwa.go placeToast) slides
			// down the right edge past every control there, and a ⋯ at the end
			// pushed it from under the header to mid-screen on a phone held
			// sideways (e2e update.spec's 844×390 placement).
			//
			// 🔴 AND THE ROW IS THE ⋯'S HEIGHT FROM ITS OPENING TAG (menuRowMin).
			// It centres its items, and the strip before the ⋯ is shorter than
			// the ⋯'s 44px: a frame painted with the strip parsed and the ⋯ not
			// yet drew the row at the strip's height, and the ⋯'s arrival grew it
			// and moved the status icon down (main's CI re-run: 0.00002 from
			// #agent-status's `span.relative.inline-flex.shrink-0`; e2e
			// cls-long-transcript's stall after the strip makes it deterministic).
			//
			// ⚠ ONLY A GATEWAY AGENT'S PAGE HAS THIS ROW: a claude-code agent's
			// returned foldedHeader above (one row; its account, failover, pool
			// and Terminal in the ⋯ menu — agent_header_folded.go, PR #527).
			Div(
				Class("flex items-center gap-2 pl-11 text-xs"+menuRowMin(v.Card)),
				g.If(v.Card.ID != 0, agentStrip(v.Card)),
				// The ⋯'s extra items: Search this chat (chat_search.go). Chat
				// history and What it worked on are the first row's
				// (agentHeaderTools).
				agentMenuSlotWith(v.Card, g.Group{chatSearchMenuItem(), agentModelItem()}),
				agentModelControl(v),
				// A gateway chief's chat: its ⓘ, then its context chip
				// (chief_header_info.go), as a claude-code chief's one row has
				// them — the chip LAST, so its arrival moves nothing in this
				// start-packed row.
				chiefHeaderInfo(v, "start"),
			),
			// The search bar the ⋯'s Search opens, closed.
			g.If(v.Card.ID != 0, chatSearchBar("chat-log")),
		),
		// A restore's "Updating…" (restore.go): hung just below the header (a
		// sticky box, so it is the chip's containing block), over the top of
		// the transcript, taking no room in either.
		updatingChip("agent-updating", "right-3 top-full mt-1 z-10"),
	)
}

// agentHeaderTools is the first header row's controls right of the title: new
// chat, chat history and (when the agent has one) What it worked on.
//
// 🔴 ALL THREE ARE IN THE ROW, AND BELOW `sm` THEY ARE COMPACT (operator ask:
// "just put the messages and what it worked on icon button back on the page").
// #826 had moved Chat history and What it worked on into the ⋯ menu because,
// with the Open button drawn, the row of ☰, the title and three 44px tools
// left the title's text 8px at 390px on a claude-code agent's one-row header
// and 36px on a gateway agent's first row (e2e session-open.spec.ts, measured
// on this change's base). So below `sm` each tool is 36px wide (still 44px
// tall: the row's height, and WCAG 2.5.8's 24px minimum with room), set
// against each other with no gap, and the rows around them are a step
// tighter (headerPhoneTools). From `sm` up they are the 44px squares they
// always were. Measured again by session-open.spec.ts at 390×844 and 1280×800.
//
// 🔴 THEIR BOX IS ITS FINAL WIDTH FROM ITS OPENING TAG. The parser can yield
// anywhere, and under load it did inside this row: a frame painted the
// new-chat button with the controls after it not yet parsed, pushed to the
// row's right end by the title's mr-auto, and the next frame moved it left by a
// control and a gap for each that arrived (CI: 0.00017 from
// `button.press.inline-flex.h-11` at 1280px; e2e cls-long-transcript's stall
// after the new-chat button makes it deterministic). With the width reserved,
// the controls fill from the box's fixed left edge and the title's width is
// settled before any of them is parsed. The width is the controls' own — each
// h-11 w-11 (2.75rem), gap-3 (0.75rem) between; below `sm` 2.25rem with none
// — and a unit test pins it against the rendered children.
func agentHeaderTools(v AgentDetailView) g.Node {
	// 🔴 A CHIEF'S CHAT HAS ONE CONTROL HERE: the list icon a mirrored session's
	// header has (chiefIndexButton), opening the same sheet — Your messages and
	// Focus history. No ＋, no clock, no target: the operator asked for the same
	// icons a mirrored session has. The chief's chats are the dropdown on the bar
	// under the header (chiefCurrentChat), which counts the unread ones. Every
	// other agent is unchanged.
	//
	// ⚠ ONLY A GATEWAY AGENT'S FIRST ROW DRAWS THESE: a claude-code agent's
	// one-row header has them as entries of its ⋯ (foldedMenuItems).
	if v.ChiefChat != nil {
		return Div(
			g.Attr("data-header-tools", ""),
			Class("flex shrink-0 items-center gap-3 "+agentHeaderToolsWidth(1)),
			chiefIndexButton(chatIndexPageID),
		)
	}
	n := 2
	if v.FocusHistory != "" {
		n = 3
	}
	return Div(
		g.Attr("data-header-tools", ""),
		Class("flex shrink-0 items-center gap-3 "+headerPhoneTools+agentHeaderToolsWidth(n)),
		newChatButton(v.ID),
		chatHistoryButton(sessionDrawerID),
		g.If(v.FocusHistory != "", focusHistoryButton()),
	)
}

// headerPhoneTools is the tools box's narrowing below `sm` (agentHeaderTools):
// every tool in it — a direct child, or the button of newChatButton's
// display:contents form — 2.25rem (36px) wide, and no gap between them.
const headerPhoneTools = "max-sm:gap-0 max-sm:[&>*]:w-9 max-sm:[&>form>button]:w-9 "

// menuRowMin is the header second row's minimum height: the ⋯ trigger's own
// (agentActionsMenu, h-11), when the row has one (agentMenuSlot) — so the row
// is its final height before the ⋯ is parsed.
func menuRowMin(a AgentCardView) string {
	if a.ID == 0 {
		return ""
	}
	return " min-h-11"
}

// agentHeaderToolsWidth is the width class of n 2.75rem controls with 0.75rem
// gaps between them and, for more than one control, below `sm` n 2.25rem
// controls with none (headerPhoneTools), spelled as literals so Tailwind's
// content scan sees them. One control (a chief's list icon) is its own 44px
// at every width.
func agentHeaderToolsWidth(n int) string {
	switch n {
	case 3:
		return "w-[6.75rem] sm:w-[9.75rem]"
	case 1:
		return "w-11"
	}
	return "w-[4.5rem] sm:w-[6.25rem]"
}

// agentTitle renders the header title. For a task-linked agent it is a clickable
// button opening the task-detail modal; otherwise a plain H1.
//
// 🔴 A TITLE OF ANY LENGTH OR SHAPE MUST FIT ONE HEADER LINE. A dispatched
// agent's name is its task's title, which is operator- or LLM-written and has
// no length limit. This used to draw it WHOLE with break-all, so a long one
// wrapped into a wall of lines that pushed the header controls and the chat
// down the screen. Two guards now, because either alone leaves a hole:
//   - the TEXT is clamped to cardTitleMax runes (clampTitle — the same budget
//     and the same rune-safe cut the retired Agents list's cards used);
//   - the BOX is one line that can only shrink (min-w-0 on every flex parent,
//     nowrap + overflow hidden), so even the clamped words cannot widen the row.
//
// 🔴 AND THE "…" FOLLOWS WHAT IS SEEN, NOT ONLY THE RUNE BUDGET. On a 390px
// phone the header row leaves the title ~10 characters, so a 30-character
// title is CLIPPED by the box though it is well inside the budget — and with
// the "…" drawn only for a rune-clamped title, its full text was unreadable on
// the operator's main device. So the "…" (titleMoreButton) and the full-title
// popover (fullTitlePopover — the pair the retired cards used) are ALWAYS rendered; the
// button starts `hidden` unless the server clamped, and agentTitleFitScript
// shows it whenever the text is clipped (scrollWidth > clientWidth), re-checked
// by a ResizeObserver (rotation, resize, a late font). The button sits INSIDE
// the flex-1 title box, so showing it narrows the title and moves no other
// header control. The text clips rather than drawing a CSS ellipsis: the "…"
// button IS the ellipsis.
//
// textplain.Title (via plainOr), the SAME treatment the sidebar and the
// switcher give this string — see textplain.Title for why it is stripped, not rendered.
func agentTitle(v AgentDetailView, extra ...g.Node) g.Node {
	full := sessionTitle(v.SessionName, v.DisplayName, v.Name)
	short, clamped := clampTitle(full)
	const line = "overflow-hidden text-clip whitespace-nowrap"
	text := g.Attr("data-agent-title-text", "")
	var heading g.Node
	// The tooltip also carries the agent's technical id (its slug) when it is
	// called by a human name: where the slug the header no longer spells is.
	tip := full
	if v.SessionName.Human() && v.SessionName.Technical != "" && v.SessionName.Technical != full {
		tip += " · " + v.SessionName.Technical
	}
	if v.NoteID == nil {
		heading = H1(text, Class("min-w-0 "+line+" text-sm font-medium"), g.Attr("title", tip), g.Text(short))
	} else {
		heading = H1(Class("flex min-w-0"),
			Button(
				Type("button"),
				g.Attr("aria-label", "View task details"),
				g.Attr("title", "View task details"),
				Class("group flex min-h-[44px] min-w-0 max-w-full items-center gap-1 text-left text-sm font-medium text-fg transition hover:text-accent"),
				hx("hx-get", "/ui/agents/"+v.Name+"/task"),
				hx("hx-target", "#task-modal"),
				hx("hx-swap", "innerHTML"),
				Span(text, Class("min-w-0 "+line), g.Text(short)),
				// A subtle chevron hints the title is tappable.
				g.Raw(`<svg class="h-3.5 w-3.5 shrink-0 text-muted transition group-hover:text-fg2" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 18l6-6-6-6"/></svg>`),
			),
		)
	}
	// The "…" sits BESIDE the heading, never inside the task button (a button
	// inside a button is invalid and its tap would open the task modal).
	// `[&[hidden]]:hidden`: the button's inline-flex utility would otherwise
	// beat the UA's [hidden] rule and draw a "hidden" button anyway.
	return Div(
		// The id a rename's in-place answer swaps (AgentPageRenamed);
		// extra is that answer's hx-swap-oob.
		ID(AgentTitleID),
		g.Group(extra),
		// Focusable by script only: where a rename's in-place answer moves
		// focus (renameScript), the control that now says the new name.
		g.Attr("tabindex", "-1"),
		g.Attr("data-agent-title", ""),
		g.If(clamped, g.Attr("data-title-clamped", "")),
		Class("mr-auto flex min-w-0 flex-1 items-center gap-0.5"),
		heading,
		titleMoreButton(agentTitlePopoverID, "items-center text-base [&[hidden]]:hidden", g.If(!clamped, g.Attr("hidden", ""))),
		fullTitlePopover(agentTitlePopoverID, full),
	)
}

// agentTitleFitScript shows the header's "…" (agentTitle) exactly while the
// title is clipped or was clamped by the server, and hides it — closing an
// open popover — when the title fits again. A ResizeObserver on the title text
// re-checks on every size change of it: a window resize, a rotation, a late
// web font. (No separate resize listener: the text's box changes with the
// window, and every browser with the popover attribute has ResizeObserver.)
//
// It cannot oscillate: the check runs WITH the button's current state, and
// showing the button only narrows the text (still clipped), hiding it only
// widens it (still fits). Bound once per document (__musterAgentTitleFit);
// each run of this in-body script (htmx re-executes it on a boosted swap)
// binds the title on the page now, and a title htmx removes is unobserved.
//
// ONE RULE FOR EVERY TITLE THAT CLIPS INTO A POPOVER: the rendered view's
// header (mirrorViewTitle) uses this script too. Its box carries
// data-title-fit="disable" because its trigger is the title itself — the
// button is disabled while the title fits, not hidden. Enabling or disabling
// it changes no size, so that mode cannot oscillate either.
func agentTitleFitScript() g.Node {
	return Script(g.Raw(`(function () {
  function fit(box) {
    var t = box.querySelector('[data-agent-title-text]');
    var b = box.querySelector('[data-title-more]');
    if (!t || !b) return;
    var clipped = box.hasAttribute('data-title-clamped') || t.scrollWidth > t.clientWidth + 1;
    // data-title-fit="disable": the trigger IS the title (the rendered view's,
    // mirrorViewTitle), so it is disabled while the title fits, never hidden.
    var disable = box.getAttribute('data-title-fit') === 'disable';
    if (clipped) {
      if (disable) b.disabled = false;
      else if (b.hasAttribute('hidden')) b.removeAttribute('hidden');
      return;
    }
    if (disable) b.disabled = true;
    else if (!b.hasAttribute('hidden')) b.setAttribute('hidden', '');
    var p = document.getElementById(b.getAttribute('popovertarget'));
    if (p && p.matches(':popover-open')) p.hidePopover();
  }
  var w = window.__musterAgentTitleFit;
  if (!w) {
    w = window.__musterAgentTitleFit = {
      ro: new ResizeObserver(function (es) {
        es.forEach(function (e) { var box = e.target.closest('[data-agent-title]'); if (box) fit(box); });
      }),
      bind: function () {
        document.querySelectorAll('[data-agent-title]').forEach(function (box) {
          fit(box);
          var t = box.querySelector('[data-agent-title-text]');
          if (t && !t.__musterFit) { t.__musterFit = true; w.ro.observe(t); }
        });
      }
    };
    document.addEventListener('htmx:load', function () { w.bind(); });
    document.addEventListener('htmx:beforeCleanupElement', function (e) {
      var el = e.target;
      if (el && el.__musterFit) { w.ro.unobserve(el); el.__musterFit = false; }
    });
  }
  w.bind();
})();`))
}

// agentTitlePopoverID is the header's full-title popover, AgentTitleID the
// title's box (agentTitle). One of each per document.
const (
	agentTitlePopoverID = "agent-title-full"
	AgentTitleID        = "agent-title"
)

// agentDocTitle is the agent page's <title>: the same clamp as the header, so
// a 600-character name does not become a 600-character tab label either.
func agentDocTitle(v AgentDetailView) string {
	short, clamped := clampTitle(sessionTitle(v.SessionName, v.DisplayName, v.Name))
	if clamped {
		short += "…"
	}
	return short + " · muster"
}

// TaskModalView is the data the task-detail modal renders (opened from the chat
// header title). It is a read-only view of the agent's linked task.
type TaskModalView struct {
	ID     int64
	Status string
	Body   string // markdown
	// UpstreamBody: Body is a referenced task's, the upstream's own text
	// (notes.Note.Ref): its /paths are that site's and are not linked
	// (renderUpstreamMarkdown).
	UpstreamBody bool
	Repo         string
	Model        string
	Comments     []TaskModalComment
}

// TaskModalComment is one comment in the task-detail modal, oldest-first.
type TaskModalComment struct {
	Author string
	Body   string // markdown; always empty when Retracted
	When   string // preformatted timestamp label
	// Retracted renders the tombstone instead of Body. This page carries no
	// retraction CONTROL (retracting is done from the task card) and that
	// asymmetry is deliberate — but it must never render a retracted comment's
	// BODY, so the flag is carried here rather than assumed away.
	Retracted bool
}

// RenderTaskModal renders the task-detail modal fragment (overlay + panel) that
// the header title's hx-get swaps into #task-modal.
func RenderTaskModal(w io.Writer, v TaskModalView) error { return taskModal(v).Render(w) }

// taskModal is the overlay + panel: a scrollable markdown-rendered task body with
// status, repo/model meta, and the comment thread. The backdrop and an × button
// close it by clearing #task-modal (CSP allows hx-on). Slides up from the bottom
// on mobile (items-end) and centers on larger screens.
func taskModal(v TaskModalView) g.Node {
	const close = "document.getElementById('task-modal').innerHTML='';"
	meta := []g.Node{}
	if v.Repo != "" {
		meta = append(meta, taskMetaChip("repo", v.Repo))
	}
	if v.Model != "" {
		meta = append(meta, taskMetaChip("model", modelName(v.Model)))
	}
	comments := make([]g.Node, 0, len(v.Comments))
	for _, c := range v.Comments {
		comments = append(comments, Div(
			Class("rounded-xl bg-bg/50 p-3 ring-1 ring-inset ring-line"),
			g.If(c.Retracted, g.Attr("data-comment-retracted", "")),
			Div(Class("mb-1 flex items-center gap-2 text-[11px] text-muted"),
				Span(Class("font-medium text-muted"), g.Text(displayOr(c.Author, "comment"))),
				g.If(c.When != "", Span(g.Text("· "+c.When))),
			),
			// Same tombstone as the task card (commentTombstone, internal/ui/notes.go)
			// — one placeholder, not a second spelling that could drift.
			g.If(c.Retracted, commentTombstone()),
			g.If(!c.Retracted, Div(Class("text-sm text-fg [overflow-wrap:anywhere]"), renderMarkdown(c.Body))),
		))
	}
	return Div(
		ID("task-modal-overlay"),
		Class("fixed inset-0 z-50 flex items-end justify-center sm:items-center"),
		g.Attr("role", "dialog"), g.Attr("aria-modal", "true"),
		// Backdrop: click to close.
		Div(Class("absolute inset-0 bg-black/60 backdrop-blur-sm"), hx("hx-on:click", close)),
		Div(
			Class("relative z-10 flex max-h-[85dvh] w-full max-w-lg flex-col overflow-hidden rounded-t-2xl bg-s1 shadow-2xl ring-1 ring-line sm:rounded-2xl"),
			Div(
				Class("flex items-center gap-2 border-b border-line px-4 py-3"),
				H2(Class("text-sm font-semibold text-fg"), g.Text("Task #"+strconv.FormatInt(v.ID, 10))),
				taskStatusBadge(v.Status),
				Span(Class("flex-1")),
				Button(
					Type("button"),
					g.Attr("aria-label", "Close"),
					Class("press inline-flex h-11 w-11 items-center justify-center rounded-lg text-muted transition hover:bg-s2 hover:text-fg"),
					hx("hx-on:click", close),
					g.Raw(`<svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 6 6 18M6 6l12 12"/></svg>`),
				),
			),
			Div(
				Class("flex-1 overflow-auto px-4 py-3"),
				g.If(len(meta) > 0, Div(Class("mb-3 flex flex-wrap gap-1.5"), g.Group(meta))),
				Div(Class("text-sm text-fg [overflow-wrap:anywhere]"), taskBodyMarkdown(v.Body, v.UpstreamBody)),
				g.If(len(comments) > 0, Div(
					Class("mt-4 flex flex-col gap-2 border-t border-line pt-3"),
					Span(Class("text-[11px] font-medium uppercase tracking-wide text-muted"), g.Text("Comments")),
					g.Group(comments),
				)),
			),
		),
	)
}

func taskMetaChip(label, val string) g.Node {
	return Span(
		Class("inline-flex max-w-full items-center gap-1 truncate rounded-full bg-s2/80 px-2.5 py-1 text-[11px] text-muted ring-1 ring-inset ring-line"),
		Span(Class("text-muted"), g.Text(label)),
		g.Text(val),
	)
}

// taskStatusBadge renders a small status pill for the modal header: the task
// status's glyph and its stored word, on that status's chip colours.
func taskStatusBadge(status string) g.Node {
	label := status
	if label == "" {
		label = "open"
	}
	return statusChip(taskGlyphKind(status), label)
}

// sessionDrawerID is the checkbox-hack toggle for the PAGE surfaces' drawer.
//
// 🔴 THE PANEL USES A DIFFERENT ID (chiefThreadsToggleID) RATHER THAN SHARING
// THIS ONE. Only one of the two ever renders per document today, so sharing would
// work — and would make the first accidental overlap a duplicate-id bug that
// silently gives one <label for> two targets. Two ids cost nothing and make
// TestTheShellPlusAnOpenChiefPanelHasNoDuplicateIDs a real guard rather than a
// coincidence.
const sessionDrawerID = "session-drawer"

// agentSessionsPath is the ONE place the session-creation route is spelled.
//
// 🔴 ONE ROUTE, TWO CALLERS, AND THE SECOND ONE IS THE WHOLE POINT. The panel's
// new-thread control must reuse POST /agents/{id}/sessions — its empty-session
// reuse is behaviour the operator wants and a second creation path would have to
// re-derive it. Spelled here so a change to the route cannot move one caller and
// leave the other pointing at a 404.
func agentSessionsPath(agentID int64) string {
	return "/agents/" + strconv.FormatInt(agentID, 10) + "/sessions"
}

// chatHistoryButton is the header control that opens the session drawer. It is a
// <label for=...> driving the pure-CSS checkbox-hack toggle (sessionDrawer, on
// the page surfaces) — the TOGGLE needs no JS and is boost-safe. ≥44px tap
// target.
//
// ⚠ forID IS A PARAMETER RATHER THAN THE CONSTANT IT USED TO BE, so the panel
// reuses this control instead of growing a second launcher with its own styling,
// its own tap target and its own a11y contract to keep in step.
//
// 🔴 role="button" + tabindex="0" is a WIDGET CONTRACT, and a <label> has no
// native keyboard activation, so those attributes alone would claim a contract
// this element does not honour (focusable, but Enter/Space do nothing). The
// contract is honoured by appScript's delegated `label[role="button"]` keydown
// handler, which maps Enter/Space to a click. Keep the three together: if the
// handler is ever removed, drop role/tabindex here too rather than leaving a
// focusable dead control. (The drawer stays keyboard-operable regardless via the
// #session-drawer checkbox itself, which is the JS-free path.)
func chatHistoryButton(forID string) g.Node {
	return Label(
		g.Attr("for", forID),
		g.Attr("aria-label", "Chat history"),
		g.Attr("role", "button"),
		g.Attr("tabindex", "0"),
		Class("press inline-flex h-11 w-11 min-h-[44px] shrink-0 cursor-pointer items-center justify-center rounded-lg text-fg2 transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
		g.Raw(`<svg class="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 3v5h5"/><path d="M3.05 13A9 9 0 1 0 6 5.3L3 8"/><path d="M12 7v5l3 2"/></svg>`),
	)
}

// newChatButton is the header control that creates a new chat session. It is a
// tiny form POSTing to /agents/{id}/sessions; the handler returns HX-Redirect to
// the new (or reused-empty) session, which htmx follows. The form uses
// class="contents" so it doesn't introduce a box into the header's flex row —
// the ≥44px Button is the visible/tappable control. Styled to match
// chatHistoryButton. Shared by the agent-detail and operator headers.
func newChatButton(agentID int64) g.Node {
	return Form(
		hx("hx-post", agentSessionsPath(agentID)),
		hx("hx-swap", "none"),
		Class("contents"),
		Button(
			Type("submit"),
			g.Attr("aria-label", "New chat session"),
			g.Attr("title", "New chat"),
			Class("press inline-flex h-11 w-11 min-h-[44px] shrink-0 cursor-pointer items-center justify-center rounded-lg text-fg2 transition hover:bg-s2"),
			g.Raw(`<svg class="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>`),
		),
	)
}

// agentModelControl is the header's second-row model line: the model's
// FRIENDLY name (agentModelFriendly) as plain text, and an ⓘ beside it
// (agentModelSheet) that holds the exact model id and the agent's GitHub
// project.
//
// 🔴 NO ID IN THE TOP LAYER, NO PICKER IN THE ROW (the operator rule; an audit
// finding: the row drew the full model id "vendor/model-v2.5" in a combobox
// that filled the row, and the repository's slug in a chip beside it). The
// picker is "Change model" in the ⋯ menu (agentModelItem), which opens it in
// a popover (agentModelPopover).
func agentModelControl(v AgentDetailView) g.Node {
	return Span(
		Class("flex min-w-0 flex-1 items-center gap-1"),
		Span(
			g.Attr("data-agent-model-name", ""),
			g.Attr("title", "Model"),
			Class("min-w-0 truncate text-xs text-fg2"),
			g.Text(agentModelFriendly(v.Model)),
		),
		agentModelSheet(v).Node(),
	)
}

// agentModelFriendly is the model's name as the header shows it: the last
// part of its id ("vendor/model-v2.5" → "model-v2.5", modelName), or — no
// model set — the server default's, or "Default model" when the server names
// none.
func agentModelFriendly(slug string) string {
	if n := modelName(slug); n != "" {
		return n
	}
	if n := modelName(agents.DefaultModelOption()); n != "" {
		return n
	}
	return "Default model"
}

// agentModelSheet is the model line's ⓘ (InfoSheet): the exact model id, which
// Copy copies, and — for a repo-backed agent — the GitHub project it works in.
// Neither is drawn in the header itself.
func agentModelSheet(v AgentDetailView) InfoSheet {
	lead, code := "The exact model this agent runs:", v.Model
	if strings.TrimSpace(code) == "" {
		lead, code = "This agent runs the server's default model:", agents.DefaultModelOption()
	}
	var extra g.Node
	if v.Repo != "" {
		extra = P(g.Attr("data-agent-model-repo", ""), Class("text-sm text-fg2 [overflow-wrap:anywhere]"),
			g.Text("It works in the GitHub project "), Span(Class("font-mono"), g.Text(v.Repo)), g.Text("."))
	}
	// NOT Inline: the row is already the ⋯'s 44px tall (menuRowMin), so the ⓘ
	// is the full 44×44 button, its own box the thumb target.
	return InfoSheet{ID: AgentModelSheetID, Label: "About this agent's model", Heading: "Model",
		Lead: lead, Code: code, Extra: extra}
}

// agentModelItem is the ⋯ menu's "Change model": it opens agentModelPopover.
func agentModelItem() g.Node {
	return Button(
		Type("button"),
		g.Attr("role", "menuitem"),
		g.Attr("data-agent-action", "model"),
		g.Attr("popovertarget", AgentModelID),
		Class("press flex min-h-[44px] w-full items-center rounded-lg px-3 text-sm font-medium text-fg transition hover:bg-s2"),
		g.Text("Change model"),
	)
}

// agentModelPopover is the model picker, in a popover the ⋯ menu's "Change
// model" opens (the rename dialog's shape, renamePopover): the searchable
// combobox that hx-posts the chosen model to POST /agents/{id}/model with form
// field `model` (empty = the server default). Picking autosaves — and restarts
// the agent, which its dropdown's note and the "Restarting…" line say. A
// successful post answers 200 + HX-Trigger: agents:changed (the strip
// refreshes), and the script below writes the new name into the header's model
// line and its ⓘ, so the page reads the model it now runs without a reload.
func agentModelPopover(v AgentDetailView) g.Node {
	ids := strconv.FormatInt(v.ID, 10)
	return Div(
		ID(AgentModelID),
		g.Attr("popover", "auto"),
		g.Attr("role", "dialog"),
		g.Attr("aria-label", "Change model"),
		hx("hx-boost", "false"),
		// overflow-visible: the combobox's list hangs below its input.
		Class("inset-x-0 bottom-auto top-[max(0.5rem,10vh)] mx-auto my-0 w-[min(28rem,calc(100vw-1rem))] overflow-visible rounded-xl border-0 bg-s1 p-0 text-fg shadow-2xl ring-1 ring-line backdrop:bg-black/40"),
		Form(
			hx("hx-post", "/agents/"+ids+"/model"),
			// Autosave: picking a model dispatches `change` on the hidden
			// [data-combobox-hidden] input (cbPick); scope the trigger to that
			// input so typing+blur in the filter box never submits.
			hx("hx-trigger", "change from:[data-combobox-hidden]"),
			hx("hx-swap", "none"),
			hx("hx-disabled-elt", "find [data-combobox-input]"),
			hx("hx-on::after-request", agentModelSavedJS),
			g.Attr("data-agent", v.Name),
			// What the header's line and the ⓘ read once the server default
			// ("" ) is picked: the script cannot work out either itself.
			g.Attr("data-model-default-name", agentModelFriendly("")),
			g.Attr("data-model-default-code", agents.DefaultModelOption()),
			Class("flex flex-col gap-3 p-4"),
			P(Class("text-sm font-semibold text-fg"), g.Text("Change model")),
			// The visible label is the model's NAME (last '/'-segment); the
			// hidden input still submits the FULL slug.
			modelFieldWithDisplay(v.Model, "Selecting a model restarts the agent", modelName(v.Model)),
			Span(g.Attr("data-model-saving", ""), Class("hidden text-xs text-st-warning-fg"), g.Text("Restarting the agent…")),
			Div(
				Class("flex items-center gap-2"),
				Button(
					Type("button"),
					g.Attr("popovertarget", AgentModelID),
					g.Attr("popovertargetaction", "hide"),
					Class("press inline-flex min-h-[44px] items-center justify-center rounded-xl px-4 text-sm font-medium text-fg2 ring-1 ring-inset ring-edge transition hover:bg-s2"),
					g.Text("Close"),
				),
			),
		),
	)
}

// agentModelSavedJS is the model form's after-request: on success it shows
// "Restarting…", writes the chosen model's name into the header's model line
// (agentModelFriendly's rule: the id's last part, or — the server default
// picked, an empty value — the form's data-model-default-name) and its full id
// into the ⓘ's code (data-model-default-code for the default), both drawn once
// with the page, and records the switch for telemetry.
const agentModelSavedJS = `if(event.detail.successful){var s=this.querySelector('[data-model-saving]');if(s)s.classList.remove('hidden');` +
	`var h=this.querySelector('[data-combobox-hidden]'),v=((h&&h.value)||'').trim();` +
	`var n=document.querySelector('[data-agent-model-name]');if(n)n.textContent=v?v.split('/').pop():(this.getAttribute('data-model-default-name')||'');` +
	`var c=document.querySelector('#` + AgentModelSheetID + ` [data-info-code]');if(c)c.textContent=v||(this.getAttribute('data-model-default-code')||'');` +
	`try{window.cgTrack('model.switch',{agent:this.getAttribute('data-agent')||'',model:v});}catch(e){}}`

// The agent page's model elements (agentModelControl).
const (
	AgentModelID      = "agent-model"
	AgentModelSheetID = "agent-model-info"
)

// agentMenuSlot is the header's ⋯ menu (agentActionsMenu) in its own element,
// drawn once with the page — the strip's refresh never replaces it (its
// Start/Stop follows the strip's status by a stylesheet rule); nothing for a
// view with no card.
func agentMenuSlot(a AgentCardView) g.Node { return agentMenuSlotWith(a, nil) }

// agentMenuSlotWith is agentMenuSlot with extra items first (nil: none; a
// gateway agent's Search this chat and model item).
func agentMenuSlotWith(a AgentCardView, extra g.Node) g.Node {
	if a.ID == 0 {
		return nil
	}
	return Span(ID(AgentMenuSlot), Class("inline-flex shrink-0"), agentActionsMenuWith(a, "start", extra))
}

// ChatSurfaceQueryParam is the query-string name the chat-log partial reads its
// surface from. Exported because internal/api parses it and a second spelling
// there would silently answer with the page surface for ever.
const ChatSurfaceQueryParam = "surface"

// chatLogSurfaceQuery renders the surface as a query fragment, or nothing for the
// page surface — so every existing chat-log URL is byte-identical to what it was.
func chatLogSurfaceQuery(s ChatSurface) string {
	if s == ChatSurfacePage {
		return ""
	}
	return "&" + ChatSurfaceQueryParam + "=" + string(s)
}

func agentChatPane(v AgentDetailView) g.Node {
	withSwitcher := v.Surface == ChatSurfacePage && v.Switcher != nil
	// officer: an officer's Chat tab (OfficerChatPane). Everything below that
	// is an AGENT's — its socket's form, its sessions, its presence — is left
	// out; everything the conversation is, is the same.
	officer := v.Officer != nil
	return Section(
		// hx-ext="sse" + sse-connect establishes the /events EventSource on the
		// detail page (the home shell connects on its own wrapper; the standalone
		// chat doc had none), so the sse:chat.reply trigger below actually fires.
		// Events dispatched here bubble to <body>, where the #chat-log listener
		// (from:body) catches them. (Not on an officer's page: it has its own
		// stream already, and a second would carry every event twice.)
		g.If(!officer, hx("hx-ext", "sse")),
		g.If(!officer, hx("sse-connect", "/events")),
		// relative: the session switcher is placed at its bottom, in the room
		// THIS SECTION reserves (switcherRoom, its bottom padding).
		//
		// 🔴 THE ROOM IS THE SECTION'S PADDING, NOT THE CHAT FORM'S, AND THAT IS
		// WHAT PINS THE COMPOSER ABOVE THE BAR (an operator report: with questions
		// waiting, the message bar was pushed down under the bottom bar). The bar
		// is absolute in the padding; the column's in-flow content — the
		// transcript, the composer last — is laid out in the content box above
		// it, so the composer's box ends at the bar's top. The form used to carry
		// the padding itself, which put the bar inside the form's own box and let
		// an overgrown column carry the composer down under it. (The asks block
		// that grew the column is gone: the asks are a badge in the header.)
		Class("flex flex-1 flex-col gap-2 min-h-0"+classIf(withSwitcher, " relative "+switcherRoom(false))),
		// 🔴 AND THE ROOM IS MARKED, SO THE BAR STEPS ASIDE FOR THE KEYBOARD
		// (switcherRoomPane): while <html data-keyboard> is set the bar is
		// hidden and this padding given back. Unmarked, the bar stayed over a
		// keyboard that resizes the page (the Android shell): the column's floor
		// (the header, the transcript's 7.5rem, a composer grown to its cap)
		// outgrew the shortened page, the composer was pushed down into this
		// room, and the bar — absolute, painted after it — covered its foot and
		// Send (an operator report, on the chief's chat).
		g.If(withSwitcher, switcherRoomMarkPane()),
		// 🔴 THE DRAWER IS OMITTED ON THE PANEL SURFACE AND THAT IS NOT A TIDY-UP.
		// sessionDrawer is `fixed inset-y-0 right-0`, and ChiefPanel's
		// `translate-x-full` makes the panel the containing block for every fixed
		// descendant — so inside the panel the drawer renders at the PANEL's right
		// edge and, when the panel is shut, is translated off-screen and inert with
		// it. The panel's chats are its own sessions dropdown instead
		// (chiefCurrentChat), absolute in the panel's OWN column, which needs no
		// viewport-relative positioning at all. See ChatSurface.
		//
		// ⚠ NOR ON A CHIEF'S PAGE: its chats are the sessions dropdown on the bar
		// under the header (chiefCurrentChat), and nothing there opens a drawer.
		g.If(v.Surface != ChatSurfaceChiefPanel && v.ChiefChat == nil && !officer, sessionDrawer(v)),
		// The header's asks badge's live refresh, which must sit INSIDE this
		// SSE section (askerAsksRefresh). No asks block: the asks are the
		// header's badge, answered on the Asks page.
		g.If(v.Surface == ChatSurfacePage && v.AsksSrc != "", askerAsksRefresh(v.AsksSrc)),
		// What the retired list's card said under its title (agent_actions.go).
		g.If(v.Surface == ChatSurfacePage && v.Card.ID != 0, agentNotices(v.Card)),
		// The rename offer, when the agent's work has moved on from its name.
		g.If(v.Surface == ChatSurfacePage, driftBanner(v.Drift)),
		// 🔴 NO CHAT BAR IN A CHIEF'S CHAT PANE: its chats are the sessions
		// dropdown on the bar over the pane (chiefCurrentChat), whose trigger
		// names the chat on screen (chief_chats.go); its context chip is the
		// page header's (chief_header_info.go), the panel trigger's.
		//
		// An officer's questions, above its conversation and outside its
		// scroll (officerQuestionsSlot).
		g.If(officer, officerQuestionsSlot(v)),
		Div(
			ID("chat-log"),
			// 🔴 NO CARD AROUND THE TRANSCRIPT: the messages sit straight on the
			// page, as a mirrored session's Rendered view draws them (#mv-log). It
			// was a bordered, tinted, rounded box with its own padding — on the
			// chief's page that read as a different kind of screen from every
			// other session (an operator report). py-1 keeps a focus ring at the
			// scroll edge from being clipped; the column's own gutter is the sides'.
			//
			// 🔴 min-h-[7.5rem], NOT min-h-0: THE TRANSCRIPT'S FLOOR. The
			// conversation keeps a strip on screen whatever else the column holds
			// (a notice, the drift banner), and the column's in-flow content never
			// outgrows it (which is what slid the composer under the switcher,
			// when an asks block shared the column).
			Class("flex flex-1 flex-col gap-3 overflow-auto py-1 min-h-[7.5rem] [&[data-cg-unlaid]>*]:invisible"),
			// 🔴 THE TRANSCRIPT IS NOT PAINTABLE UNTIL IT IS LAID OUT. The parser
			// can paint mid-document — under load, between any two tags — and a
			// frame of this log before window.__cgLayoutLog runs shows it raw and
			// scrolled to the top, then everything moves (measured: 0.50 at 390px,
			// one open in three, with the host at load 64). Its children are
			// invisible (still laid out, so the clamp can measure them) until the
			// layout call, or start(), removes this; content that becomes visible
			// is not a layout shift. A <noscript> rule shows them without script.
			// #chat-form carries the same marker (see there).
			g.If(v.Surface == ChatSurfacePage, g.Attr("data-cg-unlaid", "")),
			// 🔴 EVERY CHAT OPENS AT ITS NEWEST MESSAGE, THE CHIEF'S INCLUDED (an
			// owner decision). A chief's chat used to come back where its reader
			// left it (a per-chat scroll memory): it opened part-way up, every
			// time it had been left anywhere but its very end.
			// Live-refresh the transcript from the canonical server state when a chat
			// reply is persisted (chat.reply). This is what makes a KICKOFF turn — which
			// streams server-side, NOT over this page's WS — appear live without a
			// reload. chat.reply fires only AFTER a turn completes+persists, so swapping
			// to the server transcript is safe; agentChatScript additionally cancels
			// this refresh (htmx:beforeRequest) while a WS turn is mid-stream so it can
			// never clobber an in-flight streamed turn.
			// task:changed is dispatched on <body> by the completion banner's
			// Mark-complete button so the log (and its banner) re-fetch and reflect
			// the task's new status live; sse:chat.reply covers the agent-finished
			// reveal (a just-finished task surfaces its banner without a reload).
			// 🔴 THE SURFACE TRAVELS WITH THE REFETCH URL. This partial re-renders
			// #chat-log's children, and one of those children is the chief intro —
			// which must be absent the moment the thread HAS content. A refetch that
			// dropped the surface would render the intro on a surface that never shows
			// it (harmless) or, worse, keep rendering it in the panel after the first
			// message because the server no longer knew where it was answering.
			hx("hx-get", chatLogSrc(v)),
			hx("hx-trigger", chatLogPaneTrigger(v)),
			hx("hx-target", "this"),
			// 🔴 settle:0ms IS LOAD-BEARING: IT IS WHAT KEEPS A LIVE CARD LISTENING
			// ACROSS A RE-RENDER. htmx attaches a swapped-in element's listeners at
			// SETTLE, 20ms after the swap by default, and the swap has already cleaned
			// up the old elements, so for those 20ms a dispatch card this log draws
			// (ui.liveCard) hears nothing: an agent.changed landing in the gap was
			// dropped and the card kept the state the log rendered (measured: after
			// the chief note's re-render, an agent.changed landing 2ms and 1ms
			// before the new card's htmx:load, in 2 runs of 6, each lost; the card
			// ended on a stale state). At 0 htmx settles in the same task as the swap, so
			// there is no gap for an event to land in. Pinned by TestTheChatLogSettlesInTheSwap.
			hx("hx-swap", "innerHTML "+ChatLogSettle),
			// The version of the transcript drawn here (ChatLogBody): every refetch
			// above sends it back, and the server answers 204 — no body, no swap —
			// when what it would draw is still exactly this.
			chatLogVersioned(v),
		),
		chatNewMessages(),
		// An officer's composer (OfficerChatComposer: THE composer, its
		// microphone, paperclip, nonce and pending bubble), posting to the
		// officer's chat route, in the agent form's place.
		g.If(officer, officerPaneComposer(v)),
		g.If(!officer, Form(
			ID("chat-form"),
			// 🔴 hx-boost="false" IS LOAD-BEARING AND IT IS A FIXED DEFECT, NOT A
			// PRECAUTION. This form carries no action, no method and no hx verb: its
			// submit is intercepted by agentChatScript and sent over the WebSocket. But
			// both hosting documents set hx-boost="true" on <body>, and htmx BOOSTS any
			// descendant form that has no verb of its own — inheritance, so nothing here
			// had to opt in. A boosted form with no action submits a GET of the CURRENT
			// URL, and the app's own `e.preventDefault()` does NOT stop it: htmx's submit
			// listener issues the request regardless of defaultPrevented.
			//
			// 🔴 AND THE RESPONSE LANDS WHEREVER THE NEAREST hx-target SAYS. On the
			// agent-detail and operator PAGES no ancestor declares one, so a boosted send
			// re-swapped the whole body with the same page — invisible, and the reason
			// this survived for as long as it did. Inside the chief slide-out,
			// #chief-panel-body declares hx-target="this" + hx-swap="innerHTML", and htmx
			// resolves an INHERITED "this" to the element that declared it — so pressing
			// Send fetched /tmux and swapped the ENTIRE PAGE into the panel body,
			// destroying #chat-form and #chat-input outright. The operator's message was
			// on the WebSocket, and the box they typed it in was gone.
			//
			// MEASURED in Chromium via a probe on the real click path, pinned to a
			// COMMIT rather than a day because that is the reproducible form:
			// htmx:configRequest on #chat-form with path=<the page url>, then
			// beforeSwap/afterSwap targeting #chief-panel-body, then no #chat-input in the
			// document — 4 of 4 runs at 6a7904957 and 2 of 2 at dcc080998, i.e. it predates
			// the commit CI first caught it on. The nearest hx-target ancestor was read
			// back as `chief-panel-body`, which is the half a reader would not guess.
			//
			// ⚠ IT IS ON THE FORM RATHER THAN ON THE PANEL BODY BECAUSE THE FORM IS WHAT
			// IS TRUE EVERYWHERE. One attribute fixes both surfaces and says the actual
			// invariant: this form is not an htmx request source. A blanket
			// hx-boost="false" on the panel body would also stop boosting <a> links inside
			// the panel, which is a different decision — note that any such link is still
			// exposed to the same inherited-target hazard, and would swap its destination
			// page into the panel.
			g.Attr("hx-boost", "false"),
			// 🔴 A REAL FORM UNDER THE SOCKET. The message normally travels over this
			// page's WebSocket (agentChatScript), which streams the reply back. But a
			// form with no action and no method can only be sent by that script: when
			// it had not run, or its socket was not open, pressing Send did NOTHING —
			// no message, no error. With method + action the browser can send it
			// itself (POST /agents/{name}/send, which runs the same turn and answers
			// with a redirect back here), and agentChatScript hands it over whenever
			// the socket cannot take it. The nonce makes a message that went both ways
			// one message (ComposerView.Nonce).
			Method("post"),
			Action(AgentSendPath(v.Name)+"?session="+strconv.FormatInt(v.ActiveSessionID, 10)),
			Input(Type("hidden"), Name("session"), Value(strconv.FormatInt(v.ActiveSessionID, 10))),
			g.If(v.SendNonce != "", Input(ID("chat-nonce"), Type("hidden"), Name("nonce"), Value(v.SendNonce))),
			// The chat WS target agent, read by agentChatScript so its boost-safe
			// init derives the agent from the LIVE form (never a stale closure from
			// a previously-visited page).
			g.Attr("data-agent", v.Name),
			// The active chat session id — appended to the WS URL so the socket talks
			// to the active session's gateway context. Switching sessions re-renders
			// the page (boosted nav) with a new data-session, so the boost-safe WS
			// re-inits onto the new session.
			g.Attr("data-session", strconv.FormatInt(v.ActiveSessionID, 10)),
			// A chief's chat says while it is on screen, so its reply is pushed
			// only to an owner away from it (ChatPresenceJS).
			g.If(v.ChiefChat != nil && v.ActiveSessionID > 0, g.Attr(ChatPresenceAttr, ChatPresencePath(v.Name, v.ActiveSessionID))),
			// In-flow flex-none input bar at the BOTTOM of the chat pane (was fixed
			// bottom-0 + a pb-28 spacer, which left a dead gap). Now #chat-log (flex-1)
			// fills down to it with no gap; h-dvh + the dynamic viewport handle the
			// mobile keyboard (the shell shrinks, keeping the input visible). It sits
			// inside Main (already chatColumnWidth() inside the lg:pl-72 column), so no
			// width/offset classes here.
			// No divider above it: the transcript is not a card (see #chat-log),
			// so there is no box for a rule to close.
			// The switcher's room is the pane's padding, below this form (see
			// agentChatPane's section).
			Class("flex-none pt-1 [&[data-cg-unlaid]]:invisible"),
			// 🔴 INVISIBLE UNTIL THE TRANSCRIPT IS LAID OUT, LIKE #chat-log's
			// children. The parser can stop mid-form (measured: a frame with only
			// its first hidden <input> parsed, the form 58px tall, then 102px when
			// its row arrived — a 0.00578 shift of the form at 390px, 3 opens in
			// 25 on two loaded cores, throttled). The layout call, the form's last
			// child, removes the marker from both; a hidden form growing moves
			// nothing a reader sees.
			g.If(v.Surface == ChatSurfacePage, g.Attr("data-cg-unlaid", "")),
			// The outcome of a send the browser submitted (see above), drawn by the
			// server on the page its redirect lands on.
			g.If(v.SendNotice != "", P(ID("chat-note"), g.Attr("role", "status"),
				g.If(v.SendNoticeOK, g.Attr("data-ok", "")),
				Class("pb-2 text-xs break-words "+chatNoteTone(v.SendNoticeOK)), g.Text(v.SendNotice))),
			dictateNote(v.Dictate, "chat-dictate-note", "pb-2"),
			// The attachments' status line and chips (attach.go), above the
			// row; hidden while empty.
			attachNote(chatAttach, v.Upload),
			attachBox(chatAttach, v.Upload),
			Div(
				Class("flex w-full items-end gap-2"),
				// The paperclip: the row's first control, as on a Terminal
				// view's one-row composer ("[📎][box][🎤][Send]").
				attachControlOrOff(chatAttach, v.Upload, v.UploadOff, ""),
				// The SAME look as every other message box (composerInputClass,
				// composerSendIconClass): a 16px input — iOS zooms the page on focusing
				// a smaller one, and this one was 14px — and 44px targets; Send is
				// the paper-plane icon button, named by aria-label and title.
				Textarea(
					ID("chat-input"),
					g.If(v.FocusComposer, g.Attr("autofocus", "")),
					Name("text"),
					Rows("1"),
					g.Attr("enterkeyhint", "send"),
					// Its draft, kept per device under this agent and chat session
					// (composer_draft.go).
					draftAttrs(AgentChatDraftKey(v.DraftUser, v.Name, v.ActiveSessionID), "chat-note"),
					Placeholder("Message the agent…"),
					Class(composerInputClass),
				),
				// The recording's waveform takes the box's place (dictate.go).
				dictateWave(v.Dictate, "chat-dictate"),
				dictateControl(v.Dictate, "chat-input", "chat-dictate-note", "chat-dictate"),
				g.If(v.Dictate == "" && v.DictateOff, dictateOffControl("chat-dictate-off")),
				// Send's place while recording: the ↑ that transcribes and
				// sends by clicking #chat-send (dictate.go).
				dictateSend(v.Dictate, "chat-dictate", DictateSendIcon, []string{"chat-send"}, []string{"chat-send"}),
				Button(
					Type("submit"),
					ID("chat-send"),
					g.Attr("aria-label", "Send"),
					g.Attr("title", "Send"),
					Class(composerSendIconClass),
					sendIcon(),
				),
			),
			// The transcript's layout, applied before it can be painted (see
			// window.__cgLayoutLog in agentChatScript): the form's LAST child, so
			// a frame the parser yields after this long script paints a whole
			// form, and nothing between the log and it is a script the parser
			// could yield after. The page surface only: the chief panel's body
			// arrives by an htmx swap, whose afterSwap hook lays it out in the
			// same task.
			g.If(v.Surface == ChatSurfacePage, Script(g.Raw(`window.__cgLayoutLog && window.__cgLayoutLog();`))),
		)),
		// Without script nothing removes data-cg-unlaid: show the transcript
		// and the form anyway.
		g.If(v.Surface == ChatSurfacePage, NoScript(StyleEl(g.Raw(`#chat-form, #chat-log > * { visibility: visible !important; }`)))),
		// The box grows with its text (composer_fit.go), the same one script as
		// the mirrored composer's — it travels with the pane for the chief panel.
		// First after the form, with the draft's (composer_draft.go), so a
		// restored draft is in the box, sized, before the pane is painted.
		// (An officer's composer brings its own.)
		g.If(!officer, composerFitScript()),
		g.If(!officer, composerDraftScript()),
		g.If(v.FocusComposer, composerFocusScript(v.Surface)),
		// The session switcher, below the input (switcher.go): the page's
		// only — the chief panel is a pane inside another page. After the
		// draft's script, which must size a restored draft before anything
		// below the form is parsed.
		g.If(withSwitcher, switcherBar(v.Switcher, false)),
		// The microphone's script travels WITH the pane, so the chief panel —
		// which renders this pane into another page — gets it too. It is built
		// to run again on every swap (dictate.go).
		g.If(!officer, dictateScript(v.Dictate)),
		// The paperclip's script travels with the pane too (the chief panel):
		// it binds once per #chat-form, so a swapped-in form is bound again.
		g.If(!officer, attachScript(chatAttach, v.Upload)),
		// The live stream's tool-call grouping (tool_groups.go): with the pane, so
		// the chief panel's copy of it groups too.
		toolGroupScript(),
		// The chat's client in officer mode, after its composer (the agent
		// page's is in its head: AgentDetailPage).
		g.If(officer, officerChatScript()),
	)
}

// chatLogSrc is #chat-log's partial: an agent's session's, or an officer's
// chat's own route (OfficerChatMode.LogSrc).
func chatLogSrc(v AgentDetailView) string {
	if v.Officer != nil {
		return v.Officer.LogSrc
	}
	return "/ui/agents/" + v.Name + "/chat-log?session=" + strconv.FormatInt(v.ActiveSessionID, 10) + chatLogSurfaceQuery(v.Surface)
}

// chatLogPaneTrigger is #chat-log's hx-trigger, by the pane's mode: an
// agent's (chatLogTrigger), or an officer chat's (officerChatLogTrigger).
func chatLogPaneTrigger(v AgentDetailView) string {
	if v.Officer != nil {
		return officerChatLogTrigger(v.Officer.EventID)
	}
	return chatLogTrigger(v.Name)
}

// ChatLogSettle is #chat-log's swap modifier: settle in the swap's own task (see there).
const ChatLogSettle = "settle:0ms"

// chatLogTrigger is #chat-log's hx-trigger: the events on which the transcript
// re-fetches its partial from the server.
//
//   - sse:chat.reply — a turn was persisted (the kickoff turn included).
//   - task:changed — the completion banner's Mark-complete button.
//   - sse:agent.changed for THIS agent — its status moved.
//   - sse:chat.turn for THIS agent — a conversation of it started or stopped
//     working (internal/api countSessionTurn), from ANY door: another tab,
//     `muster chief ask`, a plugin delivery, a hand-back. The refetch draws
//     "working…" from the server's count, so an open chat shows a turn it did
//     not start (and hides it when the turn ends).
//   - htmx:sseOpen — the page's /events stream (re)opened. 🔴 A broadcast is
//     sent ONCE; one fired before this page's stream was open (a turn stored in
//     the moment between the page rendering and its stream connecting, or while
//     it was reconnecting) never arrives, and the page showed "working" for
//     ever. Re-fetching when the stream opens catches up on whatever it missed
//     (e2e agent-composer: "a reply stored before the event stream connects").
//     A page restored from the back/forward cache reopens its stream
//     (restore.go), so this arm is also how the restored transcript catches up.
//
// 🔴 THE agent.changed ARM IS WHAT CLEARS "Provisioning agent…" WHEN NO MESSAGE
// EVER ARRIVES. The provisioning row and the empty state are both decided
// server-side from the status (chatIsProvisioning), and before this arm the
// only things that re-rendered them were a persisted message (chat.reply) or a
// streamed delta (agentChatScript's hideProvisioning). An agent brought up with
// no kickoff note — a Start of a saved agent, a claude-code agent — reaches
// `running` with neither, so a page opened while it was provisioning showed the
// row for ever and never showed "No messages yet". internal/agentstatus's
// promoter broadcasts agent.changed on exactly that provisioning → running move
// (api.Server.BroadcastAgentChanged), so re-fetching on it re-renders both from
// the one predicate rather than a second copy of it in JS.
//
// ⚠ THE FILTER KEEPS IT TO THIS AGENT. agent.changed fires for every agent in the
// fleet, with Data {"id":"<name>"} (api.Server.broadcast); unfiltered, every
// other agent's churn would re-fetch this transcript. A refetch while a WS turn
// is mid-stream is still cancelled by agentChatScript's htmx:beforeRequest guard,
// which keys on the element, not the event.
//
// ⚠ IT IS ONLY AS LIVE AS THE BROADCASTS. A restart of an agent that was already
// kicked off is NOT covered: agentprovision.Adapter.Start stores `running` for it
// at once, the promoter (which only promotes stored `provisioning`) never fires,
// and nothing broadcasts when its instance later becomes ready — so a page opened
// in that window still holds the row until a message or a reload.
// chatNoteTone is the colour of the chat form's notice: plain for good news.
func chatNoteTone(ok bool) string {
	if ok {
		return "text-fg2"
	}
	return "text-st-error-fg"
}

// ChatLogVersionHeader carries the #chat-log version both ways: the server's
// version of the partial it sent (response), and the version the page holds
// (request). A refetch whose version still matches is answered 204, which htmx
// does not swap (its default responseHandling), so the page keeps its DOM.
const ChatLogVersionHeader = "Muster-Chat-Log-Version"

// THE "NEW MESSAGES" BUTTON (chatNewMessages; agentChatScript's follow). A chat
// opens at its newest message and follows what arrives — a message, a streamed
// reply, content that grows after it was drawn — while its reader is at the
// end. Scrolled up to read, it stops following, and this button shows once
// something new arrives; a press goes back to the end and follows again.
const (
	ChatNewMessagesID = "chat-new-messages"
	// ChatNewMessagesStatusID is the polite live region that says the button
	// appeared (empty while it is hidden).
	ChatNewMessagesStatusID = "chat-new-messages-status"
	ChatNewMessagesLabel    = "New messages: go to the latest"
	ChatNewMessagesText     = "New messages"
)

// chatNewMessages is the button, over the transcript's bottom edge. Its
// wrapper is a zero-height box between #chat-log and #chat-form (the pane is
// a gap-2 column, so -mt-2 takes back the gap it adds): nothing in the
// column moves for it. It is drawn hidden; agentChatScript shows it. Outside
// #chat-log, whose refetch swaps every child.
//
// 🔴 CENTRED BY A FLEX ROW, NEVER BY A TRANSLATE ON THE BUTTON. `.press:active`
// is `transform: scale(.97)` (input.css), and it outranks a translate utility
// on the same element: pressed, a `-translate-x-1/2` button lost its offset
// and jumped half its width sideways under the finger, and a phone's tap then
// landed beside it — no click (e2e chat-scroll-bottom on a phone). The row
// lets taps through (pointer-events-none) except on the button.
func chatNewMessages() g.Node {
	return Div(
		Class("relative -mt-2 h-0 flex-none"),
		Span(ID(ChatNewMessagesStatusID), Role("status"), g.Attr("aria-live", "polite"), Class("sr-only")),
		Div(
			Class("pointer-events-none absolute inset-x-0 bottom-2 z-10 flex justify-center"),
			Button(
				ID(ChatNewMessagesID),
				Type("button"),
				g.Attr("hidden", ""),
				g.Attr("aria-controls", "chat-log"),
				g.Attr("aria-label", ChatNewMessagesLabel),
				Class("press pointer-events-auto inline-flex min-h-[44px] items-center gap-1 whitespace-nowrap rounded-full bg-accent px-4 text-sm font-semibold text-on-accent shadow-lg"),
				g.Text(ChatNewMessagesText),
				Span(g.Attr("aria-hidden", "true"), g.Text("↓")),
			),
		),
	)
}

// ChatLogBody renders #chat-log's inner HTML for v and its version: a hash of
// exactly those bytes. The page (chatLogVersioned) and the partial
// (api.Server.handleAgentChatLog) both get theirs from here, so "unchanged"
// means "the server would draw the same bytes" — new messages, a status move
// (the provisioning row), the task banner and the surface all change it, with
// no list of inputs to keep in step.
//
// 🔴 WHY THE REFETCH IS CONDITIONAL: every open of an agent page sent its whole
// transcript TWICE. The document carries it, and then the htmx:sseOpen arm of
// chatLogTrigger re-fetched all of it (~72 KB at chatHistoryCap's 200 messages)
// the moment the event stream connected, and swapped it in again. That arm
// exists to catch a broadcast missed between render and connect, so it cannot
// simply go; with the version it costs a 204 unless something really did change.
func ChatLogBody(v AgentDetailView) ([]byte, string, error) {
	var b bytes.Buffer
	if err := chatLogInner(v).Render(&b); err != nil {
		return nil, "", err
	}
	return b.Bytes(), chatLogVersionOf(b.Bytes()), nil
}

// dispatchVersionInLog matches a card's version attribute inside the log.
var dispatchVersionInLog = regexp.MustCompile(` data-dispatch-version="[0-9]+"`)

// chatLogVersionOf is the log's version: its bytes' digest, with every card's
// data-dispatch-version left out. 🔴 A card's version changes on every render
// (it is the render's clock), so hashing it made every refetch a 200 and a
// re-render; it orders card swaps (dispatchCardGuardJS), it is not content.
func chatLogVersionOf(body []byte) string {
	body = dispatchVersionInLog.ReplaceAll(body, nil)
	// A time label's "3m ago" is the clock's too (chat_time.go): its datetime
	// stays in, so a message's time still counts.
	body = chatTimeText.ReplaceAll(body, []byte("$1$2"))
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:12])
}

// chatLogVersioned is #chat-log's content plus its data-chat-version, which
// agentChatScript sends back on every #chat-log refetch (ChatLogVersionHeader)
// and replaces from each 200's header.
func chatLogVersioned(v AgentDetailView) g.Node {
	body, ver, err := ChatLogBody(v)
	if err != nil {
		return chatLogInner(v) // no version: every refetch is answered in full
	}
	return g.Group{g.Attr("data-chat-version", ver), g.Raw(string(body))}
}

// ChatLogRefetchEvent is dispatched on #chat-log itself to re-fetch it:
// agentChatScript's owedRefetch, when a turn ends with a refetch owed.
const ChatLogRefetchEvent = "muster:chat-refetch"

func chatLogTrigger(agentName string) string {
	quoted, _ := json.Marshal(agentName) // a string always marshals
	return ChatLogRefetchEvent + ", sse:chat.reply from:body, task:changed from:body, " +
		"sse:agent.changed[JSON.parse(detail.data).id===" + string(quoted) + "] from:body, " +
		"sse:chat.turn[JSON.parse(detail.data).id===" + string(quoted) + "] from:body, " +
		"htmx:sseOpen from:body"
}

// sessionDrawer renders the previous-sessions UI as a slide-out RIGHT-side
// drawer, toggled by the header's chatHistoryButton (a <label for="session-drawer">).
// It uses the pure-CSS checkbox-hack, so opening/closing needs no JS at all and
// is boost-safe. (Both hosting documents — AgentDetailPage and OperatorPage — do
// in fact include appScript; the Enter/Space activation of the label-buttons
// below rides on it. But the CSS toggle and the checkbox's own keyboard
// operability do not, so the drawer degrades correctly without it.)
//
//   - a visually-hidden peer checkbox #session-drawer (class="peer sr-only") —
//     which is ALSO the drawer's JS-free keyboard control: sr-only is clip/1px,
//     not display:none, so it stays natively focusable and Space toggles it,
//   - the backdrop and the panel are PEER-SIBLINGS after the checkbox, so
//     peer-checked:* selectors drive them,
//   - the panel slides in via translate-x-full → peer-checked:translate-x-0,
//   - the backdrop is hidden → peer-checked:block and is itself a <label> for the
//     same checkbox, so tapping it closes the drawer.
//
// The panel lists the agent's sessions (most-recently-active first). Each session
// is a BOOSTED SPA link to <base>?session=<id>, so picking one body-swaps the
// page with that session's transcript and the WS reconnects fresh via
// agentChatScript's boost-safe init. The active session is highlighted. Shared by
// the agent-detail and operator panes.
//
// ⚠ IT USED TO CARRY AN OPERATOR SPECIAL CASE, sending the reserved operator's
// sessions to /operator rather than /agents/{name}. Task #633 deleted that page,
// so every agent's drawer links into the agent-detail route.
func sessionDrawer(v AgentDetailView) g.Node {
	links := make([]g.Node, 0, len(v.Sessions)+1)
	archivedShown := false
	for _, sess := range v.Sessions {
		// A chief's archived chats come last (agents.SwitcherOrder), under a
		// heading of their own.
		if sess.Archived && !archivedShown {
			archivedShown = true
			links = append(links, H3(Class("mt-2 px-1 text-[11px] font-semibold uppercase tracking-wide text-muted"), g.Text(chiefArchivedLabel)))
		}
		// A chat title is LLM- or user-written and routinely carries markdown;
		// the drawer shows what a reader of it would see (textplain).
		title := textplain.Title(sess.Title)
		if title == "" {
			title = "New chat"
		}
		cls := "press flex min-h-[44px] items-center rounded-xl px-3 py-2 text-sm transition ring-1 ring-inset "
		if sess.Active {
			cls += "bg-accent/15 text-fg ring-accent/50"
		} else {
			cls += "bg-s1 text-fg2 ring-line hover:bg-s2"
		}
		links = append(links, A(
			Href(AgentSessionHref(v.Name, sess.ID)),
			// Boosted SPA nav: picking a session body-swaps the page (transcript +
			// fresh data-session); agentChatScript's boost-safe init reconnects the WS
			// to the picked session. Boosting is a safe top-level body swap.
			Class(cls+" gap-2"),
			Span(Class("mr-auto truncate"), g.Text(title)),
			g.If(v.ChiefChat != nil, chiefChatRowExtras(sess)),
			g.If(!sess.LastActive.IsZero(),
				Span(Class("shrink-0 text-xs text-muted"), g.Text(relTimeString(sess.LastActive)+" ago")),
			),
		))
	}

	return Div(
		// The checkbox + backdrop + panel live under this common parent so the
		// peer-checked:* utilities on the siblings select off the checkbox.
		//
		// 🔴 The checkbox is NOT aria-hidden and NOT tabindex="-1", and that is
		// load-bearing. sr-only is clip/1px, not display:none, so the checkbox is
		// natively focusable; hiding it from the a11y tree while leaving it
		// focusable is precisely what axe's aria-hidden-focus forbids. An earlier
		// revision closed that rule by ALSO stripping it from the tab order — and
		// that made the whole drawer mouse/touch-only, because a <label for> has
		// NO native keyboard activation and nothing implemented Enter/Space for
		// the labels. Do NOT re-add either attribute.
		//
		// The accessible form of the checkbox hack is the opposite: leave it in
		// the tab order and give it a real name (aria-label is permitted on an
		// <input>, unlike on a bare <label>). A keyboard user then Tabs to "Chat
		// history" and presses Space to open AND close the drawer, with no JS at
		// all. Focus is made VISIBLE by the #session-drawer:focus-visible rule in
		// web/css/input.css — an outline on a 1px-clipped element would not be.
		Input(Type("checkbox"), ID(sessionDrawerID), Class("peer sr-only"),
			g.Attr("aria-label", "Chat history")),
		// Backdrop: hidden until checked; itself a label that unchecks on tap.
		// NO aria-label: a bare <label> has no widget role, so aria-label is
		// PROHIBITED on it (axe aria-prohibited-attr) and is simply dropped by the
		// a11y tree — the name has to come from the label's own content, hence the
		// visually-hidden span.
		Label(
			g.Attr("for", sessionDrawerID),
			Class("fixed inset-0 z-30 hidden bg-black/60 peer-checked:block"),
			Span(Class("sr-only"), g.Text("Close chat history")),
		),
		// Panel: off-screen right, slides in when checked.
		Div(
			g.Attr("role", "dialog"),
			g.Attr("aria-label", "Chat history"),
			Class("fixed inset-y-0 right-0 z-40 flex w-80 max-w-[85vw] translate-x-full flex-col bg-s1 shadow-2xl shadow-black/50 ring-1 ring-line transition-transform duration-200 ease-out motion-reduce:transition-none peer-checked:translate-x-0"),
			Div(
				Class("flex items-center gap-2 border-b border-line px-4 py-3"),
				H2(Class("mr-auto text-sm font-semibold text-fg"), g.Text("Chat history")),
				// Same rule as the backdrop label above: aria-label is prohibited on
				// a role-less <label>, so the accessible name is visually-hidden
				// content instead.
				//
				// role="button" + tabindex="0" IS claimed here — and honoured, by
				// appScript's delegated label[role="button"] Enter/Space handler
				// (see chatHistoryButton). Without it an open drawer could only be
				// closed with a pointer: the backdrop below is deliberately left
				// pointer-only (a full-screen tab stop is worse than none), so this
				// is the in-drawer keyboard close. Space on the #session-drawer
				// checkbox remains the JS-free fallback.
				Label(
					g.Attr("for", sessionDrawerID),
					g.Attr("role", "button"),
					g.Attr("tabindex", "0"),
					Class("press inline-flex h-11 w-11 cursor-pointer items-center justify-center rounded-lg text-muted transition hover:bg-s2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
					g.Raw(`<svg class="h-5 w-5" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M5 5l10 10M15 5L5 15"/></svg>`),
					Span(Class("sr-only"), g.Text("Close chat history")),
				),
			),
			Div(
				Class("flex flex-1 flex-col gap-2 overflow-y-auto p-4"),
				// New chat is the header's ＋ button now (newChatButton); the drawer
				// just lists existing sessions.
				g.Group(links),
			),
		),
	)
}

// chatLogInner renders the INNER content of #chat-log: the persisted transcript
// bubbles, the provisioning indicator (while the agent is still coming up), and
// the hidden working indicator. It is shared by the full-page render
// (agentChatPane) and the GET /ui/agents/{name}/chat-log partial that the
// sse:chat.reply refresh swaps in — so a live refresh reproduces the exact same
// children (and re-includes #chat-working so the WS client re-finds it).
// isSentinelReply reports whether an assistant text is a gateway "no textual
// reply" marker (or empty/whitespace) that should NOT render as a chat bubble.
// The agent gateway emits a sentinel (observed "NO_REPL", i.e. a
// truncated-looking "NO_REPLY") when a turn completes via tool calls with no
// closing narration — showing it as a bubble is pure noise.
func isSentinelReply(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return true
	}
	switch strings.ToUpper(t) {
	case "NO_REPLY", "NO_REPL", "NO REPLY", "(NO REPLY)":
		return true
	}
	return false
}

func chatLogInner(v AgentDetailView) g.Node {
	// items, not nodes: a run of consecutive tool rows is collapsed into one
	// group once the whole transcript is laid out (groupToolRuns, tool_groups.go).
	items := make([]logItem, 0, len(v.Messages)+2)
	paired := map[int]bool{} // tool_result rows already drawn with their call
	newest := -1             // the chief's newest reply: never folded
	if v.UnfoldNewest {
		newest = newestReply(v.Messages)
	}
	// answered is the answers of the latest "From <session>" cards, while the
	// chief's turn after them is drawn: its relay of an answer is collapsed
	// (dedupRelay). Any other user row ends it.
	var answered []string
	// The moment (?at=, AgentMomentHref): the prompt row of the turn that made
	// the item. Its marker goes BEFORE it — before the first message at or
	// past it, or at the end when none is — so the whole turn follows.
	marked := v.MomentID <= 0
	now := v.Now
	if now.IsZero() {
		now = time.Now()
	}
	split := v.Split == nil
	for i := 0; i < len(v.Messages); i++ {
		m := v.Messages[i]
		if !split && i >= v.SplitAt {
			items = append(items, logItem{node: v.Split})
			split = true
		}
		if !marked && m.ID >= v.MomentID {
			items = append(items, logItem{node: momentMarker(v.MomentID)})
			marked = true
		}
		switch m.Kind {
		case "tool_call":
			// Pair with its tool_result (same ToolID) so the call + result render
			// as ONE collapsed chip, like the live stream. The result is looked for
			// AFTER the call, not only immediately after it: Claude Code issues
			// parallel calls before any result (call A, call B, result A, result B),
			// and a strictly-adjacent rule drew those as four chips.
			var result *ChatLine
			for j := i + 1; j < len(v.Messages) && m.ToolID != ""; j++ {
				if r := v.Messages[j]; r.Kind == "tool_result" && r.ToolID == m.ToolID && !paired[j] {
					paired[j] = true
					result = &r
					break
				}
			}
			// The chief's two cards are not tool rows: each ends a run of rows
			// (a card is never folded into a collapsed group). A call either card
			// cannot read falls through to its plain row.
			if card, ok := chiefToolCard(v, i, m, result); ok {
				items = append(items, logItem{node: card})
				continue
			}
			items = append(items, logItem{node: chatToolChip(m, result), toolState: toolChipState(result), toolMS: resultMS(result)})
			// A page tool's result is followed by its page card (page_card.go),
			// which ends the run of rows like any card — as the SERVER read the
			// page (PageCards), never as the result tells it; a page the viewer
			// cannot see has none.
			if pc, ok := v.PageCards[m.ToolID]; ok && result != nil && result.ToolOK {
				items = append(items, logItem{node: PageCard(pc, PageCardID(m.ToolID))})
			}
			// An attention_ask call is followed by its ask's inline card
			// (ask_card.go) — where it was asked, as the SERVER read the ask
			// (AskCards), never as the result tells it — ending the run of rows
			// like any card.
			if c, ok := v.AskCards[m.ToolID]; ok && result != nil {
				items = append(items, logItem{node: g.Raw(AskCardRow(c, AskCardRowID(c.ID)))})
			}
		case "tool_result":
			if paired[i] {
				continue // drawn with its call
			}
			// Defensive: an unpaired result still renders as its own chip.
			r := m
			items = append(items, logItem{node: chatToolChip(ChatLine{Kind: "tool_call", ToolID: m.ToolID, ToolName: m.ToolName}, &r), toolState: toolChipState(&r), toolMS: r.ToolMS})
		case ChatKindSpendCap:
			// An OpenRouter session's budget card (spend_cap.go): a card,
			// never a bubble, and never folded into a run of rows.
			var models []string
			if v.ChiefChat != nil {
				models = v.ChiefChat.NewChatModels
			}
			items = append(items, logItem{node: spendCapCard(m.Content, v.ChiefChat, models)})
		case ChatKindClaudeLimit:
			// The chief's Claude accounts at their limit (chief_limit.go): a
			// card, with Continue on OpenRouter where it is offered.
			items = append(items, logItem{node: claudeLimitCard(m.Content, v.ChiefChat, v.Surface)})
		case ChatKindAccountMoved:
			// The chief moved to another Claude account mid-turn: one line.
			items = append(items, logItem{node: accountMovedNote(m.Content)})
		default:
			// Skip an assistant "no reply" sentinel (or an empty bubble): the agent
			// gateway emits a marker (e.g. NO_REPLY) when the turn finished via tool
			// calls with no closing narration — rendering it as a bubble is just noise.
			if m.Role == "assistant" && isSentinelReply(m.Content) {
				continue
			}
			// muster's delivery of the owner's answer to the chief's question:
			// the chief's input, not a line of the person's (its card already
			// shows the answer). Never drawn as their bubble.
			if IsAttentionAnswerDelivery(m.Role, m.Typed, m.Content) {
				continue
			}
			// A plugin message muster relayed to the chief is muster's turn, not
			// the person's: a collapsed system row, never their bubble.
			if m.Relay != nil {
				items = append(items, logItem{node: relayRow(m)})
				continue
			}
			// A session's answer to a routed request, as the SERVER read it
			// from the route's record (RouteAnswers): muster's turn, never the
			// person's bubble — a "From <session>" card (routed_card.go).
			if cards, ok := v.RouteAnswers[m.ID]; ok && m.ID > 0 && m.Role == "user" && !m.Typed && len(cards) > 0 {
				items = append(items, logItem{node: routeAnswerRow(m, cards)})
				answered = answered[:0]
				for _, c := range cards {
					answered = append(answered, c.Body)
				}
				continue
			}
			content := m.Content
			switch {
			case m.Role == "user":
				answered = nil
			case len(answered) > 0:
				content = dedupRelay(content, answered)
			}
			typer := ""
			if m.Role == "user" {
				typer = m.Typer
			}
			items = append(items, logItem{node: chatBubbleUnfolded(m.Role, content, m.ID, v.Mentions, i == newest, typer, m.Role == "user" && m.Terminal)})
			// Its time, under it (chat_time.go): a row of its own, never folded.
			if lbl := chatTime(m.Role, m.At, now); lbl != nil {
				items = append(items, logItem{node: lbl})
			}
		}
	}
	if !marked && len(v.Messages) > 0 {
		items = append(items, logItem{node: momentMarker(v.MomentID)})
	}
	if !split {
		items = append(items, logItem{node: v.Split})
	}
	if v.MomentGone {
		items = append(items, logItem{node: momentGoneNote()})
	}
	msgs := groupToolRuns(items)
	return g.Group{
		// The chief's asks still open that no call here draws (PinnedAsks): at
		// the top, before the conversation, answerable here — less any the
		// replies above already drew from an [[ask:N]] marker (the items were
		// drawn, so v.Mentions knows them).
		// Folded to one line in a chat with nothing in it yet (askPinGroup).
		g.If(v.Surface != ChatSurfaceViewStrip, askPinGroup(askPinLessMarked(v.PinnedAsks, v.Mentions), len(v.Messages) == 0)),
		// 🔴 THE CHIEF INTRO IS INSIDE #chat-log AND NOT IN chiefPanelBody, AND THAT
		// PLACEMENT IS WHAT MAKES IT DISAPPEAR. The panel body is fetched on OPEN
		// only; #chat-log re-fetches this very partial on every `sse:chat.reply`. An
		// intro rendered one level up would therefore sit above a growing conversation
		// for the whole session — precisely the "no long conversation carries it"
		// property it exists to have. Here the first persisted turn removes it, from
		// the server's own count, with no client-side hiding rule to keep in step.
		//
		// ⚠ THE CONDITION COUNTS ROWS, NOT RENDERED BUBBLES, AND THE GAP IS UNREACHABLE
		// TODAY RATHER THAN CLOSED. The loop above DROPS an assistant sentinel
		// (isSentinelReply: NO_REPLY/NO_REPL/empty), so a thread holding rows that are
		// nothing but sentinels would render zero bubbles AND no intro: a blank panel with
		// no affordance at all. It cannot happen as the code stands — all four writers of
		// a transcript persist a `user` message before any assistant one, so a thread with
		// any rows has at least one user row, and user content is never dropped here.
		// The four, BY SYMBOL rather than by line number — this citation used to name
		// line numbers, and they went stale TWICE inside this one branch: once at the very
		// commit that wrote them, and again at the commit that recorded that fact while
		// quoting the replacements. A footnote arguing against line numbers is the last
		// place to carry any, so there are none:
		//
		//   agents.Provisioner.kickoffWhenReady    (internal/agents/provision.go)
		//   api.Server.handleAPIAgentSendMessage   (internal/api/machine_agents.go)
		//   api.Server.handleAgentWS               (internal/api/agents.go)
		//
		// ⚠ THERE WERE FOUR UNTIL muster task #653 phase two, and THREE IS A
		// RE-DERIVED COUNT, not the old list minus its deletions. Two writers went with
		// internal/api/operator.go — `api.Server.handleOpAgentMessage` and
		// `api.Server.dispatchOperatorTool` (its agent_message arm). The third name here
		// is in the set because re-running the grep found it, NOT because it replaced
		// them; the old list had simply missed it. The argument is unchanged: every one
		// of the three persists a `user` message before any assistant one.
		//
		// ⚠ NOTHING MACHINE-CHECKS THAT SET. `git grep -n AddChatMessage` over those two
		// packages is how it was derived and is how to re-derive it; a fourth writer will
		// not announce itself here.
		//
		// 🔴 DO NOT BUILD FOR IT — BUT A WRITER THAT PERSISTS AN ASSISTANT TURN FIRST
		// BREAKS THE ARGUMENT, NOT MERELY THE COUNT. If you add one, the fix is to
		// condition on what this function will actually RENDER rather than on
		// len(v.Messages), and to say so here: the failure is silent and reads as a
		// broken panel rather than as a bug in the new writer.
		g.If(v.Surface == ChatSurfaceChiefPanel && len(v.Messages) == 0, chiefIntro()),
		// Empty state for the PAGE surface. #chat-log is a flex-1 box filling the
		// whole viewport height, so a thread with nothing in it rendered as a tall
		// blank panel — the only thing inside it was the `hidden` working indicator,
		// which says nothing to a reader.
		//
		// 🔴 IT COUNTS RENDERED BUBBLES, NOT ROWS, which is what the chief-intro
		// branch above says to do when a second condition is added here: the loop
		// DROPS assistant sentinels, so a `len(v.Messages) == 0` test would leave a
		// sentinel-only thread with no affordance at all — the very gap that branch
		// records as unreachable-but-open. len(msgs) cannot disagree with the screen.
		//
		// The chief panel keeps chiefIntro() (its own, richer copy) and the
		// provisioning row below owns the still-coming-up case, so neither is
		// doubled up.
		g.If(v.Surface != ChatSurfaceChiefPanel && v.Surface != ChatSurfaceViewStrip && v.Surface != ChatSurfaceOfficer && len(msgs) == 0 && !chatIsProvisioning(v.Status),
			chatEmptyState()),
		// An officer's chat with nothing in it yet: what to ask it — at the
		// log's TOP, right under its questions (OfficerChatEmptyAttr: the
		// bottom-align rule in input.css steps aside for it).
		g.If(v.Surface == ChatSurfaceOfficer && len(msgs) == 0,
			P(g.Attr("data-chat-empty", ""), g.Attr(OfficerChatEmptyAttr, ""), Class("text-sm text-fg2"), g.Text(OfficerChatEmpty))),
		// …and its type's starter prompts, the chief's quick actions (a tap
		// fills its box; the person sends).
		g.If(v.Surface == ChatSurfaceOfficer && len(msgs) == 0 && len(v.Starters) > 0,
			Div(g.Attr("data-officer-starters", ""), QuickActions(v.Starters, v.StarterTarget))),
		// The view's chief strip with nothing in it yet: one line, not the
		// page's tall empty state.
		g.If(v.Surface == ChatSurfaceViewStrip && len(msgs) == 0,
			P(g.Attr("data-chief-strip-empty", ""), Class("text-xs text-muted"), g.Text(ViewChiefStripEmpty))),
		g.Group(msgs),
		// Completion banner (Task 6): rendered inside #chat-log so the existing
		// sse:chat.reply / task:changed re-fetch of this partial re-evaluates the
		// task status server-side — a just-finished task reveals its banner live.
		agentTaskBanner(v),
		// A chat continued on OpenRouter whose Claude account is back: the
		// offer to carry it back (chief_limit.go). Inside #chat-log, so the
		// re-fetch after each reply re-reads it from the server.
		claudeBackCard(v.ChiefChat, v.Surface),
		// Provisioning indicator: shown on first paint (and after a refresh) while the
		// agent is still provisioning/pending, so a chat opened DURING provisioning
		// isn't an empty void. It self-clears: when the agent's status moves (the
		// agent.changed arm of chatLogTrigger) or the kickoff persists its first
		// message (chat.reply), this partial re-renders with status=running, so this
		// node is simply absent and the empty state takes its place when there is
		// nothing to show (agentChatScript also hides it on the first streamed
		// delta as a belt-and-suspenders).
		chatProvisioningIndicator(v.Status),
		// The asks of the turn still running (TurnAsks), last before "working…".
		g.If(v.TurnAsksLive && v.Surface != ChatSurfaceViewStrip, TurnAsksSlot(v)),
		// Working indicator: an animated "working…" row shown between send and the
		// first server message, hidden again on done/error. The script toggles its
		// `hidden` class and keeps it as the last child of #chat-log so it sits at
		// the bottom of the transcript. aria-live so assistive tech announces it.
		//
		// 🔴 IT IS DRAWN SHOWING WHEN THE SERVER HAS A TURN IN FLIGHT FOR THIS
		// CONVERSATION (TurnInFlight). It used to be drawn hidden always, so a page
		// reloaded mid-turn lost it while the turn ran on — the reply then appeared
		// from nowhere. The refetch chat.reply asks for once the reply is stored
		// draws it from the server again, hidden by then.
		v.Tail,
		chatWorkingRow(v.TurnInFlight),
	}
}

// chatWorkingRow is #chat-working: the agent chat's, and a preview chat
// frame's (preview_chat.go), which the same script shows and hides.
func chatWorkingRow(inFlight bool) g.Node {
	return Div(
		ID("chat-working"),
		g.If(inFlight, g.Attr("data-turn-in-flight", "")),
		// The SAME row a mirrored session draws (#mv-working): one line of
		// small muted pulsing text, not a bubble with bouncing dots — a bubble
		// reads as a message the agent sent.
		Class(workingClass(inFlight)+" items-center self-start text-xs text-muted"),
		g.Attr("role", "status"),
		g.Attr("aria-live", "polite"),
		Span(Class("animate-pulse motion-reduce:animate-none"), g.Attr("data-working-label", ""), g.Text("working…")),
	)
}

// workingClass is #chat-working's display class: the script's own pair
// (showWorking adds `flex`, hideWorking `hidden`), so a row drawn showing is
// exactly the row the script would have shown.
func workingClass(inFlight bool) string {
	if inFlight {
		return "flex"
	}
	return "hidden"
}

// chiefToolCard draws the stored call at index i (m, with its result when there
// is one) as one of the chief's cards — ask_owner's question card, or
// agent_dispatch's agent card — and ok false for any other call, or one the
// card cannot read.
func chiefToolCard(v AgentDetailView, i int, m ChatLine, result *ChatLine) (g.Node, bool) {
	switch {
	case musterToolIs(m.ToolName, OwnerAskTool):
		// The STORED call (ReadOwnerAskCall: a field the runtime's client
		// never sent the tool is ignored).
		ask, err := ReadOwnerAskCall(m.Content)
		if err != nil {
			return nil, false // the tool refused it too: its row says so
		}
		if result != nil && !result.ToolOK {
			return nil, false
		}
		// A question that PROPOSES a route: its stored ask as the inline ask
		// card (AskCards), answered there through the ask's own answer route,
		// with Details to its page where the text is drawn whole.
		if c, ok := v.AskCards[m.ToolID]; ok && ask.Proposes != nil && result != nil {
			return g.Raw(AskCardRow(c, AskCardRowID(c.ID))), true
		}
		// ONE CARD PER ANSWER (#496), stored or not: a second ask_owner since the
		// owner last typed (two in one turn — a claude-code chief's CLI is not
		// stopped call by call) is drawn as its plain row, never as a second
		// card. A STORED card is settled only by the answer it sends itself,
		// naming it (OwnerCardField; internal/api askerAddressedCard, "Chief:
		// never close"): a line the owner merely types settles no card, and the
		// other stays open on the Attention view.
		if ownerAskShadowed(v.Messages, i) {
			return nil, false
		}
		// A STORED card (its result names its attention ask): its state is the
		// ask's — answered here, on the Attention view or on the phone — never
		// the transcript's. One that EXPIRED unanswered is drawn as #496 drew
		// every card, from the transcript (below): the owner's next typed reply
		// still answers it in the chat, as it did before cards were stored.
		// A result stored EMPTY (an opencode chief's: internal/api
		// ownerCardsFor) names no ask; the server's OwnerCards still does: the
		// chief's own card asked in this chat with exactly the call's question
		// and options (internal/api matchAskCalls).
		if result != nil {
			st, have := v.OwnerCards[m.ToolID]
			if id, ok := ReadOwnerCardResult(result.Content); ok && !have {
				st, have = OwnerCardState{AskID: id, Status: OwnerCardOpen}, true
			}
			if have && !st.Expired {
				return storedOwnerAskCard(m.ToolID, ask, st, v.Dictate), true
			}
		}
		// Answered by the next line a person TYPED in the conversation, if any: a
		// plugin message or a hand-back landing after the question is not an answer.
		for j := i + 1; j < len(v.Messages); j++ {
			if n := v.Messages[j]; n.Role == "user" && n.Typed && n.Kind != "tool_result" {
				return ownerAskCard(m.ToolID, ask, true, n.Content, v.Dictate), true
			}
		}
		return ownerAskCard(m.ToolID, ask, false, "", v.Dictate), true
	case musterToolIs(m.ToolName, AgentDispatchTool) && result != nil:
		// A HELD dispatch: muster raised a card for the owner's answer, drawn as
		// the inline ask card (AskCards) and answered through the ask's own
		// answer route — the Asks page's, with its step-up. 🔴 NEVER AS A
		// QUESTION CARD whose tap is a chat line: that line would settle the
		// approval in session, past the route's step-up. A hold the server
		// composed no card for here (a call past the chat's window) is the
		// pinned group's, or its plain row.
		if c, ok := v.AskCards[m.ToolID]; ok {
			return g.Raw(AskCardRow(c, AskCardRowID(c.ID))), true
		}
		if c, ok := v.DispatchCards[m.ToolID]; ok {
			return DispatchAgentCard(c), true
		}
		// A refusal needs nothing but its own sentence.
		if r, ok := ReadDispatchResult(result.Content); ok && r.Refused != "" {
			return DispatchAgentCard(DispatchCard{Refused: r.Refused}), true
		}
	}
	return nil, false
}

// ownerAskShadowed is #496's ONE CARD PER ANSWER: the ask_owner call at index
// i is drawn as its plain row when an earlier one was drawn as a card since
// the owner last typed. THE one copy of the rule: chiefToolCard draws by it,
// and OwnerAskCardsDrawn tells the server which cards it drew.
func ownerAskShadowed(msgs []ChatLine, i int) bool {
	for j := i - 1; j >= 0; j-- {
		p := msgs[j]
		if p.Role == "user" && p.Typed && p.Kind != "tool_result" {
			return false
		}
		if p.Kind == "tool_call" && musterToolIs(p.ToolName, OwnerAskTool) && askCallOK(msgs, j) {
			return true
		}
	}
	return false
}

// OwnerAskCardsDrawn is the tool ids of msgs' ask_owner calls the chat draws
// as a question card with its buttons (chiefToolCard's rule: arguments read,
// a result that is no failure, not shadowed by #496). A bare answer the owner
// sends in this chat can only be read as answering such a card; the server
// sends an inline ask card's answer as a message only for one of these
// (internal/api askedInThisChat).
func OwnerAskCardsDrawn(msgs []ChatLine) map[string]bool {
	out := map[string]bool{}
	for i, m := range msgs {
		if m.Kind == "tool_call" && m.ToolID != "" && musterToolIs(m.ToolName, OwnerAskTool) && askCallOK(msgs, i) && !ownerAskShadowed(msgs, i) {
			out[m.ToolID] = true
		}
	}
	return out
}

// askCallOK reports whether the ask_owner call at index i was drawn as a card:
// its arguments read, and its result (when stored) is not a failure.
func askCallOK(msgs []ChatLine, i int) bool {
	if _, err := ReadOwnerAskCall(msgs[i].Content); err != nil {
		return false
	}
	for j := i + 1; j < len(msgs); j++ {
		if r := msgs[j]; r.Kind == "tool_result" && r.ToolID == msgs[i].ToolID {
			return r.ToolOK
		}
	}
	return true
}

// chatProvisioningIndicator renders an animated "Provisioning agent…" row while
// the agent is still coming up (status pending|provisioning), or nothing once it's
// running. It reuses the animate-bounce dots pattern from #chat-working. The
// #chat-provisioning id lets agentChatScript hide it the instant a real streamed
// message arrives.
// chatIsProvisioning reports whether the agent is still coming up. ONE
// predicate, read by both chatProvisioningIndicator (which renders the
// "Provisioning agent…" row) and chatLogInner's empty state (which must NOT
// render while that row is on screen) — two spellings of it would let the
// transcript show "no messages yet" beside a live provisioning indicator.
func chatIsProvisioning(status string) bool {
	return status == agents.StatusProvisioning || status == agents.StatusPending
}

// chatEmptyState is what an empty transcript says instead of nothing. It is a
// self-start bubble rather than a centred hero so it reads as the first line of
// the conversation, which is what the operator is about to continue.
func chatEmptyState() g.Node {
	return Div(
		g.Attr("data-chat-empty", ""),
		Class("m-auto flex max-w-sm flex-col items-center gap-2 text-center"),
		Div(Class("text-3xl"), g.Text("💬")),
		P(Class("text-sm font-medium text-fg2"), g.Text("No messages yet")),
		P(Class("text-xs text-muted"), g.Text("Send the agent a message to start this thread.")),
	)
}

func chatProvisioningIndicator(status string) g.Node {
	if !chatIsProvisioning(status) {
		return g.Text("")
	}
	return Div(
		ID("chat-provisioning"),
		Class("flex max-w-[85%] items-center gap-2 self-start rounded-2xl bg-s2 px-3 py-2 text-sm text-muted"),
		g.Attr("role", "status"),
		g.Attr("aria-live", "polite"),
		Span(Class("animate-pulse motion-reduce:animate-none"), g.Text("Provisioning agent…")),
		Span(
			g.Attr("aria-hidden", "true"),
			Class("inline-flex gap-1"),
			Span(Class("h-1.5 w-1.5 animate-bounce motion-reduce:animate-none rounded-full bg-muted [animation-delay:-0.3s]")),
			Span(Class("h-1.5 w-1.5 animate-bounce motion-reduce:animate-none rounded-full bg-muted [animation-delay:-0.15s]")),
			Span(Class("h-1.5 w-1.5 animate-bounce motion-reduce:animate-none rounded-full bg-muted")),
		),
	)
}

// HomePath is home: the chief's chat, or the session opened last
// (internal/api homeTarget). Marking a task complete from an agent's page
// lands there, on both the htmx and the no-JS path — it used to land on the
// Agents list page, which is retired.
const HomePath = "/"

// The parameters on HomePath naming the session home must not open: the page
// the viewer is leaving — an agent by name (HomeLeaveParam, HomeLeavingPath),
// or a mirrored window by its address (the three below, HomeLeavingMirrorPath).
const (
	HomeLeaveParam        = "leave"
	HomeLeaveHostParam    = "leave_host"
	HomeLeaveSessionParam = "leave_session"
	HomeLeaveWindowParam  = "leave_window"
)

// HomeLeavingPath is home, leaving the agent named name out — where a page
// that sends the viewer away from that agent (Mark complete) sends them.
// Without it, home with no chief is the session opened last: the very page
// being left.
func HomeLeavingPath(name string) string {
	if name == "" {
		return HomePath
	}
	return HomePath + "?" + HomeLeaveParam + "=" + url.QueryEscape(name)
}

// HomeLeavingMirrorPath is home, leaving the mirrored window at r out — where
// that window's Rendered view and terminal send their Home arrow. Opening the
// view records a visit, so without it home with no chief is this very window.
func HomeLeavingMirrorPath(r MirrorRef) string {
	if r.Host == "" {
		return HomePath
	}
	v := url.Values{HomeLeaveHostParam: {r.Host}, HomeLeaveSessionParam: {r.Session}}
	if r.Window != "" {
		v.Set(HomeLeaveWindowParam, r.Window)
	}
	return HomePath + "?" + v.Encode()
}

// HomeFallbackPath is the retired Agents list page's URL, GET /agents: home's
// redirect, or — when home has nothing to open — the onboarding page
// (RenderAgentsHome).
const HomeFallbackPath = "/agents"

// TaskCompletePath is the no-JS Mark-complete form's action: a POST that
// completes the task and redirects to HomePath.
func TaskCompletePath(id int64) string { return "/tasks/" + strconv.FormatInt(id, 10) + "/complete" }

// agentTaskBanner renders the completion banner for a TASK-LINKED agent whose
// work is done — so the user isn't left staring at a still-"running" pod with no
// next step. It appears only when NoteID is set AND the task's status is
// ready_for_review or complete; otherwise nothing (open/in_progress agents, or a
// task-less chat, render no banner). It carries a [Mark complete] action (PATCH
// /tasks/<id>/status status=complete — hidden once already complete) and a
// feedback box (POST /tasks/<id>/comments). Both use hx-swap="none" (the note-card
// response is irrelevant here); Mark-complete dispatches `task:changed` on <body>
// so #chat-log re-fetches and the banner re-renders as complete.
//
// NoteID is nil-guarded up front (g.If evaluates eagerly, so the deref must never
// run for a task-less agent).
func agentTaskBanner(v AgentDetailView) g.Node {
	if v.NoteID == nil {
		return g.Text("")
	}
	complete := v.TaskStatus == notes.StatusComplete
	ready := v.TaskStatus == notes.StatusReadyForReview
	if !complete && !ready {
		return g.Text("")
	}
	id := strconv.FormatInt(*v.NoteID, 10)

	headline := "✅ Agent finished — ready for review"
	tone := "border-accent/30 bg-accent/10"
	if complete {
		headline = "✅ Task complete"
		tone = "border-accent/40 bg-accent/15"
	}

	children := []g.Node{
		Div(Class("text-sm font-medium text-fg"), g.Text(headline)),
	}
	// Mark-complete: hidden once the task is already complete.
	if !complete {
		children = append(children, Form(
			// THE NO-JS PATH: a plain POST to TaskCompletePath, which completes
			// the task and answers 303 → home leaving this agent
			// (HomeLeavingPath, from the `leave` field). htmx's hx-patch below
			// takes precedence over method/action whenever the script runs.
			Method("post"),
			Action(TaskCompletePath(*v.NoteID)),
			hx("hx-patch", "/tasks/"+id+"/status"),
			hx("hx-swap", "none"),
			// On success, leave the agent and go back OUT home (operator
			// ask: "after marking a task complete, it should just redirect back out of
			// the agent instead of to another page" — it used to open /tasks). Full
			// navigation, the same place the no-JS path's redirect lands.
			//
			// 🔴 HOME LEAVING THIS AGENT (HomeLeavingPath), not bare home: with no
			// chief, home is the session opened LAST — this one — so a bare `/`
			// landed straight back on the page the operator was leaving.
			hx("hx-on::after-request", "if(event.detail.successful){window.location.href='"+HomeLeavingPath(v.Name)+"'}"),
			Class("contents"),
			Input(Type("hidden"), Name("status"), Value(notes.StatusComplete)),
			Input(Type("hidden"), Name(HomeLeaveParam), Value(v.Name)),
			Button(
				Type("submit"),
				Class("press min-h-[44px] inline-flex self-start items-center justify-center rounded-lg bg-accent px-3 py-1.5 text-xs font-semibold text-on-accent transition hover:bg-accent/90 active:scale-[0.98]"),
				g.Text("Mark complete"),
			),
		))
	}
	// Feedback box: a small textarea + Send. On success clear it and reveal a
	// subtle "added" confirmation (no banner refresh — a comment doesn't change
	// the task status).
	children = append(children, Form(
		hx("hx-post", "/tasks/"+id+"/comments"),
		hx("hx-swap", "none"),
		// On success clear the box, re-hide Send (empty again), and flash "added".
		hx("hx-on::after-request", "if(event.detail.successful){this.reset();var s=this.querySelector('[data-feedback-send]');if(s)s.classList.add('hidden');var a=this.querySelector('[data-feedback-added]');if(a)a.classList.remove('hidden');}"),
		Class("flex flex-col gap-1.5"),
		Textarea(
			Name("body"),
			Rows("2"),
			Placeholder("Give feedback…"),
			// Send only appears once there's non-whitespace input — an empty feedback
			// box shows no submit affordance. CSP allows hx-on (unsafe-eval).
			hx("hx-on:input", "var s=this.form.querySelector('[data-feedback-send]');if(s)s.classList.toggle('hidden', this.value.trim()==='');"),
			Class("w-full resize-none rounded-lg border-0 bg-bg px-3 py-2 text-sm text-fg ring-1 ring-inset ring-edge placeholder:text-muted focus:outline-none focus:ring-2 focus:ring-focus"),
		),
		Div(
			Class("flex items-center gap-2"),
			Button(
				Type("submit"),
				g.Attr("data-feedback-send", ""),
				// Hidden until the textarea has content (revealed by the input handler).
				Class("press min-h-[44px] hidden items-center justify-center rounded-lg bg-s2 px-3 py-1.5 text-xs font-semibold text-fg ring-1 ring-inset ring-edge transition hover:bg-s3"),
				g.Text("Send"),
			),
			Span(g.Attr("data-feedback-added", ""), Class("hidden text-xs text-accent"), g.Text("Feedback added")),
		),
	))

	return Div(
		ID("task-banner"),
		Class("flex flex-col gap-2 rounded-xl border p-3 "+tone),
		g.Group(children),
	)
}

// relayRow draws a relayed plugin message (ChatLine.Relay) the way a mirrored
// session draws a harness notice (noticeRow): a compact row in the tool rows'
// frame, collapsed, saying where it came from and what it is about —
// "Message from <plugin> · <subject>" — and opening to the whole stored turn,
// exactly as the chief received it. It used to be a full-width USER bubble
// (clamped, with a fade and "Show more"), drawn as though the owner had typed
// muster's relay preface and the fenced message.
func relayRow(m ChatLine) g.Node {
	what := "Message from "
	if m.Relay.Task {
		what = "Task event from "
	}
	source := m.Relay.Source
	if source == "" {
		source = "a plugin"
	}
	label := what + source
	switch {
	case m.Relay.Subject != "":
		label += " · " + m.Relay.Subject
	case m.Relay.Source == "" && m.Relay.MessageID > 0:
		// Nothing in the text names it: the stored link's id does.
		label += " · #" + strconv.FormatInt(m.Relay.MessageID, 10)
	}
	return Details(
		g.Attr("data-relay-row", ""),
		g.If(m.ID > 0, g.Attr("data-msg-id", strconv.FormatInt(m.ID, 10))),
		Class("w-full max-w-[92%] min-w-0 self-start rounded-xl bg-bg/50 text-xs ring-1 ring-inset ring-line"),
		Summary(
			Class("flex min-h-[44px] min-w-0 cursor-pointer select-none items-center gap-2 px-3 py-2 font-medium text-fg2 hover:text-fg"),
			routedIconNode(routedIconMessage),
			Span(Class("shrink-0 font-mono text-muted"), g.Text("plugin")),
			Span(g.Attr("data-relay-label", ""), Class("min-w-0 truncate"), g.Text(label)),
		),
		Div(
			Class("px-3 pb-2"),
			Pre(Class("max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-bg/80 p-2 text-[11px] leading-relaxed text-muted"), g.Text(m.Content)),
		),
	)
}

// momentMarker is the marker of moment id in the conversation
// (AgentMomentHref): a labelled rule, the target the page scrolls to.
func momentMarker(id int64) g.Node {
	return Div(ID(AgentMomentAnchor), Role("note"), g.Attr("data-session-moment", strconv.FormatInt(id, 10)),
		Class(AgentMomentMarkerClass), g.Text("Below: the turn where it raised this"))
}

// momentGoneNote is the page's word when the moment it was opened at is no
// longer in the conversation (AgentDetailView.MomentGone).
func momentGoneNote() g.Node {
	return P(Role("note"), g.Attr("data-session-moment-gone", ""), Class(AgentMomentGoneClass),
		g.Text("The moment this item came from is no longer in this conversation, so it opens at the latest messages."))
}

func chatBubble(role, content string, id int64, mx *MentionIndex) g.Node {
	return chatBubbleUnfolded(role, content, id, mx, false, "", false)
}

// chatBubbleUnfolded is chatBubble, drawn never folded when whole is set (the
// chief's newest reply: data-clamp-never, bubble_clamp.go), with typer's label
// on top ("" for none: ChatLine.Typer), and the Terminal's label when terminal
// (ChatLine.Terminal: a turn typed in an opencode chat's TUI).
func chatBubbleUnfolded(role, content string, id int64, mx *MentionIndex, whole bool, typer string, terminal bool) g.Node {
	return chatBubbleOf(role,
		g.If(whole, g.Attr("data-clamp-never", "")),
		// data-msg-id: the stable key the bubble clamp remembers an opened
		// message by across the chat-log refresh (bubble_clamp.go).
		g.If(id > 0, g.Attr("data-msg-id", strconv.FormatInt(id, 10))),
		// data-md-rendered: says the body is server-rendered markdown. No
		// runtime code reads it (nothing converts bubbles any more); the browser
		// specs count bubbles by it, as they do the mirrored view's.
		g.Attr("data-md-rendered", ""),
		typerLabel(typer),
		g.If(terminal, terminalLabel()),
		chatMessageBody(role, content, mx, false),
	)
}

// chatMessageBody is one chat message's text as the agent chat draws it: the
// Go markdown renderer (markdown.go), and for a user's message every
// attachment line (attach.go) as its chip, never the raw signed URL.
//
// 🔴 THE ONE RENDERER FOR /agents/{name}. The page used to carry a second, JS
// copy of the markdown renderer (mdRender / mdInline / mdUnderEm in
// agentChatScript) that drew the transcript bubbles and the streamed reply in
// the browser; every inline fix had to land twice and the two drifted (a `_`
// in a bare URL corrupted the JS anchor's target attribute; combining marks
// were word runes in neither). It is gone: the transcript is drawn here, the
// streamed reply's HTML is drawn by ChatMessageHTML on the server (the chat
// socket's delta "html", internal/api wsChatStream), and so is the echo of the
// owner's own sent message. TestAgentChatHTMLComesOnlyFromTheServer holds the
// page to that.
//
// mx links the mentions in an assistant's reply (mentions.go); the owner's own
// message is drawn as typed. nil links none. partial: content is a reply still
// streaming, whose last token is not linked yet.
func chatMessageBody(role, content string, mx *MentionIndex, partial bool) g.Node {
	if role == "user" {
		return promptBody(content)
	}
	return g.Raw(markdownRender(content, false, mentionFor(mx, content, partial)))
}

// ChatMessageHTML is chatMessageBody as an HTML string: what the chat socket
// sends the page for a streamed reply's text so far and for the echo of a
// sent message. Escape-first (markdownHTML), so it is safe to assign to
// innerHTML.
func ChatMessageHTML(role, content string) string {
	var b strings.Builder
	_ = chatMessageBody(role, content, nil, false).Render(&b)
	return b.String()
}

// ChatStreamHTML is ChatMessageHTML for a reply STILL STREAMING (internal/api
// wsChatStream), linking the mentions mx resolves — except its last token,
// which may not have finished arriving ("#12" of "#1234").
func ChatStreamHTML(role, content string, mx *MentionIndex) string {
	var b strings.Builder
	_ = chatMessageBody(role, content, mx, true).Render(&b)
	return b.String()
}

// ChatStreamEndHTML is ChatStreamHTML for a streamed bubble that has ENDED
// (internal/api wsChatStream, at a bubble's end): its text is all there, so
// its last token and its last line are drawn as the stored transcript will
// draw them — a session card on a line of its own is a block card now, not
// the pill it stayed while the line was still arriving.
func ChatStreamEndHTML(role, content string, mx *MentionIndex) string {
	var b strings.Builder
	_ = chatMessageBody(role, content, mx, false).Render(&b)
	return b.String()
}

// chatBubbleOf is the chat bubble's frame — a user's on the right, an
// assistant's on the left — around body. Both the agent chat and the mirrored
// view fill it with server-rendered markdown.
func chatBubbleOf(role string, body ...g.Node) g.Node {
	mine := role == "user"
	tone := "bg-s2 text-fg self-start"
	if mine {
		tone = "bg-accent/15 text-fg self-end ring-1 ring-inset ring-accent/30"
	}
	return Div(append([]g.Node{
		g.Attr("data-bubble", role),
		// An agent's reply is clamped TAIL-first: its end is what shows
		// (bubble_clamp.go). Declared here from the role, never read off the text.
		clampFrom(role),
		Class("max-w-[85%] break-words rounded-2xl px-3 py-2 text-sm " + tone),
	}, body...)...)
}

// chatToolChip renders a persisted tool call (+ its result) as the SAME collapsed
// chip the live stream shows: ONE line — 🔧 name, its target (the file, the
// command), a ✓/✗/… status — expanding to the args and result. call carries the
// args (Content), result (may be nil) the output + ok.
//
// bare is true here: chatToolChip draws the chief's and an agent's own chat,
// where a gateway agent calls muster's tools by their bare names (a mirrored
// session's rows come through toolChip with bare false).
func chatToolChip(call ChatLine, result *ChatLine) g.Node { return toolChip(call, result, "", true) }

// toolChip is chatToolChip with an element id (the mirrored view replaces a
// running row in place when its result arrives) and, from the mirrored view,
// extra nodes drawn just before the status (its context badge). bare: a tool
// name with no prefix may be one of muster's own (the chief's chat only;
// MusterToolBase).
func toolChip(call ChatLine, result *ChatLine, id string, bare bool, extra ...g.Node) g.Node {
	return toolChipIn(call, result, id, namingOf(bare), extra...)
}

// toolChipIn is toolChip under naming (tool_labels.go toolNaming): a preview
// page's rows are drawn namingNeverMuster.
func toolChipIn(call ChatLine, result *ChatLine, id string, naming toolNaming, extra ...g.Node) g.Node {
	name := call.ToolName
	if name == "" && result != nil {
		name = result.ToolName
	}
	if name == "" {
		name = "tool"
	}
	// One of muster's own tools never draws an id as its target (ToolRowTarget).
	target := toolRowTargetIn(name, call.Content, call.ToolTarget, naming)
	state := toolChipState(result)
	status, statusClass := "…", "ml-auto shrink-0 text-muted"
	switch state {
	case toolStateOK:
		status, statusClass = "✓", "ml-auto shrink-0 font-semibold text-accent"
	case toolStateError:
		status, statusClass = "✗", "ml-auto shrink-0 font-semibold text-st-error-fg"
	}
	body := []g.Node{}
	// One of muster's own tools is drawn by its plain label (tool_labels.go),
	// and its raw name is in the row's ⓘ — inside the row's body, since an ⓘ
	// is never a child of a toggle (info_sheet.go) and the summary is one.
	label, mine := musterToolLabelIn(name, call.Content, naming, toolChipState(result))
	if sheet, ok := toolNameSheet(call.ToolID, id, name); mine && ok {
		body = append(body, sheet)
	}
	if strings.TrimSpace(call.Content) != "" {
		body = append(body, toolPre(ToolInputLabel, call.Content))
	}
	if result != nil && strings.TrimSpace(result.Content) != "" {
		body = append(body, toolPre(ToolOutputLabel, result.Content))
	}
	// The name truncates past half the row (a long MCP tool name), so the
	// context badge and the status always fit beside it at a phone's width.
	nameNode := Span(g.Attr("data-tool-name", ""), Class("min-w-0 max-w-[50%] shrink-0 truncate font-mono text-st-review-fg"), g.Text(name))
	if mine {
		nameNode = Span(g.Attr("data-tool-name", ""), g.Attr("data-tool-label", ""), Class("min-w-0 max-w-[60%] shrink-0 truncate text-fg"), g.Text(label))
	}
	return Details(
		g.If(id != "", ID(id)),
		g.Attr("data-tool-row", ""),
		g.Attr("data-tool-status", state),
		Class("w-full max-w-[92%] min-w-0 self-start rounded-xl bg-bg/50 text-xs ring-1 ring-inset ring-line"),
		Summary(
			// min-h-[44px]: the row is a thumb target (the layout spec's rule for
			// every visible summary).
			Class("flex min-h-[44px] min-w-0 cursor-pointer select-none items-center gap-2 px-3 py-2 font-medium text-fg2 hover:text-fg"),
			Span(Class("shrink-0"), g.Text("🔧")),
			nameNode,
			g.If(target != "", Span(g.Attr("data-tool-target", ""), Class("min-w-0 truncate font-mono text-muted"), g.Text(target))),
			g.Group(extra),
			g.If(resultMS(result) > 0, toolDuration("data-tool-ms", resultMS(result))),
			Span(Class(statusClass), g.Attr("aria-label", "status: "+state), g.Text(status)),
		),
		Div(Class("flex flex-col gap-1 px-3 pb-2 pt-0"), g.Group(body)),
	)
}

// The ⓘ of a muster tool's row: its words, shared with the live stream's copy
// of the row (toolLabelsJS), which draws the same sheet from a template.
const (
	toolNameSheetLabel   = "The step's exact name"
	toolNameSheetHeading = "The exact step"
	toolNameSheetLead    = "muster's own name for this step, for anyone who needs it:"
	// toolNameSheetLine is the text beside the ⓘ, at the top of the opened row.
	toolNameSheetLine = "A muster step"
)

// toolNameSheet is a muster tool row's ⓘ line: a few plain words and the ⓘ,
// whose sheet holds the raw tool name with Copy. Its id is the row's (rowID,
// the mirrored view's) or else derived from the call's tool id; ok false when
// neither exists (a document needs unique ids).
func toolNameSheet(toolID, rowID, name string) (g.Node, bool) {
	if rowID == "" {
		if toolID == "" {
			return nil, false
		}
		rowID = toolRowID(toolID)
	}
	return Div(
		g.Attr("data-tool-info", ""),
		Class("flex items-center gap-2 text-[11px] text-muted"),
		Span(g.Text(toolNameSheetLine)),
		InfoSheet{ID: rowID + "-tn", Label: toolNameSheetLabel, Heading: toolNameSheetHeading, Lead: toolNameSheetLead, Code: name, Inline: true}.Node(),
	), true
}

// toolChipState is a row's state: running until its result exists, then ok or
// error by the result.
func toolChipState(result *ChatLine) string {
	switch {
	case result == nil:
		return toolStateRunning
	case result.ToolOK:
		return toolStateOK
	default:
		return toolStateError
	}
}

// The labels over an opened tool row's two blocks: what the tool was given
// and what it gave back, in words — never "args" and "result" (the jargon
// audit's F020). The live stream's pre() calls read these same constants.
const (
	ToolInputLabel  = "Input"
	ToolOutputLabel = "Output"
)

// toolPre is one labeled, scrollable code block inside a persisted tool chip
// (matching the live stream's pre()). Long output is truncated in the DOM.
func toolPre(label, txt string) g.Node {
	return Div(
		Div(Class("text-[10px] uppercase tracking-wide text-muted"), g.Text(label)),
		Pre(Class("max-h-48 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-bg/80 p-2 text-[11px] leading-relaxed text-muted"), g.Text(truncate(txt, 4000))),
	)
}

// agentChatScript opens a WebSocket to the chat proxy and renders the assistant
// turn. It handles the full server→client message contract: delta (assistant
// text), thinking (collapsed reasoning), tool_call/tool_result (collapsible tool
// chips correlated by id), error, and done. Each turn after a send is wrapped in
// its own container so thinking / tool chips / text group visually and interleave
// in arrival order. A "working…" indicator shows from send until done/error.
// Auto-scroll and WS auto-reconnect are preserved.
func agentChatScript(name string) g.Node { return Script(g.Raw(chatClientJS(name, chatModeAgent))) }

// officerChatScript is THE SAME CLIENT on an officer's Chat tab
// (AgentDetailView.Officer): the transcript's follow and "New messages", the
// tool rows' grouping, the version sent back on each re-read, the working
// row — every line the officer's log needs — with no socket and no send of
// its own. 🔴 OFFICER MODE SENDS NOTHING: a message goes through the
// officer's composer (OfficerChatComposer, its own script) to the officer's
// chat route, never the agent socket, the agent form's post, a session's read
// mark or the chief's presence pings. Those are not switched off at run time:
// officer mode does not contain them (TestTheOfficerChatClientSendsNothing).
func officerChatScript() g.Node { return Script(g.Raw(chatClientJS("", chatModeOfficer))) }

// chatClientMode is which page chatClientJS is drawn for.
type chatClientMode int

const (
	// chatModeAgent: the agent page and the chief panel, over the agent socket.
	chatModeAgent chatClientMode = iota
	// chatModePreview: a preview's chat frame, over its transport.
	chatModePreview
	// chatModeOfficer: an officer's Chat tab (officerChatScript).
	chatModeOfficer
)

// previewChatClientScript is THE SAME CLIENT in a preview's chat frame
// (preview_chat.go): the transcript, the streamed reply, the tool rows, the
// follow and "New messages", the reconnect — every line below — with the
// socket replaced by the frame's preview transport (ChatTransportVar) and the
// agent page's side doors left out.
//
// 🔴 PREVIEW MODE EMITS NO REQUEST OF ITS OWN. Every request the agent page's
// copy makes beside its socket — the "working…" redraw from #chat-log's
// partial, a dispatched agent's card, a page's card, a session's read mark,
// the presence pings, the form post that stands in for a socket — is to a
// route a muster session opens, and a preview's frame is muster's origin, so
// such a request would carry the session cookie of a viewer who has one. They
// are not switched off at run time: preview mode does not contain them
// (TestThePreviewChatFrameReachesOnlyItsDoor holds the frame to a ledger of
// the requests it can make). The transport's are to the preview door only,
// with the chat token, never a cookie.
func previewChatClientScript() g.Node { return Script(g.Raw(chatClientJS("", chatModePreview))) }

// ChatTransportVar is the window property a page sets, BEFORE the client's
// script, to the transport the client opens in place of the agent socket
// (preview mode only): {open()} answering an object with a WebSocket's shape
// (readyState, send(string), close(), onopen, onmessage({data}), onclose).
const ChatTransportVar = "__musterChatTransport"

// chatClientJS is muster's chat client: the agent chat's (chatModeAgent,
// talking to /agents/{name}/ws), a preview frame's (chatModePreview; see
// previewChatClientScript) or an officer's Chat tab's (chatModeOfficer; see
// officerChatScript). The other modes only drop or replace code: the agent
// page's script is the same bytes it always was
// (TestTheAgentChatClientIsUnchangedByTheOtherModes).
func chatClientJS(name string, mode chatClientMode) string {
	preview, officer := mode == chatModePreview, mode == chatModeOfficer
	// agent is s on the agent page and nothing in a preview frame or on an
	// officer's tab.
	agent := func(s string) string {
		if mode != chatModeAgent {
			return ""
		}
		return s
	}
	// either is a on the agent page and p in a preview frame; on an
	// officer's tab, a (the line has no request of its own) — see three
	// where the officer's differs.
	either := func(a, p string) string {
		if preview {
			return p
		}
		return a
	}
	// three is a on the agent page, p in a preview frame and o on an
	// officer's tab.
	three := func(a, p, o string) string {
		if officer {
			return o
		}
		return either(a, p)
	}
	// stream is s wherever a turn streams into the page (the agent socket,
	// a preview's transport): never on an officer's tab, whose replies
	// arrive whole, by the log's re-read.
	stream := func(s string) string {
		if officer {
			return ""
		}
		return s
	}
	// pages is s on the agent page and an officer's tab: the document-wide
	// hooks of a log muster's own partial redraws (a preview has none).
	pages := func(s string) string {
		if preview {
			return ""
		}
		return s
	}
	return `
(function () {
  var AGENT = '` + name + `';

  // 🔴 NO MARKDOWN RENDERER LIVES HERE. Every message's HTML is drawn by the
  // server's one renderer (ui.ChatMessageHTML, internal/ui/markdown.go): the
  // transcript bubbles arrive rendered, a streamed reply's delta carries the
  // reply so far as "html", and a sent message is echoed back as "sent" with
  // its html. What this script draws itself is plain text (textContent): the
  // optimistic bubble of a message until its echo lands, a delta's tail until
  // the next html, an error's words. TestAgentChatHTMLComesOnlyFromTheServer
  // (agent_chat_md_test.go) holds every HTML sink in this script to a ledger.

  // Boost-safe init: this page's body may be swapped in via hx-boost (no
  // DOMContentLoaded), and the prior page's WebSocket must be torn down so it
  // doesn't leak / keep reconnecting to a page that's gone. We run start() on
  // BOTH DOMContentLoaded and htmx:load, and dispose any previous connection
  // first. A single global htmx:beforeSwap listener (guarded) disposes on
  // navigate-away. window.__cgChat holds the live session.
` + agent(ChatPresenceJS) + `
  function disposeChat() {
    var c = window.__cgChat;
    if (!c) return;
    c.disposed = true;            // stop the reconnect loop
    try { if (c.ws) { c.ws.onclose = null; c.ws.close(); } } catch (e) {}
    try { if (c.presence) { c.presence.stop(); } } catch (e) {} // "hidden", once (chat_presence.go)
    try { if (c.ro) { c.ro.disconnect(); } } catch (e) {}
    try { if (c.mo) { c.mo.disconnect(); } } catch (e) {}
    window.__cgChat = null;
  }

  function start() {
` + three(`  var form = document.getElementById('chat-form');
  var input = document.getElementById('chat-input');
  var sendBtn = document.getElementById('chat-send');
  (`+sendKeepsFocusJS+`)(sendBtn);
`, `  var form = document.getElementById('chat-form');
  var input = document.getElementById('chat-input');
  var sendBtn = document.getElementById('chat-send');
  (`+sendKeepsFocusJS+`)(sendBtn);
`, `  // The officer's composer (OfficerChatComposer): its own script sends
  // and keeps Send's focus; this one only reads its box (the "New messages"
  // button hands the focus to it).
  var form = document.getElementById('mv-form');
  var input = document.getElementById('mv-input');
`) + `  var logEl = document.getElementById('chat-log');
  // Re-resolve #chat-working on each use: the sse:chat.reply refresh swaps
  // #chat-log's innerHTML, replacing this node — a captured reference would go
  // stale (detached), breaking show/hide + insertBefore.
  function workingEl() { return document.getElementById('chat-working'); }
  // Hide the "Provisioning agent…" indicator the moment a real streamed message
  // starts (belt-and-suspenders; the chat.reply refresh also drops it once the
  // agent is running).
  function hideProvisioning() {
    var p = document.getElementById('chat-provisioning');
    if (p) p.classList.add('hidden');
  }
  if (!form || !input || !logEl) return;
  // Laid out now, if window.__cgLayoutLog did not run (see #chat-log's data-cg-unlaid).
  logEl.removeAttribute('data-cg-unlaid');
  form.removeAttribute('data-cg-unlaid');
  // Already wired for this exact form (e.g. DOMContentLoaded + htmx:load both
  // fired for the same body): don't double-bind.
  if (form.hasAttribute('data-cg-chat')) return;
  // A different page's chat is live — tear it down before wiring this one.
  disposeChat();
  form.setAttribute('data-cg-chat', '1');

  // Derive the target agent from the LIVE form (boost-safe), falling back to the
  // server-rendered name. This is what lets a single global htmx:load->start
  // hook stay correct across boosted navigations between different agents.
  var agent = form.getAttribute('data-agent') || AGENT;
  // The active chat session id (from the LIVE form) selects which gateway context
  // the socket talks to. Switching sessions is a boosted nav that re-renders the
  // form with a fresh data-session, so this stays correct across navigations.
  var sessionId = form.getAttribute('data-session') || '';

  // streaming: true while a user-initiated WS turn is actively streaming. The
  // global htmx:beforeRequest hook reads it to CANCEL a sse:chat.reply #chat-log
  // refresh mid-stream (so it can't clobber the in-flight streamed turn); the
  // trailing chat.reply fired after 'done' then refreshes to canonical state.
  var session = { ws: null, disposed: false, streaming: false };
  window.__cgChat = session;
` + agent(`  // A chief's chat tells the server while it is on screen (chat_presence.go).
  session.presence = window.__cgChatPresence(form, logEl);
`) + `
` + stream(`  function scheme() { return location.protocol === 'https:' ? 'wss:' : 'ws:'; }
  var ws = null;
`+liveRetryJS+`
  // Liveness and reconnection (live.go): when the socket last spoke, whether
  // it has sent a heartbeat (only then can it be judged stale), when it was
  // made, the failed attempts in a row and the pending retry.
  var lastAt = 0, beat = false, madeAt = 0, retry = 0, retryTimer = 0;
  // silent: the socket has gone a heartbeat and a margin without a word —
  // a send over it could be lost, so the form takes the message instead.
  function silent() {
    var lim = (window.__musterRestore && window.__musterRestore.wakeStaleMs) || 0;
    return !!lim && beat && Date.now() - lastAt > lim;
  }
  // Per-turn render state. turn = the container div for the active assistant turn;
  // text = the current text bubble (created lazily on first delta after any
  // chip/thinking); think = the thinking <details>'s body; tools = id->chip map.
  var turn = null, text = null, think = null, tools = {};
  // pendingSent: the bubbles of messages sent over THIS socket whose 'sent'
  // echo (their server-rendered html) has not arrived yet, oldest first. The
  // server reads a socket's messages in order and echoes each, so the next
  // echo is always the oldest's. A new socket starts empty (connect).
  var pendingSent = [];
`) + `
  // FOLLOWING THE END. A chat opens at its newest message (below) and follows
  // what arrives while its reader is there (session.stick: within 48px of
  // the end); scrolled up to read, it stops, and the "New messages" button
  // (ChatNewMessagesID) shows once something new arrives. Reaching the end
  // again — by hand or by the button — follows again.
  session.stick = true;
  function gap() { return logEl.scrollHeight - logEl.scrollTop - logEl.clientHeight; }
  function nearBottom() { return gap() < 48; }
  // lastGap: the distance to the end at the last check (a scroll, a follow, a
  // resize batch). The follow answers growth that pushed the end AWAY — the
  // distance grew — wherever it happened: a late image in the newest message
  // or in an older one still on screen, a streamed reply, the log's box
  // shrinking under the keyboard. 🔴 Growth that does NOT move the end away is
  // left alone: bubble_clamp.go opens a tail-first bubble upward by moving
  // scrollTop by exactly what it grew (tail-clamp.spec.ts), so the distance
  // is unchanged and a jump would move the reader by however far they stood
  // from the end.
  var lastGap = gap();
  var newBtn = logEl.parentNode ? logEl.parentNode.querySelector('#` + ChatNewMessagesID + `') : null;
  var newSays = logEl.parentNode ? logEl.parentNode.querySelector('#` + ChatNewMessagesStatusID + `') : null;
  function setNew(on) {
    if (!newBtn || on === !newBtn.hasAttribute('hidden')) return;
    if (on) {
      newBtn.removeAttribute('hidden');
      // Said once, politely, as it appears.
      if (newSays) newSays.textContent = ` + strconv.Quote(ChatNewMessagesText) + `;
      return;
    }
    // 🔴 A FOCUSED BUTTON HANDS ITS FOCUS ON BEFORE IT HIDES: hidden with the
    // focus on it, the focus fell to <body>. The composer's box takes it (a
    // keyboard press of the button is the only way it holds focus: a tap
    // keeps the focus where it was, sendKeepsFocusJS), or the log.
    if (document.activeElement === newBtn) {
      if (input && !input.disabled) input.focus({ preventScroll: true });
      else { logEl.setAttribute('tabindex', '-1'); logEl.focus({ preventScroll: true }); }
    }
    newBtn.setAttribute('hidden', '');
    if (newSays) newSays.textContent = '';
  }
  logEl.addEventListener('scroll', function () {
    session.stick = nearBottom();
    if (session.stick) setNew(false);
    lastGap = gap();
  }, { passive: true });
  function scroll() { if (session.stick) logEl.scrollTop = logEl.scrollHeight; lastGap = gap(); }
  // 🔴 GROWTH THE READER CAUSED IS NOT FOLLOWED. Opening a <details> (a tool
  // row, the thinking, a code block) or a "Show more" in the newest message
  // grows the log under them: following it would jump the log to the new end
  // and carry away what they just opened. A press inside the log marks the
  // next resize batch as theirs; two frames later the mark lapses, so a press
  // that grew nothing cannot swallow a later reply's growth. (A click, not a
  // toggle: Enter or Space on a <summary> is a click too, and the stream's own
  // re-render reopens details — a toggle — while it must still be followed.)
  var readerActed = false;
  function readerPress() {
    readerActed = true;
    if (window.requestAnimationFrame) requestAnimationFrame(function () { requestAnimationFrame(function () { readerActed = false; }); });
  }
  logEl.addEventListener('click', readerPress, true);
  // 🔴 THE OBSERVER WATCHES THE MESSAGES, NOT ONLY THE LOG'S BOX. A
  // ResizeObserver on #chat-log alone fires when the BOX changes (the composer
  // grows, the keyboard opens) and never when its CONTENT does: an image, a
  // card or a font that finished after the jump to the end grew the transcript
  // under a log that stayed where it was — opened part-way up. So every child
  // is observed too, and the MutationObserver keeps that set current across a
  // refetch (which swaps every child) and a streamed turn (a new child).
  //
  // newest: the highest stored message id drawn. A mutation that adds a message
  // (a higher id, or a bubble/turn this page drew itself, data-chat-local) is
  // "something new"; a "working…" row or a redraw of the same messages is not.
  function newest() {
    var m = 0, bs = logEl.querySelectorAll('[data-msg-id]');
    for (var i = 0; i < bs.length; i++) { var n = +bs[i].getAttribute('data-msg-id') || 0; if (n > m) m = n; }
    return m;
  }
  var seen = newest();
  if (typeof ResizeObserver !== 'undefined') {
    session.ro = new ResizeObserver(function () {
      var g = gap();
      if (session.stick && !readerActed && g > lastGap + 1) scroll();
      else lastGap = g;
    });
    session.ro.observe(logEl);
    for (var ci = 0; ci < logEl.children.length; ci++) session.ro.observe(logEl.children[ci]);
  }
  if (typeof MutationObserver !== 'undefined') {
    session.mo = new MutationObserver(function (recs) {
      var fresh = false;
      for (var i = 0; i < recs.length; i++) {
        var a = recs[i].addedNodes, r = recs[i].removedNodes, j;
        for (j = 0; j < a.length; j++) {
          if (a[j].nodeType !== 1) continue;
          if (session.ro) session.ro.observe(a[j]);
          if (a[j].hasAttribute('data-chat-local')) fresh = true;
        }
        for (j = 0; j < r.length; j++) if (r[j].nodeType === 1 && session.ro) session.ro.unobserve(r[j]);
      }
      var n = newest();
      if (n > seen) { seen = n; fresh = true; }
      if (session.stick) scroll();
      else if (fresh) setNew(true);
    });
    session.mo.observe(logEl, { childList: true });
  }
  // The button: back to the end, at once (as opening does), following again.
  if (newBtn && !newBtn.hasAttribute('data-cg-bound')) {
    newBtn.setAttribute('data-cg-bound', '');
    (` + sendKeepsFocusJS + `)(newBtn);
    newBtn.addEventListener('click', function () {
      var c = window.__cgChat;
      if (c && c.toEnd) c.toEnd();
    });
  }
  session.toEnd = function () {
    session.stick = true;
    logEl.scrollTop = logEl.scrollHeight;
    lastGap = gap();
    setNew(false);
  };
  // forceScroll jumps to the bottom and re-engages stick — used when the user's
  // OWN message is (re)rendered (kickoff after provisioning, or a sent message):
  // their turn should always bring the latest into view regardless of prior scroll.
  function forceScroll() { session.toEnd(); }
  // Keep the working indicator pinned to the bottom of the log while visible.
  function showWorking() {
    var working = workingEl();
    if (!working) return;
    logEl.appendChild(working); // move to end
    working.classList.remove('hidden');
    working.classList.add('flex');
    // Force to the bottom (not sticky): the working indicator appears right after
    // the user's own turn starts, so it must always be brought into view — the
    // point is to SEE that the agent is working.
    forceScroll();
  }
  // The global #chat-log afterSwap re-shows the row while this page's own turn
  // streams (see there).
  session.showWorking = showWorking;
  // workingFromServer redraws ONLY the "working…" row from the server's count
  // of this conversation's turns: it reads #chat-log's own partial and looks
  // for the row's data-turn-in-flight mark, and touches nothing else.
  //
  // 🔴 NOT A #chat-log REFETCH. A socket closing or reopening mid-turn used to
  // force one, and the swap removed what this page drew that the server never
  // stored — a sent bubble still waiting for its echo — so the next echo had no
  // bubble of its own to fill (e2e agent-chat-markdown "after a reconnect…").
  // The partial is read as TEXT, never parsed into the page: no HTML from it is
  // drawn here (TestAgentChatHTMLComesOnlyFromTheServer).
` + three(`  function workingFromServer() {
    var src = logEl.getAttribute('hx-get');
    if (!src || !window.fetch) return;
    fetch(src, { credentials: 'include', cache: 'no-store' }).then(function (res) {
      return res.ok ? res.text() : null;
    }).then(function (body) {
      if (body == null || session.disposed || session.streaming) return;
      // The id is matched with '.' for its quotes so this script never itself
      // contains the row's id attribute as text: a reader of the page that finds
      // the row by it (the Go tests' workingShown) must find the row.
      var running = new RegExp('id=.chat-working.[^>]*data-turn-in-flight').test(body);
      var w = workingEl();
      if (running) {
        showWorking();
        if (w) w.setAttribute('data-turn-in-flight', '');
      } else {
        hideWorking();
        if (w) w.removeAttribute('data-turn-in-flight');
      }
    }).catch(function () {});
  }
`, `  // A preview's chat has no partial to read: its transport runs every turn.
  function workingFromServer() {}
`, ``) + `  function hideWorking() {
    var working = workingEl();
    if (!working) return;
    working.classList.add('hidden');
    working.classList.remove('flex');
    workingLabel(null);
  }
  // workingLabel sets the working row's words: a "queued" notice while the
  // message waits for the agent's turn in flight (internal/api chat_busy.go),
  // or back to its own "working" (null).
  function workingLabel(notice) {
    var working = workingEl();
    var lab = working && working.querySelector('[data-working-label]');
    if (!lab) return;
    if (lab._orig == null) lab._orig = lab.textContent;
    lab.textContent = notice || lab._orig;
    if (notice) working.setAttribute('data-queued', ''); else working.removeAttribute('data-queued');
  }

` + stream(`  // A standalone bubble (user messages, and assistant text when there's no turn
  // container — defensive).
  // dropEmpty takes the empty transcript's "No messages yet" (chatEmptyState)
  // out the moment this page draws a message of its own: the server draws it
  // only for a transcript with nothing in it, and the refetch that would drop
  // it waits for the turn's end (it stayed up under the first message).
  function dropEmpty() {
    var em = logEl.querySelector(':scope > [data-chat-empty]');
    if (em) em.remove();
  }
  function bubble(role) {
    dropEmpty();
    var d = document.createElement('div');
    var mine = role === 'user';
    // data-bubble, like chatBubbleOf's: what bubbleClampScript clamps. (The
    // streamed reply's bubble, ensureText, deliberately has none.)
    d.setAttribute('data-bubble', role);
    // clampFrom's rule: an agent's reply is clamped tail-first.
    if (role === 'assistant') d.setAttribute('data-clamp-from', 'tail');
    d.setAttribute('data-chat-local', ''); // drawn here, not by the server (see configRequest)
    d.className ='max-w-[85%] break-words rounded-2xl px-3 py-2 text-sm ' +
      (mine ? 'bg-accent/15 text-fg self-end ring-1 ring-inset ring-accent/30'
            : 'bg-s2 text-fg self-start');
    var w = workingEl();
    logEl.insertBefore(d, (w && w.parentNode === logEl) ? w : null);
    scroll();
    return d;
  }

  // Start a fresh assistant turn container. Chips/thinking/text are appended to it
  // in arrival order so they group and interleave naturally.
  function newTurn() {
    dropEmpty();
    var t = document.createElement('div');
    t.className = 'flex max-w-[92%] flex-col gap-1.5 self-start';
    // Names the streamed turn (tool-groups.spec.ts reads its layout).
    t.setAttribute('data-chat-turn', '');
    t.setAttribute('data-chat-local', ''); // drawn here, not by the server (see configRequest)
    var w = workingEl();
    logEl.insertBefore(t, (w && w.parentNode === logEl) ? w : null);
    return t;
  }
  function ensureTurn() { if (!turn) { turn = newTurn(); hideProvisioning(); } return turn; }

  // The assistant text bubble inside the current turn (created on first delta).
  function ensureText() {
    if (!text) {
      ensureTurn();
      text = document.createElement('div');
      text.className = 'break-words rounded-2xl bg-s2 px-3 py-2 text-sm text-fg';
`+either("", `      // A preview's reply stays as streamed (nothing redraws it from the
      // server), so it is marked a reply as a stored bubble is; the frame has
      // no bubble clamp for the mark to trigger.
      text.setAttribute('data-bubble', 'assistant');
`)+`      turn.appendChild(text);
    }
    return text;
  }

  // The collapsed "💭 thinking" details, created only when thinking arrives.
  function ensureThink() {
    if (!think) {
      ensureTurn();
      var d = document.createElement('details');
      d.className = 'rounded-xl bg-bg/40 text-xs ring-1 ring-inset ring-line';
      var s = document.createElement('summary');
      s.className = 'cursor-pointer select-none px-3 py-2 font-medium text-muted hover:text-fg';
      s.textContent = '💭 thinking';
      var body = document.createElement('div');
      body.className = 'whitespace-pre-wrap break-words px-3 pb-2 pt-0 leading-relaxed text-muted';
      d.appendChild(s); d.appendChild(body);
      turn.appendChild(d);
      think = body;
    }
    return think;
  }

  // Truncate long tool output in the DOM (full text still expandable as the
  // <pre> scrolls); keeps the transcript compact on mobile.
  function clip(s) {
    s = String(s == null ? '' : s);
    return s.length > 4000 ? s.slice(0, 4000) + '\n…(truncated)' : s;
  }

`+toolLabelsJS()+`
  // Render (or fetch) the collapsible tool chip for a tool_call id.
  function toolChip(id, nm, target, label) {
    if (tools[id]) return tools[id];
    ensureTurn();
    var d = document.createElement('details');
    d.className = 'rounded-xl bg-bg/50 text-xs ring-1 ring-inset ring-line';
    var s = document.createElement('summary');
    s.className = 'flex cursor-pointer select-none items-center gap-2 px-3 py-2 font-medium text-fg2 hover:text-fg';
    var icon = document.createElement('span'); icon.textContent = '🔧';
    // One of muster's own tools by its plain label, its raw name in the
    // row's ⓘ (ui.toolChip's rule, from the same table: toolLabelsJS).
`+either(`    var plain = label || musterToolLabel(nm);`, `    // A preview page's own tool: never drawn as one of muster's.
    var plain = '';`)+`
    var nameEl = document.createElement('span'); nameEl.setAttribute('data-tool-name', '');
    if (plain) { nameEl.className = 'min-w-0 max-w-[60%] shrink-0 truncate text-fg'; nameEl.setAttribute('data-tool-label', ''); nameEl.textContent = plain; }
    else { nameEl.className = 'shrink-0 font-mono text-st-review-fg'; nameEl.textContent = nm || 'tool'; }
    var stat = document.createElement('span'); stat.className = 'ml-auto shrink-0 text-muted'; stat.textContent = '…';
    s.appendChild(icon); s.appendChild(nameEl);
    if (target) { var tg = document.createElement('span'); tg.className = 'min-w-0 truncate font-mono text-muted'; tg.setAttribute('data-tool-target', ''); tg.textContent = target; s.appendChild(tg); }
    s.appendChild(stat);
    s.className += ' min-h-[44px] min-w-0';
    d.className += ' w-full max-w-[92%] min-w-0 self-start';
    d.setAttribute('data-tool-row', ''); d.setAttribute('data-tool-status', 'running');
    var body = document.createElement('div'); body.className = 'flex flex-col gap-1 px-3 pb-2 pt-0';
    if (plain) { var sheet = musterToolSheet(id, nm); if (sheet) body.appendChild(sheet); }
    d.appendChild(s); d.appendChild(body);
    turn.appendChild(d);
    // A second call in a row joins the first in one "N tool calls" row, and
    // every call after that ticks its count up (tool_groups.go — the same rule
    // and the same markup the persisted transcript is drawn with).
    // A call the chief's chat draws as a CARD (chiefToolCard) is never folded
    // into a group: its row is replaced by the card when its result lands.
    if (window.musterToolGroups && !cardTool(nm)) window.musterToolGroups.adopt(d);
    var chip = { details: d, status: stat, body: body, args: null, result: null };
    tools[id] = chip;
    return chip;
  }
  function pre(label, txt) {
    var wrap = document.createElement('div');
    var lab = document.createElement('div'); lab.className = 'text-[10px] uppercase tracking-wide text-muted'; lab.textContent = label;
    var p = document.createElement('pre'); p.className = 'max-h-48 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-bg/80 p-2 text-[11px] leading-relaxed text-muted';
    p.textContent = txt;
    wrap.appendChild(lab); wrap.appendChild(p);
    return wrap;
  }

  // keepOpenHTML replaces el's content with serverHTML (a streaming bubble's
  // next html) and opens again every <details> that was open, by position: a
  // fenced code block is drawn collapsed, and one the owner opened while the
  // reply streamed must not snap shut at the next update (#538 round 1 F2).
  // The bubble's earlier blocks are a prefix of its later ones, so a position
  // names the same block.
  function keepOpenHTML(el, serverHTML) {
    var open = [];
    el.querySelectorAll('details').forEach(function (d, i) { if (d.open) open.push(i); });
    el.innerHTML = serverHTML;
    var ds = el.querySelectorAll('details');
    open.forEach(function (i) { if (ds[i]) ds[i].open = true; });
  }
  function resetTurn() { turn = null; text = null; think = null; tools = {}; }
  // keepOrResetTurn is a send's reset of the turn being drawn: none while a
  // reply still streams. The server reads this socket's next message only
  // after the turn in flight, so its bubble does not end at the send, and its
  // next delta's html is that bubble's WHOLE text so far: a fresh bubble here
  // would draw the reply twice, the old part above and all of it below
  // (#538 round 1 F1). The reply goes on in the bubble it was in; the turn's
  // end resets as always.
  function keepOrResetTurn() { if (!session.streaming) resetTurn(); }

`+either(`  // owedRefetch pays a #chat-log refetch the streaming guard cancelled (see the
  // htmx:beforeRequest note): the turn is over, so the stored transcript is
  // drawn now. `+ChatLogRefetchEvent+` is one of chatLogTrigger's arms.
  function owedRefetch() {
    if (!session.refetchOwed) return;
    session.refetchOwed = false;
    if (window.htmx) window.htmx.trigger(logEl, `+strconv.Quote(ChatLogRefetchEvent)+`);
  }
`, `  // A preview's log has no partial to refetch, and no refetch is ever owed.
  function owedRefetch() {}
`)+`
`+either(`  // cardTool: which of the chief's carded tools a call is ('' for none), in
  // any runtime's spelling (ui.MusterToolIs: bare, mcp__muster__, muster_).
  function cardTool(nm) {
    nm = String(nm || '').replace(/^(?:mcp__muster__|muster_)/, '');
    return (nm === 'agent_dispatch' || nm === 'ask_owner') ? nm : '';
  }
  // dispatchCard swaps a streamed agent_dispatch row for its card: the agent it
  // started, or the refusal's sentence (ui.ReadDispatchResult's reading). A
  // result it cannot read keeps its row.
  function dispatchCard(row, output) {
    var r; try { r = JSON.parse(output || ''); } catch (e) { return; }
    if (!r || typeof r !== 'object') return;
    var src = '';
    if (r.agent_id > 0) src = `+strconv.Quote(DispatchCardPath+"?agent=")+` + encodeURIComponent(r.agent_id);
    else if (r.error) src = `+strconv.Quote(DispatchCardPath+"?refused=")+` + encodeURIComponent(String(r.error));
    if (!src) return;
    fetch(src, { credentials: 'include' }).then(function (res) { return res.ok ? res.text() : ''; }).then(function (html) {
      if (!html || !row.parentNode) return;
      var t = document.createElement('template'); t.innerHTML = html.trim();
      var card = t.content.firstElementChild;
      if (!card) return;
      row.parentNode.replaceChild(card, row);
      if (window.htmx) window.htmx.process(card);
    }).catch(function () {});
  }

  // pageCard draws a streamed page tool's result as its page card, by the
  // server's one renderer (ui.PageCard, served at PageCardPath), AFTER its row
  // — after the row's group when it is in one, so a folded group cannot hide
  // it. A result it cannot read draws nothing more.
  function pageCard(row, name, ok, output) {
    var m = /^(?:mcp__muster__|muster_)?(page_create|page_update|page_share_request)$/.exec(String(name || ''));
    if (!ok || !m) return;
    var r; try { r = JSON.parse(output || ''); } catch (e) { return; }
    if (!r || typeof r !== 'object' || r.error || !(r.page_id > 0)) return;
    var src = '/pages/' + encodeURIComponent(r.page_id) + '/card?tool=' + encodeURIComponent(m[1]) +
      (r.status ? '&status=' + encodeURIComponent(String(r.status)) : '') +
      (r.version ? '&version=' + encodeURIComponent(String(r.version)) : '');
    fetch(src, { credentials: 'include' }).then(function (res) { return res.ok ? res.text() : ''; }).then(function (html) {
      var anchor = row.closest('[data-tool-group]') || row;
      if (!html || !anchor.parentNode) return;
      var t = document.createElement('template'); t.innerHTML = html.trim();
      var card = t.content.firstElementChild;
      if (!card) return;
      anchor.parentNode.insertBefore(card, anchor.nextSibling);
    }).catch(function () {});
  }
`, `  // A preview page's tools are the page's: none is one of muster's carded
  // tools, and no card is fetched for any (each card is a session route).
  function cardTool() { return ''; }
  function dispatchCard() {}
  function pageCard() {}
`)+`
  // The stream renderer for the user-turn WebSocket's {type, content/id/name/args/
  // ok/output} messages: delta/thinking/tool_call/tool_result/user/error/done.
  //
  // ⚠ IT USED TO SERVE A SECOND SOURCE TOO, a raw EventSource on /events listening
  // for "agent.stream" (the server-side kickoff, rendered live). Nothing has
  // published that event since bcdd60bf (#66) removed EventAgentStream /
  // BroadcastAgentStream, so that stream was a second /events connection carrying
  // every event of the owner's bus for a listener that never fired; it is gone. A
  // kickoff turn shows once it persists, by the chat.reply refetch of #chat-log.
  function renderStreamMsg(msg) {
    // 🔴 A QUEUED MESSAGE IS SENT THE MOMENT ANY OF ITS TURN ARRIVES: the
    // "queued" words must not sit under a reply that is already streaming (an
    // owner reading them would send it again). "accepted" says so first; any
    // part of the reply says so too, for a server that sends no "accepted".
    if (msg.type !== 'queued' && msg.type !== 'error' && msg.type !== 'done') workingLabel(null);
    switch (msg.type) {
      // ⚠ A 'user' case used to draw a streamed kickoff prompt here. Nothing on
      // the server sends that type (the kickoff shows once it persists, by the
      // chat.reply refetch), so it went with the client renderer it called.
      case 'sent': {
        // The server's echo of a message this page sent (handleAgentWS): its
        // html replaces the plain text of the oldest bubble still waiting.
        var sb = pendingSent.shift();
        if (sb && msg.html != null) { sb.innerHTML = msg.html; sb.classList.remove('whitespace-pre-wrap'); }
        break;
      }
      case 'delta': {
        // The server renders the reply: "html" is this bubble's whole text so
        // far, drawn by ui.ChatMessageHTML. A delta without it (the socket
        // renders at most every so often, internal/api wsChatStream) is shown
        // as plain text after it, until the next html replaces both.
        var dt = ensureText();
        if (msg.html != null) {
          keepOpenHTML(dt, msg.html); dt._tail = null;
        } else if (msg.content) {
          if (!dt._tail) { dt._tail = document.createElement('span'); dt._tail.className = 'whitespace-pre-wrap'; dt.appendChild(dt._tail); }
          dt._tail.textContent += msg.content;
        }
        scroll();
        break;
      }
      case 'thinking':
        ensureThink().textContent += msg.content || '';
        // Close the current text bubble so any text AFTER this thinking starts a
        // fresh bubble appended below it — keeps parts in arrival (timestamp) order.
        text = null;
        scroll();
        break;
      case 'tool_call': {
        var c = toolChip(msg.id, msg.name, msg.target, msg.label);
        if (!c.args && msg.args) { c.args = pre('`+ToolInputLabel+`', clip(msg.args)); c.body.appendChild(c.args); }
        // Interleave: text streamed AFTER this tool call must render in a NEW bubble
        // below the chip, not merged into the pre-tool text bubble (which made tool
        // calls look out of order vs the narration).
        text = null;
        scroll();
        break;
      }
      case 'tool_result': {
        var r = toolChip(msg.id, msg.name); // defensive: create if missing
        // agent_dispatch's result is drawn as its card, by the server's one
        // renderer (ui.DispatchAgentCard), in place of the row.
        if (cardTool(msg.name) === 'agent_dispatch') dispatchCard(r.details, msg.output);
        pageCard(r.details, msg.name, msg.ok, msg.output);
        r.status.textContent = msg.ok ? '✓' : '✗';
        r.status.className = 'ml-auto shrink-0 font-semibold ' + (msg.ok ? 'text-accent' : 'text-st-error-fg');
        r.details.setAttribute('data-tool-status', msg.ok ? 'ok' : 'error');
        if (window.musterToolGroups) window.musterToolGroups.refresh(r.details);
        if (r.result) r.result.remove();
        r.result = pre('`+ToolOutputLabel+`', clip(msg.output));
        r.body.appendChild(r.result);
        text = null;
        scroll();
        break;
      }
      case 'queued':
        // The message is held for the agent's turn in flight; it will be sent.
        showWorking();
        workingLabel(msg.content || '');
        break;
      case 'accepted':
        // The runtime took the queued message (reset above): working on it.
        break;
      case 'error':
        var et = ensureText();
        // The words go in as plain text, on a line of their own after whatever
        // the reply had streamed (the server flushed its html first).
        var note = document.createElement('p');
        note.className = 'my-1 whitespace-pre-wrap';
        if (msg.unsent) {
          // Never sent (the agent stayed busy): a notice in words, and the
          // text back in the composer unless something new was typed there.
          et.setAttribute('data-unsent', '');
          note.textContent = msg.content || '';
          if (msg.text && !input.value.trim()) { input.value = msg.text; if (window.musterComposerFit) window.musterComposerFit(input); }
        } else if (msg.worded && !msg.retry) {
          // A failure the server said in words with no Retry (it may have
          // run: ui.TurnFailureWords): its words, not an "[error]".
          note.textContent = msg.content || '';
        } else if (msg.retry && msg.text) {
          // A failure whose message provably did not run, said in words by the
          // server (ui.TurnFailureWords): Retry sends the SAME text again, once.
          note.textContent = msg.content || '';
          et.setAttribute('`+ChatRetryAttr+`', '');
          var rb = document.createElement('button');
          rb.type = 'button';
          rb.setAttribute('`+ChatRetryButtonAttr+`', '');
          rb.className = 'press mt-2 flex min-h-[44px] items-center rounded-lg bg-accent px-3 text-sm font-semibold text-on-accent transition hover:bg-accent/90';
          rb.textContent = `+strconv.Quote(ChatRetryLabel)+`;
          var again = msg.text;
          rb.addEventListener('click', function () { rb.disabled = true; rb.remove(); sendText(again); });
          note.appendChild(rb);
        } else {
          note.textContent = '[error] ' + (msg.content || '');
        }
        et.appendChild(note);
        hideWorking();
        resetTurn();
        session.streaming = false;
        sendBtn.disabled = false;
        owedRefetch();
        scroll();
        break;
      case 'done':
        hideWorking();
        resetTurn();
        session.streaming = false;
        sendBtn.disabled = false;
        owedRefetch();
`+agent(`        // Mark this session read: a reply we just watched shouldn't linger as
        // "unread" in the notification FAB. Best-effort; ignore errors.
        if (sessionId) {
          try {
            fetch('/agents/sessions/' + sessionId + '/read', { method: 'POST', credentials: 'include' }).catch(function () {});
          } catch (e) {}
        }
`)+`        break;
    }
  }

  // The open, measured (faro.go's musterOpen; absent while telemetry is off).
  // The transcript is in the document, so it is painted by the time this
  // runs; the chat is usable once its socket is open.
  var opening = null, live = null;
  // drop detaches the current socket and closes it: its close is nobody's.
  function drop() {
    var old = ws;
    ws = null; session.ws = null;
    if (!old) return;
    old.onopen = null; old.onmessage = null; old.onclose = null;
    try { old.close(); } catch (e) {}
  }
  // connect opens the chat's socket; why is the reconnect's reason
  // (live.go), nothing for the page's first open.
  function connect(why) {
    clearTimeout(retryTimer); retryTimer = 0;
    if (session.disposed) return;
    // 🔴 ONE SOCKET: the one before is detached and closed first.
    drop();
    // A socket REPLACED mid-turn (a wake judged it stale) never says "done" to
    // this page: the new one knows nothing of the turn. The page stops waiting
    // on it, and the new socket's open redraws the log — and the row — from the
    // server (onopen).
    if (session.streaming) { session.streaming = false; sendBtn.disabled = false; resetTurn(); }
    // Its echoes will never come: a bubble it left waiting keeps its plain
    // text (the chat log's refetch redraws it), and no echo on this socket may
    // land in it.
    pendingSent = [];
`+either(`    var url = scheme() + '//' + location.host + '/agents/' + agent + '/ws';
    if (sessionId) url += '?session=' + encodeURIComponent(sessionId);
    if (window.musterOpen) {
      opening = window.musterOpen.begin('agent', why ? { reconnect: true, reconnect_reason: why } : undefined);
      opening.mark('first_paint');
    }
    var tp = opening ? opening.tp() : '';
    if (tp) url += (url.indexOf('?') < 0 ? '?' : '&') + 'tp=' + encodeURIComponent(tp);
    var sock = ws = new WebSocket(url);`, `    // The page's transport, in the socket's place (ChatTransportVar).
    var sock = ws = window.`+ChatTransportVar+`.open();`)+`
    session.ws = ws;
    madeAt = lastAt = Date.now(); beat = false;
    sock.onopen = function () {
      retry = 0; lastAt = Date.now();
      // A RECONNECT redraws "working…" from the server: a turn that started or
      // ended while there was no socket is the server's to say.
      if (why) workingFromServer();
      if (opening) { opening.mark('stream_connected'); opening.mark('usable'); opening.end('ok'); live = opening; opening = null; }
    };
    sock.onmessage = function (ev) {
      lastAt = Date.now();
      // A heartbeat says only that the socket is alive.
      if (ev.data === `+strconv.Quote(LivePingFrame)+`) { beat = true; return; }
      var msg;
      try { msg = JSON.parse(ev.data); } catch (e) { return; }
      renderStreamMsg(msg);
    };
    sock.onclose = function (ev) {
      if (session.disposed || ws !== sock) return;
      ws = null; session.ws = null;
      var o = opening || live, why = 'closed_' + (ev && ev.code);
      if (opening) opening.end(why);
      if (o) o.disconnected(why, { phase: opening ? 'opening' : 'live', code: ev && ev.code });
      opening = null; live = null;
      // A turn streaming over it is over as far as this socket goes — but NOT
      // over as far as the server goes: the turn runs on to its end detached
      // from the socket (handleAgentWS). 🔴 SO THE ROW IS NOT HIDDEN HERE. It used
      // to be, and then nothing redrew it: a dropped or replaced socket mid-turn
      // left "working…" gone while the chief worked, until the reply landed.
      // The row is redrawn from the server's count — showing while the turn
      // runs (workingFromServer). A refetch the guard cancelled is still paid,
      // as before.
      if (session.streaming) { session.streaming = false; sendBtn.disabled = false; resetTurn(); owedRefetch(); workingFromServer(); }
      retry++;
      // A hidden or offline page waits for its wake (live.go).
      if (liveCanRetry()) retryTimer = setTimeout(function () { connect('retry'); }, liveDelay(retry));
    };
  }
  // wake (restore.go): a closed socket reconnects at once; an open one that
  // has heard no heartbeat for staleMs is replaced; one still opening is left
  // to finish unless it has been opening for that long too.
  function wake(why, staleMs) {
    if (session.disposed) return;
    var now = Date.now();
    if (!ws || ws.readyState > 1) {
      if (!liveCanRetry() || (why === 'tick' && retryTimer)) return;
      retry = 0;
      connect(why === 'tick' ? 'retry' : why);
      return;
    }
    if (ws.readyState === 0) { if (now - madeAt > staleMs) connect(why === 'tick' ? 'stale' : why); return; }
    if (beat && now - lastAt > staleMs) connect(why === 'tick' ? 'stale' : why);
  }
  connect();
`) + agent(`  // Back and Forward (restore.go): the socket is closed as the page is hidden
  // and opened again, at once, when it is restored. Caught up is the chat
  // log's refetch, which the restore's reopened event stream starts
  // (chatLogTrigger's htmx:sseOpen arm).
  `+restoreJoinJS(`{
    alive: function () { return !session.disposed; },
    hide: function () { clearTimeout(retryTimer); retryTimer = 0; drop(); },
    wake: wake,
    show: function (why) {
      retry = 0;
      if (!ws || ws.readyState > 1) connect(why || 'pageshow');
      return new Promise(function (resolve) {
        function done(e) {
          if (!e.detail || !e.detail.elt || e.detail.elt.id !== 'chat-log') return;
          document.body.removeEventListener('htmx:afterRequest', done);
          resolve();
        }
        document.body.addEventListener('htmx:afterRequest', done);
      });
    }
  }`)+`
`) + `  // The interim observer of window.__cgLayoutLog, when it ran for THIS log:
  // torn down, and a reader who scrolled away meanwhile stays where they are.
  // ⚠ NOT NAMED pre: start() already has a function pre() (the tool chip's
  // <pre> blocks), and a var of that name, hoisted, replaced it — every tool
  // result then threw.
  var interim = window.__cgLayout;
  window.__cgLayout = null;
  if (interim) {
    if (interim.ro) interim.ro.disconnect();
    interim.log.removeEventListener('scroll', interim.onScroll);
    if (interim.log !== logEl) interim = null;
  }
  // Open scrolled to the latest message: the transcript is laid out
  // by now, so forceScroll() reads the full scrollHeight and pins the log to bottom.
  // Two things open elsewhere, and neither is a memory of where the chat was
  // left (there is none: every chat opens at its end): a moment (?at=), and a
  // reader who scrolled up while the page was still loading (interim.away).
  var moment = document.getElementById('session-moment');
  if (interim && interim.away) {
    session.stick = false;
  } else if (moment) {
    // A moment (?at=): open at its marker, not at the end.
    session.stick = false;
    logEl.scrollTop += moment.getBoundingClientRect().top - logEl.getBoundingClientRect().top - logEl.clientHeight / 3;
  } else {
    forceScroll();
  }

` + stream(`  // 🔴 NEVER A SILENT SEND. With the socket open the message goes over it and
  // the reply streams back. With it NOT open — still connecting, dropped, or
  // refused — this used to return and do nothing at all. Now the browser sends
  // the form itself (POST, a redirect back here): the same turn, by the door
  // that needs no socket. The form's nonce is renewed after a socket send, so
  // that message and the next are never taken for one.
  //
  // composed, when given, is the message with its attachment lines
  // (attach.go): it is posted in a hidden field of the box's name, and the box
  // keeps only what was typed — its draft too — so the signed link is never
  // put where it is seen.
`+either(`  function nativeSend(composed) {
    // The draft (composer_draft.go) is cleared by the page this comes back to,
    // if it says the message went.
    if (window.musterDraft) window.musterDraft.pending(input);
    if (composed != null) {
      var h = document.createElement('input');
      h.type = 'hidden';
      h.name = input.getAttribute('name') || 'text';
      h.value = composed;
      input.removeAttribute('name');
      form.appendChild(h);
    }
    HTMLFormElement.prototype.submit.call(form);
  }`, `  // A preview's chat has no form door: a message sent while its transport
  // is not open waits in the transport, which sends it (sendText) once it is.
  function nativeSend(composed) {
    var t = composed != null ? composed : input.value.trim();
    if (t && window.`+ChatTransportVar+`.later(t)) { input.value = ''; if (window.musterComposerFit) window.musterComposerFit(input); }
  }`)+`
  function renewNonce() {
    var n = document.getElementById('chat-nonce');
    if (!n) return;
    n.value = '';
    if (!window.crypto || !crypto.getRandomValues) return;
    var b = new Uint8Array(16), s = '';
    crypto.getRandomValues(b);
    for (var i = 0; i < b.length; i++) s += (b[i] < 16 ? '0' : '') + b[i].toString(16);
    n.value = s;
  }
  // sentBubble draws the owner's own message the moment it is sent, as plain
  // text (its line breaks kept), and queues it for the server's 'sent' echo,
  // which replaces the text with the message's rendered html.
  //
  // chips are the transcript's chips (attach.go's uploadReply.Chip, the
  // server's own markup) of the attachments sent with it, drawn under the
  // text in place of their lines, as the echo that replaces it will.
  function sentBubble(t, chips) {
    var ub = bubble('user');
    ub.classList.add('whitespace-pre-wrap');
    ub.textContent = t;
    if (chips && chips.length) {
      var row = document.createElement('div');
      row.setAttribute('data-attachments', '');
      row.className = 'my-1 flex flex-wrap gap-2';
      row.innerHTML = chips.join('');
      ub.appendChild(row);
    }
    pendingSent.push(ub);
    // Its time, under it (chat_time.go), until the refetch draws the stored
    // row's own.
    if (window.musterChatTime) { var lt = window.musterChatTime.el(Date.now(), 'user'); lt.setAttribute('data-chat-local', ''); ub.after(lt); }
    return ub;
  }
  function send() {
    // The chief's paperclip (attach.go): a Send while a file is still
    // uploading waits, and the message is the text, then a line per
    // attachment — composed once, here, and that one text is what goes.
    var att = form.musterAttach;
    if (att && att.pending()) { att.say(att.pendingMessage); return; }
    var typed = input.value.trim();
    var t = att ? att.compose(typed) : typed;
    if (!t) return;
    if (!ws || ws.readyState !== 1 || silent()) { nativeSend(t !== typed ? t : null); return; }
    var chips = att ? att.chips() : null;
    sentBubble(typed, chips);
    forceScroll(); // his own send always brings the latest into view
    ws.send(JSON.stringify({ type: 'message', text: t }));
    // Sent with the message: off the composer (one attached meanwhile stays).
    if (att) att.sent();
    try { window.cgTrack('chat.sent', { agent: (form.getAttribute('data-agent') || '') }); } catch (e) {}
    input.value = '';
    if (window.musterComposerFit) window.musterComposerFit(input);
    // Taken by the socket: its draft goes.
    if (window.musterDraft) window.musterDraft.sent(input);
    renewNonce();
    sendBtn.disabled = true;
    keepOrResetTurn();
    session.streaming = true;
    showWorking();
  }
  // sendText sends text as the owner's next message WITHOUT touching the
  // composer's box or its draft (a question card's answer): send()'s socket
  // path minus the box, or a form post of its own (nativeSend's door).
  // card: the ask_owner card's ask id when the CARD sends t as its answer
  // (OwnerCardField), so the server settles that card and no other.
  function sendText(t, card) {
    card = Number(card) > 0 ? Number(card) : 0;
    if (!ws || ws.readyState !== 1 || silent()) {
`+either(`      var f = document.createElement('form');
      f.method = 'post';
      f.action = form.getAttribute('action') || '';
      f.style.display = 'none';
      form.querySelectorAll('input[type=hidden]').forEach(function (h) {
        var c = document.createElement('input'); c.type = 'hidden'; c.name = h.name; c.value = h.value; f.appendChild(c);
      });
      var tx = document.createElement('input'); tx.type = 'hidden'; tx.name = input.name || 'text'; tx.value = t; f.appendChild(tx);
      if (card) { var oc = document.createElement('input'); oc.type = 'hidden'; oc.name = '`+OwnerCardField+`'; oc.value = String(card); f.appendChild(oc); }
      document.body.appendChild(f);
      HTMLFormElement.prototype.submit.call(f);
`, `      window.`+ChatTransportVar+`.later(t);
`)+`      return;
    }
    sentBubble(t);
    forceScroll();
    ws.send(JSON.stringify(card ? { type: 'message', text: t, `+OwnerCardField+`: card } : { type: 'message', text: t }));
    renewNonce();
    sendBtn.disabled = true;
    keepOrResetTurn();
    session.streaming = true;
    showWorking();
  }
`+either("", `  // The frame's bridge sends the page's ask(text) through here (preview_chat.go).
  session.sendText = sendText;
`)+either(`  // preventDefault only once send() has taken the message: if it throws, the
  // event is left alone and the browser submits the form.
  form.addEventListener('submit', function (e) { send(); e.preventDefault(); });`, `  // A preview's form is never sent by the browser: it has no door.
  form.addEventListener('submit', function (e) { e.preventDefault(); send(); });`)+`
  input.addEventListener('keydown', function (e) {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); send(); }
  });
`) + three(``, ``, `  // THE OFFICER'S SEND (OfficerChatComposer): its composer posts the
  // message to the officer's chat route and, on the server's OK, says so
  // (mv-sent). The turn has started, so the row says it is working at once;
  // the log's re-read on the same event draws it from the server's count of
  // the chat's turns, and the re-read when the turn ends hides it. Bound
  // once per document: the listener reads the live chat.
  if (!window.__cgOfficerSent) {
    window.__cgOfficerSent = true;
    document.addEventListener('mv-sent', function () {
      var c = window.__cgChat;
      if (c && c.showWorking) c.showWorking();
    });
  }
`) + agent(`
  // THE CHIEF'S QUESTION CARDS (ui/owner_ask.go): a tapped option, the picks
  // of a multi-select card, or an "Other" answer is sent as the owner's next
  // message — through send(), so by the socket or, without one, the form post,
  // exactly as if they had typed it. The card shows itself answered from the
  // stored transcript on the refetch that follows; until then it is disabled,
  // so a second tap cannot send a second answer. The wiring is the ONE shared
  // with a session view's chief strip (ownerAskWireJS); bound once per
  // #chat-log (the element outlives its refetches); send is this start's.
  //
  // 🔴 THE ANSWER NEVER GOES THROUGH THE COMPOSER'S BOX. It used to be written
  // into #chat-input and sent with send(), which cleared the box and the saved
  // draft — a half-typed message the owner had there was lost by a tap. So the
  // answer is sent DIRECTLY (sendText): over the socket, or, without one, as
  // its own form post carrying the chat form's hidden fields; the box and its
  // draft are left exactly as they were.
  (`+ownerAskWireJS+`)(logEl, function (card, a) { sendText(a.text, a.ask); });
  // THE SAME CARD, DRAWN AS AN INLINE ASK CARD (ask_card.go, AskCard.InChat):
  // the chief's own ask_owner card named in its reply ([[ask:<id>]]) in the
  // chat it was asked in. Its answer is sent as the owner's next message
  // naming the card — what the card's own buttons send (above) — never through
  // the composer, and once: its controls go off. The card flips to answered
  // when the queue changes (askCardJS's live read), and the stored log's
  // refetch draws it so. f is its answer form, text the answer.
  //
  // 🔴 A STALE CARD SENDS NOTHING. The card on screen may be older than the
  // ask (answered on the phone, expired) while the page heard no change; a
  // send would then start a turn with an answer to nothing. So the card is
  // read again first (the cards' live read): only a card still open sends; any
  // other is redrawn as it stands, with a sentence saying nothing was sent.
  logEl.__askCardInChatSend = function (f, text) {
    if (f.getAttribute('data-ask-card-sent')) return;
    f.setAttribute('data-ask-card-sent', '1');
    var id = f.getAttribute('data-ask-card-form');
    var controls = document.querySelectorAll('[form="' + f.id + '"]');
    function off(v) { controls.forEach(function (el) { el.disabled = v; if (v) el.setAttribute('aria-disabled', 'true'); else el.removeAttribute('aria-disabled'); }); }
    function say(words) {
      var card = document.querySelector('[data-ask-card-id="' + id + '"]:not([data-ask-card-row])');
      var e = card && card.querySelector('[data-ask-card-error]');
      if (!card) return;
      if (!e) { e = document.createElement('span'); e.setAttribute('role', 'alert'); e.setAttribute('data-ask-card-error', ''); e.className = 'break-words text-xs text-st-error-fg'; card.appendChild(e); }
      e.textContent = words; e.classList.remove('hidden');
    }
    off(true);
    fetch(`+strconv.Quote(AskCardsPath+"?id=")+` + encodeURIComponent(id), { credentials: 'same-origin', headers: { 'HX-Request': 'true' } }).then(function (r) {
      return r.ok ? r.text() : null;
    }).then(function (t) {
      if (t === null) throw new Error('unread');
      var doc = new DOMParser().parseFromString('<body>' + t + '</body>', 'text/html');
      var fresh = doc.querySelector('[data-ask-card-id="' + id + '"]:not([data-ask-card-row])');
      if (fresh && fresh.getAttribute('data-ask-card') === '`+AskCardOpen+`') { sendText(text, id); return; }
      // No longer open (or no longer the viewer's): drawn as it stands.
      document.querySelectorAll('[data-ask-card-id="' + id + '"]:not([data-ask-card-row])').forEach(function (old) {
        if (fresh) old.replaceWith(fresh.cloneNode(true));
      });
      f.remove();
      say('`+AskCardStaleWords+`');
    }).catch(function () {
      f.removeAttribute('data-ask-card-sent');
      off(false);
      say('That answer was not sent: no connection. Try again.');
    });
  };
  if (!logEl.__askCardInChatBound) {
    logEl.__askCardInChatBound = true;
    logEl.addEventListener('submit', function (e) {
      var af = e.target;
      if (af && af.hasAttribute && af.hasAttribute('`+AskCardInChatAttr+`') && af.id) {
        // The option pressed; else every box ticked and the text typed. An
        // empty answer is left to askCardJS, which says what is missing.
        var s = e.submitter, picks = [], typed = '';
        if (s && s.name === 'option') picks.push(s.value);
        else document.querySelectorAll('[form="' + af.id + '"]').forEach(function (c) {
          if (c.type === 'checkbox' && c.checked) picks.push(c.value);
          if (c.tagName === 'TEXTAREA' && c.value.trim()) typed = c.value.trim();
        });
        if (typed) picks.push(typed);
        if (!picks.length) return;
        e.preventDefault();
        e.stopPropagation(); // the card's answer is this chat's, not askCardJS's post
        logEl.__askCardInChatSend(af, picks.join(`+strconv.Quote(OwnerAskMultiSep)+`));
      }
    });
  }
  // A notice the server drew for a send the browser made has been shown: take
  // it out of the address, so a reload does not repeat it.
  try {
    var here = new URL(location.href);
    if (here.searchParams.has('notice')) {
      here.searchParams.delete('notice');
      history.replaceState(history.state, '', here.pathname + here.search + here.hash);
    }
  } catch (e) {}
`) + `  } // end start
` + pages(`
  // 🔴 THE TRANSCRIPT IS LAID OUT BEFORE ITS FIRST PAINT, NOT AT start().
  // start() waits for DOMContentLoaded, and DOMContentLoaded waits for the
  // DEFERRED vendor scripts (htmx, sse.js in <head>). When they arrive after the
  // document has parsed — a cold cache, a slow network — the browser paints the
  // transcript in between: raw text (a message's blank lines collapsed),
  // unclamped, scrolled to the TOP. start() then converts the markdown, the
  // clamp shrinks the tall bubbles and the log jumps to its end, and every
  // bubble on screen moves. Measured on a 200-message transcript at 1280px with
  // 150 ms RTT and a 4x CPU: CLS 0.37 (markdown) and 0.43 (plain text), one
  // shift each, the bubbles as its sources. A frame log of a cold-browser
  // open that shifted showed two frames painted with 0 of 200 bubbles
  // converted and scrollTop 0 before start() ran.
  // (The bubbles have since come from the server already rendered — there is
  // no conversion left to wait for — but the scroll to the end and the clamp
  // still are, so this still runs before the first paint.)
  //
  // So agentChatPane emits a call to this right after #chat-form and the
  // composer's fit and draft scripts, while the parser is still blocked on that
  // inline script: the scroll to the end is applied in the same task that
  // inserted the bubbles, before anything can paint them, and the clamp
  // follows at the microtask checkpoint that ends the script, still before the
  // parser goes on.
  // A clamp that shrinks the log after the scroll leaves it at its end: the
  // scroll position is clamped to the new height. It needs nothing htmx
  // provides. start() later runs the same steps again, as no-ops.
  //
  // ⚠ THIS SCRIPT AND bubbleClampScript MUST THEREFORE BE PARSED BEFORE
  // #chat-log (AgentDetailPage emits them ahead of the content column). Emitted
  // after it, window.__cgLayoutLog is undefined at the call and the transcript
  // is laid out at DOMContentLoaded again; the clamp script after it would
  // clamp only when it ran.
  //
  // 🔴 AFTER THE FORM, NOT BETWEEN THE LOG AND THE FORM. The call is a long
  // script, and the parser may yield after one: placed straight after
  // #chat-log, a frame then painted #chat-form before #chat-input was parsed
  // (13px tall, then 57px) — a shift of the form on every size, in about half
  // of the opens of a seven-message agent, where main read 0.
  //
  // Until start() runs, an observer here keeps a reader who has not scrolled
  // away at the end (the header, say, may still change the log's box), and
  // records whether they HAVE scrolled away: start() reads that (.away)
  // instead of pinning to the end, so a reader who scrolled up while the
  // deferred scripts were loading is not pulled back down, and then tears the
  // observer and its listener down.
  window.__cgLayoutLog = function () {
    var log = document.getElementById('chat-log');
    if (!log) return;
    // A MOMENT (?at=, an officer's "Show session"): opened at its marker,
    // and counted as scrolled away so nothing pins the log back to the end.
    // ...or AN ASK'S CARD (ui.AskInChatHref: a chief ask's notification opens
    // its chat at it), the same way.
    var moment = document.getElementById('session-moment') || `+askInChatAnchorJS+`;
    // An ask's card inside the folded "N open asks" line: opened, so the log
    // can be laid out at it (askPinGroup).
    var folded = moment && moment.closest && moment.closest('details[`+askPinFoldedAttr+`]');
    if (folded && !folded.open) folded.open = true;
    var cf = document.getElementById('chat-form');
    if (moment) {
      log.scrollTop += moment.getBoundingClientRect().top - log.getBoundingClientRect().top - log.clientHeight / 3;
    } else {
      log.scrollTop = log.scrollHeight;
    }
    log.removeAttribute('data-cg-unlaid');
    if (cf) cf.removeAttribute('data-cg-unlaid');
    // away: scrolled more than 48px from the end, as start()'s stick; the
    // follow answers growth that pushed the end away (start()'s lastGap), and
    // the messages are observed as well as the box.
    function gapOf() { return log.scrollHeight - log.scrollTop - log.clientHeight; }
    var pre = { log: log, away: !!moment, ro: null, gap: gapOf() };
    pre.onScroll = function () { pre.away = gapOf() >= 48; pre.gap = gapOf(); };
    log.addEventListener('scroll', pre.onScroll, { passive: true });
    if (typeof ResizeObserver !== 'undefined') {
      pre.ro = new ResizeObserver(function () {
        var g = gapOf();
        if (!pre.away && g > pre.gap + 1) log.scrollTop = log.scrollHeight;
        pre.gap = gapOf();
      });
      pre.ro.observe(log);
      for (var i = 0; i < log.children.length; i++) pre.ro.observe(log.children[i]);
    }
    window.__cgLayout = pre;
  };

  // Global, document-lifetime hooks (the <body> survives hx-boost swaps, so
  // these must bind exactly once — guarded). start() reads its target agent from
  // the live #chat-form[data-agent], so a single htmx:load hook stays correct
  // across boosted navigations between different agents; disposeChat() is
  // page-agnostic (operates on window.__cgChat).
  if (!window.__cgChatGlobals) {
    window.__cgChatGlobals = true;
    // Tear the outgoing socket down when an hx-boost navigation swaps the whole
    // <body> away (target === body). Partial swaps within the page (grants pane,
    // model form, SSE log appends) target sub-elements and must NOT kill the chat.
    document.body.addEventListener('htmx:beforeSwap', function (e) {
      var t = e.detail && e.detail.target;
      if (t === document.body) disposeChat();
      // Where a #chat-log refetch found the reader (afterSwap below), and
      // whether they had opened the folded "N open asks" line (askPinGroup).
      if (t && t.id === 'chat-log') {
        t.__cgTop = t.scrollTop;
        t.__cgPinOpen = !!t.querySelector('details[`+askPinFoldedAttr+`][open]');
      }
    });
    // ...and whenever the page is left by any swap, a history restore
    // included, which fires no htmx:beforeSwap (nav_inplace.go's leave).
    document.addEventListener('`+PageLeaveEvent+`', disposeChat);
    // (Re)connect the chat after a boosted body-swap / history restore brings a
    // chat page in. Idempotent via the form's data-cg-chat marker.
    document.body.addEventListener('htmx:load', start);
    // The running turn's asks (ui.TurnAsksSlot) stay at the END of the chat,
    // just above "working…": a swap of the slot moves it below whatever the
    // turn streamed in since it was drawn (the owner's own line among it).
    document.body.addEventListener('htmx:afterSwap', function (e) {
      var t = e.detail && e.detail.target;
      if (!t || t.id !== '`+TurnAsksID+`' || !t.parentNode) return;
      var w = document.getElementById('chat-working');
      if (w && w.parentNode === t.parentNode) { if (t.nextElementSibling !== w) t.parentNode.insertBefore(t, w); }
      else if (t.parentNode.lastElementChild !== t) t.parentNode.appendChild(t);
    });
    // Guard the sse:chat.reply #chat-log refresh: never let it fire WHILE a WS turn
    // is mid-stream (it would replace the in-flight streamed bubbles). chat.reply
    // fires again after 'done' (streaming=false), which refreshes canonically.
    //
    // 🔴 A REFETCH CANCELLED HERE IS OWED, NOT DROPPED. 'done' (the socket) and
    // chat.reply (the event stream) travel on two connections, and the server
    // sends 'done' FIRST but nothing orders their arrival: chat.reply can land
    // while 'done' is still in flight, and was then cancelled with no second one
    // to follow — the stored turn never drawn. A streamed text reply hid that (its
    // bubbles were already on screen); a turn the server draws differently from
    // its stream — an ask_owner question card, a dispatched agent's card — stayed
    // a plain tool row. So the cancel records the debt, and the turn's end pays it
    // (owedRefetch in agentChatScript).
    document.body.addEventListener('htmx:beforeRequest', function (e) {
      var elt = e.detail && e.detail.elt;
      if (elt && elt.id === 'chat-log' && window.__cgChat && window.__cgChat.streaming) {
        window.__cgChat.refetchOwed = true;
        e.preventDefault();
      }
    });
    // Conditional #chat-log refetch (ui.ChatLogBody): send the version this log
    // was last drawn from; the server answers 204 (no swap) when it would draw
    // the same thing. A 200 carries the new version, recorded on afterSwap below.
    //
    // 🔴 NOT WHILE THE LOG HOLDS ANYTHING THE SERVER DID NOT DRAW. A WS turn draws
    // its bubbles here (bubble/newTurn mark them data-chat-local) — the user's own
    // message, the streamed reply, an "[error]" from a turn that failed. A turn
    // that failed may have stored nothing, so the server's version is still the
    // page's and a 204 would keep made-up content on screen for ever. With any
    // local node present the refetch asks for the full answer, which redraws the
    // log from what the server really holds.
    document.body.addEventListener('htmx:configRequest', function (e) {
      var elt = e.detail && e.detail.elt;
      var ver = elt && elt.id === 'chat-log' && elt.getAttribute('data-chat-version');
      if (ver && !elt.querySelector('[data-chat-local]')) e.detail.headers['`+ChatLogVersionHeader+`'] = ver;
    });
    // After a #chat-log refresh swap: pin to the bottom (the WS client only
    // scrolls on its own events, so a server-driven refresh needs this). The
    // fresh bubbles arrive rendered by the server (chatBubble).
    document.body.addEventListener('htmx:afterSwap', function (e) {
      var t = e.detail && e.detail.target;
      if (t && t.id === 'chat-log') {
        var xhr = e.detail.xhr;
        var ver = xhr && xhr.getResponseHeader('`+ChatLogVersionHeader+`');
        if (ver) t.setAttribute('data-chat-version', ver); else t.removeAttribute('data-chat-version');
        // A folded "N open asks" the reader opened stays open across the
        // re-render (the server draws it closed).
        if (t.__cgPinOpen) { var fp = t.querySelector('details[`+askPinFoldedAttr+`]'); if (fp) fp.open = true; }
        // While THIS page's own turn streams, the row stays up whatever the
        // render said: the page knows a turn is running that a render can
        // have been drawn before (the guard below cancels most refetches then,
        // not every one — a reconnect's is let through).
        if (window.__cgChat && window.__cgChat.streaming && window.__cgChat.showWorking) window.__cgChat.showWorking();
        // Respect sticky scroll: only pin to bottom if the user hasn't scrolled up
        // (stick !== false). Default to pinning when there's no live chat session.
        // A PROTECTIVE GUARD, NOT A MEASURED FIX: a reader scrolled up is put
        // back exactly where the swap found them. htmx's innerHTML swap inserts
        // the new children before it removes the old ones, and scroll anchoring
        // CAN then move the log to keep a node that is about to go (the
        // mechanism components.go's [overflow-anchor:none] note describes for
        // the shell; not observed on #chat-log). [overflow-anchor:none] on the
        // log is not used instead: it would also turn off the anchoring that
        // keeps a reader's place while an image or card ABOVE them grows.
        if (!window.__cgChat || window.__cgChat.stick !== false) t.scrollTop = t.scrollHeight;
        else if (typeof t.__cgTop === 'number') t.scrollTop = t.__cgTop;
      }
    });
  }
`) + `
  // Arrival on a non-boosted (real) load: this <script> re-executes as part of
  // the page body, so just start once the DOM is ready.
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', start);
  } else {
    start();
  }
})();
`
}

// composerFocusScript puts the cursor in #chat-input, after the pane is laid
// out (the page's form is invisible until window.__cgLayoutLog, so autofocus
// alone can miss it, and an htmx swap — the chief panel's body — never honours
// autofocus). On the page it also drops ComposerFocusParam from the address,
// so a reload of it does not take the focus again. Drawn only when the server
// set FocusComposer.
func composerFocusScript(surface ChatSurface) g.Node {
	drop := ""
	if surface == ChatSurfacePage {
		drop = `try { var u = new URL(location.href); if (u.searchParams.has('` + ComposerFocusParam + `')) { u.searchParams.delete('` + ComposerFocusParam + `'); history.replaceState(history.state, '', u); } } catch (e) {}`
	}
	return Script(g.Raw(`(function () { var i = document.getElementById('chat-input'); if (i) i.focus({ preventScroll: true }); ` + drop + ` })();`))
}
