package codexhost

import (
	"encoding/json"
	"slices"
)

// WHETHER A RUNNING COMMAND ASKS FOR NO MORE THAN ITS HOOK SAYS. Codex tells its
// PermissionRequest hook of a shell command that it asks to leave the sandbox
// ("require_escalated"), and nothing of the other thing one can ask for: more
// permissions inside it ("with_additional_permissions"; upstream codex-rs/core/src/
// tools/approvals.rs, rust-v0.180.0). Only the call in the session file says so.
//
// 🔴 THE CALL IS A SCRIPT THE MODEL WROTE, so its absence proves nothing by itself: a
// script can build the call out of pieces. The answer is yes only for a script in
// which every use of a tool is a plain call, written out, and the command is one of
// them (plainScript). Anything cleverer is a no.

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

// plainCall is the commands a call runs, and whether it can be read and asks for no
// permission.
func plainCall(name, script, args string) (commands []string, plain bool) {
	if script != "" {
		return plainScript(script)
	}
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(args), &m) != nil {
		return nil, args == ""
	}
	if _, more := m["additional_permissions"]; more {
		return nil, false
	}
	var sandbox, cmd string
	if raw, ok := m["sandbox_permissions"]; ok && (json.Unmarshal(raw, &sandbox) != nil || sandbox != "use_default") {
		return nil, false
	}
	if name == "exec_command" && json.Unmarshal(m["cmd"], &cmd) == nil && cmd != "" {
		commands = []string{cmd}
	}
	return commands, true
}

// notPlain are the words by which a script could reach a tool other than by its name.
var notPlain = map[string]bool{"eval": true, "Function": true, "globalThis": true, "Reflect": true, "Proxy": true, "constructor": true,
	"prototype": true, "__proto__": true, "import": true, "require": true, "this": true, "with": true, "setTimeout": true, "setInterval": true,
	"exec_command": true}

// plainScript is the commands src runs, false for a script that does more than call
// tools by name (`tools.exec_command({cmd: "…"})`) and work with what they return.
func plainScript(src string) ([]string, bool) {
	toks, ok := lex(src)
	if !ok {
		return nil, false
	}
	at := func(i int) token {
		if i < 0 || i >= len(toks) {
			return token{}
		}
		return toks[i]
	}
	var out []string
	for i := 0; i < len(toks); i++ {
		t, before := toks[i], at(i-1)
		switch {
		case t.kind == tokDynamic, // code inside a string, or a pattern, whose end is a guess
			t.is('\\'), t.is('/'), t.is('#'):
			return nil, false
		case t.is('[') && (before.kind == tokWord && before.text != "return" || before.kind == tokString || before.is(')') || before.is(']') || before.is('}')):
			return nil, false // a name looked up by a value
		case t.kind != tokWord:
		case t.text == "tools":
			if before.is('.') || !at(i+1).is('.') || at(i+2).kind != tokWord || !at(i+3).is('(') {
				return nil, false
			}
			i += 3
			if toks[i-1].text != "exec_command" {
				continue
			}
			cmd, end, ok := plainArguments(toks, i+1)
			if !ok {
				return nil, false
			}
			out, i = append(out, cmd), end
		case notPlain[t.text]:
			return nil, false
		}
	}
	return out, true
}

// plainArguments reads `{name: value, …})` from toks[i]: an object written out, each
// value a string, a number, true, false or a list of strings. It is the command, and
// where the closing parenthesis is; false for any other shape, and for a call that
// asks for a permission.
func plainArguments(toks []token, i int) (cmd string, end int, ok bool) {
	at := func(i int) token {
		if i >= len(toks) {
			return token{}
		}
		return toks[i]
	}
	if !at(i).is('{') {
		return "", 0, false
	}
	for i++; !at(i).is('}'); {
		key := at(i)
		if (key.kind != tokWord && key.kind != tokString) || !at(i+1).is(':') {
			return "", 0, false
		}
		i += 2
		value := at(i)
		switch {
		case value.kind == tokString, value.kind == tokWord && (value.text == "true" || value.text == "false" || value.text[0] >= '0' && value.text[0] <= '9'):
			i++
		case value.is('['):
			for i++; at(i).kind == tokString || at(i).is(','); i++ {
			}
			if !at(i).is(']') {
				return "", 0, false
			}
			i++
		default:
			return "", 0, false
		}
		switch key.text {
		case "cmd":
			if value.kind != tokString || cmd != "" {
				return "", 0, false
			}
			cmd = value.text
		case "additional_permissions":
			return "", 0, false
		case "sandbox_permissions":
			if value.kind != tokString || value.text != "use_default" {
				return "", 0, false
			}
		}
		if at(i).is(',') {
			i++
		} else if !at(i).is('}') {
			return "", 0, false
		}
	}
	return cmd, i + 1, cmd != "" && at(i+1).is(')')
}
