package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// TestCodexIsNotSpokenOfAsClaudeCode: the card that ends a Codex session says
// its window is closed, never that /exit is typed into Claude Code (the
// control); and a Codex window, which names its session but has no rendered
// view yet, is linked to its terminal, while an opencode one is linked to its
// view.
func TestCodexIsNotSpokenOfAsClaudeCode(t *testing.T) {
	const closed = "muster closes its window at once (codex is not asked to exit: muster types nothing into it)"
	if got := endSessionHow("codex"); got != closed {
		t.Errorf("ending a Codex session: %q, want %q", got, closed)
	}
	if got := endSessionHow("claude"); got == closed || got == "" {
		t.Errorf("control: ending a Claude Code session: %q", got)
	}
	for runtime, view := range map[string]bool{"codex": false, "opencode": true} {
		ref := mirrorRef(mirror.SessionView{Host: "ws", Session: "work", Window: "@3"})
		want := ref.TerminalPath()
		if view {
			want = ref.ViewPath()
		}
		got := fleetSessionHref(fleetSubject{kind: "mirror", view: mirror.SessionView{Host: "ws", Session: "work", Window: "@3",
			Runtime: runtime, AgentSession: "id-1"}})
		if got != want {
			t.Errorf("%s: linked to %q, want %q", runtime, got, want)
		}
	}
}
