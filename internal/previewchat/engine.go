package previewchat

// engine.go — ONE TURN OF A PREVIEW CHAT.
//
// muster's own chats run in agent runtimes (pods) that call muster's LLM proxy;
// a preview chat has no runtime and must have no muster tools, so muster runs
// its turn itself: one model call per request, through the SAME LLM proxy
// (llmproxy.ServeMessages) every OpenRouter caller uses, so the body allowlist,
// the model pin, the key handling and redaction, the metering and the audit
// record are the proxy's, and the per-preview daily cap is a proxy Ledger
// (ledger.go), booked from the provider's own reported cost.
//
// A turn is:
//
//  1. the viewer's message (or the tool results the page answered) appended;
//  2. ONE model call on the minted key, streamed: text deltas are emitted as
//     they arrive;
//  3. the assistant's message appended. If it asked for tools, the turn ends
//     with a ToolCalls event: the chat frame hands each call to the preview
//     page (the tools are the page's), and posts the results back as the next
//     request. Nothing waits in muster between the two, so a page that never
//     answers holds nothing.
//
// The tools the model is offered are EXACTLY those the page declared on this
// request (validated: names, sizes, count); never one of muster's.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/llmproxy"
)

// Limits on what a page sends with a turn (the size cap: the documents stay
// in the page, and a turn carries their index, the instructions, the declared
// tools and the tool results only).
const (
	MaxMessageBytes      = 8 << 10
	MaxInstructionsBytes = 8 << 10
	MaxDocumentsBytes    = 48 << 10
	MaxDocuments         = 200
	MaxTools             = 16
	MaxToolSchemaBytes   = 8 << 10
	MaxToolResultBytes   = 32 << 10
	MaxToolResultsBytes  = 96 << 10
	// MaxRounds is how many model calls one question may take (its tool
	// rounds included).
	MaxRounds = 8
	// MaxHistory is how many stored messages a request sends (the newest).
	MaxHistory = 60
	// MaxOutputTokens is each call's max_tokens.
	MaxOutputTokens = 2048
)

// Store is what the engine needs of PGStore.
type Store interface {
	Messages(ctx context.Context, chatID int64) ([]Message, error)
	Append(ctx context.Context, chatID int64, role string, content []Block) error
}

// Budget is the ONE reservation ledger muster keeps for LLM spend
// (chiefusage.PGStore): a preview's reservations, settlements and day.
type Budget interface {
	ReservePreview(ctx context.Context, preview, viewer string, day time.Time, ttl time.Duration, decide func(chiefusage.PreviewSpend) float64) (int64, error)
	SettlePreview(ctx context.Context, id int64, u chiefusage.PreviewUsage) error
	Release(ctx context.Context, id int64) error
	PreviewSpendOf(ctx context.Context, preview, viewer string, day time.Time) (chiefusage.PreviewSpend, error)
}

// KeySource is the minted key (Keys).
type KeySource interface {
	Key(ctx context.Context) (string, error)
	Rotate(ctx context.Context, bad string) (string, error)
}

// Engine runs turns.
type Engine struct {
	Proxy  *llmproxy.Proxy
	Keys   KeySource
	Store  Store
	Budget Budget
	// Rates is a model's pessimistic USD per input and output token (its
	// catalogue price × a margin, floored); nil: the fallbacks.
	Rates    func(ctx context.Context, model string) (in, out float64)
	DailyUSD float64
	Now      func() time.Time
	Logger   *log.Logger
}

// Document is one entry of the page's document index.
type Document struct {
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Pages  int               `json:"pages,omitempty"`
	Kind   string            `json:"kind,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
}

// Context is what the page tells the model about itself on a turn.
type Context struct {
	Instructions string     `json:"instructions"`
	Documents    []Document `json:"documents"`
}

// Tool is one tool the page declared.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// ToolResult is the page's answer to one tool call.
type ToolResult struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Content string `json:"content"`
}

// TurnIn is one request: exactly one of Message and ToolResults.
type TurnIn struct {
	Message     string       `json:"message"`
	ToolResults []ToolResult `json:"tool_results"`
	Context     Context      `json:"context"`
	Tools       []Tool       `json:"tools"`
}

// Event is one thing a turn tells the frame.
type Event struct {
	Kind string // "user", "delta", "tool_calls", "message", "error", "done"
	// Text is the assistant's text so far (delta) or in full (message), or
	// the user's message (user).
	Text string
	// Calls are the tool calls the page must answer (tool_calls).
	Calls []Block
	// Code and Message describe an error.
	Code, Message string
}

// ServerBudgetRefusal is what a chat says when the minted key's own limit
// (MUSTER_PREVIEW_CHAT_KEY_LIMIT_USD), or the account's credit, is spent.
const ServerBudgetRefusal = "this server's preview chat budget is used up; nothing was sent"

// Error codes a turn ends with.
const (
	CodeBadRequest = "bad_request"
	CodeTooMany    = "too_many_rounds"
	CodeDailyCap   = "daily_cap"
	CodeUpstream   = "upstream"
	CodeKey        = "key"
	CodeInternal   = "internal"
	// CodeServerBudget: the minted key's limit (or the account's credit) is
	// spent; nothing more is minted.
	CodeServerBudget = "server_budget"
	// CodeRefused: the provider refused this request (moderation): the
	// turn's, not the key's.
	CodeRefused = "refused"
)

var toolNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Validate checks in's shapes and sizes; "" when it passes, else why.
func (in TurnIn) Validate() string {
	switch {
	case (in.Message == "") == (len(in.ToolResults) == 0):
		return "send a message or the tool results, not both or neither"
	case len(in.Message) > MaxMessageBytes:
		return fmt.Sprintf("the message is longer than %d bytes", MaxMessageBytes)
	case strings.TrimSpace(in.Message) == "" && in.Message != "":
		return "the message is empty"
	case !utf8.ValidString(in.Message):
		return "the message is not UTF-8"
	case len(in.Context.Instructions) > MaxInstructionsBytes:
		return fmt.Sprintf("the instructions are longer than %d bytes", MaxInstructionsBytes)
	case len(in.Context.Documents) > MaxDocuments:
		return fmt.Sprintf("more than %d documents", MaxDocuments)
	case len(in.Tools) > MaxTools:
		return fmt.Sprintf("more than %d tools", MaxTools)
	}
	if b, _ := json.Marshal(in.Context.Documents); len(b) > MaxDocumentsBytes {
		return fmt.Sprintf("the document index is larger than %d bytes: send each document's id, name and fields, never its text", MaxDocumentsBytes)
	}
	seen := map[string]bool{}
	for _, t := range in.Tools {
		if !toolNameRe.MatchString(t.Name) || seen[t.Name] {
			return "a tool name is not [a-zA-Z0-9_-]{1,64}, or is declared twice"
		}
		seen[t.Name] = true
		if len(t.Description) > 2048 || len(t.InputSchema) > MaxToolSchemaBytes {
			return "a tool's description or input_schema is too large"
		}
		var schema map[string]any
		if len(t.InputSchema) > 0 && (json.Unmarshal(t.InputSchema, &schema) != nil || schema["type"] != "object") {
			return "a tool's input_schema is not a JSON object schema"
		}
	}
	total := 0
	for _, r := range in.ToolResults {
		if r.ID == "" || len(r.ID) > 128 || len(r.Content) > MaxToolResultBytes {
			return fmt.Sprintf("a tool result has no id or is longer than %d bytes", MaxToolResultBytes)
		}
		total += len(r.Content)
	}
	if total > MaxToolResultsBytes {
		return fmt.Sprintf("the tool results are longer than %d bytes together", MaxToolResultsBytes)
	}
	return ""
}

// Turn runs one request of chat (ctx acts as its owner) and reports what
// happens through emit. It answers an error only when it could not even say
// so through emit.
// Turn runs on model (the caller checked it is allowed).
func (e *Engine) Turn(ctx context.Context, chat Chat, model string, in TurnIn, emit func(Event)) {
	fail := func(code, msg string) { emit(Event{Kind: "error", Code: code, Message: msg}) }
	if why := in.Validate(); why != "" {
		fail(CodeBadRequest, why)
		return
	}
	history, err := e.Store.Messages(ctx, chat.ID)
	if err != nil {
		e.logf("preview chat %s: read the chat: %v", chat.Handle, err)
		fail(CodeInternal, "the chat could not be read just now; try again")
		return
	}
	var next Message
	if in.Message != "" {
		if pending := pendingCalls(history); len(pending) > 0 {
			// A question while tool calls are unanswered: they are answered
			// as abandoned, so the provider sees a well-formed history.
			var res []Block
			for _, c := range pending {
				res = append(res, Block{Type: "tool_result", ToolUseID: c.ID, Content: "(not answered)", IsError: true})
			}
			if err := e.Store.Append(ctx, chat.ID, "user", res); err != nil {
				fail(CodeInternal, "the chat could not be saved just now; try again")
				return
			}
			history = append(history, Message{Role: "user", Content: res})
		}
		next = Message{Role: "user", Content: []Block{{Type: "text", Text: in.Message}}}
	} else {
		pending := pendingCalls(history)
		if len(pending) == 0 || len(pending) != len(in.ToolResults) {
			fail(CodeBadRequest, "these tool results answer no pending tool calls")
			return
		}
		byID := map[string]ToolResult{}
		for _, r := range in.ToolResults {
			byID[r.ID] = r
		}
		for _, c := range pending {
			r, ok := byID[c.ID]
			if !ok {
				fail(CodeBadRequest, "these tool results answer no pending tool calls")
				return
			}
			next.Content = append(next.Content, Block{Type: "tool_result", ToolUseID: c.ID, Content: r.Content, IsError: !r.OK})
		}
		next.Role = "user"
	}
	if roundsSinceQuestion(history) >= MaxRounds && in.Message == "" {
		fail(CodeTooMany, fmt.Sprintf("the model asked for tools %d times for one question; ask again", MaxRounds))
		return
	}
	if err := e.Store.Append(ctx, chat.ID, next.Role, next.Content); err != nil {
		fail(CodeInternal, "the chat could not be saved just now; try again")
		return
	}
	history = append(history, next)
	if in.Message != "" {
		emit(Event{Kind: "user", Text: in.Message})
	}

	body := e.request(history, in, model)
	key, err := e.Keys.Key(ctx)
	if err != nil {
		e.logf("preview chat %s: the key: %v", chat.Handle, err)
		fail(CodeKey, "the chat's OpenRouter key is not available just now; try again later")
		return
	}
	res := e.call(ctx, chat, key, model, body, emit, e.ledger(ctx, chat, model, 0, 0))
	if code, msg := e.failure(ctx, chat.Preview, key, res); code != "" {
		fail(code, msg)
		return
	}
	if len(res.blocks) == 0 {
		res.blocks = []Block{{Type: "text", Text: ""}}
	}
	if err := e.Store.Append(ctx, chat.ID, "assistant", res.blocks); err != nil {
		fail(CodeInternal, "the answer could not be saved just now")
		return
	}
	emit(Event{Kind: "message", Text: textOf(res.blocks)})
	var calls []Block
	for _, b := range res.blocks {
		if b.Type == "tool_use" {
			calls = append(calls, b)
		}
	}
	if len(calls) > 0 {
		emit(Event{Kind: "tool_calls", Calls: calls})
		return
	}
	emit(Event{Kind: "done"})
}

func (e *Engine) logf(f string, a ...any) {
	if e.Logger != nil {
		e.Logger.Printf(f, a...)
	}
}

// pendingCalls are the tool_use blocks of history's last message when it is
// the assistant's.
func pendingCalls(h []Message) []Block {
	if len(h) == 0 || h[len(h)-1].Role != "assistant" {
		return nil
	}
	var out []Block
	for _, b := range h[len(h)-1].Content {
		if b.Type == "tool_use" {
			out = append(out, b)
		}
	}
	return out
}

// roundsSinceQuestion counts the assistant messages after the last user TEXT
// message.
func roundsSinceQuestion(h []Message) int {
	n := 0
	for i := len(h) - 1; i >= 0; i-- {
		m := h[i]
		if m.Role == "assistant" {
			n++
			continue
		}
		for _, b := range m.Content {
			if b.Type == "text" {
				return n
			}
		}
	}
	return n
}

func textOf(bs []Block) string {
	var sb strings.Builder
	for _, b := range bs {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// SystemPrompt is the turn's system prompt for c: muster's frame around the
// page's own instructions and document index.
func SystemPrompt(c Context) string {
	var sb strings.Builder
	sb.WriteString("You are the assistant inside a web app a person is looking at. Answer from the app's documents, " +
		"using the app's tools to read or search them; do not guess at numbers you have not read. When you use something " +
		"from a document, cite it as [<document name>, p. <page>] (leave out the page when the document has none). " +
		"You have no tools but the ones listed, and you cannot reach anything outside this app. Be brief.\n")
	if strings.TrimSpace(c.Instructions) != "" {
		sb.WriteString("\n## The app's instructions\n")
		sb.WriteString(c.Instructions)
		sb.WriteString("\n")
	}
	if len(c.Documents) > 0 {
		docs := append([]Document(nil), c.Documents...)
		sort.SliceStable(docs, func(i, j int) bool { return docs[i].Name < docs[j].Name })
		b, _ := json.Marshal(docs)
		sb.WriteString("\n## The app's documents (an index: read their text with the tools)\n")
		sb.Write(b)
		sb.WriteString("\n")
	}
	return sb.String()
}

// request is the Anthropic Messages body for history.
func (e *Engine) request(history []Message, in TurnIn, model string) []byte {
	h := history
	if len(h) > MaxHistory {
		h = h[len(h)-MaxHistory:]
		// Start on a user TEXT message, never on an orphan tool result.
		for len(h) > 1 && !(h[0].Role == "user" && hasText(h[0])) {
			h = h[1:]
		}
	}
	type msg struct {
		Role    string  `json:"role"`
		Content []Block `json:"content"`
	}
	msgs := make([]msg, 0, len(h))
	for _, m := range h {
		msgs = append(msgs, msg{Role: m.Role, Content: m.Content})
	}
	body := map[string]any{
		"model":      model,
		"max_tokens": MaxOutputTokens,
		"stream":     true,
		"system":     SystemPrompt(in.Context),
		"messages":   msgs,
	}
	if len(in.Tools) > 0 {
		tools := make([]map[string]any, 0, len(in.Tools))
		for _, t := range in.Tools {
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "input_schema": schema})
		}
		body["tools"] = tools
	}
	b, _ := json.Marshal(body)
	return b
}

func hasText(m Message) bool {
	for _, b := range m.Content {
		if b.Type == "text" {
			return true
		}
	}
	return false
}

// callResult is one model call's outcome.
type callResult struct {
	status int
	errMsg string
	blocks []Block
	// capRefused: the preview's daily cap refused it (nothing sent);
	// keyLimit: a 403 that says the key's own limit is spent.
	capRefused, keyLimit bool
}

// call sends body through the proxy on key and parses its stream.
func (e *Engine) call(ctx context.Context, chat Chat, key, model string, body []byte, emit func(Event), led *Ledger) callResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://muster.invalid/llm/v1/messages", bytes.NewReader(body))
	if err != nil {
		return callResult{status: http.StatusInternalServerError, errMsg: "the request could not be built"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	pr, pw := io.Pipe()
	w := newPipeWriter(pw)
	go func() {
		defer func() { _ = pw.Close(); w.headerOnce() }()
		e.Proxy.ServeMessages(w, req, llmproxy.Caller{Officer: CallerLabel, InstanceLabel: "chat", AgentName: "preview " + chat.Preview,
			Model: model, Key: key, Title: "muster preview chat",
			KeyRemedy: "the preview chats' OpenRouter key was refused", PassKeyErrors: true, Ledger: led})
	}()
	<-w.ready
	defer func() { _ = pr.Close() }()
	if w.status != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(pr, 64<<10))
		var env struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := "the model's provider refused the request"
		if json.Unmarshal(b, &env) == nil && env.Error.Message != "" {
			msg = env.Error.Message
		}
		// The proxy relays the provider's 401/402/403 as they were
		// (PassKeyErrors); a 403 is a spent key limit when the provider says
		// so (limit_source openrouter_key_limit, or its "key limit" words).
		low := strings.ToLower(string(b))
		keyLimit := strings.Contains(low, "openrouter_key_limit") || strings.Contains(low, "key limit")
		return callResult{status: w.status, errMsg: msg, capRefused: led != nil && led.Refused, keyLimit: keyLimit}
	}
	return callResult{status: http.StatusOK, blocks: parseStream(pr, emit)}
}

// ledger is one call's cap for chat's viewer on model.
func (e *Engine) ledger(ctx context.Context, chat Chat, model string, imageBytes, images int) *Ledger {
	l := &Ledger{Budget: e.Budget, Preview: chat.Preview, Viewer: chat.Viewer, DailyUSD: e.DailyUSD,
		ImageBytes: imageBytes, Images: images}
	if l.Viewer == "" {
		l.Viewer = "owner"
	}
	if e.Rates != nil {
		l.InRate, l.OutRate = e.Rates(ctx, model)
	}
	return l
}

// failure is a call's outcome as a refusal ("" when it succeeded).
//
// 🔴 ONLY A DEAD KEY IS REPLACED. OpenRouter answers 401 for a key that is
// invalid or deleted, and 403 BOTH for a spent key limit and for input its
// moderation flagged, and 402 for an account out of credit. Re-minting on a
// 403 or a 402 would hand out a fresh key with a fresh limit every time the
// last one was spent (anyone can trigger moderation), so the key's limit would
// cap nothing: a spent limit or credit is "the server's budget is used up",
// moderation is this turn's refusal, and only a 401 asks for another key —
// which Keys mints only after checking the old one is not merely spent, and at
// most MaxMintsPerHour times.
func (e *Engine) failure(ctx context.Context, preview, key string, res callResult) (string, string) {
	switch {
	case res.status == http.StatusOK:
		return "", ""
	case res.capRefused:
		return CodeDailyCap, res.errMsg
	case res.status == http.StatusUnauthorized:
		_, err := e.Keys.Rotate(ctx, key)
		switch {
		case errors.Is(err, ErrKeySpent):
			return CodeServerBudget, ServerBudgetRefusal
		case errors.Is(err, ErrKeyNotReplaced):
			return CodeUpstream, "the model's provider refused the chat's OpenRouter key and could not confirm why; nothing was replaced: try again later"
		case err != nil:
			e.logf("preview chat %s: replace the refused key: %v", preview, err)
			return CodeKey, "the chat's OpenRouter key was refused and could not be replaced just now; try again later"
		}
		return CodeKey, "the chat's OpenRouter key was refused and has been replaced; ask again"
	case res.status == http.StatusPaymentRequired || res.status == http.StatusForbidden && res.keyLimit:
		return CodeServerBudget, ServerBudgetRefusal
	case res.status == http.StatusForbidden:
		return CodeRefused, "the model's provider refused this request (its content was flagged); nothing more was sent"
	}
	return CodeUpstream, res.errMsg
}

// CallerLabel names preview chats in the proxy's metrics, log and audit.
const CallerLabel = "preview-chat"

// parseStream reads an Anthropic Messages event stream into content blocks,
// emitting the text so far as it grows.
func parseStream(r io.Reader, emit func(Event)) []Block {
	type partial struct {
		b    Block
		json strings.Builder
	}
	var blocks []*partial
	var text strings.Builder
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		var ev struct {
			Type         string `json:"type"`
			Index        int    `json:"index"`
			ContentBlock struct {
				Type  string         `json:"type"`
				Text  string         `json:"text"`
				ID    string         `json:"id"`
				Name  string         `json:"name"`
				Input map[string]any `json:"input"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
			} `json:"delta"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &ev) != nil {
			continue
		}
		at := func(i int) *partial {
			for len(blocks) <= i {
				blocks = append(blocks, &partial{})
			}
			return blocks[i]
		}
		switch ev.Type {
		case "content_block_start":
			if ev.Index < 0 || ev.Index > 64 {
				continue
			}
			p := at(ev.Index)
			p.b = Block{Type: ev.ContentBlock.Type, Text: ev.ContentBlock.Text, ID: ev.ContentBlock.ID, Name: ev.ContentBlock.Name}
			if ev.ContentBlock.Text != "" {
				text.WriteString(ev.ContentBlock.Text)
				emit(Event{Kind: "delta", Text: text.String()})
			}
		case "content_block_delta":
			if ev.Index < 0 || ev.Index > 64 {
				continue
			}
			p := at(ev.Index)
			switch ev.Delta.Type {
			case "text_delta":
				if p.b.Type == "" {
					p.b.Type = "text"
				}
				p.b.Text += ev.Delta.Text
				text.WriteString(ev.Delta.Text)
				emit(Event{Kind: "delta", Text: text.String()})
			case "input_json_delta":
				p.json.WriteString(ev.Delta.PartialJSON)
			}
		}
	}
	out := make([]Block, 0, len(blocks))
	for _, p := range blocks {
		switch p.b.Type {
		case "text":
			if p.b.Text != "" {
				out = append(out, Block{Type: "text", Text: p.b.Text})
			}
		case "tool_use":
			in := map[string]any{}
			if s := strings.TrimSpace(p.json.String()); s != "" {
				_ = json.Unmarshal([]byte(s), &in)
			}
			if p.b.ID == "" || !toolNameRe.MatchString(p.b.Name) {
				continue
			}
			out = append(out, Block{Type: "tool_use", ID: p.b.ID, Name: p.b.Name, Input: in})
		}
	}
	return out
}

// pipeWriter is an http.ResponseWriter writing the body into a pipe, so the
// proxy's response is read as it streams.
type pipeWriter struct {
	pw     *io.PipeWriter
	h      http.Header
	status int
	once   sync.Once
	ready  chan struct{}
}

func newPipeWriter(pw *io.PipeWriter) *pipeWriter {
	return &pipeWriter{pw: pw, h: http.Header{}, ready: make(chan struct{})}
}

func (w *pipeWriter) Header() http.Header { return w.h }

func (w *pipeWriter) WriteHeader(code int) {
	w.once.Do(func() {
		w.status = code
		close(w.ready)
	})
}

func (w *pipeWriter) headerOnce() { w.WriteHeader(http.StatusOK) }

func (w *pipeWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.pw.Write(p)
}

func (w *pipeWriter) Flush() {}

// ErrNoKey is what a server without a management key answers for a key.
var ErrNoKey = errors.New("previewchat: chat isn't set up on this server")
