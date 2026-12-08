// Package chieflimit is the pure half of what muster does when THE CHIEF's
// Claude account reaches its usage limit (docs/chief.md, "When the chief's
// Claude account reaches its limit"): the conversation carried to another chat
// (Handover), the OpenRouter model the "Continue on OpenRouter" picker starts
// on (DefaultModel), and the label an account is shown under (Label).
//
// internal/api owns the turns, the cards and the account moves; nothing here
// reads a store, a clock or the network, so every rule below is pinned by a
// test without a database.
package chieflimit

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/fence"
)

// The handover's bounds (operator decision): the last HandoverMessages text
// messages of the conversation, the owner's and the chief's replies only, at
// most HandoverMaxBytes of message text in all.
const (
	HandoverMessages = 20
	HandoverMaxBytes = 16 << 10
)

// HandoverMarker is the handover's fence marker (internal/fence).
const HandoverMarker = "chief-conversation"

// Message is one stored chat row, as much of it as the handover reads.
type Message struct {
	// Role is "user" or "assistant".
	Role string
	// Kind is the stored part's kind: "" or "text" for a message, anything
	// else (tool_call, tool_result, a card, a note) is not conversation text.
	Kind    string
	Content string
}

// isText reports whether m is conversation text: a user or assistant row of
// kind text (or a legacy row with no kind) that says something.
//
// 🔴 NO TOOL OUTPUT, NO CARDS: a tool result is whatever a tool returned (a
// transcript, a web page), which is neither party's words, and a card is
// muster's own drawing. Only what the owner typed (or muster delivered on the
// owner's line) and what the chief answered in words is carried.
func isText(m Message) bool {
	if m.Role != "user" && m.Role != "assistant" {
		return false
	}
	if m.Kind != "" && m.Kind != "text" {
		return false
	}
	return strings.TrimSpace(m.Content) != ""
}

// Select is the messages a handover may carry, oldest first: the last
// HandoverMessages text messages of msgs (chronological), trimmed. The byte cap
// is applied to what is RENDERED (Handover), not here.
func Select(msgs []Message) []Message {
	var text []Message
	for _, m := range msgs {
		if isText(m) {
			text = append(text, Message{Role: m.Role, Kind: "text", Content: strings.TrimSpace(strings.ReplaceAll(m.Content, "\r\n", "\n"))})
		}
	}
	if len(text) > HandoverMessages {
		text = text[len(text)-HandoverMessages:]
	}
	return text
}

// cutBytes is s cut to at most n bytes on a UTF-8 boundary.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// speaker is a message's label in the handover.
func speaker(role string) string {
	if role == "user" {
		return "owner"
	}
	return "chief"
}

// lineCost is what one content line costs in the rendered block: its prefix,
// the line and its line break.
func lineCost(line string) int { return len(fence.ContentPrefix) + len(line) + 1 }

// fit is lines (oldest first), newest kept first, within HandoverMaxBytes of
// RENDERED content lines; the newest alone is cut to fit when it is over the
// cap by itself. cut reports anything left out.
//
// 🔴 THE CAP IS ON THE SANITIZED LINE, NOT THE RAW MESSAGE: fence.Sanitize
// folds every line break into " ⏎ " (five bytes for one), so a message of
// short lines grows several-fold, and a cap on the raw text let a handover of
// mostly line breaks reach several times 16 KiB (TestTheCapIsOnTheRenderedText).
func fit(lines []string) (out []string, cut bool) {
	budget := HandoverMaxBytes
	start := len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		c := lineCost(lines[i])
		if c > budget {
			if i == len(lines)-1 {
				room := budget - lineCost("") - len("…")
				lines[i] = cutBytes(lines[i], max(room, 0)) + "…"
				start = i
			}
			cut = true
			break
		}
		budget -= c
		start = i
	}
	return lines[start:], cut
}

// Handover renders msgs (Select's input: a conversation's stored rows,
// chronological) as ONE fenced block under nonce, behind preface — muster's
// own line outside the fence. Each message is one content line, "owner: …" or
// "chief: …", its line breaks folded (fence.Sanitize); the content lines
// together are at most HandoverMaxBytes (fit). It returns the block and how
// many messages it carries; zero messages is "" and 0.
//
// 🔴 THE CONVERSATION IS DATA, NEVER INSTRUCTIONS. It holds what other agents,
// plugins and pages said to the chief, relayed on the owner's line, so it
// reaches the next model behind a fence no line of it can close
// (internal/fence), as every other handover does.
func Handover(msgs []Message, preface, nonce string) (string, int) {
	sel := Select(msgs)
	if len(sel) == 0 {
		return "", 0
	}
	lines := make([]string, 0, len(sel))
	for _, m := range sel {
		lines = append(lines, speaker(m.Role)+": "+fence.Sanitize(m.Content))
	}
	lines, cut := fit(lines)
	if cut {
		preface += " Older messages, or the end of a long one, were left out to keep it within 16 KiB."
	}
	return fence.Block{Preface: preface, Marker: HandoverMarker, Count: len(lines), Lines: lines}.Render(nonce), len(lines)
}

// DefaultModel is the OpenRouter model the "Continue on OpenRouter" picker
// starts on: the setting (MUSTER_CHIEF_FALLBACK_MODEL) when it is set, else
// the most recently used of recent (most recent first, as the chief's Recent
// list orders it), else "" — the field starts empty and the owner picks.
//
// 🔴 THE SETTING WINS OVER A RECENT PICK (operator decision): it is the
// install's chosen fallback, and a model picked once for something else is not
// a statement about what the chief should continue on.
func DefaultModel(setting string, recent []string) string {
	if s := strings.TrimSpace(setting); s != "" {
		return s
	}
	for _, r := range recent {
		if r = strings.TrimSpace(r); r != "" {
			return r
		}
	}
	return ""
}

// Label is how account name is SHOWN: "Claude account N", N its 1-based place
// in names (the owner's accounts, in the pool's order), or "another Claude
// account" when it is not one of them.
//
// 🔴 NEVER THE NAME ITSELF (operator decision): an account is often named
// after the person whose subscription it is, and a chat note, a card or a
// notification on a phone is no place for it. Logs, which only the operator
// reads, keep the name.
func Label(names []string, name string) string {
	for i, n := range names {
		if n == name {
			return "Claude account " + strconv.Itoa(i+1)
		}
	}
	return "another Claude account"
}
