package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// THE CHIEF'S TERMINAL SOCKET ATTACHES THE CLI OF THE SESSION IT NAMES.
//
// The lanes are pinned as LITERALS: the live chief pod's ccd reported, when
// the bug was diagnosed (GET /healthz), exactly one claude-code lane, "d928b032d082" —
// the primary (154)'s — and opencode lanes "642036618480" (161) and
// "9244f9bca8c8" (160), while its original CLI (tmux `cc`) ran the legacy
// conversation. Before this change every attach named `cc`. An opencode
// session's Terminal is its lane's TUI, `oc-<lane>`.

// TestTheChiefsTerminalSocketAttachesTheNamedSessionsLane: per session, the
// lane the attach names. Mutation: passing agents.TerminalPrimary always (the
// code before this change) fails every claude-code row.
func TestTheChiefsTerminalSocketAttachesTheNamedSessionsLane(t *testing.T) {
	for _, tc := range []struct {
		name    string
		session string
		want    agents.TerminalLane
	}{
		{"the primary, a claude-code lane", "154", "d928b032d082"},
		{"a claude-code side chat", "159", "5e234a628631"},
		{"the legacy session, ccd's original CLI", "92", agents.TerminalPrimary},
		// No ?session= on the chief: the chat page's pick (viewedSession) — the
		// primary, with no last-viewed record — never the original CLI.
		{"bare: the chat page's session", "", "d928b032d082"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ft := newFakeTerminal()
			s, ts := chiefTerminalServer(t, ft)
			path := "/agents/chief/terminal/ws"
			if tc.session != "" {
				path += "?session=" + tc.session
			}
			c, _, err := dialTerm(t, s, ts, path)
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseNow()
			readUntil(t, c, "ready")
			calls, _, _, _, _ := ft.snapshot()
			if len(calls) != 1 || calls[0].agent != "chief" || calls[0].lane != tc.want {
				t.Fatalf("attaches %+v, want one attach of chief on lane %q", calls, tc.want)
			}
		})
	}
}

// (An opencode session's socket: chief_opencode_terminal_test.go.)

// TestAWorkersBareTerminalAttachesItsOneCLI: a non-chief's sessions all run in
// its pod's one CLI, so its bare Terminal attaches the primary and reads no
// session (the fake would refuse LatestOrCreateSession for it).
func TestAWorkersBareTerminalAttachesItsOneCLI(t *testing.T) {
	ft := newFakeTerminal()
	s, ts := chiefTerminalServer(t, ft)
	c, _, err := dialTerm(t, s, ts, "/agents/keen-wren/terminal/ws")
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	readUntil(t, c, "ready")
	calls, _, _, _, _ := ft.snapshot()
	if len(calls) != 1 || calls[0].lane != agents.TerminalPrimary {
		t.Fatalf("attaches %+v, want one on the primary", calls)
	}
}
