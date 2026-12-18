package main

import (
	"context"
	"strings"

	"github.com/ZacxDev/muster/internal/ccdialog"
)

// THE CLI'S INPUT LINE, READ FROM THE SCREEN (settleUnsubmitted, inputDraft).
//
// The box is ccdialog.InputBox's reading of a styled capture (capture-pane -p
// -e -J): found only when the bottom of the screen is the input box, "" for an
// empty one or one showing only the CLI's dim suggestion. MEASURED on Claude
// Code 2.1.289 in tmux (a workstation, 2026-12-18; the image pins 2.1.296 —
// re-measure on a bump), pasting exactly as ccd pastes (a bracketed paste, no
// Enter):
//
//   - a one-line and a three-line paste show their text in the box; a forty-
//     line paste shows "[Pasted text #1 +39 lines]", which ccd cannot tell from
//     anyone else's collapsed paste, so it never clears one;
//   - Escape twice clears the box (the first Escape shows "Esc again to
//     clear"); Ctrl-U clears only the line the cursor is on;
//   - Escape twice on an EMPTY box opens the Rewind dialog (ccdialog.OnScreen
//     recognises it) — so the keys go only to a box holding ccd's own text;
//   - an empty box draws its suggestion dim (`Try "…"` in SGR 2), which
//     InputBox reads as "".

// inputScreen is a terminal whose screen ccd can read with styles, and that
// can press Escape (tmuxTerminal); found by assertion. A terminal without it
// is never cleared and never checked for a draft.
type inputScreen interface {
	// Screen is the pane's capture with styles (capture-pane -p -e -J).
	Screen(ctx context.Context, pane paneRef) (string, error)
	// Escape presses Escape in the pane once.
	Escape(ctx context.Context, pane paneRef) error
}

// boxState is what the screen says of the input box: dialog, when one is
// drawn (then nothing else counts); else found and the box's text.
type boxState struct {
	dialog string
	found  bool
	text   string
}

// readBox reads screen's input box.
func readBox(screen string) boxState {
	if what, shown := dialogOnScreen(screen); shown {
		return boxState{dialog: what}
	}
	text, found := ccdialog.InputBox(screen)
	return boxState{found: found, text: text}
}

// squash is s with every run of white space one space.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// holds reports whether the box holds EXACTLY prompt, the text ccd pasted
// (white space folded: the box wraps and indents it), and nothing else.
func (b boxState) holds(prompt string) bool {
	return b.dialog == "" && b.found && b.text != "" && squash(b.text) == squash(prompt)
}

// empty reports whether the box is found, with nothing in it, under no dialog.
func (b boxState) empty() bool { return b.dialog == "" && b.found && b.text == "" }

// Screen: see inputScreen.
func (t tmuxTerminal) Screen(ctx context.Context, ref paneRef) (string, error) {
	if err := t.live(ctx, ref); err != nil {
		return "", err
	}
	return t.output(ctx, "capture-pane", "-p", "-e", "-J", "-t", ref.Pane)
}

// Escape: see inputScreen.
func (t tmuxTerminal) Escape(ctx context.Context, ref paneRef) error {
	if err := t.live(ctx, ref); err != nil {
		return err
	}
	return t.run(ctx, nil, "send-keys", "-t", ref.Pane, "Escape")
}
