package codexhost

import (
	"encoding/json"
	"strings"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/redact"
)

// 🔴 TEXT IS REDACTED HERE, WHOLE, BEFORE IT IS SHORTENED. A pattern that needs a
// closing quote or the '@' after a password matches nothing in a line cut before
// it, so redacting what this package returns is too late.

// cleaner takes what looks like a secret out of a text.
type cleaner func(string) string

// cleanerOf is f, or redact.Secrets for nil: never no redaction.
func cleanerOf(f func(string) string) cleaner {
	if f == nil {
		return redact.Secrets
	}
	return f
}

// cleanSlack is how far past what is shown a long text is still read for the
// end of a secret that began in it.
const cleanSlack = 64 << 10

// text is s cleaned, then cut to max bytes. Of a very long s only the start is
// cleaned, unless cleaning took so much that what was left out would show.
func (c cleaner) text(s string, max int) string {
	if n := max + cleanSlack; len(s) > n {
		if out := c(strings.ToValidUTF8(s[:n], "")); len(out) > 2*max {
			return cctranscript.Cap(out, max)
		}
	}
	return cctranscript.Cap(c(s), max)
}

// end is the last max bytes of s, cleaned whole first.
func (c cleaner) end(s string, max int) string {
	if s = c(s); len(s) > max {
		s = strings.ToValidUTF8(s[len(s)-max:], "")
	}
	return s
}

// line is s cleaned, then its one-line summary.
func (c cleaner) line(s string) string { return cctranscript.OneLine(c.text(s, cctranscript.MaxText)) }

// input is a call's input JSON cleaned, still JSON and not cut: every string in
// it, and every string under a name that says it is a credential.
func (c cleaner) input(raw string) string {
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber() // numbers are kept as written
	var v any
	if d.Decode(&v) != nil || d.More() {
		return c.text(raw, cctranscript.MaxInput)
	}
	v, changed := c.value(v, false)
	if !changed {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func (c cleaner) value(v any, secret bool) (any, bool) {
	changed := false
	switch x := v.(type) {
	case string:
		out := redact.Mark
		if !secret || x == "" {
			out = c.text(x, cctranscript.MaxText)
		}
		return out, out != x
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			r, ch := c.value(e, secret || c.namesSecret(k))
			key := c(k)
			m[key], changed = r, changed || ch || key != k
		}
		return m, changed
	case []any:
		for i, e := range x {
			r, ch := c.value(e, secret)
			x[i], changed = r, changed || ch
		}
	}
	return v, changed
}

// namesSecret reports whether the redactor takes whatever stands under key.
func (c cleaner) namesSecret(key string) bool {
	b, _ := json.Marshal(key)
	probe := string(b) + `: "value"`
	return c(probe) != probe
}
