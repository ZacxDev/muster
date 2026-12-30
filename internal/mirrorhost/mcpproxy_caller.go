package mirrorhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
)

// A CALLER THAT NAMES ITS OWN SESSION (docs/attention.md, "Mirrored opencode
// and Codex sessions"). opencode's and Codex's MCP clients cannot name a pane:
//
//   - opencode resolves a remote MCP server's headers ONCE, in the one
//     background service every opencode TUI on the host is a client of, so pane
//     headers would name the SERVICE's pane for every session;
//   - Codex gives a stdio MCP server neither TMUX nor any variable of its own,
//     and sends a streamable HTTP server only what its config says.
//
// Both name the calling session in every tools/call's params._meta
// (mirror.RuntimeSpec.CallSession). So their config entries send the static
// header X-Muster-Client: <runtime>, and a request carrying it — on /mcp and on
// /preview-mcp alike — is resolved by that session id instead of by pane:
//
//   - the guard's tmux-server check is not applied to it; the secret, Origin and
//     POST checks are, unchanged. Any other path is 404, marked or not;
//   - initialize and tools/list carry no session id and need none: /mcp
//     forwards them marked, so muster answers for that runtime;
//   - a tools/call is bound by ONE function both servers call (bindNamed) to the
//     ONE window of this host whose active pane shows that session, or the
//     nearest ancestor of it (a subagent calls with its own id). No session id,
//     an id no such window shows, or two windows showing it: no window, and the
//     call fails and is not forwarded. Never a pane, never a guess;
//   - /mcp forwards a bound call with that window's session KEY
//     (MCPAgentSessionHeader, "codex:<id>") and NO Claude session, and muster
//     checks the same binding again (mirror.Window.RunsMCPCaller);
//   - pane headers on a marked request are IGNORED.
//
// 🔴 A SELECTOR, NOT A CREDENTIAL. The session id is the client's own claim. It
// is believed only among THIS host's mirrored windows, behind the same per-host
// secret, so a forged id can at most act as ANOTHER of the same owner's sessions
// on this host — the reach a Claude Code caller already has by naming another
// pane. An id no window shows binds nothing. A Codex call that did not come from the
// window's own process is marked unproven, as a Claude Code one is (mcpproxy_peer.go).

// callNamer is a Runtime whose MCP client names the calling session in the call.
type callNamer interface {
	// callParents is session id's parent, its parent's, … nearest first: how a
	// subagent's call finds the window showing its root.
	callParents(p *MCPProxy, ws []WindowInfo, id string) []string
	// callBound reports whether a pane's binding to its session is one a call
	// may use: muster's own rule (mirror.RuntimeSpec.BindsCalls) on the host's
	// facts.
	callBound(a *AgentPane) bool
	// callDir is the working directory of the session pane a shows, as the
	// runtime records it: never one the call names.
	callDir(p *MCPProxy, a *AgentPane) (string, bool)
	// callProcess is the process that makes the calls of the session pane a shows,
	// which mcpproxy_peer.go then looks for at the other end; ok false when no window's
	// own process does.
	callProcess(a *AgentPane) (pid int, ok bool)
}

// callProcess: every opencode window's calls come from the one background service.
func (openCodeRuntime) callProcess(*AgentPane) (int, bool) { return 0, false }

// callProcess: Codex makes its calls itself, a subagent's too (measured on 0.180.0).
func (codexRuntime) callProcess(a *AgentPane) (int, bool) { return a.PID, true }

func (openCodeRuntime) callParents(p *MCPProxy, _ []WindowInfo, id string) []string {
	if p.OpenCodeAncestors == nil {
		return nil
	}
	return p.OpenCodeAncestors(id)
}

func (openCodeRuntime) callBound(a *AgentPane) bool { return boundOpenCode(a) }

// callDir is what the host's opencode server records for the session. Not the
// TUI's cwd: a TUI started with a directory argument runs its session there.
func (openCodeRuntime) callDir(p *MCPProxy, a *AgentPane) (string, bool) {
	if p.OpenCodeDirectory == nil {
		return "", false
	}
	return p.OpenCodeDirectory(a.Gen)
}

// callParents follows the parents the subagents' own session files name, among
// the files a window's Codex process holds open.
func (codexRuntime) callParents(_ *MCPProxy, ws []WindowInfo, id string) []string {
	parent := map[string]string{}
	for _, w := range ws {
		if w.Agent != nil && w.Agent.Codex != nil {
			for sub, of := range w.Agent.Codex.Parents {
				parent[sub] = of
			}
		}
	}
	var out []string
	for cur := parent[id]; cur != "" && len(out) < maxCallParents; cur = parent[cur] {
		out = append(out, cur)
	}
	return out
}

// callBound: a Codex pane's session is one its own process holds the file of.
func (codexRuntime) callBound(*AgentPane) bool { return true }

// callDir is the directory the session's own file says it started in. Not the
// process's: `codex -C <dir>` works there without going there.
func (codexRuntime) callDir(_ *MCPProxy, a *AgentPane) (string, bool) {
	if a.Codex == nil {
		return "", false
	}
	return a.Codex.Cwd, true
}

// maxCallParents bounds how far up a child session's parents the window is
// looked for (a cycle included).
const maxCallParents = 8

// namedRuntime is the runtime whose client sent r, when it is one that names
// its own session; ok false for a caller found by its pane.
func namedRuntime(r *http.Request) (mirror.RuntimeSpec, callNamer, bool) {
	spec, ok := mirror.MCPClientRuntime(r.Header.Get(MCPClientHeader))
	if !ok {
		return mirror.RuntimeSpec{}, nil, false
	}
	rt, _ := runtimeNamed(spec.Name)
	n, ok := rt.(callNamer)
	return spec, n, ok
}

// NamesItsSession reports whether r is marked as a runtime's whose calls name
// their own session (X-Muster-Client: opencode, or codex).
func NamesItsSession(r *http.Request) bool {
	_, _, ok := namedRuntime(r)
	return ok
}

// bindNamed is THE ONE binding of a marked caller, for both servers
// (CallerWindow for the preview tools, caller for muster's): the window of this
// host showing spec's session sid — or, when none shows it, the nearest of its
// ancestors that one shows.
// 🔴 FAILS CLOSED: no id, an id no window shows, or a session two windows show
// is an error, never a fallback.
func (p *MCPProxy) bindNamed(ctx context.Context, spec mirror.RuntimeSpec, rt callNamer, sid string) (WindowInfo, error) {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return WindowInfo{}, fmt.Errorf("this %s call names no session (%s), so its window is unknown", spec.Kind, spec.CallSessionField)
	}
	if p.Windows == nil {
		return WindowInfo{}, fmt.Errorf("this host cannot resolve a session of %s", spec.Kind)
	}
	ws, err := p.Windows.Windows(ctx)
	if err != nil {
		return WindowInfo{}, fmt.Errorf("list windows: %w", err)
	}
	ids := []string{sid}
	for _, a := range rt.callParents(p, ws, sid) {
		if len(ids) > maxCallParents {
			break
		}
		ids = append(ids, a)
	}
	unbound := ""
	for _, id := range ids {
		var found []WindowInfo
		for _, w := range ws {
			a := w.Agent
			if a == nil || a.Runtime != spec.Name || a.Gen != id {
				continue
			}
			if !rt.callBound(a) {
				unbound = w.ID
				continue
			}
			found = append(found, w)
		}
		switch len(found) {
		case 0:
		case 1:
			return found[0], nil
		default:
			names := make([]string, len(found))
			for i, w := range found {
				names[i] = w.ID
			}
			return WindowInfo{}, fmt.Errorf("%s session %s is shown in %d windows (%s), so which one called is unknown", spec.Kind, strconv.Quote(id), len(found), strings.Join(names, ", "))
		}
	}
	if unbound != "" {
		return WindowInfo{}, fmt.Errorf("window %s shows %s session %s, but its binding is not verified (muster does not send to it either)", unbound, spec.Kind, strconv.Quote(sid))
	}
	return WindowInfo{}, fmt.Errorf("%s session %s is in no window this host mirrors", spec.Kind, strconv.Quote(sid))
}

// mcpCaller is a tools/call's caller, bound to a window of this host.
type mcpCaller struct {
	// client is what the caller's requests are marked with upstream
	// (MCPClientHeader): its runtime's name, "" for Claude Code.
	client string
	// key names its session to muster: a Claude session id, or its runtime's
	// session key.
	key    string
	window WindowInfo
	// unproven: it is not in the process of the session it names
	// (mcpproxy_peer.go).
	unproven bool
}

// header names c to muster on h.
func (c mcpCaller) header(h http.Header) {
	if c.unproven {
		h.Set(mirror.MCPUnprovenHeader, "1")
	}
	if c.client == "" {
		h.Set(MCPSessionHeader, c.key)
		return
	}
	h.Set(MCPClientHeader, c.client)
	h.Set(MCPAgentSessionHeader, c.key)
}

// caller binds the tools/call body to the window its caller is in: by the
// session it names (a marked caller), or by its pane's Claude Code session.
func (p *MCPProxy) caller(r *http.Request, body []byte) (mcpCaller, error) {
	var call struct {
		Params json.RawMessage `json:"params"`
	}
	_ = json.Unmarshal(body, &call)
	spec, rt, named := namedRuntime(r)
	if !named {
		// 🔴 opencode or Codex, without its marker: its pane headers, if it has
		// any, can be a Claude Code window's (opencode's one service can have been
		// started in one), so it is refused, never taken for that session.
		if spec, ok := mirror.NamedCallRuntime(call.Params); ok {
			return mcpCaller{}, fmt.Errorf("this call is %s's, but its entry for muster does not say so: add the header %s: %s to it", spec.Kind, MCPClientHeader, spec.Name)
		}
		pane, w, err := p.callerClaude(r.Context(), r)
		if err != nil {
			return mcpCaller{}, err
		}
		return mcpCaller{key: pane.Gen, window: w, unproven: p.peerOf(r, pane.PID) == peerNotFound}, nil
	}
	w, err := p.bindNamed(r.Context(), spec, rt, spec.CallSession(call.Params))
	if err != nil {
		return mcpCaller{}, err
	}
	key := spec.MCPCallerKey(w.Agent.Gen)
	if key == "" {
		return mcpCaller{}, fmt.Errorf("%s session %s is not a session id muster accepts", spec.Kind, strconv.Quote(w.Agent.Gen))
	}
	pid, own := rt.callProcess(w.Agent)
	return mcpCaller{client: spec.Name, key: key, window: w, unproven: own && p.peerOf(r, pid) == peerNotFound}, nil
}

// callerRoot is the working directory of c's session — the ONE directory a file
// its call names is resolved in, whatever the tool — or why it cannot be read.
//
// 🔴 THE BOUND SESSION'S, NEVER THE CALL'S CLAIM: a Claude Code process's cwd,
// read again from the pane the request names, or what a marked caller's runtime
// records for the session its WINDOW shows (callDir), so a subagent's call reads
// its root's directory.
func (p *MCPProxy) callerRoot(r *http.Request, c mcpCaller) (string, string) {
	if spec, rt, named := namedRuntime(r); named {
		dir, ok := "", false
		if c.window.Agent != nil {
			dir, ok = rt.callDir(p, c.window.Agent)
		}
		if !ok || !filepath.IsAbs(dir) {
			return "", fmt.Sprintf("this host cannot read the working directory of %s session %s, so the files it names cannot be found; call without them",
				spec.Kind, strconv.Quote(mirror.SessionIDOf(c.key)))
		}
		return dir, ""
	}
	pane, _, err := p.callerClaude(r.Context(), r)
	if err != nil {
		return "", err.Error()
	}
	if pane.Gen != c.key {
		return "", "the calling session changed while the call was bound; call again"
	}
	root, ok := p.cwdOf(pane.PID)
	if !ok || root == "" {
		return "", fmt.Sprintf("cannot read the working directory of this session's Claude Code process (%d), so the files it names cannot be found; call without them", pane.PID)
	}
	return root, ""
}

// codexClientName is what Codex's MCP client calls itself at initialize.
const codexClientName = "codex-mcp-client"

// errUnmarkedCodex refuses Codex connecting without its marker: its calls could
// only be refused, one by one, for naming no pane.
var errUnmarkedCodex = errors.New(`muster cannot tell which Codex session is calling: add http_headers = { "` + MCPClientHeader + `" = "codex" } to this server in Codex's config.toml`)

// unmarkedCodex reports whether an initialize's params are Codex's, on a request
// without its marker.
func unmarkedCodex(r *http.Request, params json.RawMessage) bool {
	var p struct {
		ClientInfo struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
	}
	return json.Unmarshal(params, &p) == nil && p.ClientInfo.Name == codexClientName && !NamesItsSession(r)
}
