package mirrorhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/mirrorpath"
)

// hookInput is a PermissionRequest as Codex gives it to the hook.
func hookInput(session, command string) string {
	return fmt.Sprintf(`{"session_id":%q,"turn_id":"t2","cwd":"/work/a","hook_event_name":"PermissionRequest","model":"model-x","permission_mode":"default",`+
		`"tool_name":"Bash","tool_input":{"command":%q,"description":"Needs the network.","sandbox_permissions":"require_escalated"}}`, session, command)
}

const (
	allowed = `{"hookSpecificOutput":{"decision":{"behavior":"allow"},"hookEventName":"PermissionRequest"}}` + "\n"
	denied  = `{"hookSpecificOutput":{"decision":{"behavior":"deny","message":"The owner refused this, from muster. ` +
		`Do not try it another way without asking them."},"hookEventName":"PermissionRequest"}}` + "\n"
)

// hookRig is a codexRig whose host serves the hook, and this test process a child of
// its Codex: a hook it runs is that Codex's.
type hookRig struct {
	*codexRig
	dir string
	d   *drivenMuster
}

func shortCodexHook(t *testing.T) {
	if runtime.GOOS != "linux" { // where only a fake /proc knows a Codex window
		hookPeer = func(*net.UnixConn) (int, int, error) { return os.Getpid(), os.Getuid(), nil }
		t.Cleanup(func() { hookPeer = unixPeer })
	}
	hold, look, grace := codexHold, codexLookEvery, codexMusterGrace
	codexHold, codexLookEvery, codexMusterGrace = 20*time.Second, 10*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { codexHold, codexLookEvery, codexMusterGrace = hold, look, grace })
}

func newHookRig(t *testing.T, interactive bool, prep func(r *hookRig)) *hookRig {
	t.Helper()
	shortCodexHook(t)
	dir, err := os.MkdirTemp("", "cxhook") // a socket's path must be short
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	r := &hookRig{codexRig: newCodexRig(t), dir: dir}
	r.proc.add(os.Getpid(), 11, "muster-mirror", "/work", "muster-mirror", "codex-hook")
	r.log.start("t2")
	if prep != nil {
		prep(r)
	}
	r.d = r.run(interactive, true)
	r.src.useHook(dir)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); r.client.codexHooks.Wait() })
	must(t, r.client.ServeCodexHook(ctx, dir))
	waitUntil(t, "the connection", func() bool { r.client.curMu.Lock(); defer r.client.curMu.Unlock(); return r.client.cur != nil })
	return r
}

// asked is one run of the hook: what it printed, once it ended.
type asked struct {
	mu   sync.Mutex
	out  bytes.Buffer
	why  error
	done chan struct{}
}

func (a *asked) Write(p []byte) (int, error) { a.mu.Lock(); defer a.mu.Unlock(); return a.out.Write(p) }

func (r *hookRig) ask(input, token, pane string) *asked {
	a := &asked{done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	r.t.Cleanup(func() { cancel(); <-a.done })
	go func() {
		defer close(a.done)
		a.why = AskCodexHook(ctx, r.dir, token, pane, []byte(input), a)
	}()
	return a
}

func (r *hookRig) asks(command string) *asked {
	return r.ask(hookInput(cxRoot, command), mirror.TokenPrefix+"t", "%1")
}

// ended is what the hook printed.
func (a *asked) ended(t *testing.T) string {
	t.Helper()
	select {
	case <-a.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the hook still waits")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.out.String()
}

// pending waits until muster is told of an ask whose summary is want, and is it.
func (r *hookRig) pending(want string) mirror.Pending {
	r.t.Helper()
	var p mirror.Pending
	waitUntil(r.t, "the ask "+want, func() bool {
		ms := append(r.d.of(mirror.TypeHello), r.d.of(mirror.TypeSessions)...)
		w := ms[len(ms)-1].Windows[0]
		if w.Status != "waiting" || w.Pending == nil || w.Pending.Summary != want {
			return false
		}
		p = *w.Pending
		return true
	})
	return p
}

func (r *hookRig) answer(id uint32, reply mirror.OpenCodeReply) mirror.Msg {
	r.t.Helper()
	r.d.send(r.t, mirror.Msg{Type: mirror.TypeAnswer, ID: id, Session: "s", Window: "@1", Runtime: "codex", OpenCodeReply: &reply})
	var out mirror.Msg
	waitUntil(r.t, "the answered", func() bool {
		for _, m := range r.d.of(mirror.TypeAnswered) {
			if m.ID == id {
				out = m
				return true
			}
		}
		return false
	})
	return out
}

func (r *hookRig) form(id uint32, prompt string) mirror.Msg {
	r.t.Helper()
	r.d.send(r.t, mirror.Msg{Type: mirror.TypeOpenCodeForm, ID: id, Session: "s", Window: "@1", Runtime: "codex", OpenCodeReply: &mirror.OpenCodeReply{PromptID: prompt}})
	var out mirror.Msg
	waitUntil(r.t, "the form", func() bool {
		for _, m := range r.d.of(mirror.TypeOpenCodeFormed) {
			if m.ID == id {
				out = m
				return true
			}
		}
		return false
	})
	return out
}

func pick(prompt, key string, i int) mirror.OpenCodeReply {
	return mirror.OpenCodeReply{PromptID: prompt, Picks: []mirror.OpenCodePick{{Key: key, Picks: []int{i}}}}
}

// TestTheOwnersAnswerReachesTheHook: a held command makes the window wait, named, with
// Codex's own words; its form holds the command; and the owner's Allow once or Reject,
// from the view or the Asks card, is what the hook prints, to the byte.
func TestTheOwnersAnswerReachesTheHook(t *testing.T) {
	for name, c := range map[string]struct {
		reply func(id string) mirror.OpenCodeReply
		want  string
	}{
		"allowed in the view":   {func(id string) mirror.OpenCodeReply { return pick(id, "decision", 0) }, allowed},
		"rejected in the view":  {func(id string) mirror.OpenCodeReply { return pick(id, "decision", 1) }, denied},
		"allowed from the list": {func(id string) mirror.OpenCodeReply { return mirror.OpenCodeReply{PromptID: id, Choice: "once"} }, allowed},
		"rejected from it":      {func(id string) mirror.OpenCodeReply { return mirror.OpenCodeReply{PromptID: id, Choice: "reject"} }, denied},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHookRig(t, true, nil)
			if h := r.d.of(mirror.TypeHello)[0]; !h.CodexAnswer {
				t.Fatal("the host does not say that it answers Codex")
			}
			a := r.asks("npm publish")
			p := r.pending("npm publish")
			if p.Kind != "permission" || p.Tool != "Command" || p.Detail != "Needs the network." || p.Choices != "once reject" || !strings.HasPrefix(p.PromptID, "cxa_") {
				t.Fatalf("waits on %+v", p)
			}
			f := r.form(1, p.PromptID).Form
			if f == nil || f.Approval == nil || *f.Approval != (mirror.CodexApproval{Command: "npm publish", Reason: "Needs the network.", Dir: "/work/a", Unsandboxed: true}) ||
				len(f.Questions) != 1 || len(f.Questions[0].Options) != 2 || f.Questions[0].Options[0].Label != "Allow once" || f.Questions[0].Options[1].Label != "Reject" {
				t.Fatalf("the form: %+v", f)
			}
			if m := r.answer(2, c.reply(p.PromptID)); m.Error != "" {
				t.Fatalf("refused: %+v", m)
			}
			if got := a.ended(t); got != c.want {
				t.Fatalf("the hook printed %q\nwant %q", got, c.want)
			}
			if len(r.pasted) != 0 || r.ran() != nil {
				t.Fatalf("typed %q, ran %q", r.pasted, r.ran())
			}
			waitUntil(t, "the window working again", func() bool {
				ms := r.d.of(mirror.TypeSessions)
				w := ms[len(ms)-1].Windows[0]
				return w.Status == "busy" && w.Pending == nil
			})
		})
	}
}

// TestNoAnswerAllowsNothing: whatever ends the wait but the owner's answer, the hook
// prints NOTHING, so Codex asks in its terminal. The ones that nobody could answer
// never wait at all: the hold is 20 s here, and each ends well within it.
func TestNoAnswerAllowsNothing(t *testing.T) {
	const cmd = "npm publish"
	token := mirror.TokenPrefix + "t"
	for name, c := range map[string]struct {
		readOnly bool
		prep     func(r *hookRig)
		ask      func(r *hookRig) *asked
		held     bool // it waits first
		then     func(r *hookRig)
	}{
		"nobody answers": {held: true, prep: func(*hookRig) { codexHold = 150 * time.Millisecond }},
		"muster goes away": {held: true, then: func(r *hookRig) {
			r.d.mu.Lock()
			_ = r.d.ws.CloseNow()
			r.d.mu.Unlock()
		}},
		"somebody comes to the terminal":  {held: true, then: func(r *hookRig) { r.setInput(time.Now()) }},
		"somebody is at the terminal":     {prep: func(r *hookRig) { r.setInput(time.Now().Add(-20 * time.Second)) }},
		"a muster that shows no approval": {prep: func(r *hookRig) { r.oldMuster = true }},
		"a read-only host":                {readOnly: true},
		"another conversation asks":       {ask: func(r *hookRig) *asked { return r.ask(hookInput(cxSecond, cmd), token, "%1") }},
		"another token":                   {ask: func(r *hookRig) *asked { return r.ask(hookInput(cxRoot, cmd), token+"x", "%1") }},
		"another pane":                    {ask: func(r *hookRig) *asked { return r.ask(hookInput(cxRoot, cmd), token, "%2") }},
		"another event": {ask: func(r *hookRig) *asked {
			return r.ask(strings.Replace(hookInput(cxRoot, cmd), "PermissionRequest", "PreToolUse", 1), token, "%1")
		}},
		"a caller Codex did not start": {prep: func(r *hookRig) { r.proc.state(os.Getpid(), 10, "sh", "S") }},
		"no muster-mirror":             {prep: func(r *hookRig) { r.dir += "/none" }, ask: func(r *hookRig) *asked { r.dir += "/x"; return r.asks(cmd) }},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHookRig(t, !c.readOnly, c.prep)
			if c.ask == nil {
				c.ask = func(r *hookRig) *asked { return r.asks(cmd) }
			}
			start := time.Now()
			a := c.ask(r)
			if c.held && name != "nobody answers" {
				r.pending(cmd)
			}
			if c.then != nil {
				c.then(r)
			}
			if got := a.ended(t); got != "" || a.why == nil {
				t.Fatalf("the hook printed %q (%v)", got, a.why)
			}
			if d := time.Since(start); d > 8*time.Second {
				t.Fatalf("it took %s", d)
			}
			if !c.held {
				for _, m := range r.d.of(mirror.TypeSessions) {
					if p := m.Windows[0].Pending; p != nil && p.PromptID != "" {
						t.Fatalf("muster was asked: %+v", p)
					}
				}
			}
		})
	}
}

// TestAHookCodexStopsTakesItsAskWithIt: Esc in the terminal kills the hook. The window
// stops waiting at once, and a late answer settles nothing.
func TestAHookCodexStopsTakesItsAskWithIt(t *testing.T) {
	r := newHookRig(t, true, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = AskCodexHook(ctx, r.dir, mirror.TokenPrefix+"t", "%1", []byte(hookInput(cxRoot, "npm publish")), &out)
	}()
	p := r.pending("npm publish")
	cancel()
	<-ended
	waitUntil(t, "the window working again", func() bool {
		ms := r.d.of(mirror.TypeSessions)
		w := ms[len(ms)-1].Windows[0]
		return w.Status == "busy" && w.Pending == nil
	})
	if m := r.answer(1, pick(p.PromptID, "decision", 0)); m.Refusal != "opencode-gone" || out.Len() != 0 {
		t.Fatalf("a late answer: %+v, printed %q", m, out.String())
	}
}

// TestAnAnswerCountsOnceAndForItsOwnCommand: two held commands are asked one after the
// other, the older first. The answer to the first, given again, settles nothing: the
// second goes on waiting and is answered by its own id.
func TestAnAnswerCountsOnceAndForItsOwnCommand(t *testing.T) {
	r := newHookRig(t, true, nil)
	one := r.asks("make one")
	first := r.pending("make one")
	time.Sleep(5 * time.Millisecond) // a later millisecond
	two := r.asks("make two")
	waitUntil(t, "both held", func() bool { r.src.mu.Lock(); defer r.src.mu.Unlock(); return len(r.src.held) == 2 })
	if m := r.answer(1, pick(first.PromptID, "decision", 0)); m.Error != "" {
		t.Fatalf("refused: %+v", m)
	}
	if got := one.ended(t); got != allowed {
		t.Fatalf("the first printed %q", got)
	}
	second := r.pending("make two")
	if second.PromptID == first.PromptID {
		t.Fatal("two commands share an id")
	}
	if m := r.answer(2, pick(first.PromptID, "decision", 0)); m.Refusal != "opencode-gone" {
		t.Fatalf("a replayed answer: %+v", m)
	}
	select {
	case <-two.done:
		t.Fatalf("the replay settled the second: %q", two.ended(t))
	case <-time.After(100 * time.Millisecond):
	}
	if m := r.answer(3, pick(second.PromptID, "decision", 1)); m.Error != "" {
		t.Fatalf("refused: %+v", m)
	}
	if got := two.ended(t); got != denied {
		t.Fatalf("the second printed %q", got)
	}
	if m := r.answer(4, pick(second.PromptID, "decision", 0)); m.Refusal != "opencode-gone" {
		t.Fatalf("an answer that came late: %+v", m)
	}
}

// TestWhatMusterCannotAllowIsLeftToTheTerminal: a hook is not held for something
// muster could only refuse. The window waits on it once Codex's prompt shows, and not
// before: Codex may refuse it without a prompt.
func TestWhatMusterCannotAllowIsLeftToTheTerminal(t *testing.T) {
	long := "echo " + strings.Repeat("a", 2000)
	tool := func(name, input string) string {
		return `{"session_id":"` + cxRoot + `","turn_id":"t2","cwd":"/work/a","hook_event_name":"PermissionRequest","permission_mode":"default","tool_name":"` + name + `","tool_input":` + input + `}`
	}
	for name, c := range map[string]struct{ in, summary string }{
		"a long command": {hookInput(cxRoot, long), long[:119] + "…"},
		"an MCP tool":    {tool("mcp__lab__wipe", `{"name":"x"}`), `mcp__lab__wipe {"name":"x"}`},
		"a file edit":    {tool("apply_patch", `{"command":"x"}`), `apply_patch {"command":"x"}`},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHookRig(t, true, nil)
			start := time.Now()
			a := r.ask(c.in, mirror.TokenPrefix+"t", "%1")
			if got := a.ended(t); got != "" || a.why == nil {
				t.Fatalf("the hook printed %q (%v)", got, a.why)
			}
			if d := time.Since(start); d > 5*time.Second {
				t.Fatalf("it was held for %s", d)
			}
			ws, _ := r.Windows(context.Background())
			if ag := ws[0].Agent; ag.Status != "busy" || ag.Pending != nil {
				t.Fatalf("before any prompt: %s, %+v", ag.Status, ag.Pending)
			}
			r.setTitle("[ ! ] Action Required | Fix the build | a")
			ws, _ = r.Windows(context.Background())
			ag := ws[0].Agent
			if ag.Status != "waiting" || ag.Pending == nil || ag.Pending.Summary != c.summary || ag.Pending.PromptID != "" || ag.Pending.Choices != "" {
				t.Fatalf("with the prompt up: %s, %+v", ag.Status, ag.Pending)
			}
			r.setTitle("Fix the build | a")
			ws, _ = r.Windows(context.Background())
			if ag := ws[0].Agent; ag.Status != "busy" || ag.Pending != nil {
				t.Fatalf("answered there: %s, %+v", ag.Status, ag.Pending)
			}
		})
	}
}

// TestWhatOfACommandCanBeAllowed: only a shell command every part of which is known
// and shown as it is. A character that shows as nothing is refused; one that can pass
// for another is named.
func TestWhatOfACommandCanBeAllowed(t *testing.T) {
	secret := "gh" + "p_" + strings.Repeat("a1B2", 9)
	const esc = `,"sandbox_permissions":"require_escalated"}`
	for name, c := range map[string]struct{ tool, input, cwd, blocked, shows, unusual string }{
		"a command":                        {"Bash", `{"command":"ls -la\n\tcd x","description":"d"` + esc, "/w", "", "ls -la\n\tcd x", ""},
		"2000 characters":                  {"Bash", `{"command":"` + strings.Repeat("é", 2000) + `"` + esc, "/w", "", strings.Repeat("é", 2000), "é (U+00E9)"},
		"2001":                             {"Bash", `{"command":"` + strings.Repeat("é", 2001) + `"` + esc, "/w", "long", "", ""},
		"a secret":                         {"Bash", `{"command":"curl -H 'Authorization: Bearer ` + secret + `' x"` + esc, "/w", "hidden", "", ""},
		"text turned around":               {"Bash", `{"command":"echo \u202egnp.exe"` + esc, "/w", "unseen", "", ""},
		"a zero-width space":               {"Bash", `{"command":"rm\u200b -rf"` + esc, "/w", "unseen", "", ""},
		"a no-break space":                 {"Bash", `{"command":"rm\u00a0x"` + esc, "/w", "unseen", "", ""},
		"an ideographic space":             {"Bash", `{"command":"rm\u3000x"` + esc, "/w", "unseen", "", ""},
		"an escape sequence":               {"Bash", `{"command":"echo \u001b[8mhidden"` + esc, "/w", "unseen", "", ""},
		"a variation selector":             {"Bash", `{"command":"./gradlew\ufe0f"` + esc, "/w", "unseen", "", ""},
		"a far one":                        {"Bash", `{"command":"./gradlew\udb40\udd00"` + esc, "/w", "unseen", "", ""},
		"a grapheme joiner":                {"Bash", `{"command":"./gradlew\u034f"` + esc, "/w", "unseen", "", ""},
		"a Hangul filler":                  {"Bash", `{"command":"./gradlew\u3164"` + esc, "/w", "unseen", "", ""},
		"a narrow one":                     {"Bash", `{"command":"./gradlew\uffa0"` + esc, "/w", "unseen", "", ""},
		"a blank Braille pattern":          {"Bash", `{"command":"./gradlew\u2800"` + esc, "/w", "unseen", "", ""},
		"a combining mark":                 {"Bash", `{"command":"l\u0332s"` + esc, "/w", "unseen", "", ""},
		"a letter that looks like another": {"Bash", `{"command":"./gr\u0430dlew — x"` + esc, "/w", "", "./gr\u0430dlew — x", "\u0430 (U+0430), — (U+2014)"},
		"too many to check":                {"Bash", `{"command":"абвгдежзийк"` + esc, "/w", "unseen", "", ""},
		"no folder":                        {"Bash", `{"command":"ls"` + esc, "", "dir", "ls", ""},
		"a folder of 301":                  {"Bash", `{"command":"ls"` + esc, "/" + strings.Repeat("a", 300), "dir", "ls", ""},
		"a folder with two spaces":         {"Bash", `{"command":"ls"` + esc, "/a  b", "dir", "ls", ""},
		"a folder of look-alikes":          {"Bash", `{"command":"ls"` + esc, "/\u0430", "", "ls", "\u0430 (U+0430)"},
		"a reason too long":                {"Bash", `{"command":"ls","description":"` + strings.Repeat("a", 601) + `"` + esc, "/w", "long", "ls", ""},
		"a field not known":                {"Bash", `{"command":"ls","additional_permissions":{"network":true}` + esc, "/w", "other", "", ""},
		"another tool":                     {"apply_patch", `{"command":"*** Begin Patch"}`, "/w", "other", "", ""},
		"its own process's input":          {"write_stdin", `{"session_id":1,"chars":"y\n"}`, "/w", "other", "", ""},
		"no command":                       {"Bash", `{"command":" "}`, "/w", "other", "", ""},
		"a network connection":             {"Bash", `{"command":"npm ci","description":"network-access https://registry.example:443"}`, "/w", "network", "npm ci", ""},
		"or the model saying so":           {"Bash", `{"command":"npm ci","description":" Network-Access x"` + esc, "/w", "network", "npm ci", ""},
		"a connection of no command":       {"Bash", `{"command":"network-access a.example:443","description":""}`, "/w", "network", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			a := codexApprovalText(codexHookInput{Tool: c.tool, Cwd: c.cwd, Input: json.RawMessage(c.input)}, func(string) bool { return true })
			if a.Blocked != c.blocked || (c.shows != "" && a.Command != c.shows) || strings.Contains(a.Command, secret) {
				t.Fatalf("blocked %q, shows %.80q", a.Blocked, a.Command)
			}
			if names, _ := a.Unusual(); c.blocked == "" && strings.Join(names, ", ") != c.unusual {
				t.Fatalf("names %q", names)
			}
			f, ok := mirror.NormalizeOpenCodeForm(mirror.CodexApprovalForm("cxa_"+strings.Repeat("0", 32), a))
			if !ok || (len(f.Questions[0].Options) == 2) != (c.blocked == "") {
				t.Fatalf("the form %v: %+v", ok, f)
			}
		})
	}
}

// TestACommandInTheSandboxIsAllowedOnlyAsTheSessionShowsIt. Codex's hook says nothing
// of extra permissions (with_additional_permissions): the call in the session file
// does. One that asks for them, that cannot be read, or that is not there, is left to
// the terminal. A command that leaves the sandbox asks for more than any of them.
func TestACommandInTheSandboxIsAllowedOnlyAsTheSessionShowsIt(t *testing.T) {
	for name, c := range map[string]struct {
		script, agent string
		escalated     bool
		want          string
	}{
		"a plain call":       {script: `text(await tools.exec_command({cmd:"make x", workdir:"/w"}));`},
		"extra permissions":  {script: `await tools.exec_command({cmd:"make x", sandbox_permissions:"with_additional_permissions", additional_permissions:{network:{enabled:true}}})`, want: "permissions"},
		"another command":    {script: `await tools.exec_command({cmd:"make y"})`, want: "permissions"},
		"one built of parts": {script: `const p = {["sandbox_"+"permissions"]: "x"}; await tools.exec_command({cmd:"make x", ...p})`, want: "permissions"},
		"no call at all":     {want: "permissions"},
		"a subagent's":       {script: `await tools.exec_command({cmd:"make x"})`, agent: cxSub, want: "permissions"},
		"out of the sandbox": {escalated: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHookRig(t, true, func(r *hookRig) {
				if c.script != "" {
					r.log.exec("call_1", c.script)
				}
			})
			in := hookInput(cxRoot, "make x")
			if !c.escalated {
				in = strings.Replace(in, `,"sandbox_permissions":"require_escalated"`, "", 1)
			}
			if c.agent != "" {
				in = strings.Replace(in, `"turn_id"`, `"agent_id":"`+c.agent+`","turn_id"`, 1)
			}
			a := r.ask(in, mirror.TokenPrefix+"t", "%1")
			if c.want != "" {
				if got := a.ended(t); got != "" || a.why == nil {
					t.Fatalf("not held, the hook printed %q (%v)", got, a.why)
				}
				r.src.mu.Lock()
				defer r.src.mu.Unlock()
				if len(r.src.held) != 0 || len(r.src.fallen) != 1 {
					t.Fatalf("held %d, in the terminal %d", len(r.src.held), len(r.src.fallen))
				}
				for _, f := range r.src.fallen {
					if f.a.form.Approval.Blocked != c.want {
						t.Fatalf("blocked for %q, want %q", f.a.form.Approval.Blocked, c.want)
					}
				}
				return
			}
			p := r.pending("make x")
			f := r.form(1, p.PromptID).Form
			if f == nil || f.Approval.Blocked != "" || len(f.Questions[0].Options) != 2 || p.Choices == "" {
				t.Fatalf("the list %+v, the form %+v", p, f)
			}
			if f.Approval.Unsandboxed != c.escalated || p.Dir != "/work/a" || p.Escalated != c.escalated {
				t.Fatalf("says of the sandbox %v, the list %+v", f.Approval.Unsandboxed, p)
			}
		})
	}
}

// TestAHangingMusterMirrorDoesNotHoldTheTerminal: a process that takes the connection
// and does nothing (suspended, say) is left within codexHookHeard, one that stops
// saying it is there within codexHookSilent; one that goes on saying so is waited for.
func TestAHangingMusterMirrorDoesNotHoldTheTerminal(t *testing.T) {
	heard, silent := codexHookHeard, codexHookSilent
	codexHookHeard, codexHookSilent = 150*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { codexHookHeard, codexHookSilent = heard, silent })
	const held = `{"held":true,"decision":"","input":""}` + "\n"
	input := hookInput(cxRoot, "make")
	for name, c := range map[string]struct {
		beats int
		want  string
	}{"says nothing": {0, ""}, "goes silent": {1, ""}, "is there": {10, allowed}} {
		t.Run(name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "cxhook")
			must(t, err)
			defer os.RemoveAll(dir)
			ln, err := net.Listen("unix", mirrorpath.CodexHookSocket(dir))
			must(t, err)
			defer ln.Close()
			last := make(chan string, 1)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				rd := bufio.NewReader(conn)
				_, _ = rd.ReadString('\n')
				for range c.beats {
					_, _ = conn.Write([]byte(held))
					time.Sleep(50 * time.Millisecond)
				}
				if c.want != "" {
					_, _ = conn.Write([]byte(`{"decision":"allow","input":"` + hookInputID(compactJSON([]byte(input))) + `"}` + "\n"))
				}
				s, _ := rd.ReadString('\n')
				last <- s
			}()
			var out bytes.Buffer
			start := time.Now()
			_ = AskCodexHook(context.Background(), dir, "t", "%1", []byte(input), &out)
			if d := time.Since(start); out.String() != c.want || d > 3*time.Second {
				t.Fatalf("printed %q after %s", out.String(), d)
			}
			if got, want := <-last, map[bool]string{true: "printed\n", false: "left\n"}[c.want != ""]; got != want {
				t.Fatalf("the hook said %q, want %q", got, want)
			}
		})
	}
}

// TestThisProcessSaysThatItIsThere: at once, then again and again while an approval is
// held, and nothing after the answer.
func TestThisProcessSaysThatItIsThere(t *testing.T) {
	r := newHookRig(t, true, nil)
	conn, err := net.Dial("unix", mirrorpath.CodexHookSocket(r.dir))
	must(t, err)
	defer conn.Close()
	b, _ := json.Marshal(hookAsk{Token: mirror.TokenPrefix + "t", Pane: "%1", Input: json.RawMessage(hookInput(cxRoot, "npm publish"))})
	_, err = conn.Write(append(b, '\n'))
	must(t, err)
	rd := bufio.NewReader(conn)
	for range 5 {
		if l, err := rd.ReadString('\n'); err != nil || l != `{"held":true,"decision":"","input":""}`+"\n" {
			t.Fatalf("%q, %v", l, err)
		}
	}
	r.pending("npm publish")
	// The hook leaves: the approval is the terminal's, and can no longer be answered.
	_, err = conn.Write([]byte("left\n"))
	must(t, err)
	waitUntil(t, "it to be the terminal's", func() bool {
		ms := r.d.of(mirror.TypeSessions)
		w := ms[len(ms)-1].Windows[0]
		return w.Status == "waiting" && w.Pending != nil && w.Pending.PromptID == "" && w.Pending.Summary == "npm publish"
	})
}

// TestTheHookTakesOnlyTheAnswerToItsOwnCommand: a reply that names another input, an
// unknown decision, or none, prints nothing.
func TestTheHookTakesOnlyTheAnswerToItsOwnCommand(t *testing.T) {
	input := hookInput(cxRoot, "make a && make <b>")
	own := hookInputID(compactJSON([]byte(input)))
	for name, c := range map[string]struct{ reply, want string }{
		"its own":             {`{"decision":"allow","input":"` + own + `"}` + "\n", allowed},
		"another command's":   {`{"decision":"allow","input":"` + hookInputID([]byte(hookInput(cxRoot, "make a"))) + `"}` + "\n", ""},
		"no command's":        {`{"decision":"allow"}` + "\n", ""},
		"no decision":         {`{"decision":"","input":"` + own + `"}` + "\n", ""},
		"an unknown one":      {`{"decision":"always","input":"` + own + `"}` + "\n", ""},
		"cut off":             {`{"decision":"allow","input":"` + own + `"}`, ""},
		"not JSON":            {"allow\n", ""},
		"the end, unanswered": {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "cxhook")
			must(t, err)
			defer os.RemoveAll(dir)
			ln, err := net.Listen("unix", mirrorpath.CodexHookSocket(dir))
			must(t, err)
			defer ln.Close()
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				line, _ := bufio.NewReader(conn).ReadBytes('\n')
				var ask hookAsk
				if json.Unmarshal(line, &ask) != nil || hookInputID(ask.Input) != own {
					return // what arrives is not what the hook was given
				}
				_, _ = conn.Write([]byte(c.reply))
			}()
			var out bytes.Buffer
			_ = AskCodexHook(context.Background(), dir, "t", "%1", []byte(input), &out)
			if out.String() != c.want {
				t.Fatalf("printed %q, want %q", out.String(), c.want)
			}
		})
	}
}

// TestWhatTheTerminalAsksInsteadIsSaid: an approval that went to the terminal is named
// by its command while the terminal's own prompt shows, with no id: nothing in muster
// can answer it. The title blinks between "[ ! ]" and "[ . ]"; both are the prompt.
func TestWhatTheTerminalAsksInsteadIsSaid(t *testing.T) {
	r := newHookRig(t, true, func(r *hookRig) { r.setInput(time.Now()) })
	if got := r.asks("npm publish").ended(t); got != "" {
		t.Fatalf("printed %q", got)
	}
	// The first title is the one from before the prompt shows.
	for _, title := range []string{"Fix the build | a", "[ ! ] Action Required | Fix the build | a", "[ . ] Action Required | Fix the build | a"} {
		r.setTitle(title)
		ws, _ := r.Windows(context.Background())
		ag := ws[0].Agent
		if ag.Status != "waiting" || ag.Bind != "verified" || ag.Pending == nil ||
			*ag.Pending != (mirror.Pending{Kind: "permission", Tool: "Command", Summary: "npm publish", Detail: "Needs the network."}) {
			t.Fatalf("%q: %s, %s, waits on %+v", title, ag.Status, ag.Bind, ag.Pending)
		}
	}
	r.setTitle("Fix the build | a")
	ws, _ := r.Windows(context.Background())
	if ag := ws[0].Agent; ag.Status != "busy" || ag.Pending != nil {
		t.Fatalf("answered there: %s, %+v", ag.Status, ag.Pending)
	}
}

// posted is an AgentMessage item that posts questions.
func (l *codexLog) posted(id, questions string) *codexLog {
	return l.item(`{"type":"AgentMessage","id":"` + id + `","delivery":"async","phase":"final_answer","content":[{"type":"Text","text":"q"}],"questions":` + questions + `}`)
}

// TestACodexQuestionIsAnsweredThroughItsQueue: the questions of the latest turn make
// the window wait whether the turn goes on or not, and the answer is handed to `codex
// queue` as Codex's own terminal writes one: pinned whole. To a turn that goes on, its
// word that it holds the message is enough, and the question is not asked again.
func TestACodexQuestionIsAnsweredThroughItsQueue(t *testing.T) {
	const two = `[{"title":"Which $colour?","options":["red @home","blue"]},{"title":"Why?","options":null}]`
	const message = `<send_user_message_question_reply>
[{"answer":"red @home","question":"Which \u0024colour?","questionItemId":"[\"request_user_input_async\",\"call_1\",0]"},` +
		`{"answer":"because \"so\"\nand so","question":"Why?","questionItemId":"[\"request_user_input_async\",\"call_1\",1]"}]
</send_user_message_question_reply>`
	for name, busy := range map[string]bool{"idle": false, "working": true} {
		t.Run(name, func(t *testing.T) {
			shortCodexSend(t, 3*time.Second)
			r := &hookRig{codexRig: newCodexRig(t)}
			r.log.start("t2").posted("call_1", two)
			if busy {
				r.put("mode", "waiting-in-queue\n") // Codex holds it until the turn ends
			} else {
				r.log.done("t2", "")
				r.appears(message)
			}
			r.d = r.run(true, true)
			p := r.pending("Which $colour? (and 1 more question)")
			if p.Kind != "question" || p.Tool != "question" || p.Options != "" || !strings.HasPrefix(p.PromptID, "cxq_") {
				t.Fatalf("waits on %+v", p)
			}
			f := r.form(1, p.PromptID).Form
			if f == nil || f.Approval != nil || len(f.Questions) != 2 || !f.Questions[1].Custom || len(f.Questions[0].Options) != 2 || f.Questions[0].Options[1].Label != "blue" {
				t.Fatalf("the form: %+v", f)
			}
			reply := mirror.OpenCodeReply{PromptID: p.PromptID, Picks: []mirror.OpenCodePick{{Key: "q0", Picks: []int{0}}, {Key: "q1", Other: "because \"so\"\nand so"}}}
			if m := r.answer(2, reply); m.Error != "" {
				t.Fatalf("refused: %+v", m)
			}
			got := r.ran()
			if len(got) != 1 || got[0][1] != "--thread="+cxRoot || got[0][2] != "--message="+message {
				t.Fatalf("ran %q\nwant %q", got, message)
			}
			if m := r.answer(3, reply); m.Refusal != "opencode-gone" || len(r.ran()) != 1 {
				t.Fatalf("answered twice: %+v", m)
			}
		})
	}
}

// TestACodexQuestionMusterCannotAnswerSaysSo: it is still listed, and can be put away. An answer that holds a secret is refused: it would stand on
// a command line.
func TestACodexQuestionMusterCannotAnswerSaysSo(t *testing.T) {
	secret := "gh" + "p_" + strings.Repeat("a1B2", 9)
	for name, c := range map[string]struct {
		questions string
		title     string
		off       bool
		want      bool
	}{
		"answerable":                 {questions: `[{"title":"Which?","options":["a","b"]}]`, want: true},
		"replying is off":            {questions: `[{"title":"Which?","options":["a","b"]}]`, off: true},
		"the window is not certain":  {questions: `[{"title":"Which?","options":["a","b"]}]`, title: "Other | a"},
		"an option too long to show": {questions: `[{"title":"Which?","options":["` + strings.Repeat("a", 201) + `"]}]`},
		"more questions than a form": {questions: `[` + strings.Repeat(`{"title":"Which?"},`, 8) + `{"title":"Which?"}]`},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCodexRig(t)
			r.log.start("t2").posted("call_1", c.questions).done("t2", "")
			r.src.setSends(!c.off)
			if c.title != "" {
				r.setTitle(c.title)
			}
			ws, _ := r.Windows(context.Background())
			ag := ws[0].Agent
			if ag.Status != "waiting" || ag.Pending == nil || ag.Pending.Kind != "question" || (ag.Pending.Choices == "answer") != c.want || !strings.HasPrefix(ag.Pending.PromptID, "cxq_") {
				t.Fatalf("%s, %+v", ag.Status, ag.Pending)
			}
			if c.want && ag.Pending.Options != "a\nb" {
				t.Fatalf("offers %q", ag.Pending.Options)
			}
		})
	}
	t.Run("a Codex with no queue", func(t *testing.T) {
		r := &hookRig{codexRig: newCodexRig(t)}
		r.put("mode", "old\n")
		r.log.start("t2").posted("call_1", `[{"title":"Which?"}]`).done("t2", "")
		r.d = r.run(true, true)
		p := r.pending("Which?")
		if m := r.answer(1, mirror.OpenCodeReply{PromptID: p.PromptID, Picks: []mirror.OpenCodePick{{Key: "q0", Other: "x"}}}); m.Refusal != "opencode-unreachable" {
			t.Fatalf("%+v", m)
		}
		r.pending("Which?") // still open
	})
	t.Run("a secret in the answer", func(t *testing.T) {
		r := &hookRig{codexRig: newCodexRig(t)}
		r.log.start("t2").posted("call_1", `[{"title":"Which token?"}]`).done("t2", "")
		r.d = r.run(true, true)
		p := r.pending("Which token?")
		if m := r.answer(1, mirror.OpenCodeReply{PromptID: p.PromptID, Picks: []mirror.OpenCodePick{{Key: "q0", Other: "use " + secret}}}); m.Refusal != "opencode-refused" || r.ran() != nil {
			t.Fatalf("%+v, ran %d", m, len(r.ran()))
		}
	})
}

// TestAQuestionHoldsUpNothingOnceItsTurnIsOver: a message goes to the window as to an
// idle one, by the turn's end, whether or not muster could answer the question; while
// the turn runs it does not.
func TestAQuestionHoldsUpNothingOnceItsTurnIsOver(t *testing.T) {
	for name, c := range map[string]struct {
		questions string
		over      bool
	}{
		"an answerable one":  {`[{"title":"Which?","options":["a"]}]`, true},
		"one it cannot show": {`[{"title":"Which?","options":["` + strings.Repeat("a", 201) + `"]}]`, true},
		"while it runs":      {`[{"title":"Which?","options":["a"]}]`, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := &hookRig{codexRig: newCodexRig(t)}
			r.log.start("t2").posted("call_1", c.questions) // records 5 to 7
			since := codexAt(5)
			if c.over {
				r.log.done("t2", "")
				since = codexAt(8)
			}
			r.appears("go on")
			r.d = r.run(true, true)
			if p := r.pending("Which?"); (p.TurnOver == codexAt(8)) != c.over || (p.TurnOver == 0) == c.over {
				t.Fatalf("the turn ended at %d", p.TurnOver)
			}
			m := cxPaste(1, "go on")
			m.Since = since
			r.d.send(t, m)
			a := pastedOf(t, r.d, 1)
			if c.over && (a.Error != "" || len(r.ran()) != 1) || !c.over && (a.Refusal != "codex-not-idle" || r.ran() != nil) {
				t.Fatalf("answered %q %q, ran %d", a.Refusal, a.Error, len(r.ran()))
			}
		})
	}
}

// TestAWaitThatHangsIsNotSaidToWait: the lines that say an approval is held come from
// the wait itself, so when what it looks at hangs they stop, and the hook leaves.
func TestAWaitThatHangsIsNotSaidToWait(t *testing.T) {
	heard, silent := codexHookHeard, codexHookSilent
	codexHookSilent = 1500 * time.Millisecond
	t.Cleanup(func() { codexHookHeard, codexHookSilent = heard, silent })
	r := newHookRig(t, true, nil)
	a := r.asks("npm publish")
	r.pending("npm publish")
	r.mu.Lock() // LastInput, and so the wait, hangs on it
	defer r.mu.Unlock()
	start := time.Now()
	if got := a.ended(t); got != "" || time.Since(start) > 4*time.Second {
		t.Fatalf("printed %q after %s", got, time.Since(start))
	}
}

// TestAQuestionKeepsHowItsTurnFailed: a turn that posts one and then meets a usage limit.
func TestAQuestionKeepsHowItsTurnFailed(t *testing.T) {
	r := newCodexRig(t)
	r.log.start("t2").posted("call_1", `[{"title":"Which?"}]`).done("t2", `{"message":"m","codex_error_info":"usage_limit_exceeded"}`)
	ws, _ := r.Windows(context.Background())
	ag := ws[0].Agent
	if ag.Status != "waiting" || ag.Pending == nil || ag.Pending.TurnOver != codexAt(8) || ag.TurnError == nil || ag.TurnError.Kind != "usage_limit" {
		t.Fatalf("%s, waits on %+v, failed %+v", ag.Status, ag.Pending, ag.TurnError)
	}
}

// TestADismissedQuestionStaysAway, one muster has no form for too, across a restart of
// muster-mirror; Codex is handed nothing. An approval is not dismissed.
func TestADismissedQuestionStaysAway(t *testing.T) {
	dir := t.TempDir()
	r := &hookRig{codexRig: newCodexRig(t)}
	r.src.useHook(dir)
	r.log.start("t2").posted("call_1", `[{"title":"Which?","options":["`+strings.Repeat("a", 201)+`"]}]`).done("t2", "")
	r.d = r.run(true, false)
	p := r.pending("Which?")
	if m := r.answer(1, mirror.OpenCodeReply{PromptID: p.PromptID, Dismiss: true}); m.Error != "" {
		t.Fatalf("refused: %+v", m)
	}
	again := NewCodexSource()
	again.useHook(dir)
	for name, src := range map[string]*CodexSource{"now": r.src, "after a restart": again} {
		// Another reader of the same process: the host goes on using its own.
		reader := &codexRig{proc: r.proc, src: src, title: "Fix the build | a"}
		ws, _ := reader.Windows(context.Background())
		if ag := ws[0].Agent; ag.Status != "idle" || ag.Pending != nil {
			t.Fatalf("%s: %s, %+v", name, ag.Status, ag.Pending)
		}
	}
	if r.ran() != nil {
		t.Fatalf("ran %q", r.ran())
	}
	h := newHookRig(t, true, nil)
	h.asks("npm publish")
	if m := h.answer(1, mirror.OpenCodeReply{PromptID: h.pending("npm publish").PromptID, Dismiss: true}); m.Refusal != "opencode-gone" {
		t.Fatalf("an approval dismissed: %+v", m)
	}
}

// TestCodexsTitleSaysActionRequiredForAQuestionToo, while the turn that posted it goes
// on: the question is named all the same, unless a running call asks for approval.
func TestCodexsTitleSaysActionRequiredForAQuestionToo(t *testing.T) {
	r := newCodexRig(t)
	r.log.start("t2").posted("call_1", `[{"title":"Which?","options":["a","b"]}]`)
	r.src.setSends(true)
	r.setTitle("[ ! ] Action Required | Fix the build | a")
	ws, _ := r.Windows(context.Background())
	if p := ws[0].Agent.Pending; p == nil || p.Summary != "Which?" || p.PromptID == "" {
		t.Fatalf("waits on %+v", p)
	}
	r.log.exec("call_2", `const r = await tools.exec_command({cmd:"npm publish",sandbox_permissions:"require_escalated",justification:"To release?"});`)
	ws, _ = r.Windows(context.Background())
	if p := ws[0].Agent.Pending; p == nil || p.Kind != "" || p.Last != "To release?" {
		t.Fatalf("waits on %+v", p)
	}
}

// TestTheHooksRecordNamesTheConversation: what Codex said at SessionStart binds the
// window whatever its title says, as long as it fits the live process. One that does
// not is no record: the title decides, as without the hook.
func TestTheHooksRecordNamesTheConversation(t *testing.T) {
	now := time.Now()
	const byHook, byTitle = "session-hook", "title"
	good := codexRecord{PID: 11, Start: "100", Pane: "%1", Session: cxSecond, At: now.UnixMilli()}
	for name, c := range map[string]struct {
		rec    func(r *codexRecord)
		prep   func(t *testing.T, r *codexRig, file string)
		gen    string
		source string
	}{
		"exact, where the title names the other": {gen: cxSecond, source: byHook},
		"a pid used again":                       {rec: func(r *codexRecord) { r.Start = "99" }, gen: cxRoot, source: byTitle},
		"another process's":                      {rec: func(r *codexRecord) { r.PID = 12 }, gen: cxRoot, source: byTitle},
		"another pane's":                         {rec: func(r *codexRecord) { r.Pane = "%2" }, gen: cxRoot, source: byTitle},
		"of tomorrow":                            {rec: func(r *codexRecord) { r.At = now.Add(24 * time.Hour).UnixMilli() }, gen: cxRoot, source: byTitle},
		"a conversation Codex has not loaded":    {rec: func(r *codexRecord) { r.Session = cxSub }, gen: cxRoot, source: byTitle},
		"/new, with no message yet": {prep: func(_ *testing.T, r *codexRig, _ string) {
			r.lockAt(32, cxSub2, now.Add(time.Second))
		}, gen: cxRoot, source: byTitle},
		"/resume to the other": {prep: func(_ *testing.T, r *codexRig, _ string) {
			r.lockAt(33, cxRoot, now.Add(time.Second))
		}, gen: cxRoot, source: byTitle},
		"a file others can write": {prep: func(t *testing.T, _ *codexRig, f string) { must(t, os.Chmod(f, 0o666)) }, gen: cxRoot, source: byTitle},
		"a link": {prep: func(t *testing.T, _ *codexRig, f string) {
			must(t, os.Rename(f, f+".real"))
			must(t, os.Symlink(f+".real", f))
		}, gen: cxRoot, source: byTitle},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCodexRig(t)
			r.cx.index(named(cxRoot, "Fix the build"), named(cxSecond, "Other"))
			r.proc.open(11, 21, r.cx.file(5, rootLine(cxSecond)))
			r.lockAt(30, cxRoot, now.Add(-time.Hour))
			r.lockAt(31, cxSecond, now.Add(-time.Minute))
			dir := t.TempDir()
			rec := good
			if c.rec != nil {
				c.rec(&rec)
			}
			b, _ := json.Marshal(rec)
			must(t, os.MkdirAll(CodexSessionsDir(dir), 0o700))
			file := codexRecordFile(dir, 11)
			must(t, os.WriteFile(file, b, 0o600))
			if c.prep != nil {
				c.prep(t, r, file)
			}
			r.src.useHook(dir)
			ws, _ := r.Windows(context.Background())
			if ag := ws[0].Agent; ag.Gen != c.gen || ag.Source != c.source || ag.Bind != "verified" {
				t.Fatalf("shows %s by %q (%s)\nwant %s by %q", ag.Gen, ag.Source, ag.Bind, c.gen, c.source)
			}
		})
	}
}

// lockAt makes the process hold id's lock, made or taken again at when.
func (r *codexRig) lockAt(fd int, id string, when time.Time) {
	r.t.Helper()
	p := filepath.Join(r.cx.root, "thread-writer-locks", id+".lock")
	must(r.t, os.MkdirAll(filepath.Dir(p), 0o755))
	must(r.t, os.WriteFile(p, nil, 0o644))
	must(r.t, os.Chtimes(p, when, when))
	link := filepath.Join(r.proc.root, "11", "fd", fmt.Sprint(fd))
	_ = os.Remove(link)
	must(r.t, os.Symlink(p, link))
}

// TestTheHookRecordsItsOwnCodex: the record names the Codex that started the hook,
// through a shell or not, by its start time; a record of a process that is gone goes.
func TestTheHookRecordsItsOwnCodex(t *testing.T) {
	now := time.UnixMilli(1767225600123)
	proc := newFakeProc(t)
	proc.add(11, 10, "codex", "/work", "codex", "resume")
	proc.add(12, 11, "sh", "/work", "sh", "-c", "x")
	proc.add(13, 12, "muster-mirror", "/work", "muster-mirror", "codex-hook")
	proc.add(14, 10, "sh", "/work", "sh")
	start, err := readProcEntry(proc.root, 11)
	must(t, err)
	dir := t.TempDir()
	must(t, os.MkdirAll(CodexSessionsDir(dir), 0o700))
	must(t, os.WriteFile(codexRecordFile(dir, 99), []byte("{}"), 0o600))
	must(t, RecordCodexSession(dir, proc.root, 13, "%1", cxRoot, now))
	r, err := readCodexRecord(codexRecordFile(dir, 11))
	if err != nil || r != (codexRecord{PID: 11, Start: start.start, Pane: "%1", Session: cxRoot, At: 1767225600123}) {
		t.Fatalf("%+v, %v", r, err)
	}
	if _, err := os.Stat(codexRecordFile(dir, 99)); err == nil {
		t.Error("the record of a process that is gone stays")
	}
	for name, err := range map[string]error{
		"not from Codex": RecordCodexSession(dir, proc.root, 14, "%1", cxRoot, now),
		"no pane":        RecordCodexSession(dir, proc.root, 13, "", cxRoot, now),
		"no id":          RecordCodexSession(dir, proc.root, 13, "%1", "../../x", now),
	} {
		if err == nil {
			t.Errorf("%s: recorded", name)
		}
	}
}
