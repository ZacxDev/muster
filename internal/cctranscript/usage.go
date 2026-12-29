package cctranscript

import "regexp"

// CONTEXT USAGE: how many tokens of context the conversation fills, as of the
// latest assistant turn.
//
// Context used = that turn's input_tokens + cache_read_input_tokens +
// cache_creation_input_tokens (message.usage): everything the model was SENT
// for the turn. output_tokens is not counted — it is what came back, and it is
// in the next turn's input.
//
// ⚠ A COUNT, NOT A SHARE OF A WINDOW. Which window a session runs in is not in
// an assistant record (a 1M-context session's records still name the bare
// model), so no percentage is derived from one.

// Usage is one assistant turn's context use (Event.Usage).
type Usage struct {
	// Tokens is the context used: input + cache read + cache creation.
	Tokens int64 `json:"tokens"`
	// Output is the turn's output_tokens: what it wrote (its text, its tool
	// calls, its thinking), which the tool-context ledger's estimate counts
	// (toolctx.go). 0 from a host that predates it.
	Output int64 `json:"output,omitempty"`
	// Model is the model that answered, as the record names it. "" from a host that
	// predates it, and for a name that is not one (modelName).
	Model string `json:"model,omitempty"`
}

// modelName is a model's id as providers write them, never a sentence.
var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@\[\]-]{0,95}$`)

// usageOf is an assistant record's context use, or nil when it has none worth
// showing: no usage block, an API failure, a synthetic record, or zero tokens.
func usageOf(r Record) *Usage {
	u := r.Message.Usage
	if u == nil || r.IsAPIError || r.Message.Model == "<synthetic>" {
		return nil
	}
	n := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
	if n <= 0 {
		return nil
	}
	out := &Usage{Tokens: n, Output: max(u.OutputTokens, 0)}
	if modelName.MatchString(r.Message.Model) {
		out.Model = r.Message.Model
	}
	return out
}
