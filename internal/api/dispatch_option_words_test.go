package api

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/push"
)

// 🔴 A TASK CARD'S START AND RELEASE BUTTONS NAME THE TARGET BY ITS ONE NAME
// (dispatchTargetLabel): no tool name, no raw pod/ target (they read
// "agent_dispatch on pod/gateway: start a new agent on it" and "Release &
// dispatch on pod/gateway, …"). Each reads back to exactly its target and
// repository — and so does an answer in the OLD words, which an ask filed
// before the change still offers.
func TestDispatchButtonsNameTheTargetByItsOneName(t *testing.T) {
	for target, name := range map[string]string{
		"pod/claude-code": "Claude Code",
		"pod/gateway":     "OpenRouter",
	} {
		if got := dispatchOptionLabel(target); got != "Start a new agent on "+name {
			t.Errorf("%s: start button %q", target, got)
		}
		for repo, label := range map[string]string{
			"":             "Release & dispatch on " + name + ", no repository",
			"example/app1": "Release & dispatch on " + name + ", repo example/app1",
		} {
			if got := releaseDispatchLabel(target, repo); got != label {
				t.Errorf("%s %q: release button %q, want %q", target, repo, got, label)
			}
			if c, ok := choiceOf(label); !ok || c.target != target || c.repo != repo || !c.repoBound {
				t.Errorf("%q reads back as %+v %v", label, c, ok)
			}
		}
		for _, l := range []string{dispatchOptionLabel(target), releaseDispatchLabel(target, "")} {
			if strings.Contains(l, "agent_dispatch") || strings.Contains(l, "pod/") {
				t.Errorf("%s: %q shows the tool or the raw target", target, l)
			}
		}
		if c, ok := choiceOf(dispatchOptionLabel(target)); !ok || c.target != target || c.repoBound {
			t.Errorf("%q reads back as %+v %v", dispatchOptionLabel(target), c, ok)
		}
		// The old words.
		for _, legacy := range []string{"agent_dispatch on " + target + ": start a new agent on it",
			"Release & dispatch on " + target + ", no repository"} {
			if c, ok := choiceOf(legacy); !ok || c.target != target {
				t.Errorf("the old words %q read back as %+v %v", legacy, c, ok)
			}
		}
	}
	for _, none := range []string{"Start a new agent on", "Start a new agent on host/box/claude", "Start a new agent on Claude",
		"Release & dispatch on Claude, no repository", "start a new agent on openrouter"} {
		if c, ok := choiceOf(none); ok && c.target != "" {
			t.Errorf("%q reads back as a target: %+v", none, c)
		}
	}
}

// 🔴 A RELEASE BUTTON STAYS A PHONE BUTTON FOR A LONG REPOSITORY: the phone
// carries an option as a chip only up to push.MaxNativeChip runes, and the
// button's fixed words, with the target's name, leave a 96-rune repository —
// as the raw pod/ target's words did — room.
func TestAReleaseButtonFitsAChipWithALongRepository(t *testing.T) {
	repo := strings.Repeat("o", 39) + "/" + strings.Repeat("r", 56) // 96 runes
	for _, target := range []string{"pod/claude-code", "pod/gateway"} {
		l := releaseDispatchLabel(target, repo)
		if n := utf8.RuneCountInString(l); n > push.MaxNativeChip {
			t.Errorf("%s: %d runes with a 96-rune repository, past the chip's %d: %q", target, n, push.MaxNativeChip, l)
		}
	}
}
