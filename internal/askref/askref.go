// Package askref is an ask's REFERENCES: the drafts, officer items, posts and
// content entries an ask is about, as typed pointers (migration 0206,
// attention_asks.refs; docs/attention.md "Reference cards").
//
// An ask stores only the pointer — {kind, id} or, for a post, {kind, url} —
// never a copy of what it points at. Every surface reads the thing it points
// at AT RENDER TIME, under the viewer's own principal (row-level security),
// and draws its CURRENT state (internal/api ask_refs.go): a draft the ask was
// raised about that has since been sent says "sent", so the person sees the
// ask is moot. A pointer the viewer cannot read, or that names nothing, draws
// nothing — never an error.
//
// 🔴 THE POINTERS ARE AN AGENT'S, SO UNTRUSTED. Parse is the one validation
// (kind enum, positive ids, https URLs only, at most MaxRefs): an officer's
// officer_complete and every other writer go through it, and a refusal names
// what to fix so the agent can retry.
package askref

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

// The kinds a reference may name.
const (
	// KindDraft is an outbound or reply draft (plugin_reply_drafts.id).
	KindDraft = "draft"
	// KindItem is an officer item (officer_items.id).
	KindItem = "item"
	// KindPost is a post already out on a venue: its https URL.
	KindPost = "post"
	// KindContentEntry is one scheduled post of an approved content set
	// (plugin_content_entries.id).
	KindContentEntry = "content_entry"
)

// Kinds is every kind, in the order a refusal lists them.
var Kinds = []string{KindDraft, KindItem, KindPost, KindContentEntry}

// MaxRefs is how many references one ask may carry (0206's CHECK holds it).
const MaxRefs = 5

// MaxURLRunes bounds a post's URL.
const MaxURLRunes = 500

// Ref is one reference: Kind and, for a post, URL; for every other kind ID.
type Ref struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id,omitempty"`
	URL  string `json:"url,omitempty"`
}

// Parse is raw — a JSON array of {kind, id} / {kind: "post", url} — as an ask
// stores it, or why it is refused (a sentence naming the bad element, worded
// for the agent that sent it). Absent, null and [] are no references.
// Duplicates are dropped.
func Parse(raw json.RawMessage) ([]Ref, string) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, ""
	}
	var in []json.RawMessage
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, "refs must be a list of objects like {\"kind\":\"draft\",\"id\":576} or {\"kind\":\"post\",\"url\":\"https://…\"}"
	}
	if len(in) > MaxRefs {
		return nil, fmt.Sprintf("refs holds at most %d references; it has %d: keep the ones the question is about", MaxRefs, len(in))
	}
	var out []Ref
	seen := map[Ref]bool{}
	for i, el := range in {
		var r struct {
			Kind string          `json:"kind"`
			ID   json.RawMessage `json:"id"`
			URL  string          `json:"url"`
		}
		dec := json.NewDecoder(bytes.NewReader(el))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&r); err != nil {
			return nil, fmt.Sprintf("refs[%d] must be an object with kind and id (or kind \"post\" and url), nothing else", i)
		}
		ref, bad := Clean(Ref{Kind: r.Kind, URL: r.URL}, r.ID)
		if bad != "" {
			return nil, fmt.Sprintf("refs[%d]: %s", i, bad)
		}
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	return out, ""
}

// Clean is r with its id taken from rawID (a JSON whole number, or a string
// of digits), checked: a known kind; a post with an https URL and no id; any
// other kind with a positive id and no URL. bad says why it is refused.
func Clean(r Ref, rawID json.RawMessage) (out Ref, bad string) {
	r.Kind = strings.TrimSpace(r.Kind)
	switch r.Kind {
	case KindPost:
		if len(bytes.TrimSpace(rawID)) > 0 && string(bytes.TrimSpace(rawID)) != "null" {
			return Ref{}, "a post is named by its url, not an id"
		}
		u, bad := cleanURL(r.URL)
		if bad != "" {
			return Ref{}, bad
		}
		return Ref{Kind: KindPost, URL: u}, ""
	case KindDraft, KindItem, KindContentEntry:
		if strings.TrimSpace(r.URL) != "" {
			return Ref{}, "a " + r.Kind + " is named by its id, not a url"
		}
		id, ok := parseID(rawID)
		if !ok {
			return Ref{}, "a " + r.Kind + " needs id: a positive whole number (the id muster gave it)"
		}
		return Ref{Kind: r.Kind, ID: id}, ""
	}
	return Ref{}, fmt.Sprintf("kind %q is not one of %s", r.Kind, strings.Join(Kinds, ", "))
}

// Valid reports whether r is a reference Clean would keep as it is.
func (r Ref) Valid() bool {
	var raw json.RawMessage
	if r.Kind != KindPost {
		raw, _ = json.Marshal(r.ID)
	}
	out, bad := Clean(r, raw)
	return bad == "" && out == r
}

// CleanAll is refs as a store keeps them: each Valid, none twice, at most
// MaxRefs; an error names the first that is not.
func CleanAll(refs []Ref) ([]Ref, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if len(refs) > MaxRefs {
		return nil, fmt.Errorf("at most %d references", MaxRefs)
	}
	seen := map[Ref]bool{}
	var out []Ref
	for i, r := range refs {
		if !r.Valid() {
			return nil, fmt.Errorf("reference %d is not a valid %q reference", i, r.Kind)
		}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out, nil
}

// parseID is raw as a positive id: a JSON whole number, or a string of digits
// (an officer copies ids as the tools print them, quoted).
func parseID(raw json.RawMessage) (int64, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var s string
	if raw[0] == '"' {
		if json.Unmarshal(raw, &s) != nil {
			return 0, false
		}
	} else {
		s = string(raw)
	}
	if s == "" || len(s) > 18 {
		return 0, false
	}
	var n int64
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, n > 0
}

// cleanURL is s as a post's URL: an absolute https URL with a host, no user
// info, no control or space, at most MaxURLRunes.
func cleanURL(s string) (string, string) {
	s = strings.TrimSpace(s)
	const why = "a post needs url: an https:// address of the post"
	if s == "" {
		return "", why
	}
	if utf8.RuneCountInString(s) > MaxURLRunes {
		return "", fmt.Sprintf("a post's url is at most %d characters", MaxURLRunes)
	}
	for _, c := range s {
		if c <= ' ' || c == 0x7f {
			return "", "a post's url has a space or a control character in it"
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Opaque != "" {
		return "", "a post's url must be https:// with a host (no other scheme)"
	}
	return u.String(), ""
}
