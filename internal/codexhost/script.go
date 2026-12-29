package codexhost

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// WHAT A SCRIPT GIVEN TO `exec` RUNS. The model writes JavaScript that calls
// tools (`await tools.exec_command({cmd: "…", justification: "…"})`), so the
// command a person is asked about is inside it. It is READ, never run: a command
// that is not a plain string there is said to be one, not guessed; and a script
// this cannot read names none.

// step is one tool call in a script.
type step struct {
	text  string // the command, or another tool's name; "" when it is not a plain string
	why   string // the reason given in that same call
	other bool   // not a command
}

// describe is what the steps run, in one line, and the reason given for it. A
// reason belongs to its own command: with several steps, which one is waiting is
// not known, so none is given.
func describe(steps []step, clean cleaner) (line, why string) {
	switch len(steps) {
	case 0:
		return "", ""
	case 1:
		return clean.line(steps[0].text), clean(steps[0].why)
	}
	parts := make([]string, 0, len(steps))
	for _, s := range steps {
		t := clean.line(s.text)
		if t == "" {
			t = "a command"
		}
		parts = append(parts, t)
	}
	return clean.line(fmt.Sprintf("%d in one script: %s", len(steps), strings.Join(parts, "; "))), ""
}

// scriptSteps are the tool calls src makes, in order; none when it cannot be
// read to its end.
func scriptSteps(src string) []step {
	toks, ok := lex(src)
	if !ok {
		return nil
	}
	at := func(i int) token {
		if i < 0 || i >= len(toks) {
			return token{}
		}
		return toks[i]
	}
	type frame struct {
		open byte
		step int // the step whose arguments it holds, -1 for none
	}
	var (
		steps []step
		stack []frame
		next  = -1 // the step whose call is being opened
	)
	for i, t := range toks {
		switch {
		case t.is('(') || t.is('[') || t.is('{'):
			f := frame{open: t.text[0], step: next}
			if f.open == '{' && at(i-1).is('(') {
				f.step = stack[len(stack)-1].step
			}
			next = -1
			stack = append(stack, f)
			continue
		case t.is(')') || t.is(']') || t.is('}'):
			if len(stack) == 0 || closes[stack[len(stack)-1].open] != t.text[0] {
				return nil
			}
			stack = stack[:len(stack)-1]
			continue
		}
		if t.kind == tokWord && at(i+1).is('(') {
			if t.text == "exec_command" {
				steps, next = append(steps, step{}), len(steps)
				continue
			}
			if at(i-1).is('.') && at(i-2).text == "tools" {
				steps, next = append(steps, step{text: t.text, other: true}), len(steps)
				continue
			}
		}
		// A field of an object: `name: "value"`, or `name` alone (a variable).
		if len(stack) == 0 || stack[len(stack)-1].open != '{' || (t.kind != tokWord && t.kind != tokString) || !(at(i-1).is('{') || at(i-1).is(',')) {
			continue
		}
		short := at(i+1).is(',') || at(i+1).is('}')
		if !short && !at(i+1).is(':') || (t.text != "cmd" && t.text != "justification") {
			continue
		}
		f := &stack[len(stack)-1]
		if f.step < 0 {
			if t.text != "cmd" {
				continue // a reason before its command, in a call this does not know
			}
			steps, f.step = append(steps, step{}), len(steps)
		}
		v := ""
		if x := at(i + 2); !short && x.kind == tokString && (at(i+3).is(',') || at(i+3).is('}')) {
			v = x.text
		}
		if s := &steps[f.step]; t.text == "justification" {
			s.why = v
		} else if v != "" || !s.other {
			s.text, s.other = v, false
		}
	}
	if len(stack) > 0 {
		return nil
	}
	return steps
}

var closes = map[byte]byte{'(': ')', '[': ']', '{': '}'}

type token struct {
	kind int
	text string // a string's value; a word; one punctuation character
}

const (
	tokNone = iota
	tokWord
	tokString
	tokDynamic // a template with a value in it
	tokPunct
)

func (t token) is(c byte) bool { return t.kind == tokPunct && t.text[0] == c }

// lex is src as tokens, false when a string, a comment or a pattern in it does
// not end.
func lex(src string) ([]token, bool) {
	var out []token
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case strings.HasPrefix(src[i:], "//"):
			n := strings.IndexByte(src[i:], '\n')
			if n < 0 {
				return out, true
			}
			i += n
		case strings.HasPrefix(src[i:], "/*"):
			n := strings.Index(src[i+2:], "*/")
			if n < 0 {
				return nil, false
			}
			i += n + 4
		case c == '"' || c == '\'' || c == '`':
			v, plain, n := lexString(src[i:])
			if n == 0 {
				return nil, false
			}
			kind := tokString
			if !plain {
				kind = tokDynamic
			}
			out = append(out, token{kind, v})
			i += n
		case c == '/' && startsPattern(out):
			n := lexPattern(src[i:])
			if n == 0 {
				return nil, false
			}
			out = append(out, token{tokDynamic, ""})
			i += n
		case wordByte(c):
			j := i
			for j < len(src) && wordByte(src[j]) {
				j++
			}
			out = append(out, token{tokWord, src[i:j]})
			i = j
		default:
			out = append(out, token{tokPunct, src[i : i+1]})
			i++
		}
	}
	return out, true
}

func wordByte(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// startsPattern reports whether a '/' after toks begins a pattern, not a division.
func startsPattern(toks []token) bool {
	if len(toks) == 0 {
		return true
	}
	t := toks[len(toks)-1]
	return t.kind == tokPunct && !t.is(')') && !t.is(']') && !t.is('}') || t.kind == tokWord && t.text == "return"
}

// lexPattern is the length of the pattern s begins with, 0 when it does not end.
func lexPattern(s string) int {
	class := false
	for i := 1; i < len(s) && s[i] != '\n'; i++ {
		switch s[i] {
		case '\\':
			i++
		case '[':
			class = true
		case ']':
			class = false
		case '/':
			if !class {
				return i + 1
			}
		}
	}
	return 0
}

// lexString reads the string s begins with: its value with the escapes read,
// whether it is plain (a template with ${…} is not), and its length, 0 when it
// does not end.
func lexString(s string) (value string, plain bool, n int) {
	var b strings.Builder
	quote, plain := s[0], true
	for i := 1; i < len(s); {
		switch c := s[i]; {
		case c == quote:
			return b.String(), plain, i + 1
		case c == '\n' && quote != '`':
			return "", false, 0
		case c == '\\':
			if i+1 >= len(s) {
				return "", false, 0
			}
			r, size := lexEscape(s[i+1:])
			b.WriteString(r)
			i += 1 + size
		case quote == '`' && strings.HasPrefix(s[i:], "${"):
			plain = false
			depth := 1
			for i += 2; depth > 0; i++ {
				if i >= len(s) {
					return "", false, 0
				}
				switch s[i] {
				case '{':
					depth++
				case '}':
					depth--
				case '"', '\'', '`':
					_, _, n := lexString(s[i:])
					if n == 0 {
						return "", false, 0
					}
					i += n - 1
				}
			}
		default:
			b.WriteByte(c)
			i++
		}
	}
	return "", false, 0
}

// lexEscape is what the escape s (after its backslash) stands for, and its length.
func lexEscape(s string) (string, int) {
	hex := func(from, to int) (string, int) {
		if to <= len(s) {
			if v, err := strconv.ParseUint(s[from:to], 16, 32); err == nil {
				return string(rune(v)), to
			}
		}
		return s[:1], 1
	}
	switch s[0] {
	case 'n':
		return "\n", 1
	case 't':
		return "\t", 1
	case 'r':
		return "\r", 1
	case 'b', 'f', 'v', '0':
		return " ", 1
	case '\n':
		return "", 1
	case 'x':
		return hex(1, 3)
	case 'u':
		if end := strings.IndexByte(s, '}'); strings.HasPrefix(s, "u{") && end > 2 {
			if r, n := hex(2, end); n == end {
				return r, end + 1
			}
		}
		return hex(1, 5)
	}
	_, size := utf8.DecodeRuneInString(s)
	return s[:size], size
}
