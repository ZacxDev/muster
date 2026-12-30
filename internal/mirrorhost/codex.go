package mirrorhost

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/codexhost"
	"github.com/ZacxDev/muster/internal/mirror"
)

// CODEX WINDOWS (docs/design/codex-first-class.md): a pane whose process tree
// holds a Codex TUI on the pane's terminal is a Codex window, and the session
// it shows is read from the session files that very process holds open (resolve).
// What the session does now (its status, its latest turn) is read from the same
// file (codex_state.go), its rendered view follows it (codex_stream.go), and a
// message reaches it through Codex's queue (codex_send.go). muster types into it
// from the Terminal view only.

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
	// NoteCodexNewer: the window has a view, of the one conversation whose file
	// is open, but its title names another, or none: after /new Codex opens the
	// new conversation's file only at its first message.
	NoteCodexNewer = "This window may be showing a newer conversation than the one below. " +
		"It appears here once its first message is sent."
)

// CodexPane is what the locator read of a Codex pane beside its session.
type CodexPane struct {
	// Waiting: the title says Codex waits on the person.
	Waiting bool
	// Started is when the process started, Unix ms; 0 when unknown. A turn the
	// file leaves open from before it died with an earlier process.
	Started int64
	// Proc is the proc filesystem root its process was found in, "" for /proc.
	Proc string
	// ProjectOff: it was started with its directory marked untrusted, so it loads no
	// project's settings (codexTrust).
	ProjectOff bool
	// Cwd is where the bound session started, as its own file says.
	Cwd string
	// Parents is each subagent whose file the process holds open, and the thread
	// that spawned it: how a subagent's tool call finds this window.
	Parents map[string]string
	// Turn is what the session file says of the turn, mirror.StatusBusy or
	// StatusIdle, where the window's own status says Codex waits on the person.
	Turn string
}

// codexRuntime is Codex behind the runtime interface: it DETECTS a Codex TUI on
// a pane's terminal and binds it to its session, its view is that session's
// file (codex_stream.go), and its paste guard refuses every door but the
// Terminal view's.
type codexRuntime struct {
	// proc is the proc filesystem root.
	proc string
	// title is a pane's title.
	title func(paneID string) (string, bool)
	// src keeps what was read of the session files between listings; nil reads
	// no status.
	src *CodexSource
}

func (t Tmux) codexRuntime() codexRuntime {
	return codexRuntime{proc: t.Claude.proc(), title: t.paneTitle, src: t.Codex}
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

// LocatePanes claims each pane with a Codex TUI on its terminal, binds it to
// the session that process shows, and reads what that session does now. It
// reads nothing when the table holds no Codex TUI.
func (r codexRuntime) LocatePanes(panes []pane, procs map[int]procInfo, children map[int][]int) map[string]AgentPane {
	out := map[string]AgentPane{}
	running := false
	for _, p := range procs {
		if running = codexTUI(p); running {
			break
		}
	}
	for _, p := range panes {
		if !running {
			break
		}
		pid, ok := tuiOnTerminal(r.proc, p.PID, paneTerminal(r.proc, p), procs, children, codexTUI)
		if !ok {
			continue
		}
		title := ""
		if r.title != nil {
			title, _ = r.title(p.ID)
		}
		files, err := codexOpenFiles(r.proc, pid)
		ap := r.src.resolve(p.ID, pid, codexStarted(r.proc, procs[pid].start), title, files, err,
			r.src.record(pid, procs[pid].start, p.ID), p.Dispatch > 0)
		ap.Codex.Proc = r.proc
		ap.Codex.ProjectOff = codexProjectOff(procs[pid].argv)
		out[p.ID] = ap
	}
	r.src.keep(out)
	return out
}

// ResolveCodexPane is what the locator makes of a pane whose Codex process
// (started at, Unix ms) holds files (session files, thread locks) open under
// title: the browser suite's fake
// host, which has no process to read, asks it.
func ResolveCodexPane(src *CodexSource, paneID string, started int64, title string, files []string) AgentPane {
	return src.resolve(paneID, 1, started, title, files, nil, codexRecord{}, false)
}

// resolve is the pane's AgentPane. Its session (Gen, Transcript, Source) comes
// from the ROOT session files its process holds open, a subagent's never
// counting:
//
//   - none: a TUI that has had no message yet. No session, nothing to explain;
//   - the one Codex itself named to muster's hook, when that still holds
//     (codex_bind.go): exact, whatever the title says. Without the hook:
//   - one: that is the session. ⚠ After /new it is still the EARLIER
//     conversation until the new one's first message, so Bind says whether the
//     title agrees (titleSays), and the window's Note that it may not. In a window
//     muster started (ours) its lock can say so alone (onlyLoaded);
//   - several (Codex keeps the earlier conversation's file open): the one the
//     title names, when it names exactly one;
//   - a file that cannot be read could be another root: no session.
//
// 🔴 Bind IS THE FACT A SEND MUST CHECK: only mirror.AgentBindVerified says the
// title names this very session, or its process has loaded no other.
func (s *CodexSource) resolve(paneID string, pid int, started int64, title string, files []string, err error, rec codexRecord, ours bool) AgentPane {
	_, asks := cutActionRequired(title)
	ap := AgentPane{Runtime: mirror.RuntimeCodex, Pane: paneID, PID: pid, Source: SourceProcess,
		Codex: &CodexPane{Waiting: asks, Started: started}}
	if ap.Codex.Waiting {
		ap.Status = mirror.StatusWaiting // known from the title alone
	}
	roots, locked, locks := map[string]codexFile{}, map[string]bool{}, map[string]string{}
	for _, f := range files {
		if l := codexThreadLock.FindStringSubmatch(f); l != nil {
			locked[l[1]], locks[l[1]] = true, f
			continue
		}
		m, merr := s.meta(f)
		switch {
		case errors.Is(merr, codexhost.ErrIncomplete):
			continue // being created: the next listing reads it
		case merr != nil || !mirror.ValidAgentSession(m.ThreadID):
			err = codexhost.ErrNotSession
		case m.Subagent:
			if ap.Codex.Parents == nil {
				ap.Codex.Parents = map[string]string{}
			}
			ap.Codex.Parents[m.ThreadID] = m.ParentID
		case m.Root:
			// A resumed thread can have a second file with the same id: the one
			// that continues the other is where it goes on.
			n := codexFile{path: f, meta: m}
			if old, ok := roots[m.ThreadID]; !ok || n.goesOnFrom(old) {
				roots[m.ThreadID] = n
			}
		}
	}
	if err != nil {
		ap.Note = NoteCodexUnread
		return ap
	}
	if len(roots) == 0 {
		return ap
	}
	says := s.titleSays(title, roots, locked)
	switch f, ok := roots[rec.Session]; {
	case ok && rec.current(locks, ap.Codex.Parents):
		ap.Gen, ap.Transcript, ap.Source, ap.Bind = rec.Session, f.path, SourceHook, mirror.AgentBindVerified
	case len(roots) == 1:
		for _, f := range roots {
			ap.Gen, ap.Transcript, ap.Source = f.meta.ThreadID, f.path, SourceOpenFile
		}
		if ap.Bind = says.bind; ours && onlyLoaded(ap.Gen, locks, ap.Codex.Parents) {
			ap.Bind = mirror.AgentBindVerified
		} else if says.bind == mirror.AgentBindTitleOther {
			ap.Note = NoteCodexNewer
		}
	case says.id != "":
		ap.Gen, ap.Transcript, ap.Source, ap.Bind = says.id, roots[says.id].path, SourceTitle, says.bind
	default:
		ap.Note = NoteCodexSeveral
		return ap
	}
	ap.Codex.Cwd = roots[ap.Gen].meta.Cwd
	s.attach(&ap)
	return ap
}

// onlyLoaded reports whether thread id is the one conversation a Codex has loaded, by the
// locks it holds: it holds id's, and any other is a subagent's, which no window shows. It
// is what a hook's record is checked by (codexRecord.current), and needs neither that hook
// nor a title. Measured on 0.180.0: the lock is there with the session file, during the
// first turn; the title names the conversation only once Codex has made it a name, after
// that turn, and never where the owner's tui.terminal_title leaves it out; /new locks the
// new conversation at once, so that from then on this says nothing.
func onlyLoaded(id string, locks, subagents map[string]string) bool {
	for l := range locks {
		if _, sub := subagents[l]; !sub && l != id {
			return false
		}
	}
	return locks[id] != ""
}

// goesOnFrom reports whether f, not old, is where the thread both files are of goes
// on: a file that continues another before one that does not, then the later one.
func (f codexFile) goesOnFrom(old codexFile) bool {
	if (f.meta.Base != nil) != (old.meta.Base != nil) {
		return f.meta.Base != nil
	}
	return f.path > old.path
}

// codexSays is what a pane's title says of the root sessions its process holds
// open: id, the one it names, "" for none or several; and bind:
// mirror.AgentBindVerified when it names that one and no other thread the window
// could be showing has the name, AgentBindTitleOther when it names another known
// thread, or none though this one has a name, else AgentBindTitleUnknown.
//
// 🔴 WHICH THREADS THE WINDOW COULD BE SHOWING. Names repeat, so a title alone
// proves nothing. But Codex locks every thread it loads, for as long as it has it
// (<home>/thread-writer-locks/<id>.lock), so with the named thread's own lock
// among them the locks this process holds are ALL it can show, and only they
// compete for the name: a closed thread with the same one does not. Measured on
// 0.180.0 (0.177.4 was seen to hold them, no more):
//
//   - /new locks the new thread at once, long before it has a file. It has no
//     name, so the title then names none;
//   - /rename before the first message gives it its file with its name;
//   - /resume locks the thread and opens its file at once;
//   - a thread left behind stays locked until the process ends.
//
// A Codex that holds no such lock is judged against every known thread.
type codexSays struct{ id, bind string }

func (s *CodexSource) titleSays(title string, roots map[string]codexFile, locked map[string]bool) codexSays {
	shown := codexTitleName(title)
	_, asks := cutActionRequired(title)
	out := codexSays{bind: mirror.AgentBindTitleUnknown}
	matches := 0
	for id, f := range roots {
		names := s.names(filepath.Join(codexSessionFile.FindStringSubmatch(f.path)[1], "session_index.jsonl"))
		named, rivals := 0, 0
		for other, n := range names {
			if !codexTitled(shown, n) {
				continue
			}
			named++
			if other != id && (!locked[id] || locked[other]) {
				rivals++
			}
		}
		switch {
		case codexTitled(shown, names[id]):
			out.id, out.bind = id, mirror.AgentBindVerified
			if matches++; rivals > 0 {
				out.bind = mirror.AgentBindTitleUnknown
			}
		case names[id] != "" && title != "" && shown == "" && !asks:
			// (What waits on the person has had a message, so it is the
			// conversation whose file is open.)
			out.bind = mirror.AgentBindTitleOther
		case named > 0 && matches == 0:
			out.bind = mirror.AgentBindTitleOther
		}
	}
	if matches != 1 {
		out.id = ""
	}
	return out
}

// codexTitled reports whether a title showing name shown can be a thread's called
// name: the same, or its start when Codex cut it (at 48 characters, "..." being
// the last three).
func codexTitled(shown, name string) bool {
	if shown == "" || name == "" {
		return false
	}
	if start, cut := strings.CutSuffix(shown, "..."); cut && len([]rune(shown)) == codexTitleMax && strings.HasPrefix(name, start) {
		return true
	}
	return shown == name
}

const codexTitleMax = 48

// codexStarted is when a process whose stat start time is ticks (clock ticks
// since boot) started, Unix ms; 0 when it cannot be told.
func codexStarted(proc, ticks string) int64 {
	n, err := strconv.ParseInt(ticks, 10, 64)
	if err != nil {
		return 0
	}
	b, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "btime "); ok {
			boot, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return 0
			}
			return boot*1000 + n*10 // a tick is 1/100 s in every /proc
		}
	}
	return 0
}

// codexSessionFile is a session file's path under a Codex home (CODEX_HOME,
// wherever the process has it): <home>/sessions/YYYY/MM/DD/rollout-*.jsonl.
var codexSessionFile = regexp.MustCompile(`^(/.*)/sessions/[0-9]{4}/[0-9]{2}/[0-9]{2}/rollout-[^/]*\.jsonl$`)

// codexThreadLock is the lock Codex holds on a thread it has loaded.
var codexThreadLock = regexp.MustCompile(`^/.*/thread-writer-locks/([0-9A-Za-z-]+)\.lock$`)

// codexOpenFiles is every session file and thread lock process pid holds open,
// each once, in a fixed order.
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
		if err == nil && !seen[p] && (codexSessionFile.MatchString(p) || codexThreadLock.MatchString(p)) {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// codexActionRequired starts the title of a Codex TUI that waits on the person.
// It BLINKS: every second the mark is a dot instead (codexActionRequiredOff), and a
// title read then says the same.
const (
	codexActionRequired    = "[ ! ] Action Required"
	codexActionRequiredOff = "[ . ] Action Required"
)

// cutActionRequired is title without the mark that says Codex waits, and whether
// it had one.
func cutActionRequired(title string) (string, bool) {
	if rest, ok := strings.CutPrefix(title, codexActionRequired); ok {
		return rest, true
	}
	return strings.CutPrefix(title, codexActionRequiredOff)
}

// codexTitleName is the thread name in a Codex pane's title,
// "<thread name> | <directory>", without the spinner or the "Action Required"
// that can stand before it. "" when the title has no such shape.
func codexTitleName(title string) string {
	i := strings.LastIndex(title, " | ")
	if i < 0 {
		return ""
	}
	name := strings.TrimSpace(title[:i])
	if rest, ok := cutActionRequired(name); ok {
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
