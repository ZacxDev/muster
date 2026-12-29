package mirror

import (
	"fmt"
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
	// Dir is the folder Codex gives for it. ⚠ For a command Codex runs on another
	// computer (a remote environment) it is Codex's own folder here, and nothing in
	// what the hook is told says which it is: so it is shown as Codex's word.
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
	// CodexBlockedNetwork: it may be a network connection that is asked for, not the
	// command.
	CodexBlockedNetwork = "network"
	// CodexBlockedPermissions: it may ask for permissions Codex does not tell of.
	CodexBlockedPermissions = "permissions"
	// CodexBlockedDir: which folder it runs in is not known, or not shown as it is.
	CodexBlockedDir = "dir"
)

// codexBlockedWords is what the card says of each.
var codexBlockedWords = map[string]string{
	CodexBlockedLong:   "This command is too long to show here in full, so it can't be allowed from muster.",
	CodexBlockedHidden: "Part of this command looks like a password or a key and is hidden here, so it can't be allowed from muster.",
	CodexBlockedUnseen: "This command holds characters that are invisible or can't be shown faithfully here, so it can't be allowed from muster.",
	CodexBlockedNetwork: "Codex may be asking to open a network connection here (its reason starts with \"network-access\"), not to run this command. " +
		"muster can't tell which, so it can't be allowed from muster.",
	CodexBlockedPermissions: "This command may ask for more than Codex tells muster, such as extra permissions, so it can't be allowed from muster.",
	CodexBlockedDir:         "muster can't show which folder this command would run in, so it can't be allowed from muster.",
	CodexBlockedOther:       "This isn't a plain command, and muster can't show everything it asks for, so it can't be allowed from muster.",
}

// CodexSandboxedText is what every approval of a command that stays in the sandbox
// says, on its card and beside its buttons on the Asks page. Codex's hook gets no
// reason of Codex's own, and one there is can be a retry after a connection its network
// policy blocked (upstream codex-rs/core/src/tools/orchestrator.rs), which looks like
// any other command.
const CodexSandboxedText = "Codex doesn't ask to leave its sandbox for this command, and muster isn't told why it needs your permission. " +
	"Codex may be trying the command again after a blocked network connection, without telling muster which address."

// StaysText is CodexSandboxedText for a command that stays in the sandbox, "" for one
// that asks to leave it, or that muster cannot take for a command.
func (a CodexApproval) StaysText() string {
	if a.Unsandboxed || a.Blocked == CodexBlockedNetwork || a.Blocked == CodexBlockedOther {
		return ""
	}
	return CodexSandboxedText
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

// blank are characters that are printable by name and show nothing, beside those
// Unicode calls ignorable (unseen): the blank Braille pattern, the object replacement
// character and the null note head.
var blank = map[rune]bool{0x2800: true, 0xFFFC: true, 0x1D159: true}

// unseen reports whether a page shows r as nothing, as something else, or as part of
// its neighbour: control and format characters, every space but the plain one, the
// default-ignorable ones (the Hangul fillers and the grapheme joiner among them),
// variation selectors, and combining marks, which change the letter before them.
func unseen(r rune) bool {
	return !unicode.IsPrint(r) || blank[r] || unicode.Is(unicode.M, r) ||
		unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r)
}

// ShownFaithfully reports whether a page shows every character of s as something of
// its own. A line break and a tab are fine. It does not say that each can be told from
// every other: Unusual does.
func ShownFaithfully(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return r != '\n' && r != '\t' && unseen(r) })
}

// maxUnusual bounds the characters a person is asked to check.
const maxUnusual = 10

// Unusual is the characters of a's command and folder outside ASCII, each once, as
// "а (U+0430)": one can look exactly like an ASCII letter. They are named, not
// refused, because an honest command holds them too (a dash or an accent in a
// message); with more than maxUnusual nobody would check them, and ok is false.
func (a CodexApproval) Unusual() (names []string, ok bool) {
	seen := map[rune]bool{}
	for _, r := range a.Command + a.Dir {
		if r < utf8.RuneSelf || seen[r] {
			continue
		}
		seen[r] = true
		names = append(names, fmt.Sprintf("%c (U+%04X)", r, r))
	}
	return names, len(names) <= maxUnusual
}

// cleanCommand is command as a page may show it: every character it cannot show
// drawn as "�", cut to MaxApprovalCommand.
func cleanCommand(command string) string {
	command = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unseen(r) {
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
	if allows && (out.Blocked != "" || strings.TrimSpace(a.Command) == "" || CodexApprovalBlock(a) != "") {
		return CodexApproval{}, false
	}
	return out, true
}

// CodexApprovalBlock is why a's command, or its folder or reason, cannot be allowed
// from muster as a says it, "" when it can: the one rule, asked by the host.
func CodexApprovalBlock(a CodexApproval) string {
	_, few := a.Unusual()
	switch {
	case !ShownFaithfully(a.Command) || !few:
		return CodexBlockedUnseen
	case utf8.RuneCountInString(a.Command) > MaxApprovalCommand, utf8.RuneCountInString(a.Reason) > MaxApprovalReason:
		return CodexBlockedLong
	case a.Dir == "" || !ShownFaithfully(a.Dir) || cleanLine(a.Dir, maxApprovalDir) != a.Dir:
		return CodexBlockedDir
	}
	return ""
}

// CodexApprovalForm is approval a, asked under promptID, as the form that answers it.
func CodexApprovalForm(promptID string, a CodexApproval) OpenCodeForm {
	q := OpenCodeQuestion{Key: "decision", Question: "Allow this command to run, once?"}
	if a.Blocked == "" {
		q.Options = append(q.Options, OpenCodeOption{Label: CodexAllowLabel})
	} else {
		q.Question = "Codex asks for your permission."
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
