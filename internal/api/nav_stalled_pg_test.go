package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE STALLED MARK, end to end on a real Postgres (nav_stalled.go,
// session_push.go's stallMarkOnly), and the chief's notice that still pushes
// with session state off.

// TestTheAgentListMarksAStalledSessionAndOnlyThen (regression): the sidebar's
// Agents list (GET ui.NavAgentsPath) draws the Stalled mark on the window
// whose open stop the classifier judged stalled (asked nothing) — and on
// nothing before the stop opens, nor once the window waits on a prompt (it
// needs you: the waiting mark's, never the stalled one's). Red before the
// mark existed.
func TestTheAgentListMarksAStalledSessionAndOnlyThen(t *testing.T) {
	f := newStateFixture(t, true)
	j := withJev(t, f.nudgeFixture)
	j.set(200, 0.02, 0.03, 0.95) // it asked nothing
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

// TestAStallNoticeIsStillPushed (regression; operator decision: a chief that
// judges a stalled session "notify" still pushes): with session state OFF,
// the chief's live notice about a stalled session — its notify — is raised on
// the Asks page AND pushed, as before stalls were marked.
func TestAStallNoticeIsStillPushed(t *testing.T) {
	f := newNudgeFixture(t, true)
	f.gw.set(nudgeAskReply)
	if n := f.pass(t); n != 1 {
		t.Fatalf("decided %d", n)
	}
	d := f.one(t)
	if d.Outcome != chiefnudge.OutcomeAsked || d.AskID == 0 {
		t.Fatalf("live decision %+v", d)
	}
	key := attentionAskKey(d.AskID)
	if got := f.pushes(); len(got) != 1 || got[0] != "attention attention-"+key {
		t.Fatalf("the stall's notice pushes: %v, want its one push", got)
	}
	if page := f.page(t, "/attention"); !strings.Contains(page, `id="`+key+`"`) {
		t.Fatal("the stall's notice is not on the Asks page")
	}
}
