package agents

import (
	"errors"
	"testing"
)

// TestCCLaneIDIsCcdsLaneOfTheLiveKeys pins the lane ids of the live chief's
// session keys as LITERALS, each cross-checked against the live chief pod's
// ccd when the bug was diagnosed (GET /healthz listed exactly these lanes): a change to
// the rule would attach the Terminal to a tmux session ccd never made.
func TestCCLaneIDIsCcdsLaneOfTheLiveKeys(t *testing.T) {
	for key, want := range map[string]string{
		"agent:chief:webchat:1794631028366043016": "d928b032d082", // the primary, a claude-code lane
		"agent:chief:webchat:1795911134435892133": "642036618480", // opencode lane (session 161)
		"agent:chief:webchat:1795560103695715423": "9244f9bca8c8", // opencode lane (session 160)
	} {
		if got := CCLaneID(key); got != want {
			t.Errorf("CCLaneID(%q) = %q, want %q", key, got, want)
		}
	}
}

// TestSessionTerminalLaneByRuntime: the primary CLI for a session with no
// runtime, the key's lane for a claude-code session, and a refusal — never
// the primary — for a runtime that runs in no tmux pane.
func TestSessionTerminalLaneByRuntime(t *testing.T) {
	key := "agent:chief:webchat:1794631028366043016"
	if lane, err := SessionTerminalLane(ChatSession{ID: 92, SessionKey: "agent:chief:webchat"}); err != nil || lane != TerminalPrimary {
		t.Errorf("legacy: %q, %v; want the primary", lane, err)
	}
	if lane, err := SessionTerminalLane(ChatSession{ID: 154, SessionKey: key, Runtime: SessionRuntimeClaudeCode}); err != nil || lane != "d928b032d082" {
		t.Errorf("claude-code: %q, %v; want d928b032d082", lane, err)
	}
	// The retired gateway runtime routes as legacy (session_runtime.go): the
	// primary CLI, as its turns do.
	if lane, err := SessionTerminalLane(ChatSession{ID: 7, SessionKey: key, Runtime: "gateway"}); err != nil || lane != TerminalPrimary {
		t.Errorf("gateway: %q, %v; want the primary", lane, err)
	}
	lane, err := SessionTerminalLane(ChatSession{ID: 161, SessionKey: key, Runtime: SessionRuntimeOpencode})
	if !errors.Is(err, ErrNoSessionTerminal) || !errors.Is(err, ErrNoTerminal) || lane != "" {
		t.Errorf("opencode: %q, %v; want ErrNoSessionTerminal and no lane", lane, err)
	}
	if _, err := SessionTerminalLane(ChatSession{ID: 5, Runtime: SessionRuntimeClaudeCode}); err == nil {
		t.Error("a claude-code session with no key was given a lane")
	}
}

// TestTheTerminalCommandNamesTheLane: the lane is the argv element after the
// tag (the e2e fake and the script read it there), the read-only flag stays
// LAST, and a lane that is not a lane id is refused — it reaches a shell
// script and a tmux target.
func TestTheTerminalCommandNamesTheLane(t *testing.T) {
	cmd, err := TerminalCommand(KindClaudeCode, true, fixtureTag, "d928b032d082")
	if err != nil {
		t.Fatal(err)
	}
	if len(cmd) != 7 || cmd[4] != string(fixtureTag) || cmd[5] != "d928b032d082" || cmd[6] != TerminalReadOnlyFlag {
		t.Fatalf("argv %q", cmd)
	}
	if cmd, _ := TerminalCommand(KindClaudeCode, false, fixtureTag, TerminalPrimary); len(cmd) != 6 || cmd[5] != "" {
		t.Fatalf("primary rw argv %q", cmd)
	}
	for _, bad := range []TerminalLane{"cc", "D928B032D082", "d928b032d08", "d928b032d0822", "x; rm -rf /", "$(id)"} {
		if _, err := TerminalCommand(KindClaudeCode, true, fixtureTag, bad); err == nil {
			t.Errorf("lane %q was accepted", bad)
		}
	}
	if got := TerminalSizeCommand("F", "d928b032d082"); got[len(got)-1] != "d928b032d082" {
		t.Errorf("size argv %q does not name the lane", got)
	}
}
