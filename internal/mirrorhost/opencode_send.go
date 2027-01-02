package mirrorhost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/opencodehost"
)

// THE GATED SEND, HOST HALF (docs/design/opencode-first-class.md): a message
// muster sends to an opencode window is POSTED to its session through the
// opencode server's API (opencodehost.Client.Prompt), never typed: the paste
// guard keeps refusing keys into an opencode pane, the Terminal view's
// composer included.
//
// 🔴 EVERY CHECK IS MADE HERE AGAIN, whatever muster checked, at the moment of
// posting:
//
//   - this host sends to opencode (openCodeSend: v2, -interactive,
//     -opencode-send, a token);
//   - the window is listed (allowed) and the text a paste muster sends;
//   - the window's pane, re-resolved NOW, runs opencode bound by its launcher
//     record (AgentPane.Send), or by a title match verified through
//     opencode's API (AgentPane.Bind, opencode_bind.go) — never a bare title
//     match;
//   - it resolves to the very session muster named (Msg.AgentSession), which
//     a verified pane's paste must name, and a verified pane's session is
//     read again NOW (confirmTitleBind);
//   - its session is idle since exactly the status time muster decided on
//     (Msg.Since), with nothing pending;
//
// The post carries muster's message id (Msg.MessageID): a retry of the same
// send posts the same id, which opencode admits once.
//
// A message that is one of opencode's slash commands is RUN as that command
// (Client.RunCommand) after the same checks, since a prompt would hand the
// model the command as text. 🔴 That post has no id: opencode runs a second one
// again. The host posts it once, an unanswered one is unconfirmed, and only a
// person's own Send again posts it anew.

// openCodeSendTimeout bounds the host's whole send — the re-resolve, the
// slash-command read and the post — well inside muster's wait
// (mirror's openCodePasteTimeout), so a host that answers at all answers in time.
// A var only so a test can shorten it.
var openCodeSendTimeout = 12 * time.Second

// gatedSender is a Runtime whose send is its own (Msg.Runtime names it on a
// paste): the one deliberate exception to typeInto, with its own checks.
type gatedSender interface {
	gatedSend(h *hostSide, m mirror.Msg)
}

// gatedSend posts m to the window's opencode session.
func (openCodeRuntime) gatedSend(h *hostSide, m mirror.Msg) { h.sendOpenCode(m) }

// openCodeSend is what this host advertises as Msg.OpenCodeSend.
func (h *hostSide) openCodeSend() bool {
	if h.version < 2 || !h.c.cfg.Interactive || !h.c.cfg.OpenCodeSend {
		return false
	}
	src, ok := h.openCodeSource()
	return ok && src.paired()
}

// errOpenCodeSend is a refusal of a gated send, of kind refusal.
type errOpenCodeSend struct {
	why, refusal string
}

func (e *errOpenCodeSend) Error() string { return e.why }

func ocRefusal(refusal, why string) error { return &errOpenCodeSend{why: why, refusal: refusal} }

// sendOpenCode posts paste m to its window's opencode session and answers
// pasted.
func (h *hostSide) sendOpenCode(m mirror.Msg) {
	reply := func(err error, session, msgID string) {
		out := mirror.Msg{Type: mirror.TypePasted, ID: m.ID}
		if err != nil {
			out.Error = err.Error()
			var oe *errOpenCodeSend
			if errors.As(err, &oe) {
				out.Refusal = oe.refusal
			}
			h.c.log.Printf("muster-mirror: opencode send to %q%s refused: %v", m.Session, windowSuffix(m.Window), err)
		} else if msgID == "" {
			// 🔴 AUDIT LINE of a command: never which, nor its text.
			h.c.log.Printf("muster-mirror: ran a slash command in opencode session %s in %q%s", session, m.Session, windowSuffix(m.Window))
		} else {
			// 🔴 AUDIT LINE: which session and message id, never the text.
			h.c.log.Printf("muster-mirror: sent a message to opencode session %s in %q%s (message %s)", session, m.Session, windowSuffix(m.Window), msgID)
		}
		_ = h.send(out)
	}
	if !h.openCodeSend() {
		reply(ocRefusal(mirror.PasteRefusalOpenCodeOff, mirror.PasteRefusedOpenCodeOffText), "", "")
		return
	}
	if err := h.allowed(m); err != nil {
		reply(err, "", "")
		return
	}
	text, err := mirror.SanitizePaste(m.Text)
	if err != nil {
		reply(err, "", "")
		return
	}
	src, _ := h.openCodeSource()
	ctx, cancel := context.WithTimeout(h.ctx, openCodeSendTimeout)
	defer cancel()
	wi, err := h.window(ctx, m.Session, m.Window)
	if err != nil {
		reply(err, "", "")
		return
	}
	ag := wi.Agent
	if ag == nil || ag.Runtime != mirror.RuntimeOpenCode || ag.Gen == "" {
		reply(ocRefusal(mirror.PasteRefusalOpenCodeUnbound, mirror.PasteRefusedOpenCodeUnboundText), "", "")
		return
	}
	// 🔴 Bound by its launcher record, or by verification (opencode_bind.go).
	verified := !ag.Send && ag.Bind == mirror.AgentBindVerified
	if !ag.Send && !verified {
		reply(ocRefusal(mirror.PasteRefusalOpenCodeUnbound, mirror.AgentBindWords(ag.Bind)), "", "")
		return
	}
	// 🔴 ONLY THE SESSION MUSTER NAMED: the one its list (and so the Rendered
	// view) shows for the window. The pane, resolved NOW, must still show it;
	// a pane bound by verification takes no paste that names none.
	if (m.AgentSession != "" && m.AgentSession != ag.Gen) || (verified && m.AgentSession == "") {
		reply(ocRefusal(mirror.PasteRefusalOpenCodeMoved, mirror.PasteRefusedOpenCodeMovedText), ag.Gen, "")
		return
	}
	switch {
	case ag.Status == mirror.StatusBusy:
		reply(ocRefusal(mirror.PasteRefusalOpenCodeNotIdle, mirror.PasteRefusedOpenCodeBusyText), ag.Gen, "")
		return
	case ag.Status == mirror.StatusWaiting || ag.Pending != nil:
		reply(ocRefusal(mirror.PasteRefusalOpenCodeNotIdle, mirror.PasteRefusedOpenCodeWaitingText), ag.Gen, "")
		return
	case ag.Status != mirror.StatusIdle || ag.StatusSince <= 0 || ag.StatusSince != m.Since:
		reply(ocRefusal(mirror.PasteRefusalOpenCodeNotIdle, mirror.PasteRefusedOpenCodeUnknownText), ag.Gen, "")
		return
	}
	cl, err := src.client()
	if err != nil {
		reply(err, ag.Gen, "")
		return
	}
	if verified {
		title := ""
		if ag.OpenCode != nil {
			title = ag.OpenCode.Match.Title
		}
		if why, refusal := confirmTitleBind(ctx, cl, ag.Gen, title); why != "" {
			reply(ocRefusal(refusal, why), ag.Gen, "")
			return
		}
	}
	name, args, isCommand, err := slashCommand(ctx, cl, ag.Gen, text)
	if err != nil {
		reply(err, ag.Gen, "")
		return
	}
	if isCommand {
		reply(openCodePostErr(cl.RunCommand(ctx, ag.Gen, name, args)), ag.Gen, "")
		return
	}
	msgID := m.MessageID
	if !opencodehost.ValidMessageID(msgID) {
		// A paste with no key (a caller with no nonce): a fresh id, which
		// dedupes nothing.
		msgID = opencodehost.NewMessageID(time.Now())
	}
	_, err = cl.Prompt(ctx, ag.Gen, msgID, text)
	reply(openCodePostErr(err), ag.Gen, msgID)
}

// openCodePostErr is what the person is told of a post to opencode that
// ended in err: nil for one it took.
func openCodePostErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, opencodehost.ErrSessionNotFound):
		return ocRefusal(mirror.PasteRefusalOpenCodeGone, mirror.PasteRefusedOpenCodeGoneText)
	case errors.Is(err, opencodehost.ErrCommandNotFound):
		return ocRefusal(mirror.PasteRefusalOpenCodeSlash, mirror.PasteRefusedOpenCodeSlashText)
	case errors.Is(err, opencodehost.ErrUnauthorized):
		return errors.New(unauthorizedWhy)
	case errors.Is(err, opencodehost.ErrPromptConflict):
		// The id is another session's message: a retry of a send first tried
		// on the session this pane showed before. Nothing was admitted here.
		return ocRefusal(mirror.PasteRefusalOpenCodeConflict, mirror.PasteRefusedOpenCodeConflictText)
	case errors.Is(err, opencodehost.ErrPromptRefused), isDialError(err):
		// Refused, or never reached the server: nothing was admitted.
		return fmt.Errorf("Not sent: %v", err)
	}
	// 🔴 The post went out and no answer came (a timeout, a dropped
	// connection), or a command failed part way: it MAY have landed.
	// Unconfirmed, never "not sent". A Send again of a message posts the same
	// id, which opencode admits once; of a command, it runs it again.
	return ocRefusal(mirror.PasteRefusalOpenCodeUnconfirmed, "Sent to opencode, but it did not confirm it: "+err.Error())
}

// slashCommand reads text as one of the session's slash commands: its first
// word is "/<name>" for a name its directory lists (sessionCommands), and args
// is the rest, trimmed. ok is false for any other text — a path such as
// "/etc/hosts is wrong" — which is a message. A list that cannot be read
// refuses a text starting with "/", since what it would do cannot be told —
// except one whose first word holds a second "/": a command in a sub-directory
// can be named so ("git/commit"), but it is far more often a path.
func slashCommand(ctx context.Context, cl *opencodehost.Client, session, text string) (name, args string, ok bool, err error) {
	// The first word, after ANY leading whitespace (unicode.IsSpace: a
	// no-break space too), up to ANY whitespace (a tab, a newline).
	text = strings.TrimSpace(text)
	word := text
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		word, args = text[:i], strings.TrimSpace(text[i:])
	}
	name, ok = strings.CutPrefix(word, "/")
	if !ok || name == "" {
		return "", "", false, nil
	}
	cmds, err := sessionCommands(ctx, cl, session)
	if err != nil && strings.Contains(name, "/") {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, ocRefusal(mirror.PasteRefusalOpenCodeSlash, mirror.PasteRefusedOpenCodeSlashText+" (muster could not read opencode's commands: "+err.Error()+")")
	}
	for _, c := range cmds {
		if c.Name == name {
			return name, args, true, nil
		}
	}
	return "", "", false, nil
}
