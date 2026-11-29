package agents

import (
	"errors"
	"os"
	"os/exec"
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
	// An opencode session: its lane's TUI, tmux `oc-<lane>` — the literal
	// ccd starts it as (cmd/ccd ocTUITarget), never the primary.
	lane, err := SessionTerminalLane(ChatSession{ID: 161, SessionKey: key, Runtime: SessionRuntimeOpencode})
	if err != nil || lane != "oc-d928b032d082" {
		t.Errorf("opencode: %q, %v; want oc-d928b032d082", lane, err)
	}
	if id, ok := lane.Opencode(); !ok || id != "d928b032d082" {
		t.Errorf("the opencode lane %q reads as %q, %v", lane, id, ok)
	}
	for _, sess := range []ChatSession{{ID: 5, Runtime: SessionRuntimeClaudeCode}, {ID: 6, Runtime: SessionRuntimeOpencode}} {
		if _, err := SessionTerminalLane(sess); err == nil {
			t.Errorf("a %s session with no key was given a lane", sess.Runtime)
		}
	}
	if _, err := SessionTerminalLane(ChatSession{ID: 8, SessionKey: key, Runtime: "something-new"}); !errors.Is(err, ErrNoTerminal) {
		t.Errorf("an unknown runtime: %v, want ErrNoTerminal", err)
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
	if cmd, err := TerminalCommand(KindClaudeCode, false, fixtureTag, "oc-d928b032d082"); err != nil || cmd[5] != "oc-d928b032d082" {
		t.Fatalf("an opencode lane's argv %q, %v", cmd, err)
	}
	for _, bad := range []TerminalLane{"cc", "D928B032D082", "d928b032d08", "d928b032d0822", "x; rm -rf /", "$(id)",
		"oc-", "oc", "oc-D928B032D082", "oc-d928b032d08", "oc-d928b032d082; id", "oc-$(id)", "cc-d928b032d082", "oc-oc-d928b032d082"} {
		if _, err := TerminalCommand(KindClaudeCode, true, fixtureTag, bad); err == nil {
			t.Errorf("lane %q was accepted", bad)
		}
	}
	if got, err := TerminalSizeCommand("F", "d928b032d082"); err != nil || got[len(got)-1] != "d928b032d082" {
		t.Errorf("size argv %q, %v does not name the lane", got, err)
	}
	if got, err := TerminalSizeCommand("F", "oc-d928b032d082"); err != nil || got[len(got)-1] != "oc-d928b032d082" {
		t.Errorf("an opencode lane's size argv %q, %v", got, err)
	}
	// The size query refuses what the attach refuses.
	for _, bad := range []TerminalLane{"x; rm -rf /", "$(id)", "oc-$(id)", "cc", "D928B032D082"} {
		if _, err := TerminalSizeCommand("F", bad); err == nil {
			t.Errorf("the size query took lane %q", bad)
		}
	}
}

// TestTheTargetScriptNamesEachLanesSession runs the ONE spelling of a lane's
// tmux session (terminalTargetScript, shared by the attach and the size query)
// in a real sh: the primary's target, a claude lane's `cc-<id>`, and an
// opencode lane's `oc-<id>` as it stands — never `cc-oc-<id>`.
func TestTheTargetScriptNamesEachLanesSession(t *testing.T) {
	for lane, want := range map[TerminalLane]string{
		TerminalPrimary:   "cc",
		"d928b032d082":    "cc-d928b032d082",
		"oc-d928b032d082": "oc-d928b032d082",
	} {
		cmd := exec.Command("sh", "-c", `lane=$1; `+terminalTargetScript+`printf %s "$tgt"`, "t", string(lane))
		cmd.Env = append(os.Environ(), "CCD_TMUX_TARGET=")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != want {
			t.Errorf("lane %q targets %q, want %q", lane, out, want)
		}
	}
}
