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
//   - a line that is raw JSON (alone or after one label word, `target
//     {"kind":…}`) or a file path alone goes to Details, as written.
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

// askPathLine is a file path alone: absolute, or relative with a directory
// and an extension.
var askPathLine = regexp.MustCompile(`^(?:/[^\s/]+(?:/[^\s/]*)+|[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+\.[A-Za-z0-9]{1,8})$`)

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
	for _, line := range strings.Split(body, "\n") {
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

// askMachineLine reports whether line is a machine part: raw JSON (an object
// or an array, alone or after one label word) or a file path alone.
func askMachineLine(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	rest := askMachineLabel.ReplaceAllString(t, "")
	if (strings.HasPrefix(rest, "{") || strings.HasPrefix(rest, "[")) && json.Valid([]byte(rest)) {
		return true
	}
	return askPathLine.MatchString(rest)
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
