package ccdialog

import (
	"os"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../cmd/ccd/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestInputBoxReadsTheRealCLIsBox: the empty box at the real CLI's idle
// prompt, and the box holding text (two captures of 2.1.296 with text in
// it); a screen whose bottom is not the box — the permission prompt, no rules
// at all — is not found, so a caller that needs it empty refuses.
func TestInputBoxReadsTheRealCLIsBox(t *testing.T) {
	for _, c := range []struct {
		name  string
		text  string
		found bool
	}{
		{"pane_idle_2.1.296.txt", "", true},
		{"pane_idle_quoted_transcript_2.1.296.txt", "", true},
		{"pane_idle_dialogwords_inputbox_2.1.296.txt", "❯ 1. Yes\nEsc to cancel", true},
		{"pane_idle_quoted_inputbox_2.1.296.txt", "[Pasted text #1 +4 lines]", true},
		{"pane_idle_titledborder_2.1.351.txt", "", true},
		{"pane_permission_2.1.296.txt", "", false},
	} {
		text, found := InputBox(fixture(t, c.name))
		if found != c.found || (c.found && text != c.text) {
			t.Errorf("%s: InputBox = %q, %t; want %q, %t", c.name, text, found, c.text, c.found)
		}
	}
	if _, found := InputBox("just some output\nand more\n"); found {
		t.Error("a screen with no rules was read as a box")
	}
}

// TestInputBoxFindsTheBoxWhenItsTopBorderCarriesTheTitle: once a session has a
// title the CLI sets it into the input box's TOP border ("────… Muster ─", a
// capture of 2.1.351). That line is not a rule, so a scan for two rules found
// only the bottom one and read no box at all — and every caller that must know
// the box is empty before typing refused instead of typing (muster's board
// answered "could not find Claude Code's input box on its screen" for each of
// the operator's titled sessions).
func TestInputBoxFindsTheBoxWhenItsTopBorderCarriesTheTitle(t *testing.T) {
	capture := fixture(t, "pane_idle_titledborder_2.1.351.txt")
	text, found := InputBox(capture)
	if !found {
		t.Fatal("the box was not found on a screen whose top border carries the title")
	}
	if text != "" {
		t.Errorf("InputBox = %q; want the empty box", text)
	}

	// 🔴 IsRule MUST STILL REJECT IT. The dialog detectors use IsRule to find
	// where the box starts; if a titled border counted as a rule there, it
	// could stand in for a dialog's frame, and a false dialog refuses a paste
	// just as surely as a missing box does.
	const titled = "─────────────────────────────────────────── Muster ─"
	if IsRule(titled) {
		t.Error("IsRule accepted a titled border; only InputBox may")
	}
	if !isBoxEdge(titled) {
		t.Error("isBoxEdge rejected a titled border")
	}

	// What isBoxEdge must NOT take for a border.
	for _, line := range []string{
		"",
		"  ⏵⏵ auto mode on (shift+tab to cycle)",
		"a line that merely mentions ── a dash run ── mid-prose",
		"─── Muster ─── and then more prose that is not a border",
		"┌───────────────┐",
		"├─────── cell ───────┤",
		"── too short ─",
	} {
		if isBoxEdge(line) {
			t.Errorf("isBoxEdge accepted %q as a border", line)
		}
	}
}
