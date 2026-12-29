package mirrorhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE HOST SPAWN'S Codex HALF (docs/design/codex-first-class.md, "Starting and
// reopening"): what spawnRuntime does differently for runtime codex. It is
// Claude Code's spawn (the prompt in a 0600 file the constant wrapper reads, the
// worktree, the tag) but for three things:
//
//   - 🔴 NOTHING OF THE OWNER'S CODEX CONFIGURATION IS WRITTEN. What this one run
//     needs is on its command line (codexSpawnArgv), and holds for that run alone;
//   - Codex chooses its own conversation's id, and has one only once the prompt was
//     taken. So the host reads it from the window it started (waitCodexSession), and
//     a window still at one of Codex's startup screens is reported with none
//     (mirror.SpawnSpec.NamesSessionLate);
//   - how its turn ended is read from its session file (codexOutcomes), and it is
//     given this mirror's own MCP endpoint, whose calls are bound to this window: as
//     the session of a dispatch, it has none of the owner's powers there.

// codexBypass is the permission word of a Codex spawn
// (-agent-spawn-codex-no-sandbox, OFF by default, and never implied by
// -agent-spawn-skip-permissions): Codex's own flag for no approval and no sandbox.
// 🔴 WITHOUT THE OPT-IN NEITHER IT NOR ANY OTHER sandbox or approval word is passed:
// the run has what the owner's own Codex configuration says.
const codexBypass = "--dangerously-bypass-approvals-and-sandbox"

// codexNoUpdateScreen keeps "Update available", which waits for a key, from standing
// between the window and its first prompt.
var codexNoUpdateScreen = []string{"-c", "check_for_update_on_startup=false"}

// codexTrust is the words that trust directory dir for ONE run, so that Codex does
// not ask at its trust screen. dir is checked against hostWordRE, so it holds nothing
// TOML would read as the end of the string.
//
// Measured on 0.180.0 with a dot in the path: this form is taken, and nothing is
// written to config.toml; the dotted one (projects."<dir>".trust_level) is not.
func codexTrust(dir string) []string {
	return []string{"-c", `projects={"` + dir + `"={trust_level="trusted"}}`}
}

// codexToolsUnasked are the muster tools a started Codex runs without asking at its
// own terminal, where nobody sits: they ask the owner, or say what it is doing. Any
// other tool follows Codex's own approval setting.
var codexToolsUnasked = []string{"attention_ask", "attention_wait", "attention_cancel", "chief_ask", "track_task", "agent_report_done", "task_get"}

// codexMCP is the words that give one run this mirror's own MCP endpoint as
// `muster`, as a started Claude Code is given it (agentspawn_mcp.go); none without
// one. 🔴 THE SECRET IS ON NO COMMAND LINE: Codex runs the helper, which reads the
// secret's file, when it connects. Codex merges the table into the owner's own
// `muster` entry key by key, so every key that says where to connect and as whom is
// set here.
func codexMCP(ep *spawnMCPEndpoint) ([]string, error) {
	if ep == nil {
		return nil, nil
	}
	if !hostWordRE.MatchString(ep.URL) || !hostWordRE.MatchString(ep.SecretFile) {
		return nil, errors.New("the MCP endpoint's address or its secret's path has characters muster does not put on a command line")
	}
	// A JSON string of these characters is a TOML one too.
	helper, err := json.Marshal(`printf '{"Authorization":"Bearer %s"}' "$(cat '` + ep.SecretFile + `')"`)
	if err != nil {
		return nil, err
	}
	var tools []string
	for _, t := range codexToolsUnasked {
		tools = append(tools, t+`={approval_mode="approve"}`)
	}
	return []string{"-c", "mcp_servers." + spawnMCPServerName + `={enabled=true,url="` + ep.URL + `",http_headers={"` + mirror.MCPClientHeader + `"="` +
		mirror.SpawnRuntimeCodex + `"},http_headers_helper=` + string(helper) + `,tool_timeout_sec=660,tools={` + strings.Join(tools, ",") + `}}`}, nil
}

// codexSpawnArgv is the argv a started Codex window runs: claudeWrapper reads the
// prompt from promptFile and appends it after `--`, so the prompt is never an option
// nor a subcommand. mcp is codexMCP's words.
func codexSpawnArgv(shell, promptFile, bin, dir string, mcp []string, noSandbox bool) []string {
	argv := []string{shell, "-l", "-c", claudeWrapper, shell, promptFile, bin}
	argv = append(argv, codexNoUpdateScreen...)
	argv = append(argv, codexTrust(dir)...)
	argv = append(argv, mcp...)
	if noSandbox {
		argv = append(argv, codexBypass)
	}
	return append(argv, "--")
}

// codexBinary is the absolute codex binary a spawn or a resume runs, found as
// Claude Code's is.
func (c *Client) codexBinary(ctx context.Context) (string, error) {
	return c.serverPathBinary(ctx, "codex", c.cfg.AgentSpawn.CodexBin)
}

// codexOff is why this host can start no Codex and reopen none, "" when it can: the
// binary, and a proc filesystem to see its windows by (macOS has none).
func (c *Client) codexOff(ctx context.Context) string {
	t, ok := tmuxOf(c.cfg.Backend)
	if !ok {
		return "no tmux backend"
	}
	if _, err := os.Stat(filepath.Join(t.Claude.proc(), "self", "fd")); err != nil {
		return "Codex windows are not recognised on a machine without /proc"
	}
	if _, err := c.codexBinary(ctx); err != nil {
		return err.Error()
	}
	return ""
}

// errCodexEnded: the window of a started Codex was gone before it had a
// conversation.
var errCodexEnded = errors.New("codex ended as soon as it started: run it once in a terminal on this machine to see why (its configuration may not accept muster's settings)")

// waitCodexSession is the conversation the Codex in window win shows, once its
// process has one; "" when none came within the bind wait (it is at a startup
// screen), errCodexEnded when the window closed.
func (c *Client) waitCodexSession(ctx context.Context, win string) (string, error) {
	wl, ok := WindowListerOf(c.cfg.Backend)
	if !ok {
		return "", nil
	}
	wait := c.cfg.AgentSpawn.BindWait
	if wait <= 0 {
		wait = openCodeBindWait
	}
	bctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	missing := 0
	for {
		lctx, lcancel := context.WithTimeout(bctx, 10*time.Second)
		ws, err := wl.Windows(lctx)
		lcancel()
		if err == nil {
			listed := false
			for _, w := range ws {
				if w.ID != win {
					continue
				}
				listed = true
				if a := w.Agent; a != nil && a.Codex != nil && codexThreadID.MatchString(a.Gen) {
					return a.Gen, nil
				}
			}
			// Twice, so one listing read across a change is not the end of it.
			if missing++; listed {
				missing = 0
			} else if missing > 1 {
				return "", errCodexEnded
			}
		}
		select {
		case <-bctx.Done():
			return "", nil
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// codexOutcomes is how the latest turn of each of windows that the chief started,
// runs Codex and is idle ended, by window id (what TypeOutcomes carries, before
// mirror.NormalizeOutcomes): the turn's id and the last lines of its last message.
// It reads nothing: the listing has just followed each file (attach).
func (s *CodexSource) codexOutcomes(windows []WindowInfo) map[string]mirror.WindowOutcome {
	out := map[string]mirror.WindowOutcome{}
	for _, w := range windows {
		a := w.Agent
		if w.Dispatch <= 0 || a == nil || a.Codex == nil || a.Gen == "" || a.Status != mirror.StatusIdle {
			continue
		}
		s.mu.Lock()
		c := s.files[a.Transcript]
		s.mu.Unlock()
		if c == nil {
			continue
		}
		c.mu.Lock()
		if c.w != nil {
			st := c.w.State()
			if n := len(st.Turns); n > 0 && st.Turns[n-1].EndedAt > 0 {
				out[w.ID] = mirror.WindowOutcome{Mark: st.Turns[n-1].ID, Lines: mirror.OutcomeLines(st.Turns[n-1].Reply)}
			}
		}
		c.mu.Unlock()
	}
	return out
}
