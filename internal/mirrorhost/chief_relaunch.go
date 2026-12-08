package mirrorhost

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE CHIEF'S WINDOW RESTARTED IN PLACE ON ANOTHER CLAUDE ACCOUNT
// (mirror.AgentSpawnReq.Relaunch; internal/api chief_limit_host.go).
//
// When the chief's window hits its Claude account's usage limit, muster picks
// another of its owner's accounts and asks this host to restart the chief on
// it. The restart keeps everything the conversation needs:
//
//   - THE SAME WINDOW AND PANE (tmux respawn-pane), so its id, its
//     @muster-dispatch tag and muster's spawn record stay true, and the chief
//     tools stay bound to it;
//   - THE SAME SCRATCH DIRECTORY, so `claude --resume <session>` finds the
//     conversation (Claude Code keeps a conversation under its directory);
//   - THE SAME MCP WORDS as the chief's spawn (strict, this mirror's endpoint).
//
// What changes is the account: the credential travels as a 0600 file the
// constant wrapper reads into CLAUDE_CODE_OAUTH_TOKEN and deletes before
// claude starts (claudeMCPCredWrapper), never an argv word.
//
// 🔴 ONLY THE CHIEF'S OWN WINDOW, PROVEN HERE. spawnAgentSteps admitted the
// request only as a chief (ChiefSpawnPreface), scratch, claude, with a valid
// session to resume, and counted it against -agent-spawn-rate like any chief
// spawn (so a failover loop is bounded by this host's own limit). This
// function then requires exactly ONE window of the `agents` session tagged
// with the dispatch (its own tag, never an inherited one), whose pane runs in
// that dispatch's scratch directory: a window this host started for that
// dispatch as a scratch spawn. Anything else is refused and nothing is killed.

// relaunchChief restarts the chief's window of dispatch in place, resuming
// req.Resume on req.Credential with req.Prompt as its next message.
func (c *Client) relaunchChief(ctx context.Context, h *hostSide, dispatch int64, req mirror.AgentSpawnReq, mcpEP *spawnMCPEndpoint) (mirror.AgentSpawned, error) {
	sc := c.cfg.AgentSpawn
	t, ok := tmuxOf(c.cfg.Backend)
	if !ok {
		return mirror.AgentSpawned{}, refuseSpawn(mirror.SpawnUnavailable, "no tmux backend")
	}
	if mcpEP == nil {
		return mirror.AgentSpawned{}, refuseSpawn(mirror.SpawnUnavailable, "%s", spawnChiefNoMCP)
	}
	dir := filepath.Join(c.spawnDir(), scratchDirName, strconv.FormatInt(dispatch, 10))
	win, pane, err := chiefWindowOf(ctx, t, dispatch)
	if err != nil {
		return mirror.AgentSpawned{}, err
	}
	if cwd, err := t.run(ctx, "display-message", "-p", "-t", pane, "#{pane_current_path}"); err != nil || realOrClean(strings.TrimSpace(cwd)) != realOrClean(dir) {
		return mirror.AgentSpawned{}, refuseSpawn(mirror.SpawnFailed, "the window tagged with this dispatch is not in its scratch directory")
	}
	bin, err := c.claudeBinary(ctx)
	if err != nil {
		return mirror.AgentSpawned{}, refuseSpawn(mirror.SpawnUnavailable, "claude not found")
	}
	nsPrefix := ""
	if ns := c.spawnNamespace(); ns != "" {
		nsPrefix = ns + "-"
	}
	// A name of its own per relaunch: a file a failed wrapper left behind
	// never blocks the next one (the files are O_EXCL).
	promptFile := filepath.Join(promptDir(sc.RuntimeDir), nsPrefix+"relaunch-"+strconv.FormatInt(dispatch, 10)+"-"+strconv.FormatInt(sc.now().UnixNano(), 10))
	mcp := spawnMCPWords{secret: promptFile + ".mcp", config: filepath.Join(promptDir(sc.RuntimeDir), nsPrefix+spawnMCPConfigName),
		strict: true, resume: true}
	if req.Credential != "" {
		mcp.cred = promptFile + ".cred"
	}
	for _, word := range []string{dir, promptFile, mcp.secret, mcp.config, mcp.cred, req.Resume, bin, win, pane} {
		if word != "" && !hostWordRE.MatchString(word) {
			return mirror.AgentSpawned{}, refuseSpawn(mirror.SpawnFailed, "a relaunch word has characters tmux would parse")
		}
	}
	plan := &spawnPlan{}
	fail := func(e error) (mirror.AgentSpawned, error) {
		plan.undo(sc.git())
		return mirror.AgentSpawned{}, e
	}
	if err := writePromptFile(sc.RuntimeDir, promptFile, req.Prompt); err != nil {
		return fail(refuseSpawn(mirror.SpawnFailed, "the prompt file could not be written"))
	}
	plan.prompt = promptFile
	if err := writeSpawnMCPFiles(sc.RuntimeDir, *mcpEP, mcp.config, mcp.secret); err != nil {
		c.log.Printf("muster-mirror: relaunch of the chief (dispatch %d): this mirror's MCP files: %v", dispatch, err)
		return fail(refuseSpawn(mirror.SpawnFailed, "the MCP secret could not be handed to the chief"))
	}
	plan.mcpSecret = mcp.secret
	if mcp.cred != "" {
		if err := writePromptFile(sc.RuntimeDir, mcp.cred, req.Credential); err != nil {
			return fail(refuseSpawn(mirror.SpawnFailed, "the Claude account could not be handed to the chief"))
		}
		plan.cred = mcp.cred
	}
	shell, err := t.loginShell(ctx)
	if err != nil || !hostWordRE.MatchString(shell) {
		return fail(refuseSpawn(mirror.SpawnUnavailable, "no login shell"))
	}
	argv := spawnArgv(shell, promptFile, bin, req.Resume, mcp, false, "", sc.spawnSkips(false))
	if _, err := t.runEnv(ctx, resumeEnv(), append([]string{"respawn-pane", "-k", "-t", pane, "-c", dir}, argv...)...); err != nil {
		return fail(refuseSpawn(mirror.SpawnFailed, "the chief's window could not be restarted"))
	}
	// The window is the same one: its tag must still be this dispatch's.
	if tag, err := t.dispatchTagOf(ctx, win); err != nil || tag != dispatch {
		return mirror.AgentSpawned{}, refuseSpawn(mirror.SpawnFailed, "the restarted window lost its tag")
	}
	c.log.Printf("muster-mirror: RELAUNCHED the chief (dispatch %d) in %s:%s, resuming its conversation on the Claude account muster sent, as muster asked",
		dispatch, mirror.AgentSpawnSession, win)
	w := mirror.AgentSpawned{Session: mirror.AgentSpawnSession, Window: win, Pane: pane, Worktree: dir, AgentSession: req.Resume}
	if h != nil {
		h.nudge()
	}
	return w, nil
}

// chiefWindowOf is the ONE window of the `agents` session whose OWN
// @muster-dispatch is dispatch, and its active pane; a refusal when there is
// none or more than one.
func chiefWindowOf(ctx context.Context, t Tmux, dispatch int64) (string, string, error) {
	out, err := t.run(ctx, "list-windows", "-t", "="+mirror.AgentSpawnSession, "-F", "#{window_id} #{pane_id}")
	if err != nil {
		return "", "", refuseSpawn(mirror.SpawnFailed, "the chief's window is not there")
	}
	var win, pane string
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		w, p, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || mirror.ValidWindowID(w) != nil || !strings.HasPrefix(p, "%") {
			continue
		}
		if tag, err := t.dispatchTagOf(ctx, w); err == nil && tag == dispatch {
			win, pane = w, p
			n++
		}
	}
	switch n {
	case 0:
		return "", "", refuseSpawn(mirror.SpawnFailed, "the chief's window is not there")
	case 1:
		return win, pane, nil
	}
	return "", "", refuseSpawn(mirror.SpawnFailed, "more than one window carries the chief's dispatch")
}
