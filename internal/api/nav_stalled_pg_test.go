package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE STALLED MARK AND THE STALL'S LOST PUSH, end to end on a real Postgres
// (nav_stalled.go, session_push.go, chief_nudge.go's stallNoticeFiled).

// TestTheAgentListMarksAStalledSessionAndOnlyThen (regression): the sidebar's
// Agents list (GET ui.NavAgentsPath) draws the Stalled mark on the window
// whose open stop session state judged stalled — and on nothing before the
// stop opens, nor once the window waits on a prompt (it needs you: the
// waiting mark's, never the stalled one's). Red before the mark existed.
func TestTheAgentListMarksAStalledSessionAndOnlyThen(t *testing.T) {
	f := newStateFixture(t, false)
	if list := f.page(t, ui.NavAgentsPath); strings.Contains(list, "data-nav-stalled") {
		t.Fatalf("marked before any stop opened:\n%s", list)
	}
	f.statePass(t)
	if e := f.oneEpisode(t); e.State != sessionstate.StateStalled {
		t.Fatalf("the stop is %q, want stalled", e.State)
	}
	list := f.page(t, ui.NavAgentsPath)
	if n := strings.Count(list, "data-nav-stalled"); n != 1 || !strings.Contains(list, `aria-label="Stalled for `) {
		t.Fatalf("%d stalled marks on the stalled window's list, want 1:\n%s", n, list)
	}
	f.status(mirror.StatusWaiting, 5*time.Second)
	f.statePass(t)
	if e := f.oneEpisode(t); e.State != sessionstate.StateNeedsYou {
		t.Fatalf("the stop is %q, want needs_you", e.State)
	}
	if list := f.page(t, ui.NavAgentsPath); strings.Contains(list, "data-nav-stalled") {
		t.Fatalf("a window waiting on a prompt is marked stalled:\n%s", list)
	}
}

// TestAStallNoticeIsNotPushedButAWaitingWindowIs (regression): with session
// state OFF, the chief's live notice about a stalled session is raised — it
// is on the Asks page — but no longer pushed (before this change it was, as
// "<where> may be waiting on you"). The positive control, in the same test: a
// window that starts waiting on a prompt is still pushed (the waiting diff's
// push, attention-<session key>).
func TestAStallNoticeIsNotPushedButAWaitingWindowIs(t *testing.T) {
	f := newNudgeFixture(t, true)
	f.srv.waitingGrace = 0 // a waiting window is pushed at once (the test seam)
	f.gw.set(nudgeAskReply)
	if n := f.pass(t); n != 1 {
		t.Fatalf("decided %d", n)
	}
	d := f.one(t)
	if d.Outcome != chiefnudge.OutcomeAsked || d.AskID == 0 {
		t.Fatalf("live decision %+v", d)
	}
	key := attentionAskKey(d.AskID)
	if got := f.pushes(); len(got) != 0 {
		t.Fatalf("the stall's notice was pushed: %v", got)
	}
	if page := f.page(t, "/attention"); !strings.Contains(page, `id="`+key+`"`) {
		t.Fatal("the stall's notice is not on the Asks page")
	}
	// The positive control: a window waiting on a prompt needs you. The
	// queue's first observation seeds what is already there (nothing is
	// pushed for it); the window that starts waiting after it is new.
	f.srv.AttentionMirrorChanged(authz.OperatorUserID)
	f.mirror.mu.Lock()
	f.mirror.windows = append(f.mirror.windows, mirror.Window{Session: "side", ID: "@3", Index: 0, Active: true, Claude: true,
		ClaudeSession: "3e5f6071-8293-4a41-9dce-3f4a5b6c7d8e", Status: mirror.StatusWaiting, StatusSince: attnSince})
	f.mirror.mu.Unlock()
	f.srv.AttentionMirrorChanged(authz.OperatorUserID)
	if got := f.pushes(); len(got) != 1 || got[0] != "attention attention-"+sessionKey("ws", "side", "@3") {
		t.Fatalf("a waiting window's pushes: %v, want its one push", got)
	}
}
