package codexhost

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// State is what a session file says about its thread now.
//
// ⚠ Busy is the FILE's word: a process that was killed leaves its last turn
// open for good, so only a caller that knows the process lives may believe it.
type State struct {
	Busy  bool
	Since int64 // when the turn started (busy) or ended (idle), Unix ms; 0 before any turn

	Model  string // of the latest turn
	Effort string
	Cwd    string

	// ContextTokens is what the model was sent for the newest response (the
	// quantity a Claude Code view counts), or Codex's estimate right after a
	// compaction. ContextWindow is the model's window. 0 = not known.
	ContextTokens int64
	ContextWindow int64

	// Total is the thread's use so far.
	Total TokenTotals
	// Limits is the account's usage as last reported; nil before any report.
	Limits *RateLimits

	// Turns are the latest turns, oldest first; the last one is the current or
	// latest. It goes back at least past every turn at the end that failed
	// with no reply (up to MaxTurns), so a run of them can be counted.
	Turns []Turn
}

// MaxTurns bounds State.Turns.
const MaxTurns = 20

// TokenTotals counts tokens. CachedInput is part of Input, and Reasoning of Output.
type TokenTotals struct {
	Input       int64 `json:"input_tokens"`
	CachedInput int64 `json:"cached_input_tokens"`
	Output      int64 `json:"output_tokens"`
	Reasoning   int64 `json:"reasoning_output_tokens"`
	Total       int64 `json:"total_tokens"`
}

// RateLimits is the account's usage at At (Unix ms).
type RateLimits struct {
	At        int64
	LimitID   string
	Plan      string
	Reached   string // which limit was hit, when Codex names one
	Primary   *LimitWindow
	Secondary *LimitWindow
}

// LimitWindow is one usage window.
type LimitWindow struct {
	UsedPercent float64
	Minutes     int64 // the window's length
	ResetsAt    int64 // Unix ms
}

// The outcomes of a turn that ended.
const (
	OutcomeComplete = "complete"
	OutcomeFailed   = "failed"  // Turn.Error says how
	OutcomeAborted  = "aborted" // the person stopped it
)

// Turn is one turn. Times are Unix ms.
type Turn struct {
	ID        string
	StartedAt int64
	EndedAt   int64  // 0 while it runs
	Outcome   string // "" while it runs
	Error     *TurnError
	// Prompt is its first message from the person, as drawn; "" for a turn
	// that had none (every turn of a subagent).
	Prompt   string
	PromptAt int64
	// Replied: some text or tool call came.
	Replied bool
	// Reply is the end of the message the turn ended with (maxReplyEnd), as its
	// last record repeats it; "" for a turn that ended with none.
	Reply string
}

// maxReplyEnd bounds Turn.Reply: a few lines, which is what is read of it.
const maxReplyEnd = 2 << 10

// TurnError is why a turn failed.
type TurnError struct {
	Code    string // Codex's own ("usage_limit_exceeded", "other", …), "" for none
	Message string
	// Limit: the account's usage limit was hit. ResetsAt is then when the full
	// window resets, Unix ms: 0 when no reported window was full, as when
	// Codex names the time only in Message.
	Limit    bool
	ResetsAt int64
}

// turnErrorOf is the error a task_complete carries, nil for none.
func turnErrorOf(rec record) *TurnError {
	var p struct {
		Error json.RawMessage `json:"error"`
	}
	if unmarshal(rec.Payload, &p); isNull(p.Error) {
		return nil
	}
	var info struct {
		Info json.RawMessage `json:"codex_error_info"`
	}
	unmarshal(p.Error, &info)
	e := &TurnError{Message: messageOf(p.Error)}
	if json.Unmarshal(info.Info, &e.Code) != nil {
		// Upstream writes a kind that has details as {"<kind>": {…}}.
		var m map[string]json.RawMessage
		if json.Unmarshal(info.Info, &m) == nil && len(m) == 1 {
			for k := range m {
				e.Code = k
			}
		}
	}
	if strings.TrimSpace(e.Message) == "" {
		e.Message = "The turn failed."
	}
	e.Limit = e.Code == "usage_limit_exceeded"
	return e
}

// fold is a State being read, and the calls still running.
type fold struct {
	State
	calls []openCall
	// asked is the questions the latest turn posted that nothing answered.
	asked []Question
}

// openCall is a call with no result yet.
type openCall struct {
	ev  cctranscript.Event
	why string // the reason given for it, "" for none
	// cell is set once an exec has answered "still running": the script goes
	// on under this name, and wait is the call now waiting for it.
	cell, wait string
	// commands and plain are what plainCall reads of it.
	commands []string
	plain    bool
}

// maxCalls bounds the running calls kept.
const maxCalls = 64

// change is one record's effect on a fold, holding only what it needs of it.
type change struct {
	kind  string
	apply func(*fold)
}

// The kinds of change the backward read looks for (follow.go).
const (
	changeStart   = "start"
	changeContext = "context"
	changeUsage   = "usage"
	changeLimits  = "limits"
	changeTotal   = "total"
	changeOther   = "other"
)

// changesOf is what rec does to the state. evs is events(rec).
func changesOf(rec record, evs []cctranscript.Event, clean cleaner) []change {
	one := func(kind string, f func(*fold)) []change { return []change{{kind, f}} }
	switch {
	case rec.Type == "turn_context":
		var p struct {
			Model  string `json:"model"`
			Effort string `json:"effort"`
			Cwd    string `json:"cwd"`
		}
		unmarshal(rec.Payload, &p)
		return one(changeContext, func(f *fold) { f.Model, f.Effort, f.Cwd = p.Model, p.Effort, p.Cwd })
	case rec.Type == "token_usage_record":
		var p struct {
			Thread TokenTotals `json:"thread_token_usage"`
		}
		unmarshal(rec.Payload, &p)
		return one(changeTotal, func(f *fold) { f.Total = p.Thread })
	case rec.Type == "event_msg" && rec.kind == "token_count":
		return tokenCount(rec)
	case rec.Type == "event_msg" && (rec.kind == "task_started" || rec.kind == "task_complete" || rec.kind == "turn_aborted"):
		return lifecycle(rec, clean)
	case rec.Type == "response_item":
		return callChange(rec, clean)
	}
	it, _, _, ok := itemOf(rec)
	if !ok || len(evs) == 0 {
		return nil
	}
	ev, id := evs[0], it.ID
	posted, replies := it.posted(rec.at), it.replies()
	return one(changeOther, func(f *fold) {
		// Some items carry their call's own id: that call is now drawn.
		f.calls = slices.DeleteFunc(f.calls, func(c openCall) bool { return c.ev.ToolID == id })
		f.asked = append(f.asked, posted...)
		f.asked = slices.DeleteFunc(f.asked, func(q Question) bool { return slices.ContainsFunc(replies, q.answeredBy) })
		if len(f.Turns) == 0 || !f.Busy {
			return
		}
		t := &f.Turns[len(f.Turns)-1]
		switch ev.Kind {
		case cctranscript.KindPrompt:
			if t.PromptAt == 0 && t.Prompt == "" {
				t.Prompt, t.PromptAt = ev.Text, ev.PromptAt
			}
		case cctranscript.KindText, cctranscript.KindToolCall:
			t.Replied = true
		}
	})
}

func tokenCount(rec record) []change {
	type window struct {
		Used     float64 `json:"used_percent"`
		Minutes  int64   `json:"window_minutes"`
		ResetsAt int64   `json:"resets_at"`
	}
	var p struct {
		Info *struct {
			Last   TokenTotals `json:"last_token_usage"`
			Total  TokenTotals `json:"total_token_usage"`
			Window int64       `json:"model_context_window"`
		} `json:"info"`
		Limits *struct {
			ID        string  `json:"limit_id"`
			Plan      string  `json:"plan_type"`
			Reached   string  `json:"rate_limit_reached_type"`
			Primary   *window `json:"primary"`
			Secondary *window `json:"secondary"`
		} `json:"rate_limits"`
	}
	unmarshal(rec.Payload, &p)
	var out []change
	if in := p.Info; in != nil {
		out = append(out, change{changeUsage, func(f *fold) {
			// Right after a compaction only the total is written.
			if f.ContextTokens = in.Last.Input; f.ContextTokens == 0 {
				f.ContextTokens = in.Last.Total
			}
			f.ContextWindow = in.Window
			// token_usage_record counts the whole thread; this count starts
			// again in a continued one, so it only fills in for it.
			if in.Total.Total > f.Total.Total {
				f.Total = in.Total
			}
		}})
	}
	if l := p.Limits; l != nil {
		win := func(w *window) *LimitWindow {
			if w == nil {
				return nil
			}
			return &LimitWindow{UsedPercent: w.Used, Minutes: w.Minutes, ResetsAt: w.ResetsAt * 1000}
		}
		rl := &RateLimits{At: rec.at, LimitID: l.ID, Plan: l.Plan, Reached: l.Reached, Primary: win(l.Primary), Secondary: win(l.Secondary)}
		kind := changeLimits
		empty := rl.Primary == nil && rl.Secondary == nil
		if empty {
			kind = changeOther
		}
		out = append(out, change{kind, func(f *fold) {
			// A report with no windows (seen when a limit is hit) says nothing
			// about the ones known.
			if !empty || f.Limits == nil {
				f.Limits = rl
			}
		}})
	}
	return out
}

func lifecycle(rec record, clean cleaner) []change {
	var p struct {
		Reply     string `json:"last_agent_message"`
		ID        string `json:"turn_id"`
		StartedAt int64  `json:"started_at"` // Unix seconds
		Window    int64  `json:"model_context_window"`
	}
	unmarshal(rec.Payload, &p)
	at := rec.at
	if rec.kind == "task_started" {
		return []change{{changeStart, func(f *fold) {
			f.calls, f.asked = nil, nil
			f.Busy, f.Since = true, at
			if p.Window > 0 {
				f.ContextWindow = p.Window
			}
			f.Turns = append(f.Turns, Turn{ID: p.ID, StartedAt: at})
			if n := len(f.Turns) - MaxTurns; n > 0 {
				f.Turns = slices.Delete(f.Turns, 0, n)
			}
		}}}
	}
	outcome, turnErr := OutcomeComplete, (*TurnError)(nil)
	if rec.kind == "turn_aborted" {
		outcome = OutcomeAborted
	} else if turnErr = turnErrorOf(rec); turnErr != nil {
		outcome = OutcomeFailed
	}
	reply := clean.end(p.Reply, maxReplyEnd)
	return []change{{changeOther, func(f *fold) {
		n := len(f.Turns)
		if f.Busy && p.ID != "" && f.Turns[n-1].ID != "" && f.Turns[n-1].ID != p.ID {
			return // the end of an earlier turn, not of the running one
		}
		if !f.Busy {
			f.Turns = append(f.Turns, Turn{ID: p.ID, StartedAt: p.StartedAt * 1000})
			if len(f.Turns) > MaxTurns {
				f.Turns = slices.Delete(f.Turns, 0, 1)
			}
			n = len(f.Turns)
		}
		f.calls = nil
		f.Busy, f.Since = false, at
		t := &f.Turns[n-1]
		t.EndedAt, t.Outcome, t.Reply = at, outcome, reply
		if turnErr != nil {
			e := *turnErr
			if e.Limit && f.Limits != nil {
				e.ResetsAt = f.Limits.fullUntil(at)
			}
			t.Error = &e
		}
	}}}
}

// fullUntil is when the last of the windows full at now resets, 0 for none.
func (l *RateLimits) fullUntil(now int64) int64 {
	var at int64
	for _, w := range []*LimitWindow{l.Primary, l.Secondary} {
		if w != nil && w.UsedPercent >= 100 && w.ResetsAt > now {
			at = max(at, w.ResetsAt)
		}
	}
	return at
}

// stillRunning is how an exec or wait answers when its script goes on.
var stillRunning = regexp.MustCompile(`^Script running with cell ID (\S+)`)

// callChange is a response_item's: a call issued, or answered.
//
// 🔴 A CALL IS NEVER A TRANSCRIPT EVENT. Nearly every one is a script given to
// `exec`, and nothing in the file names the items it produced: they have ids of
// their own, one script makes none or several, and scripts run side by side. So
// a call is shown only while it has no answer (Follower.Running), and what it
// did is drawn from the items.
func callChange(rec record, clean cleaner) []change {
	var p struct {
		CallID    string          `json:"call_id"`
		Name      string          `json:"name"`
		Input     string          `json:"input"`
		Arguments string          `json:"arguments"`
		Output    json.RawMessage `json:"output"`
	}
	switch rec.kind {
	case "custom_tool_call", "function_call":
		if unmarshal(rec.Payload, &p); p.CallID == "" || p.Name == "" {
			return nil
		}
		c := runningCall(p.Name, p.CallID, p.Input, p.Arguments, rec.at, clean)
		var args struct {
			Cell string `json:"cell_id"`
		}
		if p.Name == "wait" {
			unmarshal([]byte(p.Arguments), &args)
		}
		return []change{{changeOther, func(f *fold) {
			if len(f.Turns) > 0 && f.Busy {
				f.Turns[len(f.Turns)-1].Replied = true
			}
			for i := range f.calls {
				if args.Cell != "" && f.calls[i].cell == args.Cell {
					f.calls[i].wait = c.ev.ToolID // the script's row stands for it
					return
				}
			}
			if f.calls = append(f.calls, c); len(f.calls) > maxCalls {
				f.calls = slices.Delete(f.calls, 0, 1)
			}
		}}}
	case "custom_tool_call_output", "function_call_output":
		if unmarshal(rec.Payload, &p); p.CallID == "" {
			return nil
		}
		id, cell := p.CallID, ""
		if m := stillRunning.FindStringSubmatch(outputText(p.Output)); m != nil {
			cell = m[1]
		}
		return []change{{changeOther, func(f *fold) {
			for i := range f.calls {
				c := &f.calls[i]
				if c.ev.ToolID != id && c.wait != id {
					continue
				}
				if cell != "" && c.ev.Tool == "exec" {
					c.cell, c.wait = cell, ""
				} else {
					f.calls = slices.Delete(f.calls, i, i+1)
				}
				return
			}
		}}}
	}
	return nil
}

// runningCall is a call that has not been answered. A script is shown as the
// commands it runs (script.go) and by nothing else of it: what is in it beside
// them is code, whose escapes hide a secret from the redactor.
func runningCall(name, id, script, args string, at int64, clean cleaner) openCall {
	c := openCall{ev: cctranscript.Event{Kind: cctranscript.KindToolCall, ToolID: cctranscript.Cap(id, maxName), Tool: clean.text(name, maxName), CallAt: at}}
	c.commands, c.plain = plainCall(name, script, args)
	if script != "" {
		c.ev.Target, c.why = describe(scriptSteps(script), clean)
		c.ev.Bytes = len(script)
		return c
	}
	in := args
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(args), &m) == nil {
		var why string
		if json.Unmarshal(m["justification"], &why) == nil {
			c.why = clean(why)
		}
		switch name {
		case "spawn_agent", "send_message", "followup_task":
			delete(m, "message") // encrypted
			b, _ := json.Marshal(m)
			in = string(b)
		}
	}
	cleaned := clean.input(in)
	c.ev.Target = cctranscript.ToolTarget(name, cleaned)
	c.ev.Input, c.ev.Bytes = cctranscript.CapInput(cleaned), len(in)
	return c
}

// outputText is the beginning of a call's answer: a string, or its first text part.
func outputText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	unmarshal(raw, &parts)
	if len(parts) > 0 {
		return parts[0].Text
	}
	return ""
}
