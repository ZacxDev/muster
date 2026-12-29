package mirrorhost

import (
	"slices"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// WHAT THIS HOST KNOWS OF THE WINDOWS MUSTER STARTED, whatever muster itself still
// does: that one works in a directory made for an agent (markStarted), and the answer
// that named it, for as long as muster may not have it (answerSpawn).

// NoteCodexProject warns on the window of a started Codex that would load a
// repository's own settings at its next conversation (markStarted).
const NoteCodexProject = "The branch checked out here has its own Codex settings. Do not type /new in this window: " +
	"it can run that branch's commands with no sandbox and no question. Close the window instead."

// markStarted marks the windows whose agent works in this host's agents directory
// (mirror.Window.Started): a reopened session has no dispatch tag, and muster may hold
// no record of it. It warns on a Codex there that muster did not start as untrusted
// (codexTrust) once a .codex is where Codex would read it: the conversation it has open
// does not, but /new would.
func (c *Client) markStarted(ws []WindowInfo) {
	if c.cfg.AgentSpawn.Dir == "" {
		return
	}
	root := realOrClean(c.cfg.AgentSpawn.Dir)
	for i := range ws {
		w := &ws[i]
		w.Started = startedIn(root, *w)
		if !w.Started || w.Agent == nil || w.Agent.Codex == nil || w.Agent.Codex.ProjectOff {
			continue
		}
		cwd := w.Agent.Codex.Cwd
		if cwd == "" {
			cwd = w.Cwd
		}
		if !inDir(root, cwd) {
			continue
		}
		if _, has := codexProject(root, cwd); has {
			a := *w.Agent
			a.Note = NoteCodexProject
			w.Agent = &a
		}
	}
}

// startedIn reports whether w's agent works in agentsDir, resolved: the whole
// directory, not one tmux server's part of it (spawnNamespace). false for "".
func startedIn(agentsDir string, w WindowInfo) bool {
	return agentsDir != "" && (inDir(agentsDir, w.Cwd) || w.Agent != nil && w.Agent.Codex != nil && inDir(agentsDir, w.Agent.Codex.Cwd))
}

// inDir reports whether p, as written or as resolved, is in root.
func inDir(root, p string) bool {
	return p != "" && (pathWithin(p, root) || pathWithin(realOrClean(p), root))
}

// codexProjectOff reports whether a Codex's command line marks its directory untrusted.
func codexProjectOff(argv []string) bool {
	for _, a := range argv {
		if a == "--" {
			return false // the prompt
		}
		if strings.HasPrefix(a, "projects={") && strings.Contains(a, `trust_level="untrusted"`) {
			return true
		}
	}
	return false
}

// A spawn's answer is sent again on each new connection until one has lasted
// spawnAnswerSettle after carrying it: longer than keepalive takes to notice that muster
// is gone. muster records the same answer twice as once.
const (
	spawnAnswerSettle = 2 * time.Minute
	maxSpawnAnswers   = 64
)

// answerSpawn sends ans, a spawn's answer, and keeps it when it names a window.
func (h *hostSide) answerSpawn(ans mirror.Msg) {
	c := h.c
	if ans.Spawned == nil {
		_ = h.send(ans)
		return
	}
	// By now, or by the time it is sent again, the window is listed.
	again := mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: ans.Dispatch, Spawned: ans.Spawned}
	c.spawnedMu.Lock()
	c.spawned = append(c.spawned, again)
	c.spawned = c.spawned[max(0, len(c.spawned)-maxSpawnAnswers):]
	c.spawnedMu.Unlock()
	if h.send(ans) == nil {
		h.settleSpawned([]mirror.Msg{again})
	}
	// This connection ended while the window was starting: the one that replaced it
	// may have looked before the answer was kept.
	if h.ctx.Err() != nil {
		c.curMu.Lock()
		cur := c.cur
		c.curMu.Unlock()
		if cur != nil && cur != h {
			cur.resendSpawned()
		}
	}
}

// resendSpawned sends the kept answers on this connection. One whose window no longer
// carries its dispatch is forgotten: a tmux server that restarted gives its id to
// another window.
func (h *hostSide) resendSpawned() {
	c := h.c
	t, ok := tmuxOf(c.cfg.Backend)
	if !ok {
		return
	}
	c.spawnedMu.Lock()
	kept := slices.Clone(c.spawned)
	c.spawnedMu.Unlock()
	var sent []mirror.Msg
	for _, m := range kept {
		if tag, err := t.dispatchTagOf(h.ctx, m.Spawned.Window); h.ctx.Err() != nil {
			break
		} else if err != nil || tag != m.Dispatch {
			c.forgetSpawned([]mirror.Msg{m})
			continue
		}
		if h.send(m) != nil {
			break
		}
		sent = append(sent, m)
	}
	h.settleSpawned(sent)
}

// settleSpawned forgets answers once this connection has outlived sending them.
func (h *hostSide) settleSpawned(ms []mirror.Msg) {
	if len(ms) == 0 {
		return
	}
	time.AfterFunc(spawnAnswerSettle, func() {
		if h.ctx.Err() == nil {
			h.c.forgetSpawned(ms)
		}
	})
}

func (c *Client) forgetSpawned(ms []mirror.Msg) {
	c.spawnedMu.Lock()
	defer c.spawnedMu.Unlock()
	c.spawned = slices.DeleteFunc(c.spawned, func(k mirror.Msg) bool {
		return slices.ContainsFunc(ms, func(m mirror.Msg) bool { return m.Dispatch == k.Dispatch })
	})
}
