package api

import (
	"net/http"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// THE CHIEF'S TERMINAL SOCKET ATTACHES THE CLI OF THE SESSION IT NAMES.
//
// The lanes are pinned as LITERALS: the live chief pod's ccd reported, when
// the bug was diagnosed (GET /healthz), exactly one claude-code lane, "d928b032d082" —
// the primary (154)'s — and opencode lanes "642036618480" (161) and
// "9244f9bca8c8" (160), while its original CLI (tmux `cc`) ran the legacy
// conversation. Before this change every attach named `cc`.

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

// TestAnOpencodeChiefSessionsTerminalSocketAttachesNothing: the operator's
// session (161) runs on opencode — no tmux pane. The socket is refused with a
// status BEFORE the upgrade and nothing is attached: never the original CLI,
// under this session's name. The claude-code primary is the control: the same
// dial with its id attaches.
func TestAnOpencodeChiefSessionsTerminalSocketAttachesNothing(t *testing.T) {
	ft := newFakeTerminal()
	s, ts := chiefTerminalServer(t, ft)
	for _, id := range []string{"161", "160"} {
		_, resp, err := dialTerm(t, s, ts, "/agents/chief/terminal/ws?session="+id)
		if err == nil {
			t.Fatalf("session %s: the socket upgraded", id)
		}
		if resp == nil || resp.StatusCode != http.StatusConflict {
			t.Fatalf("session %s: refused with %v, want 409", id, resp)
		}
	}
	if calls, _, _, _, _ := ft.snapshot(); len(calls) != 0 {
		t.Fatalf("an opencode session's socket attached %+v", calls)
	}
	c, _, err := dialTerm(t, s, ts, "/agents/chief/terminal/ws?session=154")
	if err != nil {
		t.Fatalf("control: the primary's socket: %v", err)
	}
	defer c.CloseNow()
	readUntil(t, c, "ready")
}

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
