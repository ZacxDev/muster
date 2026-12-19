package api

import (
	"encoding/json"
	"regexp"
	"strings"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S ASK, AS ITS CHAT TAB'S CARD SAYS IT (officer_chat_asks.go)
//
// The card is for a person, not a machine: its title in plain words, its body
// as text, and the machine parts folded behind "Details" (ui.AskCard.Block,
// .Machine). officerAskFace restructures what the ask says — it never
// renders or escapes anything: the card draws the body through THE ask-text
// renderer (ui.AskTextHTML: markdown, hidden code points flagged) and the
// machine parts verbatim (ui.HiddenFlagHTML).
//
//   - an escalation filed before asks carried the officer's own question
//     (#1204) is headed "Officer <id> escalated item <n> (<kind> <key>) to
//     you:" and ends with the answer mechanics: its title becomes what the
//     item is, in words ("It handed you a reply to one of your posts"), the
//     item's number, kind and key go to Details, the mechanics are dropped;
//   - a marked block an officer quoted (<<<BODY … BODY>>>) is a quote;
//   - a line that is a raw JSON OBJECT (alone or after one label word,
//     `target {"kind":…}`), or an array holding one, or an absolute file path
//     alone, goes to Details, as written. 🔴 NOT a short list (`Tags: ["#ai",
//     "#tools"]`, `Options [1, 2]`), a relative path or a domain
//     (`src/main.go`, `example.com/launch.html`), or a fraction (`1/2.5`):
//     those are what the officer is telling its owner, and stay. A fenced
//     block (``` or ~~~) is the officer's own and is never touched.
// ---------------------------------------------------------------------------

// askFace is a card's title, body and machine parts.
type askFace struct {
	Title, Body, Machine string
}

// legacyEscalationHead is the head line an escalation's ask carried before
// #1204: the officer, the item's number, its kind and its subject key.
var legacyEscalationHead = regexp.MustCompile(`^Officer \S+ escalated item ([0-9]+) \((\S+)(?: ([^)]*))?\) to you:?$`)

// legacyEscalationTail is the answer mechanics that ended it.
const legacyEscalationTail = "Answer to send the item back to the officer with your answer; dismiss it to leave the item escalated."

// askMarkedBlock is one marked block: <<<NAME, its text, NAME>>> (the name
// read back by askMarkedBlocks: RE2 has no back-reference).
var askMarkedBlock = regexp.MustCompile(`(?s)<<<([A-Z][A-Z0-9_]{0,31})[ \t]*\n?(.*?)\n?[ \t]*([A-Z][A-Z0-9_]{0,31})>>>`)

// askMachineLabel is one label word before a line's JSON or path
// ("target", "ref:", "file =").
var askMachineLabel = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,40}[:=]?[ \t]+`)

// askPathLine is an absolute file path alone: at least two segments, the
// first a name (not a number: "/2.5" is no path).
var askPathLine = regexp.MustCompile(`^/[A-Za-z_.][^\s/]*(?:/[^\s/]*)+$`)

// officerAskFace is an ask's card title and body (as askCardOf drew them) as
// its officer's Chat tab says them (see above).
func officerAskFace(title, body string) askFace {
	f := askFace{Title: title}
	var machine []string
	if m := legacyEscalationHead.FindStringSubmatch(strings.TrimSpace(title)); m != nil {
		f.Title = "It handed you " + lowerFirstWord(itemKindWords(m[2]))
		head := "Item " + m[1] + " · " + m[2]
		if k := strings.TrimSpace(m[3]); k != "" {
			head += " · " + k
		}
		machine = append(machine, head)
	}
	body = strings.ReplaceAll(body, "\r\n", "\n")
	if strings.HasSuffix(strings.TrimSpace(body), legacyEscalationTail) {
		body = strings.TrimSuffix(strings.TrimSpace(body), legacyEscalationTail)
	}
	body = askMarkedBlocks(body)
	var keep []string
	fence := ""
	for _, line := range strings.Split(body, "\n") {
		// a fenced block is the officer's own, kept whatever it holds: from
		// its opening fence to a closing one (the same character, at least
		// as long, alone on its line)
		f := askFenceOf(line)
		if fence != "" {
			if f != "" && f[0] == fence[0] && len(f) >= len(fence) && strings.TrimSpace(line) == f {
				fence = ""
			}
			keep = append(keep, line)
			continue
		}
		if f != "" {
			fence = f
			keep = append(keep, line)
			continue
		}
		// a quoted line is the officer's quote, kept whatever it holds
		quote := strings.HasPrefix(line, ">")
		if !quote && askMachineLine(line) {
			machine = append(machine, strings.TrimSpace(line))
			continue
		}
		keep = append(keep, line)
	}
	f.Body = strings.TrimSpace(collapseBlankLines(strings.Join(keep, "\n")))
	f.Machine = strings.Join(machine, "\n")
	return f
}

// askMarkedBlocks is s with each marked block (askMarkedBlock) whose two
// names agree as a quote of its text, on lines of its own; one never closed
// (no ">>>" after it) quotes the rest of s.
func askMarkedBlocks(s string) string {
	s = askMarkedBlock.ReplaceAllStringFunc(s, func(m string) string {
		p := askMarkedBlock.FindStringSubmatch(m)
		if p[1] != p[3] {
			return m
		}
		return "\n" + askQuote(p[2]) + "\n"
	})
	if i := strings.Index(s, "<<<"); i >= 0 && !strings.Contains(s[i:], ">>>") {
		rest := s[i+3:]
		name := strings.TrimLeft(rest, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_")
		if len(name) < len(rest) && (name == "" || name[0] == '\n' || name[0] == ' ' || name[0] == '\t') {
			s = s[:i] + "\n" + askQuote(strings.TrimLeft(name, " \t\n"))
		}
	}
	return s
}

// askQuote is text as a markdown quote: each line after "> ".
func askQuote(text string) string {
	lines := strings.Split(strings.Trim(text, "\n"), "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			lines[i] = ">"
			continue
		}
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

// askFenceOf is line's code fence (its run of three or more backticks or
// tildes, indented at most three spaces), "" when it opens none.
func askFenceOf(line string) string {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 || len(t) < 3 || (t[0] != '`' && t[0] != '~') {
		return ""
	}
	n := len(t) - len(strings.TrimLeft(t, t[:1]))
	if n < 3 {
		return ""
	}
	return t[:n]
}

// askMachineLine reports whether line is a machine part: a raw JSON object,
// or an array holding one (alone or after one label word), or an absolute
// file path alone. A list of plain values is not.
func askMachineLine(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	rest := askMachineLabel.ReplaceAllString(t, "")
	if strings.HasPrefix(rest, "{") || strings.HasPrefix(rest, "[") {
		var v any
		if json.Unmarshal([]byte(rest), &v) == nil {
			return askJSONHasObject(v)
		}
		return false
	}
	return askPathLine.MatchString(rest)
}

// askJSONHasObject reports whether v (decoded JSON) is a non-empty object or
// an array holding one.
func askJSONHasObject(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		return len(x) > 0
	case []any:
		for _, e := range x {
			if askJSONHasObject(e) {
				return true
			}
		}
	}
	return false
}

// collapseBlankLines is s with every run of blank lines cut to one.
func collapseBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	out := lines[:0]
	blank := false
	for _, l := range lines {
		b := strings.TrimSpace(l) == ""
		if b && blank {
			continue
		}
		blank = b
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}
