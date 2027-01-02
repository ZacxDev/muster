package mirrorhost

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/askq"
	"github.com/ZacxDev/muster/internal/mirror"
)

var t0Codex = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// Synthetic thread ids, pairwise distinct.
const (
	cxRoot   = "01900000-0000-7000-8000-00000000000a"
	cxSecond = "01900000-0000-7000-8000-00000000000b"
	cxSub    = "01900000-0000-7000-8000-0000000000c1"
	cxSub2   = "01900000-0000-7000-8000-0000000000c2"
)

// fakeCodexHome is a CODEX_HOME: session files and the thread-name index.
type fakeCodexHome struct {
	t    *testing.T
	root string
}

func newFakeCodexHome(t *testing.T) *fakeCodexHome {
	return &fakeCodexHome{t: t, root: filepath.Join(t.TempDir(), "codex home")}
}

// file writes a session file whose first line is line; its name carries an id
// that is NOT the thread's, as a resumed session's can.
func (h *fakeCodexHome) file(n int, line string) string {
	h.t.Helper()
	dir := filepath.Join(h.root, "sessions", "2026", "01", "02")
	must(h.t, os.MkdirAll(dir, 0o755))
	p := filepath.Join(dir, fmt.Sprintf("rollout-2026-01-02T03-04-%02d-other.jsonl", n))
	must(h.t, os.WriteFile(p, []byte(line+"\nnot json: only the first line is read\n"), 0o644))
	return p
}

// bigInstructions makes the first line as large as a real one, and larger than
// one buffered read.
var bigInstructions = strings.Repeat("be careful. ", 9000)

func rootLine(id string) string {
	return `{"timestamp":"t","type":"session_meta","payload":{"base_instructions":{"text":"` + bigInstructions + `"},"id":"` + id +
		`","cwd":"/work/a","thread_source":"user"}}`
}

func subLine(id, parent string) string {
	return `{"timestamp":"t","type":"session_meta","payload":{"id":"` + id + `","cwd":"/work/a","thread_source":"subagent","parent_thread_id":"` + parent + `"}}`
}

func (h *fakeCodexHome) index(lines ...string) {
	h.t.Helper()
	must(h.t, os.MkdirAll(h.root, 0o755))
	must(h.t, os.WriteFile(filepath.Join(h.root, "session_index.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644))
}

func named(id, name string) string {
	return fmt.Sprintf(`{"id":%q,"thread_name":%q,"updated_at":"t"}`, id, name)
}

// open makes pid hold path open as fd n.
func (f *fakeProc) open(pid, n int, path string) {
	f.t.Helper()
	dir := filepath.Join(f.root, fmt.Sprint(pid), "fd")
	must(f.t, os.MkdirAll(dir, 0o755))
	must(f.t, os.Symlink(path, filepath.Join(dir, fmt.Sprint(n))))
}

// stopped marks pid, on pts ctty, as stopped by Ctrl-Z.
func (f *fakeProc) stopped(pid, ppid int, comm string, ctty int) {
	f.t.Helper()
	stat := fmt.Sprintf("%d (%s) T %d %d %d %d -1 4194560 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0", pid, comm, ppid, pid, pid, ttyNrOf(ctty))
	must(f.t, os.WriteFile(filepath.Join(f.root, fmt.Sprint(pid), "stat"), []byte(stat), 0o644))
}

// locateCodex is what codexRuntime finds in the one pane %1 (root process 10
// on pts 1) whose title is title.
func locateCodex(proc *fakeProc, title string) map[string]AgentPane {
	procs, children := (ClaudeLocator{Proc: proc.root}).table()
	r := codexRuntime{proc: proc.root, title: func(string) (string, bool) { return title, true }}
	return r.LocatePanes([]pane{{Session: "s", ID: "%1", PID: 10, TTY: ptsOf(1)}}, procs, children)
}

// TestCodexTUIByItsCommandLine: the TUI is the codex binary with no
// subcommand, a prompt, resume or fork — never a subcommand, wherever it
// stands among the flags, nor a helper of the same binary.
func TestCodexTUIByItsCommandLine(t *testing.T) {
	for _, c := range []struct {
		comm string
		argv []string
		want bool
	}{
		{"codex", []string{"codex"}, true},
		{"codex", []string{"/opt/cx/bin/codex"}, true},
		{".codex-wrapped", []string{"/opt/cx/bin/.codex-wrapped"}, true},
		{"codex", []string{"codex", "resume"}, true},
		{"codex", []string{"codex", "resume", "--last"}, true},
		{"codex", []string{"codex", "-m", "some-model", "resume", cxRoot}, true},
		{"codex", []string{"codex", "fork"}, true},
		{"codex", []string{"codex", "fix the tests"}, true},
		{"codex", []string{"codex", "--search", "fix the tests"}, true},
		{"codex", []string{"codex", "--", "exec"}, true},
		{"codex", []string{"codex", "-p", "review"}, true}, // a profile of that name
		{"codex", []string{"codex", "--model=exec"}, true},
		{"codex", []string{"codex", "exec", "fix the tests"}, false},
		{"codex", []string{"codex", "e", "fix the tests"}, false},
		{"codex", []string{"codex", "-c", "a=b", "exec", "x"}, false},
		{"codex", []string{"codex", "--search", "app-server"}, false},
		{"codex", []string{"codex", "app-server"}, false},
		{"codex", []string{"codex", "mcp-server"}, false},
		{"codex", []string{"codex", "queue", "--thread", cxRoot}, false},
		{"codex-code-mode", []string{"/opt/cx/bin/codex-code-mode-host", "--listen", "x"}, false},
		{"codex-linux-san", []string{"/opt/cx/tmp/codex-linux-sandbox", "--"}, false},
		// The sandbox's inner process: the kernel names it codex.
		{"codex", []string{"codex-linux-sandbox", "--sandbox-policy-cwd", "/work/a"}, false},
		{"3", []string{"bwrap", "--as-pid-1"}, false},
		{"nvim", []string{"nvim", "codex"}, false},
		{"codex", nil, false},
	} {
		if got := codexTUI(procInfo{comm: c.comm, argv: c.argv}); got != c.want {
			t.Errorf("codexTUI(comm %q, argv %q) = %v, want %v", c.comm, c.argv, got, c.want)
		}
	}
}

// TestCodexClaimsAPaneByTheProcessOnItsTerminal: the TUI under a shell is
// claimed, with its pid and not its helpers'; a codex on another terminal, one
// with no terminal, and a pane that runs only a subcommand are not.
func TestCodexClaimsAPaneByTheProcessOnItsTerminal(t *testing.T) {
	for _, c := range []struct {
		name  string
		procs func(f *fakeProc)
		want  int // 0: not claimed
	}{
		{"the TUI and its helpers", func(f *fakeProc) {
			f.term(11, 10, "codex", 1, ptsOf(1), "codex", "resume")
			f.term(12, 11, "codex-code-mode", 1, "socket:[1]", "/opt/cx/bin/codex-code-mode-host", "--listen", "x")
			f.term(13, 11, "codex-linux-san", -1, "/dev/null", "/opt/cx/tmp/codex-linux-sandbox", "--")
			f.term(14, 13, "3", -1, "/dev/null", "bwrap", "--as-pid-1")
			f.term(15, 14, "codex", -1, "/dev/null", "codex-linux-sandbox", "--")
		}, 11},
		{"an npm shim: its native child", func(f *fakeProc) {
			f.term(21, 10, "node", 1, ptsOf(1), "node", "/opt/npm/bin/codex")
			f.term(22, 21, "codex", 1, ptsOf(1), "/opt/npm/vendor/codex")
		}, 22},
		{"another terminal", func(f *fakeProc) { f.term(31, 10, "codex", 2, ptsOf(2), "codex") }, 0},
		{"no terminal", func(f *fakeProc) { f.term(41, 10, "codex", -1, "/dev/null", "codex", "a prompt") }, 0},
		{"codex exec on the terminal", func(f *fakeProc) { f.term(51, 10, "codex", 1, ptsOf(1), "codex", "exec", "x") }, 0},
		{"a zombie", func(f *fakeProc) {
			f.term(61, 10, "codex", 1, ptsOf(1), "codex")
			f.state(61, 10, "codex", "Z")
		}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			proc := newFakeProc(t)
			proc.term(10, 1, "zsh", 1, ptsOf(1), "-zsh")
			c.procs(proc)
			got := locateCodex(proc, "")
			ap, ok := got["%1"]
			switch {
			case c.want == 0 && ok:
				t.Fatalf("claimed: %+v", ap)
			case c.want != 0 && (!ok || ap.PID != c.want || ap.Runtime != "codex" || ap.Pane != "%1"):
				t.Fatalf("got %+v (%v), want pid %d", ap, ok, c.want)
			}
		})
	}
}

// TestCodexBindsAPaneToTheSessionItsProcessHoldsOpen: one case per binding
// rule. Every case's process holds other files open too. bind is whether the
// title confirms the binding: what a send must check.
func TestCodexBindsAPaneToTheSessionItsProcessHoldsOpen(t *testing.T) {
	const (
		verified, other, unknown = "verified", "title-other", "title-unknown"
		newer                    = "This window may be showing a newer conversation than the one below. It appears here once its first message is sent."
	)
	for _, c := range []struct {
		name  string
		open  func(h *fakeCodexHome) []string
		title string

		gen, source, bind, note string
	}{
		{name: "no session file yet", open: func(h *fakeCodexHome) []string { return nil }, title: "a", source: "process"},
		{name: "one root", open: func(h *fakeCodexHome) []string { return []string{h.file(1, rootLine(cxRoot))} },
			gen: cxRoot, source: "open-file", bind: unknown},
		{name: "one root among its subagents, its name in the title", open: func(h *fakeCodexHome) []string {
			h.index(named(cxRoot, "Shown"))
			return []string{h.file(1, subLine(cxSub, cxRoot)), h.file(2, rootLine(cxRoot)), h.file(3, subLine(cxSub2, cxRoot))}
		}, title: "\u280b Shown | a", gen: cxRoot, source: "open-file", bind: verified},
		{name: "subagents alone", open: func(h *fakeCodexHome) []string { return []string{h.file(1, subLine(cxSub, cxRoot))} }, source: "process"},
		{name: "a user thread with a parent is not a root", open: func(h *fakeCodexHome) []string {
			return []string{h.file(1, `{"type":"session_meta","payload":{"id":"`+cxSub+`","thread_source":"user","parent_thread_id":"`+cxRoot+`"}}`)}
		}, source: "process"},
		{name: "a thread of another source is not a root", open: func(h *fakeCodexHome) []string {
			return []string{h.file(1, rootLine(cxRoot)), h.file(2, `{"type":"session_meta","payload":{"id":"`+cxSub+`","thread_source":"memory"}}`)}
		}, gen: cxRoot, source: "open-file", bind: unknown},

		// After /new, before the new conversation's first message.
		{name: "one root, the title names no thread", open: func(h *fakeCodexHome) []string {
			h.index(named(cxRoot, "Fix the build"))
			return []string{h.file(1, rootLine(cxRoot))}
		}, title: "a", gen: cxRoot, source: "open-file", bind: other, note: newer},
		{name: "one root, the title names another known thread", open: func(h *fakeCodexHome) []string {
			h.index(named(cxRoot, "Fix the build"), named(cxSecond, "Write docs"))
			return []string{h.file(1, rootLine(cxRoot))}
		}, title: "Write docs | a", gen: cxRoot, source: "open-file", bind: other, note: newer},
		{name: "one root, the title names a thread nobody knows", open: func(h *fakeCodexHome) []string {
			h.index(named(cxRoot, "Fix the build"))
			return []string{h.file(1, rootLine(cxRoot))}
		}, title: "Just renamed | a", gen: cxRoot, source: "open-file", bind: unknown},
		{name: "one root whose name another known thread has too", open: func(h *fakeCodexHome) []string {
			h.index(named(cxRoot, "Same"), named(cxSecond, "Same"))
			return []string{h.file(1, rootLine(cxRoot))}
		}, title: "Same | a", gen: cxRoot, source: "open-file", bind: unknown},
		{name: "one root not named yet, nor does the title", open: func(h *fakeCodexHome) []string {
			h.index(named(cxSecond, "Write docs"))
			return []string{h.file(1, rootLine(cxRoot))}
		}, title: "a", gen: cxRoot, source: "open-file", bind: unknown},

		{name: "two roots, the title names the second", open: func(h *fakeCodexHome) []string {
			h.index(named(cxRoot, "Fix the build"), named(cxSecond, "Old name"), named(cxSecond, "Write docs"))
			return []string{h.file(1, rootLine(cxRoot)), h.file(2, rootLine(cxSecond))}
		}, title: "\u280b Write docs | a", gen: cxSecond, source: "title", bind: verified},
		{name: "two roots, the title carries a name the thread no longer has", open: func(h *fakeCodexHome) []string {
			h.index(named(cxRoot, "Fix the build"), named(cxSecond, "Old name"), named(cxSecond, "Write docs"))
			return []string{h.file(1, rootLine(cxRoot)), h.file(2, rootLine(cxSecond))}
		}, title: "Old name | a", source: "process", note: NoteCodexSeveral},
		{name: "two roots with one name", open: func(h *fakeCodexHome) []string {
			h.index(named(cxRoot, "Same"), named(cxSecond, "Same"))
			return []string{h.file(1, rootLine(cxRoot)), h.file(2, rootLine(cxSecond))}
		}, title: "Same | a", source: "process", note: NoteCodexSeveral},
		{name: "two roots, neither named, a title with no name", open: func(h *fakeCodexHome) []string {
			return []string{h.file(1, rootLine(cxRoot)), h.file(2, rootLine(cxSecond))}
		}, title: "a", source: "process", note: NoteCodexSeveral},

		{name: "a file whose first line is not session_meta", open: func(h *fakeCodexHome) []string {
			return []string{h.file(1, rootLine(cxRoot)), h.file(2, `{"type":"turn_context","payload":{"id":"`+cxSecond+`","thread_source":"user"}}`)}
		}, source: "process", note: NoteCodexUnread},
		{name: "a file that is gone", open: func(h *fakeCodexHome) []string {
			p := h.file(1, rootLine(cxRoot))
			must(h.t, os.Remove(p))
			return []string{p}
		}, source: "process", note: NoteCodexUnread},
		{name: "a file being created", open: func(h *fakeCodexHome) []string {
			p := h.file(2, "")
			must(h.t, os.WriteFile(p, []byte(`{"type":"session_meta","payl`), 0o644))
			return []string{h.file(1, rootLine(cxRoot)), p}
		}, gen: cxRoot, source: "open-file", bind: unknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			proc, home := newFakeProc(t), newFakeCodexHome(t)
			proc.term(10, 1, "zsh", 1, ptsOf(1), "-zsh")
			proc.term(11, 10, "codex", 1, ptsOf(1), "codex")
			proc.open(11, 1, ptsOf(1))
			proc.open(11, 3, filepath.Join(home.root, "logs_2.sqlite"))
			proc.open(11, 4, filepath.Join(home.root, "session_index.jsonl"))
			files := c.open(home)
			for i, f := range files {
				proc.open(11, 20+i, f)
				proc.open(11, 40+i, f) // the same file on two descriptors is one file
			}
			got := locateCodex(proc, c.title)
			ap := got["%1"]
			if len(got) != 1 || ap.Runtime != "codex" || ap.PID != 11 {
				t.Fatalf("not detected: %+v", got)
			}
			if ap.Gen != c.gen || ap.Source != c.source || ap.Bind != c.bind || ap.Note != c.note {
				t.Fatalf("session %q source %q bind %q note %q; want %q %q %q %q", ap.Gen, ap.Source, ap.Bind, ap.Note, c.gen, c.source, c.bind, c.note)
			}
			if (ap.Transcript != "") != (c.gen != "") || (c.gen != "" && !slices.Contains(files, ap.Transcript)) {
				t.Fatalf("session file %q for session %q", ap.Transcript, ap.Gen)
			}
			if ap.Send {
				t.Fatal("a Codex pane claims a send")
			}
		})
	}
}

// TestAResumedCodexThreadIsReadWhereItGoesOn: two open files of ONE thread are
// one session, read from the file that continues the other, in either order.
func TestAResumedCodexThreadIsReadWhereItGoesOn(t *testing.T) {
	h := newFakeCodexHome(t)
	first := h.file(9, rootLine(cxRoot))
	next := h.file(1, `{"type":"session_meta","payload":{"id":"`+cxRoot+`","thread_source":"user","history_base":{"thread_id":"`+cxRoot+`","end_byte_offset":7}}}`)
	for _, files := range [][]string{{first, next}, {next, first}} {
		if ap := ResolveCodexPane(nil, "%1", 0, "", files); ap.Gen != cxRoot || ap.Transcript != next || ap.Note != "" {
			t.Errorf("%+v", ap)
		}
	}
}

// TestCodexBindsWithNoReadableDescriptors: a process whose open files cannot be
// listed is still a Codex window, saying its session could not be read.
func TestCodexBindsWithNoReadableDescriptors(t *testing.T) {
	ap := (*CodexSource)(nil).resolve("%1", 77, 0, "", nil, os.ErrPermission, codexRecord{}, false)
	if ap.Runtime != "codex" || ap.Gen != "" || ap.Note != NoteCodexUnread {
		t.Fatalf("%+v", ap)
	}
}

func TestCodexTitleName(t *testing.T) {
	for title, want := range map[string]string{
		"Fix the build | a":                         "Fix the build",
		"\u2839 Fix the build | a":                  "Fix the build",
		"[ ! ] Action Required Fix the build | a":   "Fix the build",
		"[ ! ] Action Required | Fix the build | a": "Fix the build",
		"left | right | a":                          "left | right",
		"a":                                         "",
		"":                                          "",
	} {
		if got := codexTitleName(title); got != want {
			t.Errorf("codexTitleName(%q) = %q, want %q", title, got, want)
		}
	}
}

// TestAPaneRunningCodexAndAnotherAgentStaysTheOthers: the claim order over one
// listing. Claude Code and opencode keep a pane that also runs a Codex TUI; a
// pane with Codex alone is Codex's.
func TestAPaneRunningCodexAndAnotherAgentStaysTheOthers(t *testing.T) {
	proc, home := newFakeProc(t), newFakeHome(t)
	for i, other := range []string{"claude", "opencode", ""} {
		root := 100 * (i + 1)
		proc.term(root, 1, "zsh", i, ptsOf(i), "-zsh")
		if other != "" {
			proc.term(root+1, root, other, i, ptsOf(i), other)
		}
		proc.term(root+2, root, "codex", i, ptsOf(i), "codex")
	}
	home.session(101, "claude-one", "/work", "idle")
	home.transcript("/work", "claude-one", t0Codex)
	var windows []WindowInfo
	for i := range 3 {
		windows = append(windows, WindowInfo{Session: "s", ID: fmt.Sprintf("@%d", i), Pane: fmt.Sprintf("%%%d", i), PanePID: 100 * (i + 1), TTY: ptsOf(i)})
	}
	tm := Tmux{Claude: ClaudeLocator{Proc: proc.root, Home: home.root}}
	procs, children := tm.Claude.table()
	rts := tm.runtimes()
	attachClaude(windows, func(ps []pane) map[string]ClaudePane { return rts[0].LocatePanes(ps, procs, children) })
	attachAgents(windows, procs, children, rts[1:])
	if w := windows[0]; w.Claude == nil || w.Agent != nil {
		t.Errorf("Claude Code beside Codex: claude %+v agent %+v", w.Claude, w.Agent)
	}
	if w := windows[1]; w.Agent == nil || w.Agent.Runtime != "opencode" {
		t.Errorf("opencode beside Codex: %+v", w.Agent)
	}
	if w := windows[2]; w.Agent == nil || w.Agent.Runtime != "codex" || w.Agent.PID != 302 {
		t.Errorf("Codex alone: %+v", w.Agent)
	}
}

// TestACodexWindowOnTheWire: the host sends the window's runtime, session and
// note, and no status.
func TestACodexWindowOnTheWire(t *testing.T) {
	got := WireWindows([]WindowInfo{
		{Session: "s", ID: "@1", Index: 0, Pane: "%1", Command: "codex", Agent: &AgentPane{Runtime: "codex", Pane: "%1", PID: 5, Gen: cxRoot}},
		{Session: "s", ID: "@2", Index: 1, Pane: "%2", Command: "zsh", Agent: &AgentPane{Runtime: "codex", Pane: "%2", PID: 6, Note: NoteCodexSeveral}},
	}, nil, true, t0Codex)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if w := got[0]; w.Runtime != "codex" || w.Claude || w.AgentSession != cxRoot || w.SessionKey() != "codex:"+cxRoot || w.Status != "" || w.AgentNote != "" {
		t.Errorf("bound: %+v", w)
	}
	if w := got[1]; w.Runtime != "codex" || w.AgentSession != "" || w.SessionKey() != "" ||
		w.AgentNote != "This Codex window has more than one conversation open, and its title does not say which one it is showing. Use the terminal view." {
		t.Errorf("not bound: %+v", w)
	}
}

// TestTheGuardMatchesACodexTUIOnThePanesTerminal: over a fixture /proc, a
// Codex TUI on the pane's terminal is named by the guard; a `codex mcp-server`
// or `codex exec` child of Claude Code, whose controlling terminal IS the
// pane's, is not; and a multiplexer or an opencode below a Codex TUI is named
// instead of it, because those refuse the Terminal view too.
func TestTheGuardMatchesACodexTUIOnThePanesTerminal(t *testing.T) {
	for _, c := range []struct {
		name  string
		procs func(f *fakeProc)
		pid   int
		rule  string
	}{
		{"the TUI", func(f *fakeProc) { f.term(11, 10, "codex", 1, ptsOf(1), "codex") }, 11, "codex"},
		{"the TUI in front of Claude Code", func(f *fakeProc) {
			f.term(21, 10, "claude", 1, ptsOf(1), "claude")
			f.term(22, 10, "codex", 1, ptsOf(1), "codex", "resume")
		}, 22, "codex"},
		{"a TUI on another terminal", func(f *fakeProc) { f.term(31, 10, "codex", 3, ptsOf(3), "codex") }, 0, ""},
		{"Claude Code's own Codex MCP server and exec", func(f *fakeProc) {
			f.term(41, 10, "claude", 1, ptsOf(1), "claude")
			f.term(42, 41, "codex", 1, "pipe:[7]", "codex", "mcp-server")
			f.term(43, 41, "codex", 1, "/dev/null", "codex", "exec", "x")
		}, 0, ""},
		{"a TUI stopped at the shell, Claude Code started after it", func(f *fakeProc) {
			f.term(71, 10, "codex", 1, ptsOf(1), "codex")
			f.stopped(71, 10, "codex", 1)
			f.term(72, 10, "claude", 1, ptsOf(1), "claude")
		}, 0, ""},
		{"an opencode stopped at the shell still refuses", func(f *fakeProc) {
			f.term(81, 10, "opencode", 1, ptsOf(1), "opencode")
			f.stopped(81, 10, "opencode", 1)
		}, 81, "opencode"},
		{"a multiplexer below the TUI", func(f *fakeProc) {
			f.term(51, 10, "codex", 1, ptsOf(1), "codex")
			f.term(52, 51, "tmux: client", 1, ptsOf(1), "tmux", "attach")
		}, 52, "multiplexer client"},
		{"an opencode beside the TUI", func(f *fakeProc) {
			f.term(61, 10, "codex", 1, ptsOf(1), "codex")
			f.term(62, 10, "opencode", 1, ptsOf(1), "opencode")
		}, 62, "opencode"},
	} {
		t.Run(c.name, func(t *testing.T) {
			proc := newFakeProc(t)
			proc.term(10, 1, "zsh", 1, ptsOf(1), "-zsh")
			c.procs(proc)
			got, found, err := PaneProcs{Proc: proc.root}.InTree(10)
			if err != nil || found != (c.pid != 0) || got.PID != c.pid || got.Rule != c.rule {
				t.Fatalf("found %v %+v (%v); want pid %d rule %q", found, got, err, c.pid, c.rule)
			}
		})
	}
}

// TestOnlyTheTerminalViewTypesIntoACodexPane, end to end through the host's
// entry points that type: the Terminal view's box (AnyPane) reaches a Codex
// window, by window, and a Claude Code window with a Codex TUI in front; every
// rendered-view paste and an answer into them is refused in the Codex words,
// typing nothing. A Claude Code window that merely runs a Codex MCP server is
// pasted into (the control).
func TestOnlyTheTerminalViewTypesIntoACodexPane(t *testing.T) {
	proc := newFakeProc(t)
	proc.term(1100, 1, "zsh", 11, ptsOf(11), "-zsh") // %11: Codex
	proc.term(1110, 1100, "codex", 11, ptsOf(11), "codex")
	proc.term(1200, 1, "zsh", 12, ptsOf(12), "-zsh") // %12: Claude Code, Codex in front
	proc.term(1210, 1200, "claude", 12, ptsOf(12), "claude")
	proc.term(1220, 1200, "codex", 12, ptsOf(12), "codex")
	proc.term(1300, 1, "zsh", 13, ptsOf(13), "-zsh") // %13: Claude Code with a Codex MCP server
	proc.term(1310, 1300, "claude", 13, ptsOf(13), "claude")
	proc.term(1320, 1310, "codex", 13, "pipe:[9]", "codex", "mcp-server")
	b := &windowsBackend{windows: []WindowInfo{
		{Session: "s", ID: "@1", Index: 0, Active: true, Pane: "%11", PanePID: 1100, Command: "codex", Agent: &AgentPane{Runtime: "codex", Pane: "%11", PID: 1110, Gen: cxRoot}},
		{Session: "s", ID: "@2", Index: 1, Pane: "%12", PanePID: 1200, Command: "codex", Claude: &ClaudePane{Pane: "%12", Gen: "g2"}},
		{Session: "s", ID: "@3", Index: 2, Pane: "%13", PanePID: 1300, Command: "claude", Claude: &ClaudePane{Pane: "%13", Gen: "g3"}},
	}}
	var typed []string
	g := guardedBackend{windowsBackend: b, proc: proc.root, mu: &sync.Mutex{}, typed: &typed, roots: map[string]int{"%11": 1100, "%12": 1200, "%13": 1300}}
	d := newDrivenMuster(t)
	d.run(t, wrapped{g}, nil, true)
	ask := &mirror.AskTyping{Questions: hostAskQs, Choices: []askq.Choice{{Picks: []int{1}}}}
	const refused = "Not sent from here: Codex runs in this pane, and muster does not type into it from this view, " +
		"because Enter there can answer a prompt Codex is showing, such as an approval. Type it in the terminal."
	for i, c := range []struct {
		m         mirror.Msg
		err, kind string
	}{
		{mirror.Msg{Type: mirror.TypePaste, Window: "@1", Text: "terminal", AnyPane: true}, "", ""},
		{mirror.Msg{Type: mirror.TypePaste, Window: "@2", Text: "terminal", AnyPane: true}, "", ""},
		{mirror.Msg{Type: mirror.TypePaste, Window: "@3", Text: "rendered"}, "", ""},
		{mirror.Msg{Type: mirror.TypePaste, Window: "@1", Text: "no"}, refused, "codex"},
		// The gated send, on a host that did not turn it on.
		{mirror.Msg{Type: mirror.TypePaste, Window: "@1", Text: "no", Runtime: "codex"},
			"Not sent: replying to Codex from muster is not turned on for this computer. Type it in the terminal.", "codex-off"},
		{mirror.Msg{Type: mirror.TypePaste, Window: "@2", Text: "no"}, refused, "codex"},
		{mirror.Msg{Type: mirror.TypeAnswer, Window: "@2", Ask: ask}, refused, ""},
	} {
		c.m.ID, c.m.Session = uint32(i+1), "s"
		d.send(t, c.m)
		typ := mirror.TypePasted
		if c.m.Type == mirror.TypeAnswer {
			typ = mirror.TypeAnswered
		}
		var a mirror.Msg
		waitUntil(t, "the host's answer", func() bool {
			for _, m := range d.of(typ) {
				if m.ID == c.m.ID {
					a = m
					return true
				}
			}
			return false
		})
		if a.Error != c.err || (typ == mirror.TypePasted && a.Refusal != c.kind) {
			t.Errorf("%d: %s into %s (any pane %v) answered %q (kind %q); want %q (%q)", i, c.m.Type, c.m.Window, c.m.AnyPane, a.Error, a.Refusal, c.err, c.kind)
		}
	}
	_, _, _, pasted, _ := b.snapshot()
	if want := []string{"%11 terminal", "%12 terminal", "%13 rendered"}; !slices.Equal(pasted, want) {
		t.Errorf("pasted %q, want %q", pasted, want)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(typed) != 0 {
		t.Errorf("an answer was typed into %q", typed)
	}
}
