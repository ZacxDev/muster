package ccdialog

import (
	"strings"
	"testing"
)

// 🔴 THE REWIND DIALOG IS A DIALOG, NAMED AS ITSELF: Escape twice at an empty
// prompt opens it (measured on 2.1.289: cmd/ccd/testdata/
// pane_rewind_empty_2.1.289.txt, the real bottom of the screen), and keys
// typed into it pick a point of the conversation to go back to, so ccd never
// types there. Its heading is what names it — not its "Esc to cancel", which a
// permission prompt shares. The word "Rewind" in the transcript above an idle
// input box is no dialog.
func TestTheRewindDialogIsRecognised(t *testing.T) {
	what, shown := OnScreen(fixture(t, "pane_rewind_empty_2.1.289.txt"))
	if !shown || what != RewindDialog {
		t.Errorf("the Rewind dialog: %q, %v", what, shown)
	}
	// A populated Rewind dialog whose footer is not "Esc to cancel" (shape
	// unmeasured: the heading decides, whatever the footer).
	populated := strings.Replace(fixture(t, "pane_rewind_empty_2.1.289.txt"), "  Esc to cancel",
		"  ❯ (current)\n    fix the build\n  Enter to continue · Esc to exit", 1)
	if what, shown := OnScreen(populated); !shown || what != RewindDialog {
		t.Errorf("a populated Rewind dialog: %q, %v", what, shown)
	}
	// The permission prompt is still the permission prompt.
	if what, _ := OnScreen(fixture(t, "pane_permission_2.1.296.txt")); what == RewindDialog {
		t.Error("the permission prompt is read as Rewind")
	}
	// "Rewind" above the idle box: no dialog.
	idle := "Rewind\n" + fixture(t, "pane_idle_2.1.296.txt")
	if what, shown := OnScreen(idle); shown {
		t.Errorf("an idle box under the word Rewind: %q", what)
	}
}
