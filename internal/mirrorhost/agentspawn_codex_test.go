package mirrorhost

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

const cxPrompt = mirror.SpawnPreface + " on host-a."

func codexWidgets(prompt string) mirror.AgentSpawnReq {
	return mirror.AgentSpawnReq{Runtime: "codex", Repo: "acme/widgets", Prompt: prompt, Name: "#9 fix the typo"}
}

// TestACodexSpawnsWholeCommandLine: every word, literally. Without the host's opt-in
// it has the limits it is given; with it, Codex's one bypass flag in their place. The
// trust is for the worktree alone, and neither the prompt nor the MCP secret is there.
func TestACodexSpawnsWholeCommandLine(t *testing.T) {
	const (
		wrapper = `p=$(cat -- "$1" && printf x) || exit 97; p=${p%x}; rm -f -- "$1"; shift; exec "$@" "$p"`
		dir     = "/home/dev.one/agents/acme__widgets/7"
		mcp     = `mcp_servers.muster={enabled=true,url="http://127.0.0.1:47000/mcp",http_headers={"X-Muster-Client"="codex"},` +
			`http_headers_helper="printf '{\"Authorization\":\"Bearer %s\"}' \"$(cat '/state/mcp-secret')\"",tool_timeout_sec=660,` +
			`tools={attention_ask={approval_mode="approve"},attention_wait={approval_mode="approve"},attention_cancel={approval_mode="approve"},` +
			`chief_ask={approval_mode="approve"},track_task={approval_mode="approve"},agent_report_done={approval_mode="approve"},task_get={approval_mode="approve"}}}`
	)
	tools, err := codexMCP(&spawnMCPEndpoint{URL: "http://127.0.0.1:47000/mcp", SecretFile: "/state/mcp-secret"}, "agent")
	if err != nil {
		t.Fatal(err)
	}
	head := []string{"/bin/sh", "-l", "-c", wrapper, "/bin/sh", "/run/p/7", "/opt/codex", "-c", "check_for_update_on_startup=false",
		"-c", `projects={"/home/dev.one/agents/acme__widgets/7"={trust_level="trusted"}}`}
	for _, c := range []struct {
		name  string
		tools []string
		skip  bool
		want  []string
	}{
		{"as it ships", nil, false, append(slices.Clone(head), "-c", `sandbox_mode="workspace-write"`, "--")},
		{"with the endpoint", tools, false, append(slices.Clone(head), "-c", mcp, "-c", `sandbox_mode="workspace-write"`, "--")},
		{"with the opt-in", nil, true, append(slices.Clone(head), "--dangerously-bypass-approvals-and-sandbox", "--")},
	} {
		if got := codexSpawnArgv("/bin/sh", "/run/p/7", []string{"/opt/codex"}, codexTrust("trusted", dir), c.tools, []string{"-c", `sandbox_mode="workspace-write"`}, c.skip); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	// The chief and an officer run each of the tools muster serves them with no question
	// of Codex's; an officer's client says that it is one (wording, never a power).
	for kind, want := range map[string]string{
		"chief": mcp[:strings.Index(mcp, "tools={")] + `default_tools_approval_mode="approve"}`,
		"officer": strings.Replace(mcp[:strings.Index(mcp, "tools={")], `"X-Muster-Client"="codex"`, `"X-Muster-Client"="codex","X-Muster-Spawn-Kind"="officer"`, 1) +
			`default_tools_approval_mode="approve"}`,
		"update": mcp,
	} {
		got, err := codexMCP(&spawnMCPEndpoint{URL: "http://127.0.0.1:47000/mcp", SecretFile: "/state/mcp-secret"}, kind)
		if err != nil || !slices.Equal(got, []string{"-c", want}) {
			t.Errorf("%s:\n got %q, %v\nwant %q", kind, got, err, want)
		}
	}
	if got, err := codexMCP(nil, "agent"); got != nil || err != nil {
		t.Errorf("no endpoint: %q, %v", got, err)
	}
	for _, ep := range []spawnMCPEndpoint{{URL: `http://127.0.0.1:1/"mcp`, SecretFile: "/s"}, {URL: "http://127.0.0.1:1/mcp", SecretFile: "/s'; id"}} {
		if got, err := codexMCP(&ep, "agent"); err == nil {
			t.Errorf("%+v was put on a command line: %q", ep, got)
		}
	}
}

// TestACodexSpawnRefusedFromTheRequestAlone: what the host refuses before any git
// call, whatever muster sent.
func TestACodexSpawnRefusedFromTheRequestAlone(t *testing.T) {
	model := codexWidgets(cxPrompt)
	model.Model = "openrouter/acme/model"
	scratch := codexWidgets(mirror.OfficerSpawnPreface + ".")
	scratch.Scratch = true
	for name, c := range map[string]struct {
		req  mirror.AgentSpawnReq
		says string
	}{
		"a model":    {model, "a model for codex"},
		"a secret":   {codexWidgets(cxPrompt + " Use token ghp_" + strings.Repeat("a1B2", 9)), "looks like a password or a key"},
		"no preface": {codexWidgets("update"), "does not begin with muster's preface"},
		"an officer's window in a repository and in none": {scratch, "a scratch spawn names no repository"},
	} {
		u := newSpawnUnit(t)
		u.c.cfg.AgentSpawn.CodexBin = "/bin/sh"
		if _, e := u.spawn(t, 5, c.req); e == nil || !strings.Contains(e.detail, c.says) {
			t.Errorf("%s: %+v", name, e)
		}
		if n := u.gitCalls(); n != 0 {
			t.Errorf("%s: git ran %d times", name, n)
		}
	}
}

// TestHowACodexTurnEndedIsReadFromItsFile: the end of the last turn's last message,
// named by the turn; nothing while one runs, for a window the chief did not start, or
// before any turn. A secret in it is not sent.
func TestHowACodexTurnEndedIsReadFromItsFile(t *testing.T) {
	end := func(l *codexLog, turn, said string) *codexLog {
		return l.event(`{"type":"task_complete","turn_id":"` + turn + `","last_agent_message":` + said + `}`)
	}
	for _, c := range []struct {
		name     string
		log      func(*codexLog)
		dispatch int64
		want     map[string]mirror.WindowOutcome
	}{
		{"it said it is done", func(l *codexLog) {
			end(l.start("t1").user("go").agent("Working."), "t1", `"All good.\n\nMUSTER-DONE: fixed the typo"`)
		}, 7, map[string]mirror.WindowOutcome{"@1": {Mark: "t1", Lines: []string{"All good.", "MUSTER-DONE: fixed the typo"}}}},
		{"a later turn", func(l *codexLog) {
			end(end(l.start("t1").user("go"), "t1", `"MUSTER-DONE: x"`).start("t2").user("more"), "t2", `"Which one?"`)
		}, 7, map[string]mirror.WindowOutcome{"@1": {Mark: "t2", Lines: []string{"Which one?"}}}},
		{"no words", func(l *codexLog) { end(l.start("t1").user("go"), "t1", `null`) }, 7, map[string]mirror.WindowOutcome{"@1": {Mark: "t1"}}},
		{"a long message keeps its end", func(l *codexLog) {
			end(l.start("t1").user("go"), "t1", `"`+strings.Repeat("word ", 9000)+`\nMUSTER-DONE: long"`)
		}, 7, nil},
		{"a turn is running", func(l *codexLog) { end(l.start("t1").user("go"), "t1", `"MUSTER-DONE: x"`).start("t2").user("more") }, 7, map[string]mirror.WindowOutcome{}},
		{"no turn yet", func(*codexLog) {}, 7, map[string]mirror.WindowOutcome{}},
		{"the owner's own window", func(l *codexLog) { end(l.start("t1").user("go"), "t1", `"MUSTER-DONE: x"`) }, 0, map[string]mirror.WindowOutcome{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newCodexLog(t, cxRoot)
			c.log(l)
			src := NewCodexSource()
			ap := src.resolve("%1", 1, 0, "", []string{l.path}, nil, codexRecord{}, false)
			got := src.codexOutcomes([]WindowInfo{{ID: "@1", Dispatch: c.dispatch, Agent: &ap}})
			if c.want == nil {
				if o := got["@1"]; len(o.Lines) == 0 || o.Lines[len(o.Lines)-1] != "MUSTER-DONE: long" {
					t.Fatalf("the last line is lost: %q", o.Lines)
				}
				return
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
	l := newCodexLog(t, cxRoot)
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	end(l.start("t1").user("go"), "t1", `"MUSTER-DONE: pushed with `+secret+`"`)
	src := NewCodexSource()
	ap := src.resolve("%1", 1, 0, "", []string{l.path}, nil, codexRecord{}, false)
	if got := src.codexOutcomes([]WindowInfo{{ID: "@1", Dispatch: 7, Agent: &ap}})["@1"]; len(got.Lines) != 1 || strings.Contains(got.Lines[0], secret) {
		t.Fatalf("the secret is in %q", got.Lines)
	}
}

// resumeHost is a host that reopens Codex conversations of cx, whose processes are
// proc's, and records the window it would open.
type resumeHost struct {
	Tmux
	opened [][]string // directory, then argv
}

func (r *resumeHost) NewResumeWindow(_ context.Context, _, _, dir string, argv []string) (string, error) {
	r.opened = append(r.opened, append([]string{dir}, argv...))
	return "@9", nil
}

func newResumeHost(cx *fakeCodexHome, proc *fakeProc) (*Client, *resumeHost) {
	b := &resumeHost{Tmux: Tmux{Claude: ClaudeLocator{Proc: proc.root}, Codex: NewCodexSource()}}
	return &Client{log: log.New(io.Discard, "", 0), cfg: Config{Interactive: true, ResumeSpawn: true, Backend: b, CodexHome: cx.root,
		AgentSpawn: AgentSpawnConfig{CodexBin: "/bin/sh"}}}, b
}

// Unwrap: tmuxOf finds the Tmux inside.
func (r *resumeHost) Unwrap() Backend { return r.Tmux }

func codexMeta(id, cwd string) string {
	return `{"timestamp":"t","type":"session_meta","payload":{"id":"` + id + `","cwd":"` + cwd + `","thread_source":"user"}}`
}

// TestAClosedCodexConversationIsReopenedWhereItWorked: found by its id in its file
// (never by a name that holds another's), opened in its directory by exactly
// `codex resume <id>`, trusted nowhere: in a worktree this host made, with the owner's
// limits, and marked untrusted, from its directory up, once a .codex is checked out.
func TestAClosedCodexConversationIsReopenedWhereItWorked(t *testing.T) {
	work, agents := realOrClean(t.TempDir()), realOrClean(t.TempDir())
	own, theirs := filepath.Join(agents, "acme__widgets", "7"), filepath.Join(agents, "acme__widgets", "8")
	must(t, os.MkdirAll(own, 0o755))
	must(t, os.MkdirAll(filepath.Join(theirs, "web"), 0o755))
	must(t, os.MkdirAll(filepath.Join(theirs, ".codex"), 0o755))
	must(t, os.MkdirAll(filepath.Join(work, ".codex"), 0o755))
	for _, c := range []struct {
		name, cwd string
		want      []string
	}{
		{"the owner's directory", work, []string{work, "/bin/sh", "-c", "check_for_update_on_startup=false", "resume", cxRoot}},
		{"a worktree this host made", own, []string{own, "/bin/sh", "-c", "check_for_update_on_startup=false",
			"-c", `sandbox_mode="read-only"`, "resume", cxRoot}},
		{"below a .codex checked out since", filepath.Join(theirs, "web"), []string{filepath.Join(theirs, "web"), "/bin/sh", "-c", "check_for_update_on_startup=false",
			"-c", `projects={"` + theirs + `/web"={trust_level="untrusted"},"` + theirs + `"={trust_level="untrusted"},"` + filepath.Dir(theirs) + `"={trust_level="untrusted"}}`,
			"-c", `sandbox_mode="read-only"`, "resume", cxRoot}},
	} {
		cx, proc := newFakeCodexHome(t), newFakeProc(t)
		proc.open(1, 0, "/dev/null")
		must(t, os.Symlink(filepath.Join(proc.root, "1"), filepath.Join(proc.root, "self")))
		p := cx.file(1, codexMeta(cxRoot, c.cwd))
		must(t, os.WriteFile(filepath.Join(cx.root, "config.toml"), []byte("sandbox_mode = \"read-only\"\n"), 0o644))
		must(t, os.Rename(p, filepath.Join(filepath.Dir(p), "rollout-2026-01-02T03-04-01-"+cxRoot+".jsonl")))
		// Another conversation's file whose name holds this one's id too.
		p = cx.file(2, codexMeta(cxSecond, "/nowhere"))
		must(t, os.Rename(p, filepath.Join(filepath.Dir(p), "rollout-2026-01-02T03-04-02-"+cxRoot+"-"+cxSecond+".jsonl")))
		cl, b := newResumeHost(cx, proc)
		cl.cfg.AgentSpawn.Dir = agents
		w, err := cl.resume(context.Background(), "codex", cxRoot, true)
		if err != nil || w.Window != "@9" {
			t.Fatalf("%s: %+v, %v", c.name, w, err)
		}
		if len(b.opened) != 1 || !slices.Equal(b.opened[0], c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, b.opened, c.want)
		}
		// Once is all, whatever muster asks: the host's own limit.
		if _, err := cl.resume(context.Background(), "codex", cxRoot, true); mirrorRefusal(err) != "limited" || len(b.opened) != 1 {
			t.Errorf("%s: a second resume: %v, %d windows", c.name, err, len(b.opened))
		}
	}
}

func mirrorRefusal(err error) string {
	if e, ok := err.(*errResume); ok {
		return e.kind
	}
	return ""
}

// TestACodexConversationThatIsNotReopened: each reason, and no window.
func TestACodexConversationThatIsNotReopened(t *testing.T) {
	work := realOrClean(t.TempDir())
	for _, c := range []struct {
		name, runtime, id string
		offered           bool
		set               func(cx *fakeCodexHome, proc *fakeProc, file string)
		kind              string
	}{
		{name: "a process holds its file", runtime: "codex", id: cxRoot, offered: true, kind: "live", set: func(_ *fakeCodexHome, proc *fakeProc, file string) {
			proc.add(30, 1, "codex", work, "codex")
			proc.open(30, 5, file)
		}},
		{name: "a process holds only its lock", runtime: "codex", id: cxRoot, offered: true, kind: "live", set: func(cx *fakeCodexHome, proc *fakeProc, _ string) {
			proc.add(30, 1, "codex", work, "codex", "app-server")
			proc.open(30, 5, cx.root+"/thread-writer-locks/"+cxRoot+".lock")
		}},
		{name: "a Codex whose files cannot be read", runtime: "codex", id: cxRoot, offered: true, kind: "live", set: func(_ *fakeCodexHome, proc *fakeProc, _ string) {
			proc.add(30, 1, "codex", work, "codex")
			must(proc.t, os.WriteFile(filepath.Join(proc.root, "30", "fd"), nil, 0o644))
		}},
		{name: "not on this host", runtime: "codex", id: cxSecond, offered: true, kind: "not_here"},
		{name: "not an id", runtime: "codex", id: "--last", offered: true, kind: "invalid"},
		{name: "a name", runtime: "codex", id: "Fix the build", offered: true, kind: "invalid"},
		{name: "a Claude Code host's lookup", runtime: "claude", id: cxRoot, offered: true, kind: "not_here"},
		{name: "a runtime nobody reopens", runtime: "sh", id: cxRoot, offered: true, kind: "unsupported"},
		{name: "without -resume-spawn", runtime: "codex", id: cxRoot, kind: "unsupported"},
		{name: "its directory is gone", runtime: "codex", id: cxRoot, offered: true, kind: "no_cwd", set: func(_ *fakeCodexHome, proc *fakeProc, file string) {
			must(proc.t, os.WriteFile(file, []byte(codexMeta(cxRoot, work+"/gone")+"\n"), 0o644))
		}},
		{name: "a subagent's", runtime: "codex", id: cxRoot, offered: true, kind: "not_here", set: func(_ *fakeCodexHome, proc *fakeProc, file string) {
			must(proc.t, os.WriteFile(file, []byte(subLine(cxRoot, cxSecond)+"\n"), 0o644))
		}},
	} {
		cx, proc := newFakeCodexHome(t), newFakeProc(t)
		proc.open(1, 0, "/dev/null")
		must(t, os.Symlink(filepath.Join(proc.root, "1"), filepath.Join(proc.root, "self")))
		p := cx.file(1, codexMeta(cxRoot, work))
		file := filepath.Join(filepath.Dir(p), "rollout-2026-01-02T03-04-01-"+cxRoot+".jsonl")
		must(t, os.Rename(p, file))
		if c.set != nil {
			c.set(cx, proc, file)
		}
		cl, b := newResumeHost(cx, proc)
		cl.cfg.ResumeLocator = ClaudeLocator{Home: t.TempDir(), Proc: proc.root}
		_, err := cl.resume(context.Background(), c.runtime, c.id, c.offered)
		if got := mirrorRefusal(err); got != c.kind || len(b.opened) != 0 {
			t.Errorf("%s: refused %q (%v), %d windows; want %q and none", c.name, got, err, len(b.opened), c.kind)
		}
	}
}

// TestCodexsLimitsAreItsOwnersOrTheDefaults: what a start puts above a project's
// configuration, and never anything looser than the owner's own file says.
func TestCodexsLimitsAreItsOwnersOrTheDefaults(t *testing.T) {
	write, ask, read := `sandbox_mode="workspace-write"`, `approval_policy="on-request"`, `sandbox_mode="read-only"`
	for name, c := range map[string]struct {
		config string
		want   []string
	}{
		"nothing set":                 {"model = \"m\"\n", []string{"-c", write, "-c", ask}},
		"read-only":                   {"sandbox_mode = \"read-only\" # mine\r\n", []string{"-c", read, "-c", ask}},
		"only commented out":          {"# sandbox_mode = \"read-only\"\n", []string{"-c", write, "-c", ask}},
		"the loosest is not repeated": {"sandbox_mode = \"danger-full-access\"\napproval_policy = \"never\"\n", nil},
		"a finer approval policy":     {"approval_policy = { granular = { rules = true } }\n", []string{"-c", write}},
		"only in a table":             {"[x]\nsandbox_mode = \"read-only\"\n", []string{"-c", ask}},
		"said twice":                  {"sandbox_mode = \"workspace-write\"\n[x]\nsandbox_mode = \"read-only\"\n", []string{"-c", ask}},
		"a permission profile":        {"default_permissions = \":read-only\"\n", nil},
		"a profile":                   {"profile = \"careful\"\n", nil},
	} {
		home := t.TempDir()
		must(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(c.config), 0o644))
		if got := codexLimits(home, filepath.Join(home, "none"), true); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if got := codexLimits(home, home, true); got != nil {
			t.Errorf("%s, on a machine with its own Codex configuration: %q", name, got)
		}
	}
	if got := codexLimits(t.TempDir(), "/nonexistent", true); got != nil {
		t.Errorf("no file to read: %q", got)
	}
	// Where muster gives no trust, Codex's own default may be stricter: it is left alone.
	home := t.TempDir()
	must(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("sandbox_mode = \"read-only\"\n"), 0o644))
	if got := codexLimits(home, "/nonexistent", false); !slices.Equal(got, []string{"-c", read}) {
		t.Errorf("not trusted: %q", got)
	}
}

// TestADirectoryCodexWouldReadSettingsFrom: a .codex of any kind, in the directory or
// above it inside the agents directory, through a link or not.
func TestADirectoryCodexWouldReadSettingsFrom(t *testing.T) {
	root := realOrClean(t.TempDir())
	mk := func(p string) string {
		p = filepath.Join(root, p)
		must(t, os.MkdirAll(p, 0o755))
		return p
	}
	mk("a/1/.codex")
	mk("a/3/web/.codex")
	must(t, os.WriteFile(filepath.Join(mk("a/4"), ".codex"), nil, 0o644))
	must(t, os.Symlink("/nonexistent", filepath.Join(mk("a/5"), ".codex")))
	link := filepath.Join(mk("a/6"), "in")
	must(t, os.Symlink(mk("a/1/web"), link))
	for cwd, want := range map[string]bool{mk("a/1"): true, mk("a/1/web/x"): true, mk("a/2"): false, mk("a/3"): false, mk("a/3/web"): true,
		mk("a/4"): true, mk("a/5"): true, link: true} {
		if dirs, has := codexProject(root, cwd); has != want || !slices.Contains(dirs, cwd) {
			t.Errorf("%s: %v in %q", cwd, has, dirs)
		}
	}
	if dirs, _ := codexProject(root, mk("a/1/web")); !slices.Equal(dirs, []string{root + "/a/1/web", root + "/a/1", root + "/a"}) {
		t.Errorf("read %q", dirs)
	}
}

// TestASessionInTheAgentsDirectoryIsAStartedOne: whatever its tag, and by either
// directory a Codex has. One muster did not mark untrusted warns on its window once a
// .codex is checked out there; the owner's own Codex elsewhere does neither.
func TestASessionInTheAgentsDirectoryIsAStartedOne(t *testing.T) {
	const warn = "The branch checked out here has its own Codex settings. Do not type /new in this window: " +
		"it can run that branch's commands with no sandbox and no question. Close the window instead."
	if len(warn) > mirror.MaxAgentNote {
		t.Fatalf("the warning is cut: %d bytes", len(warn))
	}
	agents, mine := realOrClean(t.TempDir()), realOrClean(t.TempDir())
	clean, theirs := filepath.Join(agents, "acme__widgets", "7"), filepath.Join(agents, "acme__widgets", "8")
	for _, d := range []string{clean, filepath.Join(theirs, ".codex"), filepath.Join(mine, ".codex")} {
		must(t, os.MkdirAll(d, 0o755))
	}
	codex := func(cwd string, off bool) *AgentPane {
		return &AgentPane{Runtime: "codex", Note: "before", Codex: &CodexPane{Cwd: cwd, ProjectOff: off}}
	}
	c := &Client{cfg: Config{AgentSpawn: AgentSpawnConfig{Dir: agents}}}
	for name, x := range map[string]struct {
		w       WindowInfo
		started bool
		note    string
	}{
		"a clean worktree":         {WindowInfo{Cwd: clean, Agent: codex(clean, false)}, true, "before"},
		"a branch with settings":   {WindowInfo{Cwd: theirs, Agent: codex(theirs, false)}, true, warn},
		"by the session's alone":   {WindowInfo{Cwd: mine, Agent: codex(theirs, false)}, true, warn},
		"by the process's alone":   {WindowInfo{Cwd: theirs, Agent: codex("", false)}, true, warn},
		"started as untrusted":     {WindowInfo{Cwd: theirs, Agent: codex(theirs, true)}, true, "before"},
		"the owner's own":          {WindowInfo{Cwd: mine, Agent: codex(mine, false)}, false, "before"},
		"Claude Code, in one":      {WindowInfo{Cwd: clean, Claude: &ClaudePane{}}, true, ""},
		"a directory not readable": {WindowInfo{Agent: codex("", false)}, false, "before"},
	} {
		before := x.w.Agent
		x.w.Session, x.w.ID = "s", "@1"
		ws := []WindowInfo{x.w}
		c.markStarted(ws)
		note := ""
		if a := ws[0].Agent; a != nil {
			note = a.Note
		}
		if ws[0].Started != x.started || note != x.note {
			t.Errorf("%s: started %v, note %q", name, ws[0].Started, note)
		}
		if before != nil && before.Note != "before" {
			t.Errorf("%s: the locator's own pane was written to", name)
		}
		if got := WireWindows(ws, nil, true, time.Now()); len(got) != 1 || got[0].Started != x.started {
			t.Errorf("%s: sent as %+v", name, got)
		}
	}
	for want, argv := range map[bool][]string{
		true:  {"codex", "-c", `projects={"/w"={trust_level="untrusted"}}`, "--", "go"},
		false: {"codex", "-c", `projects={"/w"={trust_level="trusted"}}`, "--", `projects={"/w"={trust_level="untrusted"}}`},
	} {
		if got := codexProjectOff(argv); got != want {
			t.Errorf("%q: %v", argv, got)
		}
	}
}
