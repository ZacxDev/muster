package mirror

import "github.com/ZacxDev/muster/internal/cctranscript"

// THE CALLS STILL RUNNING (tunnel v2), for a runtime whose transcript cannot say
// which finished call an earlier row was (Codex: codexhost.Follower.Running).
// Drawn as rows they could never be settled in place, so they are a list of
// their own, under the conversation, redrawn whole.
//
// One shape on the wire, host → muster: an events message with RunningList set
// carries Running, the WHOLE list (empty is a list too), sent when it changed
// and whenever a view starts or resumes.
//
// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like QueuedList: an older
// muster ignores the fields; an older host sends none.

// MaxRunning bounds the list: the newest are kept.
const MaxRunning = 20

// NormalizeRunning is in as the wire carries it, applied by both halves: each
// call's id, name and one-line target alone, never its whole input.
func NormalizeRunning(in []cctranscript.Event) []cctranscript.Event {
	if n := len(in) - MaxRunning; n > 0 {
		in = in[n:]
	}
	var out []cctranscript.Event
	for _, ev := range in {
		if ev.Kind != cctranscript.KindToolCall || ev.Tool == "" {
			continue
		}
		out = append(out, cctranscript.Event{Kind: cctranscript.KindToolCall, ToolID: cctranscript.Cap(ev.ToolID, MaxPendingSummary),
			Tool: OneLine(ev.Tool, MaxPendingTool), Target: OneLine(ev.Target, cctranscript.MaxTarget)})
	}
	return out
}
