package ui

import (
	"strconv"
	"strings"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// SESSION MARKERS IN AN ASK CARD'S TEXT. The chief names a session in the
// question it asks as it does in its replies — [[session:<id>]] (session_card.go)
// — and the card drew the marker raw ("…is online: [[session:mirror:0e33…]]").
// Now the card resolves it as a reply does: by the server's index of the
// VIEWER's own sessions (AskCard.Sessions, internal/api askCardOf), never by
// the marker's words. A marker the index holds is the session's name; any
// other draws "a session" — no title looked up outside the viewer's own.
//
//   - In the card's BODY it is the session's inline card (a link that opens
//     the session, its status in words).
//   - In its TITLE — itself the link that opens the ask — it is the session's
//     name in a pill that is not a link (an <a> may not hold another).
//
// Every other byte is drawn as the title and body always were
// (HiddenFlagHTML). Only session markers are read here; [[ask:…]] and
// [[attention:…]] stay as written.

// askCardSessionAttr marks a resolved marker in a card's text, valued with
// the session's id; askCardSessionUnknownAttr one that did not resolve.
const (
	askCardSessionAttr        = "data-ask-card-session"
	askCardSessionUnknownAttr = "data-ask-card-session-unknown"
)

// AskSessionMarkerIDs is every session id the text's markers name, in order,
// each once: what the server resolves for the card (internal/api askCardOf).
func AskSessionMarkerIDs(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range chatCardMarkerRe.FindAllStringSubmatch(text, -1) {
		if m[1] == "session" && !seen[m[2]] {
			seen[m[2]] = true
			out = append(out, m[2])
		}
	}
	return out
}

// askTextPlain is text with each session marker as the words the card draws
// for it (an accessible name's): the session's name, or "a session".
func askTextPlain(text string, sessions map[string]SessionCard) string {
	return chatCardMarkerRe.ReplaceAllStringFunc(text, func(m string) string {
		sm := chatCardMarkerRe.FindStringSubmatch(m)
		if sm[1] != "session" {
			return m
		}
		if c, ok := sessions[sm[2]]; ok && c.Href != "" {
			return plainOr(c.Title, sessionCardUnknown)
		}
		return sessionCardUnknown
	})
}

// askCardTextHTML is text drawn as the card draws its words, its session markers
// resolved from sessions: a link (inline card) when link, else a name pill.
func askCardTextHTML(text string, sessions map[string]SessionCard, link bool) string {
	ms := chatCardMarkerRe.FindAllStringSubmatchIndex(text, -1)
	if len(ms) == 0 {
		return HiddenFlagHTML(text)
	}
	var b strings.Builder
	from := 0
	for _, m := range ms {
		if text[m[2]:m[3]] != "session" {
			continue
		}
		b.WriteString(HiddenFlagHTML(text[from:m[0]]))
		from = m[1]
		b.WriteString(askCardSessionHTML(text[m[4]:m[5]], sessions, link))
	}
	b.WriteString(HiddenFlagHTML(text[from:]))
	return b.String()
}

// askCardSessionHTML is one session marker (session id) as a card draws it
// (askCardTextHTML): a link (inline card) when link, else a name pill; "a
// session" when sessions does not hold it.
func askCardSessionHTML(id string, sessions map[string]SessionCard, link bool) string {
	var b strings.Builder
	c, ok := sessions[id]
	switch {
	case !ok || c.Href == "":
		_ = Span(g.Attr(askCardSessionUnknownAttr, ""), g.Text(sessionCardUnknown)).Render(&b)
	case link:
		c.Address = "" // no ⓘ sheet inside a card's text
		_ = Span(g.Attr(askCardSessionAttr, id), sessionCardFormNode(c, "", SessionCardInline, "")).Render(&b)
	default:
		status := c.Status
		if sessionCardStatusWords[status] == "" {
			status = SessionCardIdle
		}
		_ = Span(g.Attr(askCardSessionAttr, id),
			Class(chatCardShellClass+" px-1.5 font-medium"),
			Span(g.Attr("aria-hidden", "true"), Class("mr-1 inline-block h-2 w-2 shrink-0 rounded-full "+sessionCardDotClass[status])),
			g.Text(plainOr(c.Title, sessionCardUnknown)),
		).Render(&b)
	}
	return b.String()
}

// askCardBlockHTML is a Block card's body (AskCard.Block): text as ask text
// (AskTextHTML: markdown, every hidden code point flagged) with each session
// marker its session's inline card, as askCardTextHTML draws it in a phrasing
// body. Each marker is swapped for a plain word token the renderer passes
// through untouched — one the text itself does not contain — and the token
// for the marker's card after rendering; the [[ask:…]] and [[attention:…]]
// markers stay as written.
func askCardBlockHTML(text string, sessions map[string]SessionCard) string {
	ms := chatCardMarkerRe.FindAllStringSubmatchIndex(text, -1)
	if len(ms) == 0 {
		return AskTextHTML(text)
	}
	prefix := "askcardsession"
	for strings.Contains(text, prefix) {
		prefix += "z"
	}
	var b strings.Builder
	var cards []string
	from := 0
	for _, m := range ms {
		if text[m[2]:m[3]] != "session" {
			continue
		}
		b.WriteString(text[from:m[0]])
		from = m[1]
		b.WriteString(prefix + strconv.Itoa(len(cards)) + "q")
		cards = append(cards, askCardSessionHTML(text[m[4]:m[5]], sessions, true))
	}
	b.WriteString(text[from:])
	out := AskTextHTML(b.String())
	for i := len(cards) - 1; i >= 0; i-- {
		out = strings.Replace(out, prefix+strconv.Itoa(i)+"q", cards[i], 1)
	}
	return out
}
