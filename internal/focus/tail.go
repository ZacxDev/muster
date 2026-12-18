package focus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// The BOUNDED TRANSCRIPT TAIL a refresh summarizes: the newest entries of the
// session's conversation, each capped, the whole capped. It is what is sent to
// the summarizer and what the fingerprint hashes: prompts and replies as they
// are (operator decision), a tool call as its name and file path only
// (ToolLine) — never its command, content or other arguments.
//
// 🔴 THE PERSON'S PROMPTS ARE ALWAYS IN IT. A busy session's newest 40 entries
// were measured at 52–70% tool lines spanning 18–50 minutes of work, so the
// prompt that switched the session to its current job was usually out of the
// window, and the summarizer named the old one. So: runs of tool lines are
// collapsed into one count line each, the person's last TailPinnedPrompts
// real prompts are kept even when older than the window, and prompts the
// harness or muster injected (InjectedPrompt) are never in it at all.
const (
	// MaxTailEntries bounds how many lines (prompts, replies, tool-run lines)
	// the window holds: the newest are kept. The pinned prompts come on top.
	MaxTailEntries = 40
	// TailPinnedPrompts is how many of the person's newest real prompts the
	// tail always holds, however old.
	TailPinnedPrompts = 3
	// MaxEntryBytes bounds one entry's text.
	MaxEntryBytes = 1 << 10
	// MaxTailBytes bounds the rendered tail. It is the summarizer's whole input.
	MaxTailBytes = 16 << 10
)

// Entry is one line of a session's conversation: who (Role: "user",
// "assistant", "tool") and what.
type Entry struct {
	Role string
	Text string
	// Cwd is the working directory the transcript recorded with this entry
	// (a mirrored prompt's), "" for none. Never rendered into the tail: it is
	// what LatestCwd reads.
	Cwd string
}

// injectedPromptMarkers are how a "user" entry the person did NOT type opens
// (after surrounding space and a single paste wrapper, which the CLI puts
// around a long paste, are removed): the ONE list of them. Each is text the
// harness or muster writes into a conversation as a user turn:
//
//   - a compaction summary, a loaded skill's body, a stop hook's feedback:
//     Claude Code's own (its transcript also flags these isMeta or
//     isCompactSummary, which internal/cctranscript drops before focus sees
//     them; the markers catch a source without the flags — a dispatched
//     agent's chat, another runtime, an older CLI);
//   - the harness's wrappers: a system reminder, a background task's
//     notification, a local command's caveat or output, another session's
//     agent message.
//
// 🔴 A block muster ROUTED into the session (internal/plugins
// RoutedPrefacePrefix: a relayed request, a task, a message) is NOT on this
// list: it is often the session's actual assignment, so it stays a user line
// of the tail (the seam test in internal/plugins pins that it is not
// filtered), and it counts toward the pinned prompts like one the person
// typed: a routed request is usually the owner's, relayed.
//
// A scheduled or cron prompt (an inbox auto-tick) carries no fixed text of
// its own: Claude Code writes it isMeta, so it is dropped upstream, not here.
var injectedPromptMarkers = []string{
	"This session is being continued from a previous conversation",
	"Base directory for this skill:",
	"Stop hook feedback:",
	"<system-reminder>",
	"<task-notification>",
	"<local-command-caveat>",
	"<local-command-stdout>",
	"<agent-message",
}

// InjectedPrompt reports whether text, a "user" entry's, is one the person did
// not type: it opens with one of injectedPromptMarkers.
func InjectedPrompt(text string) bool {
	if body, ok := cctranscript.UnwrapPastedContent(text); ok {
		text = body
	}
	text = strings.TrimSpace(text)
	for _, m := range injectedPromptMarkers {
		if strings.HasPrefix(text, m) {
			return true
		}
	}
	return false
}

// tailLine is one rendered line of the tail, and whether it is one of the
// person's real prompts (a pin candidate).
type tailLine struct {
	text  string
	human bool
}

// tailLines is entries as tail lines, oldest first: empty entries and
// injected prompts left out, each text capped at MaxEntryBytes, and every run
// of two or more consecutive tool entries ONE line counting the calls by tool
// (toolRunLine). A run of one stays the tool's own line.
func tailLines(entries []Entry) []tailLine {
	var out []tailLine
	var run []string
	flush := func() {
		switch len(run) {
		case 0:
		case 1:
			out = append(out, tailLine{text: "tool: " + run[0]})
		default:
			out = append(out, tailLine{text: toolRunLine(run)})
		}
		run = run[:0]
	}
	for _, e := range entries {
		text := oneLine(e.Text)
		if text == "" {
			continue
		}
		role := oneLine(e.Role)
		if role == "user" && InjectedPrompt(e.Text) {
			continue
		}
		text = clampEntry(text)
		if role == "tool" {
			run = append(run, text)
			continue
		}
		flush()
		out = append(out, tailLine{text: role + ": " + text, human: role == "user" && !isOpener(text)})
	}
	flush()
	return out
}

// clampEntry is text (one line, oneLine's) cut to at most MaxEntryBytes bytes
// before its cut mark: on a rune boundary and — when the cut falls inside a
// word (a letter or digit follows it) and a space falls in the second half of
// what is kept — at that last space, then trailing space and punctuation
// removed and "…" appended. Text within the bound is
// unchanged.
//
// 🔴 ON A WORD BOUNDARY, NOT MID-WORD. It used to cut at byte MaxEntryBytes
// wherever that fell, so a name the line carried could end the line as
// "… and rol…": a fragment the summarizer could copy as a title. Cut at a
// word, a copied fragment is whole words followed by the line's "…", which
// Accept's cutOffCopy also refuses.
func clampEntry(text string) string {
	if len(text) <= MaxEntryBytes {
		return text
	}
	cut := MaxEntryBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	kept := text[:cut]
	// The cut is already between words when what follows it is not a letter
	// or digit (a space, a comma, a stop): the word before it is whole.
	if r, _ := utf8.DecodeRuneInString(text[cut:]); unicode.IsLetter(r) || unicode.IsNumber(r) {
		if i := strings.LastIndexByte(kept, ' '); i > len(kept)/2 {
			kept = kept[:i]
		}
	}
	return strings.TrimRight(kept, " ,;:.-") + "…"
}

// toolRunLine is a run of tool lines (ToolLine's "<tool> [path]") as one:
// "tool: 14 calls (Bash×9, Edit×5)" — each tool's count, most first, ties by
// name.
func toolRunLine(run []string) string {
	counts := map[string]int{}
	for _, l := range run {
		name, _, _ := strings.Cut(l, " ")
		counts[name]++
	}
	names := make([]string, 0, len(counts))
	for n := range counts {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if counts[names[i]] != counts[names[j]] {
			return counts[names[i]] > counts[names[j]]
		}
		return names[i] < names[j]
	})
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = n + "×" + strconv.Itoa(counts[n])
	}
	return "tool: " + strconv.Itoa(len(run)) + " calls (" + strings.Join(parts, ", ") + ")"
}

// RenderTail is the tail of entries as the summarizer reads it, oldest first,
// one "role: text" per line (tailLines), and its fingerprint (hex sha256 of
// exactly that text): the newest MaxTailEntries lines that fit MaxTailBytes,
// plus the person's newest TailPinnedPrompts real prompts wherever they are —
// their bytes are reserved first, so the window gives way to them. No entries
// is "".
func RenderTail(entries []Entry) (string, string) {
	all := tailLines(entries)
	pinned := map[int]bool{}
	size := 0
	for i := len(all) - 1; i >= 0 && len(pinned) < TailPinnedPrompts; i-- {
		if all[i].human && size+len(all[i].text)+1 <= MaxTailBytes {
			pinned[i] = true
			size += len(all[i].text) + 1
		}
	}
	var lines []string
	window, full := 0, false
	for i := len(all) - 1; i >= 0; i-- {
		in := pinned[i]
		if !full && window < MaxTailEntries {
			window++
			switch {
			case in:
			case size+len(all[i].text)+1 <= MaxTailBytes:
				size += len(all[i].text) + 1
				in = true
			default:
				full = true
			}
		}
		if in {
			lines = append(lines, all[i].text)
		}
	}
	if len(lines) == 0 {
		return "", ""
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	tail := strings.Join(lines, "\n")
	return tail, Fingerprint(tail)
}

// Fingerprint is the hex sha256 of a rendered tail.
func Fingerprint(tail string) string {
	sum := sha256.Sum256([]byte(tail))
	return hex.EncodeToString(sum[:])
}

// toolPathKeys are the only tool arguments a tail entry may name: the FILE a
// tool acts on. Never a command (Bash's is a shell line that can carry a
// credential), never content (Write's body), never a URL, pattern or query.
var toolPathKeys = []string{"file_path", "notebook_path", "path"}

// MaxToolPath bounds the path a tool entry names.
const MaxToolPath = 200

// ToolLine is one tool call as the summarizer sees it, for EITHER kind of
// session: the tool's name, and — when its input names a file — that path.
// input is the call's argument JSON (an agent's stored args, a transcript
// event's capped Input); anything else in it never leaves.
func ToolLine(tool, input string) string {
	tool = oneLine(tool)
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(strings.TrimSpace(input)), &m) != nil {
		return tool
	}
	for _, k := range toolPathKeys {
		var v string
		if raw, ok := m[k]; ok && json.Unmarshal(raw, &v) == nil {
			if v = oneLine(v); v != "" {
				if len(v) > MaxToolPath {
					v = strings.ToValidUTF8(v[:MaxToolPath], "") + "…"
				}
				return strings.TrimSpace(tool + " " + v)
			}
		}
	}
	return tool
}
