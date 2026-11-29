package agents

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// WHICH tmux SESSION A CHAT SESSION'S TERMINAL SHOWS.
//
// ccd runs one Claude Code CLI per explicit muster session (cmd/ccd/lanes.go):
// the PRIMARY CLI in tmux session `cc` (CCD_TMUX_TARGET) for every session with
// no runtime (pre-0030, and every worker's), and a LANE, tmux session
// `cc-<CCLaneID(key)>`, for a session started on the claude-code runtime —
// the chief's primary chat after a fresh primary included. An opencode session
// runs in an `opencode serve` process with no tmux pane at all.
//
// 🔴 ONE RULE, BOTH SIDES OF THE POD BOUNDARY. ccd names its lanes with
// CCLaneID and CCLaneTmuxPrefix, and muster's terminal attach targets the lane
// by the same two, so the session the Terminal view shows is the session the
// chat's turns run in. Before this, the attach always named `cc`: from a chief
// side chat (or the chief's own primary, a lane since its fresh primary) the
// Terminal showed ccd's ORIGINAL CLI, a different conversation.

// CCLaneTmuxPrefix starts a lane's tmux session name: `cc-<CCLaneID(key)>`.
// It is NOT derived from CCD_TMUX_TARGET — ccd names its lanes with this
// literal whatever the primary's target is.
const CCLaneTmuxPrefix = "cc-"

// CCLaneID is a session key's lane id in ccd: its tmux session is
// CCLaneTmuxPrefix+id, its CLI's CCD_LANE and its hooks' ?lane=. Hex, so it is
// safe in all three whatever the key holds. ccd's opencode lanes are keyed by
// the same id.
func CCLaneID(key string) string {
	sum := sha256.Sum256([]byte("ccd-lane:" + key))
	return hex.EncodeToString(sum[:6])
}

// IsCCLaneID reports whether s has CCLaneID's shape (12 lowercase hex): THE
// check, shared with ccd (a hook's ?lane=, CCD_LANE).
func IsCCLaneID(s string) bool {
	if len(s) != 12 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// TerminalLane is the lane a terminal attaches to: "" is ccd's primary CLI
// (tmux `${CCD_TMUX_TARGET:-cc}`), anything else a CCLaneID.
type TerminalLane string

// TerminalPrimary is the primary CLI's lane: what every attach named before
// sessions had lanes.
const TerminalPrimary TerminalLane = ""

// ErrNoSessionTerminal is the refusal for a chat session that runs in no
// tmux pane (an opencode session).
var ErrNoSessionTerminal = fmt.Errorf("%w: this session does not run in a terminal", ErrNoTerminal)

// SessionTerminalLane is THE answer to "which terminal shows chat session
// sess": the primary CLI for a session with no runtime (and for the retired
// "gateway" runtime, which routes as legacy: session_runtime.go), the lane of
// its key for a claude-code session, and ErrNoSessionTerminal for an opencode
// session, which runs in no tmux pane — never a fallback to the primary,
// which would show a different conversation under this session's name.
// (A real terminal for opencode chats is separate, planned work.)
func SessionTerminalLane(sess ChatSession) (TerminalLane, error) {
	switch sess.Runtime {
	case SessionRuntimeLegacy, sessionRuntimeRetiredGateway:
		return TerminalPrimary, nil
	case SessionRuntimeClaudeCode:
		if sess.SessionKey == "" {
			return "", fmt.Errorf("agents: claude-code session %d has no key to name its lane by", sess.ID)
		}
		return TerminalLane(CCLaneID(sess.SessionKey)), nil
	}
	return "", fmt.Errorf("%w (it runs on %s)", ErrNoSessionTerminal, sess.Runtime)
}

// sessionRuntimeRetiredGateway is the value the runtime column still admits
// for the removed gateway runtime (session_runtime.go): routed as legacy.
const sessionRuntimeRetiredGateway = "gateway"

// checkLane refuses a lane that is neither the primary nor a CCLaneID: it is
// put into a shell script's argv and a tmux target.
func checkLane(lane TerminalLane) error {
	if lane == TerminalPrimary || IsCCLaneID(string(lane)) {
		return nil
	}
	return fmt.Errorf("agents: terminal lane %q is not a lane id", lane)
}
