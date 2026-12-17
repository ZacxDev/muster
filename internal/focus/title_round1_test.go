package focus

import (
	"context"
	"errors"
	"testing"
)

// Round-1 fixes: a rule-breaking stored title cannot keep itself by echo, the
// title rules no longer refuse real work titles, and routed requests stay in
// the tail. Every fixture is invented.

// TestARuleBreakingStoredTitleIsNotKeptByEcho: a stored title the title rules
// refuse is never fed back as the previous title, and a model that echoes it
// anyway does not get it "kept": it is refused like any rule-breaking title
// (the stored title stays only as the title-rule path's fallback, with the
// reason recorded and the new description stored). The control: a good,
// different title replaces it at once. Red before: the title was fed back,
// echoed, treated as kept and stored again with no problem recorded.
func TestARuleBreakingStoredTitleIsNotKeptByEcho(t *testing.T) {
	const stored = "Importer Fixes Status Update"
	sm := &fakeSummarizer{sum: Summary{Title: stored, Description: "Retry loop is next."}}
	r, st, sub := titledFixture(stored, shortTail, sm)
	if o, err := r.Refresh(context.Background(), 1, sub); o != OutcomeUpdated || err != nil {
		t.Fatalf("refresh: %s %v, want updated (description stored)", o, err)
	}
	if got := sm.reqs[0].PrevTitle; got != "" {
		t.Errorf("the rule-breaking title was fed back as the previous title: %q", got)
	}
	if got := st.errs[sub]; got != "the summarizer's title was a status update, not the work" {
		t.Errorf("recorded %q, want the status-update rule's reason", got)
	}
	if got := st.rows[sub].Description; got != "Retry loop is next." {
		t.Errorf("description %q, want the new one", got)
	}

	good := &fakeSummarizer{sum: Summary{Title: "Importer retry loop", Description: "Retry loop is next."}}
	r2, st2, sub2 := titledFixture(stored, shortTail, good)
	if o, err := r2.Refresh(context.Background(), 1, sub2); o != OutcomeUpdated || err != nil {
		t.Fatalf("control refresh: %s %v", o, err)
	}
	if got := st2.rows[sub2].Title; got != "Importer retry loop" {
		t.Errorf("control: stored %q, want \"Importer retry loop\" at once", got)
	}
}

// TestTitleRulesAllowRealWorkTitles: "session" is a word of real work here,
// and a "carry on" word starting a job's name is fine; only a carry-on or
// greeting word followed by work/session/the/with, or alone, is refused. A
// year beside other words is not a bare number. Red before: the session rule
// and the plain first-word opener rule refused the allowed ones.
func TestTitleRulesAllowRealWorkTitles(t *testing.T) {
	for _, title := range []string{"tmux session restore chain", "Session mirror reconnect fix", "Chat routing via OpenRouter Session",
		"Resume parser upgrade", "Continue billing fixes", "2026 roadmap planning"} {
		if err := CheckTitle(title); err != nil {
			t.Errorf("CheckTitle(%q) = %v, want nil", title, err)
		}
	}
	for _, c := range []struct {
		title string
		want  error
	}{
		{"Resume work on importer", ErrTitleOpener},
		{"Continue session", ErrTitleOpener},
		{"Resume", ErrTitleOpener},
		{"Hello the billing team", ErrTitleOpener},
		{"Continuing with the export", ErrTitleOpener},
		{"Importer Status Update", ErrTitleStatusUpdate},
		{"2026", ErrTitleBareNumber},
	} {
		if err := CheckTitle(c.title); !errors.Is(err, c.want) {
			t.Errorf("CheckTitle(%q) = %v, want %v", c.title, err, c.want)
		}
	}
}

// TestARoutedRequestStaysInTheTail: a block muster routed into the session —
// often the session's actual assignment — is a user line of the tail. Red
// before: the routed preface was an injected-prompt marker and the line was
// dropped.
func TestARoutedRequestStaysInTheTail(t *testing.T) {
	tail, _ := RenderTail([]Entry{{Role: "user", Text: "Routed to you by your owner's chief.\n  body: please fix the export"},
		{Role: "assistant", Text: "on it"}})
	if want := "user: Routed to you by your owner's chief. body: please fix the export\nassistant: on it"; tail != want {
		t.Errorf("tail = %q, want %q", tail, want)
	}
}
