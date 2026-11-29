package agents

import "strings"

// AN OPENCODE CHAT'S TERMINAL: THE WIRE BETWEEN MUSTER AND CCD.
//
// An opencode chief chat runs in an `opencode serve` of its own in the chief's
// pod (cmd/ccd/opencode.go). Its Terminal view is the opencode TUI attached to
// that server, in tmux session OpencodeTerminalLane(key), which ccd starts
// when muster asks (OpencodeTerminalPath) and stops with the lane, or after a
// grace period with nobody attached. The operator can type into it, so the
// session has TWO WRITERS: ccd's turns, and turns typed in the TUI. ccd keeps
// its own turns' answers to its own turn, and hands muster every turn typed in
// the TUI (OpencodeTerminalTurnsPath) so the chat log keeps up with the
// Terminal.
//
// One definition of the wire, used by both sides (cmd/ccd imports this
// package).

const (
	// OpencodeTerminalPath (POST, the turn bearer, HeaderOCSession and
	// HeaderOCModel): ccd makes sure the session's lane runs and its TUI is up
	// in tmux, and answers OpencodeTerminal. A ccd that predates it answers
	// 404 (ErrOpencodeTerminalUnsupported).
	OpencodeTerminalPath = "/v1/opencode/terminal"
	// OpencodeTerminalTurnsPath (GET, the turn bearer, HeaderOCSession; query
	// OpencodeTurnsAfter): the turns typed in the session's TUI, as
	// OpencodeTerminalTurns.
	OpencodeTerminalTurnsPath = "/v1/opencode/turns"
	// OpencodeTurnsAfter is the query parameter naming the newest turn muster
	// already has (OpencodeTerminalTurn.ID): only turns listed after it in the
	// session are answered (by place, not by comparing ids).
	OpencodeTurnsAfter = "after"
	// OpencodeTerminalVersion is the version both answers carry.
	OpencodeTerminalVersion = 1
)

// MUSTER'S TOOLS, AS EACH RUNTIME SPELLS THEM: Claude Code names an MCP
// server's tool mcp__<server>__<tool>, opencode <server>_<tool> (cmd/ccd
// opencode.go), and a gateway chief's in-process call is bare. ONE rule for
// every reader below internal/ui (internal/ui MusterToolIs delegates here).
const (
	ClaudeCodeMusterPrefix = "mcp__muster__"
	OpenCodeMusterPrefix   = "muster_"
)

// MusterToolIs reports whether name is muster's tool base in any runtime's
// spelling (bare, Claude Code's or opencode's).
func MusterToolIs(name, base string) bool {
	return name == base || name == ClaudeCodeMusterPrefix+base || name == OpenCodeMusterPrefix+base
}

// MusterToolTrim is name without its runtime's muster prefix (unchanged when
// it has none).
func MusterToolTrim(name string) string {
	for _, p := range []string{ClaudeCodeMusterPrefix, OpenCodeMusterPrefix} {
		if base, ok := strings.CutPrefix(name, p); ok {
			return base
		}
	}
	return name
}

// OpencodeTerminal is ccd's answer on OpencodeTerminalPath.
type OpencodeTerminal struct {
	Version int `json:"version"`
	// Tmux is the TUI's tmux session (OpencodeTerminalLane of the key).
	Tmux string `json:"tmux"`
	// Started: this call started the TUI (false: it was already running).
	Started bool `json:"started"`
}

// OpencodeTerminalTurns is ccd's answer on OpencodeTerminalTurnsPath.
type OpencodeTerminalTurns struct {
	Version int `json:"version"`
	// Running: the lane's server is running a turn in this session now.
	Running bool `json:"running"`
	// Lane: the session's lane is running at all. false: nothing can have
	// been typed since (no TUI without its lane), and Turns is empty.
	Lane  bool                   `json:"lane"`
	Turns []OpencodeTerminalTurn `json:"turns"`
}

// OpencodeTerminalTurn is one turn typed in the TUI: its user message and
// what the model answered it with.
type OpencodeTerminalTurn struct {
	// ID is opencode's id of the turn's user message: muster asks for the
	// turns after the newest it has stored (OpencodeTurnsAfter).
	ID   string `json:"id"`
	Text string `json:"text"`
	// Done: the turn has ended (an idle record, or the next message, follows
	// it). Muster stores only done turns.
	Done  bool                   `json:"done"`
	Parts []OpencodeTerminalPart `json:"parts"`
}

// OpencodeTerminalPart is one part of a terminal turn's answer.
type OpencodeTerminalPart struct {
	// Kind is "text" or "tool_call".
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
	// ToolID, ToolName and Input (its raw JSON arguments): a tool_call's.
	ToolID   string `json:"toolId,omitempty"`
	ToolName string `json:"toolName,omitempty"`
	Input    string `json:"input,omitempty"`
}
