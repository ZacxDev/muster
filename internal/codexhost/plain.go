package codexhost

import (
	"encoding/json"
	"slices"
	"strings"
)

// WHETHER A RUNNING COMMAND ASKS FOR NO MORE THAN ITS HOOK SAYS. Codex tells its
// PermissionRequest hook of a shell command that it asks to leave the sandbox
// ("require_escalated"), and nothing of the other thing one can ask for: more
// permissions inside it ("with_additional_permissions"; upstream codex-rs/core/src/
// tools/approvals.rs, rust-v0.180.0). Only the call in the session file says so.
//
// 🔴 THE CALL IS A SCRIPT THE MODEL WROTE, and JavaScript has no end of ways to make a
// call out of something that looks like another. So nothing is looked FOR here: the
// whole script must be of one small shape (plainScript), and any other is a no.
//
// Each script runs in a new isolate of its own (Codex's description of the tool), so
// one that ran before cannot have changed what these words mean.

// AsksPlainly reports whether command is one the session is running now, by a call
// that asks for no permission of its own, with nothing else running that cannot be
// read.
func (w *Follower) AsksPlainly(command string) bool {
	found := false
	for _, c := range w.f.calls {
		if !c.plain {
			return false
		}
		found = found || slices.Contains(c.commands, command)
	}
	return found
}

// plainFields are the arguments a plain call may give, by tool: none widens what the
// command may do. ("shell", "login" and "prefix_rule" are not here: the hook is not
// told of them either.)
var plainFields = map[string]string{
	"exec_command": " cmd workdir justification sandbox_permissions tty yield_time_ms max_output_tokens ",
	"write_stdin":  " session_id chars yield_time_ms max_output_tokens ",
}

// plainField reports whether a call of tool may give name the value (a string's text,
// or another literal as written).
func plainField(tool, name, value string) bool {
	return !strings.Contains(name, " ") && strings.Contains(plainFields[tool], " "+name+" ") && (name != "sandbox_permissions" || value == "use_default")
}

// plainCall is the commands a call runs, and whether it can be read and asks for no
// permission.
func plainCall(name, script, args string) (commands []string, plain bool) {
	if script != "" {
		return plainScript(script)
	}
	if name == "wait" {
		return nil, true // for a script, which is judged itself
	}
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(args), &m) != nil {
		return nil, false
	}
	for k, raw := range m {
		value := string(raw)
		_ = json.Unmarshal(raw, &value)
		if !plainField(name, k, value) {
			return nil, false
		}
	}
	var cmd string
	if name == "exec_command" && json.Unmarshal(m["cmd"], &cmd) == nil && cmd != "" {
		commands = []string{cmd}
	}
	return commands, true
}

// plainScript is the commands src runs, false unless the WHOLE of src is
//
//	script    = [ "// @exec: " printable ASCII "\n" ] statement { ( ";" | "\n" ) statement }
//	statement = call | "text(" value ")"
//	value     = call | "(" call ")" [ ".output" ]
//	call      = "await tools." ( "exec_command" | "write_stdin" ) "({" name ":" literal { "," name ":" literal } "})"
//
// with a literal a string (escapes of \n, \t and punctuation, no template with a value), a
// whole number, true or false, and names of plainFields, each once. Spaces, tabs and
// line feeds may stand between; no other character counts as space, no comment does,
// and nothing outside a string is not ASCII.
func plainScript(src string) ([]string, bool) {
	p := plainParser{s: src}
	if strings.HasPrefix(src, "// @exec:") {
		line, rest, ok := strings.Cut(src, "\n")
		if !ok || strings.ContainsFunc(line, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
			return nil, false
		}
		p.s = rest
	}
	for first := true; ; first = false {
		line, semi := p.space(), false
		for p.eat(";") {
			semi = true
			p.space()
		}
		if p.s == "" {
			return p.commands, !first
		}
		if !first && !line && !semi || !p.statement() {
			return nil, false
		}
	}
}

// plainParser reads a script from its start. Every method that reads a part is false
// when that part is not there, and the script is then given up whole.
type plainParser struct {
	s        string // what is left
	commands []string
}

// space skips spaces, and is true when a line ended among them.
func (p *plainParser) space() (line bool) {
	rest := strings.TrimLeft(p.s, " \t\n")
	line = strings.Contains(p.s[:len(p.s)-len(rest)], "\n")
	p.s = rest
	return line
}

func (p *plainParser) eat(s string) bool {
	rest, ok := strings.CutPrefix(p.s, s)
	if ok {
		p.s = rest
	}
	return ok
}

// all eats each of words, with any space before each.
func (p *plainParser) all(words ...string) bool {
	for _, w := range words {
		if p.space(); !p.eat(w) {
			return false
		}
	}
	return true
}

func (p *plainParser) statement() bool {
	if !p.eat("text") {
		return p.call()
	}
	if !p.all("(") {
		return false
	}
	p.space()
	if !p.eat("(") {
		return p.call() && p.all(")")
	}
	if p.space(); !p.call() || !p.all(")") {
		return false
	}
	p.space()
	p.eat(".output")
	return p.all(")")
}

func (p *plainParser) call() bool {
	if !p.eat("await ") || !p.all("tools", ".") {
		return false
	}
	p.space()
	tool := p.word()
	if plainFields[tool] == "" || !p.all("(", "{") {
		return false
	}
	seen := map[string]string{}
	for more := true; more; {
		p.space()
		name := p.word()
		if name == "" {
			name, _ = p.str()
		}
		if _, twice := seen[name]; name == "" || twice || !p.all(":") {
			return false
		}
		p.space()
		value, isString := p.str()
		if !isString {
			value = p.word()
			number := value != "" && strings.Trim(value, "0123456789") == ""
			if !number && value != "true" && value != "false" {
				return false
			}
		}
		if !plainField(tool, name, value) || name == "cmd" && !isString {
			return false
		}
		seen[name] = value
		comma := p.all(",")
		p.space()
		if more = !strings.HasPrefix(p.s, "}"); more && !comma {
			return false
		}
	}
	if tool == "exec_command" {
		if seen["cmd"] == "" {
			return false
		}
		p.commands = append(p.commands, seen["cmd"])
	}
	return p.all("}", ")")
}

// word is the ASCII name or number p is at, "" for none.
func (p *plainParser) word() string {
	n := 0
	for n < len(p.s) && p.s[n] < 0x80 && p.s[n] != '$' && wordByte(p.s[n]) {
		n++
	}
	w := p.s[:n]
	p.s = p.s[n:]
	return w
}

// str is the string p is at, read exactly; false when there is none, or it cannot be:
// nothing else a call may hold starts with a quote, so the script is then given up.
func (p *plainParser) str() (string, bool) {
	if p.s == "" || !strings.ContainsRune("\"'`", rune(p.s[0])) {
		return "", false
	}
	quote := rune(p.s[0])
	var b strings.Builder
	escaped := false
	for i, r := range p.s[1:] {
		switch {
		case escaped:
			switch {
			case r == 'n':
				b.WriteByte('\n')
			case r == 't':
				b.WriteByte('\t')
			case r > ' ' && r < 0x7f && !wordByte(byte(r)) || r == '$':
				b.WriteRune(r) // punctuation stands for itself
			default:
				return "", false
			}
			escaped = false
		case r == '\\':
			escaped = true
		case r == quote:
			p.s = p.s[1+i+1:]
			return b.String(), true
		case r < 0x20 && r != '\t' && !(r == '\n' && quote == '`'), r == 0x2028, r == 0x2029, r == 0xfffd,
			quote == '`' && r == '$' && strings.HasPrefix(p.s[1+i+1:], "{"): // a value in it
			return "", false
		default:
			b.WriteRune(r)
		}
	}
	return "", false
}
