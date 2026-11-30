package ui

import (
	"github.com/ZacxDev/muster/internal/sessionname"

	"encoding/json"
	"io"
	"net/url"
	"strconv"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// AN AGENT'S OWN PAGE CARRIES WHAT ITS CARD ON THE AGENTS LIST USED TO.
//
// The Agents list page is retired (operator decision: the sidebar and the
// session switcher's bar are how a person moves between agents), so what only
// its cards offered moved onto the agent's page (AgentDetailPage), built from
// the SAME card view (AgentCardView, internal/api's cardViewIndexed — the one
// composer), so the page and what the sidebar knows cannot disagree:
//
//   - the live status (the polled icon, with its "awaiting approval" badge),
//     the "kickoff owed" / "kickoff failed" badges and the work chip, at the
//     start of the header's second row (agentStrip);
//   - Rename, Start / Stop and Delete, in a ⋯ menu beside the strip
//     (agentActionsMenu) — 🔴 THE SECOND ROW, NOT THE FIRST: the first row is
//     the title's, and one more 44px button there would take its room (the
//     operator's rule e2e/tests/title-room.spec.ts pins: the title keeps 150px
//     on a 393px phone). ⚠ EXCEPT ON A CLAUDE-CODE AGENT'S PAGE, which has no second row:
//     its ⋯ ends its one header row and holds the status row's account,
//     failover and Terminal too (agent_header_folded.go);
//   - the kickoff failure and its remedy, the "waiting for your github
//     approval" notice and a GitHub problem, as notices above the transcript
//     (agentNotices), where a long sentence has room.
//
// LIVE. The status icon polls (GET /ui/agents/{id}/status, every 10s), and
// when what the page was drawn with is no longer true the poll raises
// AgentsAwaitingEvent; that, a local lifecycle action's agents:changed and the
// agent.changed stream event each re-fetch the strip (AgentHeaderPath), whose
// answer also carries the notices out of band. The ⋯ menu is NOT refreshed:
// it is drawn once, and its one item that depends on the status (Start or
// Stop) follows the strip's data-agent-status by a stylesheet rule
// (agentLifecycleItems) — so an open menu, with an armed "Confirm delete", is
// never replaced under the reader.

// The elements the agent page's actions live in.
const (
	AgentStripID   = "agent-strip"
	AgentMenuSlot  = "agent-menu-slot"
	AgentNoticesID = "agent-notices"
	AgentMenuID    = "agent-actions"
	AgentRenameID  = "agent-rename"
)

// AgentHeaderPath is the strip's refresh: GET /ui/agents/{id}/header.
func AgentHeaderPath(id int64) string { return "/ui/agents/" + strconv.FormatInt(id, 10) + "/header" }

// agentStripTrigger is the strip's hx-trigger for the agent named name: a
// local lifecycle action, the status poll's "what you drew is stale", and the
// agent stream event — for THIS agent only (the event's id is the agent's
// name, as the chat log's trigger reads it). Not another agent's change, and
// not the empty-id broadcast a mirrored host's churn sends: nothing on the
// strip is mirror state, and each refresh reads the agent, the provisioner's
// instances and the agent list.
func agentStripTrigger(name string) string {
	quoted, _ := json.Marshal(name) // a string always marshals
	return "agents:changed from:body, " + AgentsAwaitingEvent + " from:body, " +
		"sse:agent.changed[JSON.parse(detail.data).id===" + string(quoted) + "] from:body delay:50ms"
}

// agentStrip is the header's live status: its element, refreshing itself.
func agentStrip(a AgentCardView) g.Node {
	return Span(
		ID(AgentStripID),
		hx("hx-get", AgentHeaderPath(a.ID)),
		hx("hx-trigger", agentStripTrigger(a.Name)),
		hx("hx-target", "this"),
		hx("hx-swap", "innerHTML"),
		Class("inline-flex shrink-0 items-center gap-2"),
		agentStripBody(a),
	)
}

// agentStripBody is what the strip holds: the polled status icon and,
// BESIDE it — never inside its polling span, which swaps its own innerHTML —
// the kickoff badges and the work chip.
func agentStripBody(a AgentCardView) g.Node {
	return g.Group{
		Span(
			ID("agent-status"),
			g.Attr("data-agent-status", a.Status),
			// status=: the status it was drawn with, so a change the poll sees
			// re-fetches the strip — which redraws data-agent-status, the
			// attribute the ⋯ menu's Start/Stop follows (this span's own swap
			// replaces only its icon).
			hx("hx-get", StatusPollPath(a.ID, a.AwaitingApproval, a.Work)+"&status="+url.QueryEscape(a.Status)),
			hx("hx-trigger", "every 10s"),
			hx("hx-target", "this"),
			hx("hx-swap", "innerHTML"),
			Class("inline-flex items-center"),
			statusIcon(a.Status),
			g.If(a.AwaitingApproval, AwaitingApprovalBadge()),
		),
		g.If(a.KickoffOwed, kickoffOwedBadge()),
		g.If(a.KickoffFailed, kickoffFailedBadge()),
		outcomeBadge(a),
		workChip(a.Work),
	}
}

// agentActionsMenu is the ⋯ menu: Rename, the agent's lifecycle action
// (Start, or Stop while it runs) and — for an agent the server lets you delete
// (not the chief, not a declared officer's instance) — a two-step Delete.
//
// A native popover (top layer: no ancestor clips it), placed beside its
// trigger by floatingMenuScript; popover="auto" closes it on an outside tap
// and on Escape. `hidden [&:popover-open]:flex`, not `flex`: any author
// display utility beats the UA's rule that hides a closed popover.
func agentActionsMenu(a AgentCardView) g.Node { return agentActionsMenuWith(a, "start", nil) }

// agentActionsMenuWith is agentActionsMenu with extra items FIRST (a claude-code agent's
// page puts its status row's account, failover and Terminal there —
// foldedMenuItems) and the menu's alignment to its trigger: "start" (left edges,
// a trigger at its row's start) or "" (right edges, a trigger at its row's end).
func agentActionsMenuWith(a AgentCardView, align string, extra g.Node) g.Node {
	ids := strconv.FormatInt(a.ID, 10)
	lifecycle := agentLifecycleItems(ids)
	deletable := a.Deletable()
	width := "w-48"
	if extra != nil {
		width = "w-72 max-w-[calc(100vw-16px)]"
	}
	return g.Group{
		Button(
			Type("button"),
			ID(AgentMenuID+"-open"),
			g.Attr("aria-label", "Agent actions"),
			g.Attr("title", "Agent actions"),
			g.Attr("aria-haspopup", "menu"),
			// Kept in step with the menu by floatingMenuScript (it updates a
			// trigger that declares it).
			g.Attr("aria-expanded", "false"),
			g.Attr("aria-controls", AgentMenuID),
			g.Attr("popovertarget", AgentMenuID),
			Class("press inline-flex h-11 w-11 shrink-0 cursor-pointer items-center justify-center rounded-lg text-fg2 transition hover:bg-s2"),
			g.Raw(`<svg class="h-5 w-5" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true"><circle cx="4" cy="10" r="1.6"/><circle cx="10" cy="10" r="1.6"/><circle cx="16" cy="10" r="1.6"/></svg>`),
		),
		Div(
			ID(AgentMenuID),
			g.Attr("popover", "auto"),
			g.Attr("role", "menu"),
			g.Attr("data-floating-menu", ""),
			// Its trigger is at the start of the header's second row: the menu
			// opens under it, left edges aligned (floatingMenuScript). A claude-code agent's
			// is at its row's END: right edges aligned.
			g.If(align != "", g.Attr("data-menu-align", align)),
			Class("invisible hidden [&:popover-open]:flex m-0 "+width+" flex-col gap-1 rounded-xl border border-line bg-s1 p-1.5 text-fg shadow-2xl ring-1 ring-black/20"),
			// peer-empty:hidden: an extra that is only an empty slot (a gateway
			// chief's memory line, chiefMemorySlot) leaves no divider behind.
			g.If(extra != nil, g.Group{extra, Div(Class("my-0.5 border-t border-line peer-empty:hidden"))}),
			Button(
				Type("button"),
				g.Attr("role", "menuitem"),
				g.Attr("data-agent-action", "rename"),
				g.Attr("popovertarget", AgentRenameID),
				Class("press flex min-h-[44px] w-full items-center rounded-lg px-3 text-sm font-medium text-fg transition hover:bg-s2"),
				g.Text("Rename"),
			),
			lifecycle,
			g.If(a.CanRotateCredentials, agentRotateConfirm(ids)),
			g.If(deletable, Div(Class("my-0.5 border-t border-line"))),
			g.If(deletable, agentDeleteConfirm(ids)),
		),
	}
}

// Deletable is whether the ⋯ menu offers Delete: not for the chief, not for a
// declared officer's instance (the server refuses either regardless). ONE
// predicate: the menu draws by it, and internal/api's tests ask it of the card
// the page composes.
func (a AgentCardView) Deletable() bool { return !a.IsChief && !a.DeleteProtected }

// agentLifecycleItems is the menu's lifecycle action: BOTH Start and Stop are
// drawn, and the stylesheet shows the one the status calls for — Stop while
// the strip's #agent-status says running or provisioning, Start otherwise
// (web/css/input.css, data-lifecycle). The strip re-renders #agent-status on
// every refresh, so the item follows the status with no script and without
// the menu being redrawn. An action's answer (an empty 200 with
// agents:changed) re-fetches the strip.
func agentLifecycleItems(ids string) g.Node {
	return g.Group{
		// Start needs a fresh sign-in (internal/api agentStartGate): it asks
		// "Confirm it's you" first (StepUpFormScript's htmx path). Stop does not.
		agentActionItem("Start", "/agents/"+ids+"/start", "text-accent", "idle", g.Attr("data-step-up-form", "")),
		agentActionItem("Stop", "/agents/"+ids+"/stop", "text-fg", "live"),
	}
}

// agentActionItem is one lifecycle action (Start/Stop); when names the status
// it is shown for (agentLifecycleItems): "live" or "idle".
func agentActionItem(label, postURL, tone, when string, extra ...g.Node) g.Node {
	return Button(
		g.Group(extra),
		Type("button"),
		g.Attr("role", "menuitem"),
		g.Attr("data-agent-action", label),
		g.Attr("data-lifecycle", when),
		Class("press flex min-h-[44px] w-full items-center rounded-lg px-3 text-sm font-medium transition hover:bg-s2 disabled:opacity-60 "+tone),
		hx("hx-post", postURL),
		hx("hx-swap", "none"),
		hx("hx-disabled-elt", "this"),
		g.Text(label),
	)
}

// AgentRotateWhy is the "Confirm it's you" dialog's sentence on the agent page
// (StepUpView.Why), with the freshness window in it.
func AgentRotateWhy(window string) string {
	return "Rotating an agent's credentials needs a sign-in from the last " + window + "."
}

// agentRotateConfirm is "Rotate credentials", two steps like Delete: the
// summary reveals what it does and an explicit "Confirm rotate", a plain form
// POST to /agents/{id}/credentials/rotate marked data-step-up-form, so the
// page's StepUpFormScript asks "Confirm it's you" first on a stale sign-in
// (the server refuses a stale one regardless). The answer is a page saying the
// old token no longer works and the agent is being re-applied. No credential
// is ever drawn.
func agentRotateConfirm(ids string) g.Node {
	return Details(
		Class("group/rot"),
		Summary(
			g.Attr("data-agent-action", "rotate"),
			Class("press flex min-h-[44px] cursor-pointer list-none items-center rounded-lg px-3 text-sm font-medium text-fg transition hover:bg-s2 [&::-webkit-details-marker]:hidden"),
			g.Text("Rotate credentials"),
		),
		P(Class("px-3 py-1 text-xs text-fg2"),
			g.Text("Gives the agent a new token. The old one stops working at once, and a running agent is re-applied.")),
		Form(
			Method("POST"),
			Action("/agents/"+ids+"/credentials/rotate"),
			g.Attr("data-step-up-form", ""),
			Button(
				Type("submit"),
				g.Attr("data-agent-action", "confirm-rotate"),
				Class("press mt-1 flex min-h-[44px] w-full items-center justify-center rounded-lg bg-s2 px-3 text-sm font-semibold text-fg ring-1 ring-inset ring-line transition hover:bg-s2"),
				g.Text("Confirm rotate"),
			),
		),
	)
}

// agentDeleteConfirm is a native-confirm-free two-step delete: a "Delete"
// whose nested <details> reveals an explicit "Confirm delete". The answer
// sends the page home (HX-Redirect): the agent it showed is going.
func agentDeleteConfirm(ids string) g.Node {
	return Details(
		Class("group/del"),
		Summary(
			g.Attr("data-agent-action", "delete"),
			Class("press flex min-h-[44px] cursor-pointer list-none items-center rounded-lg px-3 text-sm font-medium text-muted transition hover:bg-s2 hover:text-st-error-fg [&::-webkit-details-marker]:hidden"),
			g.Text("Delete"),
		),
		Button(
			Type("button"),
			g.Attr("data-agent-action", "confirm-delete"),
			Class("press mt-1 flex min-h-[44px] w-full items-center justify-center rounded-lg bg-st-error-bg px-3 text-sm font-semibold text-st-error-fg ring-1 ring-inset ring-st-error-fg/40 transition hover:bg-st-error-bg"),
			hx("hx-delete", "/agents/"+ids),
			hx("hx-swap", "none"),
			hx("hx-disabled-elt", "this"),
			g.Text("Confirm delete"),
		),
	)
}

// agentRenamePopover is the rename form, in a popover the menu's Rename opens
// (renamePopover, the one rename dialog): a name input posting to
// POST /agents/{id}/name, whose answer renames the page in place (Renamed), so
// the header, the tab's title and the sidebar all read the new name. A name typed
// here is the agent's MANUAL name (agents.NameManual), which nothing automatic
// replaces; an empty one hands the agent back to its automatic name.
//
// It is prefilled with what the agent is called now: its display name as
// written when that is the person's own, else its resolved name when it is a
// human one (an auto or task name) — never the slug, which is its placeholder.
func agentRenamePopover(a AgentCardView) g.Node { return renamePopover(agentRenameFields(a)) }

// agentRenameFields is agentRenamePopover's content.
func agentRenameFields(a AgentCardView) renameDialog {
	ids := strconv.FormatInt(a.ID, 10)
	current := ""
	switch {
	case a.SessionName.Source == sessionname.SourceManual:
		current = a.DisplayName
	case a.SessionName.Human():
		current = a.SessionName.Text
	}
	return renameDialog{id: AgentRenameID, action: "/agents/" + ids + "/name", heading: "Rename agent",
		current: current, placeholder: a.Name, note: "slug: " + a.Name + " (fixed). Leave it empty to let muster name it."}
}

// agentNoticesBody is what the notices above the transcript hold: a failed
// kickoff with its remedy, a kickoff held for the owner's github approval, a
// GitHub App problem. Nothing for none.
func agentNoticesBody(a AgentCardView) g.Node {
	return g.Group{
		g.If(a.KickoffFailed, kickoffFailureDetail(a.KickoffFailure,
			KickoffFailedRemedy(a.KickoffResendSafe, a.Namespace, a.Name))),
		g.If(a.KickoffAwaitingGrant, kickoffAwaitingGrantNotice()),
		outcomeNotice(a),
		g.If(a.GitHubProblem != "", githubProblemDetail(a.GitHubProblem)),
	}
}

// agentNotices is the notices' element: empty, and taking no room, when there
// is nothing to say (empty:hidden).
func agentNotices(a AgentCardView) g.Node {
	return Div(ID(AgentNoticesID), Class("flex flex-col gap-2 empty:hidden"), agentNoticesBody(a))
}

// RenderAgentHeader writes the strip's refresh (GET AgentHeaderPath): the
// strip's body (its #agent-status carries the status the ⋯ menu's lifecycle
// item follows) and — out of band — the notices.
func RenderAgentHeader(w io.Writer, a AgentCardView) error {
	return g.Group{
		agentStripBody(a),
		Div(ID(AgentNoticesID), hx("hx-swap-oob", "innerHTML"), agentNoticesBody(a)),
	}.Render(w)
}
