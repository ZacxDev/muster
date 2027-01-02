package mirrorhost

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// TestACodexWindowsListingIsAskedForWhenItsStateMoves: a turn that begins, one that
// ends, and a call nobody answers (an approval) each ask for a listing at once, and
// that call's answer does too. A hundred quick commands in a turn ask for none
// beyond the turn's own, and neither does a file no window shows.
func TestACodexWindowsListingIsAskedForWhenItsStateMoves(t *testing.T) {
	l := newCodexLog(t, cxRoot)
	unshown := newCodexLog(t, cxSecond)
	src := NewCodexSource()
	ap := ResolveCodexPane(src, "%1", 0, "", []string{l.path})
	src.keep(map[string]AgentPane{"%1": ap})
	var asked atomic.Int32
	w := newCodexWatch(src, func() { asked.Add(1) })
	defer w.start(t.Context())()
	w.want([]WindowInfo{{ID: "@1", Agent: &ap}, {ID: "@2", Agent: &AgentPane{Runtime: mirror.RuntimeOpenCode, Transcript: unshown.path}}})
	time.Sleep(100 * time.Millisecond) // the watch is set
	settle := func(step string, want int32) {
		t.Helper()
		end := time.Now().Add(5 * time.Second)
		for asked.Load() < want && time.Now().Before(end) {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(3 * codexSettle)
		if got := asked.Swap(0); got != want {
			t.Fatalf("%s: asked for %d listings, want %d", step, got, want)
		}
	}
	unshown.start("other")
	settle("another conversation", 0)
	l.start("t1").user("go")
	settle("a turn began", 1)
	for i := range 100 {
		l.exec(fmt.Sprintf("c%d", i), `tools.exec_command({cmd: "true"})`).execDone(fmt.Sprintf("c%d", i))
	}
	time.Sleep(codexCallWait)
	settle("a hundred quick commands", 0)
	l.exec("slow", `tools.exec_command({cmd: "touch made"})`)
	settle("a call nobody answers", 1)
	time.Sleep(codexCallWait)
	settle("the same call, still unanswered", 0)
	l.execDone("slow")
	settle("its answer", 1)
	l.agent("done").done("t1", "")
	settle("the turn ended", 1)
}

// TestATurnThatEndsBeforeItsFileIsWatchedIsSeen: between the listing that found it
// running and the watch of its file; nothing is written to that file again.
func TestATurnThatEndsBeforeItsFileIsWatchedIsSeen(t *testing.T) {
	for _, ended := range []bool{true, false} {
		l := newCodexLog(t, cxRoot).start("t1").user("go")
		src := NewCodexSource()
		ap := ResolveCodexPane(src, "%1", 0, "", []string{l.path})
		src.keep(map[string]AgentPane{"%1": ap})
		if ended {
			l.agent("done").done("t1", "")
		}
		asked := make(chan bool, 9)
		w := newCodexWatch(src, func() { asked <- true })
		stop := w.start(t.Context())
		w.want([]WindowInfo{{ID: "@1", Agent: &ap}})
		got := false
		select {
		case <-asked:
			got = true
		case <-time.After(500 * time.Millisecond):
		}
		stop()
		if got != ended {
			t.Errorf("ended %v: a listing asked for %v", ended, got)
		}
	}
}
