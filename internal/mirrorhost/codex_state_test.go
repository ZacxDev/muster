package mirrorhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/codexhost"
	"github.com/ZacxDev/muster/internal/mirror"
)

// codexT0 is 2026-01-01T00:00:00Z, the time of a codexLog's first record; each
// later record is one second on.
const codexT0 = int64(1767225600000)

// codexLog is a synthetic session file being written.
type codexLog struct {
	t    *testing.T
	path string
	n    int
}

func newCodexLog(t *testing.T, id string) *codexLog {
	l := &codexLog{t: t, path: newFakeCodexHome(t).file(1, "")}
	must(t, os.WriteFile(l.path, nil, 0o644))
	return l.add("session_meta", `{"id":"`+id+`","cwd":"/work/a","thread_source":"user"}`)
}

func (l *codexLog) add(typ, payload string) *codexLog {
	l.t.Helper()
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_WRONLY, 0o644)
	must(l.t, err)
	defer f.Close()
	_, err = fmt.Fprintf(f, `{"timestamp":"2026-01-01T00:%02d:%02d.000Z","ordinal":%d,"type":%q,"payload":%s}`+"\n", l.n/60, l.n%60, l.n, typ, payload)
	must(l.t, err)
	l.n++
	return l
}

func (l *codexLog) event(p string) *codexLog { return l.add("event_msg", p) }
func (l *codexLog) item(i string) *codexLog {
	return l.event(`{"type":"item_completed","item":` + i + `}`)
}

func (l *codexLog) start(turn string) *codexLog {
	return l.event(`{"type":"task_started","turn_id":"`+turn+`","model_context_window":200000}`).
		add("turn_context", `{"turn_id":"`+turn+`","cwd":"/work/a","model":"model-x"}`)
}

func (l *codexLog) done(turn, err string) *codexLog {
	if err != "" {
		err = `,"error":` + err
	}
	return l.event(`{"type":"task_complete","turn_id":"` + turn + `"` + err + `}`)
}

func (l *codexLog) user(s string) *codexLog {
	return l.item(fmt.Sprintf(`{"type":"UserMessage","id":"u%d","content":[{"type":"text","text":%q}]}`, l.n, s))
}

func (l *codexLog) agent(s string) *codexLog {
	return l.item(fmt.Sprintf(`{"type":"AgentMessage","id":"a%d","content":[{"type":"Text","text":%q}]}`, l.n, s))
}

func (l *codexLog) exec(id, script string) *codexLog {
	return l.add("response_item", fmt.Sprintf(`{"type":"custom_tool_call","call_id":%q,"name":"exec","input":%q}`, id, script))
}

func (l *codexLog) execDone(id string) *codexLog {
	return l.add("response_item", fmt.Sprintf(`{"type":"custom_tool_call_output","call_id":%q,"output":"ok"}`, id))
}

func (l *codexLog) tokens(used int, limits string) *codexLog {
	return l.event(fmt.Sprintf(`{"type":"token_count","info":{"last_token_usage":{"input_tokens":%d},"model_context_window":180000},"rate_limits":%s}`, used, limits))
}

// codexAt is the time of the log's record n, Unix ms.
func codexAt(n int) int64 { return codexT0 + int64(n)*1000 }

// TestCodexStatusFromItsFileAndTitle: one case per rule of what a Codex window
// is doing, with the time it has been.
func TestCodexStatusFromItsFileAndTitle(t *testing.T) {
	const ask = "[ ! ] Action Required | Fix the build | a"
	for _, c := range []struct {
		name    string
		log     func(l *codexLog) // record 0 is the meta
		title   string
		started int64
		status  string
		since   int64
		pending *mirror.Pending
	}{
		{name: "no turn yet", log: func(l *codexLog) {}, status: "idle"},
		{name: "a turn running", log: func(l *codexLog) { l.start("t1").user("go") }, started: codexAt(0), status: "busy", since: codexAt(1)},
		{name: "a turn ended", log: func(l *codexLog) { l.start("t1").user("go").agent("done").done("t1", "") }, status: "idle", since: codexAt(5)},
		{name: "a turn interrupted", log: func(l *codexLog) { l.start("t1").user("go").event(`{"type":"turn_aborted","turn_id":"t1"}`) }, status: "idle", since: codexAt(4)},
		{name: "a turn a killed process left open", log: func(l *codexLog) { l.start("t1").user("go") }, started: codexAt(500), status: "idle", since: codexAt(500)},
		{name: "waiting on an approval: the command, and why", log: func(l *codexLog) {
			l.start("t1").user("go").agent("I'll publish it.").exec("c1", "const r = await tools.exec_command({cmd: \"npm publish \\\"x\\\"\", justification: 'It needs the network.'});")
		}, title: ask, status: "waiting", since: codexAt(5), pending: &mirror.Pending{Summary: `Command: npm publish "x"`, Tool: "Command", Last: "It needs the network."}},
		{name: "waiting, the script read as a template, no reason given", log: func(l *codexLog) {
			l.start("t1").user("go").agent("Listing.").exec("c1", "text(await tools.exec_command({cmd:`ls -la\nwc`}))")
		}, title: ask, status: "waiting", since: codexAt(5), pending: &mirror.Pending{Summary: "Command: ls -la", Tool: "Command", Last: "Listing."}},
		{name: "waiting, another tool than a command", log: func(l *codexLog) {
			l.start("t1").exec("c1", "await tools.apply_patch(p)")
		}, title: ask, status: "waiting", since: codexAt(3), pending: &mirror.Pending{Summary: "Command: apply_patch", Tool: "Command"}},
		{name: "waiting, a script naming no command", log: func(l *codexLog) {
			l.start("t1").exec("c1", "await tools.exec_command(options)")
		}, title: ask, status: "waiting", since: codexAt(3), pending: &mirror.Pending{Summary: "Command", Tool: "Command"}},
		{name: "waiting, two commands: both named, neither's reason given for the other", log: func(l *codexLog) {
			l.start("t1").agent("Cleaning up.").exec("c1", `exec_command({cmd:"rm -rf /srv/data",justification:"delete data"}); exec_command({cmd:"ls"})`)
		}, title: ask, status: "waiting", since: codexAt(4), pending: &mirror.Pending{Summary: "Command: 2 in one script: rm -rf /srv/data; ls", Tool: "Command", Last: "Cleaning up."}},
		{name: "waiting on a second call: a new wait", log: func(l *codexLog) {
			l.start("t1").exec("c1", "x({cmd:'one'})").execDone("c1").exec("c2", "x({cmd:'two'})")
		}, title: ask, status: "waiting", since: codexAt(5), pending: &mirror.Pending{Summary: "Command: two", Tool: "Command"}},
		{name: "waiting, nothing known", log: func(l *codexLog) { l.start("t1") }, title: ask, status: "waiting", since: codexAt(1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newCodexLog(t, cxRoot)
			c.log(l)
			ap := ResolveCodexPane(NewCodexSource(), "%1", c.started, c.title, []string{l.path})
			if ap.Gen != cxRoot || ap.Status != c.status || ap.StatusSince != c.since || ap.Busy != (c.status == "busy") {
				t.Fatalf("status %q since %d busy %v; want %q since %d", ap.Status, ap.StatusSince, ap.Busy, c.status, c.since)
			}
			if (ap.Pending == nil) != (c.pending == nil) || (c.pending != nil && *ap.Pending != *c.pending) {
				t.Fatalf("pending %+v, want %+v", ap.Pending, c.pending)
			}
		})
	}
}

// TestAWaitingCodexWindowWithNoSessionIsStillWaiting: the title alone says so.
func TestAWaitingCodexWindowWithNoSessionIsStillWaiting(t *testing.T) {
	ap := ResolveCodexPane(NewCodexSource(), "%1", 0, "[ ! ] Action Required | a", nil)
	if ap.Gen != "" || ap.Status != "waiting" || ap.StatusSince != 0 || ap.Pending != nil {
		t.Fatalf("%+v", ap)
	}
}

// TestACodexSecretNeverLeavesInAPending: what looks like a secret is redacted
// from the command and from the reason.
func TestACodexSecretNeverLeavesInAPending(t *testing.T) {
	secret := "gh" + "p_" + strings.Repeat("a1B2", 9)
	l := newCodexLog(t, cxRoot).start("t1").exec("c1", `x({cmd: "curl -H 'Authorization: Bearer `+secret+`' h", justification: "token `+secret+`"})`)
	p := ResolveCodexPane(NewCodexSource(), "%1", 0, "[ ! ] Action Required | a", []string{l.path}).Pending
	if p == nil || !strings.HasPrefix(p.Summary, "Command: curl -H ") || strings.Contains(p.Summary+p.Last, secret[:12]) {
		t.Fatalf("%+v", p)
	}
}

// TestHowACodexTurnEnded: a failed turn is reported with the code and the reset
// the file states, and nothing guessed; one that ended well is not.
func TestHowACodexTurnEnded(t *testing.T) {
	const limit = `{"message":"You've hit your usage limit. Try again at 9:00 PM.","codex_error_info":"usage_limit_exceeded"}`
	reset := codexT0/1000 + 7200
	full := fmt.Sprintf(`{"limit_id":"codex","primary":{"used_percent":100,"window_minutes":300,"resets_at":%d},"secondary":{"used_percent":40,"window_minutes":10080,"resets_at":%d}}`, reset, reset+99)
	for _, c := range []struct {
		name string
		log  func(l *codexLog)
		want *mirror.TurnError
	}{
		{"ended well", func(l *codexLog) { l.start("t1").user("go").agent("done").done("t1", "") }, nil},
		{"a limit whose window says when it resets", func(l *codexLog) { l.start("t1").user("go").tokens(9, full).done("t1", limit) },
			&mirror.TurnError{Kind: "usage_limit", At: codexAt(5), ResetsAt: reset * 1000, Quick: 1}},
		{"a limit whose reset only the message names", func(l *codexLog) { l.start("t1").user("go").done("t1", limit) },
			&mirror.TurnError{Kind: "usage_limit", At: codexAt(4), Quick: 1}},
		{"another error, after some work", func(l *codexLog) {
			l.start("t1").user("go").agent("working").done("t1", `{"message":"x","codex_error_info":"server_overloaded"}`)
		}, &mirror.TurnError{Kind: "server_overloaded", At: codexAt(5)}},
		{"three quick failures in a row", func(l *codexLog) {
			for _, id := range []string{"t1", "t2", "t3"} {
				l.start(id).user("go").done(id, `{"message":"x"}`)
			}
		}, &mirror.TurnError{Kind: "error", At: codexAt(12), Quick: 3}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newCodexLog(t, cxRoot)
			c.log(l)
			got := ResolveCodexPane(NewCodexSource(), "%1", 0, "", []string{l.path}).TurnError
			if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

// TestACodexFileIsReadOnceAndThenOnlyWhatIsNew: after the first listing the
// bytes already read are overwritten in place: a listing that read them again
// would lose the turn they hold. A file no window shows is forgotten, and one
// replaced or cut short is read afresh.
func TestACodexFileIsReadOnceAndThenOnlyWhatIsNew(t *testing.T) {
	s := NewCodexSource()
	look := func(l *codexLog) AgentPane { return ResolveCodexPane(s, "%1", 0, "", []string{l.path}) }
	l := newCodexLog(t, cxRoot).start("t1").user("one")
	if ap := look(l); ap.Status != "busy" || ap.StatusSince != codexAt(1) || ap.LastMessage != codexAt(3)/1000 {
		t.Fatalf("first: %+v", ap)
	}
	st, err := os.Stat(l.path)
	must(t, err)
	f, err := os.OpenFile(l.path, os.O_WRONLY, 0o644)
	must(t, err)
	_, err = f.WriteAt(append(bytes.Repeat([]byte{'x'}, int(st.Size())-1), '\n'), 0)
	must(t, err)
	must(t, f.Close())
	if ap := look(l.agent("two")); ap.Status != "busy" || ap.StatusSince != codexAt(1) || ap.LastMessage != codexAt(4)/1000 {
		t.Fatalf("after an append: %+v", ap)
	}
	if ap := look(l.done("t1", "")); ap.Status != "idle" || ap.StatusSince != codexAt(5) {
		t.Fatalf("after the turn: %+v", ap)
	}

	other := newCodexLog(t, cxSecond)
	s.keep(map[string]AgentPane{"%2": look(other)})
	if len(s.files) != 1 || s.files[other.path] == nil {
		t.Fatalf("kept %d files, want the one a window shows", len(s.files))
	}
	other.start("t9").user("x")
	look(other)
	must(t, os.Truncate(other.path, 0))
	other.n = 0
	other.add("session_meta", `{"id":"`+cxSecond+`","thread_source":"user"}`)
	if ap := look(other); ap.Status != "idle" || ap.StatusSince != 0 {
		t.Fatalf("a file cut short: %+v", ap)
	}
	s.keep(nil)
	if len(s.files)+len(s.metas)+len(s.index) != 0 {
		t.Fatalf("with no Codex window left it still holds %d files, %d metas, %d indexes", len(s.files), len(s.metas), len(s.index))
	}
}

func TestWhenACodexProcessStarted(t *testing.T) {
	proc := newFakeProc(t)
	must(t, os.WriteFile(proc.root+"/stat", []byte("cpu 1 2\nbtime 1767225000\nprocesses 9\n"), 0o644))
	if got := codexStarted(proc.root, "60000"); got != 1767225600000 {
		t.Errorf("codexStarted = %d, want boot + 600 s", got)
	}
	if got := codexStarted(proc.root, "x"); got != 0 {
		t.Errorf("an unreadable start = %d", got)
	}
}

// watchCodex runs a real host over one Codex window showing files under title
// and opens its view.
func watchCodex(t *testing.T, src *CodexSource, l *codexLog, m mirror.Msg) (*drivenMuster, *windowsBackend, func(string, ...string)) {
	t.Helper()
	b := &windowsBackend{}
	show := func(title string, files ...string) {
		ap := ResolveCodexPane(src, "%7", 0, title, files)
		b.set(WindowInfo{Session: "c", ID: "@7", Active: true, Pane: "%7", PanePID: 1, Command: "codex", Agent: &ap})
	}
	show("", l.path)
	d := newDrivenMuster(t)
	d.run(t, b, nil, false)
	m.Type, m.ID, m.Session, m.Window = mirror.TypeWatch, 4, "c", "@7"
	d.send(t, m)
	return d, b, show
}

func codexEvents(d *drivenMuster) (evs []cctranscript.Event) {
	for _, m := range d.of(mirror.TypeEvents) {
		if m.Reset {
			evs = nil
		}
		evs = append(evs, m.Events...)
	}
	return evs
}

func texts(evs []cctranscript.Event) (out []string) {
	for _, e := range evs {
		out = append(out, e.Kind+":"+e.Text+e.Tool)
	}
	return out
}

// TestACodexViewStreamsItsFile, end to end through the host: the backfill (a
// Reset, the prompt index, the context), then live lines, the running calls
// while they run, busy and idle; a conversation that changes starts the view
// over; every text is redacted.
func TestACodexViewStreamsItsFile(t *testing.T) {
	secret := "gh" + "p_" + strings.Repeat("a1B2", 9)
	src := NewCodexSource()
	l := newCodexLog(t, cxRoot).start("t1").user("list them, token "+secret).tokens(27000, "null").agent("Listing.").done("t1", "")
	d, _, show := watchCodex(t, src, l, mirror.Msg{})
	wait := func(what string, ok func() bool) { t.Helper(); waitUntil(t, what, ok) }
	last := func() mirror.Msg { ms := d.of(mirror.TypeEvents); return ms[len(ms)-1] }
	wait("the prompt index", func() bool {
		return slices.ContainsFunc(d.of(mirror.TypeEvents), func(m mirror.Msg) bool { return m.PromptIndex })
	})
	first := d.of(mirror.TypeEvents)[0]
	if !first.Reset || first.Gen != cxRoot || first.Busy {
		t.Fatalf("the first batch: %+v", first)
	}
	evs := codexEvents(d)
	if len(evs) != 2 || evs[0].Kind != "prompt" || evs[1].Text != "Listing." || strings.Contains(evs[0].Text, secret[:12]) || !strings.HasPrefix(evs[0].Text, "list them, token ") || evs[0].Cwd != "/work/a" {
		t.Fatalf("the backfill: %+v", evs)
	}
	var got *mirror.AgentContext
	for _, m := range d.of(mirror.TypeEvents) {
		if m.Context != nil {
			got = m.Context
		}
		if m.PromptIndex && (len(m.Prompts) != 1 || m.Prompts[0].Line != evs[0].Line || strings.Contains(m.Prompts[0].Text, secret[:12])) {
			t.Errorf("the prompt index: %+v", m.Prompts)
		}
	}
	if got == nil || *got != (mirror.AgentContext{Tokens: 27000, Limit: 180000, Model: "model-x"}) {
		t.Errorf("the context readout: %+v", got)
	}

	l.start("t2").user("again").exec("c1", "x({cmd:'ls fixtures'})")
	wait("the running call", func() bool {
		m := last()
		return m.RunningList && len(m.Running) == 1 && m.Running[0].Tool == "Command" && m.Running[0].Target == "ls fixtures" && m.Running[0].Input == "" && m.Busy
	})
	l.execDone("c1").agent("Again done.").done("t2", "")
	wait("the turn's end", func() bool { m := last(); return !m.Busy && m.RunningList && len(m.Running) == 0 })
	// 🔴 The turn's end names the status time the window list has for it, and no message
	// goes out without one: suggested replies are held to it.
	if ap := ResolveCodexPane(src, "%7", 0, "", []string{l.path}); ap.Status != "idle" || ap.StatusSince == 0 || last().StatusSince != ap.StatusSince {
		t.Errorf("the turn ended at %d, the list says %s since %d", last().StatusSince, ap.Status, ap.StatusSince)
	}
	if i := slices.IndexFunc(d.of(mirror.TypeEvents), func(m mirror.Msg) bool { return m.StatusSince == 0 }); i >= 0 {
		t.Errorf("message %d names no status time", i)
	}
	if evs := texts(codexEvents(d)); !slices.Equal(evs[1:], []string{"text:Listing.", "prompt:again", "text:Again done."}) {
		t.Fatalf("after a live turn: %q", evs)
	}

	next := newCodexLog(t, cxSecond).start("n1").user("a new one")
	show("", next.path)
	wait("the other conversation", func() bool { return slices.Equal(texts(codexEvents(d)), []string{"prompt:a new one"}) })
	if m := last(); m.Gen != cxSecond {
		t.Fatalf("the view is of %q", m.Gen)
	}
}

// TestACodexViewResumes: a reconnect at a line end this file has is sent only
// what is new, with no Reset; one at any other offset starts over.
func TestACodexViewResumes(t *testing.T) {
	for _, c := range []struct {
		name  string
		shift int64
		reset bool
		want  []string
	}{
		{"at a line end", 0, false, []string{"text:new"}},
		{"inside a line", -5, true, []string{"prompt:old", "text:new"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newCodexLog(t, cxRoot).start("t1").user("old")
			st, err := os.Stat(l.path)
			must(t, err)
			l.agent("new")
			d, _, _ := watchCodex(t, NewCodexSource(), l, mirror.Msg{Gen: cxRoot, Offset: st.Size() + c.shift})
			waitUntil(t, "the new line", func() bool { return slices.Contains(texts(codexEvents(d)), "text:new") })
			if got := texts(codexEvents(d)); !slices.Equal(got, c.want) || d.of(mirror.TypeEvents)[0].Reset != c.reset {
				t.Fatalf("%q, reset %v; want %q, %v", got, d.of(mirror.TypeEvents)[0].Reset, c.want, c.reset)
			}
		})
	}
}

// TestACodexConversationContinuedElsewhereSaysSo: a file that continues an
// earlier one opens with that line; and the row is a Codex notice.
func TestACodexConversationContinuedElsewhereSaysSo(t *testing.T) {
	l := newCodexLog(t, cxRoot)
	must(t, os.WriteFile(l.path, nil, 0o644))
	l.n = 0
	l.add("session_meta", `{"id":"`+cxRoot+`","thread_source":"user","history_base":{"thread_id":"`+cxRoot+`","end_byte_offset":99}}`).start("t1").user("go on")
	d, _, _ := watchCodex(t, NewCodexSource(), l, mirror.Msg{})
	waitUntil(t, "the backfill", func() bool { return len(codexEvents(d)) == 2 })
	if e := codexEvents(d)[0]; e.Kind != "notice" || e.Notice != "codex" || e.Text != "This conversation was continued: its earlier messages are not shown here" {
		t.Fatalf("%+v", e)
	}
	if codexhost.Notice != "codex" {
		t.Fatal("codexhost names another notice")
	}
}

// TestACodexWindowsActivityIsItsLastMessage: idle, the time of its last
// message; working, now.
func TestACodexWindowsActivityIsItsLastMessage(t *testing.T) {
	now := time.UnixMilli(codexAt(3600))
	l := newCodexLog(t, cxRoot).start("t1").user("go")
	s := NewCodexSource()
	wire := func() mirror.Window {
		ap := ResolveCodexPane(s, "%1", 0, "", []string{l.path})
		return WireWindows([]WindowInfo{{Session: "s", ID: "@1", Pane: "%1", Command: "codex", Agent: &ap}}, nil, true, now)[0]
	}
	if w := wire(); w.Status != "busy" || w.LastMessage != codexAt(3600)/1000 {
		t.Fatalf("busy: %q active %d", w.Status, w.LastMessage)
	}
	l.agent("ok").done("t1", "")
	if w := wire(); w.Status != "idle" || w.StatusSince != codexAt(5) || w.CardActivity() != codexT0/1000 {
		t.Fatalf("idle: %q since %d active %d, want the minute of its last message", w.Status, w.StatusSince, w.CardActivity())
	}
}

// codexSecretCase is a command a naive cut leaks a secret of: shown is its line
// in the view and the pending ask, leaks what must be in nothing sent.
type codexSecretCase struct{ name, cmd, shown, leaks string }

// codexSecretCases: each secret stands across, or right before, the place an
// 80-character line is cut.
func codexSecretCases() []codexSecretCase {
	token := "gh" + "p_" + strings.Repeat("a1B2", 9)
	pad := strings.Repeat("cd /srv/app && ", 3)
	return []codexSecretCase{
		{"a quoted password", pad + "mysqldump --password 'correct horse battery' app > dump", pad + "mysqldump --password «redacted» ap…", "correct"},
		{"a URL's credentials", pad + "psql postgres://admin:hunter2hunter2hunter2@db.example.test/app", pad + "psql postgres://«redacted»@db.exam…", "hunter2"},
		{"a token on the first line, after a tab", "deploy\t" + token + "\nls", "deploy «redacted»", token[:12]},
		{"a long header", pad[:30] + `curl -H "Authorization: Bearer ` + token + `" https://api.example.test`, pad[:30] + `curl -H "Authorization: «redacted»" https://api.e…`, token[:12]},
	}
}

// TestACodexSecretIsRedactedBeforeItIsCut, through the host, for every text a
// Codex window sends: the finished row (its line, input and output), the running
// row, the prompt and its index entry, the reply, an error, an MCP call's
// arguments, and the pending ask with its reason.
func TestACodexSecretIsRedactedBeforeItIsCut(t *testing.T) {
	for _, c := range codexSecretCases() {
		t.Run(c.name, func(t *testing.T) {
			l := newCodexLog(t, cxRoot).start("t0").user(strings.Repeat("Please run this for me. ", 8)+c.cmd).
				item(fmt.Sprintf(`{"type":"CommandExecution","id":"x1","command":["/bin/bash","-lc",%q],"cwd":"/w","status":"completed","exit_code":0,"aggregated_output":%q}`, c.cmd, strings.Repeat("o", 4040)+" "+c.cmd)).
				item(fmt.Sprintf(`{"type":"McpToolCall","id":"x2","server":"notes","tool":"run","arguments":{"script":%q},"status":"completed","result":{"content":[]}}`, strings.Repeat("s", 200)+" "+c.cmd)).
				agent("I ran "+c.cmd).done("t0", fmt.Sprintf(`{"message":%q}`, "failed: "+c.cmd)).
				start("t1").exec("c1", fmt.Sprintf("await tools.exec_command({cmd: %q, justification: %q})", c.cmd, "Because of "+c.cmd))
			d, _, _ := watchCodex(t, NewCodexSource(), l, mirror.Msg{})
			waitUntil(t, "the prompt index", func() bool {
				return slices.ContainsFunc(d.of(mirror.TypeEvents), func(m mirror.Msg) bool { return m.PromptIndex })
			})
			sent, err := json.Marshal(d.of(mirror.TypeEvents))
			must(t, err)
			if strings.Contains(string(sent), c.leaks) {
				i := strings.Index(string(sent), c.leaks)
				t.Errorf("the view was sent the secret: …%s…", sent[max(0, i-80):i+20])
			}
			evs := codexEvents(d)
			var kinds []string
			for _, e := range evs {
				kinds = append(kinds, e.Kind)
			}
			if !slices.Equal(kinds, []string{"prompt", "tool_call", "tool_result", "tool_call", "tool_result", "text", "error"}) {
				t.Fatalf("instrument check: %q", kinds)
			}
			if evs[1].Target != c.shown {
				t.Errorf("the finished row: %q, want %q", evs[1].Target, c.shown)
			}
			for _, m := range d.of(mirror.TypeEvents) {
				if m.RunningList && (len(m.Running) != 1 || m.Running[0].Target != c.shown) {
					t.Errorf("the running row: %+v, want %q", m.Running, c.shown)
				}
			}
			p := ResolveCodexPane(NewCodexSource(), "%1", 0, "[ ! ] Action Required | a", []string{l.path}).Pending
			if p == nil || p.Summary != "Command: "+c.shown || !strings.HasPrefix(p.Last, "Because of ") || strings.Contains(p.Last, c.leaks) {
				t.Errorf("what it waits on: %+v, want %q", p, c.shown)
			}
		})
	}
}

// TestAScriptThatNamesNoCommandShowsNoneOfItsCode: its escapes hide a token from
// the redactor.
func TestAScriptThatNamesNoCommandShowsNoneOfItsCode(t *testing.T) {
	token := "gh" + "p_" + strings.Repeat("a1B2", 9)
	l := newCodexLog(t, cxRoot).start("t1").exec("c1", `const env = "X=1\n`+token+`"; await tools.exec_command(build(env))`)
	d, _, _ := watchCodex(t, NewCodexSource(), l, mirror.Msg{})
	waitUntil(t, "the running call", func() bool {
		return slices.ContainsFunc(d.of(mirror.TypeEvents), func(m mirror.Msg) bool { return m.RunningList })
	})
	for _, m := range d.of(mirror.TypeEvents) {
		if m.RunningList && (len(m.Running) != 1 || m.Running[0].Tool != "Command" || m.Running[0].Target != "" || m.Running[0].Input != "") {
			t.Errorf("the running row: %+v", m.Running)
		}
	}
	p := ResolveCodexPane(NewCodexSource(), "%1", 0, "[ ! ] Action Required | a", []string{l.path}).Pending
	if p == nil || *p != (mirror.Pending{Summary: "Command", Tool: "Command"}) {
		t.Errorf("what it waits on: %+v", p)
	}
}
