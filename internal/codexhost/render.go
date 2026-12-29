package codexhost

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// Notice is the Event.Notice source of a notice this package writes.
const Notice = cctranscript.NoticeCodex

// The tool names of the rows drawn from items. An item does not name the tool
// the model called, so these are Codex's names for what the item records.
const (
	ToolCommand   = "exec_command"
	ToolPatch     = "apply_patch"
	ToolViewImage = "view_image"
	ToolSpawn     = "spawn_agent"
	ToolMessage   = "send_message"
	ToolSleep     = "sleep"
	ToolSearch    = "web_search"
	ToolImage     = "image_generation"
)

// maxName bounds a tool's name and a tool id, in bytes.
const maxName = 128

// item is an item_completed's item: the fields of every type read here.
type item struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Status  string `json:"status"`
	Kind    string `json:"kind"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	// CommandExecution
	Command  []string `json:"command"`
	Cwd      string   `json:"cwd"`
	ExitCode *int     `json:"exit_code"`
	Output   string   `json:"aggregated_output"`
	// FileChange
	Changes map[string]struct {
		Type     string `json:"type"`
		Diff     string `json:"unified_diff"`
		Content  string `json:"content"`
		MovePath string `json:"move_path"`
	} `json:"changes"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	// McpToolCall
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Result    json.RawMessage `json:"result"`
	Error     json.RawMessage `json:"error"`
	// ImageView
	Path string `json:"path"`
	// SubAgentActivity
	AgentThreadID string `json:"agent_thread_id"`
	AgentPath     string `json:"agent_path"`
	// Extension
	Failure json.RawMessage `json:"failure"`
	Action  struct {
		URL     string   `json:"url"`
		Pattern string   `json:"pattern"`
		Queries []string `json:"queries"`
	} `json:"action"`
	Query   string `json:"query"`
	Results []struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	} `json:"results"`
	DurationMS    int64  `json:"durationMs"`
	RevisedPrompt string `json:"revisedPrompt"`
	SavedPath     string `json:"savedPath"`
}

// itemOf is the item rec completed, and when it started and ended (Unix ms).
func itemOf(rec record) (it item, start, end int64, ok bool) {
	if rec.kind != "item_completed" {
		return item{}, 0, 0, false
	}
	var p struct {
		Item  item  `json:"item"`
		Start int64 `json:"started_at_ms"`
		End   int64 `json:"completed_at_ms"`
	}
	if !unmarshal(rec.Payload, &p) || p.Item.Type == "" {
		return item{}, 0, 0, false
	}
	if p.Start <= 0 {
		p.Start = rec.at
	}
	if p.End <= 0 {
		p.End = rec.at
	}
	return p.Item, p.Start, p.End, true
}

// events is what one record draws. It depends on that record alone, so a
// reader may start at any line; a prompt's Line and Cwd, which are not in its
// record, are the reader's to set.
//
//	UserMessage        → prompt
//	AgentMessage       → text (its questions are in the text already)
//	CommandExecution   → call and result; OK only for a completed exit 0
//	FileChange         → call and result
//	McpToolCall        → call and result, named mcp__<server>__<tool>
//	ImageView          → call and result
//	SubAgentActivity   → started, interacted: call and result; else a notice
//	ContextCompaction  → notice
//	Extension          → call and result; an unknown kind shows its name only
//	task_complete      → error, when the turn failed
//	turn_aborted       → notice
//	Reasoning, and any other → nothing
func events(rec record, clean cleaner) []cctranscript.Event {
	if rec.Type != "event_msg" {
		return nil
	}
	switch rec.kind {
	case "task_complete":
		if e := turnErrorOf(rec); e != nil {
			return []cctranscript.Event{{Kind: cctranscript.KindError, Text: clean.text(e.Message, cctranscript.MaxText)}}
		}
		return nil
	case "turn_aborted":
		return []cctranscript.Event{notice(rec.at, "turn interrupted", "")}
	}
	it, start, end, ok := itemOf(rec)
	if !ok {
		return nil
	}
	switch it.Type {
	case "UserMessage":
		text := it.promptText()
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return []cctranscript.Event{{Kind: cctranscript.KindPrompt, Text: clean.text(text, cctranscript.MaxText), PromptAt: rec.at}}
	case "AgentMessage":
		var parts []string
		for _, c := range it.Content {
			if c.Text != "" {
				parts = append(parts, c.Text)
			}
		}
		text := strings.Join(parts, "\n\n")
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return []cctranscript.Event{{Kind: cctranscript.KindText, Text: clean.text(text, cctranscript.MaxText), TextAt: rec.at}}
	case "ContextCompaction":
		return []cctranscript.Event{notice(end, "context compacted", "")}
	case "SubAgentActivity":
		if it.Kind != "started" && it.Kind != "interacted" {
			ev := notice(end, clean("subagent "+it.AgentPath+" "+it.Kind), clean(it.Kind))
			ev.Agent = it.AgentThreadID
			return []cctranscript.Event{ev}
		}
	}
	row, ok := it.row()
	if !ok || it.ID == "" {
		return nil
	}
	id := cctranscript.Cap(it.ID, maxName)
	input, target := clean.input(row.input), clean.line(row.target)
	if it.Type == "McpToolCall" {
		// The field that names what it acts on, once a credential in it is gone.
		target = cctranscript.ToolTarget(row.tool, input)
	}
	call := cctranscript.Event{Kind: cctranscript.KindToolCall, ToolID: id, Tool: clean.text(row.tool, maxName),
		Target: target, Input: cctranscript.CapInput(input), Bytes: len(row.input), CallAt: start}
	res := cctranscript.Event{Kind: cctranscript.KindToolResult, ToolID: id, OK: row.ok,
		Output: clean.text(row.output, cctranscript.MaxOutput), Bytes: len(row.output), At: end}
	if it.Type == "SubAgentActivity" {
		// Async: the agent was started or written to, not finished.
		res.Agent, res.Async = it.AgentThreadID, true
	}
	return []cctranscript.Event{call, res}
}

// toolRow is a finished tool as the view draws it, before it is cleaned and cut.
type toolRow struct {
	tool, target, input, output string
	ok                          bool
}

// row is a tool item's row, false for an item that is no tool.
func (it item) row() (toolRow, bool) {
	// "declined" and any status not known are not a success.
	done := it.Status == "" || it.Status == "completed"
	switch it.Type {
	case "CommandExecution":
		cmd := commandLine(it.Command)
		return toolRow{tool: ToolCommand, target: cmd, input: object("command", cmd, "cwd", it.Cwd), output: it.Output,
			ok: done && (it.ExitCode == nil || *it.ExitCode == 0)}, true
	case "FileChange":
		paths := make([]string, 0, len(it.Changes))
		for p := range it.Changes {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		var names, diff strings.Builder
		for _, p := range paths {
			c := it.Changes[p]
			fmt.Fprintf(&names, "%s %s\n", c.Type, p)
			if c.MovePath != "" {
				fmt.Fprintf(&names, "  moved to %s\n", c.MovePath)
			}
			fmt.Fprintf(&diff, "%s %s\n%s%s\n", c.Type, p, c.Diff, c.Content)
		}
		r := toolRow{tool: ToolPatch, input: object("files", names.String(), "diff", diff.String()), output: it.Stdout, ok: done}
		if len(paths) > 0 {
			r.target = paths[0]
		}
		if len(paths) > 1 {
			r.target = fmt.Sprintf("%d files: %s", len(paths), paths[0])
		}
		if !done && it.Stderr != "" {
			r.output = it.Stderr
		}
		return r, true
	case "McpToolCall":
		r := toolRow{tool: "mcp__" + it.Server + "__" + it.Tool, input: string(it.Arguments)}
		var res struct {
			Content json.RawMessage `json:"content"`
			IsError bool            `json:"isError"`
		}
		unmarshal(it.Result, &res)
		r.output = cctranscript.Block{Content: res.Content}.ResultText()
		r.ok = done && !res.IsError && isNull(it.Error)
		if !isNull(it.Error) {
			r.output = messageOf(it.Error)
		}
		return r, true
	case "ImageView":
		return toolRow{tool: ToolViewImage, target: it.Path, input: object("path", it.Path), ok: done}, true
	case "SubAgentActivity":
		tool := ToolMessage
		if it.Kind == "started" {
			tool = ToolSpawn
		}
		return toolRow{tool: tool, target: it.AgentPath, input: object("agent", it.AgentPath), ok: true}, true
	case "Extension":
		return it.extensionRow(done && isNull(it.Failure)), true
	}
	return toolRow{}, false
}

func (it item) extensionRow(ok bool) toolRow {
	r := toolRow{tool: it.Kind, ok: ok}
	switch it.Kind {
	case "web.search":
		r.tool = ToolSearch
		for _, s := range append([]string{it.Query}, append(it.Action.Queries, it.Action.Pattern, it.Action.URL)...) {
			if strings.TrimSpace(s) != "" {
				r.target = s
				break
			}
		}
		r.input = object("query", it.Query, "url", it.Action.URL, "pattern", it.Action.Pattern)
		var out strings.Builder
		for _, x := range it.Results {
			fmt.Fprintf(&out, "%s\n%s\n", x.Title, x.URL)
		}
		r.output = out.String()
	case "clock.sleep":
		r.tool = ToolSleep
		r.target = fmt.Sprintf("%.3gs", float64(it.DurationMS)/1000)
	case "image_gen.generation":
		// Its result is the image itself, in base64: never sent.
		r.tool, r.target, r.output = ToolImage, it.RevisedPrompt, it.SavedPath
		r.input = object("prompt", it.RevisedPrompt)
	case "":
		r.tool = "extension"
	}
	if !ok && !isNull(it.Failure) {
		r.output = messageOf(it.Failure)
	}
	return r
}

// replyTag wraps the message Codex writes when the person answers a question
// the agent posted.
const replyTag = "send_user_message_question_reply"

// promptText is what the person sent. An answer to a posted question is shown
// as the answer, not as the wrapper Codex put it in.
func (it item) promptText() string {
	var parts []string
	for _, c := range it.Content {
		switch {
		case c.Text != "":
			parts = append(parts, c.Text)
		case c.Type == "image" || c.Type == "local_image":
			parts = append(parts, "[image]")
		}
	}
	text := strings.Join(parts, "\n\n")
	body, ok := strings.CutPrefix(strings.TrimSpace(text), "<"+replyTag+">")
	if !ok {
		return text
	}
	if body, ok = strings.CutSuffix(body, "</"+replyTag+">"); !ok {
		return text
	}
	var replies []struct {
		Question string `json:"question"`
		Answer   string `json:"answer"`
	}
	if json.Unmarshal([]byte(body), &replies) != nil || len(replies) == 0 {
		return text
	}
	if len(replies) == 1 {
		return replies[0].Answer
	}
	var out []string
	for _, r := range replies {
		out = append(out, r.Question+": "+r.Answer)
	}
	return strings.Join(out, "\n")
}

// commandLine is the command a person would recognise: the script of
// `<shell> -lc <script>`, else the words, quoted where a word has a space (or
// the redactor would take a secret's first word for the whole of it).
func commandLine(argv []string) string {
	if len(argv) == 3 && (argv[1] == "-lc" || argv[1] == "-c") {
		switch filepath.Base(argv[0]) {
		case "sh", "bash", "zsh":
			return argv[2]
		}
	}
	words := make([]string, len(argv))
	for i, a := range argv {
		if words[i] = a; strings.ContainsAny(a, " \t\n'\"") {
			if words[i] = "'" + a + "'"; strings.Contains(a, "'") {
				words[i] = `"` + a + `"`
			}
		}
	}
	return strings.Join(words, " ")
}

func notice(at int64, text, status string) cctranscript.Event {
	return cctranscript.Event{Kind: cctranscript.KindNotice, Notice: Notice, Status: cctranscript.Cap(status, 64),
		Text: cctranscript.Cap(text, cctranscript.MaxTarget*4), At: at}
}

// object is a JSON object of the given name, value pairs, empty values left out.
func object(kv ...string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			m[kv[i]] = kv[i+1]
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func isNull(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null"
}

// messageOf is an error value's text: a string, or its message.
func messageOf(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var e struct {
		Message string `json:"message"`
	}
	unmarshal(raw, &e)
	return e.Message
}
