package cctranscript

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/ZacxDev/muster/internal/redact"
)

// Shortener is how a reader shortens a transcript's text to an Event's caps, and
// the one place it does. The zero value only shortens (Events, ReadLines,
// Backfill, Prompts and the other package functions). One from Redacting takes
// what looks like a secret out FIRST: what a host uses for text that leaves it.
//
// 🔴 WHY BEFORE: a secret is known by its whole shape. Cut before its closing
// quote, or before the '@' of a URL, it is no longer one to the redactor, and
// what is left of it is sent.
//
// THE RULE, for a text longer than its cap (redacting a 30 MiB result whole on
// every read is not affordable): the cap and shortenReach more are redacted, and
// so is that less shortenSecret; what is shown is only what the two agree on.
//
//   - 🔴 GUARANTEED: a secret redact.Secrets takes out of the whole text, at most
//     shortenSecret (8 KiB) long, is never shown, in whole or in part.
//   - NOT COVERED: what redact.Secrets does not know; and a longer secret, unless
//     its pattern does not need its end (a key block, a prefixed token).
//   - A text with nothing to redact in that reach is cut exactly where the zero
//     value cuts it; one with much to redact can be shown shorter than its cap.
//
// What it reads is bounded by the cap, not by the text.
type Shortener struct {
	clean func(string) string
}

// Redacting is a Shortener that passes text through clean before it cuts it.
func Redacting(clean func(string) string) Shortener { return Shortener{clean} }

const (
	shortenSecret = 8 << 10
	shortenReach  = 2 * shortenSecret
)

// Text is s cut to at most max bytes, as Cap cuts.
func (c Shortener) Text(s string, max int) string {
	if c.clean == nil {
		return Cap(s, max)
	}
	if len(s) <= max+shortenReach {
		return Cap(c.clean(s), max)
	}
	near := runeCut(s, max+shortenReach)
	cleaned := c.clean(near)
	if cleaned == near {
		return Cap(s, max)
	}
	// A secret cut by near's end began in its last shortenSecret bytes, which
	// the second text does not have. One cut by the second's end is whole in
	// near, so the two differ from where it begins.
	cleaned = cleaned[:samePrefix(cleaned, c.clean(runeCut(near, max+shortenReach-shortenSecret)))]
	return runeCut(cleaned, max-len(cutMark)) + cutMark
}

// Line is s as a tool row's one-line summary, as OneLine makes it.
func (c Shortener) Line(s string) string {
	if c.clean == nil {
		return oneLine(s)
	}
	return oneLine(c.Text(strings.TrimSpace(s), maxLineText))
}

// maxLineText is how much of a text its first line is looked for in.
const maxLineText = 4 << 10

// Input is a tool call's input JSON within MaxInput, as CapInput bounds it,
// still JSON where CapInput keeps it so. Redacting, each string is cleaned as
// its own text, its escapes read (in the JSON, the n of a \n hides a token
// that follows it), and one under a name that says it is a credential is taken
// out whole.
func (c Shortener) Input(raw string) string {
	if c.clean == nil || strings.TrimSpace(raw) == "" {
		return CapInput(raw)
	}
	whole := len(raw) <= MaxInput
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &m) != nil || m == nil {
		v, ok := decodeJSON(raw)
		if !ok {
			return c.Text(raw, MaxInput)
		}
		v, changed := c.value(v, false)
		if !changed && whole {
			return raw
		}
		return Cap(encodeJSON(v), MaxInput)
	}
	max, changed := MaxInput, !whole
	if !whole {
		max = maxInputField
	}
	out := make(map[string]any, len(m))
	for k, e := range m {
		var s string
		name := c.Text(k, MaxInput) // a name can be a secret too
		changed = changed || name != k
		switch {
		case json.Unmarshal(e, &s) == nil && string(e) != "null":
			t := c.field(k, s, max)
			out[name], changed = t, changed || t != s
		case !whole && len(e) > maxInputField:
			out[name] = "…"
		default:
			out[name] = e
			v, _ := decodeJSON(string(e))
			if v, ch := c.value(v, c.namesSecret(k)); ch {
				out[name], changed = v, true
			}
		}
	}
	if !changed {
		return raw
	}
	// Every text in it is clean now, so it can be cut like any other.
	return CapInput(encodeJSON(out))
}

// Target is a tool call's one-line summary, from the first of keys its input
// holds, else as ToolTarget chooses.
func (c Shortener) Target(tool, input string, keys ...string) string {
	key, text := targetField(tool, input, keys)
	if c.clean != nil && text != "" && c.namesSecret(key) {
		return redact.Mark
	}
	return c.Line(text)
}

// field is the string s, held under key, cut to max.
func (c Shortener) field(key, s string, max int) string {
	if s != "" && c.namesSecret(key) {
		return redact.Mark
	}
	return c.Text(s, max)
}

// value is decoded JSON with every string in it, names too, cleaned, and whether any
// changed; secret says it is held under a credential's name.
func (c Shortener) value(v any, secret bool) (any, bool) {
	changed := false
	switch x := v.(type) {
	case string:
		s := redact.Mark
		if !secret || x == "" {
			s = c.Text(x, MaxInput)
		}
		return s, s != x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			name := c.Text(k, MaxInput)
			r, ch := c.value(e, secret || c.namesSecret(k))
			out[name], changed = r, changed || ch || name != k
		}
		return out, changed
	case []any:
		for i, e := range x {
			if r, ch := c.value(e, secret); ch {
				x[i], changed = r, true
			}
		}
	}
	return v, changed
}

// namesSecret reports whether the redactor takes whatever stands under key.
func (c Shortener) namesSecret(key string) bool {
	probe := encodeJSON(key) + `: "value"`
	return c.clean(probe) != probe
}

func decodeJSON(raw string) (any, bool) {
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber() // numbers are kept as written
	var v any
	if d.Decode(&v) != nil || d.More() {
		return nil, false
	}
	return v, true
}

func encodeJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// samePrefix is the length of what a and b both begin with, a rune boundary.
func samePrefix(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return len(runeCut(a, n))
}

// targetField is the input field that names what a call acts on, and its name:
// the first of keys, the tool's own (targetKeys), then fallbackKeys that holds
// text, else the first field by name that does.
func targetField(tool, input string, keys []string) (key, text string) {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(strings.TrimSpace(input)), &m) != nil {
		return "", ""
	}
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range slices.Concat(keys, targetKeys[tool], fallbackKeys, names) {
		var s string
		if raw, ok := m[k]; ok && json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
			return k, s
		}
	}
	return "", ""
}
