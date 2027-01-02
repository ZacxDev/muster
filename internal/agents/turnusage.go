package agents

import (
	"context"
	"strings"
	"sync"
)

// A TURN'S TOKENS, as its runtime reported them in response.completed's
// `usage` (internal/chiefusage records them per chief turn).
//
// Two shapes are read, because two kinds of runtime answer this wire:
//
//   - ccd (a Claude Code CLI) reports the Anthropic split — input_tokens
//     (uncached), cache_read_input_tokens, cache_creation_input_tokens and
//     output_tokens — summed over the turn's API messages (cmd/ccd
//     transcript.go, internal/podagent WriteResponseUsage);
//   - a Responses-API gateway reports input_tokens INCLUDING the cached ones,
//     with input_tokens_details.cached_tokens naming how many were.
//
// So when cache_read_input_tokens or cache_creation_input_tokens is present
// the numbers are taken as they are; otherwise cached_tokens is moved out of
// input into cache read. A response with no usage leaves the sink as it was,
// and a sink no request filled reports known false.

// responsesUsage is response.completed's `usage`.
type responsesUsage struct {
	InputTokens              int64  `json:"input_tokens"`
	OutputTokens             int64  `json:"output_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
	InputTokensDetails       *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	// ContextTokens: ccd's last-call context fill (podagent.Usage); nil from
	// a runtime that reports one response per model request, where this
	// response's own input + cache read + cache creation IS that request's.
	ContextTokens *int64 `json:"context_tokens"`
	// ContextWindow: the context window, in tokens, the runtime reported the
	// turn ran on (ccd: the Claude Code CLI's own, from its status line); nil
	// when it reported none.
	ContextWindow *int64 `json:"context_window"`
	// Model: the model id the runtime reported the turn ran on (ccd: the
	// Claude Code CLI's own, from its status line); nil when it reported none.
	Model *string `json:"model"`
}

// split is u as input (uncached), output, cache read and cache creation.
func (u responsesUsage) split() (in, out, read, create int64) {
	in, out = u.InputTokens, u.OutputTokens
	switch {
	case u.CacheReadInputTokens != nil || u.CacheCreationInputTokens != nil:
		if u.CacheReadInputTokens != nil {
			read = *u.CacheReadInputTokens
		}
		if u.CacheCreationInputTokens != nil {
			create = *u.CacheCreationInputTokens
		}
	case u.InputTokensDetails != nil:
		read = min(max(u.InputTokensDetails.CachedTokens, 0), max(in, 0))
		in -= read
	}
	return max(in, 0), max(out, 0), max(read, 0), max(create, 0)
}

// TurnUsage accumulates one turn's tokens over every request it made.
type TurnUsage struct {
	mu                                      sync.Mutex
	input, output, cacheRead, cacheCreation int64
	known                                   bool
	// context is the LAST request's context fill (Context).
	context int64
	// window is the context window the runtime last reported (Window), 0
	// when none did.
	window int64
	// model is the model id the runtime last reported (Model), "" when none
	// did.
	model string
}

// Snapshot is the tokens so far and whether any request reported usage.
func (t *TurnUsage) Snapshot() (input, output, cacheRead, cacheCreation int64, known bool) {
	if t == nil {
		return 0, 0, 0, 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.input, t.output, t.cacheRead, t.cacheCreation, t.known
}

// Context is the context the turn's LAST model request was sent — input +
// cache read + cache creation of that request alone, not the turn's sum —
// and whether any request reported usage.
func (t *TurnUsage) Context() (tokens int64, known bool) {
	if t == nil {
		return 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.context, t.known
}

// Window is the context window, in tokens, the runtime reported the turn ran
// on — what Context is a share of — and 0 when it reported none: muster then
// falls back on its own table (internal/api contextWindow).
func (t *TurnUsage) Window() int64 {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.window
}

// Model is the model id the runtime reported the turn ran on — the CLI's own
// reading, which names the model of a session on the CLI's default — and ""
// when it reported none: muster then records the model it started the session
// on (internal/api chiefTurnUsage).
func (t *TurnUsage) Model() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.model
}

type turnUsageKey struct{}

// WithTurnUsage returns ctx carrying a fresh sink every request made under it
// adds its reported usage to, and the sink.
func WithTurnUsage(ctx context.Context) (context.Context, *TurnUsage) {
	t := &TurnUsage{}
	return context.WithValue(ctx, turnUsageKey{}, t), t
}

// addTurnUsage adds u to ctx's sink, when ctx has one and u is not nil.
func addTurnUsage(ctx context.Context, u *responsesUsage) {
	t, _ := ctx.Value(turnUsageKey{}).(*TurnUsage)
	if t == nil || u == nil {
		return
	}
	in, out, read, create := u.split()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.input += in
	t.output += out
	t.cacheRead += read
	t.cacheCreation += create
	t.known = true
	// Each response is one request on a Responses-API gateway, so its own
	// tokens are that request's fill; ccd's one response sums a whole turn,
	// and names its last call's fill.
	t.context = in + read + create
	if u.ContextTokens != nil {
		t.context = max(*u.ContextTokens, 0)
	}
	if u.ContextWindow != nil && *u.ContextWindow > 0 {
		t.window = *u.ContextWindow
	}
	if u.Model != nil && strings.TrimSpace(*u.Model) != "" {
		t.model = strings.TrimSpace(*u.Model)
	}
}
