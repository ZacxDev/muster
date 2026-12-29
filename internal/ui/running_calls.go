package ui

import (
	"slices"
	"strconv"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/mirror"
)

// THE CALLS STILL RUNNING (internal/mirror/running.go): what a Codex session is
// doing this moment, listed under the conversation until each is answered. What
// a finished one did is drawn in the conversation, from the records it wrote.
//
// 🔴 ONE REGION, REDRAWN WHOLE, OUTSIDE THE CONVERSATION, as the messages Claude
// Code has queued are (cc_queued.go), and emptied with them when the view ends.

// runningID is the region's element id.
const runningID = "mv-running"

// RunningCalls is the region with list in it, hidden and empty for none.
func RunningCalls(list []cctranscript.Event) g.Node {
	if len(list) == 0 {
		return Div(ID(runningID), g.Attr("data-running", "0"), g.Attr("hidden", ""))
	}
	items := make([]g.Node, 0, len(list))
	for _, ev := range list {
		text := ev.Tool
		if ev.Target != "" {
			text += ": " + ev.Target
		}
		items = append(items, Li(g.Attr("data-running-item", ""), Class("min-w-0 truncate"), g.Text(text)))
	}
	return Section(
		ID(runningID),
		g.Attr("data-running", strconv.Itoa(len(list))),
		g.Attr("aria-label", "Running now"),
		Class("shrink-0 border-t border-line px-3"),
		P(Class("text-[11px] text-muted"), g.Text("Running now")),
		Ul(Class("flex flex-col gap-1.5 pb-2 text-xs text-fg2 "+queuedRowsBound), g.Group(items)),
	)
}

// RunningOps is the host's list (mirror.Msg.Running) as the page's DOM
// operation, when it differs from the one this socket drew last, and always the
// first time.
func (t *MirrorTranscript) RunningOps(list []cctranscript.Event) []MirrorOp {
	list = mirror.NormalizeRunning(list)
	if t.runningDrawn && slices.Equal(runningKeys(t.running), runningKeys(list)) {
		return nil
	}
	t.running, t.runningDrawn = list, true
	return []MirrorOp{{Op: "patch", ID: runningID, HTML: render(RunningCalls(list))}}
}

func runningKeys(list []cctranscript.Event) []string {
	out := make([]string, 0, len(list))
	for _, ev := range list {
		out = append(out, ev.ToolID+"\x00"+ev.Tool+"\x00"+ev.Target)
	}
	return out
}
