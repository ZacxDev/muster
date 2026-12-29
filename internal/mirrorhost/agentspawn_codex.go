package mirrorhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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
// 🔴 WITHOUT THE OPT-IN the run has what the owner's own Codex configuration says, or
// Codex's defaults (codexLimits), and nothing a repository says (codexTrust).
const codexBypass = "--dangerously-bypass-approvals-and-sandbox"

// codexNoUpdateScreen keeps "Update available", which waits for a key, from standing
// between the window and its first prompt.
var codexNoUpdateScreen = []string{"-c", "check_for_update_on_startup=false"}

// 🔴 WHAT TRUST LETS IN. In a trusted directory Codex reads .codex there and in every
// directory above it up to the repository's root: configuration laid over the owner's
// (sandbox_mode, approval_policy, permission profiles, mcp_servers, whose commands it
// runs at once), hooks and command rules. That is the repository's word, or a
// contributor's whose branch is checked out, so muster trusts no directory that has a
// .codex. It does not ask what is in one: a setting Codex adds later counts too.
//
// Untrusted is said outright, not left out, because a worktree without its own entry
// has the trust the owner gave the repository. Codex then waits at its "Folder access"
// screen, and opened there it reads none of it, nor AGENTS.md. No flag of 0.180.0 opens
// an interactive session past that screen, so a directory without .codex is trusted at
// a start: that lets in AGENTS.md and nothing else.

// codexProjectDir is the directory Codex reads a repository's own settings from.
const codexProjectDir = ".codex"

// codexAsksFirst tells whoever started the agent why it waits.
const codexAsksFirst = "this repository has its own Codex settings (" + codexProjectDir + "), which can start commands and lift Codex's limits, " +
	"so muster does not trust them: Codex waits in its window until you open the folder there, restricted"

// codexTrust is the words that give each of dirs a trust level for ONE run. Each is
// checked against hostWordRE, so it holds nothing TOML would read as the end of the
// string.
//
// Measured on 0.180.0 with a dot in the path: this form is taken, and nothing is
// written to config.toml; the dotted one (projects."<dir>".trust_level) is not.
func codexTrust(level string, dirs ...string) []string {
	var es []string
	for _, d := range dirs {
		es = append(es, `"`+d+`"={trust_level="`+level+`"}`)
	}
	return []string{"-c", "projects={" + strings.Join(es, ",") + "}"}
}

// codexProject is the directories Codex may read a project's settings from when it
// runs in cwd, somewhere below root (excluded), and whether one has any. cwd is walked
// as written and as resolved: Codex matches either. What cannot be read counts as
// having some.
func codexProject(root, cwd string) (dirs []string, has bool) {
	for _, d := range []string{filepath.Clean(cwd), realOrClean(cwd)} {
		for ; ; d = filepath.Dir(d) {
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
				if _, err := os.Lstat(filepath.Join(d, codexProjectDir)); !errors.Is(err, os.ErrNotExist) {
					has = true
				}
			}
			if up := filepath.Dir(d); up == d || up == root || !pathWithin(up, root) {
				break
			}
		}
	}
	return dirs, has
}

// codexSystemDir holds the machine's own Codex configuration.
const codexSystemDir = "/etc/codex"

var (
	codexSandboxLine  = regexp.MustCompile(`^\s*sandbox_mode\s*=\s*"(read-only|workspace-write)"\s*(#.*)?$`)
	codexApprovalLine = regexp.MustCompile(`^\s*approval_policy\s*=\s*"(on-request)"\s*(#.*)?$`)
)

// codexLimits is the words that put the owner's sandbox and approval setting (home's
// config.toml) above any configuration a project has, and for one they left unset, in a
// directory muster trusts for the run, Codex's default there. In any other Codex's own
// default can be stricter (it asks more in an untrusted one), so none is passed. 🔴 NEVER LOOSER THAN THE OWNER'S: only a plain top-level line muster can
// read for certain is repeated, and only a setting named nowhere gets its default. For
// anything else (a profile, permissions, a machine's own configuration, no file) no
// word is passed, and Codex reads the owner's configuration itself.
func codexLimits(home, system string, trusted bool) []string {
	if _, err := os.Lstat(system); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSuffix(l, "\r"); !strings.HasPrefix(strings.TrimSpace(l), "#") {
			lines = append(lines, l)
		}
	}
	text := strings.Join(lines, "\n")
	if strings.Contains(text, "permission") || strings.Contains(text, "profile") {
		return nil
	}
	var out []string
	for _, k := range []struct {
		key, unset string
		line       *regexp.Regexp
	}{{"sandbox_mode", "workspace-write", codexSandboxLine}, {"approval_policy", "on-request", codexApprovalLine}} {
		v := ""
		switch strings.Count(text, k.key) {
		case 0:
			if trusted {
				v = k.unset
			}
		case 1:
			for _, l := range lines {
				if strings.HasPrefix(strings.TrimSpace(l), "[") {
					break // a table's own key
				}
				if m := k.line.FindStringSubmatch(l); m != nil {
					v = m[1]
				}
			}
		}
		if v != "" {
			out = append(out, "-c", k.key+`="`+v+`"`)
		}
	}
	return out
}

// codexKeepSandbox is the sandbox of a Codex muster starts for itself (the chief, an
// officer, an update agent) whose owner's own Codex has none: 🔴 it keeps one, whatever
// that configuration says, unless this host's opt-in (codexBypass) takes it away. An agent
// the chief starts follows the owner's configuration (codexLimits).
var codexKeepSandbox = []string{"--sandbox", "workspace-write"}

// codexStandingLimits is limits, codexLimits's words, for such a Codex. Only a
// configuration that turns the sandbox off, or one that could not be read, is overruled:
// any other may be stricter than what would replace it.
func codexStandingLimits(limits []string, home, system string) []string {
	files := []string{filepath.Join(home, "config.toml")}
	if more, err := filepath.Glob(filepath.Join(system, "*.toml")); err == nil {
		files = append(files, more...)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || strings.Contains(string(b), "danger") {
			return append(slices.Clone(limits), codexKeepSandbox...)
		}
	}
	return limits
}

// codexToolsUnasked are the muster tools a started Codex runs without asking at its
// own terminal, where nobody sits: they ask the owner, or say what it is doing. Any
// other tool follows Codex's own approval setting.
var codexToolsUnasked = []string{"attention_ask", "attention_wait", "attention_cancel", "chief_ask", "track_task", "agent_report_done", "task_get"}

// codexMCP is the words that give one run of kind this mirror's own MCP endpoint as
// `muster`, as a started Claude Code is given it (agentspawn_mcp.go); none without
// one. The chief and an officer run every one of its tools without Codex's own
// question: muster serves them their own set, and decides each call itself. 🔴 THE SECRET IS ON NO COMMAND LINE: Codex runs the helper, which reads the
// secret's file, when it connects. Codex merges the table into the owner's own
// `muster` entry key by key, so every key that says where to connect and as whom is
// set here.
func codexMCP(ep *spawnMCPEndpoint, kind string) ([]string, error) {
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
	headers, unasked := `"`+mirror.MCPClientHeader+`"="`+mirror.SpawnRuntimeCodex+`"`, `tools={`+strings.Join(tools, ",")+`}`
	if codexServesOwnTools(kind) {
		unasked = `default_tools_approval_mode="approve"`
	}
	if kind == mirror.SpawnKindOfficer {
		headers += `,"` + mirror.MCPSpawnKindHeader + `"="` + mirror.SpawnKindOfficer + `"`
	}
	return []string{"-c", "mcp_servers." + spawnMCPServerName + `={enabled=true,url="` + ep.URL + `",http_headers={` + headers +
		`},http_headers_helper=` + string(helper) + `,tool_timeout_sec=660,` + unasked + `}`}, nil
}

// codexServesOwnTools reports whether a spawn of kind is one muster serves a set of
// tools of its own: the chief, an officer's instance.
func codexServesOwnTools(kind string) bool {
	return kind == mirror.SpawnKindChief || kind == mirror.SpawnKindOfficer
}

// 🔴 MUSTER'S SERVER ALONE. The chief reads text from outside, so every MCP server it
// has is reachable by a prompt injection (agentspawn_mcp.go, "THE CHIEF GETS MUSTER
// ONLY"), and an officer starts lean. Claude Code has --strict-mcp-config for it. Codex
// has nothing: a server on its command line is merged into the owner's configuration.
// So this host asks Codex itself which servers it would load, turns each other one off
// for the run, and asks again with the very words the run gets. It fails closed: an
// answer that cannot be read, or still names another server, refuses the start.

// codexNoExtras turns off what brings servers of its own: plugins, ChatGPT's apps, and
// a skill's offer to install one.
var codexNoExtras = []string{"--disable", "plugins", "--disable", "apps", "--disable", "skill_mcp_dependency_install"}

// codexNoDaemon keeps the window's Codex a process of its own where the owner runs
// Codex's shared server: the window's session and its MCP calls are found by that
// process (codex_bind.go, mcpproxy_peer.go).
const codexNoDaemon = "--no-daemon"

// codexEnvCommand sets the run's CODEX_HOME before Codex.
const codexEnvCommand = "env"

// codexServerName is an MCP server's name that can stand in a TOML key as it is.
var codexServerName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// errCodexServers refuses a start that would load another server.
var errCodexServers = errors.New("muster could not make sure that Codex here would load muster's own tools and no other server's: " +
	"check `codex mcp list` on this machine")

// codexMusterAlone is mcp, the words that give a run muster's server, with those that
// leave it the only one.
func (c *Client) codexMusterAlone(ctx context.Context, bin string, mcp []string) ([]string, error) {
	others, err := c.codexServers(ctx, bin, append(slices.Clone(codexNoExtras), mcp...))
	if err != nil {
		return nil, err
	}
	words := slices.Clone(codexNoExtras)
	var off []string
	for _, name := range others {
		if !codexServerName.MatchString(name) {
			return nil, errCodexServers
		}
		off = append(off, name+"={enabled=false}")
	}
	if len(off) > 0 {
		words = append(words, "-c", "mcp_servers={"+strings.Join(off, ",")+"}")
	}
	words = append(words, mcp...)
	left, err := c.codexServers(ctx, bin, words)
	if err != nil || len(left) > 0 {
		return nil, errors.Join(errCodexServers, err)
	}
	return words, nil
}

// codexAskEnv is what a Codex this host only asks something runs with: where its files
// are, and the PATH a window has, since an npm install's codex is a script. Nothing of
// muster-mirror's own settings, which hold its token.
func (c *Client) codexAskEnv(ctx context.Context) []string {
	path := "/usr/bin:/bin"
	if t, ok := tmuxOf(c.cfg.Backend); ok {
		if p, err := c.tmuxServerPath(ctx, t); err == nil && p != "" {
			path = p
		}
	}
	home, _ := os.UserHomeDir()
	return []string{"HOME=" + home, "CODEX_HOME=" + c.codexHome(), "PATH=" + path}
}

// codexServers is the MCP servers beside muster's that a Codex run with words would
// load, by Codex's own word. An answer without muster's is an error.
func (c *Client) codexServers(ctx context.Context, bin string, words []string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append(slices.Clone(words), "mcp", "list", "--json")...)
	cmd.Dir, cmd.Env = c.codexHome(), c.codexAskEnv(ctx)
	// Where the window will run, so that a project's servers around it are seen.
	if d := c.spawnDir(); os.MkdirAll(d, 0o700) == nil {
		cmd.Dir = d
	}
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, errCodexServers
	}
	var all []struct {
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
	}
	if json.Unmarshal(out, &all) != nil {
		return nil, errCodexServers
	}
	var others []string
	muster := false
	for _, s := range all {
		switch {
		case s.Enabled == nil:
			return nil, errCodexServers // not the answer this was written for
		case s.Name == spawnMCPServerName:
			muster = *s.Enabled
		case *s.Enabled:
			others = append(others, s.Name)
		}
	}
	if !muster {
		return nil, errCodexServers
	}
	return others, nil
}

// codexLogin is whether the Codex at bin is signed in, by its own `login status`: its
// exit status and one sentence are read, and nothing of the answer is kept.
func (c *Client) codexLogin(ctx context.Context, bin string) string {
	ctx, cancel := context.WithTimeout(ctx, claudeAuthTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "login", "status")
	cmd.Dir, cmd.Env = c.codexHome(), c.codexAskEnv(ctx)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err == nil {
		return mirror.LoginYes
	}
	// Another provider needs no sign-in of Codex's.
	conf, cerr := os.ReadFile(filepath.Join(c.codexHome(), "config.toml"))
	if !strings.Contains(string(out), "Not logged in") || (cerr != nil && !errors.Is(cerr, os.ErrNotExist)) || strings.Contains(string(conf), "model_provider") {
		return mirror.LoginUnknown
	}
	return mirror.LoginNo
}

// codexSpawnArgv is the argv a started Codex window runs: claudeWrapper reads the
// prompt from promptFile and appends it after `--`, so the prompt is never an option
// nor a subcommand. cmd is what runs Codex. mcp is codexMCP's words, trust codexTrust's, limits codexLimits's,
// which the opt-in replaces.
func codexSpawnArgv(shell, promptFile string, cmd, trust, mcp, limits []string, noSandbox bool) []string {
	argv := append([]string{shell, "-l", "-c", claudeWrapper, shell, promptFile}, cmd...)
	argv = append(argv, codexNoUpdateScreen...)
	argv = append(argv, trust...)
	argv = append(argv, mcp...)
	if noSandbox {
		argv = append(argv, codexBypass)
	} else {
		argv = append(argv, limits...)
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
