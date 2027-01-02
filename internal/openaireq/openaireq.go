// Package openaireq reads a request to OpenAI's Responses API as muster will send it: only
// what muster's price table covers, and only what the container holds itself
// (internal/llmproxy ServeResponses, whose header says why each rule is there). ccd's
// codex-check puts every request the image's own Codex makes through it, so a new Codex
// that asks for something else fails the image's build and not a person's chat.
//
// 🔴 WHAT IS SENT IS BUILT, NOT FILTERED. The tables below name every field of every object
// that may be sent, at every depth. A field no table names is left out, and a kind of item,
// tool or content no table names refuses the request, so what OpenAI adds tomorrow is not
// sent until somebody has read what it costs and written it here.
package openaireq

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// field reads one value: what to send for it, or why the request is refused.
type field func(r *reader, v any) (any, string)

// object is the named fields of a JSON object.
type object map[string]field

type reader struct {
	images int64
	left   map[string]bool
}

// body is the request itself. model, service_tier, store, stream and max_output_tokens are
// muster's own (Encode).
var body = object{
	"instructions": text, "input": input, "tools": listOf(tool), "tool_choice": oneOf("auto", "none", "required"),
	"parallel_tool_calls": boolean, "include": only("reasoning.encrypted_content"), "prompt_cache_key": text,
	"temperature": number, "top_p": number,
	// 🔴 Not reasoning.mode: "pro" runs the model several times over for one answer.
	"reasoning": objectOf("reasoning", object{"effort": text, "summary": text, "context": text}),
	"text": objectOf("text", object{"verbosity": text, "format": objectOf("text.format", object{
		"type": oneOf("text", "json_schema", "json_object"), "name": text, "description": text, "schema": data, "strict": boolean})}),
}

// items are the kinds of input item that carry their whole content, and tools the kinds of
// tool the container itself runs.
//
// 🔴 AN ITEM'S ID, ALONE, STANDS FOR ONE STORED AT OPENAI, whose size does not show here. It
// is sent for the two kinds whose documentation requires it, and only beside the content
// (idNeeds).
var items, tools map[string]object

// idNeeds is the field without which an item of the kind is sent without its id.
var idNeeds = map[string]string{"message": "content", "reasoning": "encrypted_content"}

func init() { // not in the declaration: a tool can hold tools
	items = map[string]object{
		"message":                 {"id": text, "role": text, "content": content, "phase": text, "status": text},
		"agent_message":           {"author": text, "recipient": text, "content": content},
		"reasoning":               {"id": text, "summary": content, "content": content, "encrypted_content": text, "status": text},
		"function_call":           {"call_id": text, "name": text, "namespace": text, "arguments": text, "status": text},
		"function_call_output":    {"call_id": text, "name": text, "namespace": text, "output": content, "status": text},
		"custom_tool_call":        {"call_id": text, "name": text, "namespace": text, "input": text, "status": text},
		"custom_tool_call_output": {"call_id": text, "name": text, "output": content, "status": text},
		"tool_search_call":        {"call_id": text, "execution": oneOf("client"), "arguments": data, "status": text},
		"tool_search_output":      {"call_id": text, "execution": oneOf("client"), "tools": listOf(tool), "status": text},
		"additional_tools":        {"role": text, "tools": listOf(tool)},
		// 🔴 It can also add tools, OpenAI's own included, part way through a conversation.
		"configuration_update": {"reasoning": objectOf("configuration_update.reasoning", object{"effort": text}),
			"tools": refused("a change of tools inside the conversation is not served")},
	}
	tools = map[string]object{
		"function": {"name": text, "description": text, "parameters": data, "output_schema": data, "strict": boolean, "defer_loading": boolean},
		"custom": {"name": text, "description": text, "defer_loading": boolean,
			"format": objectOf("custom.format", object{"type": text, "syntax": text, "definition": text})},
		"tool_search": {"execution": oneOf("client"), "description": text, "parameters": data},
		"namespace":   {"name": text, "description": text, "tools": listOf(tool)},
	}
}

const notInline = "an image must be in the request itself, not a link or a stored file"

// breakpoint is a prompt-cache mark, without its ttl: only the default 30 minutes are priced.
var breakpoint = objectOf("prompt_cache_breakpoint", object{"mode": text})

// parts are the kinds of content.
var parts = map[string]object{
	"input_text":        {"text": text, "prompt_cache_breakpoint": breakpoint},
	"output_text":       {"text": text},
	"text":              {"text": text},
	"refusal":           {"refusal": text},
	"reasoning_text":    {"text": text},
	"summary_text":      {"text": text},
	"encrypted_content": {"encrypted_content": text},
	"input_image": {"image_url": inlineImage, "detail": text, "prompt_cache_breakpoint": breakpoint,
		"file_id": refused(notInline)},
}

func text(_ *reader, v any) (any, string) {
	if _, ok := v.(string); !ok {
		return nil, "a field that must be text is not"
	}
	return v, ""
}

func boolean(_ *reader, v any) (any, string) {
	if _, ok := v.(bool); !ok {
		return nil, "a field that must be true or false is neither"
	}
	return v, ""
}

func number(_ *reader, v any) (any, string) {
	if _, ok := v.(json.Number); !ok {
		return nil, "a field that must be a number is not"
	}
	return v, ""
}

// data is JSON the model reads as text: a tool's schema, or what a call was given.
func data(_ *reader, v any) (any, string) { return v, "" }

func refused(why string) field { return func(*reader, any) (any, string) { return nil, why } }

func oneOf(words ...string) field {
	return func(_ *reader, v any) (any, string) {
		if s, ok := v.(string); !ok || !slices.Contains(words, s) {
			return nil, "a field is not one of: " + strings.Join(words, ", ")
		}
		return v, ""
	}
}

// only is a list of words, less those not named.
func only(words ...string) field {
	return func(_ *reader, v any) (any, string) {
		out := []any{}
		list, _ := v.([]any)
		for _, x := range list {
			if s, ok := x.(string); ok && slices.Contains(words, s) {
				out = append(out, s)
			}
		}
		return out, ""
	}
}

func objectOf(name string, o object) field {
	return func(r *reader, v any) (any, string) {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, name + " is not an object"
		}
		return r.object(name, o, m)
	}
}

func listOf(f field) field {
	return func(r *reader, v any) (any, string) {
		list, ok := v.([]any)
		if !ok {
			return nil, "a field that must be a list is not"
		}
		out := make([]any, 0, len(list))
		for _, x := range list {
			y, why := f(r, x)
			if why != "" {
				return nil, why
			}
			out = append(out, y)
		}
		return out, ""
	}
}

// object is what m may send, by o. name is what it is called in LeftOut.
func (r *reader) object(name string, o object, m map[string]any) (any, string) {
	out := map[string]any{}
	for k, v := range m {
		if v == nil {
			continue
		}
		f, ok := o[k]
		if !ok {
			r.left[strings.TrimPrefix(name+"."+k, ".")] = true
			continue
		}
		y, why := f(r, v)
		if why != "" {
			return nil, why
		}
		out[k] = y
	}
	return out, ""
}

// kind is what m may send as one of table's kinds; unknown is the refusal of any other.
func (r *reader) kind(table map[string]object, kind string, m map[string]any, unknown string) (any, string) {
	o, ok := table[kind]
	if !ok {
		return nil, fmt.Sprintf(unknown, clip(kind))
	}
	o = maps.Clone(o)
	o["type"] = func(*reader, any) (any, string) { return kind, "" }
	m = maps.Clone(m)
	m["type"] = kind
	return r.object(kind, o, m)
}

func tool(r *reader, v any) (any, string) {
	m, _ := v.(map[string]any)
	kind, _ := m["type"].(string)
	if kind == "tool_search" && m["execution"] != "client" {
		kind = "tool_search at OpenAI"
	}
	return r.kind(tools, kind, m, "a tool of kind %q runs at OpenAI, not in the container, and is not served")
}

// blank reports whether v, an item's content, says nothing: then its id is what counts.
func blank(v any) bool {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v) == ""
	case []any:
		return !slices.ContainsFunc(v, func(p any) bool {
			m, _ := p.(map[string]any)
			return !blank(m["text"]) || !blank(m["refusal"]) || !blank(m["image_url"]) || !blank(m["encrypted_content"])
		})
	}
	return true
}

func item(r *reader, v any) (any, string) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, "an input item is not an object"
	}
	kind, _ := m["type"].(string)
	if m["type"] == nil && m["role"] != nil {
		kind = "message"
	}
	if need, ok := idNeeds[kind]; ok && blank(m[need]) {
		m = maps.Clone(m)
		delete(m, "id")
	}
	return r.kind(items, kind, m, "an input item of kind %q is not served")
}

func part(r *reader, v any) (any, string) {
	m, _ := v.(map[string]any)
	kind, _ := m["type"].(string)
	if kind == "input_image" {
		if m["image_url"] == nil {
			return nil, notInline
		}
		r.images++
	}
	return r.kind(parts, kind, m, "input of kind %q is not served")
}

func textOr(list field) field {
	return func(r *reader, v any) (any, string) {
		if _, ok := v.(string); ok {
			return v, ""
		}
		return list(r, v)
	}
}

func input(r *reader, v any) (any, string)   { return textOr(listOf(item))(r, v) }
func content(r *reader, v any) (any, string) { return textOr(listOf(part))(r, v) }

func inlineImage(_ *reader, v any) (any, string) {
	if u, _ := v.(string); !strings.HasPrefix(u, "data:") {
		return nil, notInline
	}
	return v, ""
}

// Request is a request as muster will send it.
type Request struct {
	body map[string]any
	// Images is how many it holds: a small file can be a large one to read.
	Images int64
	// LeftOut names the fields it was given that are not sent.
	LeftOut []string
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
	if in["input"] == nil {
		return Request{}, "the request has no input"
	}
	r := &reader{left: map[string]bool{}}
	out, why := r.object("", body, in)
	if why != "" {
		return Request{}, why
	}
	req := Request{body: out.(map[string]any), Images: r.images}
	for k := range r.left {
		req.LeftOut = append(req.LeftOut, k)
	}
	slices.Sort(req.LeftOut)
	return req, ""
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
	return encode(s.body)
}

// EncodeCount is the body that asks OpenAI how many tokens s's input is: all of s that the
// model reads.
func (s Request) EncodeCount(model string) ([]byte, error) {
	b := map[string]any{"model": model}
	for _, f := range []string{"instructions", "input", "tools", "tool_choice", "parallel_tool_calls", "reasoning", "text"} {
		if v, ok := s.body[f]; ok {
			b[f] = v
		}
	}
	return encode(b)
}

func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return b.Bytes(), err
}
