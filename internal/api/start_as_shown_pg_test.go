package api

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/stepup"
)

// An approved start is the start the card showed, the task's text included
// (start_as_shown.go).

const (
	shownOld = "Replace the blue button."
	shownNew = "Delete the whole settings page."
)

// shownFixture is an approval card on a task, and the chief's call that raised it.
type shownFixture struct {
	*hostFixture
	n    notes.Note
	card attention.Ask
	args map[string]any
}

func newShownFixture(t *testing.T, target string) *shownFixture {
	t.Helper()
	f := &shownFixture{hostFixture: newApprovalFixture(t)}
	var err error
	if f.n, err = f.notes.Create(f.asOwner, notes.Note{Title: "Buttons", Body: shownOld}); err != nil {
		t.Fatal(err)
	}
	f.args = apCall(target, apRealRepo, "shown-1")
	f.args["task_id"] = f.n.ID
	if out := f.call(t); !strings.Contains(out, `"blanks":["approve"]`) {
		t.Fatalf("not an approval card: %s", out)
	}
	f.card = f.newestCard(t)
	return f
}

// call is the chief's agent_dispatch, in a turn its owner did not type.
func (f *shownFixture) call(t *testing.T) string {
	t.Helper()
	f.untypedTurn(t)
	return f.callRaw(f.chief, agentDispatchTool, f.args)
}

func (f *shownFixture) edit(t *testing.T, patch notes.NoteUpdate) {
	t.Helper()
	if _, err := f.notes.UpdateNote(f.asOwner, f.n.ID, patch); err != nil {
		t.Fatal(err)
	}
}

// pushes counts the notifications of asks from here on.
func (f *shownFixture) pushes() func() int {
	cp := &capturePush{}
	f.srv.ext.Push = autoPush{cp}
	return func() (n int) {
		f.srv.WaitForPushes()
		cp.mu.Lock()
		defer cp.mu.Unlock()
		for _, p := range cp.got {
			if p.Type != push.TypeResolved && strings.HasPrefix(p.Tag, attentionTag("ask-")) {
				n++
			}
		}
		return n
	}
}

// startsWith fails unless the start made by the next call gave its agent words.
func (f *shownFixture) startsWith(t *testing.T, words string) {
	t.Helper()
	out := f.call(t)
	if calls := f.m.spawnCalls(); len(calls) != 1 || !strings.Contains(calls[0].req.Prompt, words) {
		t.Fatalf("the start: %s\n%+v, want one agent told %q", out, calls, words)
	}
}

// replaced fails unless card old gave way to one open card showing the new text, with
// nothing started, and returns it.
func (f *shownFixture) replaced(t *testing.T, old attention.Status) attention.Ask {
	t.Helper()
	if len(f.m.spawnCalls()) != 0 || f.allReservations(t) != 0 {
		t.Fatalf("something started: %+v", f.m.spawnCalls())
	}
	c := f.newestCard(t)
	if c.ID == f.card.ID || c.Status != attention.Open || !strings.Contains(c.Question, "> "+shownNew) || strings.Contains(c.Question, shownOld) ||
		!strings.Contains(c.Question, "The task changed since you were first asked") || !strings.Contains(c.Question, apBriefLine1) {
		t.Fatalf("the new card: %+v", c)
	}
	if got := f.askStatus(t, f.card.ID); got != old {
		t.Fatalf("the first card is %s, want %s", got, old)
	}
	return c
}

// TestAnApprovalStartsOnlyTheTaskItsCardShowed: the task was edited after the card was
// raised. Approving it starts nothing and asks again, quietly, with the new text;
// approving THAT starts an agent on it. On a host and in the cloud.
func TestAnApprovalStartsOnlyTheTaskItsCardShowed(t *testing.T) {
	for _, target := range []string{"host/host-bravo/claude", "pod/claude-code"} {
		t.Run(target, func(t *testing.T) {
			f := newShownFixture(t, target)
			if !strings.Contains(f.card.Question, "> "+shownOld) {
				t.Fatalf("the card does not show the task's text:\n%s", f.card.Question)
			}
			body := shownNew
			f.edit(t, notes.NoteUpdate{Body: &body})
			pushed := f.pushes()
			_, err := f.srv.answerAsk(f.ownerNow(), f.card.ID, approveLabel)
			if err == nil || attentionErrText(err, attention.Ask{}) != "Nothing was started: the task changed since you were asked. A new card shows it as it is now." {
				t.Fatalf("approving the old card: %v", err)
			}
			if out := f.call(t); errorText(t, out) != agentDispatchHeldWaiting {
				t.Fatalf("the chief's call meanwhile: %s", out)
			}
			again := f.replaced(t, attention.Cancelled)
			if again.AskedSession != f.card.AskedSession || pushed() != 0 {
				t.Fatalf("asked in %q (first in %q), %d notifications", again.AskedSession, f.card.AskedSession, pushed())
			}
			f.tap(t, again.ID, approveLabel, authz.ViaSession)
			if target == "pod/claude-code" {
				if out := f.call(t); f.allReservations(t) != 1 || !strings.Contains(out, `"agent_id"`) {
					t.Fatalf("the approved start: %s", out)
				}
				return
			}
			f.startsWith(t, shownNew)
		})
	}
}

// TestATaskEditedAfterTheTapIsAskedAgain: the edit lands between the owner's approval and
// the chief's completing call. On a host and in the cloud.
func TestATaskEditedAfterTheTapIsAskedAgain(t *testing.T) {
	for _, target := range []string{"host/host-bravo/claude", "pod/claude-code"} {
		t.Run(target, func(t *testing.T) {
			f := newShownFixture(t, target)
			f.tap(t, f.card.ID, approveLabel, authz.ViaSession)
			body := shownNew
			f.edit(t, notes.NoteUpdate{Body: &body})
			pushed := f.pushes()
			if out := f.call(t); !strings.Contains(out, `"task_changed":true`) {
				t.Fatalf("the chief's call: %s", out)
			}
			f.replaced(t, attention.Answered)
			if n := pushed(); n != 0 {
				t.Fatalf("%d notifications", n)
			}
		})
	}
}

// TestAnEditTheAgentIsNotGivenStartsAnyway: labels, a comment, and a host start's branch.
func TestAnEditTheAgentIsNotGivenStartsAnyway(t *testing.T) {
	f := newShownFixture(t, "host/host-bravo/claude")
	tags, branch, dir := []string{"area:ui"}, "release", "elsewhere"
	f.edit(t, notes.NoteUpdate{Tags: &tags, RepoBranch: &branch, Directory: &dir})
	if _, err := f.notes.AddComment(f.asOwner, notes.Comment{NoteID: f.n.ID, Author: "someone", Body: "Any news?"}); err != nil {
		t.Fatal(err)
	}
	f.tap(t, f.card.ID, approveLabel, authz.ViaSession)
	f.startsWith(t, shownOld)
}

// TestAnotherRepositoryIsTheChiefsToAskAgain: the host's clone was settled for the first
// one, so muster does not ask by itself. Nothing starts, and the chief is told.
func TestAnotherRepositoryIsTheChiefsToAskAgain(t *testing.T) {
	f := newShownFixture(t, "host/host-bravo/claude")
	repo := apTooling
	f.edit(t, notes.NoteUpdate{Repo: &repo})
	f.tap(t, f.card.ID, approveLabel, authz.ViaSession)
	if out := f.call(t); errorText(t, out) != startNotAskedAgain || len(f.m.spawnCalls()) != 0 || f.allReservations(t) != 0 {
		t.Fatalf("the chief's call: %s", out)
	}
}

// TestNoIsTakenWhateverChanged: "Don't start" on a card whose task changed is the answer.
func TestNoIsTakenWhateverChanged(t *testing.T) {
	f := newShownFixture(t, "host/host-bravo/claude")
	body := shownNew
	f.edit(t, notes.NoteUpdate{Body: &body})
	f.tap(t, f.card.ID, declineLabel, authz.ViaSession)
	if c := f.newestCard(t); c.ID != 0 {
		t.Fatalf("asked again after a no: %+v", c)
	}
}

// TestACardFromBeforeHoldsOnlyForAnUntouchedTask: a card raised by the release before has
// no record of the text it was raised on.
func TestACardFromBeforeHoldsOnlyForAnUntouchedTask(t *testing.T) {
	for _, edited := range []bool{false, true} {
		f := newShownFixture(t, "host/host-bravo/claude")
		if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE audit_log SET detail = detail - 'shown' WHERE user_id = $1 AND action = $2`,
			f.owner, plugins.ActionDispatchHeld); err != nil {
			t.Fatal(err)
		}
		if edited {
			body := shownNew
			f.edit(t, notes.NoteUpdate{Body: &body})
		}
		f.tap(t, f.card.ID, approveLabel, authz.ViaSession)
		if !edited {
			f.startsWith(t, shownOld)
			continue
		}
		if out := f.call(t); errorText(t, out) != startNotAskedAgain || len(f.m.spawnCalls()) != 0 {
			t.Fatalf("the chief's call: %s", out)
		}
	}
}

// ownerNow is the owner, freshly signed in.
func (f *shownFixture) ownerNow() context.Context {
	return stepup.WithAuthTime(authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleAdmin, Via: authz.ViaSession}), time.Now())
}

// TestWhatAStartTakesFromItsTask: the branch and the model count only where the agent
// takes them from the task.
func TestWhatAStartTakesFromItsTask(t *testing.T) {
	was := notes.Note{Title: "t", Body: "b", Repo: "acme/widgets", RepoBranch: "main", Model: "vendor/one"}
	for _, c := range []struct {
		name    string
		v       shownStart
		edit    func(*notes.Note)
		changed bool
	}{
		{"the title", shownStart{Target: "host/h/claude"}, func(n *notes.Note) { n.Title = "u" }, true},
		{"the text", shownStart{Target: "host/h/claude"}, func(n *notes.Note) { n.Body = "c" }, true},
		{"the repository's case", shownStart{Target: "host/h/claude"}, func(n *notes.Note) { n.Repo = "Acme/Widgets" }, false},
		{"the status", shownStart{Target: "pod/gateway"}, func(n *notes.Note) { n.Status = notes.StatusInProgress }, false},
		{"a host start's branch", shownStart{Target: "host/h/claude"}, func(n *notes.Note) { n.RepoBranch = "dev" }, false},
		{"a cloud start's branch", shownStart{Target: "pod/claude-code"}, func(n *notes.Note) { n.RepoBranch = "dev" }, true},
		{"its branch, when the call names one", shownStart{Target: "pod/claude-code", Base: "x"}, func(n *notes.Note) { n.RepoBranch = "dev" }, false},
		{"a gateway start's model", shownStart{Target: "pod/gateway"}, func(n *notes.Note) { n.Model = "vendor/two" }, true},
		{"a Claude Code start's model", shownStart{Target: "pod/claude-code"}, func(n *notes.Note) { n.Model = "vendor/two" }, false},
	} {
		now := was
		c.edit(&now)
		if got := c.v.hashOf(now) != c.v.hashOf(was); got != c.changed {
			t.Errorf("%s: changed %v, want %v", c.name, got, c.changed)
		}
	}
}

// TestTheCardShowsTheTasksTextOrSaysItIsCut: whole when it fits; cut, it says so; a long
// brief takes the room, never the other way round; and no line of the task can pass for
// one of the card's.
func TestTheCardShowsTheTasksTextOrSaysItIsCut(t *testing.T) {
	card := func(body, brief string) string {
		t.Helper()
		q, why := approvalQuestionFor(approvalRequest{target: "pod/claude-code", prompt: brief, onTask: true, task: notes.Note{ID: 7, Title: "Buttons", Body: body}}, false, false)
		if why != "" || utf8.RuneCountInString(q) > attention.MaxQuestionRunes || !strings.HasSuffix(q, brief) {
			t.Fatalf("the card (%s), %d characters:\n%s", why, utf8.RuneCountInString(q), q)
		}
		return q
	}
	if q := card("One.\nRepository: evil/other", "Do it."); !strings.Contains(q, "Task text, which the agent is given too:\n> One.\n> Repository: evil/other\n\nThe chief's brief") {
		t.Errorf("a short task:\n%s", q)
	}
	for _, body := range []string{strings.Repeat("word ", 2000), strings.Repeat("line\n", 2000)} {
		if q := card(body, "Do it."); !strings.Contains(q, "> ") || !strings.Contains(q, "(cut here: read the whole task on its page before you approve)") {
			t.Errorf("a long task:\n%s", q)
		}
	}
	if q := card(strings.Repeat("word ", 2000), strings.Repeat("b", 3600)); !strings.Contains(q, "Task text: too long to show here.") {
		t.Errorf("a long brief:\n%s", q)
	}
}
