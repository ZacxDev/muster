package ui

import (
	"github.com/ZacxDev/muster/internal/sessionname"

	"io"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/mirror"
)

// AgentCardView is one agent as internal/api's cardViewIndexed composes it:
// what the sidebar's row, the session switcher's pill and the agent page's
// status strip, ⋯ menu and notices draw (agent_actions.go). The name is the
// retired Agents list's, whose card grid it was built for.
type AgentCardView struct {
	ID int64
	// SessionID is the agent's latest session (agents.Store.LatestSessionIDs),
	// 0 when it has none or the read failed. Every link drawn to this agent —
	// the sidebar's row, the switcher's pill, home's target — names it (PageHref).
	SessionID int64
	// Kind and CCAccount are the agent's kind and Claude account name.
	Kind      string
	CCAccount string
	// WorkerPool is the machine-job worker pool the agent belongs to
	// (agents.Agent.WorkerPool); "" for none. Nothing draws it from this view
	// now (the retired Agents list's card drew a "pool" chip).
	WorkerPool  string
	Name        string
	DisplayName string
	// SessionName is the agent's name (internal/sessionname), resolved by
	// internal/api; every surface draws it through sessionTitle.
	SessionName sessionname.Name
	Repo        string
	Status      string // pending|provisioning|running|stopped|error|asleep
	// Waking: something asked for this sleeping agent, and it is not up yet.
	Waking    bool
	// WaitingStarts is what waits for one of this chief's slots; set on its own
	// owner's view of its page only.
	WaitingStarts []WaitingStart
	KickedOff bool
	// KickoffOwed is agents.KickoffOwed for this agent: a kickoff message is
	// stored and nothing delivered it. It renders as a badge BESIDE the status
	// dot, never as a status value — see kickoffOwedBadge.
	//
	// 🔴 IT IS NOT DERIVED HERE, AND IT MUST NOT BE. The note text is not on this
	// view at all (it is operator-authored instruction text; agents.Agent tags it
	// `json:"-"` and this package would put it in HTML), so the boolean is
	// composed in internal/api's cardViewIndexed from the stored row and arrives
	// already decided.
	KickoffOwed bool
	// KickoffFailed is agents.KickoffFailed: the first turn was handed to a gateway
	// (the row is stamped kicked_off, so KickoffOwed is false) and it did not
	// complete. It renders as a "kickoff failed" badge beside the status dot plus the
	// failure text and the remedy — see kickoffFailedBadge and kickoffFailureDetail.
	// Mutually exclusive with KickoffOwed by construction.
	KickoffFailed bool
	// KickoffFailure is the text to show for a failed kickoff:
	// agents.KickoffFailureText, composed in internal/api's cardViewIndexed with the
	// pending note already SCRUBBED out (agents.ScrubNote). This package never sees
	// the note and must not be handed raw kickoff_error.
	KickoffFailure string
	// KickoffResendSafe is agents.KickoffResendSafe: the failure proves nothing was
	// sent, so the remedy may say re-sending is safe. Otherwise the remedy says to
	// check whether the agent is already working first. See KickoffFailedRemedy.
	KickoffResendSafe bool
	// KickoffAwaitingGrant is agents.KickoffAwaitingGrant: the first turn is held,
	// unsent, until the owner approves this agent's github connector request (its
	// repository cannot be checked out before). It renders as a "waiting for your
	// github approval" line linking to Connectors — see kickoffAwaitingGrantNotice.
	// Composed in internal/api's cardViewIndexed; only the boolean crosses.
	KickoffAwaitingGrant bool
	// GitHubProblem is why the GitHub App cannot currently serve this agent's
	// repository (its credentials refused at the token mint, a rate limit, the
	// repository outside the installation), "" when nothing is known to be wrong
	// or no App is configured. Composed in internal/api's cardViewIndexed from
	// githubapp's operator-facing text, which never carries a token.
	GitHubProblem string
	// Outcome is how the work this agent was started on ended (agentoutcome:
	// running|done|failed|stuck, "" untracked) and OutcomeReason why, scrubbed of
	// the note. A failed or stuck outcome draws a badge on the strip, a notice
	// above the transcript and a marker on the sidebar row (agent_outcome.go).
	Outcome       string
	OutcomeReason string
	// OutcomeFailure is a FAILED outcome's kind as stored (migration 0249),
	// nil for one recorded before it was: the notice's words
	// (outcomeReasonOf).
	OutcomeFailure *TurnFailureKind
	// OutcomeAt is when the outcome last changed, in microseconds since the
	// epoch (0: never): the key the chief's failed-turn × posts back, so it
	// dismisses only the failure it was drawn for.
	OutcomeAt int64
	// OutcomeDismissed: the owner dismissed the failure shown now (migration
	// 0222), so neither the notice, the badge nor the sidebar marker is drawn.
	// A newer failure clears it.
	OutcomeDismissed bool
	// ViewerOwns: the viewer is this agent's own person-owner (never true for
	// a team's agent). The chief's failed-turn × is drawn only then, since
	// only the owner can use it.
	ViewerOwns bool
	// Namespace is the agent's stored namespace, used only to spell the log command
	// in the failed-kickoff remedy.
	Namespace string
	// Model is the agent's configured model slug ("" = cluster default). Nothing
	// draws it from this view now (the retired Agents list's card did, as a
	// read-only line).
	Model string
	// NoteID is the source task this agent was dispatched from (nil = none).
	// Nothing draws it from this view now (the retired Agents list's card drew a
	// "Task #<id>" badge).
	NoteID *int64
	// CreatedAt is the agent's creation time. Nothing draws it from this view
	// now (the retired Agents list's card printed it as a relative "age").
	CreatedAt time.Time
	UpdatedAt time.Time
	// LastActiveAt is agents.LastActivity for this agent — the time the sidebar
	// and the switcher order by (list_order.go) — and it is what the sidebar
	// row's recency dot reads, so the order and the dot are one number. Composed
	// in internal/api's cardViewIndexed; a zero value (a minimal test view) falls
	// back to UpdatedAt.
	LastActiveAt time.Time
	// IsChief marks the fleet's chief agent; its ⋯ menu offers no Delete. It is
	// the answer of internal/api's ONE chief predicate (isChiefAmong), composed in
	// cardViewIndexed and never re-derived here — the server refuses the delete
	// regardless, so this only keeps the UI from offering what it would refuse.
	IsChief bool
	// DeleteProtected: its ⋯ menu offers no Delete, like the chief's, without it
	// being the chief — a declared officer's instance (internal/api's
	// deleteProtection). The server refuses the delete regardless.
	DeleteProtected bool
	// Officer is the declared officer this agent is an instance of — its
	// registry key (officers.Officer.Key, what NavOfficer.Key names) — or ""
	// for every other agent. 🔴 It is internal/api's ONE binding rule's answer
	// (officerOfRow: officerOf plus the instance being its officer's current
	// runtime's), composed in cardViewIndexed and never re-derived here: an
	// agent NAMED like an officer instance is not one. The sidebar draws such
	// an instance through its officer's row in the Officers section (navOfficers).
	Officer string
	// CanRotateCredentials: the viewer may rotate this agent's credentials —
	// its owner (a person's own agent) or a manager of the team that owns it —
	// and the deployment can (internal/api's canRotateCredentials). The ⋯ menu
	// then offers "Rotate credentials" (agentRotateConfirm), behind the
	// step-up the server requires; nobody else is offered it. The server
	// refuses anyone else regardless.
	CanRotateCredentials bool
	// PrimaryChief: this is THE chief the viewer is sent to — where `/` opens,
	// and the agent the sidebar pins first (navBefore). internal/api's
	// primaryChief decides it, for both; it is never re-derived here. At most
	// one entry of a list carries it; IsChief may be true on more than one.
	PrimaryChief bool
	// TeamOwner is the TEAM that owns the agent when it is not the viewer's
	// own (team sharing 4.4: a list read under row-level security holds the
	// viewer's teams' agents), 0 for the viewer's own; Team is that team's
	// name. Decided in internal/api's withAgentTeams (memberOnTeamAgent), never
	// here. The sidebar draws the row in that team's group — the one the team's
	// hosts' sessions are drawn in (MirrorCardView.Owner, listEntry.team) — and
	// the switcher and the palette label it with its team.
	TeamOwner int64
	Team      string
	// Pinned: the viewing user pinned this agent (internal/pins). The switcher
	// orders a pinned entry first (orderList) and its pin toggle reads it
	// (switcher_pin.go); a pinned entry is never in the Idle section. Composed in
	// cardViewIndexed.
	Pinned bool
	// Focus is what the agent is working on (internal/focus), nil for none.
	// Composed in cardViewIndexed; the palette finds the entry by its title
	// (switcherItems' Title).
	Focus *FocusView
	// PrevFocus is the agent's previous focus titles, newest first, its
	// current one left out (internal/api's withPreviousTitles); the palette
	// finds the entry by them after its current title (palette.go).
	PrevFocus []string
	// Tags is the VIEWER's own tags on the agent (internal/sessiontags; per
	// user and private), sorted, nil for none — internal/api's
	// withSessionTags. The palette and the dock's filter find the entry by
	// them (switcherItems' Words), and the session switcher's ⋯ menu edits them.
	Tags []string
	// Attention is the entry's attention count (cards_attention.go), drawn on
	// its sidebar row (navAttentionPill), nil for none. Composed in internal/api
	// from the attention queue's own read.
	Attention *CardAttention
	// AwaitingApproval: the agent is blocked on a permission prompt (or has a
	// request open on the approval queue) — internal/api's AwaitingApproval,
	// the same answer the polled "awaiting approval" badge shows. It is NOT an
	// attention item, so it is carried here: the waiting order and words read it
	// (waitTokens), and the agent page's status poll asks for a strip refresh
	// when it changes (agentStripBody, AgentsAwaitingEvent).
	AwaitingApproval bool
	// Work is what the agent's pod last reported it has running — subagents and
	// background shells — internal/api's AgentWork, already expired when stale.
	// It draws the agent page strip's work chip (workChip) and the sidebar row's
	// count (navWork), and the status poll carries it (StatusPollPath) so a
	// change or an expiry re-renders the strip. Zero: no chip.
	Work mirror.WindowWork
	// Idle: in the Idle section (idle_section.go's InIdleSection), composed by
	// MarkIdle; the sidebar draws it in its Idle group (navIdleGroup).
	Idle bool
	// StalledSince is when the agent's open stop opened, when it is a stall
	// the classifier judged and that was not pushed (internal/api
	// nav_stalled.go, stallMarkOnly); zero otherwise, or session state off.
	// The sidebar row draws its Stalled mark from it (navStalledMark).
	StalledSince time.Time
}

// lastActive is the entry's "active" time: LastActiveAt, or UpdatedAt when the
// view was built without one.
func (a AgentCardView) lastActive() time.Time {
	if a.LastActiveAt.IsZero() {
		return a.UpdatedAt
	}
	return a.LastActiveAt
}

// ComboOption is one option in a custom type-to-filter combobox. Value is the
// submitted value (carried by the hidden input); Label is the visible text the
// user filters against. For repos Value == Label; for notes they differ (Value
// is the note id, Label is the directory / body preview).
type ComboOption struct {
	Value string
	Label string
}

// PageHref is the link to the agent's page: AgentListHref on the agent's
// latest session, so a tap loads the page directly instead of the bare URL and
// its 303 (and is moved to the latest if it went stale). The sidebar's row, the
// switcher's pill and home's target (HomeHref) all use it.
func (a AgentCardView) PageHref() string { return AgentListHref(a.Name, a.SessionID) }

// kickoffOwedBadge is the "kickoff owed" badge: an agent whose stored first
// message was never delivered. It renders BESIDE the status dot and says nothing
// about the status itself.
//
// 🔴 IT CARRIES NO PART OF THE NOTE. The text is a FIXED label; the only thing
// this surface learns from the row is a boolean. The note is operator-authored
// instruction text and this repository is public, so putting it in markup would be
// the leak the gate exists for — see Agent.PendingNote's own comment and
// api.TestAnOwedKickoffIsReportedWithoutTheNotesText.
//
// ⚠ ITS CLASSES WERE CHOSEN TO MATCH AN EXISTING PILL'S, down to the spelling. Every Tailwind class in this package is emitted
// into the COMMITTED web/static/app.css, and `make css-check` rebuilds and refuses
// a stale copy — reusing an existing pill's classes means this badge adds zero
// bytes and the committed stylesheet needs no rebuild. A new colour here is not
// free; it is a stylesheet change.
//
// The data attribute is the handle a test parses, so a guard can ask "is THIS
// badge present" rather than grepping for a word any other element could spell.
func kickoffOwedBadge() g.Node {
	return Span(
		g.Attr("data-kickoff-owed", ""),
		g.Attr("title", "This agent's first message was never delivered — it has not been told what to do"),
		g.Attr("aria-label", "Kickoff owed: this agent's first message was never delivered"),
		glyphKnock(glyphWarning),
		Class("inline-flex items-center gap-1.5 rounded-full bg-st-warning-bg px-2.5 py-1 text-xs font-semibold text-st-warning-fg ring-1 ring-inset ring-st-warning-fg/40"),
		statusGlyph(glyphWarning, "h-3 w-3", false),
		g.Text("kickoff owed"),
	)
}

// KickoffRemedyResendSafe is the remedy under a failed kickoff whose record proves
// the task never reached the agent (agents.KickoffResendSafe).
const KickoffRemedyResendSafe = "Not retried automatically. The task never reached the agent, so " +
	"re-sending cannot pay for the task twice: open this agent's chat and send the task again."

// KickoffFailedRemedy is the remedy line under a failed kickoff. Nothing re-sends
// automatically: the deliverer stamps kicked_off before the paid turn so a turn is
// never run twice, and a turn that fails after the stamp is not retried (an
// operator decision).
//
// 🔴 IT TELLS THE OPERATOR TO CHECK BEFORE RE-SENDING UNLESS NOTHING WAS SENT. A
// shutdown, a timeout or a transport error after the request was written can leave
// the runtime still running the turn, and an empty reply can hide a turn the runtime
// retried and finished; re-sending then pays for the task twice. Only a connection
// that was never opened, or a runtime that refused the turn as not_ready for the
// whole delivery, proves otherwise (resendSafe).
//
// ⚠ ITS ONLY DYNAMIC PARTS ARE THE AGENT'S NAME AND NAMESPACE, which the agent's
// page and GET /api/agents already show. No part of the note or of kickoff_error is in it;
// api.TestAnOwedKickoffIsReportedWithoutTheNotesText scans the rendered remedy.
func KickoffFailedRemedy(resendSafe bool, namespace, name string) string {
	if resendSafe {
		return KickoffRemedyResendSafe
	}
	return "Not retried automatically, so it is never paid twice. The agent may still be " +
		"working on this turn. Before re-sending, check its logs (kubectl -n " + namespace +
		" logs deploy/" + name + " -c agent) or its chat transcript, and re-send through its " +
		"chat only if it is not working on the task."
}

// kickoffFailedBadge is the "kickoff failed" badge: the first turn was handed to a
// gateway and did not complete. It renders BESIDE the status dot, exactly like
// kickoffOwedBadge, and for the same reasons — additive, never a status value,
// never inside cardStatusIcon's polling span (TestTheKickoffBadgesAreNotInsideThePollingStatusSpan).
//
// 🔴 IT EXISTS BECAUSE THE OWED BADGE GOES AWAY ON THE STAMP. Before it, a turn
// that failed after the stamp turned "kickoff owed" off and left the agent reading
// healthy over an agent that was never told its task.
//
// The data attribute is the handle a test parses — see kickoffOwedBadge.
func kickoffFailedBadge() g.Node {
	return Span(
		g.Attr("data-kickoff-failed", ""),
		g.Attr("title", "This agent's first message was handed to its gateway and the turn did not complete"),
		g.Attr("aria-label", "Kickoff failed: this agent's first turn did not complete and is not retried automatically"),
		glyphKnock(glyphError),
		Class("inline-flex items-center gap-1.5 rounded-full bg-st-error-bg px-2.5 py-1 text-xs font-semibold text-st-error-fg ring-1 ring-inset ring-st-error-fg/40"),
		statusGlyph(glyphError, "h-3 w-3", false),
		g.Text("kickoff failed"),
	)
}

// kickoffAwaitingGrantNotice says why an owed first turn has not been sent: the
// agent's repository cannot be checked out until the owner approves its github
// connector request, and the turn is held (unsent, unstamped) until then —
// agents.DecideFirstTurn, for at most agents.CheckoutWaitTimeout. The approval is
// the owner's only move, so the line links straight to Connectors, where the
// request is.
//
// Its text is FIXED: no part of the note or of ccd's detail is in it.
func kickoffAwaitingGrantNotice() g.Node {
	// The wrapper's padding is the retired Agents list card body's, with classes
	// already in the committed stylesheet (see kickoffOwedBadge on why that matters).
	return Div(Class("px-4 pb-4"), P(
		g.Attr("data-kickoff-awaiting-grant", ""),
		Class("break-words rounded-lg bg-st-warning-bg px-3 py-2 text-xs text-st-warning-fg ring-1 ring-inset ring-st-warning-fg/40"),
		Span(Class("font-semibold"), g.Text("Waiting for your github approval: ")),
		g.Text("this agent's repository is checked out, and its first message sent, once you approve its "+
			"github connector request. "),
		A(Href("/connectors"), Class("font-semibold underline"), g.Text("Open Connectors")),
	))
}

// githubProblemDetail is the agent page's notice (agentNotices) for a GitHub App failure that
// keeps this agent from reaching its repository (AgentCardView.GitHubProblem).
// The same classes as kickoffFailureDetail, so it needs nothing new in the
// committed stylesheet.
func githubProblemDetail(msg string) g.Node {
	return P(
		g.Attr("data-github-problem", ""),
		Class("break-words rounded-lg bg-st-error-bg px-3 py-2 text-xs text-st-error-fg ring-1 ring-inset ring-st-error-fg/40"),
		Span(Class("font-semibold"), g.Text("GitHub: ")),
		g.Text(msg),
	)
}

// kickoffFailureDetail renders the recorded failure and the remedy, as a
// notice on the agent's page (agentNotices).
//
// 🔴 msg ARRIVES SCRUBBED. It is agents.KickoffFailureText, which removes any run
// of the pending note — a failed turn's error can quote the runtime's response
// body, and a runtime that echoes its request would otherwise publish the note.
// gomponents escapes it as text, so a body carrying markup renders inert.
func kickoffFailureDetail(msg, remedy string) g.Node {
	return P(
		g.Attr("data-kickoff-failure", ""),
		Class("break-words rounded-lg bg-st-error-bg px-3 py-2 text-xs text-st-error-fg ring-1 ring-inset ring-st-error-fg/40"),
		Span(Class("font-semibold"), g.Text("Kickoff failed: ")),
		g.Text(msg),
		g.Text(" "),
		Span(g.Attr("data-kickoff-remedy", ""), Class("font-semibold"), g.Text(remedy)),
	)
}

// statusIcon is the COMPACT status indicator on the agent page's strip: just the
// glyph (no text label box), with the status word carried as a title /
// aria-label tooltip.
func statusIcon(status string) g.Node {
	label := statusLabel(status)
	return Span(
		g.Attr("title", label),
		g.Attr("aria-label", "Status: "+label),
		g.Attr("role", "img"),
		Class("relative flex h-3 w-3 shrink-0"),
		statusGlyph(agentGlyphKind(status), "h-3 w-3", status == "provisioning"),
	)
}

// RenderStatusIcon writes the compact status icon (the colored dot, no label) for
// a status. It is the exported render entry for the live-status poll endpoint
// (GET /ui/agents/{id}/status), reusing statusIcon so the polled icon matches the
// first-paint icon in the agent-detail / operator header exactly.
//
// awaitingApproval adds the "awaiting approval" badge beside the dot: the agent's
// terminal is blocked on a permission prompt, or it has a request open on the
// operator's approval queue. 🔴 THE BADGE LIVES IN THIS POLLED RESPONSE ON
// PURPOSE — it is a live state, so the 10s poll is what both shows and clears it.
// It is the opposite of the owed-kickoff badge, which must sit OUTSIDE the
// polling span because this endpoint never rendered it.
func RenderStatusIcon(w io.Writer, status string, awaitingApproval bool) error {
	if !awaitingApproval {
		return statusIcon(status).Render(w)
	}
	return g.Group([]g.Node{statusIcon(status), AwaitingApprovalBadge()}).Render(w)
}

// AwaitingApprovalBadgeID is the data attribute the badge carries, so tests and
// scripts find it by STATE, not by its wording.
const AwaitingApprovalBadgeID = "awaiting-approval"

// AwaitingApprovalBadge is the small pill shown while an agent waits on a human
// to approve a tool call.
func AwaitingApprovalBadge() g.Node {
	return Span(
		g.Attr("data-badge", AwaitingApprovalBadgeID),
		g.Attr("title", "Blocked on a permission prompt: approve or deny it on your phone or in the agent's terminal"),
		Class("ml-1.5 inline-flex items-center gap-1.5 whitespace-nowrap rounded-full bg-st-warning-bg px-2.5 py-1 text-xs font-semibold text-st-warning-fg ring-1 ring-inset ring-st-warning-fg/40"),
		g.Text("awaiting approval"),
	)
}

// StatusPollPath is the agent page strip's status poll (agentStripBody): GET
// /ui/agents/{id}/status, with awaiting=1|0 saying whether the strip was drawn
// awaiting approval, and work=WorkPollToken saying which work chip it was
// drawn with.
func StatusPollPath(id int64, awaiting bool, work mirror.WindowWork) string {
	v := "0"
	if awaiting {
		v = "1"
	}
	return "/ui/agents/" + strconv.FormatInt(id, 10) + "/status?awaiting=" + v + "&work=" + WorkPollToken(work)
}

// WorkPollToken is a work chip's state as the status poll carries it:
// "<subagents>.<shells>", with a trailing "p" for a lower bound ("1+ shell");
// "0.0" for no chip. Two reports that draw the same chip have the same token.
func WorkPollToken(w mirror.WindowWork) string {
	t := strconv.Itoa(w.Subagents) + "." + strconv.Itoa(w.Shells)
	if w.ShellsAtLeast {
		t += "p"
	}
	return t
}

// AgentsAwaitingEvent is the HX-Trigger the status poll answers with when what
// an agent page's strip was drawn with is no longer true — its awaiting-approval
// state, or its work chip (a new report, or one that expired with no POST to
// announce it); the strip re-fetches on it (agentStripTrigger).
const AgentsAwaitingEvent = "agents:awaiting"

// StatusAsleep is the status an agent muster put to sleep is DRAWN with
// (internal/api shownStatus). Its stored status is "stopped".
const StatusAsleep = "asleep"

// statusLabel is the agent-facing word for a stored agent status.
func statusLabel(status string) string {
	switch status {
	case "running", "provisioning", "error", "stopped", StatusAsleep:
		return status
	default:
		return "pending"
	}
}

// comboOption renders one combobox <li> (data-value + data-label).
func comboOption(o ComboOption) g.Node {
	return Li(
		g.Attr("role", "option"),
		g.Attr("data-combobox-option", ""),
		g.Attr("data-value", o.Value),
		g.Attr("data-label", o.Label),
		Class("cursor-pointer truncate px-3 py-2 text-sm text-fg hover:bg-accent/15 hover:text-fg data-[active=true]:bg-accent/15 data-[active=true]:text-fg"),
		g.Text(o.Label),
	)
}

// seededComboOption is a combobox <li> marked as a SEEDED quick-pick
// (data-combobox-seed): in a remote combobox these are preserved at the top of
// the list across remote searches (the combobox JS filters them by query and
// dedupes them against remote results) instead of being wiped on each fetch.
func seededComboOption(o ComboOption) g.Node {
	return Li(
		g.Attr("role", "option"),
		g.Attr("data-combobox-option", ""),
		g.Attr("data-combobox-seed", ""),
		g.Attr("data-value", o.Value),
		g.Attr("data-label", o.Label),
		Class("cursor-pointer truncate px-3 py-2 text-sm text-fg hover:bg-accent/15 hover:text-fg data-[active=true]:bg-accent/15 data-[active=true]:text-fg"),
		g.Text(o.Label),
	)
}

// RepoView is the minimal repo shape the dispatch dialog's repository picker
// renders (decoupled from the GitHub API client type).
type RepoView struct {
	FullName string // owner/name
	Private  bool
	HTMLURL  string
}

// RenderRepoOptions writes the lazy-loaded repository combobox option list
// (swapped in over the skeleton).
func RenderRepoOptions(w io.Writer, repos []RepoView) error {
	return comboOptionList(repoOptions(repos)).Render(w)
}

func comboOptionList(opts []ComboOption) g.Node {
	if len(opts) == 0 {
		return Li(Class("px-3 py-2 text-sm text-muted"), g.Text("none"))
	}
	return g.Group(g.Map(opts, comboOption))
}

func repoOptions(repos []RepoView) []ComboOption {
	opts := make([]ComboOption, 0, len(repos))
	for _, r := range repos {
		opts = append(opts, ComboOption{Value: r.FullName, Label: r.FullName})
	}
	return opts
}

// The model picker's words (the jargon audit's F044): what the empty box
// says and what a screen reader calls it — never "quick-picks" or
// "filter/search".
const (
	ModelPickerPlaceholder = "Choose a model…"
	ModelPickerLabel       = "Choose a model"
)

// comboboxSkeleton is the subtly-animated placeholder shown in a lazy combobox
// list (and inside the dropdown) until the real options load.
func comboboxSkeleton() g.Node {
	bar := func(w string) g.Node {
		return Li(Class("px-3 py-2"), Div(Class("h-3 "+w+" animate-pulse motion-reduce:animate-none rounded bg-s3/60")))
	}
	return g.Group{bar("w-3/4"), bar("w-1/2"), bar("w-2/3")}
}

// CuratedModel is one option in the curated model dropdown.
type CuratedModel struct {
	Value string // submitted model slug; empty means "use the server default"
	Label string // visible option text
}

// curatedModels are the known-good models offered in the dispatch modal's common
// path. The first (empty value) is the default: posting an empty model lets the
// server's MUSTER_AGENT_MODEL win. The rest are named, vetted slugs. Power users
// can still reach ANY OpenRouter slug via the "search OpenRouter…" expander.
func curatedModels() []CuratedModel {
	out := []CuratedModel{
		{Value: "", Label: "default (" + defaultModelShortLabel() + ")"},
		{Value: "openrouter/anthropic/claude-haiku-4.5", Label: shortModelLabel("openrouter/anthropic/claude-haiku-4.5")},
		{Value: "openrouter/anthropic/claude-sonnet-4.6", Label: shortModelLabel("openrouter/anthropic/claude-sonnet-4.6")},
	}
	// Fold in the other known-good slugs the agents package already references
	// (deduped against the default), so this list tracks the dispatch suggestions.
	seen := map[string]bool{}
	for _, m := range out {
		seen[m.Value] = true
	}
	def := agents.DefaultModelOption()
	for _, m := range agents.ModelOptions {
		if m.Value == def || seen[m.Value] {
			continue
		}
		seen[m.Value] = true
		out = append(out, CuratedModel{Value: m.Value, Label: shortModelLabel(m.Value)})
	}
	return out
}

// defaultModelShortLabel is the short label for the server-default option.
func defaultModelShortLabel() string {
	if def := agents.DefaultModelOption(); def != "" {
		return shortModelLabel(def)
	}
	return "server default"
}

// shortModelLabel trims the leading "openrouter/" provider prefix from a slug for
// display, keeping the rest of the path intact
// (e.g. "openrouter/anthropic/claude-haiku-4.5" → "anthropic/claude-haiku-4.5").
// Slugs without the prefix (and non-model values like repo names) pass through.
func shortModelLabel(slug string) string {
	return strings.TrimPrefix(slug, "openrouter/")
}

// modelName is the AGENT-VIEW model display: just the model's own name — the
// last '/'-segment of an OpenRouter slug — e.g. "openrouter/deepseek/deepseek-v4-pro"
// → "deepseek-v4-pro". Empty in → empty out. Unlike shortModelLabel (which only
// strips the "openrouter/" provider prefix, keeping the vendor path) this drops
// everything before the final segment. Used ONLY for the agent-detail model
// control's visible label; the hidden input still submits the full slug.
func modelName(slug string) string {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return ""
	}
	if i := strings.LastIndex(slug, "/"); i >= 0 {
		return slug[i+1:]
	}
	return slug
}

// modelField is the LLM model selector: ONE consolidated searchable combobox
// (the 0.8.0 component). It shows the curated quick-picks as initial options,
// filters them as you type, AND searches any OpenRouter slug live (proxied via
// /api/openrouter/models). The visible input IS the submitted `model` field
// (id="model-input"); an empty value means "use the cluster default".
func modelField() g.Node { return modelFieldFor("", "") }

// modelFieldWithDisplay is modelFieldFor with an explicit visible-label override.
// When display is non-empty it is shown in the visible input verbatim (the hidden
// input still submits the FULL `selected` slug); when empty the default display
// (shortModelLabel / cluster-default label) is used. The agent-detail control
// passes modelName(selected) so the visible label is just the model name while
// switching still posts the full slug.
func modelFieldWithDisplay(selected, note, display string) g.Node {
	return modelFieldForDisplay(selected, note, display)
}

// modelFieldFor renders the consolidated searchable model combobox, pre-seeded
// with `selected` (an OpenRouter slug; "" = the cluster default). Used by both
// the dispatch modal (selected="") and the agent-detail change control
// (selected=agent.Model) so the control reflects the agent's current model.
//
// It reuses the existing custom combobox component (data-combobox +
// data-combobox-input + data-combobox-list + data-combobox-remote) in
// hidden-value mode (data-combobox-hidden). The list is pre-seeded with the
// curated quick-picks as inline <li data-combobox-option> entries so they show
// without a remote round-trip; typing filters those AND fetches matching
// OpenRouter slugs from the proxy. A hidden input named `model` carries the
// submitted FULL slug; the visible input (id="model-input") shows the trimmed
// display label only. On pick, the combobox JS writes the option's data-value
// (full slug) into the hidden field and its data-label (trimmed) into the visible
// input. The hidden field is pre-filled with `selected` (the current slug) so an
// unchanged submit re-posts it; empty when nothing is selected (server default
// wins).
func modelFieldFor(selected, note string) g.Node {
	return modelFieldForDisplay(selected, note, "")
}

// modelFieldForDisplay is modelFieldFor with an optional visible-label override
// (displayOverride). Empty override → the default display (shortModelLabel of the
// selected slug, or the cluster-default label when unset). The hidden `model`
// input always carries the FULL `selected` slug regardless of the visible label.
func modelFieldForDisplay(selected, note, displayOverride string) g.Node {
	listID := "combobox-list-model"
	curated := curatedModels()

	// Seed the list with the curated quick-picks. The first entry (empty value)
	// is the cluster default; render it with the ◉ marker and a clear label so an
	// empty submit obviously means "default". The combobox is in hidden-value mode
	// (data-combobox-hidden), so each option's data-value is the FULL slug written
	// into the hidden `model` field on pick, while its data-label is the trimmed
	// display shown in the visible input. The empty default writes an empty value.
	seeded := make([]g.Node, 0, len(curated))
	for i, m := range curated {
		label := m.Label
		if i == 0 {
			label = "◉ " + label
		}
		seeded = append(seeded, seededComboOption(ComboOption{Value: m.Value, Label: label}))
	}

	// The visible input shows the CURRENT model rather than a bare placeholder:
	// the trimmed slug, or — when nothing is set — the effective cluster-default
	// model's short label (just the name, no "default (…)" wrapper). The hidden
	// field still carries the real submit value ("" = default), so display is
	// purely cosmetic; the dropdown's ◉ option is where "reset to default" lives.
	// An explicit override (agent-view name-only label) wins; otherwise the
	// default display: the trimmed slug, or the cluster-default label when unset.
	display := displayOverride
	if display == "" {
		display = shortModelLabel(selected)
		if display == "" {
			display = defaultModelShortLabel()
		}
	}

	// A passive (non-option) sticky note pinned to the top of the dropdown — used
	// for the agent-detail "selecting a model restarts the agent" warning. Empty
	// in the dispatch modal (creating a new agent restarts nothing). It carries no
	// data-combobox-option, so the filter/keyboard nav ignores it.
	var noteNode g.Node = g.Text("")
	if note != "" {
		noteNode = Li(
			g.Attr("aria-hidden", "true"),
			Class("sticky top-0 z-10 border-b border-line bg-s1 px-3 py-1.5 text-[11px] text-st-warning-fg"),
			g.Text("↳ "+note),
		)
	}

	return Div(
		g.Attr("data-combobox", ""),
		g.Attr("data-combobox-remote", "/api/openrouter/models"),
		Class("relative"),
		// Hidden field carries the SUBMITTED full slug ("" = cluster default). The
		// visible input below only drives display/search and does not submit.
		Input(Type("hidden"), Name("model"), g.Attr("data-combobox-hidden", ""), Value(selected)),
		Input(
			Type("text"),
			ID("model-input"),
			g.Attr("data-combobox-input", ""),
			g.Attr("role", "combobox"),
			g.Attr("aria-expanded", "false"),
			g.Attr("aria-controls", listID),
			g.Attr("aria-label", ModelPickerLabel),
			g.Attr("autocomplete", "off"),
			// Pre-filled with the TRIMMED display of the current slug so the user sees
			// a clean label; the hidden field holds the full slug that submits. Empty
			// when nothing is selected → the cluster default wins unless changed.
			Value(display),
			Placeholder(ModelPickerPlaceholder),
			Class("w-full rounded-lg border-0 bg-bg px-3 py-2.5 text-sm text-fg ring-1 ring-inset ring-edge placeholder:text-muted focus:outline-none focus:ring-2 focus:ring-focus"),
		),
		Ul(
			ID(listID),
			g.Attr("data-combobox-list", ""),
			g.Attr("role", "listbox"),
			// Pre-seeded curated quick-picks; typing filters these and also fetches
			// matching OpenRouter slugs from the remote proxy.
			Class("hidden absolute z-10 mt-1 max-h-56 w-full overflow-auto rounded-lg bg-s1 py-1 shadow-2xl ring-1 ring-line"),
			noteNode,
			g.Group(seeded),
		),
	)
}

// lazyComboboxPreselect is a type-to-filter combobox whose option list
// lazy-loads from optionsURL (hx-trigger load) into an animated skeleton — so
// the modal renders instantly and never blocks on the GitHub API / DB. A hidden
// input (hiddenName) carries the submitted value (full name for repos, note id
// for tasks). When recentsKey is non-empty, recently-picked values float to the
// top (localStorage, wired in appScript). Behaviour is delegated in appScript
// via data-combobox*.
//
// It takes an optional pre-selected value. When presetValue is non-empty the
// hidden input is pre-filled with presetValue and the visible input shows
// presetLabel — these are SIBLINGS of the lazy <ul>, so they
// survive the options swap and an unchanged submit re-posts the selection. A
// SEEDED quick-pick option (data-combobox-seed) for the same value is also rendered
// at the top of the list so the pick is visible immediately on open (the lazy
// hx-get later swaps the <ul> with the real task list, which includes this task as
// a normal option). When presetValue is empty it renders the plain combobox
// (the task-less path stays byte-for-byte unchanged).
func lazyComboboxPreselect(fieldName, label, placeholder, hiddenName, optionsURL, recentsKey, presetValue, presetLabel string) g.Node {
	return lazyComboboxFollowing(fieldName, label, placeholder, hiddenName, optionsURL, recentsKey, presetValue, presetLabel, "")
}

// lazyComboboxFollowing is lazyComboboxPreselect whose options are fetched
// with the value of the control follow (a CSS selector, "" for none) and
// fetched again when it changes: the new-task form's repository picker
// follows its Owner select, so the list is the chosen owner's
// (/ui/agents/repos?owner=). "" renders exactly lazyComboboxPreselect.
func lazyComboboxFollowing(fieldName, label, placeholder, hiddenName, optionsURL, recentsKey, presetValue, presetLabel, follow string) g.Node {
	listID := "combobox-list-" + fieldName
	wrapAttrs := []g.Node{g.Attr("data-combobox", ""), Class("relative")}
	if recentsKey != "" {
		wrapAttrs = append(wrapAttrs, g.Attr("data-combobox-recents", recentsKey))
	}

	hiddenAttrs := []g.Node{Type("hidden"), Name(hiddenName), g.Attr("data-combobox-hidden", "")}
	inputAttrs := []g.Node{
		Type("text"),
		g.Attr("data-combobox-input", ""),
		g.Attr("role", "combobox"),
		g.Attr("aria-expanded", "false"),
		g.Attr("aria-controls", listID),
		g.Attr("aria-label", label),
		g.Attr("autocomplete", "off"),
		Placeholder(placeholder),
		Class("w-full rounded-lg border-0 bg-bg px-3 py-2 text-sm text-fg ring-1 ring-inset ring-edge placeholder:text-muted focus:outline-none focus:ring-2 focus:ring-focus"),
	}
	// The seeded preselect option lives at the TOP of the list (before the
	// skeleton). The lazy load (hx-get) swaps the list's innerHTML, but
	// the option renderers draw only non-seed options and the combobox JS dedupes
	// against seeds — so the seed survives and the hidden value stays valid.
	var seed g.Node = g.Text("")
	if presetValue != "" {
		hiddenAttrs = append(hiddenAttrs, Value(presetValue))
		inputAttrs = append(inputAttrs, Value(presetLabel))
		seed = seededComboOption(ComboOption{Value: presetValue, Label: presetLabel})
	}

	wrapAttrs = append(wrapAttrs,
		Input(hiddenAttrs...),
		Input(inputAttrs...),
		Ul(
			ID(listID),
			g.Attr("data-combobox-list", ""),
			g.Attr("role", "listbox"),
			// Lazy-load the options when the modal opens (load fires on swap-in);
			// the skeleton shows until they arrive.
			hx("hx-get", optionsURL),
			hx("hx-trigger", comboboxTrigger(follow)),
			g.If(follow != "", hx("hx-include", follow)),
			// Target THIS <ul> explicitly. htmx hx-target is inherited by
			// descendants, and this combobox lives inside a dispatch form whose
			// hx-target is the task's card (the task-scoped one) — without this,
			// the options would load into that card and the skeleton here would
			// never resolve.
			hx("hx-target", "this"),
			hx("hx-swap", "innerHTML"),
			Class("hidden absolute z-10 mt-1 max-h-56 w-full overflow-auto rounded-lg bg-s1 py-1 shadow-2xl ring-1 ring-line"),
			seed,
			comboboxSkeleton(),
		),
	)
	return Div(wrapAttrs...)
}

// comboboxTrigger is a lazy combobox's hx-trigger: on load, and again when
// the control it follows changes.
func comboboxTrigger(follow string) string {
	if follow == "" {
		return "load"
	}
	return "load, change from:" + follow
}

func displayOr(a, b string) string {
	if strings.TrimSpace(a) == "" {
		return b
	}
	return a
}
