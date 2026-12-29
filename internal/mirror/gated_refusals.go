package mirror

import (
	"errors"
	"slices"
)

// THE WORDS AND KINDS OF EVERY GATED SEND'S REFUSALS (RuntimeSpec.GatedSend),
// one GatedRefusals per runtime, so the hub, the pages and the queue ask the
// window's runtime instead of naming one. opencode's kinds and texts are in
// wire.go; Codex's are here.

// GatedRefusals is how one runtime's gated send refuses.
type GatedRefusals struct {
	// NotIdle, Moved and Unconfirmed are its Msg.Refusal kinds: the session is
	// not idle since the status decided on; the window shows another session;
	// the message was handed over and nothing confirmed it.
	NotIdle, Moved, Unconfirmed string
	// ForGood are the kinds that refuse the message itself: the same text is refused
	// however often it is sent.
	ForGood []string
	// Busy, Waiting and Unknown are what a send to a window that is not idle
	// is told, by its status.
	Busy, Waiting, Unknown string
	// MovedText refuses a message written for another session than the
	// window's; UnnamedText one that names none.
	MovedText, UnnamedText string
	// BindWords is why its host does not send to a window bound with code
	// (Window.AgentBind).
	BindWords func(code string) string
	// Setting is the muster-mirror setting a host needs before muster sends:
	// what the ⓘ shows an admin.
	Setting string
}

// CodexSendSetting is Codex's GatedRefusals.Setting.
const CodexSendSetting = "-interactive -codex-send"

// The Codex gated send's refusals (docs/design/codex-first-class.md). Nothing
// was handed to Codex, except for PasteRefusalCodexUnconfirmed.
const (
	// PasteRefusalCodexOff: the host does not send to Codex (no -interactive or
	// no -codex-send).
	PasteRefusalCodexOff = "codex-off"
	// PasteRefusalCodexUnbound: the host cannot confirm that the window shows
	// the conversation muster named, or whose queue its Codex reads.
	PasteRefusalCodexUnbound = "codex-unbound"
	// PasteRefusalCodexNotIdle, PasteRefusalCodexMoved: as opencode's.
	PasteRefusalCodexNotIdle = "codex-not-idle"
	PasteRefusalCodexMoved   = "codex-moved"
	// PasteRefusalCodexSlash: the message starts with a Codex command, which
	// its queue would hand the model as text.
	PasteRefusalCodexSlash = "codex-slash"
	// PasteRefusalCodexGone: Codex has no such conversation any more.
	PasteRefusalCodexGone = "codex-gone"
	// PasteRefusalCodexSecret: the message holds what looks like a secret, and
	// Codex takes a message only on a command line, which other users of the
	// computer can read while it runs.
	PasteRefusalCodexSecret = "codex-secret"
	// PasteRefusalCodexFailed: the window's own Codex could not be run, or has
	// no such command.
	PasteRefusalCodexFailed = "codex-failed"
	// PasteRefusalCodexUnconfirmed: the message was handed to Codex and either
	// Codex did not say it has it, or the conversation has not shown it. It MAY
	// run (muster reads it as ErrPasteUnconfirmed) and is never sent again by
	// muster: Codex would run it twice.
	PasteRefusalCodexUnconfirmed = "codex-unconfirmed"
)

// The Codex gated send's refusals, in the person's words.
const (
	PasteRefusedCodexOffText = "Not sent: replying to Codex from muster is not turned on for this computer. " +
		"Type it in the terminal."
	PasteRefusedCodexUnboundText = "Not sent: muster can't be sure this Codex window still shows this conversation, " +
		"because the window's title doesn't name it, or names more than one. Type it in the terminal, or give the " +
		"conversation its own name there with /rename."
	PasteRefusedCodexNewerText = "Not sent: this Codex window seems to be showing a newer conversation than this one. " +
		"Send its first message in the terminal; it then appears here."
	PasteRefusedCodexUncheckedText = "Not sent: muster could not check the Codex running in this window. Type it in the terminal."
	PasteRefusedCodexBusyText      = "Not sent: Codex is working. Queue it instead."
	PasteRefusedCodexWaitingText   = "Not sent: Codex is waiting for you (an approval or a question). Answer that first."
	PasteRefusedCodexUnknownText   = "Not sent: muster cannot tell whether Codex is idle right now. Try again in a moment."
	PasteRefusedCodexMovedText     = "Not sent: this Codex window shows another conversation now than the one this " +
		"message was written for. To send it there, write it again while viewing the conversation shown now."
	PasteRefusedCodexUnnamedText = "Not sent: muster can't tell which Codex conversation this message was written for. " +
		"Reload the page, then write it again."
	PasteRefusedCodexSlashText = "Not sent: that starts like a Codex command, and muster cannot run Codex's commands " +
		"(sent as a message, the model would read it as text). Type it in the terminal, or start the message with another word."
	PasteRefusedCodexGoneText   = "Not sent: that Codex conversation no longer exists."
	PasteRefusedCodexSecretText = "Not sent: this message looks like it holds a password or a key, and other users of " +
		"that computer could read it on its way to Codex. Type it in the terminal, or take the secret out."
	PasteRefusedCodexFailedText = "Not sent: the Codex running in this window does not take messages from muster. " +
		"Update Codex and start it again, or type it in the terminal."
	// The two ways a send goes unconfirmed; muster puts each after "which did
	// not confirm it".
	CodexNoAnswerText = "Codex did not say whether it took the message"
	CodexNotYetText   = "Codex has the message in its own queue and has not started on it yet"
)

var (
	// ErrCodexSendOff: the window runs Codex and its host did not advertise
	// Msg.CodexSend. Nothing was sent.
	ErrCodexSendOff = errors.New("mirror: muster did not send it: this window runs Codex, and its host's muster-mirror does not send to Codex")
	// ErrCodexUnbound: the window runs Codex and its host cannot confirm which
	// conversation it shows. Nothing was sent.
	ErrCodexUnbound = errors.New("mirror: muster did not send it: which conversation this Codex window shows is not confirmed")
)

// codexBindWords is Codex's GatedRefusals.BindWords.
func codexBindWords(code string) string {
	if code == AgentBindTitleOther {
		return PasteRefusedCodexNewerText
	}
	return PasteRefusedCodexUnboundText
}

// GatedRefusedForGood reports whether err is a gated send's refusal of the message
// itself (GatedRefusals.ForGood): queueing it again could only hold up what is behind it.
func GatedRefusedForGood(err error) bool {
	var pr *PasteRefusedError
	if !errors.As(err, &pr) {
		return false
	}
	for _, r := range runtimes {
		if slices.Contains(r.Gated.ForGood, pr.Refusal) {
			return true
		}
	}
	return false
}

// GatedRefusalTexts is what each refusal kind of a gated send says when only
// the kind is known (a page posted without script). An unconfirmed send is not
// a refusal and is not here.
var GatedRefusalTexts = map[string]string{
	PasteRefusalOpenCodeOff:      PasteRefusedOpenCodeOffText,
	PasteRefusalOpenCodeUnbound:  PasteRefusedOpenCodeUnboundText,
	PasteRefusalOpenCodeNotIdle:  "Not sent: opencode is not idle right now (working, or waiting for you). Queue it instead.",
	PasteRefusalOpenCodeSlash:    PasteRefusedOpenCodeSlashText,
	PasteRefusalOpenCodeGone:     PasteRefusedOpenCodeGoneText,
	PasteRefusalOpenCodeConflict: PasteRefusedOpenCodeConflictText,
	PasteRefusalOpenCodeMoved:    PasteRefusedOpenCodeMovedText,

	PasteRefusalCodexOff:     PasteRefusedCodexOffText,
	PasteRefusalCodexUnbound: PasteRefusedCodexUnboundText,
	PasteRefusalCodexNotIdle: "Not sent: Codex is not idle right now (working, or waiting for you). Queue it instead.",
	PasteRefusalCodexMoved:   PasteRefusedCodexMovedText,
	PasteRefusalCodexSlash:   PasteRefusedCodexSlashText,
	PasteRefusalCodexGone:    PasteRefusedCodexGoneText,
	PasteRefusalCodexSecret:  PasteRefusedCodexSecretText,
	PasteRefusalCodexFailed:  PasteRefusedCodexFailedText,
}

// ErrGatedNotIdle is the cause of every *GatedNotIdleError.
var ErrGatedNotIdle = errors.New("mirror: muster did not send it: the session is not idle")

// GatedNotIdleError refuses a gated send to a window of Runtime that is not
// idle (Hub.PasteWindow). Nothing was sent to the host. Status is the window's
// ("" unknown).
type GatedNotIdleError struct{ Runtime, Status string }

func (e *GatedNotIdleError) Error() string {
	r, _ := LookupRuntime(e.Runtime)
	switch e.Status {
	case StatusBusy:
		return r.Gated.Busy
	case StatusWaiting:
		return r.Gated.Waiting
	}
	return r.Gated.Unknown
}

// Refusal is the refusal kind its host would name.
func (e *GatedNotIdleError) Refusal() string {
	r, _ := LookupRuntime(e.Runtime)
	return r.Gated.NotIdle
}

func (e *GatedNotIdleError) Unwrap() error { return ErrGatedNotIdle }

// gatedKind reports whether refusal is the kind pick reads off some gated-send
// runtime.
func gatedKind(refusal string, pick func(GatedRefusals) string) bool {
	for _, r := range runtimes {
		if r.GatedSend && refusal != "" && pick(r.Gated) == refusal {
			return true
		}
	}
	return false
}
