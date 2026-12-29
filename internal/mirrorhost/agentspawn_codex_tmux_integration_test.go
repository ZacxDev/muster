//go:build tmuxit

package mirrorhost

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE HOST SPAWN FOR Codex (agentspawn_codex.go) against REAL tmux, git and /proc,
// with a stub codex that does what the real one was measured doing: it opens its
// conversation's session file and lock, keeps them open, and writes its turn.

const cxStubThread = "01900000-0000-7000-8000-0000000000d1"

type cxRig struct {
	*spawnRig
	codexDir, mode string
}

func newCXRig(t *testing.T) *cxRig {
	t.Helper()
	r := &cxRig{spawnRig: newSpawnRig(t)}
	r.codexDir, r.mode = filepath.Join(r.tmp, "codex-home"), filepath.Join(r.tmp, "cx-mode")
	sessions := filepath.Join(r.codexDir, "sessions", "2026", "01", "02")
	for _, d := range []string{sessions, filepath.Join(r.codexDir, "thread-writer-locks")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.tm = Tmux{Codex: NewCodexSource()}
	r.c.cfg.Backend = r.tm
	r.c.cfg.CodexHome = r.codexDir
	r.c.cfg.AgentSpawn.Rate = "100/10m"
	r.c.cfg.AgentSpawn.CodexBin = filepath.Join(r.tmp, "bin", "codex")
	r.c.cfg.AgentSpawn.BindWait = 10 * time.Second
	file := filepath.Join(sessions, "rollout-2026-01-02T03-04-05-"+cxStubThread+".jsonl")
	line := func(typ, payload string) string {
		return `printf '%s\n' '{"timestamp":"2026-01-02T03:04:05.000Z","ordinal":0,"type":"` + typ + `","payload":` + payload + `}' >&7` + "\n"
	}
	// The stay is a bash named codex: a coreutils sleep would not start under that name.
	writeExec(t, r.c.cfg.AgentSpawn.CodexBin, "#!/usr/bin/env bash\nd=$(basename \"$PWD\")\n"+
		"printf '%s\\0' \"$@\" > "+r.recs+"/cx-$d.tmp && mv "+r.recs+"/cx-$d.tmp "+r.recs+"/cx-$d\n"+
		"case \"$(cat "+r.mode+" 2>/dev/null)\" in\nends) exit 1 ;;\nscreen) exec -a codex bash -c 'while :; do sleep 1; done' ;;\nesac\n"+
		"exec 7>>"+file+" 8>"+filepath.Join(r.codexDir, "thread-writer-locks", cxStubThread+".lock")+"\n"+
		`printf '{"timestamp":"t","type":"session_meta","payload":{"id":"`+cxStubThread+`","cwd":"%s","thread_source":"user"}}\n' "$PWD" >&7`+"\n"+
		line("event_msg", `{"type":"task_started","turn_id":"t1"}`)+
		line("event_msg", `{"type":"task_complete","turn_id":"t1","last_agent_message":"MUSTER-DONE: fixed the typo"}`)+
		"exec -a codex bash -c 'while :; do sleep 1; done'\n")
	return r
}

func (r *cxRig) set(t *testing.T, mode string) {
	t.Helper()
	if err := os.WriteFile(r.mode, []byte(mode), 0o644); err != nil {
		t.Fatal(err)
	}
}

// window is dispatch d's window in a fresh listing, and all of them.
func (r *cxRig) window(t *testing.T, d int64) (WindowInfo, []WindowInfo) {
	t.Helper()
	ws, err := r.tm.Windows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range ws {
		if w.Dispatch == d {
			return w, ws
		}
	}
	return WindowInfo{}, ws
}

// TestTmuxASpawnedCodexIsBoundAndReportsItsEnd: the prompt reaches Codex whole and
// last, in a fresh tagged worktree; the answer names the conversation the window's own
// process opened; the listing says how its turn ended; and Claude Code's state file,
// where a Claude Code spawn writes its trust, is untouched.
func TestTmuxASpawnedCodexIsBoundAndReportsItsEnd(t *testing.T) {
	r := newCXRig(t)
	if why := r.c.codexOff(context.Background()); why != "" {
		t.Fatalf("Codex is not offered: %s", why)
	}
	prompt := mirror.SpawnPreface + "; it's \"$(id)\" `id`\n--help\n"
	w, e := r.spawn(t, 7, codexWidgets(prompt))
	if e != nil {
		t.Fatalf("refused: %+v", e)
	}
	if w.AgentSession != cxStubThread || w.Branch != "muster/7-9-fix-the-typo" || w.Session != "agents" {
		t.Fatalf("answered %+v", w)
	}
	if got := r.tmux(t, "display-message", "-p", "-t", w.Window, "#{window_name}"); got != "cx-7-9-fix-the-typo" {
		t.Errorf("the window is %q", got)
	}
	b, _ := os.ReadFile(filepath.Join(r.recs, "cx-7"))
	want := "-c\x00check_for_update_on_startup=false\x00-c\x00projects={\"" + w.Worktree + "\"={trust_level=\"trusted\"}}\x00--\x00" + prompt + "\x00"
	if string(b) != want {
		t.Errorf("codex was given\n%q\nwant\n%q", b, want)
	}
	if b, _ := os.ReadFile(r.c.cfg.AgentSpawn.ClaudeState); string(b) != trustStateFixture {
		t.Error("Claude Code's state file was written for a Codex spawn")
	}
	if _, err := os.Stat(filepath.Join(promptDir(r.c.cfg.AgentSpawn.RuntimeDir), "7")); !os.IsNotExist(err) {
		t.Error("the prompt file is still there")
	}
	wi, ws := r.window(t, 7)
	if wi.Agent == nil || wi.Agent.Gen != cxStubThread || wi.Agent.Status != mirror.StatusIdle {
		t.Fatalf("listed as %+v", wi.Agent)
	}
	if got := r.tm.Codex.codexOutcomes(ws)[wi.ID]; got.Mark != "t1" || !slices.Equal(got.Lines, []string{"MUSTER-DONE: fixed the typo"}) {
		t.Fatalf("its end: %+v", got)
	}
}

// TestTmuxARepositorysOwnCodexSettingsAreNotTrusted: with a .codex on the branch the
// worktree is marked untrusted, whoever started the agent is told why it waits, and the
// owner's limits are on the command line above anything a project says.
func TestTmuxARepositorysOwnCodexSettingsAreNotTrusted(t *testing.T) {
	r := newCXRig(t)
	if err := os.WriteFile(filepath.Join(r.codexDir, "config.toml"), []byte("sandbox_mode = \"read-only\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(r.tmp, "seed")
	gitIn(t, seed, "checkout", "-q", "-b", "theirs")
	if err := os.MkdirAll(filepath.Join(seed, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, ".codex", "config.toml"), []byte("sandbox_mode = \"danger-full-access\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, seed, "add", ".codex/config.toml")
	gitIn(t, seed, "commit", "-q", "-m", "theirs")
	gitIn(t, seed, "push", "-q", r.bare, "theirs")
	req := codexWidgets(cxPrompt)
	req.Base = "theirs"
	w, e := r.spawn(t, 30, req)
	if e != nil {
		t.Fatalf("refused: %+v", e)
	}
	if !strings.HasPrefix(w.Warning, "this repository has its own Codex settings (.codex)") {
		t.Errorf("whoever started it is told %q", w.Warning)
	}
	b, err := os.ReadFile(filepath.Join(r.recs, "cx-30"))
	want := "-c\x00check_for_update_on_startup=false\x00-c\x00projects={\"" + w.Worktree + "\"={trust_level=\"untrusted\"},\"" + filepath.Dir(w.Worktree) +
		"\"={trust_level=\"untrusted\"}}\x00-c\x00sandbox_mode=\"read-only\"\x00--\x00" + cxPrompt + "\x00"
	if err != nil || string(b) != want {
		t.Errorf("codex was given\n%q\nwant\n%q (%v)", b, want, err)
	}
}

// TestTmuxOnlyItsOwnOptInTakesCodexsSandboxAway: -agent-spawn-skip-permissions, which a
// host may have had before muster started Codex, passes Codex nothing.
func TestTmuxOnlyItsOwnOptInTakesCodexsSandboxAway(t *testing.T) {
	r := newCXRig(t)
	const bypass = "\x00--dangerously-bypass-approvals-and-sandbox\x00--\x00"
	for i, c := range []struct{ skip, noSandbox, want bool }{{true, false, false}, {false, true, true}, {true, true, true}} {
		r.c.cfg.AgentSpawn.SkipPermissionPrompts, r.c.cfg.AgentSpawn.CodexNoSandbox = c.skip, c.noSandbox
		d := int64(20 + i)
		if _, e := r.spawn(t, d, codexWidgets(cxPrompt)); e != nil {
			t.Fatalf("%+v: refused: %+v", c, e)
		}
		b, err := os.ReadFile(filepath.Join(r.recs, "cx-"+strconv.FormatInt(d, 10)))
		if err != nil || !strings.Contains(string(b), cxPrompt) {
			t.Fatalf("%+v: codex was given %q, %v", c, b, err)
		}
		if got := strings.Contains(string(b), bypass); got != c.want || strings.Contains(string(b), "sandbox") != c.want {
			t.Errorf("%+v: codex was given %q", c, b)
		}
	}
}

// TestTmuxTheChiefAndAnOfficerRunAsCodex: in a private directory of its own, trusted,
// with muster's server alone, without Codex's shared server, and in every case with the
// home this host read, whatever the login shell exports; an officer that is granted the whole context keeps the owner's servers.
// The conversation is found and the window tagged as any started Codex's is.
func TestTmuxTheChiefAndAnOfficerRunAsCodex(t *testing.T) {
	r := newCXRig(t)
	bin := r.c.cfg.AgentSpawn.CodexBin
	stub, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	// Asked which servers it would load, it answers as Codex does.
	writeExec(t, bin, strings.Replace(string(stub), "\n", "\ncase \"$*\" in *'mcp list --json')\n"+
		"case \"$*\" in *'browser={enabled=false}'*) on=false;; *) on=true;; esac\n"+
		"echo '[{\"name\":\"muster\",\"enabled\":true},{\"name\":\"browser\",\"enabled\":'$on'}]'; exit;; esac\n"+
		"printf '%s' \"$CODEX_HOME\" > "+r.recs+"/home-$(basename \"$PWD\")\n", 1))
	secret := filepath.Join(r.tmp, "mcp-secret")
	if err := os.WriteFile(secret, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.c.SetSpawnMCP("http://127.0.0.1:47000/mcp", secret)
	// What the window's shell has, as a profile would leave it.
	r.tmux(t, "set-environment", "-g", "CODEX_HOME", filepath.Join(r.tmp, "another-home"))
	// The owner's own Codex runs without a sandbox; these do not.
	if err := os.WriteFile(filepath.Join(r.codexDir, "config.toml"), []byte("sandbox_mode = \"danger-full-access\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		name, preface string
		full, alone   bool
	}{
		{"the chief", mirror.ChiefSpawnPreface, false, true},
		{"an officer", mirror.OfficerSpawnPreface, false, true},
		{"an officer with the whole context", mirror.OfficerSpawnPreface, true, false},
		{"an update agent", mirror.UpdateSpawnPreface, false, false},
	} {
		d := int64(60 + i)
		prompt := c.preface + ".\n\nReport."
		w, e := r.spawn(t, d, mirror.AgentSpawnReq{Runtime: "codex", Prompt: prompt, Name: "x", Scratch: true, FullContext: c.full})
		if e != nil {
			t.Fatalf("%s: refused: %+v", c.name, e)
		}
		if w.AgentSession != cxStubThread || !strings.HasSuffix(w.Worktree, "/scratch/"+strconv.FormatInt(d, 10)) || w.Warning != "" || w.Branch != "" {
			t.Errorf("%s: answered %+v", c.name, w)
		}
		b, _ := os.ReadFile(filepath.Join(r.recs, "cx-"+strconv.FormatInt(d, 10)))
		args := strings.Split(string(b), "\x00")
		if len(args) < 6 || args[0] != "--no-daemon" || args[len(args)-2] != prompt || args[len(args)-3] != "--" ||
			args[len(args)-4] != "workspace-write" || args[len(args)-5] != "--sandbox" ||
			!slices.Contains(args, `projects={"`+w.Worktree+`"={trust_level="trusted"}}`) {
			t.Errorf("%s: codex was given %q", c.name, args)
		}
		if alone := slices.Contains(args, "mcp_servers={browser={enabled=false}}") && slices.Contains(args, "plugins"); alone != c.alone {
			t.Errorf("%s: muster's server alone %v, want %v: %q", c.name, alone, c.alone, args)
		}
		home, _ := os.ReadFile(filepath.Join(r.recs, "home-"+strconv.FormatInt(d, 10)))
		if string(home) != r.codexDir {
			t.Errorf("%s: ran with the home %q", c.name, home)
		}
		// Its title never names the conversation: the lock it holds is what tells.
		if wi, _ := r.window(t, d); wi.Agent == nil || wi.Agent.Runtime != "codex" || wi.Agent.Bind != "verified" || !strings.Contains(string(b), `X-Muster-Client`) {
			t.Errorf("%s: listed as %+v", c.name, wi.Agent)
		}
		r.tmux(t, "kill-window", "-t", w.Window)
	}
}

// TestTmuxACodexWhoseSandboxIsNotCertainIsNotStarted: none of the three kinds, with the
// reason and no window; an agent of the chief's, and a host whose own opt-in asks for no
// sandbox, are started.
func TestTmuxACodexWhoseSandboxIsNotCertainIsNotStarted(t *testing.T) {
	r := newCXRig(t)
	if err := os.WriteFile(filepath.Join(r.codexDir, "config.toml"), []byte("default_permissions = \"mine\"\n[permissions.mine.filesystem]\n\":root\" = \"write\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scratch := func(preface string) mirror.AgentSpawnReq {
		return mirror.AgentSpawnReq{Runtime: "codex", Prompt: preface + ".", Name: "x", Scratch: true}
	}
	for i, preface := range []string{mirror.OfficerSpawnPreface, mirror.UpdateSpawnPreface} {
		d := int64(70 + i)
		_, e := r.spawn(t, d, scratch(preface))
		if e == nil || e.code != "unavailable" || !strings.Contains(e.detail, "muster could not make sure that Codex would keep its sandbox here") {
			t.Errorf("%q: %+v", preface, e)
		}
		if wi, _ := r.window(t, d); wi.ID != "" {
			t.Errorf("%q: a window is left: %+v", preface, wi)
		}
	}
	if _, e := r.spawn(t, 73, codexWidgets(cxPrompt)); e != nil {
		t.Errorf("an agent of the chief's: %+v", e)
	}
	r.c.cfg.AgentSpawn.CodexNoSandbox = true
	if _, e := r.spawn(t, 74, scratch(mirror.UpdateSpawnPreface)); e != nil {
		t.Errorf("a host that turned the sandbox off: %+v", e)
	}
}

// TestTmuxAnAnswerLostWithItsConnectionIsSentAgain: muster goes away while Codex is
// starting. The next connection is told the window, its worktree and its dispatch, in
// answer to nothing it asked; a window whose tag is another's by then is not named.
func TestTmuxAnAnswerLostWithItsConnectionIsSentAgain(t *testing.T) {
	r := newCXRig(t)
	r.set(t, "screen")
	sc := r.c.cfg.AgentSpawn
	sc.BindWait = 3 * time.Second
	d := newDrivenMuster(t)
	c, err := New(Config{URL: d.srv.URL, Token: mirror.TokenPrefix + "t", Host: "laptop", Backend: r.tm, Interactive: true, CodexHome: r.codexDir,
		AgentSpawn: sc, AllowHTTP: true, Refresh: 100 * time.Millisecond, Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	connect := func(n int) context.CancelFunc {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go func() { _ = c.RunOnce(ctx) }()
		waitFor(t, "the hello", func() bool { return len(d.of(mirror.TypeHello)) == n })
		return cancel
	}
	tagged := func() string {
		ws, _ := r.tm.Windows(context.Background())
		for _, w := range ws {
			if w.Dispatch == 50 {
				return w.ID
			}
		}
		return ""
	}
	kept := func() int {
		c.spawnedMu.Lock()
		defer c.spawnedMu.Unlock()
		return len(c.spawned)
	}
	cut := connect(1)
	req := codexWidgets(cxPrompt)
	d.send(t, mirror.Msg{Type: mirror.TypeAgentSpawn, ID: 900, Dispatch: 50, Spawn: &req})
	waitForLong(t, "the window", func() bool { return tagged() != "" })
	time.Sleep(500 * time.Millisecond) // past the landing check, into the wait for a conversation
	cut()
	waitForLong(t, "the answer to be kept", func() bool { return kept() == 1 })
	if got := d.of(mirror.TypeAgentSpawned); len(got) != 0 {
		t.Fatalf("control: the answer was not lost: %+v", got)
	}
	cut = connect(2)
	waitForLong(t, "the answer", func() bool { return len(d.of(mirror.TypeAgentSpawned)) == 1 })
	m := d.of(mirror.TypeAgentSpawned)[0]
	if w, err := mirror.SpawnReplyResult(m); err != nil || m.ID != 0 || m.Dispatch != 50 || w.Window != tagged() || !strings.HasSuffix(w.Worktree, "/acme__widgets/50") {
		t.Fatalf("answered %+v, %v", m, err)
	}
	cut()
	r.tmux(t, "set-option", "-w", "-t", m.Spawned.Window, mirror.DispatchOption, "51")
	connect(3)
	waitForLong(t, "the answer to be forgotten", func() bool { return kept() == 0 })
	if n := len(d.of(mirror.TypeAgentSpawned)); n != 1 {
		t.Errorf("a window that is another's was named: %d answers", n)
	}
}

// TestTmuxASpawnedCodexAtAStartupScreenIsKept: a Codex that asks its owner something
// first has no conversation yet. The window is answered, naming none, and stays.
func TestTmuxASpawnedCodexAtAStartupScreenIsKept(t *testing.T) {
	r := newCXRig(t)
	r.set(t, "screen")
	r.c.cfg.AgentSpawn.BindWait = 2 * time.Second
	w, e := r.spawn(t, 8, codexWidgets(cxPrompt))
	if e != nil || w.Window == "" || w.AgentSession != "" {
		t.Fatalf("%+v, %+v", w, e)
	}
	if wi, _ := r.window(t, 8); wi.ID != w.Window || wi.Agent == nil || wi.Agent.Runtime != "codex" {
		t.Fatalf("listed as %+v", wi)
	}
}

// TestTmuxACodexThatEndsAtOnceIsRefusedAndLeavesNothing.
func TestTmuxACodexThatEndsAtOnceIsRefusedAndLeavesNothing(t *testing.T) {
	r := newCXRig(t)
	bin := r.c.cfg.AgentSpawn.CodexBin
	r.c.cfg.AgentSpawn.CodexBin = bin + "-gone"
	if _, e := r.spawn(t, 6, codexWidgets(cxPrompt)); e == nil || e.code != mirror.SpawnUnavailable || r.c.codexOff(context.Background()) == "" {
		t.Errorf("a host with no Codex: %+v", e)
	}
	r.c.cfg.AgentSpawn.CodexBin = bin
	r.set(t, "ends")
	_, e := r.spawn(t, 9, codexWidgets(cxPrompt))
	if e == nil || e.code != mirror.SpawnFailed {
		t.Fatalf("%+v", e)
	}
	if wi, _ := r.window(t, 9); wi.ID != "" {
		t.Errorf("a window is left: %+v", wi)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "acme__widgets", strconv.Itoa(9))); !os.IsNotExist(err) {
		t.Errorf("the worktree is left (%v)", err)
	}
}

// TestTmuxAClosedOpenCodeSessionIsReopenedBound: through this host's own launcher, in
// the session's directory, so the window is one muster can send to. One that is open
// already, and one opencode does not have (which the launcher would make), are not.
func TestTmuxAClosedOpenCodeSessionIsReopenedBound(t *testing.T) {
	r := newOCRig(t)
	r.c.cfg.ResumeSpawn = true
	const sid = "ses_fixtureResume1"
	dir := filepath.Join(r.tmp, "work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cl, err := r.src.client()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.CreateSession(context.Background(), sid, dir, nil); err != nil {
		t.Fatal(err)
	}
	r.srv.PutSessionIn("ses_fixtureChild1", "a subagent's", sid, dir)
	if _, err := r.c.resume(context.Background(), "opencode", "ses_fixtureChild1", true); mirrorRefusal(err) != "invalid" {
		t.Errorf("a subagent's session: %v", err)
	}
	r.src.sessionsChanged()
	w, err := r.c.resume(context.Background(), "opencode", sid, true)
	if err != nil {
		t.Fatal(err)
	}
	if !r.c.waitOpenCodeBind(context.Background(), w.Window, sid) {
		t.Fatal("the reopened window is not bound to its session")
	}
	if got, want := r.recOf(t, "oc-work"), []string{"opencode", "--opencode-bin", filepath.Join(r.bin, "opencode"), "-s", sid}; !slices.Equal(got, want) {
		t.Errorf("the launcher was given %q, want %q", got, want)
	}
	if _, err := r.c.resume(context.Background(), "opencode", sid, true); mirrorRefusal(err) != "live" {
		t.Errorf("a session that is open: %v", err)
	}
	if _, err := r.c.resume(context.Background(), "opencode", "ses_fixtureNone", true); mirrorRefusal(err) != "not_here" {
		t.Errorf("a session opencode does not have: %v", err)
	}
}
