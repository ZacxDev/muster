package opencodehost

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// RENDERING (docs/design/opencode.md): an opencode message becomes the
// rendered view's own events, so the page draws an opencode session with the
// Claude Code view's components.
//
//	user (text)                       → prompt (Line and PromptAt = its
//	                                    time.created, Unix ms: how recent a
//	                                    message the person typed is)
//	assistant text                    → text, once the item is FINAL (TextAt
//	                                    = its message's time.created)
//	assistant reasoning               → nothing: thinking is never drawn
//	                                    (cctranscript's rule; it may be opaque)
//	assistant tool, running or later  → tool_call: the tool's name, its target
//	                                    (the file, the command) and its input
//	assistant tool, completed / error → tool_result: ok or not, and its output
//	                                    (toolOutput)
//	assistant finish error            → error
//	idle, outcome failed              → error; interrupted → notice
//	synthetic, system, skill, shell,
//	  compaction, a switch            → notice naming it
//	a type this does not know         → notice naming it, never the person's
//	                                    bubble
//
// 🔴 WHAT IS EMITTED NEVER CHANGES. The view's protocol appends (or starts
// over), and an assistant message is rewritten in place while it streams. So
// each event has a KEY, and an event is rendered only once it is final: a
// text item when a later item exists or the message is complete; a tool call
// once its input is parsed (running), its result once it has one. The tail
// sends each key once, and starts over if a key's event ever changes.
//
// The fields are capped here (cctranscript's caps) by the caller's Shortener,
// which redacts each BEFORE it is cut (internal/mirrorhost's hostText).

// Keyed is one event of a message and its key within the message.
type Keyed struct {
	Key   string
	Event cctranscript.Event
}

// Render is m's settled events, in order.
func Render(m Message, c cctranscript.Shortener) []Keyed {
	switch m.Type {
	case "user":
		if strings.TrimSpace(m.Text) == "" {
			return nil
		}
		return []Keyed{{"u", cctranscript.Event{Kind: cctranscript.KindPrompt, Text: c.Text(m.Text, cctranscript.MaxText),
			Line: int64(m.Time.Created), PromptAt: int64(m.Time.Created)}}}
	case "assistant":
		return renderAssistant(m, c)
	case "idle":
		switch m.Outcome {
		case "failed":
			return []Keyed{{"i", cctranscript.Event{Kind: cctranscript.KindError, Text: c.Text(errorText(m.Error, "The turn failed."), cctranscript.MaxText)}}}
		case "interrupted":
			return []Keyed{notice(c, "i", "turn interrupted", "")}
		}
		return nil
	case "synthetic":
		return []Keyed{notice(c, "n", labelled(c, "synthetic", m.Description, m.Text), m.Text)}
	case "system":
		return []Keyed{notice(c, "n", labelled(c, "system", m.Description, m.Text), m.Text)}
	case "skill":
		return []Keyed{notice(c, "n", labelled(c, "skill", m.Name, ""), m.Text)}
	case "shell":
		if m.Status == "" || m.Status == "running" {
			return nil
		}
		return []Keyed{notice(c, "n", "shell "+m.Status+": "+c.Line(m.Command), "")}
	case "compaction":
		if m.Status != "" && m.Status != "completed" && m.Status != "failed" {
			return nil
		}
		return []Keyed{notice(c, "n", "compaction", "")}
	case "agent-switched", "agent-selected":
		return []Keyed{notice(c, "n", "agent switched", "")}
	case "model-switched", "model-selected":
		return []Keyed{notice(c, "n", "model switched", "")}
	case "location-switched":
		return []Keyed{notice(c, "n", "moved to another directory", "")}
	case "":
		return nil
	}
	// 🔴 An unknown type is a notice naming it — never the person's bubble.
	return []Keyed{notice(c, "n", c.Text(m.Type, 64), "")}
}

func renderAssistant(m Message, sh cctranscript.Shortener) []Keyed {
	var out []Keyed
	complete := m.Time.Completed > 0 || m.Finish != ""
	for i, c := range m.Content {
		final := complete || i < len(m.Content)-1
		switch c.Type {
		case "text":
			if final && strings.TrimSpace(c.Text) != "" {
				// TextAt: the message's time.created, which never changes, so
				// the event does not either (see above).
				out = append(out, Keyed{"t" + strconv.Itoa(i), cctranscript.Event{Kind: cctranscript.KindText, Text: sh.Text(c.Text, cctranscript.MaxText),
					TextAt: int64(m.Time.Created)}})
			}
		case "tool":
			if c.ID == "" || c.Name == "" {
				continue
			}
			id := cctranscript.Cap(c.ID, 128)
			switch c.State.Status {
			case "running", "completed", "error":
			default:
				continue // streaming: its input is not parsed yet
			}
			out = append(out, Keyed{"c:" + c.ID, cctranscript.Event{Kind: cctranscript.KindToolCall, ToolID: id,
				Tool: cctranscript.Cap(c.Name, 128), Target: sh.Target(c.Name, string(c.State.Input), targetKeys[c.Name]...),
				Input: sh.Input(string(c.State.Input)), Bytes: len(c.State.Input)}})
			if c.State.Status != "running" {
				text, size := toolOutput(c.State)
				out = append(out, Keyed{"r:" + c.ID, cctranscript.Event{Kind: cctranscript.KindToolResult, ToolID: id, OK: c.State.Status == "completed",
					Output: sh.Text(text, cctranscript.MaxOutput), Bytes: size}})
			}
		}
	}
	if complete && (m.Finish == "error" || hasError(m.Error)) {
		out = append(out, Keyed{"e", cctranscript.Event{Kind: cctranscript.KindError, Text: sh.Text(errorText(m.Error, "The turn failed."), cctranscript.MaxText)}})
	}
	return out
}

// toolOutput is a finished tool call's output as the Claude Code view words
// one (cctranscript.Block.ResultText) — a failure's message, then its text
// items, a file as "[image]" or "[file]" — and its uncapped size
// (Event.Bytes), a file counted as cctranscript.ImageBytes counts an image. A
// file's data and name are never in the text.
func toolOutput(st ToolState) (text string, size int) {
	var out []string
	if msg := errorText(st.Error, ""); st.Status == "error" && msg != "" {
		out, size = append(out, msg), len(msg)
	}
	for _, c := range st.Content {
		switch c.Type {
		case "text":
			out, size = append(out, c.Text), size+len(c.Text)
		case "file":
			label, data := "[file]", ""
			if strings.HasPrefix(c.Mime, "image/") {
				label = "[image]"
				if strings.HasPrefix(c.URI, "data:") {
					_, data, _ = strings.Cut(c.URI, ",")
				}
			}
			out, size = append(out, label), size+cctranscript.ImageBytes(data)
		}
	}
	return strings.Join(out, "\n"), size
}

// targetKeys is, per opencode tool, the input field that names what the call
// acts on (opencode's tools at 6ec5682: shell, read, edit, write, grep, glob,
// webfetch, websearch, patch, skill, subagent, question, …). A tool not
// listed falls back to cctranscript.ToolTarget's own keys.
var targetKeys = map[string][]string{
	"shell":     {"command"},
	"read":      {"filePath", "path"},
	"edit":      {"filePath", "path"},
	"write":     {"filePath", "path"},
	"patch":     {"filePath", "path"},
	"grep":      {"pattern"},
	"glob":      {"pattern"},
	"webfetch":  {"url"},
	"websearch": {"query"},
	"skill":     {"name"},
	"subagent":  {"description"},
	"question":  {"header", "question"},
}

// notice is a notice event keyed key.
func notice(c cctranscript.Shortener, key, text, detail string) Keyed {
	return Keyed{key, cctranscript.Event{Kind: cctranscript.KindNotice, Notice: cctranscript.NoticeOpenCode,
		Text: c.Text(text, cctranscript.MaxTarget*4), Output: c.Text(detail, cctranscript.MaxOutput)}}
}

// labelled is "<kind>: <name>", or "<kind>: <first line of fallback>", or
// "<kind>".
func labelled(c cctranscript.Shortener, kind, name, fallback string) string {
	if l := firstLine(c.Text(name, cctranscript.MaxText)); l != "" {
		return kind + ": " + l
	}
	if l := firstLine(c.Text(fallback, cctranscript.MaxText)); l != "" {
		return kind + ": " + l
	}
	return kind
}

// hasError reports whether raw is a non-null error.
func hasError(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null"
}

// errorText is a structured error's message, else def.
func errorText(raw json.RawMessage, def string) string {
	var e struct {
		Message string `json:"message"`
		Data    struct {
			Message string `json:"message"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &e) == nil {
		if strings.TrimSpace(e.Message) != "" {
			return e.Message
		}
		if strings.TrimSpace(e.Data.Message) != "" {
			return e.Data.Message
		}
	}
	return def
}

// firstLine is s's first non-blank line, trimmed.
func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}
