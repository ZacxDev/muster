package codexhost

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// The records here are written by hand in the shapes of codex-cli 0.180.0's.
// Every line is one second after the one before it, from t0.

const t0 = int64(1767225600000) // 2026-01-01T00:00:00Z

// file builds a session file; its ordinals are its line numbers.
type file struct {
	b strings.Builder
	n int
}

func (f *file) add(typ, payload string) *file {
	fmt.Fprintf(&f.b, `{"timestamp":"2026-01-01T00:%02d:%02d.000Z","ordinal":%d,"type":%q,"payload":%s}`+"\n", f.n/60, f.n%60, f.n, typ, payload)
	f.n++
	return f
}

func (f *file) raw(line string) *file { f.b.WriteString(line + "\n"); f.n++; return f }

func (f *file) event(payload string) *file { return f.add("event_msg", payload) }

func (f *file) item(item string) *file {
	return f.event(`{"type":"item_completed","thread_id":"th-1","turn_id":"tu","item":` + item + `,"started_at_ms":1767225500000,"completed_at_ms":1767225501000}`)
}

func (f *file) meta() *file {
	return f.add("session_meta", `{"id":"th-1","session_id":"th-1","cwd":"/work/app","originator":"codex-tui","cli_version":"0.180.0","source":"cli","thread_source":"user","base_instructions":{"text":"be good"}}`)
}

func (f *file) start(turn string) *file {
	f.event(`{"type":"task_started","turn_id":"` + turn + `","started_at":1767225600,"model_context_window":200000}`)
	return f.add("turn_context", `{"turn_id":"`+turn+`","cwd":"/work/app","model":"model-x","effort":"high"}`)
}

func (f *file) done(turn string) *file {
	return f.event(`{"type":"task_complete","turn_id":"` + turn + `","last_agent_message":"ok","started_at":1767225600,"completed_at":1767225601}`)
}

func (f *file) user(text string) *file {
	return f.item(fmt.Sprintf(`{"type":"UserMessage","id":"um","client_id":"c","content":[{"type":"text","text":%q,"text_elements":[]}]}`, text))
}

func (f *file) agent(text string) *file {
	return f.item(fmt.Sprintf(`{"type":"AgentMessage","id":"msg_1","phase":"commentary","content":[{"type":"Text","text":%q}]}`, text))
}

func (f *file) exec(id, script string) *file {
	return f.add("response_item", fmt.Sprintf(`{"type":"custom_tool_call","id":"ctc","status":"completed","call_id":%q,"name":"exec","input":%q}`, id, script))
}

func (f *file) call(id, name, args string) *file {
	return f.add("response_item", fmt.Sprintf(`{"type":"function_call","id":"fc","status":"completed","call_id":%q,"name":%q,"arguments":%q}`, id, name, args))
}

func (f *file) output(kind, id, text string) *file {
	return f.add("response_item", fmt.Sprintf(`{"type":"%s_output","call_id":%q,"output":[{"type":"input_text","text":%q}]}`, kind, id, text))
}

func (f *file) command(id, cmd, status string, exit int, out string) *file {
	return f.item(fmt.Sprintf(`{"type":"CommandExecution","id":%q,"command":["/bin/zsh","-lc",%q],"cwd":"/work/app","status":%q,"exit_code":%d,"aggregated_output":%q}`, id, cmd, status, exit, out))
}

func (f *file) tokens(input, total int, limits string) *file {
	return f.event(fmt.Sprintf(`{"type":"token_count","info":{"last_token_usage":{"input_tokens":%d,"cached_input_tokens":5,"output_tokens":7,"total_tokens":%d},"total_token_usage":{"input_tokens":50,"output_tokens":9,"total_tokens":59},"model_context_window":180000},"rate_limits":%s}`, input, total, limits))
}

func (f *file) reader() (*strings.Reader, int64) {
	return strings.NewReader(f.b.String()), int64(f.b.Len())
}

// short names an event by what a reader of the view would see.
func short(evs []cctranscript.Event) []string {
	var out []string
	for _, e := range evs {
		switch e.Kind {
		case cctranscript.KindToolCall:
			out = append(out, "call "+e.Tool+" "+e.Target)
		case cctranscript.KindToolResult:
			out = append(out, fmt.Sprintf("result ok=%v %s", e.OK, e.Output))
		default:
			out = append(out, e.Kind+" "+e.Text)
		}
	}
	return out
}

func backfill(t *testing.T, f *file) (*Follower, []cctranscript.Event) {
	t.Helper()
	r, size := f.reader()
	meta, err := ReadMeta(r, size)
	if err != nil {
		t.Fatal(err)
	}
	w := NewFollower(meta, nil)
	lines, next, err := w.Backfill(r, size, 1<<20, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if next != size {
		t.Fatalf("next = %d, want the file's end %d", next, size)
	}
	return w, cctranscript.Flatten(lines)
}

func want(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
}

func subagentFile() *file {
	f := &file{}
	f.add("session_meta", `{"id":"child","session_id":"th-1","parent_thread_id":"th-1","forked_from_id":"th-1","cwd":"/work/app","cli_version":"0.180.0","thread_source":"subagent","agent_nickname":"Ada","agent_path":"/root/check","subagent_history_start_ordinal":6,"source":{"subagent":{"thread_spawn":{"parent_thread_id":"th-1","depth":1}}}}`)
	f.meta()
	f.start("parent-turn").call("call_p", "spawn_agent", `{"task_name":"check","message":"x"}`)
	return f.event(`{"type":"turn_aborted","turn_id":"parent-turn","reason":"interrupted"}`)
}

func TestMeta(t *testing.T) {
	r, size := new(file).meta().reader()
	m, err := ReadMeta(r, size)
	want(t, err, nil)
	want(t, m, Meta{ThreadID: "th-1", At: 1767225600000, Cwd: "/work/app", CLIVersion: "0.180.0", Originator: "codex-tui", Root: true})

	r, size = subagentFile().reader()
	m, err = ReadMeta(r, size)
	want(t, err, nil)
	want(t, m, Meta{ThreadID: "child", At: 1767225600000, Cwd: "/work/app", CLIVersion: "0.180.0", Subagent: true, ParentID: "th-1", AgentName: "Ada", AgentPath: "/root/check", HistoryStart: 6})
}

func TestMetaOfALongUnfinishedOrForeignFirstLine(t *testing.T) {
	long := `{"type":"session_meta","payload":{"base_instructions":{"text":"` + strings.Repeat("x", 300<<10) + `"},"id":"th-9","thread_source":"user"}}`
	m, err := ReadMeta(strings.NewReader(long+"\n{}\n"), int64(len(long)+4))
	want(t, err, nil)
	want(t, m, Meta{ThreadID: "th-9", Root: true})
	if _, err = ReadMeta(strings.NewReader(long), int64(len(long))); !errors.Is(err, ErrIncomplete) {
		t.Errorf("unfinished: %v", err)
	}
	if _, err = ReadMeta(strings.NewReader("{\"type\":\"user\"}\n"), 16); !errors.Is(err, ErrNotSession) {
		t.Errorf("foreign: %v", err)
	}
}

// A subagent's file begins with its parent's records: none are its own.
func TestASubagentsInheritedRecordsAreNotItsOwn(t *testing.T) {
	f := subagentFile()
	w, evs := backfill(t, f)
	want(t, short(evs), []string(nil))
	want(t, w.State().Busy, false)
	want(t, len(w.State().Turns), 0)
	want(t, len(w.Running()), 0)

	f.start("own").agent("looking")
	w, evs = backfill(t, f)
	want(t, short(evs), []string{"text looking"})
	want(t, w.State().Busy, true)
	want(t, len(w.State().Turns), 1)

	// Read from the start, forwards, it is the same.
	r, size := f.reader()
	m, _ := ReadMeta(r, size)
	w = NewFollower(m, nil)
	lines, _, err := w.ReadLines(r, 0, size, 1<<20)
	want(t, err, nil)
	want(t, short(cctranscript.Flatten(lines)), []string{"text looking"})
	want(t, len(w.State().Turns), 1)
}

func TestMessagesAreDrawnOnceAndInjectedOnesNever(t *testing.T) {
	f := new(file).meta().start("t1")
	f.add("response_item", `{"type":"message","role":"developer","content":[{"type":"input_text","text":"item_completed UserMessage rules"}]}`)
	f.add("response_item", `{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>x</environment_context>"}]}`)
	f.add("response_item", `{"type":"message","role":"user","content":[{"type":"input_text","text":"fix it"}]}`)
	f.user("fix it") // line 6
	f.item(`{"type":"Reasoning","id":"rs","summary_text":["secret thought"],"raw_content":[]}`)
	f.agent("on it")
	f.add("response_item", `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"on it"}]}`)
	w, evs := backfill(t, f)
	want(t, short(evs), []string{"prompt fix it", "text on it"})
	want(t, evs[0].PromptAt, t0+6000)
	want(t, evs[0].Cwd, "/work/app")
	want(t, evs[1].TextAt, t0+8000)
	end := int64(strings.Index(f.b.String(), `{"timestamp":"2026-01-01T00:00:07`))
	want(t, evs[0].Line, end)

	r, size := f.reader()
	refs, err := Prompts(r, size, Meta{}, nil)
	want(t, err, nil)
	start := int64(strings.Index(f.b.String(), `{"timestamp":"2026-01-01T00:00:06`))
	want(t, refs, []cctranscript.PromptRef{{Line: end, Start: start, Text: "fix it", At: t0 + 6000}})
	want(t, w.State().Turns[0].Prompt, "fix it")
}

func TestAnAnswerToAPostedQuestionIsShownAsTheAnswer(t *testing.T) {
	f := new(file).meta().start("t1")
	f.user("<send_user_message_question_reply>\n" + `[{"answer":"Blue","question":"Which colour?","questionItemId":"[\"th\",\"call_1\",0]"}]` + "\n</send_user_message_question_reply>")
	f.user("<send_user_message_question_reply> is a tag")
	_, evs := backfill(t, f)
	want(t, short(evs), []string{"prompt Blue", "prompt <send_user_message_question_reply> is a tag"})
}

func TestToolItems(t *testing.T) {
	for _, c := range []struct {
		name, item string
		want       []string
	}{
		{"command", `{"type":"CommandExecution","id":"exec-1","command":["/bin/bash","-lc","ls -l\necho"],"cwd":"/w","status":"completed","exit_code":0,"aggregated_output":"a\n"}`,
			[]string{"call exec_command ls -l", "result ok=true a\n"}},
		{"command failed", `{"type":"CommandExecution","id":"exec-1","command":["make","all"],"status":"failed","exit_code":2,"aggregated_output":"no"}`,
			[]string{"call exec_command make all", "result ok=false no"}},
		{"command, exit code alone", `{"type":"CommandExecution","id":"exec-1","command":["make"],"status":"completed","exit_code":1,"aggregated_output":""}`,
			[]string{"call exec_command make", "result ok=false "}},
		{"command declined", `{"type":"CommandExecution","id":"exec-1","command":["rm"],"status":"declined"}`,
			[]string{"call exec_command rm", "result ok=false "}},
		{"patch", `{"type":"FileChange","id":"exec-2","status":"completed","stdout":"Success","stderr":"","changes":{"/w/b.go":{"type":"update","unified_diff":"@@ -1 +1 @@","move_path":null},"/w/a.go":{"type":"add","content":"package a"}}}`,
			[]string{"call apply_patch 2 files: /w/a.go", "result ok=true Success"}},
		{"patch failed", `{"type":"FileChange","id":"exec-2","status":"failed","stdout":"","stderr":"no match","changes":{"/w/b.go":{"type":"update","unified_diff":"@@"}}}`,
			[]string{"call apply_patch /w/b.go", "result ok=false no match"}},
		{"mcp", `{"type":"McpToolCall","id":"exec-3","server":"notes","tool":"find","arguments":{"query":"tea"},"status":"completed","result":{"content":[{"type":"text","text":"found"},{"type":"resource_link","uri":"x"}]}}`,
			[]string{"call mcp__notes__find tea", "result ok=true found"}},
		{"mcp error", `{"type":"McpToolCall","id":"exec-3","server":"notes","tool":"find","arguments":{},"status":"failed","error":{"message":"refused"}}`,
			[]string{"call mcp__notes__find ", "result ok=false refused"}},
		{"mcp isError", `{"type":"McpToolCall","id":"exec-3","server":"notes","tool":"find","arguments":{},"status":"completed","result":{"isError":true,"content":[{"type":"text","text":"bad"}]}}`,
			[]string{"call mcp__notes__find ", "result ok=false bad"}},
		{"image", `{"type":"ImageView","id":"exec-4","path":"/w/x.png"}`,
			[]string{"call view_image /w/x.png", "result ok=true "}},
		{"subagent started", `{"type":"SubAgentActivity","id":"call_5","kind":"started","agent_thread_id":"child","agent_path":"/root/check"}`,
			[]string{"call spawn_agent /root/check", "result ok=true "}},
		{"subagent completed", `{"type":"SubAgentActivity","id":"subagent-completed-1","kind":"completed","agent_thread_id":"child","agent_path":"/root/check"}`,
			[]string{"notice subagent /root/check completed"}},
		{"compaction", `{"type":"ContextCompaction","id":"x"}`, []string{"notice context compacted"}},
		{"search", `{"type":"Extension","id":"exec-6","kind":"web.search","query":"go slices","action":{"type":"search","query":"go slices","queries":null},"results":[{"title":"Slices","url":"https://example.com"}]}`,
			[]string{"call web_search go slices", "result ok=true Slices\nhttps://example.com\n"}},
		{"sleep", `{"type":"Extension","id":"call_7","kind":"clock.sleep","durationMs":1500}`,
			[]string{"call sleep 1.5s", "result ok=true "}},
		{"picture", `{"type":"Extension","id":"exec-8","kind":"image_gen.generation","status":"completed","failure":null,"revisedPrompt":"a cat","result":"QUJD","savedPath":"/w/cat.png"}`,
			[]string{"call image_generation a cat", "result ok=true /w/cat.png"}},
		{"unknown extension", `{"type":"Extension","id":"exec-9","kind":"new.thing","secret":"s"}`,
			[]string{"call new.thing ", "result ok=true "}},
		{"unknown item", `{"type":"HologramView","id":"exec-9","path":"/w"}`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, evs := backfill(t, new(file).meta().item(c.item))
			want(t, short(evs), c.want)
		})
	}
}

func TestToolFields(t *testing.T) {
	big := strings.Repeat("y", 10000)
	_, evs := backfill(t, new(file).meta().command("exec-1", "ls", "completed", 0, big).
		item(`{"type":"SubAgentActivity","id":"call_5","kind":"started","agent_thread_id":"child","agent_path":"/root/check"}`))
	want(t, evs[0].ToolID, "exec-1")
	want(t, evs[0].Input, `{"command":"ls","cwd":"/work/app"}`)
	want(t, evs[0].Bytes, 34)
	want(t, evs[0].CallAt, int64(1767225500000))
	want(t, evs[1].ToolID, "exec-1")
	want(t, evs[1].At, int64(1767225501000))
	want(t, evs[1].Bytes, 10000)
	want(t, len(evs[1].Output), 4096)
	want(t, evs[3].Agent, "child")
	want(t, evs[3].Async, true)
}

func TestUnknownAndMalformedLinesAreSkipped(t *testing.T) {
	f := new(file).meta().start("t1").user("one")
	f.add("hologram", `{"type":"task_complete","turn_id":"t1"}`)
	f.event(`{"type":"brand_new","note":"\"item_completed\"","list":["item_completed"]}`)
	f.raw(`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMe`)
	f.raw(`"item_completed"`).raw(``).raw(`{"type":"event_msg","payload":"item_completed"}`)
	// A field of another type loses itself, not the item.
	f.item(`{"type":"CommandExecution","id":"exec-1","command":["ls"],"cwd":7,"status":"completed","exit_code":0,"aggregated_output":"a"}`)
	f.agent("two")
	w, evs := backfill(t, f)
	want(t, short(evs), []string{"prompt one", "call exec_command ls", "result ok=true a", "text two"})
	want(t, w.State().Busy, true)
}

func TestALastLineStillBeingWrittenIsLeft(t *testing.T) {
	f := new(file).meta().start("t1").user("one")
	whole := int64(f.b.Len())
	f.agent("two")
	text := f.b.String()
	for _, cut := range []int64{whole + 1, whole + 60, int64(len(text)) - 1} {
		r := strings.NewReader(text[:cut])
		w := NewFollower(Meta{}, nil)
		lines, next, err := w.Backfill(r, cut, 1<<20, 100)
		want(t, err, nil)
		want(t, next, whole)
		want(t, short(cctranscript.Flatten(lines)), []string{"prompt one"})
		lines, next, err = w.ReadLines(r, next, cut, 1<<20)
		want(t, err, nil)
		want(t, next, whole)
		want(t, len(lines), 0)
		// Finished, it is read once.
		lines, next, _ = w.ReadLines(strings.NewReader(text), next, int64(len(text)), 1<<20)
		want(t, next, int64(len(text)))
		want(t, short(cctranscript.Flatten(lines)), []string{"text two"})
	}
}

func TestSmallReadsGiveTheSameEventsAsOne(t *testing.T) {
	f := new(file).meta().start("t1").user("one").command("exec-1", "ls", "completed", 0, strings.Repeat("z", 3000)).agent("two").done("t1")
	r, size := f.reader()
	w := NewFollower(Meta{}, nil)
	var evs []cctranscript.Event
	for off := int64(0); off < size; {
		lines, next, err := w.ReadLines(r, off, size, 700) // shorter than one line
		if err != nil || next <= off {
			t.Fatalf("at %d: next %d, %v", off, next, err)
		}
		evs, off = append(evs, cctranscript.Flatten(lines)...), next
	}
	b, all := backfill(t, f)
	want(t, evs, all)
	want(t, len(evs), 4)
	want(t, w.State(), b.State())
}

func TestBackfillIsBounded(t *testing.T) {
	f := new(file).meta().start("t1")
	for i := range 50 {
		f.agent(fmt.Sprint("m", i))
	}
	r, size := f.reader()
	w := NewFollower(Meta{}, nil)
	lines, _, err := w.Backfill(r, size, 1<<20, 3)
	want(t, err, nil)
	want(t, short(cctranscript.Flatten(lines)), []string{"text m47", "text m48", "text m49"})
	// The turn began before the window, and is still known.
	lines, _, err = w.Backfill(r, size, 700, 100)
	want(t, err, nil)
	want(t, short(cctranscript.Flatten(lines)), []string{"text m48", "text m49"})
	want(t, w.State().Busy, true)
	want(t, w.State().Since, t0+1000)
	want(t, w.State().Model, "model-x")
}

// countingReader counts the bytes read from it.
type countingReader struct {
	*strings.Reader
	n int64
}

func (c *countingReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.Reader.ReadAt(p, off)
	c.n += int64(n)
	return n, err
}

func TestBackfillReadsOnlyTheTailItNeeds(t *testing.T) {
	f := new(file).meta().start("t1").agent(strings.Repeat("old ", 2<<20)).done("t1")
	f.start("t2").user("new").tokens(100, 107, `{"primary":{"used_percent":1,"window_minutes":300,"resets_at":1767229200}}`).done("t2")
	r, size := f.reader()
	c := &countingReader{Reader: r}
	w := NewFollower(Meta{}, nil)
	if _, _, err := w.Backfill(c, size, 800, 10); err != nil {
		t.Fatal(err)
	}
	want(t, w.State().Turns[0].ID, "t2")
	if c.n > 1<<20 {
		t.Errorf("read %d of %d bytes", c.n, size)
	}
}

func TestRunningCalls(t *testing.T) {
	f := new(file).meta().start("t1")
	f.exec("call_1", "// @exec: {\"yield_time_ms\":1}\nawait tools.exec_command({cmd:'ls'})")
	f.call("call_2", "send_message", `{"target":"/root/check","message":"gAAAAsealed"}`)
	f.command("exec-1", "ls", "completed", 0, "a") // of call_1, which goes on
	w, evs := backfill(t, f)
	want(t, short(evs), []string{"call exec_command ls", "result ok=true a"})
	run := w.Running()
	want(t, short(run), []string{"call exec ls", "call send_message /root/check"})
	want(t, run[0].ToolID, "call_1")
	want(t, run[0].CallAt, t0+3000)
	want(t, run[1].Input, `{"target":"/root/check"}`)

	// An item with the call's id ends it; so does the call's answer.
	f.item(`{"type":"SubAgentActivity","id":"call_2","kind":"interacted","agent_thread_id":"child","agent_path":"/root/check"}`)
	w, evs = backfill(t, f)
	want(t, short(w.Running()), []string{"call exec ls"})
	want(t, short(evs[2:]), []string{"call send_message /root/check", "result ok=true "})
	f.output("custom_tool_call", "call_1", "Script completed\nWall time 1 seconds")
	w, _ = backfill(t, f)
	want(t, len(w.Running()), 0)
}

func TestAScriptThatAnswersStillRunningIsShownUntilItEnds(t *testing.T) {
	f := new(file).meta().start("t1").exec("call_1", "await tools.exec_command({cmd:'make'})")
	f.output("custom_tool_call", "call_1", "Script running with cell ID 7\nWall time 10 seconds")
	w, _ := backfill(t, f)
	want(t, short(w.Running()), []string{"call exec make"})
	f.call("call_2", "wait", `{"cell_id":"7"}`)
	w, _ = backfill(t, f)
	want(t, short(w.Running()), []string{"call exec make"})
	f.output("function_call", "call_2", "Script running with cell ID 7\n").call("call_3", "wait", `{"cell_id":"7"}`)
	w, _ = backfill(t, f)
	want(t, short(w.Running()), []string{"call exec make"})
	f.output("function_call", "call_3", "Script completed\n")
	w, _ = backfill(t, f)
	want(t, len(w.Running()), 0)

	// The end of the turn ends what is left.
	f.exec("call_4", "x()").done("t1")
	w, _ = backfill(t, f)
	want(t, len(w.Running()), 0)
}

const week = `{"limit_id":"codex","plan_type":"pro","primary":{"used_percent":100,"window_minutes":300,"resets_at":1767229200},"secondary":{"used_percent":40.5,"window_minutes":10080,"resets_at":1767830400},"rate_limit_reached_type":null}`

func TestState(t *testing.T) {
	f := new(file).meta()
	w, _ := backfill(t, f)
	want(t, w.State(), State{})

	f.start("t1").user("go").tokens(120, 127, week)
	f.add("token_usage_record", `{"thread_id":"th-1","thread_token_usage":{"input_tokens":900,"cached_input_tokens":300,"output_tokens":80,"reasoning_output_tokens":20,"total_tokens":980}}`)
	f.tokens(150, 157, week).agent("done")
	w, _ = backfill(t, f)
	limits := &RateLimits{At: t0 + 6000, LimitID: "codex", Plan: "pro",
		Primary:   &LimitWindow{UsedPercent: 100, Minutes: 300, ResetsAt: 1767229200000},
		Secondary: &LimitWindow{UsedPercent: 40.5, Minutes: 10080, ResetsAt: 1767830400000}}
	busy := State{Busy: true, Since: t0 + 1000, Model: "model-x", Effort: "high", Cwd: "/work/app",
		ContextTokens: 150, ContextWindow: 180000, Limits: limits,
		Total: TokenTotals{Input: 900, CachedInput: 300, Output: 80, Reasoning: 20, Total: 980},
		Turns: []Turn{{ID: "t1", StartedAt: t0 + 1000, Prompt: "go", PromptAt: t0 + 3000, Replied: true}}}
	want(t, w.State(), busy)

	// The end of another turn is not this one's.
	f.done("t0")
	w, _ = backfill(t, f)
	want(t, w.State().Busy, true)

	f.done("t1")
	w, _ = backfill(t, f)
	want(t, w.State().Busy, false)
	want(t, w.State().Since, t0+9000)
	want(t, w.State().Turns[0].Outcome, OutcomeComplete)

	f.start("t2").event(`{"type":"turn_aborted","turn_id":"t2","reason":"interrupted"}`)
	w, evs := backfill(t, f)
	want(t, w.State().Busy, false)
	want(t, w.State().Turns[len(w.State().Turns)-1].Outcome, OutcomeAborted)
	want(t, short(evs[len(evs)-1:]), []string{"notice turn interrupted"})
}

func TestContextAfterACompactionIsTheEstimate(t *testing.T) {
	w, _ := backfill(t, new(file).meta().start("t1").tokens(0, 4200, "null"))
	want(t, w.State().ContextTokens, int64(4200))
	want(t, w.State().Limits, (*RateLimits)(nil))
}

func TestAFailedTurn(t *testing.T) {
	f := new(file).meta().start("t1").user("a").agent("fine").tokens(1, 2, week).done("t1")
	hit := func(turn string) {
		f.start(turn).user("again " + turn)
		// What is reported when a limit is hit names no window.
		f.event(`{"type":"token_count","info":null,"rate_limits":{"limit_id":"premium","primary":null,"secondary":null}}`)
		f.event(`{"type":"task_complete","turn_id":"` + turn + `","last_agent_message":null,"error":{"message":"You hit your usage limit.","codex_error_info":"usage_limit_exceeded"}}`)
	}
	hit("t2")
	hit("t3")
	w, evs := backfill(t, f)
	want(t, short(evs[len(evs)-2:]), []string{"prompt again t3", "error You hit your usage limit."})
	limit := &TurnError{Code: "usage_limit_exceeded", Message: "You hit your usage limit.", Limit: true, ResetsAt: 1767229200000}
	// Every turn of the failing run, and the one before it.
	want(t, w.State().Turns, []Turn{
		{ID: "t1", StartedAt: t0 + 1000, EndedAt: t0 + 6000, Outcome: OutcomeComplete, Prompt: "a", PromptAt: t0 + 3000, Replied: true, Reply: "ok"},
		{ID: "t2", StartedAt: t0 + 7000, EndedAt: t0 + 11000, Outcome: OutcomeFailed, Error: limit, Prompt: "again t2", PromptAt: t0 + 9000},
		{ID: "t3", StartedAt: t0 + 12000, EndedAt: t0 + 16000, Outcome: OutcomeFailed, Error: limit, Prompt: "again t3", PromptAt: t0 + 14000},
	})
	want(t, w.State().Limits.LimitID, "codex")

	f.start("t4").event(`{"type":"task_complete","turn_id":"t4","error":{"message":"","codex_error_info":{"http_connection_failed":{"http_status_code":502}}}}`)
	w, _ = backfill(t, f)
	turns := w.State().Turns
	want(t, turns[len(turns)-1].Error, &TurnError{Code: "http_connection_failed", Message: "The turn failed."})
}

// The state a file may not hold is looked for only a little past the latest
// turn: a session that reports no usage limit, or no model, is not read whole.
func TestAReadingTheFileNeverHoldsIsNotLookedForToItsStart(t *testing.T) {
	long := strings.Repeat("old ", 10<<10) // 200 of them: 8 MB
	for name, latest := range map[string]func(f *file){
		"no usage limit": func(f *file) { f.start("t2").user("new").tokens(100, 107, "null").done("t2") },
		"no usage":       func(f *file) { f.start("t2").user("new").done("t2") },
		"no turn context, so no directory for the prompt either": func(f *file) {
			f.event(`{"type":"task_started","turn_id":"t2"}`).user("new").done("t2")
		},
	} {
		f := new(file).meta()
		f.event(`{"type":"task_started","turn_id":"t1"}`)
		for range 200 {
			f.agent(long)
		}
		f.done("t1")
		latest(f)
		r, size := f.reader()
		c := &countingReader{Reader: r}
		w := NewFollower(Meta{}, nil)
		if _, _, err := w.Backfill(c, size, 800, 10); err != nil {
			t.Fatal(err)
		}
		want(t, w.State().Turns[len(w.State().Turns)-1].ID, "t2")
		want(t, w.State().Busy, false)
		if c.n > 2<<20 {
			t.Errorf("%s: read %d of %d bytes", name, c.n, size)
		}
	}

	// One a little before the turn is still found.
	f := new(file).meta().start("t1").tokens(9, 9, week).done("t1").start("t2").user("new")
	w, _ := backfill(t, f)
	want(t, w.State().Limits.Plan, "pro")
}

func TestWhatAScriptRuns(t *testing.T) {
	for _, c := range []struct{ script, line, why string }{
		{`await tools.exec_command({cmd: "npm publish", justification: "It needs the network."})`, "npm publish", "It needs the network."},
		{"const r = await tools.exec_command({\"cmd\":`ls -la\nwc`, workdir:'/w'}); text(r)", "ls -la", ""},
		{`exec_command({cmd:"rm -rf /srv/data",justification:"delete data"}); exec_command({cmd:"ls"})`, "2 in one script: rm -rf /srv/data; ls", ""},
		{`exec_command({cmd:"ls"}); exec_command({cmd:"rm -rf /srv/data",justification:"delete data"})`, "2 in one script: ls; rm -rf /srv/data", ""},
		{`await Promise.all([tools.exec_command({cmd:'a'}), tools.exec_command({cmd: b}), tools.apply_patch(p)])`, "3 in one script: a; a command; apply_patch", ""},
		{`const run = tools.exec_command; await run({cmd: 'make', justification: 'why'})`, "make", "why"},
		{"tools.exec_command({cmd: `rm ${dir}`})", "", ""},
		{`tools.exec_command({cmd: 'rm ' + dir, justification: 'x'})`, "", "x"},
		{`tools.exec_command(opts({cmd: 'inner'}))`, "2 in one script: a command; inner", ""},
		{`tools.exec_command({cmd: 'say "it\'s" \u0041\x42 \u{43}'})`, `say "it's" AB C`, ""},
		{`// cmd: "no"` + "\n" + `/* {cmd: "no"} */ const re = /["'{]/; tools.exec_command({cmd: "yes"})`, "yes", ""},
		{`text("{cmd: 'no'}")`, "", ""},
		{`tools.exec_command({cmd: "unfinished`, "", ""},
		{`tools.exec_command({cmd: "a"}`, "", ""},
		{``, "", ""},
	} {
		line, why := describe(scriptSteps(c.script), cleanerOf(nil))
		if line != c.line || why != c.why {
			t.Errorf("%s\n got %q (%q)\nwant %q (%q)", c.script, line, why, c.line, c.why)
		}
	}
}

// A credential is known by the name it stands under, and a word with a space
// stays one word: neither is in the value alone.
func TestSecretsKnownByWhatIsAroundThem(t *testing.T) {
	_, evs := backfill(t, new(file).meta().
		item(`{"type":"McpToolCall","id":"x1","server":"db","tool":"open","arguments":{"password":"correct horse","n":1},"status":"completed","result":{"content":[]}}`).
		item(`{"type":"CommandExecution","id":"x2","command":["mysqldump","--password","correct horse","app"],"status":"completed","exit_code":0}`).
		item(`{"type":"SubAgentActivity","id":"x3","kind":"token=hunter2hunter2","agent_path":"/root/check"}`))
	want(t, evs[0].Input, `{"n":1,"password":"«redacted»"}`)
	want(t, evs[0].Target, "«redacted»")
	want(t, evs[2].Target, "mysqldump --password «redacted» app")
	want(t, evs[4].Text, "subagent /root/check token=«redacted»")
	want(t, evs[4].Status, "token=«redacted»")
}

func TestALongOutputIsCleanedPastItsCut(t *testing.T) {
	c := cleanerOf(nil)
	pem := "-----BEGIN " + "RSA PRIVATE KEY-----\n" + strings.Repeat("QUJD\n", 8000) + "-----END " + "RSA PRIVATE KEY-----"
	want(t, c.text("key "+pem+" end", 20), "key «redacted» end")
	// So much taken that what lay past the slack shows: the whole is cleaned.
	many := strings.Repeat(pem+"\n", 3)
	want(t, c.text(many+"password='correct horse' ok", 100), "«redacted»\n«redacted»\n«redacted»\npassword=«redacted» ok")
}
