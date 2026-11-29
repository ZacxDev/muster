package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/focus"
)

// TestCancelQuestionsDialogNamesTheWindowByItsStableName: a question card's
// "Cancel question" dialog calls the window by its stable name — the name its
// Rendered view's header draws (mirrorWindowName) — not by its codename. The
// operator asked for the readable name wherever an agent is shown.
//
// The stable name, the codename ("vellumtide", label "vellumtide:1") and the
// tmux session ("main") are pairwise distinct, so a dialog built from any
// technical field cannot pass.
//
// REGRESSION TEST: red at cca67dd57 (the dialog read "Send Esc to
// vellumtide?": e.DisplayTitle()). The window with no name still reads its
// codename: TestCancelQuestionIsOneConfirmedEscape ("Send Esc to main?").
func TestCancelQuestionsDialogNamesTheWindowByItsStableName(t *testing.T) {
	const stable = "Quarterly tax filing"
	am, s, ts := askServer(t, true)
	am.mu.Lock()
	am.windows[0].Label = "vellumtide:1"
	am.mu.Unlock()
	s.ext.Focus = &memFocus{rows: map[focus.Subject]focus.Focus{
		focus.MirrorSubject("sess-1"): {Subject: focus.MirrorSubject("sess-1"), Title: "Filing the Q3 return",
			UpdatedAt: time.Now(), Name: focus.Name{Auto: stable}},
	}}
	register(t, ts)
	card := region(t, s, ts, `data-ask-state="pending"`)
	if !strings.Contains(card, "data-ask-cancel-dialog") {
		t.Fatalf("CONTROL: the pending card offers no Cancel dialog:\n%s", card)
	}
	if want := "Send Esc to " + stable + "? The question is dismissed."; !strings.Contains(card, want) {
		t.Errorf("the Cancel dialog lacks %q:\n%s", want, card)
	}
	for _, raw := range []string{"Send Esc to vellumtide", "Send Esc to main"} {
		if strings.Contains(card, raw) {
			t.Errorf("the Cancel dialog still names the window by a technical name (%q)", raw)
		}
	}
}
