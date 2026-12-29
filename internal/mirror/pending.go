package mirror

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Pending is WHAT a waiting Claude Code session is waiting on, as its host
// read it from the session's transcript (internal/mirrorhost's PendingOf):
// what the attention queue shows instead of a generic "waiting" line.
//
//   - Summary is the pending action in one short line: the last tool call that
//     has no result yet ("Bash: npm publish", "Edit internal/api/x.go", the
//     question an AskUserQuestion asks), "" when the transcript shows none.
//   - Tool is that call's tool as a NAME only ("Bash", "Edit", "MCP
//     server/tool"), "" when there is none: what a notification may say.
//   - Last is the last thing Claude said (its last text), whitespace-collapsed.
//
// 🔴 TEXT FROM THE SESSION, SHOWN ON A PAGE: every field is capped in RUNES
// (MaxPendingSummary, MaxPendingTool, MaxPendingLast), stripped of every
// control and format character and whitespace-collapsed (CleanPending) — by
// the host before sending and by muster again on receipt. The host also
// redacts what looks like a secret before it sends (internal/redact's
// Secrets, called by internal/mirrorhost). Only Tool ever reaches a lock screen: the summary and the
// last words are shown on the queue page, never in a push.
//
// 🔴 BOUNDED LIST-WIDE, LIKE OtherClaude: only a window that is Claude and
// StatusWaiting keeps one, and at most MaxPendingWindows windows of a list
// (the most recently waiting) carry one, so the window list's worst case grows
// by a fixed ~17 KiB of the frame's last few percent: 1,030,215 of 1,048,576
// bytes with it (TestTheLargestWindowListFitsOneFrame encodes it at its bound).
//
// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS: an older muster ignores
// the field (unknown JSON key); an older host never sends it, and muster then
// shows its own generic line.
type Pending struct {
	Summary string `json:"summary,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Last    string `json:"last,omitempty"`
	// THE NAMED ASK: a waiting OPENCODE window's Pending also says which ask
	// it waits on, and the one its host can answer. Never on a Claude window
	// (boundPending drops them there), so a Claude window's bytes on the wire
	// are unchanged; an older muster ignores them, and an older host never
	// sends them (muster then shows its generic line). A kind muster does not
	// know (an older host's Hermes "approval", "clarify" or "sudo") is
	// dropped by CleanPending, and with it the window's named ask.
	//
	// Kind is PendingPermission or PendingQuestion; "" otherwise.
	Kind string `json:"kind,omitempty"`
	// Detail is a permission's description, capped at MaxPendingDetail like
	// the rest.
	Detail string `json:"detail,omitempty"`
	// PromptID is opencode's id for the request or form ("per…", "frm_…") —
	// what an answer names, so muster can only answer the ask it SHOWED.
	PromptID string `json:"promptId,omitempty"`
	// Choices are the answers muster may send for a permission's PromptID,
	// space-separated: a subset of OpenCodePermissionChoices, in that order.
	// Empty without a PromptID. (A string, not a slice, so a Pending stays
	// comparable with ==.)
	Choices string `json:"choices,omitempty"`
	// Options are an opencode QUESTION's option labels, one per line, when
	// muster can answer it (one single-select question of 1..MaxPendingOptions
	// options, each label within MaxPendingOption runes and unchanged by
	// cleaning — an answer is the label itself, so a cut one could not be
	// sent back). "" otherwise: the question is then the terminal's.
	Options string `json:"options,omitempty"`
	// Dir and Escalated are, of a Codex approval offered in the list (Choices), the
	// folder Codex gives and that it asks to leave the sandbox: with Summary and
	// Detail, everything its card would say.
	Dir       string `json:"dir,omitempty"`
	Escalated bool   `json:"escalated,omitempty"`
	// TurnOver is, of a Codex question, when the turn that posted it ended (Unix ms),
	// 0 while it runs. The question then holds up nothing: a message goes to the
	// window as to an idle one (Window.turn).
	TurnOver int64 `json:"turnOver,omitempty"`
}

// CodexAnswerChoice is Pending.Choices of a Codex question muster can answer. Without
// it the question is only shown, and can be dismissed.
const CodexAnswerChoice = "answer"

// Offers reports whether p offers choice as an answer: one of its Choices,
// or — for an opencode question — one of its Options.
func (p Pending) Offers(choice string) bool {
	if choice == "" {
		return false
	}
	if p.Kind == PendingQuestion {
		return slices.Contains(p.OptionList(), choice)
	}
	return slices.Contains(strings.Fields(p.Choices), choice)
}

// OptionList is p's Options, one label each; nil for none.
func (p Pending) OptionList() []string {
	if p.Options == "" {
		return nil
	}
	return strings.Split(p.Options, "\n")
}

// The asks a Pending names: a permission request, and a question. Only a window's
// whose runtime names its asks (RuntimeSpec.AskKinds): opencode's
// (docs/design/opencode.md, "Asks") and Codex's (codex_asks.go).
const (
	PendingPermission = "permission"
	PendingQuestion   = "question"
)

// OpenCodePermissionChoices are the answers muster ever sends an opencode
// permission request: this one call, or no. `always` widens the session's
// rules past this call, so muster never offers it.
var OpenCodePermissionChoices = []string{"once", "reject"}

// openCodeIDPattern is an opencode permission request or form id as muster
// carries it: "per" or "frm_" and up to 125 more bytes of [0-9A-Za-z_-]
// (internal/opencodehost's ValidRequestID and ValidFormID, which a test pins
// to agree).
var openCodeIDPattern = regexp.MustCompile(`^(per[0-9A-Za-z_-]{1,125}|frm_[0-9A-Za-z_-]{1,124})$`)

// ValidOpenCodeAskID reports whether id is an opencode permission request or
// form id.
func ValidOpenCodeAskID(id string) bool { return openCodeIDPattern.MatchString(id) }

// The Pending bounds.
const (
	// MaxPendingSummary bounds Pending.Summary, in runes.
	MaxPendingSummary = 120
	// MaxPendingTool bounds Pending.Tool, in runes.
	MaxPendingTool = 40
	// MaxPendingLast bounds Pending.Last, in runes.
	MaxPendingLast = 200
	// MaxPendingWindows bounds how many windows of ONE list carry a Pending.
	MaxPendingWindows = 8
	// MaxPendingDetail bounds Pending.Detail, in runes.
	MaxPendingDetail = 120
	// MaxPendingOptions bounds how many options an opencode question offers
	// in muster, and MaxPendingOption each one's runes. With Last and Detail
	// left off a question, its Pending is never larger on the wire than a
	// Claude window's at its bounds (TestAnOpenCodePendingIsNoLargerThanAClaudeOne),
	// so the frame bound measured for those holds (internal/mirrorhost's
	// TestTheLargestWindowListFitsOneFrame).
	MaxPendingOptions = 4
	MaxPendingOption  = 40
	// MaxPendingDir bounds Pending.Dir. A longer one is read in the approval's card.
	MaxPendingDir = 60
)

// wholeInList reports whether p, a Codex approval cleaned to out, says in the list all
// that its card would: the command, the folder and the reason, uncut and unchanged, in
// characters that cannot be taken for others.
func wholeInList(p, out *Pending) bool {
	return out.Summary == p.Summary && out.Detail == p.Detail && p.Dir != "" && cleanLine(p.Dir, MaxPendingDir) == p.Dir &&
		!strings.ContainsFunc(p.Summary+p.Detail+p.Dir, func(r rune) bool { return r < 0x20 || r > 0x7e })
}

// CleanPending is p as the wire carries it: each field through cleanLine and
// capped at its rune bound (a cut ends "…"). nil when nothing is left of any
// field.
func CleanPending(p *Pending) *Pending {
	if p == nil {
		return nil
	}
	out := Pending{Summary: cleanLine(p.Summary, MaxPendingSummary), Tool: cleanLine(p.Tool, MaxPendingTool), Last: cleanLine(p.Last, MaxPendingLast)}
	switch p.Kind {
	case PendingPermission, PendingQuestion:
		// An opencode ask has no "last words" (Last is Claude Code's), and a
		// question no Detail: its bytes go to its options instead.
		out.Kind, out.Last = p.Kind, ""
		if p.Kind == PendingPermission {
			out.Detail = cleanLine(p.Detail, MaxPendingDetail)
		}
		if validAskID(p.PromptID) {
			switch {
			case p.Kind == PendingPermission && strings.HasPrefix(p.PromptID, codexApprovalPrefix):
				// The id names the approval whatever it offers here: its card
				// answers it as a form (codex_asks.go). It is offered in the
				// list only when the list says all that the card does.
				out.PromptID = p.PromptID
				if p.Offers("once") && p.Offers("reject") && wholeInList(p, &out) {
					out.Choices, out.Dir, out.Escalated = strings.Join(OpenCodePermissionChoices, " "), p.Dir, p.Escalated
				}
			case p.Kind == PendingPermission && strings.HasPrefix(p.PromptID, "per"):
				var cs []string
				for _, c := range OpenCodePermissionChoices {
					if p.Offers(c) {
						cs = append(cs, c)
					}
				}
				if len(cs) > 0 {
					out.PromptID, out.Choices = p.PromptID, strings.Join(cs, " ")
				}
			case p.Kind == PendingQuestion && (strings.HasPrefix(p.PromptID, "frm_") || strings.HasPrefix(p.PromptID, codexQuestionPrefix)):
				// The id names the question whatever its options: the view
				// answers the whole form by it (opencode_form.go). Its options
				// ride along only when an Attention button can answer it.
				out.PromptID = p.PromptID
				if opts, ok := cleanOptions(p.OptionList()); ok {
					out.Options = strings.Join(opts, "\n")
				}
				if strings.HasPrefix(p.PromptID, codexQuestionPrefix) {
					out.TurnOver = max(p.TurnOver, 0)
					if out.Choices = p.Choices; out.Choices != CodexAnswerChoice {
						out.Choices, out.Options = "", ""
					}
				}
			}
		}
	}
	if out.Summary == "" && out.Tool == "" && out.Last == "" && out.Kind == "" {
		return nil
	}
	return &out
}

// cleanOptions is opts as an opencode question offers them in muster: all of
// them or none — 1..MaxPendingOptions labels, each unchanged by cleanLine at
// MaxPendingOption runes (an answer IS the label, so one cleaning changed
// could not be sent back) and unique.
func cleanOptions(opts []string) ([]string, bool) {
	if len(opts) == 0 || len(opts) > MaxPendingOptions {
		return nil, false
	}
	seen := map[string]bool{}
	for _, o := range opts {
		if o == "" || cleanLine(o, MaxPendingOption) != o || seen[o] {
			return nil, false
		}
		seen[o] = true
	}
	return opts, true
}

// CleanOption reports whether label is one an opencode question can offer
// in muster as it is (cleanOptions' per-label rule): the host checks each
// label with it before it offers any.
func CleanOption(label string) bool {
	return label != "" && cleanLine(label, MaxPendingOption) == label
}

// cleanLine is s as one phone-safe line: invalid UTF-8 dropped; every control
// character (C0, DEL, C1) and every Unicode space or line/paragraph separator
// turned into a space; every FORMAT character (Unicode category Cf: the bidi
// embeddings and isolates U+202A–202E and U+2066–2069, the zero-width
// characters, U+FEFF) removed, so none can reorder or hide what is shown;
// whitespace collapsed; at most max runes (a cut ends "…").
func cleanLine(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == '\u2028' || r == '\u2029' || unicode.IsSpace(r):
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > max {
		s = strings.TrimRight(string([]rune(s)[:max-1]), " ") + "…"
	}
	return s
}

// boundPending applies the Pending rules to a normalised list: none on a
// window that is not a waiting pane of a runtime with Prompts, each cleaned
// as its runtime keeps it (a Claude window's without the named ask's
// fields), and at most MaxPendingWindows kept — the windows that started waiting most recently,
// then list order — so which keep theirs does not depend on the host's order.
func boundPending(out []Window) {
	var with []int
	for i := range out {
		r, ok := out[i].Spec()
		if !ok || !r.Caps.Prompts || out[i].Status != StatusWaiting {
			out[i].Pending = nil
			continue
		}
		// A Claude window's Pending is what it always was (the named ask's
		// fields are another runtime's); an opencode window's names its ask,
		// or it is none (RuntimeSpec.PendingNamesAsk).
		out[i].Pending = r.cleanPending(out[i].Pending)
		if out[i].Pending != nil {
			with = append(with, i)
		}
	}
	if len(with) <= MaxPendingWindows {
		return
	}
	sort.SliceStable(with, func(a, b int) bool { return out[with[a]].StatusSince > out[with[b]].StatusSince })
	for _, i := range with[MaxPendingWindows:] {
		out[i].Pending = nil
	}
}

// turn is what w's agent does as a message to it sees it, and since when: its status,
// but idle since the turn ended for a window that waits only on a question a finished
// turn left (Pending.TurnOver).
func (w Window) turn() (status string, since int64) {
	if w.Status == StatusWaiting && w.Pending != nil && w.Pending.TurnOver > 0 {
		return StatusIdle, w.Pending.TurnOver
	}
	return w.Status, w.StatusSince
}

// pendingEqual reports whether a and b carry the same Pending.
func pendingEqual(a, b *Pending) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// OneLine is s as one short, phone-safe line: control characters as spaces,
// whitespace collapsed, at most max runes (a cut ends "…"). The rule
// CleanPending applies to each field, for any other excerpt shown beside it.
func OneLine(s string, max int) string { return cleanLine(s, max) }
