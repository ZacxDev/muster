package ui

import (
	"strconv"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// A SLEEPING AGENT ON ITS PAGE (internal/api agent_sleep.go, agent_wake.go):
// the word beside its dot, and one line above the transcript saying what wakes
// it, with the button that does. Every class here is one the committed
// stylesheet already holds.

// The words.
const (
	AgentAsleepText = "Asleep. Wakes when you message it."
	AgentWakingText = "Waking up. It gets your messages as soon as it is ready."
	AgentWakeLabel  = "Wake"
)

// AgentWakePath is where the Wake button posts: POST /agents/{id}/wake.
func AgentWakePath(id int64) string { return "/agents/" + strconv.FormatInt(id, 10) + "/wake" }

// sleepBadge is the strip's word for an agent that sleeps or is waking.
func sleepBadge(a AgentCardView) g.Node {
	word := ""
	switch {
	case a.Waking:
		word = "Waking up"
	case a.Status == StatusAsleep:
		word = "Asleep"
	default:
		return nil
	}
	return Span(
		g.Attr("data-agent-sleep", ""),
		Class("inline-flex items-center gap-1.5 rounded-full bg-s2 px-2.5 py-1 text-xs font-medium text-fg2 ring-1 ring-inset ring-line"),
		g.Text(word),
	)
}

// sleepNotice is the line above the transcript, with Wake while nothing has
// asked for the agent yet. A plain form: it works without script.
func sleepNotice(a AgentCardView) g.Node {
	const box = "flex items-center gap-2 rounded-lg bg-s2 px-3 py-2 text-sm text-fg2 ring-1 ring-inset ring-line"
	switch {
	case a.Waking:
		return Div(g.Attr("data-agent-sleep-notice", "waking"), Class(box),
			P(Class("min-w-0 flex-1 break-words"), g.Text(AgentWakingText)))
	case a.Status != StatusAsleep:
		return nil
	}
	return Div(g.Attr("data-agent-sleep-notice", "asleep"), Class(box),
		P(Class("min-w-0 flex-1 break-words"), g.Text(AgentAsleepText)),
		Form(
			Method("post"),
			Action(AgentWakePath(a.ID)),
			hx("hx-boost", "false"),
			Class("shrink-0"),
			Button(
				Type("submit"),
				g.Attr("data-agent-wake", ""),
				Class(AsksSecondaryButtonClass),
				g.Text(AgentWakeLabel),
			),
		),
	)
}

// WaitingStart is one start of an agent that waits for a free slot.
type WaitingStart struct {
	ID   int64
	What string
}

// The words.
const (
	WaitingStartsText   = "Waiting for one of your agents to finish"
	WaitingStartsCancel = "Cancel"
)

// WaitingStartCancelPath is where Cancel posts.
func WaitingStartCancelPath(id int64) string {
	return "/agents/waiting-starts/" + strconv.FormatInt(id, 10) + "/cancel"
}

// WaitingStarts lists what waits for a slot, each with Cancel, which lands back
// on back ("" for the asks page). Nothing for none.
func WaitingStarts(list []WaitingStart, back string) g.Node {
	if len(list) == 0 {
		return nil
	}
	return Div(g.Attr("data-waiting-starts", ""), Class("flex min-w-0 flex-col gap-2 rounded-lg bg-s2 px-3 py-2 text-sm text-fg2 ring-1 ring-inset ring-line"),
		P(Class("font-semibold text-fg"), g.Text(WaitingStartsText)),
		g.Group(g.Map(list, func(w WaitingStart) g.Node {
			return Div(g.Attr("data-waiting-start", strconv.FormatInt(w.ID, 10)), Class("flex items-center gap-2"),
				P(Class("min-w-0 flex-1 break-words"), g.Text(w.What)),
				Form(Method("post"), Action(WaitingStartCancelPath(w.ID)), hx("hx-boost", "false"), Class("shrink-0"),
					Input(Type("hidden"), Name("return"), Value(back)),
					Button(Type("submit"), g.Attr("data-waiting-start-cancel", ""), Class(AsksSecondaryButtonClass), g.Text(WaitingStartsCancel)),
				),
			)
		})),
	)
}
