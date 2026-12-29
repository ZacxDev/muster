package ui

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// TestTheRunningCallsAreRedrawnWhole: the region lists each running call as
// text, is patched only when the list changed (and always the first time, so a
// list an earlier socket drew is replaced), and is hidden once it is empty.
func TestTheRunningCallsAreRedrawnWhole(t *testing.T) {
	call := func(id, target string) cctranscript.Event {
		return cctranscript.Event{Kind: "tool_call", ToolID: id, Tool: "Command", Target: target}
	}
	var tr MirrorTranscript
	ops := tr.RunningOps(nil)
	if len(ops) != 1 || ops[0].Op != "patch" || ops[0].ID != "mv-running" || ops[0].HTML != `<div id="mv-running" data-running="0" hidden=""></div>` {
		t.Fatalf("the first, empty list: %+v", ops)
	}
	one := []cctranscript.Event{call("a", "echo <b>"), {Kind: "text", Text: "not a call"}}
	ops = tr.RunningOps(one)
	if len(ops) != 1 || !strings.Contains(ops[0].HTML, `data-running="1"`) || strings.Count(ops[0].HTML, "data-running-item") != 1 ||
		!strings.Contains(ops[0].HTML, ">Command: echo &lt;b&gt;</li>") {
		t.Fatalf("one call: %+v", ops)
	}
	if ops := tr.RunningOps(one); ops != nil {
		t.Fatalf("the same list was drawn again: %+v", ops)
	}
	if ops := tr.RunningOps(nil); len(ops) != 1 || !strings.Contains(ops[0].HTML, `hidden=""`) {
		t.Fatalf("the calls ended: %+v", ops)
	}
	tr.Reset()
	if ops := tr.RunningOps(nil); len(ops) != 1 {
		t.Fatal("a view that started over kept the last one's list")
	}
}
