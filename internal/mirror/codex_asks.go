package mirror

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// WHAT A CODEX WINDOW ASKS ITS OWNER (docs/design/codex-first-class.md, "Approvals
// and questions"), named as an opencode ask is (Pending.Kind and PromptID) and carried
// by the same messages, with Msg.Runtime "codex":
//
//   - an APPROVAL (PendingPermission): Codex's PermissionRequest hook waits on the
//     host for the owner's answer to one command;
//   - QUESTIONS (PendingQuestion) the session posted and nothing answered.
//
// Both are read and answered whole, as a form the host sends (OpenCodeForm), an
// approval's with the command itself (CodexApproval).
//
// 🔴 A WINDOW CAN ALSO WAIT WITHOUT NAMING AN ASK: Codex's terminal shows its own
// prompt, and that one is answered there. Its Pending is words only, as before.

// The PromptIDs of a Codex ask: the host's own, never Codex's.
const (
	codexApprovalPrefix = "cxa_"
	codexQuestionPrefix = "cxq_"
)

var codexAskID = regexp.MustCompile(`^cx[aq]_[0-9a-f]{32}$`)

// ValidCodexAskID reports whether id is a Codex ask's.
func ValidCodexAskID(id string) bool { return codexAskID.MatchString(id) }

// CodexApprovalID and CodexQuestionID are the PromptIDs made of hex, 32 hex digits.
func CodexApprovalID(hex string) string { return codexApprovalPrefix + hex }
func CodexQuestionID(hex string) string { return codexQuestionPrefix + hex }

// validAskID reports whether id is an ask of any runtime that names its asks.
func validAskID(id string) bool { return ValidOpenCodeAskID(id) || ValidCodexAskID(id) }

// CodexApproval is the command a Codex approval is about, as its card shows it.
type CodexApproval struct {
	// Command is the whole command, line breaks included, or as much as is shown
	// of one that cannot be approved here (Blocked).
	Command string `json:"command"`
	// Reason is Codex's own words for why it asks, "" for none.
	Reason string `json:"reason,omitempty"`
	// Dir is where it runs.
	Dir string `json:"dir,omitempty"`
	// Unsandboxed: it asks to run outside Codex's sandbox.
	Unsandboxed bool `json:"unsandboxed,omitempty"`
	// Blocked is why it cannot be approved from muster, one of CodexBlocked…; ""
	// when it can.
	Blocked string `json:"blocked,omitempty"`
}

// Why an approval cannot be given from muster.
const (
	// CodexBlockedLong: longer than MaxApprovalCommand.
	CodexBlockedLong = "long"
	// CodexBlockedHidden: part of it was hidden as a likely secret.
	CodexBlockedHidden = "hidden"
	// CodexBlockedUnseen: it holds characters a page shows wrongly or not at all.
	CodexBlockedUnseen = "unseen"
	// CodexBlockedOther: not a plain command, or one that asks for more than muster
	// knows how to say.
	CodexBlockedOther = "other"
)

// codexBlockedWords is what the card says of each.
var codexBlockedWords = map[string]string{
	CodexBlockedLong:   "This command is too long to show here in full, so it can't be allowed from muster.",
	CodexBlockedHidden: "Part of this command looks like a password or a key and is hidden here, so it can't be allowed from muster.",
	CodexBlockedUnseen: "This command holds characters that can't be shown faithfully here, so it can't be allowed from muster.",
	CodexBlockedOther:  "This isn't a plain command, and muster can't show everything it asks for, so it can't be allowed from muster.",
}

// BlockedWords is why a can't be allowed here, "" when it can.
func (a CodexApproval) BlockedWords() string {
	if a.Blocked == "" {
		return ""
	}
	if w, ok := codexBlockedWords[a.Blocked]; ok {
		return w
	}
	return codexBlockedWords[CodexBlockedOther]
}

// The CodexApproval bounds, in runes.
const (
	MaxApprovalCommand = 2000
	MaxApprovalReason  = 600
	maxApprovalDir     = 300
)

// The answers to an approval, in the order its form offers them. One that cannot be
// allowed from muster offers only the second.
const (
	CodexAllowLabel  = "Allow once"
	CodexRejectLabel = "Reject"
)

// ShownFaithfully reports whether a page shows every character of command as it is:
// printable ones, a plain space, a tab and a line break. Everything else is invisible,
// reorders its neighbours, or looks like a space and is none.
func ShownFaithfully(command string) bool {
	return utf8.ValidString(command) && !strings.ContainsFunc(command, func(r rune) bool {
		return r != '\n' && r != '\t' && !unicode.IsPrint(r)
	})
}

// cleanCommand is command as a page may show it: every character it cannot show
// drawn as "�", cut to MaxApprovalCommand.
func cleanCommand(command string) string {
	command = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && !unicode.IsPrint(r) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(command, string(utf8.RuneError)))
	if r := []rune(command); len(r) > MaxApprovalCommand {
		command = string(r[:MaxApprovalCommand-1]) + "…"
	}
	return command
}

// normalizeApproval is a as the wire carries it. 🔴 false when it offers to allow
// (allows) a command that is blocked, or that did not come through whole: what the
// person reads must be what runs. Applied by both halves.
func normalizeApproval(a CodexApproval, allows bool) (CodexApproval, bool) {
	out := CodexApproval{Command: cleanCommand(a.Command), Reason: cleanLine(a.Reason, MaxApprovalReason), Dir: cleanLine(a.Dir, maxApprovalDir),
		Unsandboxed: a.Unsandboxed, Blocked: cleanLine(a.Blocked, 20)}
	if allows && (out.Blocked != "" || out.Command != a.Command || strings.TrimSpace(a.Command) == "") {
		return CodexApproval{}, false
	}
	return out, true
}

// CodexApprovalForm is approval a, asked under promptID, as the form that answers it.
func CodexApprovalForm(promptID string, a CodexApproval) OpenCodeForm {
	q := OpenCodeQuestion{Key: "decision", Question: "Allow this command to run, once?"}
	if a.Blocked == "" {
		q.Options = append(q.Options, OpenCodeOption{Label: CodexAllowLabel})
	} else {
		q.Question = "Codex wants to run this command."
	}
	q.Options = append(q.Options, OpenCodeOption{Label: CodexRejectLabel})
	return OpenCodeForm{PromptID: promptID, Approval: &a, Questions: []OpenCodeQuestion{q}}
}

// approvalAllows reports whether form f offers to allow.
func approvalAllows(f OpenCodeForm) bool {
	for _, q := range f.Questions {
		for _, o := range q.Options {
			if o.Label != CodexRejectLabel {
				return true
			}
		}
	}
	return false
}
