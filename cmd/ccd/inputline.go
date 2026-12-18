package main

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// THE CLI'S INPUT LINE, READ FROM THE SCREEN, AND CLEARED (settleUnsubmitted).
//
// MEASURED on Claude Code 2.1.289 in tmux (a workstation, 2026-12-18; the image
// pins 2.1.296 — re-measure on a bump), pasting exactly as ccd pastes (a
// bracketed paste, no Enter):
//
//   - the input line is drawn between two rules of '─', its first line led by
//     "❯ "; a one-line and a three-line paste show their text there, a forty-
//     line paste shows "[Pasted text #1 +39 lines]";
//   - Escape twice clears all three (the first Escape shows "Esc again to
//     clear"); Ctrl-U clears only the line the cursor is on, so it left two
//     lines of the three-line paste;
//   - Escape twice on an EMPTY line opens the Rewind dialog — so the keys are
//     sent only to a line that holds the text.

// inputLineRule reports whether l is one of the input line's rules.
func inputLineRule(l string) bool {
	t := strings.TrimSpace(l)
	return utf8.RuneCountInString(t) >= 10 && strings.Trim(t, "─") == ""
}

// inputLineOf is the text between the screen's LAST two rules (the input
// line), its "❯ " lead dropped; ok false when the screen has no such pair.
func inputLineOf(screen string) (string, bool) {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	last, prev := -1, -1
	for i := len(lines) - 1; i >= 0; i-- {
		if inputLineRule(lines[i]) {
			if last < 0 {
				last = i
			} else {
				prev = i
				break
			}
		}
	}
	if prev < 0 {
		return "", false
	}
	body := strings.Join(lines[prev+1:last], "\n")
	body = strings.TrimSpace(body)
	body = strings.TrimSpace(strings.TrimPrefix(body, "❯"))
	return body, true
}

// squash is s with every run of white space one space.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// inputLineHolds reports whether screen's input line holds prompt, unsent:
// its first line's opening (up to 40 characters, white space folded), or
// the CLI's collapsed paste ("[Pasted text #"). A line holding anything else —
// the CLI's placeholder, an operator's own words, nothing — does not.
func inputLineHolds(screen, prompt string) bool {
	line, ok := inputLineOf(screen)
	if !ok || line == "" {
		return false
	}
	if strings.Contains(line, "[Pasted text #") {
		return true
	}
	first, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	first = squash(first)
	if r := []rune(first); len(r) > 40 {
		first = string(r[:40])
	}
	return first != "" && strings.Contains(squash(line), first)
}

// clearKeyGap is the pause after each Escape, for the TUI to draw its answer.
const clearKeyGap = 400 * time.Millisecond

// ClearUnsent: see inputClearer. Escape, then — only while the line still
// holds the text — Escape again, then the line is read once more: held is
// true only when it no longer holds it.
func (t tmuxTerminal) ClearUnsent(ctx context.Context, ref paneRef, prompt string) (bool, error) {
	read := func() (string, error) {
		if err := t.live(ctx, ref); err != nil {
			return "", err
		}
		return t.output(ctx, "capture-pane", "-p", "-J", "-t", ref.Pane)
	}
	screen, err := read()
	if err != nil {
		return false, err
	}
	if what, shown := dialogOnScreen(screen); shown {
		return false, fmt.Errorf("a dialog is on screen (%s)", what)
	}
	if !inputLineHolds(screen, prompt) {
		return false, nil
	}
	for i := 0; i < 2; i++ {
		if i == 1 {
			// The first Escape left it: a line that no longer holds the text
			// (the CLI took it meanwhile) gets no second key.
			if screen, err = read(); err != nil {
				return false, err
			}
			if !inputLineHolds(screen, prompt) {
				return false, fmt.Errorf("the input line changed between the two Escapes")
			}
		}
		if err := t.run(ctx, nil, "send-keys", "-t", ref.Pane, "Escape"); err != nil {
			return false, err
		}
		select {
		case <-time.After(clearKeyGap):
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	if screen, err = read(); err != nil {
		return false, err
	}
	if inputLineHolds(screen, prompt) {
		return false, fmt.Errorf("the input line still holds the prompt after two Escapes")
	}
	return true, nil
}
