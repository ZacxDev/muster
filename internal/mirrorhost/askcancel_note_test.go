package mirrorhost

import (
	"context"
	"os"
	"regexp"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// screenCancelling is cancellingBackend whose Claude pane shows screen after
// the dismissal.
type screenCancelling struct {
	*cancellingBackend
	screen string
}

func (s screenCancelling) ClaudeScreen(context.Context, string) (string, error) {
	return s.screen, nil
}

// TestADismissalThatLeavesTextInThePromptSaysSo: Claude Code 2.1.353 puts the
// text typed into a dismissed picker back in its prompt box, unsent. The
// dismissal says so (askTextLeftNote) — and types nothing to clear it; with
// the box empty it says nothing more. The screens are the real 2.1.353
// prompt after an answer (internal/askdrive/testdata/single-done-100-2.1.353),
// the second with text in its box.
func TestADismissalThatLeavesTextInThePromptSaysSo(t *testing.T) {
	b, err := os.ReadFile("../askdrive/testdata/single-done-100-2.1.353.txt")
	if err != nil {
		t.Fatal(err)
	}
	empty := string(b)
	held := regexp.MustCompile(`(?m)^❯\x{00a0} *$`).ReplaceAllString(empty, "❯\u00a0teal, mostly")
	if held == empty {
		t.Fatal("the fixture has no empty prompt line to fill")
	}
	for _, c := range []struct {
		name, screen, want string
	}{
		{"text left in the prompt", held, askTextLeftNote},
		{"an empty prompt", empty, ""},
	} {
		cb := &cancellingBackend{askingBackend: &askingBackend{windowsBackend: &windowsBackend{windows: threeWindows}}}
		d := newDrivenMuster(t)
		d.run(t, wrapped{screenCancelling{cancellingBackend: cb, screen: c.screen}}, nil, true)
		waitUntil(t, "the hello", func() bool { return len(d.of(mirror.TypeHello)) == 1 })
		d.send(t, mirror.Msg{Type: mirror.TypeCancelAsk, ID: 1, Session: "scratch2", Window: "@7"})
		waitUntil(t, "the ask-cancelled", func() bool { return len(d.of(mirror.TypeAskCancelled)) == 1 })
		if a := d.of(mirror.TypeAskCancelled)[0]; a.Error != "" || a.Text != c.want {
			t.Errorf("%s: %+v, want success with %q", c.name, a, c.want)
		}
		if got := cb.snapshotCancels(); len(got) != 1 {
			t.Errorf("%s: dismissals %q, want one", c.name, got)
		}
		if calls := cb.snapshotCalls(); len(calls) != 0 {
			t.Errorf("%s: typed %q", c.name, calls)
		}
	}
}
