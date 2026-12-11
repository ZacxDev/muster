package chiefusage

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// TestIsContextOverflow: each provider's context-window refusal is one, as the
// runtime hands it to muster (in a ccd failure's message, which Error() does
// not carry whole; in a gateway stream's error; wrapped); every other failure
// a chief turn meets is not — Go's own "context deadline exceeded" and
// "context canceled" above all, which share the word "context".
func TestIsContextOverflow(t *testing.T) {
	yes := map[string]error{
		"an OpenAI-compatible provider's 400, in ccd's message only": &agents.RuntimeError{Status: 502, Type: "turn_failed",
			Message: "API Error: 400 Your input exceeds the context window of this model. Please adjust your input and try again."},
		"the Anthropic API's input-plus-max_tokens 400": &agents.StreamError{
			Message: "input length and `max_tokens` exceed context limit: 198000 + 32000 > 200000, decrease input length or `max_tokens` and try again"},
		"the Anthropic API's prompt-too-long 400": fmt.Errorf("chat turn: %w", &agents.StreamError{Message: "prompt is too long: 1048790 tokens > 1000000 maximum"}),
		"an OpenAI-style maximum context length":  errors.New("responses HTTP 400: This model's maximum context length is 1048576 tokens. However, you requested 1100000 tokens"),
		"the OpenAI-style code":                   &agents.StreamError{Code: "context_length_exceeded", Message: "request too large"},
	}
	for name, err := range yes {
		if !IsContextOverflow(err) {
			t.Errorf("%s: %q is not recognised as a context-window overflow", name, err)
		}
	}
	no := map[string]error{
		"nil":                  nil,
		"a deadline":           context.DeadlineExceeded,
		"a cancellation":       fmt.Errorf("turn: %w", context.Canceled),
		"a usage limit":        &agents.RuntimeError{Status: 429, Type: "rate_limited", Message: "You've hit your session limit · resets 9:45pm"},
		"an auth failure":      &agents.RuntimeError{Status: 502, Type: "auth_failed", Message: "API Error: 401 invalid x-api-key"},
		"an empty reply":       &agents.RuntimeError{Status: 502, Type: "empty_reply", Message: "the turn ended with no answer text"},
		"a stream failure":     &agents.StreamError{Message: "Unknown model: some/model"},
		"a context word alone": errors.New("the context of this request could not be read"),
	}
	for name, err := range no {
		if IsContextOverflow(err) {
			t.Errorf("%s: %v is taken for a context-window overflow", name, err)
		}
	}
}
