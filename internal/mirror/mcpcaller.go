package mirror

import (
	"encoding/json"
	"slices"
	"strings"
)

// A CALLER OF muster-mirror's LOOPBACK MCP ENDPOINT, AS BOTH ENDS NAME IT
// (internal/mirrorhost's MCPProxy, internal/api's mirrored sessions' door).
//
// A Claude Code caller is named by its Claude session id, found from its pane.
// opencode's and Codex's MCP clients name no pane, so each of their requests
// carries the static header X-Muster-Client with the runtime's name
// (MCPClientRuntime), each tools/call names its session in its params
// (RuntimeSpec.CallSession), and once its host has bound that to a window the
// caller is that session's KEY (RuntimeSpec.AgentKey: "opencode:<id>",
// "codex:<id>"), which can never be read as a Claude session id.

// MCPClientHeader is the header that marks a request as an MCP client's whose
// calls name their own session.
//
// A HEADER IN THE CONFIG, NOT THE CLIENT'S OWN NAME: only initialize carries a
// client's name, and tools/list, which must already be the runtime's own, says
// nothing about who asks. The header is on every request, so nothing has to be
// remembered between them.
const MCPClientHeader = "X-Muster-Client"

// MCPUnprovenHeader marks a tools/call that names a Claude Code session by its pane,
// or a Codex one by its thread, and did not come from that session's process, as its host's kernel tells it
// (internal/mirrorhost's mcpproxy_peer.go). muster then asks the owner where it
// would not ask for Claude Code. A host that cannot check sends nothing.
const MCPUnprovenHeader = "X-Muster-Caller-Unproven"

// NamedCallRuntime is the runtime whose own MCP client a tools/call's params show it
// came from, whatever its headers say: one naming a session in them.
func NamedCallRuntime(params json.RawMessage) (RuntimeSpec, bool) {
	for _, r := range runtimes {
		if r.CallSession != nil && r.CallSession(params) != "" {
			return r, true
		}
	}
	return RuntimeSpec{}, false
}

// OpenCodeSessionMeta is the key opencode puts the calling session's id under
// in every tools/call's params._meta (packages/core/src/mcp/client.ts at
// 6ec5682): the one per-session signal it sends.
const OpenCodeSessionMeta = "ai.opencode/sessionID"

// CodexThreadMeta and CodexTurnMeta are where Codex names the calling thread
// in every tools/call's params._meta (measured on codex-cli 0.180.0):
// _meta.threadId, and _meta["x-codex-turn-metadata"].thread_id. A subagent
// calls with its own thread's id. _meta.sessionId is not read.
const (
	CodexThreadMeta = "threadId"
	CodexTurnMeta   = "x-codex-turn-metadata"
)

// callMeta is a tools/call's params._meta, nil when it has none.
func callMeta(params json.RawMessage) map[string]json.RawMessage {
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	return p.Meta
}

// jsonString is raw's value, trimmed; "" when it is anything but a string.
func jsonString(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return strings.TrimSpace(s)
}

// OpenCodeCallSession is the session a tools/call's params name under
// OpenCodeSessionMeta; "" when they name none. Whether it is believed is the
// caller resolver's decision.
func OpenCodeCallSession(params json.RawMessage) string {
	return jsonString(callMeta(params)[OpenCodeSessionMeta])
}

// CodexCallSession is the thread a tools/call's params name; "" when they name
// none, or name two different ones.
func CodexCallSession(params json.RawMessage) string {
	meta := callMeta(params)
	var turn struct {
		ThreadID json.RawMessage `json:"thread_id"`
	}
	_ = json.Unmarshal(meta[CodexTurnMeta], &turn)
	id, inTurn := jsonString(meta[CodexThreadMeta]), jsonString(turn.ThreadID)
	switch {
	case id == "":
		return inTurn
	case inTurn != "" && inTurn != id:
		return ""
	}
	return id
}

// MCPClientRuntime is the runtime an X-Muster-Client value marks a request as:
// one whose calls name their own session (RuntimeSpec.CallSession).
func MCPClientRuntime(client string) (RuntimeSpec, bool) {
	r, ok := LookupRuntime(strings.ToLower(strings.TrimSpace(client)))
	return r, ok && r.CallSession != nil
}

// MCPCallerKey is the key an MCP caller of runtime r on session id is named by,
// "" for an id the wire would not carry.
func (r RuntimeSpec) MCPCallerKey(id string) string {
	if !ValidAgentSession(id) {
		return ""
	}
	return r.AgentKey(id)
}

// AgentMCPCaller is the runtime and the bare session id of an MCP caller named
// by a runtime's session key; ok false for a Claude session id.
func AgentMCPCaller(key string) (r RuntimeSpec, id string, ok bool) {
	for _, r := range runtimes {
		if r.CallSession == nil || r.KeyPrefix == "" {
			continue
		}
		if id, ok := strings.CutPrefix(key, r.KeyPrefix); ok {
			return r, id, true
		}
	}
	return RuntimeSpec{}, "", false
}

// RunsMCPCaller reports whether w runs the mirrored session an MCP caller is
// named by — THE ONE window rule of the mirrored sessions' MCP door:
//
//   - a Claude Code session id: in the window's active pane or another of its
//     panes (a split);
//   - a runtime's session key: the session in the window's active pane, and
//     only while the runtime's binding is one a call may use (BindsCalls).
func (w Window) RunsMCPCaller(key string) bool {
	if key == "" {
		return false
	}
	if r, id, ok := AgentMCPCaller(key); ok {
		return w.Runtime == r.Name && !w.Claude && w.AgentSession == id && (r.BindsCalls == nil || r.BindsCalls(w))
	}
	return (w.Claude && w.ClaudeSession == key) || slices.Contains(w.OtherClaude, key)
}

// MCPCallerKeys is every MCP caller key w runs NOW — exactly the keys
// RunsMCPCaller accepts for w, enumerated (TestMCPCallerKeysAreRunsMCPCaller's
// relationship). What a page made from w recorded as its session
// (pages.Creator.MirrorSession) is one of these, so they are what w's pages are
// listed by (pages.SessionRef).
func (w Window) MCPCallerKeys() []string {
	var out []string
	add := func(k string) {
		if k != "" && !slices.Contains(out, k) && w.RunsMCPCaller(k) {
			out = append(out, k)
		}
	}
	if w.Claude {
		add(w.ClaudeSession)
	}
	for _, k := range w.OtherClaude {
		add(k)
	}
	if r, ok := w.Spec(); ok && w.AgentSession != "" {
		add(r.AgentKey(w.AgentSession))
	}
	return out
}

// ValidMCPCaller reports whether key can name an MCP caller at all: a Claude
// session id, or another runtime's session key.
func ValidMCPCaller(key string) bool {
	if _, id, ok := AgentMCPCaller(key); ok {
		return ValidAgentSession(id)
	}
	return ValidClaudeSession(key)
}
