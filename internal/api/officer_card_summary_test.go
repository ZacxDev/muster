package api

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/push"
)

// An officer's task's phone notification (officerCardSummary): four lines —
// the task, where, the repository, and the officer's why (a hand-off) or the
// brief's first line — inside the phone's body (push.MaxNativeBody). The
// fixtures are realistic worst cases: a title at the officer's own limit and
// past it, a long host, a long repository, the longest why the tool takes.

// summaryTitle is a 130-character task title (past an officer's 120).
const summaryTitle = "Capture the weekly analytics dashboard screenshots for the launch retrospective and attach them to the planning doc, all regions"

// summaryRepo is a long owner/name.
const summaryRepo = "example-organisation/a-rather-long-repository-name-for-the-capture-tooling"

// summaryLines splits a summary, failing unless it has exactly four lines
// within the phone's body.
func summaryLines(t *testing.T, s string) []string {
	t.Helper()
	if n := utf8.RuneCountInString(s); n > push.MaxNativeBody {
		t.Fatalf("the summary is %d characters, past the phone's %d:\n%s", n, push.MaxNativeBody, s)
	}
	lines := strings.Split(s, "\n")
	if len(lines) != 4 {
		t.Fatalf("the summary has %d lines; want 4:\n%s", len(lines), s)
	}
	return lines
}

func TestAnOfficersCardSummaryKeepsEveryLineOnThePhone(t *testing.T) {
	if len(summaryTitle) < 120 {
		t.Fatalf("fixture: the title is %d characters; want at least 120", len(summaryTitle))
	}
	// The longest why the tool takes, distinct from every other field.
	why := strings.Repeat("w", builtin.MaxHandoffWhyRunes-len("needs the capture tool ")) + " needs the capture tool"
	why = why[len(why)-builtin.MaxHandoffWhyRunes:]
	if builtin.HandoffWhyRefusal(why) != "" {
		t.Fatalf("fixture: the why is refused: %s", builtin.HandoffWhyRefusal(why))
	}
	// A why the phone could not show whole is refused at the tool.
	if builtin.HandoffWhyRefusal(strings.Repeat("x", 500)) == "" {
		t.Error("a 500-character why is accepted, but the phone's notification cannot show it whole")
	}
	brief := "Open the analytics dashboard for every region, capture each weekly panel at full width, and attach the images to the planning doc in order; then comment on the task."
	for _, c := range []struct {
		name, target, repo string
		id                 int64
		handoff            bool
	}{
		{"hand-off on a host", "host/host-bravo-workstation-long-name/claude", summaryRepo, 9007199254740991, true},
		{"hand-off on a pod", "pod/claude-code", "", 4821, true},
		{"chief's brief on a host", "host/host-bravo-workstation-long-name/claude", summaryRepo, 9007199254740991, false},
		{"chief's brief on a pod", "pod/claude-code", summaryRepo, 77, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := approvalRequest{task: notes.Note{ID: c.id, Title: summaryTitle, Body: "take captures"}, onTask: true, target: c.target, repo: c.repo}
			origin := handoffCard{ID: 1, Officer: "marketing:example", TaskID: c.id, Why: why}
			if c.handoff {
				r.prompt = handoffBrief(origin.Officer, why, c.id)
			} else {
				r.prompt = brief + "\nSecond line of the brief."
			}
			s := officerCardSummary(r, origin, c.handoff)
			lines := summaryLines(t, s)
			if want := "Task #" + strconv.FormatInt(c.id, 10) + ": Capture the "; !strings.HasPrefix(lines[0], want) {
				t.Errorf("line 1: %q; want it to start %q", lines[0], want)
			}
			if !strings.HasPrefix(lines[1], "On: ") || utf8.RuneCountInString(lines[1]) < len("On: ")+8 {
				t.Errorf("line 2: %q; want where it runs", lines[1])
			}
			if !strings.HasPrefix(lines[2], "Repo: ") || utf8.RuneCountInString(lines[2]) < len("Repo: ")+4 {
				t.Errorf("line 3: %q; want the repository", lines[2])
			}
			if c.handoff {
				// The officer's why, WHOLE: the phone is all the owner may see.
				if lines[3] != "Why: "+why {
					t.Errorf("line 4: %q; want the whole why %q", lines[3], "Why: "+why)
				}
			} else if want := "Brief: " + brief[:60]; !strings.HasPrefix(lines[3], want) {
				t.Errorf("line 4: %q; want it to start %q", lines[3], want)
			}
			// What the phone is sent: the same four lines, uncut.
			it := officerCardItem(attentionItem{Kind: attentionKindAsk}, heldDetail{Officer: "marketing:example", Summary: s})
			if body := attentionPushBody(it); body != s {
				t.Errorf("the pushed body differs from the summary:\n%s\n---\n%s", body, s)
			}
		})
	}
}
