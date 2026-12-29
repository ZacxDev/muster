package cctranscript

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/askq"
)

// The Event kinds: what the rendered view draws. There is no "thinking" kind,
// by design (see the package doc).
const (
	KindPrompt     = "prompt"
	KindText       = "text"
	KindToolCall   = "tool_call"
	KindToolResult = "tool_result"
	// KindError is an API failure the CLI recorded in place of a reply (rate
	// limit, auth failure); Text is the CLI's own message.
	KindError = "error"
	// KindNotice is a user record the harness wrote, not the human (a
	// background task finishing, a local command's output):
	// notice.go. Notice names its source, Status a task's status, Text its
	// one-line summary and Output the detail shown when the row is expanded.
	KindNotice = "notice"
	// KindInjected marks a record the CLI wrote to inject context into the next
	// request — an attachment record (a message typed while a tool ran,
	// diagnostics, an edited file, a skill listing, a hook's added context…).
	// Text is the attachment's type; it draws nothing. It exists so the
	// tool-context ledger (toolctx.go) knows the growth before the next turn
	// may not be the tool calls' alone — unless its type is one of the small
	// reminders negligibleInjected names. Only ReadLines (the mirrored view's
	// reader) emits it; Events, which every other reader uses, does not.
	KindInjected = "injected"
)

// The size caps. An Event never carries a field past these, so a batch of
// events is bounded by its count, whatever the transcript holds: a 30 MiB tool
// result costs MaxOutput bytes on the wire, not 30 MiB.
const (
	// MaxText bounds a prompt, a reply segment or an error message.
	MaxText = 32 << 10
	// MaxInput bounds a tool call's input JSON (shown when the row is expanded).
	MaxInput = 2 << 10
	// MaxCwd bounds a prompt's working directory (Event.Cwd): a longer one is
	// dropped, never cut — a cut path names another directory.
	MaxCwd = 512
	// MaxOutput bounds a tool result's output (shown when the row is expanded).
	MaxOutput = 4 << 10
)

// NativeToolItem is the Responses-stream output item type ccd uses to carry a
// tool call the CLI RAN ITSELF (Bash, Read, Edit…) to muster, which draws it as a
// collapsed row (internal/agents.handleResponsesEvent).
//
// 🔴 muster DISPATCHES every function_call in a COMPLETED response as one of
// ITS tools and feeds the output back; a call the CLI already ran must never be
// run again. Two things keep it from that, and the first is the one that
// holds: ccd streams these items as output_item.done events and NEVER puts them
// in response.completed's output, which is the only place muster reads calls to
// dispatch from (mutation-checked: adding them there makes muster dispatch
// them). The distinct type name is the second, so a future reader of the
// completed output could not mistake one for a call either.
const NativeToolItem = "native_tool_call"

// Event is one thing the rendered view draws, in transcript order.
//
// A tool call and its result are TWO events linked by ToolID, because they are
// two records written at different times — a call is on screen (status
// running) for as long as the tool runs, and its result can arrive many
// records later (Claude Code issues parallel calls before any result).
type Event struct {
	Kind string `json:"kind"`
	// Text is a prompt's, a reply segment's or an error's text.
	Text string `json:"text,omitempty"`
	// ToolID links a tool_call to its tool_result.
	ToolID string `json:"toolId,omitempty"`
	// Tool is the tool's name (tool_call only: a result record does not name it).
	Tool string `json:"tool,omitempty"`
	// Target is the call's one-line summary: the file, the command, the pattern.
	Target string `json:"target,omitempty"`
	// Input is the call's input JSON, capped at MaxInput.
	Input string `json:"input,omitempty"`
	// OK is a result's status (is_error false).
	OK bool `json:"ok,omitempty"`
	// Output is a result's text, capped at MaxOutput (and a notice's detail).
	Output string `json:"output,omitempty"`
	// Bytes is the UNCAPPED size of a tool_call's input or a tool_result's
	// text: what a context estimate (toolctx.go) is sized by when there is no
	// usage to measure with. 0 from a host that predates it.
	Bytes int `json:"bytes,omitempty"`
	// Notice is a notice's source (NoticeTask, NoticeCommandOutput); Status a
	// task notice's status as the harness wrote it ("completed", "failed",
	// "killed"…), "" when it gave none.
	Notice string `json:"notice,omitempty"`
	Status string `json:"status,omitempty"`
	// Line names a PROMPT by where it is in its transcript: the byte offset
	// just past its record's line (Line.End). ReadLines sets it — Events, being
	// stateless, cannot — and Prompts names the same prompt by the same number,
	// which is how the message index finds a prompt's bubble. 0 = not known.
	Line int64 `json:"line,omitempty"`
	// Cwd is a PROMPT's working directory, as its record said ("" on every
	// other event, for one over MaxCwd, and from a host that predates it).
	// muster stores the newest with the session's focus, to decide whether
	// the fleet report may describe the session (internal/focus/cwd.go); it
	// is never rendered. Prompts only, so the stream grows by one path per
	// human turn, not per record.
	Cwd string `json:"cwd,omitempty"`

	// PromptAt is a PROMPT's own timestamp (its record's, Unix ms), 0 when the
	// record has none. It is what lets muster tell how recent a message the
	// person typed is (the chief nudge sweep only accepts the owner's last six
	// hours of instructions: internal/api chief_nudge.go).
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS: an older muster ignores
	// the field; an older host never sends it, and muster then has NO timed
	// prompt for that session, which the sweep reads as "no instruction it can
	// verify" (an ask, never a nudge). Set on prompts only, so an events batch
	// grows by one small number per prompt.
	PromptAt int64 `json:"promptAt,omitempty"`
	// TextAt is a reply TEXT's timestamp (its record's, Unix ms), 0 when the
	// record has none: the time label under the reply's bubble (internal/ui
	// chat_time.go; a prompt's is PromptAt). Backward-compatible both ways, as
	// PromptAt is: an older host sends none and its replies draw no time.
	TextAt int64 `json:"textAt,omitempty"`
	// Usage is the context an assistant turn used (usage.go), on the FIRST
	// event its record contributes; nil on every other event, and from a host
	// that predates it.
	Usage *Usage `json:"usage,omitempty"`
	// Ask is an AskUserQuestion call's questions (on its tool_call) or its
	// outcome — the questions and the answers given — (on its tool_result,
	// from the record's toolUseResult), each within askq's bounds; nil for any
	// other tool, for a question set past those bounds, and from a host that
	// predates it. Input cannot stand in for it: MaxInput cuts a real question
	// set's input to "…".
	Ask *Ask `json:"ask,omitempty"`

	// THE SUBAGENT SIGNALS (internal/mirrorhost's subagents.go reads them on
	// the host, where Events ran). 🔴 NEVER ON THE WIRE (json:"-"): what a
	// subagent card shows is computed on the host and sent as its own summary,
	// so the events stream is not one byte larger for them.
	//
	// At is the record's own timestamp (Unix ms; 0 when it has none), set on
	// a tool_result and on a task notice: the time a parent signal is compared
	// with the subagent's last row by.
	At int64 `json:"-"`
	// CallAt is a tool CALL's record timestamp (Unix ms; 0 when it has none):
	// when the model issued it. ccd times the call from it to its result's
	// At (cmd/ccd wire.go toolItem). Never on the wire, like At.
	CallAt int64 `json:"-"`
	// Agent and Async are a tool_result's toolUseResult, when the record
	// carries exactly one result and that result names a subagent (agentId):
	// its id, and whether the result is only the LAUNCH of a background agent
	// (isAsync, or status "async_launched") — which says nothing about the
	// agent having finished.
	Agent string `json:"-"`
	Async bool   `json:"-"`
	// TaskToolID is a task notice's <tool-use-id>: the Agent call whose agent
	// it reports on ("" when it names none).
	TaskToolID string `json:"-"`
}

// agentResult is the part of an Agent call's toolUseResult the subagent
// signals read.
type agentResult struct {
	AgentID string `json:"agentId"`
	IsAsync bool   `json:"isAsync"`
	Status  string `json:"status"`
}

// Ask is Event.Ask.
type Ask struct {
	Questions []askq.Question   `json:"questions,omitempty"`
	Answers   map[string]string `json:"answers,omitempty"`
}

// Events is what one record contributes to the rendered view, in order. It is
// STATELESS — a record's events depend on that record alone — which is what lets
// a reader start at any line boundary (a backfill window, a resume offset)
// and still produce the same events for every line after it. (A prompt's Line,
// its place in the file, is therefore set by the reader, never here.)
//
// A user record is a prompt, a harness notice (notice.go) or tool results; a
// slash command is the human's prompt, as "/name args". An assistant record is
// its text and tool calls, or one error, and its context use (usage.go) rides
// on its FIRST event, adding none.
//
// Dropped: thinking blocks, subagent (sidechain) records, injected context
// (isMeta, compaction summaries), and every record type that is not a message
// (attachments, hook summaries, mode changes, titles).
func Events(r Record) []Event { return Shortener{}.Events(r) }

// Events is the package's Events, its text shortened by c.
func (c Shortener) Events(r Record) []Event {
	if r.IsSidechain {
		return nil
	}
	switch r.Type {
	case "user":
		if text, ok := r.PromptText(); ok {
			if strings.TrimSpace(text) == "" {
				return nil
			}
			if n, ok := c.noticeOf(r, text); ok {
				return []Event{n}
			}
			// A slash command is the human's: their bubble shows what they typed.
			if cmd, ok := slashCommand(text); ok {
				text = cmd
			}
			ev := Event{Kind: KindPrompt, Text: c.Text(text, MaxText), PromptAt: r.Time()}
			if len(r.Cwd) <= MaxCwd {
				ev.Cwd = r.Cwd
			}
			return []Event{ev}
		}
		if r.IsMeta || r.IsCompactSummary {
			return nil
		}
		var out []Event
		for _, b := range r.Blocks() {
			if b.Type == "tool_result" && b.ToolUseID != "" {
				out = append(out, Event{Kind: KindToolResult, ToolID: b.ToolUseID, OK: !b.IsError, Output: c.Text(b.ResultText(), MaxOutput), Bytes: b.ResultBytes()})
			}
		}
		// The record's toolUseResult is ITS call's: believed only when the
		// record carries exactly one result.
		if len(out) == 1 && len(r.ToolUseResult) > 0 {
			if res, ok := askq.ParseResultWith(r.ToolUseResult, c.Text); ok {
				out[0].Ask = &Ask{Questions: res.Questions, Answers: res.Answers}
			}
			var ar agentResult
			if json.Unmarshal(r.ToolUseResult, &ar) == nil && ar.AgentID != "" {
				out[0].Agent = ar.AgentID
				out[0].Async = ar.IsAsync || ar.Status == "async_launched"
			}
		}
		for i := range out {
			out[i].At = r.Time()
		}
		return out
	case "assistant":
		var out []Event
		if r.IsAPIError {
			var msg []string
			for _, b := range r.Blocks() {
				if b.Type == "text" {
					msg = append(msg, b.Text)
				}
			}
			return []Event{{Kind: KindError, Text: c.Text(strings.Join(msg, ""), MaxText)}}
		}
		for _, b := range r.Blocks() {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					out = append(out, Event{Kind: KindText, Text: c.Text(b.Text, MaxText), TextAt: r.Time()})
				}
			case "tool_use":
				ev := Event{Kind: KindToolCall, ToolID: b.ID, Tool: b.Name,
					Target: c.Target(b.Name, string(b.Input)), Input: c.Input(string(b.Input)), Bytes: len(b.Input),
					CallAt: r.Time()}
				if b.Name == askq.ToolName {
					if qs, err := askq.ParseInput(b.Input); err == nil {
						ev.Ask = &Ask{Questions: qs}
					}
				}
				out = append(out, ev)
			}
			// "thinking" (and "redacted_thinking"): dropped, always.
		}
		if len(out) > 0 {
			// A thinking-only record contributes no event and so no usage; the
			// SAME message's next record (its text or tool call) carries the
			// same usage block, so nothing is lost.
			out[0].Usage = usageOf(r)
		}
		return out
	}
	return nil
}

// maxInputField bounds each field of an input too big for MaxInput.
const maxInputField = 256

// CapInput bounds a tool call's input JSON at MaxInput WHILE KEEPING IT JSON
// where it can: an oversized input (an Edit's old_string, a Write's content)
// has each string field shortened instead of the document being cut mid-token,
// so ToolTarget can still read the file path back out of what was stored. Only
// an input that is still too big after that is cut raw.
func CapInput(raw string) string {
	if len(raw) <= MaxInput {
		return raw
	}
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &m) == nil {
		for k, v := range m {
			var s string
			if json.Unmarshal(v, &s) == nil {
				if len(s) > maxInputField {
					b, _ := json.Marshal(Cap(s, maxInputField))
					m[k] = b
				}
			} else if len(v) > maxInputField {
				m[k] = json.RawMessage(`"…"`)
			}
		}
		if b, err := json.Marshal(m); err == nil && len(b) <= MaxInput {
			return string(b)
		}
	}
	return Cap(raw, MaxInput)
}

// Cap shortens s to at most n bytes, on a rune boundary, marking a cut with "…".
func Cap(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return runeCut(s, n-len(cutMark)) + cutMark
}

// cutMark ends a text that was cut.
const cutMark = "…"

// runeCut is at most the first n bytes of s, ending on a rune boundary.
func runeCut(s string, n int) string {
	if n >= len(s) {
		return s
	}
	n = max(n, 0)
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
