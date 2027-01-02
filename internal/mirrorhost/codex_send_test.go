package mirrorhost

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// fakeCodex is the program behind a fake process's exe link. It records its
// arguments and environment, and answers as its home's "mode" file says. Its
// environment has no PATH, so it is shell builtins only.
const fakeCodex = `#!/bin/sh
{ for a in "$@"; do printf '%s\0' "$a"; done; printf 'home=%s sqlite=%s secret=%s\0END\0' "$CODEX_HOME" "$CODEX_SQLITE_HOME" "$SECRET"; } >> "$CODEX_HOME/ran"
read -r mode < "$CODEX_HOME/mode"
read -r file < "$CODEX_HOME/file"
case "$mode" in
silent) exit 1 ;;
old) echo "error: unexpected argument '--thread' found" >&2; exit 2 ;;
gone) echo "Error: failed to queue session message: thread/queue/add failed: no rollout found for thread id x (code -32603)" >&2; exit 1 ;;
hang) read -r _ < "$CODEX_HOME/fifo" ;; # blocks: nobody writes it
esac
echo "Queued message 01900000-0000-7000-8000-0000000000f1 for thread 01900000-0000-7000-8000-00000000000a."
[ "$mode" = waiting-in-queue ] && exit 0
while IFS= read -r l; do printf '%s\n' "$l" >> "$file"; done < "$CODEX_HOME/turn"
`

// codexRig is a host with one Codex window: a fake process (pid 11, %1) that
// holds files open, a pane title, and a fake codex.
type codexRig struct {
	*windowsBackend
	t     *testing.T
	proc  *fakeProc
	cx    *fakeCodexHome // its CODEX_HOME
	log   *codexLog
	src   *CodexSource
	out   bytes.Buffer // the host's log
	outMu sync.Mutex
	mu    sync.Mutex
	title string
	input time.Time // when a person last used the pane
	// client is the host run runs, over a muster that shows no approval (oldMuster).
	client    *Client
	oldMuster bool
}

func (r *codexRig) CodexSource() *CodexSource { return r.src }
func (r *codexRig) LastInput(context.Context, string) (time.Time, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.input, nil
}
func (r *codexRig) setInput(at time.Time) { r.mu.Lock(); r.input = at; r.mu.Unlock() }

func (r *codexRig) Write(p []byte) (int, error) {
	r.outMu.Lock()
	defer r.outMu.Unlock()
	return r.out.Write(p)
}

// Windows resolves the pane as the tmux backend does, from what the process
// holds open now.
func (r *codexRig) Windows(context.Context) ([]WindowInfo, error) {
	r.mu.Lock()
	title := r.title
	r.mu.Unlock()
	procs, children := (ClaudeLocator{Proc: r.proc.root}).table()
	rt := codexRuntime{proc: r.proc.root, src: r.src, title: func(string) (string, bool) { return title, true }}
	ap := rt.LocatePanes([]pane{{Session: "s", ID: "%1", PID: 10, TTY: ptsOf(1)}}, procs, children)["%1"]
	return []WindowInfo{{Session: "s", ID: "@1", Active: true, Pane: "%1", PanePID: 10, Command: "codex", Agent: &ap}}, nil
}

func (r *codexRig) setTitle(s string) { r.mu.Lock(); r.title = s; r.mu.Unlock() }
func (r *codexRig) put(name, text string) {
	r.t.Helper()
	must(r.t, os.WriteFile(filepath.Join(r.cx.root, name), []byte(text), 0o644))
}
func (r *codexRig) lock(fd int, id string) {
	r.proc.open(11, fd, filepath.Join(r.cx.root, "thread-writer-locks", id+".lock"))
}

// ran is what the fake was run with, each run's arguments and then its
// environment.
func (r *codexRig) ran() [][]string {
	b, err := os.ReadFile(filepath.Join(r.cx.root, "ran"))
	if err != nil {
		return nil
	}
	var out [][]string
	for _, run := range strings.Split(strings.TrimSuffix(string(b), "END\x00"), "END\x00") {
		out = append(out, strings.Split(strings.TrimSuffix(run, "\x00"), "\x00"))
	}
	return out
}

// newCodexRig's conversation cxRoot is called "Fix the build", shown in the
// title, locked, and idle since codexAt(4). A closed one has the same name.
func newCodexRig(t *testing.T) *codexRig {
	r := &codexRig{windowsBackend: &windowsBackend{}, t: t, proc: newFakeProc(t), src: NewCodexSource(), title: "Fix the build | a"}
	r.log = newCodexLog(t, cxRoot).start("t1").user("go").done("t1", "")
	r.cx = &fakeCodexHome{t: t, root: filepath.Join(filepath.Dir(r.log.path), "../../../..")}
	r.cx.root = filepath.Clean(r.cx.root)
	r.cx.index(named(cxRoot, "Fix the build"), named(cxSecond, "Fix the build"))
	r.proc.term(10, 1, "zsh", 1, ptsOf(1), "-zsh")
	r.proc.term(11, 10, "codex", 1, ptsOf(1), "codex")
	r.proc.open(11, 20, r.log.path)
	r.lock(30, cxRoot)
	bin := filepath.Join(t.TempDir(), "codex")
	must(t, os.WriteFile(bin, []byte(fakeCodex), 0o755))
	r.exe(bin)
	r.proc.environ(11, "HOME=/home/x", "CODEX_HOME="+r.cx.root, "CODEX_SQLITE_HOME=/srv/queue", "SECRET=never-passed")
	r.put("mode", "\n")
	must(t, syscall.Mkfifo(filepath.Join(r.cx.root, "fifo"), 0o600))
	r.put("file", r.log.path+"\n")
	return r
}

func (r *codexRig) exe(target string) {
	r.t.Helper()
	p := filepath.Join(r.proc.root, "11", "exe")
	_ = os.Remove(p)
	must(r.t, os.Symlink(target, p))
}

// appears makes the fake's conversation show text as the next turn's message.
func (r *codexRig) appears(text string) {
	r.t.Helper()
	q, err := json.Marshal(text)
	must(r.t, err)
	r.put("turn", `{"timestamp":"2026-01-01T00:10:00.000Z","ordinal":90,"type":"event_msg","payload":{"type":"task_started","turn_id":"t2","turn_trigger":"queue"}}`+"\n"+
		`{"timestamp":"2026-01-01T00:10:01.000Z","ordinal":91,"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"q","client_id":"c","content":[{"type":"text","text":`+string(q)+`}]}}}`+"\n")
}

func (r *codexRig) run(interactive, send bool) *drivenMuster {
	r.t.Helper()
	d := newDrivenMuster(r.t)
	d.old = r.oldMuster
	c, err := New(Config{URL: d.srv.URL, Token: mirror.TokenPrefix + "t", Host: "laptop", Backend: r, Interactive: interactive,
		CodexSend: send, AllowHTTP: true, Refresh: time.Hour, Logger: log.New(io.MultiWriter(r), "", 0)})
	must(r.t, err)
	r.client = c
	ctx, cancel := context.WithCancel(context.Background())
	r.t.Cleanup(cancel)
	go func() { _ = c.RunOnce(ctx) }()
	waitUntil(r.t, "the hello", func() bool { return len(d.of(mirror.TypeHello)) == 1 })
	return d
}

func cxPaste(id uint32, text string) mirror.Msg {
	return mirror.Msg{Type: mirror.TypePaste, ID: id, Session: "s", Window: "@1", Text: text, Runtime: "codex", Since: codexAt(4), AgentSession: cxRoot}
}

func shortCodexSend(t *testing.T, d time.Duration) {
	was := codexSendTimeout
	codexSendTimeout = d
	t.Cleanup(func() { codexSendTimeout = was })
}

// TestAMessageReachesACodexConversationThroughItsQueue: the window's own program
// is run once with an argument vector: the conversation by its id, the text
// unchanged in ONE argument that is no option though it starts with a dash. It
// gets the home and queue of the window's process and nothing else of its
// environment. The answer is OK once the message is in the conversation; no key
// is typed; the log names no text.
func TestAMessageReachesACodexConversationThroughItsQueue(t *testing.T) {
	r := newCodexRig(t)
	d := r.run(true, true)
	hello := d.of(mirror.TypeHello)[0]
	if w := hello.Windows[0]; !hello.CodexSend || w.AgentSession != cxRoot || w.AgentBind != "verified" || w.Status != "idle" || w.StatusSince != codexAt(4) {
		t.Fatalf("hello: codexSend %v, window %+v", hello.CodexSend, w)
	}
	const text = "--resume 'it' \"is\" $HOME `id`; /etc/hosts\n\tnot words"
	r.appears(text)
	d.send(t, cxPaste(1, text))
	if m := pastedOf(t, d, 1); m.Error != "" || m.Refusal != "" {
		t.Fatalf("refused: %+v", m)
	}
	want := [][]string{{"queue", "--thread=01900000-0000-7000-8000-00000000000a", "--message=" + text, "home=" + r.cx.root + " sqlite=/srv/queue secret="}}
	if got := r.ran(); len(got) != 1 || !slices.Equal(got[0], want[0]) {
		t.Fatalf("ran %q\nwant %q", got, want)
	}
	if len(r.pasted) != 0 {
		t.Fatalf("typed %q", r.pasted)
	}
	r.outMu.Lock()
	defer r.outMu.Unlock()
	if s := r.out.String(); strings.Contains(s, "not words") || !strings.Contains(s, "queue entry 01900000-0000-7000-8000-0000000000f1") {
		t.Fatalf("the log: %s", s)
	}
}

// TestACodexSendTheHostRefusesRunsNothing: each refusal, by its kind and exact
// words, with the program never run.
func TestACodexSendTheHostRefusesRunsNothing(t *testing.T) {
	const (
		off       = "Not sent: replying to Codex from muster is not turned on for this computer. Type it in the terminal."
		unbound   = "Not sent: muster can't be sure this Codex window still shows this conversation, because the window's title doesn't name it, or names more than one. Type it in the terminal, or give the conversation its own name there with /rename."
		newer     = "Not sent: this Codex window seems to be showing a newer conversation than this one. Send its first message in the terminal; it then appears here."
		moved     = "Not sent: this Codex window shows another conversation now than the one this message was written for. To send it there, write it again while viewing the conversation shown now."
		waiting   = "Not sent: Codex is waiting for you (an approval or a question). Answer that first."
		busy      = "Not sent: Codex is working. Queue it instead."
		unknown   = "Not sent: muster cannot tell whether Codex is idle right now. Try again in a moment."
		slash     = "Not sent: that starts like a Codex command, and muster cannot run Codex's commands (sent as a message, the model would read it as text). Type it in the terminal, or start the message with another word."
		secret    = "Not sent: this message looks like it holds a password or a key, and other users of that computer could read it on its way to Codex. Type it in the terminal, or take the secret out."
		unchecked = "Not sent: muster could not check the Codex running in this window. Type it in the terminal."
	)
	for _, c := range []struct {
		name           string
		readOnly, noOn bool
		prep           func(r *codexRig)
		m              func(m *mirror.Msg)
		kind, words    string
	}{
		{name: "the flag off", noOn: true, kind: "codex-off", words: off},
		{name: "a read-only host", readOnly: true, kind: "codex-off", words: off},
		{name: "written for another conversation", m: func(m *mirror.Msg) { m.AgentSession = cxSecond }, kind: "codex-moved", words: moved},
		{name: "written for none", m: func(m *mirror.Msg) { m.AgentSession = "" }, kind: "codex-moved", words: moved},
		{name: "after /new, before its first message", prep: func(r *codexRig) {
			r.lock(31, cxSub) // the new conversation: locked, with no file and no name
			r.setTitle("a")
		}, kind: "codex-unbound", words: newer},
		{name: "a title that names nothing known", prep: func(r *codexRig) { r.setTitle("Other | a") }, kind: "codex-unbound", words: unbound},
		{name: "a namesake, and no lock to tell them apart", prep: func(r *codexRig) {
			must(r.t, os.Remove(filepath.Join(r.proc.root, "11", "fd", "30")))
		}, kind: "codex-unbound", words: unbound},
		{name: "two open conversations with one name", prep: func(r *codexRig) {
			r.proc.open(11, 21, r.cx.file(5, rootLine(cxSecond)))
			r.lock(31, cxSecond)
		}, kind: "codex-unbound", words: unbound},
		{name: "waiting on an approval", prep: func(r *codexRig) { r.setTitle("[ ! ] Action Required | Fix the build | a") }, kind: "codex-not-idle", words: waiting},
		{name: "busy", prep: func(r *codexRig) { r.log.start("t2") }, kind: "codex-not-idle", words: busy},
		{name: "a turn has run since", prep: func(r *codexRig) { r.log.start("t2").done("t2", "") }, kind: "codex-not-idle", words: unknown},
		{name: "a command", m: func(m *mirror.Msg) { m.Text = "/compact" }, kind: "codex-slash", words: slash},
		{name: "a secret", m: func(m *mirror.Msg) { m.Text = "use gh" + "p_" + strings.Repeat("a1B2", 9) }, kind: "codex-secret", words: secret},
		{name: "another program under that name", prep: func(r *codexRig) { r.exe("/opt/x/bin/codex-lookalike") }, kind: "codex-unbound", words: unchecked},
		{name: "a home its session file is not in", prep: func(r *codexRig) {
			other := filepath.Join(r.t.TempDir(), "other")
			must(r.t, os.MkdirAll(filepath.Join(other, "sessions"), 0o755))
			r.proc.environ(11, "HOME=/home/x", "CODEX_HOME="+other)
		}, kind: "codex-unbound", words: unchecked},
		{name: "an environment that cannot be read", prep: func(r *codexRig) {
			must(r.t, os.Remove(filepath.Join(r.proc.root, "11", "environ")))
		}, kind: "codex-unbound", words: unchecked},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newCodexRig(t)
			r.appears("hello")
			d := r.run(!c.readOnly, !c.noOn)
			if got := d.of(mirror.TypeHello)[0].CodexSend; got != (!c.readOnly && !c.noOn) {
				t.Fatalf("advertised the send: %v", got)
			}
			if c.prep != nil {
				c.prep(r)
			}
			m := cxPaste(1, "hello")
			if c.m != nil {
				c.m(&m)
			}
			d.send(t, m)
			if a := pastedOf(t, d, 1); a.Refusal != c.kind || a.Error != c.words {
				t.Fatalf("answered %q %q\nwant %q %q", a.Refusal, a.Error, c.kind, c.words)
			}
			if got := r.ran(); got != nil {
				t.Fatalf("ran %q", got)
			}
			if len(r.pasted) != 0 {
				t.Fatalf("typed %q", r.pasted)
			}
		})
	}
}

// TestACodexSendIsSentOnlyOnEvidence: what Codex answers decides between "not
// sent", said only on Codex's own word, and unconfirmed. Whatever it is, the
// program is run ONCE.
func TestACodexSendIsSentOnlyOnEvidence(t *testing.T) {
	for _, c := range []struct{ mode, kind, words string }{
		{"silent", "codex-unconfirmed", "Codex did not say whether it took the message"},
		{"hang", "codex-unconfirmed", "Codex did not say whether it took the message"},
		{"waiting-in-queue", "codex-unconfirmed", "Codex has the message in its own queue and has not started on it yet"},
		{"old", "codex-failed", "Not sent: the Codex running in this window does not take messages from muster. Update Codex and start it again, or type it in the terminal."},
		{"gone", "codex-gone", "Not sent: that Codex conversation no longer exists."},
		// Another message in the conversation is no evidence of this one.
		{"another", "codex-unconfirmed", "Codex has the message in its own queue and has not started on it yet"},
	} {
		t.Run(c.mode, func(t *testing.T) {
			shortCodexSend(t, 1500*time.Millisecond)
			r := newCodexRig(t)
			r.put("mode", c.mode+"\n")
			r.appears("another message")
			d := r.run(true, true)
			d.send(t, cxPaste(1, "hello"))
			if a := pastedOf(t, d, 1); a.Refusal != c.kind || a.Error != c.words {
				t.Fatalf("answered %q %q", a.Refusal, a.Error)
			}
			time.Sleep(300 * time.Millisecond)
			if n := len(r.ran()); n != 1 {
				t.Fatalf("the program ran %d times, want 1", n)
			}
		})
	}
}

// TestASecondCodexSendWaitsForTheFirst: until the first message is in the
// conversation its file still says idle, so a second is told Codex is working.
func TestASecondCodexSendWaitsForTheFirst(t *testing.T) {
	shortCodexSend(t, 1500*time.Millisecond)
	r := newCodexRig(t)
	r.put("mode", "waiting-in-queue\n")
	d := r.run(true, true)
	d.send(t, cxPaste(1, "one"))
	waitUntil(t, "the first to be handed over", func() bool { return len(r.ran()) == 1 })
	d.send(t, cxPaste(2, "two"))
	if a := pastedOf(t, d, 2); a.Refusal != "codex-not-idle" || a.Error != "Not sent: Codex is working. Queue it instead." {
		t.Fatalf("the second: %q %q", a.Refusal, a.Error)
	}
	if n := len(r.ran()); n != 1 {
		t.Fatalf("the program ran %d times", n)
	}
}

// TestWhatStartsLikeACodexCommand: a lone lower-case word after "/", wherever
// the whitespace before it; never a path.
func TestWhatStartsLikeACodexCommand(t *testing.T) {
	for text, want := range map[string]bool{
		"/compact": true, " \n\t/review the branch": true, "\u00a0/new": true, "/model\tx": true, "/prompts:mine a": true, "/a-command-of-2030": true,
		"/etc/hosts is wrong": false, "/etc/hosts": false, "/tmp is full": false, "/": false, "// a comment": false,
		"see /compact": false, "": false, "/Users is empty": false, "/tmp, again": false,
	} {
		if got := codexCommand(text); got != want {
			t.Errorf("codexCommand(%q) = %v, want %v", text, got, want)
		}
	}
}

// TestWhatACodexSendWouldExpose: a secret by its shape or its name; never an
// attachment's own signed link, nor a command with a -p.
func TestWhatACodexSendWouldExpose(t *testing.T) {
	link := "https://muster.example.com/f/" + strings.Repeat("aB3_", 5) + "xy?exp=1798761600&sig=" + strings.Repeat("Zy9-", 10) + "abc"
	attached := "look\n[attached: a.png (image/png, 9 B) " + link + " — download with curl -sSfo a.png '" + link + "']"
	for text, want := range map[string]bool{
		"use gh" + "p_" + strings.Repeat("a1B2", 9): true,
		"password: hunter2":                         true,
		attached:                                    false,
		attached + "\npassword: hunter2":            true,
		"run mkdir -p src/widgets, then list it":    false,
		"rename the token field to key":             false,
	} {
		if got := codexExposes(text); got != want {
			t.Errorf("codexExposes(%q) = %v, want %v", text, got, want)
		}
	}
}

// TestALockTellsWhichCodexThreadsAWindowCouldShow: the bind of one open
// conversation called name under a title, by the locks its process holds, while
// the index knows a closed one of the same name.
func TestALockTellsWhichCodexThreadsAWindowCouldShow(t *testing.T) {
	const long = "Rework the loader so that it reads every fixture only once"
	for _, c := range []struct {
		name, thread, title string
		locks               []string
		bind                string
	}{
		{"its own lock: the closed namesake cannot be shown", "Same", "Same | a", []string{cxRoot}, "verified"},
		{"the namesake loaded too", "Same", "Same | a", []string{cxRoot, cxSecond}, "title-unknown"},
		{"only another thread's lock", "Same", "Same | a", []string{cxSub}, "title-unknown"},
		{"no lock", "Same", "Same | a", nil, "title-unknown"},
		{"an empty new conversation left behind", "Same", "Same | a", []string{cxRoot, cxSub}, "verified"},
		{"an empty new conversation shown", "Same", "a", []string{cxRoot, cxSub}, "title-other"},
		{"a name cut in the title", long, "Rework the loader so that it reads every fixt... | a", []string{cxRoot}, "verified"},
		{"a cut that is another name's", long, "Rework the loader so that it writes every fix... | a", []string{cxRoot}, "title-unknown"},
		{"dots that are no cut", long, "Rework... | a", []string{cxRoot}, "title-unknown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newFakeCodexHome(t)
			h.index(named(cxRoot, c.thread), named(cxSecond, c.thread))
			files := []string{h.file(1, rootLine(cxRoot))}
			for _, l := range c.locks {
				files = append(files, filepath.Join(h.root, "thread-writer-locks", l+".lock"))
			}
			if ap := ResolveCodexPane(nil, "%1", 0, c.title, files); ap.Gen != cxRoot || ap.Bind != c.bind {
				t.Fatalf("session %q bind %q, want %q", ap.Gen, ap.Bind, c.bind)
			}
		})
	}
}

// TestAWindowMusterStartedIsKnownByItsCodexsLocks: with no hook, and a title that names
// nothing, the one conversation its process has loaded is the one it shows. Any other lock
// but a subagent's, or none, proves nothing, nor does it for a window a person started.
func TestAWindowMusterStartedIsKnownByItsCodexsLocks(t *testing.T) {
	for _, c := range []struct {
		name     string
		dispatch int64
		title    string
		locks    []string
		bind     string
	}{
		{"its first turn, no name yet", 7, "\u2819 a", []string{cxRoot}, "verified"},
		{"a title that is the owner's own words", 7, "Reply ready | a", []string{cxRoot}, "verified"},
		{"a subagent's beside it", 7, "a", []string{cxRoot, cxSub}, "verified"},
		{"after /new", 7, "a", []string{cxRoot, cxSecond}, "title-other"},
		{"only another's", 7, "a", []string{cxSecond}, "title-other"},
		{"none", 7, "a", nil, "title-other"},
		{"a person's window", 0, "a", []string{cxRoot}, "title-other"},
	} {
		h, proc := newFakeCodexHome(t), newFakeProc(t)
		h.index(named(cxRoot, "Fleet report"))
		proc.term(10, 1, "zsh", 1, ptsOf(1), "-zsh")
		proc.term(11, 10, "codex", 1, ptsOf(1), "codex")
		proc.open(11, 20, h.file(1, rootLine(cxRoot)))
		proc.open(11, 21, h.file(2, subLine(cxSub, cxRoot)))
		for i, l := range c.locks {
			proc.open(11, 30+i, filepath.Join(h.root, "thread-writer-locks", l+".lock"))
		}
		procs, children := (ClaudeLocator{Proc: proc.root}).table()
		ws := []WindowInfo{{Session: "agents", ID: "@1", Pane: "%1", PanePID: 10, TTY: ptsOf(1), Dispatch: c.dispatch}}
		attachAgents(ws, procs, children, []Runtime{codexRuntime{proc: proc.root, title: titled(c.title)}})
		if a := ws[0].Agent; a == nil || a.Gen != cxRoot || a.Bind != c.bind || (a.Note == "") != (c.bind == "verified") {
			t.Errorf("%s: %+v, want bind %q", c.name, a, c.bind)
		}
	}
}
