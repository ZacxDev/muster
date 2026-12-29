package mirrorhost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"
	"time"

	"github.com/ZacxDev/muster/internal/codexhost"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/opencodehost"
)

// WHAT RESUMING ONE SESSION OF A RUNTIME TAKES (resume.go holds what is the same for
// all: the opt-in, the limits, the window). The request names the runtime and the
// session's id; the runtime's resumer finds that session on this host, checks that it
// is not running, and builds the argv. As for Claude Code, no text and no path of the
// request is ever in it.

// resumer is a Runtime whose ended sessions this host reopens.
type resumer interface {
	// resumeOff is why c's host reopens none of its sessions, "" when it does.
	resumeOff(ctx context.Context, c *Client) string
	// resumePlan finds ended session sid: a refusal (refuseResume) when this host has
	// none to reopen.
	resumePlan(ctx context.Context, c *Client, sid string) (resumePlan, error)
}

// resumePlan is a session to reopen: where, and with what command.
type resumePlan struct {
	cwd  string
	argv []string
}

// resumeRuntimes is what this host advertises as Msg.ResumeRuntimes: every runtime but
// Claude Code (Msg.ResumeSpawn) whose sessions it reopens, under the same opt-in.
func (h *hostSide) resumeRuntimes() []string {
	if !h.resumeSpawn() {
		return nil
	}
	ctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()
	var out []string
	for _, r := range knownRuntimes {
		if spec, _ := mirror.LookupRuntime(r.Name()); spec.KeyPrefix == "" {
			continue // Claude Code
		}
		if rs, ok := r.(resumer); ok && rs.resumeOff(ctx, h.c) == "" {
			out = append(out, r.Name())
		}
	}
	return out
}

// --- Claude Code ------------------------------------------------------------------

func (claudeRuntime) resumeOff(context.Context, *Client) string { return "" }

func (claudeRuntime) resumePlan(ctx context.Context, c *Client, sid string) (resumePlan, error) {
	loc := c.cfg.ResumeLocator
	// ⚠ THE HOST'S CONFIG DIR, NOT A PROCESS'S: the session has ENDED, so no
	// process names the dir its transcript is in. A person whose profile sets
	// CLAUDE_CONFIG_DIR keeps transcripts this lookup does not see, and the
	// resume is REFUSED (a transcript this host does not hold) — fail closed.
	// Giving muster-mirror's service the same CLAUDE_CONFIG_DIR (its env file)
	// makes it find them (docs/mirroring.md, -resume-spawn).
	tgt, err := findResumeTarget(loc.configDir(), sid)
	if err != nil {
		return resumePlan{}, err
	}
	live, err := resumeLive(ctx, loc, c.cfg.Backend, sid)
	if err := refuseLive(sid, live, err); err != nil {
		return resumePlan{}, err
	}
	bin := c.cfg.ResumeClaude
	if bin == "" {
		bin = DefaultResumeClaude
	}
	return resumePlan{cwd: tgt.cwd, argv: []string{bin, "--resume", sid}}, nil
}

// refuseLive is the refusal of a session that runs here, or of one muster could not
// tell that of (err).
func refuseLive(sid string, live bool, err error) error {
	switch {
	case err != nil:
		return refuseResume(mirror.ResumeRefusalLive, "whether session %s is running here cannot be read: %v", sid, err)
	case live:
		return refuseResume(mirror.ResumeRefusalLive, "session %s is running on this host already", sid)
	}
	return nil
}

// --- Codex --------------------------------------------------------------------------

func (codexRuntime) resumeOff(ctx context.Context, c *Client) string { return c.codexOff(ctx) }

// resumePlan is `codex resume <id>` where the conversation last worked. ⚠ Its session
// files are looked for under this process's CODEX_HOME, as Claude Code's are under its
// config dir.
func (codexRuntime) resumePlan(ctx context.Context, c *Client, sid string) (resumePlan, error) {
	if !codexThreadID.MatchString(sid) {
		return resumePlan{}, refuseResume(mirror.ResumeRefusalInvalid, "%q is not a Codex conversation's id", sid)
	}
	cwd, err := codexSessionDir(c.codexHome(), sid)
	if err != nil {
		return resumePlan{}, err
	}
	t, ok := tmuxOf(c.cfg.Backend)
	if !ok {
		return resumePlan{}, refuseResume(mirror.ResumeRefusalUnsupported, "no tmux backend")
	}
	live, err := codexThreadOpen(t.Claude.proc(), sid)
	if err := refuseLive(sid, live, err); err != nil {
		return resumePlan{}, err
	}
	bin, err := c.codexBinary(ctx)
	if err != nil {
		return resumePlan{}, refuseResume(mirror.ResumeRefusalUnsupported, "%v", err)
	}
	argv := append([]string{bin}, codexNoUpdateScreen...)
	// 🔴 A REOPENED CONVERSATION IS TRUSTED NOWHERE BY MUSTER: what is checked out by now
	// may be anybody's branch. Without the owner's own trust Codex asks them. In a
	// worktree this host made, which may have the owner's trust only through its
	// repository, a .codex takes that away for the run (codexTrust). In the owner's own
	// directories it is as if they had run the command.
	if root := c.spawnDir(); c.cfg.AgentSpawn.Dir != "" && (pathWithin(cwd, root) || pathWithin(realOrClean(cwd), root)) {
		if dirs, has := codexProject(root, cwd); has {
			for _, d := range dirs {
				if !hostWordRE.MatchString(d) {
					return resumePlan{}, refuseResume(mirror.ResumeRefusalUnsupported, "%s holds Codex settings of its repository, and muster cannot keep Codex from loading them there; reopen it yourself with `codex resume %s`", cwd, sid)
				}
			}
			argv = append(argv, codexTrust("untrusted", dirs...)...)
		}
		argv = append(argv, codexLimits(c.codexHome(), codexSystemDir, false)...)
	}
	return resumePlan{cwd: cwd, argv: append(argv, "resume", sid)}, nil
}

func (c *Client) codexHome() string {
	if c.cfg.CodexHome != "" {
		return c.cfg.CodexHome
	}
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".codex")
}

// codexSessionDir is where conversation sid of Codex home home last worked, by its own
// session file. A file's name can hold another conversation's id beside its own, so
// what a file is comes from its first record.
func codexSessionDir(home, sid string) (string, error) {
	// A path with the characters of a pattern in it would match other files.
	names, err := fs.Glob(os.DirFS(home), "sessions/*/*/*/rollout-*"+sid+"*.jsonl")
	if err != nil {
		return "", refuseResume(mirror.ResumeRefusalNotHere, "the session files cannot be searched: %v", err)
	}
	var found codexFile
	for _, name := range names {
		p := filepath.Join(home, name)
		if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		m, err := (*CodexSource)(nil).meta(p)
		if f := (codexFile{path: p, meta: m}); err == nil && m.Root && m.ThreadID == sid && (found.path == "" || f.goesOnFrom(found)) {
			found = f
		}
	}
	if found.path == "" {
		return "", refuseResume(mirror.ResumeRefusalNotHere, "this host holds no Codex conversation %s", sid)
	}
	cwd := codexLastDir(found)
	if !cleanAbsPath(cwd) {
		return "", refuseResume(mirror.ResumeRefusalNoCwd, "conversation %s records no usable working directory", sid)
	}
	if fi, err := os.Stat(cwd); err != nil || !fi.IsDir() {
		return "", refuseResume(mirror.ResumeRefusalNoCwd, "conversation %s's working directory %s no longer exists", sid, cwd)
	}
	return cwd, nil
}

// codexLastDir is the directory of f's latest turn, else where it started.
func codexLastDir(f codexFile) string {
	r, err := os.Open(f.path)
	if err != nil {
		return f.meta.Cwd
	}
	defer r.Close()
	st, err := r.Stat()
	if err != nil {
		return f.meta.Cwd
	}
	w := codexhost.NewFollower(f.meta, redactText)
	if _, _, err := w.Backfill(r, st.Size(), codexStateWindow, codexStateEvents); err != nil || w.State().Cwd == "" {
		return f.meta.Cwd
	}
	return w.State().Cwd
}

// codexThreadOpen reports whether a Codex process of this user has conversation sid
// loaded: it holds the conversation's lock or its file open for as long, in tmux or
// not. 🔴 A process that cannot be read is an error, never "not open": two Codex
// processes on one conversation would write one file.
func codexThreadOpen(proc, sid string) (bool, error) {
	procs, _, err := readProcTable(proc)
	if err != nil {
		return false, err
	}
	for pid, p := range procs {
		if len(p.argv) == 0 || !codexNames[filepath.Base(p.argv[0])] {
			continue
		}
		st, err := os.Stat(filepath.Join(proc, strconv.Itoa(pid)))
		if err != nil {
			continue // it ended
		}
		if own, ok := st.Sys().(*syscall.Stat_t); ok && int(own.Uid) != os.Getuid() {
			continue // another user's, on their own files
		}
		files, err := codexOpenFiles(proc, pid)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		for _, f := range files {
			if l := codexThreadLock.FindStringSubmatch(f); l != nil {
				if l[1] == sid {
					return true, nil
				}
				continue
			}
			if m, err := (*CodexSource)(nil).meta(f); err == nil && m.ThreadID == sid {
				return true, nil
			}
		}
	}
	return false, nil
}

// --- opencode -----------------------------------------------------------------------

// openCodeSessionID is the ids this host puts on the launcher's command line.
var openCodeSessionID = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{0,127}$`)

func (openCodeRuntime) resumeOff(ctx context.Context, c *Client) string {
	return c.openCodeSpawnOff(ctx, c.openCodeSendOff() == "")
}

// resumePlan is this host's own launcher on the session, so the window is bound to it
// and muster can send there (`<muster-mirror> opencode -s <id>`). The session is
// looked up first: the launcher would make one that does not exist.
func (openCodeRuntime) resumePlan(ctx context.Context, c *Client, sid string) (resumePlan, error) {
	if !openCodeSessionID.MatchString(sid) {
		return resumePlan{}, refuseResume(mirror.ResumeRefusalInvalid, "%q is not an opencode session's id", sid)
	}
	oc, err := c.openCodeReady(ctx)
	var e *errSpawn
	if errors.As(err, &e) {
		return resumePlan{}, refuseResume(mirror.ResumeRefusalUnsupported, "%s", e.detail)
	}
	s, err := oc.cl.GetSession(ctx, sid)
	switch {
	case errors.Is(err, opencodehost.ErrSessionNotFound):
		return resumePlan{}, refuseResume(mirror.ResumeRefusalNotHere, "this host's opencode has no session %s", sid)
	case err != nil:
		return resumePlan{}, refuseResume(mirror.ResumeRefusalUnsupported, "session %s could not be read from opencode", sid)
	case s.ID != sid || s.ParentID != "":
		return resumePlan{}, refuseResume(mirror.ResumeRefusalInvalid, "%s is not a session a window can show", sid)
	}
	cwd := s.Location.Directory
	if fi, err := os.Stat(cwd); !cleanAbsPath(cwd) || err != nil || !fi.IsDir() {
		return resumePlan{}, refuseResume(mirror.ResumeRefusalNoCwd, "session %s's working directory no longer exists", sid)
	}
	live, err := openCodeShown(ctx, c.cfg.Backend, sid)
	if err := refuseLive(sid, live, err); err != nil {
		return resumePlan{}, err
	}
	argv := append([]string{oc.mirrorBin}, oc.launcherArgs...)
	return resumePlan{cwd: cwd, argv: append(argv, "opencode", "--opencode-bin", oc.openCodeBin, "-s", sid)}, nil
}

// openCodeShown reports whether a pane this host lists shows opencode session sid. A
// TUI outside tmux is not seen, and does no harm: they are all clients of one server.
func openCodeShown(ctx context.Context, b Backend, sid string) (bool, error) {
	wl, ok := WindowListerOf(b)
	if !ok {
		return false, nil
	}
	ws, err := wl.Windows(ctx)
	if err != nil {
		return false, err
	}
	for _, w := range ws {
		if w.Agent != nil && w.Agent.Codex == nil && w.Agent.Gen == sid {
			return true, nil
		}
	}
	return false, nil
}
