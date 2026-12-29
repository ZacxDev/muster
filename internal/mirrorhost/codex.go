package mirrorhost

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
)

// CODEX WINDOWS (docs/design/codex-first-class.md): a pane whose process tree
// holds a Codex TUI on the pane's terminal is a Codex window, and the session
// it shows is read from the session files that very process holds open
// (codexSession). What this file does NOT do yet: a rendered view, a status,
// a send. A view source reads AgentPane.Transcript, the bound session's file,
// and is a viewer method on codexRuntime beside mirror.Capabilities.View.

// SourceOpenFile: a Codex pane whose session is the one root session file its
// process holds open.
const SourceOpenFile = "open-file"

// The notes of a Codex window whose session is not known (AgentPane.Note), as
// the person reads them.
const (
	// NoteCodexSeveral: several conversations are open in the process, and the
	// pane's title does not name exactly one.
	NoteCodexSeveral = "This Codex window has more than one conversation open, and its title does not say which one it is showing. " +
		"Use the terminal view."
	// NoteCodexUnread: the process's open files, or one session file among
	// them, could not be read, so which conversation it shows is not known.
	NoteCodexUnread = "muster could not read which conversation this Codex window is showing. Use the terminal view."
)

// codexRuntime is Codex behind the runtime interface: it DETECTS a Codex TUI on
// a pane's terminal and binds it to its session, and its paste guard refuses
// every door but the Terminal view's.
type codexRuntime struct {
	// proc is the proc filesystem root.
	proc string
	// title is a pane's title, read only when several root sessions are open.
	title func(paneID string) (string, bool)
}

func (t Tmux) codexRuntime() codexRuntime {
	return codexRuntime{proc: t.Claude.proc(), title: t.paneTitle}
}

func (codexRuntime) Name() string { return mirror.RuntimeCodex }

func (codexRuntime) shape(p procInfo) (string, bool) {
	if codexTUI(p) {
		return ruleCodex, true
	}
	return "", false
}

func (codexRuntime) owns(rule string) bool { return rule == ruleCodex }
func (codexRuntime) refusal() error        { return ErrCodexPane }
func (codexRuntime) refusalKind() string   { return mirror.PasteRefusalCodex }
func (codexRuntime) terminalTypes() bool   { return true }
func (codexRuntime) label() string         { return "Codex" }

// codexNames are argv[0]'s basenames of the codex binary: its own, and the Nix
// wrapper's target. 🔴 NEVER THE PROCESS NAME: the sandbox a Codex tool call
// runs in re-executes the same binary, whose comm is "codex" while its argv[0]
// is codex-linux-sandbox (measured on 0.177.4). An npm install's JavaScript
// shim is not matched itself; the native binary it starts is.
var codexNames = map[string]bool{"codex": true, ".codex-wrapped": true}

// codexSubcommands are codex's subcommands that are not the TUI, from
// codex-cli 0.180.0's own shell completion, with those of other versions
// (mcp-server, proto, apply, cloud…). resume and fork, which are the TUI, are
// not here.
var codexSubcommands = map[string]bool{
	"agents": true, "tcp-tunnel": true, "exec": true, "e": true, "review": true, "login": true, "git-credential": true, "logout": true,
	"mcp": true, "plugin": true, "app-server": true, "remote-control": true, "completion": true, "update": true, "doctor": true,
	"sandbox": true, "debug": true, "execpolicy": true, "queue": true, "archive": true, "delete": true, "migrate-rollouts": true,
	"migrate-nfs-db": true, "unarchive": true, "responses-api-proxy": true, "exec-server": true, "features": true, "help": true,
	"mcp-server": true, "proto": true, "p": true, "apply": true, "a": true, "cloud": true, "cloud-tasks": true, "stdio-to-uds": true,
	"app": true,
}

// codexValueFlags are the TUI's flags that take a value (0.180.0): a value is
// never read as a subcommand.
var codexValueFlags = map[string]bool{
	"-c": true, "--config": true, "--enable": true, "--disable": true, "--remote": true, "--remote-auth-token-env": true, "--env": true,
	"-i": true, "--image": true, "-m": true, "--model": true, "--local-provider": true, "-p": true, "--profile": true,
	"-s": true, "--sandbox": true, "-C": true, "--cd": true, "--add-dir": true, "-a": true, "--ask-for-approval": true,
}

// codexTUI reports whether p is the Codex TUI by its command line: the codex
// binary with no subcommand, a prompt, or resume or fork.
func codexTUI(p procInfo) bool {
	if len(p.argv) == 0 || !codexNames[filepath.Base(p.argv[0])] {
		return false
	}
	for i := 1; i < len(p.argv); i++ {
		a := p.argv[i]
		name, _, hasValue := strings.Cut(a, "=")
		switch {
		case a == "--":
			return true // what follows is the prompt
		case codexValueFlags[name] && !hasValue:
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return !codexSubcommands[a]
		}
	}
	return true
}

// LocatePanes claims each pane with a Codex TUI on its terminal, and binds it
// to the session that process shows. It reads nothing when the table holds no
// Codex TUI.
func (r codexRuntime) LocatePanes(panes []pane, procs map[int]procInfo, children map[int][]int) map[string]AgentPane {
	out := map[string]AgentPane{}
	running := false
	for _, p := range procs {
		if running = codexTUI(p); running {
			break
		}
	}
	if !running {
		return out
	}
	for _, p := range panes {
		pid, ok := tuiOnTerminal(r.proc, p.PID, paneTerminal(r.proc, p), procs, children, codexTUI)
		if !ok {
			continue
		}
		ap := AgentPane{Runtime: mirror.RuntimeCodex, Pane: p.ID, PID: pid, Source: SourceProcess}
		r.bind(&ap)
		out[p.ID] = ap
	}
	return out
}

// bind sets ap's session (Gen, Transcript, Source) from the session files its
// process holds open, or its Note:
//
//   - no root session file: a TUI that has had no message yet. No session, and
//     nothing to explain;
//   - exactly one: that is the session;
//   - several (Codex keeps the earlier conversation's file open after /new):
//     the one the pane's title names, when it names exactly one;
//   - a file whose kind cannot be read could be another root: no session.
//
// ⚠ Between /new and the new conversation's first message only the EARLIER
// conversation's file is open, so the window is bound to that one.
func (r codexRuntime) bind(ap *AgentPane) {
	files, err := codexOpenFiles(r.proc, ap.PID)
	if err != nil {
		ap.Note = NoteCodexUnread
		return
	}
	var roots []codexMeta
	for _, f := range files {
		m, err := readCodexMeta(f)
		if err != nil {
			ap.Note = NoteCodexUnread
			return
		}
		if m.root() {
			roots = append(roots, m)
		}
	}
	switch len(roots) {
	case 0:
		return
	case 1:
		ap.Gen, ap.Transcript, ap.Source = roots[0].ID, roots[0].path, SourceOpenFile
		return
	}
	title := ""
	if r.title != nil {
		title, _ = r.title(ap.Pane)
	}
	if m, ok := codexTitled(roots, title); ok {
		ap.Gen, ap.Transcript, ap.Source = m.ID, m.path, SourceTitle
		return
	}
	ap.Note = NoteCodexSeveral
}

// codexSessionFile is a session file's path under a Codex home (CODEX_HOME,
// wherever the process has it): <home>/sessions/YYYY/MM/DD/rollout-*.jsonl.
var codexSessionFile = regexp.MustCompile(`^(/.*)/sessions/[0-9]{4}/[0-9]{2}/[0-9]{2}/rollout-[^/]*\.jsonl$`)

// codexOpenFiles is every session file process pid holds open, each once, in
// a fixed order.
func codexOpenFiles(proc string, pid int) ([]string, error) {
	dir := filepath.Join(proc, strconv.Itoa(pid), "fd")
	fds, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, fd := range fds {
		// An fd closed since the listing is no longer open.
		p, err := os.Readlink(filepath.Join(dir, fd.Name()))
		if err == nil && !seen[p] && codexSessionFile.MatchString(p) {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// codexMeta is what binding needs of a session file's first line. ⚠ PRIVATE
// AND TEMPORARY: internal/codexhost reads session files, and replaces this and
// readCodexMeta.
type codexMeta struct {
	ID           string `json:"id"`
	CWD          string `json:"cwd"`
	ThreadSource string `json:"thread_source"`
	ParentThread string `json:"parent_thread_id"`

	path string
}

// root reports whether the file is a conversation the person opened, not a
// subagent's (or another thread Codex runs for itself).
func (m codexMeta) root() bool { return m.ThreadSource == "user" && m.ParentThread == "" }

// maxCodexMeta bounds a session file's first line as read here. It holds the
// session's whole base instructions: about 22 KB on 0.180.0.
const maxCodexMeta = 4 << 20

var errCodexMeta = errors.New("not a Codex session file")

// readCodexMeta reads path's session_meta, its first line, and nothing after
// it. A file that says neither who opened its thread nor a parent (another
// version's) is an error: what it is cannot be told.
func readCodexMeta(path string) (codexMeta, error) {
	f, err := os.Open(path)
	if err != nil {
		return codexMeta{}, err
	}
	defer f.Close()
	var line struct {
		Type    string    `json:"type"`
		Payload codexMeta `json:"payload"`
	}
	if err := json.NewDecoder(io.LimitReader(f, maxCodexMeta)).Decode(&line); err != nil {
		return codexMeta{}, err
	}
	m := line.Payload
	if line.Type != "session_meta" || !mirror.ValidAgentSession(m.ID) || (m.ThreadSource == "" && m.ParentThread == "") {
		return codexMeta{}, errCodexMeta
	}
	m.path = path
	return m, nil
}

// codexTitled is the one of roots whose thread name is the one title shows,
// false when none or more than one is.
func codexTitled(roots []codexMeta, title string) (codexMeta, bool) {
	shown := codexTitleName(title)
	if shown == "" {
		return codexMeta{}, false
	}
	names := map[string]map[string]string{} // by Codex home
	var found []codexMeta
	for _, m := range roots {
		home := codexSessionFile.FindStringSubmatch(m.path)[1]
		if names[home] == nil {
			names[home] = readCodexNames(filepath.Join(home, "session_index.jsonl"))
		}
		if names[home][m.ID] == shown {
			found = append(found, m)
		}
	}
	if len(found) != 1 {
		return codexMeta{}, false
	}
	return found[0], true
}

// codexActionRequired starts the title of a Codex TUI that waits on the person.
const codexActionRequired = "[ ! ] Action Required"

// codexTitleName is the thread name in a Codex pane's title,
// "<thread name> | <directory>", without the spinner or the "Action Required"
// that can stand before it. "" when the title has no such shape.
func codexTitleName(title string) string {
	i := strings.LastIndex(title, " | ")
	if i < 0 {
		return ""
	}
	name := strings.TrimSpace(title[:i])
	if rest, ok := strings.CutPrefix(name, codexActionRequired); ok {
		name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "|"))
	}
	// The spinner is one braille cell and a space.
	if first, rest, ok := strings.Cut(name, " "); ok {
		if r := []rune(first); len(r) == 1 && r[0] >= 0x2800 && r[0] <= 0x28FF {
			name = strings.TrimSpace(rest)
		}
	}
	return name
}

// maxCodexIndex bounds the thread-name index as read here; a longer one names
// nothing, because a name it holds later could be the current one.
const maxCodexIndex = 16 << 20

// readCodexNames is each thread's name by its id, from Codex's
// session_index.jsonl: one line per naming, the last one current. Empty when it
// cannot be read whole.
func readCodexNames(path string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || fi.Size() > maxCodexIndex {
		return out
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var l struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.ID != "" {
			out[l.ID] = strings.TrimSpace(l.Name)
		}
	}
	if sc.Err() != nil {
		return map[string]string{}
	}
	return out
}
