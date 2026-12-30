package ui

import (
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// ChiefSentView is where the chief last sent a task (internal/api
// taskChiefSent): the session, why it was picked and what came of it, in plain
// words.
type ChiefSentView struct {
	Session string
	// Href opens the session, "" when no open window shows it now.
	Href string
	// Why is the chief's reason, "" when the task itself named the session.
	Why     string
	Outcome string
	At      time.Time
}

// chiefSentSection is the task page's "Your chief sent this to <session>".
//
// 🔴 THE SESSION'S NAME, THE REASON AND THE OUTCOME ARE TEXT (a window title,
// the chief's words, a session's words): g.Text, never markup.
func chiefSentSection(v *ChiefSentView) g.Node {
	if v == nil {
		return g.Text("")
	}
	name := g.Node(Span(Class("font-semibold text-fg"), g.Text(v.Session)))
	if v.Href != "" {
		name = A(Href(v.Href), hx("hx-boost", "false"), Class("font-semibold text-fg underline"), g.Text(v.Session))
	}
	return Div(
		g.Attr("data-task-chief-sent", ""),
		Class("flex flex-col gap-1 border-t border-line pt-3 text-xs text-muted"),
		Div(Class("flex items-center gap-2"),
			Span(Class("min-w-0 flex-1 break-words"), g.Text("Your chief sent this to "), name),
			cardTime(v.At),
		),
		g.If(v.Why != "", Div(Class("break-words"), g.Text("Why: "+v.Why))),
		Div(Class("break-words"), g.Text(v.Outcome)),
	)
}
