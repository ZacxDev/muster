package mirrorhost

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/mirror"
)

// NO TEXT OF A SESSION LEAVES THE HOST CUT BEFORE IT IS REDACTED, through a real
// host and its real readers, for both runtimes.

// claudeRecords runs a host over a Claude Code transcript of records and
// returns every message its view was sent.
func claudeRecords(t *testing.T, records ...any) []mirror.Msg {
	t.Helper()
	return watchWhole(t, windowsBackendOf(statusClaudeWindow(claudeFile(t, records...), mirror.StatusIdle, 1)), "work", "@1")
}

func claudeFile(t *testing.T, records ...any) string {
	t.Helper()
	var b strings.Builder
	for _, r := range records {
		j, err := json.Marshal(r)
		must(t, err)
		b.Write(append(j, '\n'))
	}
	path := filepath.Join(t.TempDir(), "g1.jsonl")
	must(t, os.WriteFile(path, []byte(b.String()), 0o600))
	return path
}

func windowsBackendOf(w ...WindowInfo) *windowsBackend { return &windowsBackend{windows: w} }

// openCodeRecords is claudeRecords for an opencode session of messages.
func openCodeRecords(t *testing.T, messages ...map[string]any) []mirror.Msg {
	t.Helper()
	const sid = "ses_fixtureCut"
	srv, src := ocServer(t, map[string]string{sid: "Cut fixture"})
	for _, m := range messages {
		srv.PutMessage(sid, m)
	}
	streamUp(t, srv, src)
	return watchWhole(t, NoShrink(ocBackend{windowsBackendOf(ocWindowInfo(src, "OC | Cut fixture")), src}), "o", "@7")
}

func watchWhole(t *testing.T, b Backend, session, window string) []mirror.Msg {
	t.Helper()
	d := newDrivenMuster(t)
	d.run(t, b, nil, true)
	d.send(t, mirror.Msg{Type: mirror.TypeWatch, ID: 4, Session: session, Window: window})
	// Not waitUntil: under -race on a busy machine a view of the guard's
	// records takes longer than its 10 s.
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
		sent := d.of(mirror.TypeEvents)
		if slices.ContainsFunc(sent, func(m mirror.Msg) bool { return m.PromptIndex }) {
			return sent
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the prompt index")
		}
	}
}

type obj = map[string]any

func claudePrompt(text string) obj {
	return obj{"type": "user", "origin": obj{"kind": "human"}, "message": obj{"role": "user", "content": text}}
}

func claudeCall(id, tool string, input any) obj {
	return obj{"type": "assistant", "message": obj{"model": "m", "content": []any{obj{"type": "tool_use", "id": id, "name": tool, "input": input}}}}
}

func claudeResult(id string, content any) obj {
	return obj{"type": "user", "message": obj{"content": []any{obj{"type": "tool_result", "tool_use_id": id, "content": content}}}}
}

func ocResult(id, name string, input obj, output string) obj {
	return obj{"type": "tool", "id": id, "name": name, "time": obj{"created": 1},
		"state": obj{"status": "completed", "input": input, "content": []any{obj{"type": "text", "text": output}}}}
}

// cutAt is s as a field of max bytes holds it.
func cutAt(s string, max int) string {
	if len(s) <= max {
		return s
	}
	n := max - len("…")
	for !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func TestASecretAcrossACutIsRedacted(t *testing.T) {
	token := "gh" + "p_" + strings.Repeat("a1B2", 9)
	for _, c := range []struct {
		name string
		text string // its secret goes on past 30 characters
		want string
	}{
		{"a quoted password", "--password 'correct horse battery staple' app", "--password «redacted» app"},
		{"a URL's credentials", "postgres://admin:hunter2hunter2hunter2@db.example.test/app", "postgres://«redacted»@db.example.test/app"},
		{"a token", "deploy --with this-key: " + token + " now", "deploy --with this-key: «redacted» now"},
		{"a token on the next line", "then export X=1 and do\n" + token + " now", "then export X=1 and do\n«redacted» now"},
	} {
		// Each field's text puts the cut 30 characters into c.text.
		at := func(cut int, s string) string { return strings.Repeat("a", cut-31) + " " + s }
		first := func(s string) string { l, _, _ := strings.Cut(s, "\n"); return l }
		wantTarget := first(at(80, c.want))
		if r := []rune(wantTarget); len(r) > 80 {
			wantTarget = string(r[:79]) + "…"
		}
		wantField := cutAt(at(256, c.want), 256)
		wantOutput := cutAt(at(4096, c.want), 4096)
		wantIndex := cutAt(first(at(240, c.want)), 240)
		filler := strings.Repeat("b", 3000) // an input too big to be sent whole

		check := func(t *testing.T, msgs []mirror.Msg) {
			t.Helper()
			var target, field, output, index string
			for _, m := range msgs {
				for _, e := range m.Events {
					switch {
					case e.Kind == cctranscript.KindToolCall && e.ToolID == "t1":
						target = e.Target
					case e.Kind == cctranscript.KindToolCall && e.ToolID == "t2":
						var in struct{ Note string }
						if err := json.Unmarshal([]byte(e.Input), &in); err != nil {
							t.Errorf("the input is not JSON any more: %v", err)
						}
						field = in.Note
						if e.Bytes < 3000+226 {
							t.Errorf("Bytes = %d, want the whole input's size", e.Bytes)
						}
					case e.Kind == cctranscript.KindToolResult && e.ToolID == "t1":
						output = e.Output
						if e.Bytes != len(at(4096, c.text)) {
							t.Errorf("Bytes = %d, want the whole output's %d", e.Bytes, len(at(4096, c.text)))
						}
					}
				}
				if m.PromptIndex && len(m.Prompts) == 1 {
					index = m.Prompts[0].Text
				}
			}
			for _, f := range []struct{ name, got, want string }{
				{"target", target, wantTarget}, {"input", field, wantField}, {"output", output, wantOutput}, {"prompt index", index, wantIndex},
			} {
				if f.got != f.want {
					t.Errorf("%s: …%q\nwant …%q", f.name, tailOf(f.got), tailOf(f.want))
				}
			}
		}
		t.Run("Claude Code/"+c.name, func(t *testing.T) {
			check(t, claudeRecords(t, claudePrompt(at(240, c.text)),
				claudeCall("t1", "Bash", obj{"command": at(80, c.text)}), claudeResult("t1", at(4096, c.text)),
				claudeCall("t2", "Write", obj{"file_path": "/w/x", "content": filler, "note": at(256, c.text)})))
		})
		t.Run("opencode/"+c.name, func(t *testing.T) {
			check(t, openCodeRecords(t, ocUser("msg_01", 1700000000001, at(240, c.text)),
				ocAssistant("msg_02", 5, ocResult("t1", "shell", obj{"command": at(80, c.text)}, at(4096, c.text)),
					ocResult("t2", "write", obj{"filePath": "/w/x", "content": filler, "note": at(256, c.text)}, "ok"))))
		})
	}
}

func tailOf(s string) string {
	if len(s) > 60 {
		return s[len(s)-60:]
	}
	return s
}

// An input of many fields is cut in the middle of its JSON, where the n of an
// escaped newline stands right before the token that follows it.
func TestATokenAfterAnEscapedNewlineInACutInputIsRedacted(t *testing.T) {
	token := "gh" + "p_" + strings.Repeat("a1B2", 9)
	input := obj{}
	for i := range 20 {
		input[fmt.Sprintf("f%02d", i)] = "X=1\n" + token + strings.Repeat(" c", 50)
	}
	for name, msgs := range map[string][]mirror.Msg{
		"Claude Code": claudeRecords(t, claudePrompt("go"), claudeCall("t1", "mcp__x__run", input)),
		"opencode":    openCodeRecords(t, ocUser("msg_01", 1700000000001, "go"), ocAssistant("msg_02", 5, ocResult("t1", "x_run", input, "ok"))),
	} {
		for _, m := range msgs {
			for _, e := range m.Events {
				if e.Kind == cctranscript.KindToolCall && (strings.Contains(e.Input, "a1B2") || !strings.HasPrefix(e.Input, `{"f00":"X=1\n«redacted» c c`) || len(e.Input) > cctranscript.MaxInput) {
					t.Errorf("%s: input %.120q… (%d bytes)", name, e.Input, len(e.Input))
				}
			}
		}
	}
}

// denseSecrets is a text of n bytes and more that is nearly all secrets, so
// that a cut anywhere in it, at any size, falls inside one: for one of phases,
// at least. A cut before the redactor leaves "hunter2" standing.
func denseSecrets(phase, n int, sep string) string {
	inside := "."
	if sep == splitSecrets {
		sep, inside = " ", "\n" // each goes on over several lines
	}
	unit := "--password 'hunter2" + strings.Repeat(inside+"hunter2", 6) + "'" + sep
	return strings.Repeat("x", phase) + sep + strings.Repeat(unit, n/len(unit)+1)
}

const splitSecrets = "split"

var densePhases = []int{0, 23, 46}

// TestNoTextIsShortenedBeforeItIsRedacted IS THE GUARD FOR A NEW SHORTENING:
// it names no cap and no function. Every kind of record is written with
// denseSecrets in every text it has, and nothing the host sends or keeps for
// sending may hold a piece of one. A cut added anywhere ahead of the redactor,
// from either end, at any size, leaves one.
func TestNoTextIsShortenedBeforeItIsRedacted(t *testing.T) {
	// One phase for each kind of text, not all nine pairs: they cost minutes
	// under -race. A cut that falls between two secrets in one falls inside
	// one in another.
	for i, sep := range []string{" ", "\n", splitSecrets} {
		for _, phase := range densePhases[i : i+1] {
			d := func(n int) string { return denseSecrets(phase, n, sep) }
			// Past the reach of each kind's cap, and no more: -race redacts
			// about 1 MiB a second of these. A message's cap is 32 KiB.
			text, long, short := d(52<<10), d(22<<10), d(150)
			many := obj{}
			for i := range 20 {
				many[fmt.Sprintf("f%02d", i)] = d(200)
			}
			question := []any{obj{"question": "Which?", "header": "H", "options": []any{obj{"label": "a", "description": "a"}, obj{"label": "b", "description": "b"}}}}
			transcript := []any{
				claudePrompt(text), claudePrompt(short), claudePrompt("<command-name>/x</command-name><command-args>" + long + "</command-args>"),
				obj{"type": "user", "origin": obj{"kind": "task-notification"}, "message": obj{"content": long}},
				obj{"type": "user", "message": obj{"content": "<task-notification><summary>" + long + "</summary><result>" + long + "</result></task-notification>"}},
				obj{"type": "user", "message": obj{"content": "<task-notification><result>" + long + "</result></task-notification>"}},
				obj{"type": "user", "message": obj{"content": "<local-command-stdout>" + long + "</local-command-stdout>"}},
				obj{"type": "user", "message": obj{"content": "<bash-input>" + long + "</bash-input><bash-stdout>" + long + "</bash-stdout>"}},
				obj{"type": "assistant", "message": obj{"model": "m", "content": []any{obj{"type": "text", "text": text}}}},
				obj{"type": "assistant", "isApiErrorMessage": true, "message": obj{"content": []any{obj{"type": "text", "text": text}}}},
				claudeCall("t1", "Bash", obj{"command": long}), claudeResult("t1", long),
				claudeCall("t2", "Bash", obj{"command": short, "description": short}), claudeResult("t2", []any{obj{"type": "text", "text": long}}),
				claudeCall("t3", "mcp__x__run", many),
				claudeCall("t4", "mcp__x__run", obj{"a": obj{"b": []any{short, long}}, "z": []any{short}}),
				claudeCall("t5", "Read", obj{"file_path": "/w/" + short}),
				obj{"type": "user", "message": obj{"content": []any{obj{"type": "tool_result", "tool_use_id": "t6", "content": short}}},
					"toolUseResult": obj{"questions": question, "answers": obj{"Which?": long}}},
				obj{"type": "queue-operation", "operation": "enqueue", "content": text},
			}
			sent := map[string]any{"the Claude Code view": claudeRecords(t, transcript...)}
			for i, last := range []any{claudeCall("w1", "Bash", obj{"command": long}), claudeCall("w2", "Read", obj{"file_path": "/w/" + short}),
				claudeCall("w3", "Bash", obj{"command": short, "x": long})} {
				said := obj{"type": "assistant", "message": obj{"model": "m", "content": []any{obj{"type": "text", "text": long}}}}
				sent[fmt.Sprintf("what a session waits on, call %d", i+1)] = new(pendingReader).of(claudeFile(t, claudePrompt("go"), said, last))
			}

			// A subagent's steps.
			parent := filepath.Join(t.TempDir(), "s1.jsonl")
			must(t, os.MkdirAll(filepath.Join(strings.TrimSuffix(parent, ".jsonl"), "subagents"), 0o755))
			must(t, os.Rename(claudeFile(t, claudeCall("t1", "Bash", obj{"command": long}), obj{"type": "assistant", "message": obj{"model": "m",
				"content": []any{obj{"type": "text", "text": long}}}}), filepath.Join(strings.TrimSuffix(parent, ".jsonl"), "subagents", "agent-a1.jsonl")))
			tail, err := ReadSubagentTail(parent, "a1")
			if err != nil || len(tail.Steps) != 2 {
				t.Fatalf("instrument check: %+v, %v", tail, err)
			}
			sent["a subagent's steps"] = tail

			failed := ocAssistant("msg_09", 9, ocText(long))
			failed["finish"], failed["error"] = "error", obj{"message": long}
			sent["the opencode view"] = openCodeRecords(t, ocUser("msg_01", 1700000000001, text),
				ocAssistant("msg_02", 5, ocText(text), ocResult("t1", "shell", obj{"command": long}, long), ocResult("t2", "x_run", many, short),
					ocResult("t3", "read", obj{"filePath": "/w/" + short}, "ok"), ocResult("t4", "x_run", obj{"a": []any{short, long}}, "ok")),
				obj{"id": "msg_03", "type": "synthetic", "text": long, "description": long, "time": obj{"created": 1}},
				obj{"id": "msg_04", "type": "system", "text": long, "time": obj{"created": 1}},
				obj{"id": "msg_05", "type": "skill", "name": long, "text": long, "time": obj{"created": 1}},
				obj{"id": "msg_06", "type": "shell", "status": "completed", "command": long, "time": obj{"created": 1}},
				obj{"id": "msg_07", "type": "idle", "outcome": "failed", "error": obj{"message": long}, "time": obj{"created": 1}}, failed)
			title := AgentPane{OpenCode: &OpenCodePane{}}
			title.OpenCode.Match.Title = long
			notice := []cctranscript.Line{{Events: []cctranscript.Event{openCodeMatchedNotice(title, false)}}}
			redactLines(notice)
			sent["the opencode session's title"] = notice
			sent["the title of another opencode session"] = TitleMismatchWarning(long)
			sent["an opencode dispatch's last lines"] = openCodeOutcome(t, long)

			for where, v := range sent {
				b, err := json.Marshal(v)
				must(t, err)
				if len(b) < 20 {
					t.Errorf("instrument check: %s is %s", where, b)
				}
				if i := strings.Index(string(b), "hunter2"); i >= 0 {
					t.Errorf("%s (phase %d, %q) holds a cut secret: …%s…", where, phase, sep, b[max(0, i-90):min(len(b), i+30)])
				}
			}
		}
	}
}

// openCodeOutcome is what the host reports of a dispatched opencode session
// whose final reply is text.
func openCodeOutcome(t *testing.T, text string) map[string]mirror.WindowOutcome {
	t.Helper()
	const sid = "ses_fixtureEnd"
	srv, src := ocServer(t, map[string]string{sid: "End"})
	srv.PutMessage(sid, ocAssistant("msg_01", 5, ocText(text)))
	return src.dispatchOutcomes([]WindowInfo{ocDispatchWindow("@61", sid, mirror.StatusIdle, 61)})
}

// A message queued in Claude Code is matched with the prompt it became by its
// text: redacted and cut alike, the two still match.
func TestAQueuedMessageWithASecretStillLeavesTheQueue(t *testing.T) {
	text := denseSecrets(0, 60<<10, " ")
	enqueue := func(s string) obj { return obj{"type": "queue-operation", "operation": "enqueue", "content": s} }
	msgs := claudeRecords(t, claudePrompt("go"), enqueue("first, still waiting"), enqueue(text), obj{"type": "queue-operation", "operation": "dequeue"}, claudePrompt(text))
	var queued []string
	for _, m := range msgs {
		if m.QueuedList {
			queued = m.Queued
		}
	}
	if !slices.Equal(queued, []string{"first, still waiting"}) {
		t.Errorf("still queued: %.80q", queued)
	}
}
