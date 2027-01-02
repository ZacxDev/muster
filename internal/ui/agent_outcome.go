package ui

import (
	"strconv"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// AN AGENT'S OUTCOME, ON ITS PAGE AND ITS ROW (internal/agentoutcome;
// internal/api agent_outcome.go). A started agent that FAILED or went STUCK says
// so in three places, each carrying data-agent-outcome="<outcome>" so a test —
// or a reader — can find it:
//
//   - a badge on the agent page's strip, beside the status dot (outcomeBadge);
//   - a notice above the transcript with the reason and what to do (outcomeNotice);
//   - a marker on the sidebar row (navOutcome).
//
// A running or done agent draws nothing here: the status dot and the transcript
// already say it. A failed FIRST turn keeps its own "kickoff failed" badge and
// notice (they carry the resend remedy), so the failed badge is not drawn twice.
//
// ⚠ EVERY CLASS HERE IS ONE THE COMMITTED STYLESHEET ALREADY HOLDS (the kickoff
// and awaiting-grant notices' own), so these views add nothing for css-check to
// rebuild.

// outcomeFailed and outcomeStuck are the two outcomes the views draw
// (agentoutcome.Failed / Stuck; ui does not import that package).
const (
	outcomeFailed = "failed"
	outcomeStuck  = "stuck"
)

// outcomeShown: the outcome is drawn — stuck, or failed (not a first turn's,
// which has its own notice) and not dismissed by the owner (OutcomeDismissed).
func outcomeShown(a AgentCardView) bool {
	return a.Outcome == outcomeStuck || a.Outcome == outcomeFailed && !a.KickoffFailed && !a.OutcomeDismissed
}

// outcomeReasonOf is a's outcome reason as it is drawn: a failure's in words
// from its stored kind (outcomeReasonWords), a stuck agent's as written.
func outcomeReasonOf(a AgentCardView) string {
	if a.Outcome != outcomeFailed {
		return a.OutcomeReason
	}
	return outcomeReasonWords(a.OutcomeReason, a.OutcomeFailure)
}

// outcomeBadge is the strip's badge for a failed or stuck agent.
func outcomeBadge(a AgentCardView) g.Node {
	if !outcomeShown(a) {
		return nil
	}
	tone := "bg-st-error-bg text-st-error-fg ring-st-error-fg/40"
	glyph := glyphError
	if a.Outcome == outcomeStuck {
		tone = "bg-st-warning-bg text-st-warning-fg ring-st-warning-fg/40"
	}
	title := "This agent " + outcomeVerb(a.Outcome)
	if a.OutcomeReason != "" {
		title += ": " + outcomeReasonOf(a)
	}
	return Span(
		g.Attr("data-agent-outcome", a.Outcome),
		g.Attr("title", title),
		g.Attr("aria-label", title),
		Class("inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-semibold ring-1 ring-inset "+tone),
		statusGlyph(glyph, "h-3 w-3", false),
		g.Text(a.Outcome),
	)
}

func outcomeVerb(outcome string) string {
	if outcome == outcomeStuck {
		return "looks stuck"
	}
	return "failed"
}

// OutcomeDismissLabel is the chief's failed-turn notice's × (its accessible
// name and title).
const OutcomeDismissLabel = "Dismiss this notice"

// ChiefFailedMove is what the chief's failed-turn notice says to do: nothing
// but wait — a chief is never stopped by a failed turn, and its next turn that
// answers clears the notice (internal/api agent_outcome_dismiss.go).
const ChiefFailedMove = " Your chief is still on: this notice clears by itself when a later turn of its answers."

// AgentOutcomeDismissPath is where the chief's failed-turn × posts:
// POST /agents/{id}/outcome/dismiss.
func AgentOutcomeDismissPath(id int64) string {
	return "/agents/" + strconv.FormatInt(id, 10) + "/outcome/dismiss"
}

// outcomeNotice is the notice above the transcript: the reason, and the move.
//
// The CHIEF's failed-turn notice also carries a × (outcomeDismiss): a chief's
// failure is often transient (a provider's rate limit), and the owner can put
// it away before the chief's recovery clears it.
func outcomeNotice(a AgentCardView) g.Node {
	if !outcomeShown(a) {
		return nil
	}
	head, move := "Failed: ", " Fix the cause (its model, its repository), then Start it again from ⋯ — or ask your chief to start a new one."
	tone := "bg-st-error-bg text-st-error-fg ring-st-error-fg/40"
	if a.Outcome == outcomeStuck {
		head, move = "Stuck: ", " It has shown no activity muster can see. Send it a message, or Stop and Start it from ⋯."
		tone = "bg-st-warning-bg text-st-warning-fg ring-st-warning-fg/40"
	}
	if a.IsChief && a.Outcome == outcomeFailed {
		move = ChiefFailedMove
	}
	// The × only for the chief's own person-owner: nobody else can use it (a
	// team's chief has none), so it is not drawn for them.
	dismissible := a.IsChief && a.ViewerOwns && a.Outcome == outcomeFailed && a.OutcomeAt > 0
	// A failure the runtime typed is said in words (turn_failure_words.go),
	// never as its wire text.
	reason := outcomeReasonOf(a)
	if reason == "" {
		reason = "no reason was recorded."
	}
	text := g.Group{
		Span(Class("font-semibold"), g.Text(head)),
		Span(g.Attr("data-agent-outcome-reason", ""), g.Text(reason)),
		g.Text(move),
	}
	if !dismissible {
		return P(
			g.Attr("data-agent-outcome-notice", a.Outcome),
			Class("break-words rounded-lg px-3 py-2 text-xs ring-1 ring-inset "+tone),
			text,
		)
	}
	return Div(
		g.Attr("data-agent-outcome-notice", a.Outcome),
		Class("flex items-start gap-1 rounded-lg py-0.5 pl-3 pr-0.5 text-xs ring-1 ring-inset "+tone),
		P(Class("min-w-0 flex-1 break-words py-1.5"), text),
		outcomeDismiss(a),
	)
}

// outcomeDismiss is the chief's failed-turn ×: a real form posting the
// failure's key (OutcomeAt), so it works without script and dismisses only
// the failure it was drawn for; hx-boost off, so it is a plain navigation (the
// route answers with a 303 back to the page).
func outcomeDismiss(a AgentCardView) g.Node {
	return Form(
		Method("post"),
		Action(AgentOutcomeDismissPath(a.ID)),
		hx("hx-boost", "false"),
		Class("shrink-0"),
		Input(Type("hidden"), Name("at"), Value(strconv.FormatInt(a.OutcomeAt, 10))),
		Button(
			Type("submit"),
			g.Attr("data-agent-outcome-dismiss", ""),
			g.Attr("aria-label", OutcomeDismissLabel),
			g.Attr("title", OutcomeDismissLabel),
			Class("press inline-flex h-11 min-w-[44px] items-center justify-center rounded-md text-base font-semibold focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
			Span(g.Attr("aria-hidden", "true"), g.Text("×")),
		),
	)
}

// navOutcome is the sidebar row's marker for a failed or stuck agent: the word,
// muted like "offline", the reason its tooltip.
func navOutcome(a *AgentCardView) g.Node {
	if a == nil || a.Outcome != outcomeStuck && a.Outcome != outcomeFailed || a.OutcomeDismissed {
		return nil
	}
	title := "This agent " + outcomeVerb(a.Outcome)
	if a.OutcomeReason != "" {
		title += ": " + outcomeReasonOf(*a)
	}
	return Span(
		g.Attr("data-nav-outcome", a.Outcome),
		g.Attr("title", title),
		Class("shrink-0 text-[11px] font-normal text-muted"),
		g.Text(a.Outcome),
	)
}
