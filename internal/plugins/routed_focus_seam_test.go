package plugins

import (
	"testing"

	"github.com/ZacxDev/muster/internal/focus"
)

// TestARoutedBlockIsNeverInAFocusTail: the SEAM between the writer of a routed
// block (this package's RoutedPrefacePrefix, every router's preface) and the
// focus tail's injected-prompt list (internal/focus, which cannot import this
// package). A routed paste — bare, or in the CLI's paste wrapper — is a prompt
// the person did not type, so focus leaves it out of the tail. Fails when the
// preface is reworded without the focus list.
func TestARoutedBlockIsNeverInAFocusTail(t *testing.T) {
	for _, by := range []string{RoutedByChief, RoutedByOwner, RoutedByThread, RoutedByRule, RoutedByRedraft, RoutedByPR, RoutedBySession} {
		block := RoutedPrefacePrefix + by + ".\n  body: please look at the export"
		if !focus.InjectedPrompt(block) {
			t.Errorf("focus keeps a block routed by %q", by)
		}
		wrapped := "\n\n<pasted_content id=\"ab12\">\n" + block + "\n</pasted_content id=\"ab12\">\n"
		if !focus.InjectedPrompt(wrapped) {
			t.Errorf("focus keeps a wrapped block routed by %q", by)
		}
	}
	if focus.InjectedPrompt("please route this to the billing session") {
		t.Error("control: a person's prompt about routing was taken as injected")
	}
}
