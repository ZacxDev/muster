package opencodehost

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/opencodehost/opencodetest"
)

// TestRunCommandSaysWhatHappened: a run is posted once with its name, its
// arguments and delivery "queue"; an unknown command, an unknown session and a
// refused credential each say nothing ran, and a command that failed part way
// is none of those.
func TestRunCommandSaysWhatHappened(t *testing.T) {
	srv, cl := fakeClient(t)
	ctx := context.Background()
	if _, err := cl.CreateSession(ctx, "ses_fixtureNew", "/srv/fixture", nil); err != nil {
		t.Fatal(err)
	}
	if err := cl.RunCommand(ctx, "ses_fixtureNew", "review", "the branch"); err != nil {
		t.Fatal(err)
	}
	want := opencodetest.CommandRun{Session: "ses_fixtureNew", Name: "review", Text: "the branch", Delivery: "queue"}
	if runs := srv.CommandRuns(); len(runs) != 1 || runs[0] != want {
		t.Fatalf("ran %+v", runs)
	}
	if err := cl.RunCommand(ctx, "ses_fixtureNew", "gone", ""); !errors.Is(err, ErrCommandNotFound) {
		t.Errorf("an unknown command: %v", err)
	}
	if err := cl.RunCommand(ctx, "ses_fixtureNone", "review", ""); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("an unknown session: %v", err)
	}
	if err := cl.RunCommand(ctx, "not-a-session", "review", ""); !errors.Is(err, ErrPromptRefused) {
		t.Errorf("a malformed session id: %v", err)
	}
	srv.FailCommandRuns(true)
	err := cl.RunCommand(ctx, "ses_fixtureNew", "review", "")
	if err == nil || err.Error() != "opencode answered HTTP 500: the fixture template failed" ||
		errors.Is(err, ErrPromptRefused) || errors.Is(err, ErrCommandNotFound) || errors.Is(err, ErrSessionNotFound) {
		t.Errorf("a command that failed part way: %v", err)
	}
	srv.Rotate("rotated-fixture-password")
	if err := cl.RunCommand(ctx, "ses_fixtureNew", "review", ""); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("a refused credential: %v", err)
	}
	posts := 0
	for _, r := range srv.Requests() {
		if strings.HasSuffix(r.Path, "/command") && r.Method == "POST" {
			posts++
		}
	}
	if posts != 5 {
		t.Errorf("%d posts for 5 calls that reach the server", posts)
	}
}
