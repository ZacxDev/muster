package plugins

import (
	"testing"

	"github.com/ZacxDev/muster/internal/focus"
)

// TestARoutedBlockStaysInAFocusTail: the SEAM between the writer of a routed
// block (this package's RoutedPrefacePrefix, every router's preface) and the
// focus tail's injected-prompt list (internal/focus, which cannot import this
// package). A routed request — bare, or in the CLI's paste wrapper — is often
// the session's actual assignment, so focus must NOT filter it: it stays a
// user line of the tail. Fails when a marker that matches a routed block is
// added to the focus list.
func TestARoutedBlockStaysInAFocusTail(t *testing.T) {
	for _, by := range []string{RoutedByChief, RoutedByOwner, RoutedByThread, RoutedByRule, RoutedByRedraft, RoutedByPR, RoutedBySession} {
		block := RoutedPrefacePrefix + by + ".\n  body: please look at the export"
		if focus.InjectedPrompt(block) {
			t.Errorf("focus filters out a block routed by %q", by)
		}
		wrapped := "\n\n<pasted_content id=\"ab12\">\n" + block + "\n</pasted_content id=\"ab12\">\n"
		if focus.InjectedPrompt(wrapped) {
			t.Errorf("focus filters out a wrapped block routed by %q", by)
		}
		if tail, _ := focus.RenderTail([]focus.Entry{{Role: "user", Text: block}}); tail == "" {
			t.Errorf("a block routed by %q is not in the tail", by)
		}
	}
	// Positive control: the check can go red — a real injected wrapper is filtered.
	if !focus.InjectedPrompt("<task-notification>\n<task-id>x</task-id>\n</task-notification>") {
		t.Error("control: a task notification was not taken as injected")
	}
}
