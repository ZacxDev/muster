// Package openaireq reads a request to OpenAI's Responses API as muster will send it: only
// what muster's price table covers, and only what the container holds itself
// (internal/llmproxy ServeResponses, whose header says why each rule is there). ccd's
// codex-check puts every request the image's own Codex makes through it, so a new Codex
// that asks for something else fails the image's build and not a person's chat.
package openaireq

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// fields are the body fields sent on. 🔴 AN ALLOW-LIST: one that is not here
// (background, previous_response_id, conversation, prompt, metadata, client_metadata, …)
// is dropped. model, service_tier, store, stream and max_output_tokens are muster's own.
var fields = []string{"instructions", "input", "tools", "tool_choice", "parallel_tool_calls", "reasoning", "include",
	"text", "prompt_cache_key", "temperature", "top_p", "truncation"}

// toolKinds are the kinds of tool the container itself runs.
var toolKinds = []string{"function", "custom", "local_shell", "tool_search", "namespace"}

// itemKinds are the kinds of input item that carry their whole content.
var itemKinds = []string{"message", "agent_message", "reasoning", "function_call", "function_call_output", "custom_tool_call",
	"custom_tool_call_output", "local_shell_call", "local_shell_call_output", "tool_search_call", "tool_search_output", "additional_tools",
	"compaction", "compaction_trigger", "context_compaction", "configuration_update"}

// partKinds are the kinds of content that do. An image is, when it is in the request.
var partKinds = []string{"input_text", "output_text", "text", "refusal", "reasoning_text", "summary_text", "encrypted_content", "input_image"}

// Request is a request as muster will send it.
type Request struct {
	body map[string]any
	// Images is how many it holds: a small file can be a large one to read.
	Images int64
}

// Read reads a client's body into what may be sent, or says why nothing may.
//
// 🔴 WHAT IS SENT IS WHAT WAS READ: the body is decoded whole and encoded again, never
// passed through, so two readings of one body (a field given twice) cannot differ.
func Read(raw []byte) (Request, string) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var in map[string]any
	if dec.Decode(&in) != nil || in == nil || dec.More() {
		return Request{}, "the request is not one JSON object"
	}
	if in["stream"] != true {
		return Request{}, "only a streamed request is served"
	}
	out := Request{body: map[string]any{}}
	for _, f := range fields {
		if v, ok := in[f]; ok && v != nil {
			out.body[f] = v
		}
	}
	shortCacheOnly(out.body)
	if _, ok := out.body["tool_choice"].(string); out.body["tool_choice"] != nil && !ok {
		return Request{}, "tool_choice must be a word"
	}
	if why := readTools(out.body["tools"]); why != "" {
		return Request{}, why
	}
	switch input := out.body["input"].(type) {
	case string:
	case []any:
		for _, it := range input {
			n, why := readItem(it)
			if why != "" {
				return Request{}, why
			}
			out.Images += n
		}
	default:
		return Request{}, "the request has no input"
	}
	return out, ""
}

func readTools(v any) string {
	if v == nil {
		return ""
	}
	list, ok := v.([]any)
	if !ok {
		return "tools is not a list"
	}
	for _, t := range list {
		m, _ := t.(map[string]any)
		kind, _ := m["type"].(string)
		if !slices.Contains(toolKinds, kind) || kind == "tool_search" && m["execution"] != "client" {
			return fmt.Sprintf("a tool of kind %q runs at OpenAI, not in the container, and is not served", clip(kind))
		}
		if kind == "namespace" {
			if why := readTools(m["tools"]); why != "" {
				return why
			}
		}
	}
	return ""
}

func readItem(v any) (images int64, why string) {
	m, ok := v.(map[string]any)
	if !ok {
		return 0, "an input item is not an object"
	}
	kind, _ := m["type"].(string)
	if kind == "" && m["role"] != nil {
		kind = "message"
	}
	if !slices.Contains(itemKinds, kind) {
		return 0, fmt.Sprintf("an input item of kind %q is not served", clip(kind))
	}
	if kind == "additional_tools" || kind == "tool_search_output" {
		if why := readTools(m["tools"]); why != "" {
			return 0, why
		}
	}
	for _, f := range []string{"content", "output", "summary"} {
		parts, isList := m[f].([]any)
		if _, isText := m[f].(string); m[f] != nil && !isList && !isText {
			return 0, fmt.Sprintf("an input item's %s is neither text nor a list", f)
		}
		for _, p := range parts {
			pm, _ := p.(map[string]any)
			kind, _ := pm["type"].(string)
			if !slices.Contains(partKinds, kind) {
				return 0, fmt.Sprintf("input of kind %q is not served", clip(kind))
			}
			if kind == "input_image" {
				if u, _ := pm["image_url"].(string); !strings.HasPrefix(u, "data:") || pm["file_id"] != nil {
					return 0, "an image must be in the request itself, not a link or a stored file"
				}
				images++
			}
		}
	}
	return images, ""
}

// shortCacheOnly takes out how long a cache breakpoint asks to be kept, at any depth: the
// default is the 30 minutes that is priced.
func shortCacheOnly(v any) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if k == "prompt_cache_breakpoint" {
				if b, ok := x.(map[string]any); ok {
					delete(b, "ttl")
				}
			}
			shortCacheOnly(x)
		}
	case []any:
		for _, x := range v {
			shortCacheOnly(x)
		}
	}
}

func clip(s string) string {
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

// Encode is s's body as sent, asking for at most maxOutput tokens of answer.
func (s Request) Encode(model string, maxOutput int64) ([]byte, error) {
	s.body["model"], s.body["service_tier"], s.body["store"], s.body["stream"] = model, "default", false, true
	s.body["max_output_tokens"] = maxOutput
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(s.body)
	return b.Bytes(), err
}
