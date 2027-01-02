package podagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// muster's agent wire as an in-pod supervisor answers it: the OpenAI-Responses
// shape muster's client parses (internal/agents.parseResponsesSSE and
// RuntimeError). ccd answers with this one writer, and drives it with
// muster's own client in its contract test.
//
// 🔴 A FAILED TURN IS ALWAYS A NON-200 WITH A JSON BODY NAMING A STABLE TYPE —
// NEVER A 200 WITH AN EMPTY REPLY. muster's client (RunToollessTurn) assembles
// the reply from the stream and returns it with a nil error; a 200 whose stream
// carries no text is, to every caller, "the agent answered nothing" — a kickoff
// recorded as delivered, a chat bubble left blank.
//
// 🔴 AND NEVER A 404. muster's client maps exactly 404 to "this runtime has no
// /v1/responses" and retries the turn on /v1/chat/completions.
//
// 🔴 response.completed IS THE LOAD-BEARING EVENT, NOT THE DELTAS. muster
// assembles the reply text ONLY from response.completed's `response.output`;
// the output_text deltas are forwarded to a live UI and are otherwise ignored.
//
// ⚠ THE STATUS IS DECIDED BEFORE THE FIRST BYTE, WHICH IS WHY NOTHING STREAMS
// DURING A TURN: a failure has to be a non-200, and an HTTP status cannot be
// changed once the body has started — so a supervisor opens the stream only
// once the turn has ended and its outcome is known.

// Failure is a typed failed turn: `{"error":{type,code,upstream_status,message}}`.
// The failure Types muster reads by name: ccd writes them (cmd/ccd
// failure.go names its own constants after these), and the officer
// auto-restart holds an instance whose last send failed with one of them
// (internal/api classifyInstanceError).
const (
	FailureAuthFailed  = "auth_failed"
	FailureRateLimited = "rate_limited"
	FailureBilling     = "billing_error"
)

// The codes of a not_submitted failure (cmd/ccd settleUnsubmitted): what
// became of the text the CLI never reported taking. muster's chat offers
// Retry for CodeInputCleared ALONE — the one where the text provably did not
// run (internal/ui TurnFailureWords).
const (
	// CodeInputCleared: the text was still unsent in the input line, and ccd
	// took it out. It did not run.
	CodeInputCleared = "input_cleared"
	// CodeUnconfirmed: ccd cannot say: the text left the input line with no
	// submit of it, or the screen could not be read. It may have run.
	CodeUnconfirmed = "unconfirmed"
	// CodeInputNotEmpty (a not_ready): the input line already held text ccd
	// did not type, so nothing was typed beside it.
	CodeInputNotEmpty = "input_not_empty"
	// CodeToolsNotConnected (a not_ready): the session's CLI had not connected
	// to muster's tools in time, so nothing was typed (cmd/ccd toolgate.go).
	CodeToolsNotConnected = "tools_not_connected"
)

type Failure struct {
	Status   int    `json:"-"`
	Type     string `json:"type"`
	Code     string `json:"code,omitempty"`            // the runtime's own error code, when there is one
	Upstream int    `json:"upstream_status,omitempty"` // the API's HTTP status, when known
	Message  string `json:"message"`
	// UsageLimit marks a rate_limited failure that is the model account's
	// usage limit (the CLI said so, or its pane shows the usage-limit menu),
	// as opposed to any other 429 — a transient request rate limit — which
	// carries the same type and, from the CLI, the same code. Absent (false)
	// on every other failure.
	UsageLimit bool `json:"usage_limit,omitempty"`
}

func (f *Failure) Error() string { return f.Type + ": " + f.Message }

// WriteFailure writes f as the response.
func WriteFailure(w http.ResponseWriter, f *Failure) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(f.Status)
	_ = json.NewEncoder(w).Encode(map[string]*Failure{"error": f})
}

type outputPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type outputItem struct {
	Type    string       `json:"type"`
	ID      string       `json:"id"`
	Role    string       `json:"role"`
	Status  string       `json:"status"`
	Content []outputPart `json:"content"`
}

type responseObject struct {
	ID     string       `json:"id"`
	Object string       `json:"object"`
	Status string       `json:"status"`
	Output []outputItem `json:"output"`
	// Usage is the turn's tokens (WriteResponseUsage), absent when unknown.
	Usage *Usage `json:"usage,omitempty"`
}

// Usage is a settled turn's token usage, in the Anthropic split muster's
// client reads (internal/agents turnusage.go): uncached input, output, cache
// read and cache creation, summed over the turn's API calls.
type Usage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	// ContextTokens is the context the turn's LAST model call was sent: its
	// input + cache read + cache creation. The fields above are the turn's
	// totals, summed over every call, so with tool calls they count the
	// conversation once per call; this is what the next call starts from.
	// nil: not reported (a runtime that predates it), and omitted on the wire.
	ContextTokens *int64 `json:"context_tokens,omitempty"`
	// ContextWindow is the context window, in tokens, the CLI that ran the
	// turn reported for its session (cmd/ccd statusline.go): what
	// ContextTokens is a share of. nil: not known, and omitted on the wire.
	ContextWindow *int64 `json:"context_window,omitempty"`
	// Model is the model id the CLI that ran the turn reported for its session
	// (cmd/ccd statusline.go: the status line's model.id) — the model a session
	// on the CLI's default actually runs on. nil: not known, and omitted on the
	// wire.
	Model *string `json:"model,omitempty"`
}

// NativeToolItem is one tool call the agent ran itself during the turn,
// streamed as a cctranscript.NativeToolItem output item so muster draws it as a
// collapsed row and never dispatches it. It never appears in
// response.completed's output.
type NativeToolItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	// Status: "completed", "failed", or "in_progress" (no result before the
	// turn ended).
	Status string `json:"status"`
	Output string `json:"output,omitempty"`
	// StartedAt and EndedAt are when the call was issued and when its result
	// came back, Unix ms, from the runtime's own transcript; 0 when it does
	// not know (opencode's messages carry no per-tool time). muster times the
	// row from them: the stream is written only at the turn's end, so its
	// arrival times say nothing about the tool.
	StartedAt int64 `json:"started_at,omitempty"`
	EndedAt   int64 `json:"ended_at,omitempty"`
}

// NewNativeToolItem is a NativeToolItem for call id with the given fields.
func NewNativeToolItem(id, name, arguments, status, output string) NativeToolItem {
	return NativeToolItem{Type: cctranscript.NativeToolItem, ID: "ntc_" + id, CallID: id,
		Name: name, Arguments: arguments, Status: status, Output: output}
}

// ReplyItem is one piece of a settled turn, in order: a text segment, or one
// tool call.
type ReplyItem struct {
	Text string
	Tool *NativeToolItem
}

func buildResponse(id string, items []ReplyItem) responseObject {
	resp := responseObject{ID: "resp_" + id, Object: "response", Status: "completed", Output: []outputItem{}}
	for _, it := range items {
		if it.Tool != nil || strings.TrimSpace(it.Text) == "" {
			continue
		}
		resp.Output = append(resp.Output, outputItem{
			Type: "message", ID: fmt.Sprintf("msg_%s_%d", id, len(resp.Output)),
			Role: "assistant", Status: "completed",
			Content: []outputPart{{Type: "output_text", Text: it.Text}},
		})
	}
	return resp
}

// WriteResponseUsage writes a settled turn. The REPLY is the text segments
// (each its own message item; muster joins items with a blank line); tool
// calls are streamed as native tool items. usage is the turn's token usage on
// response.completed's response (nil: none).
func WriteResponseUsage(w http.ResponseWriter, id string, items []ReplyItem, usage *Usage, stream bool) {
	resp := buildResponse(id, items)
	resp.Usage = usage
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	emit := func(name string, data any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
	}
	inProgress := resp
	inProgress.Status, inProgress.Output, inProgress.Usage = "in_progress", []outputItem{}, nil
	emit("response.created", map[string]any{"type": "response.created", "response": inProgress})
	// Text deltas and tool items in turn order. A text item's output_index is
	// its index in resp.Output (the completed event's); tool items take the
	// indices after those, so neither collides.
	text, tool := 0, len(resp.Output)
	for _, it := range items {
		if it.Tool != nil {
			emit("response.output_item.done", map[string]any{
				"type": "response.output_item.done", "output_index": tool, "item": *it.Tool,
			})
			tool++
			continue
		}
		if strings.TrimSpace(it.Text) == "" {
			continue
		}
		item := resp.Output[text]
		emit("response.output_text.delta", map[string]any{
			"type": "response.output_text.delta", "item_id": item.ID,
			"output_index": text, "content_index": 0, "delta": item.Content[0].Text,
		})
		text++
	}
	emit("response.completed", map[string]any{"type": "response.completed", "response": resp})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

type inputItem struct {
	Type    string          `json:"type"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// PromptFrom extracts the LAST user message's text from `input`, which may be a
// bare string or an array of items whose content is a string or an array of
// {type: input_text|text, text} parts.
func PromptFrom(raw json.RawMessage) (string, error) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var items []inputItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return "", errors.New("`input` is neither a string nor an array of items")
	}
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Role != "user" || (it.Type != "" && it.Type != "message") {
			continue
		}
		if json.Unmarshal(it.Content, &s) == nil {
			return s, nil
		}
		var parts []contentBlock
		if json.Unmarshal(it.Content, &parts) != nil {
			return "", errors.New("user message content is neither a string nor an array of parts")
		}
		var b strings.Builder
		for _, p := range parts {
			if p.Type == "input_text" || p.Type == "text" {
				b.WriteString(p.Text)
			}
		}
		return b.String(), nil
	}
	return "", errors.New("`input` carries no user message")
}
