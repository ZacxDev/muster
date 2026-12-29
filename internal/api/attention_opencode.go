package api

import (
	"context"
	"errors"
	"github.com/ZacxDev/muster/internal/askattempt"
	"html"
	"net/http"
	"strings"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/stepup"
)

// A WAITING OPENCODE WINDOW IN THE ATTENTION QUEUE (docs/design/opencode.md,
// "Asks"), and a Codex one whose host names what it waits on (internal/mirror's
// codex_asks.go), in its own words (ask_words.go). An opencode window's host reads
// what it waits on from the opencode server: a
// permission request, or a form opencode's question tool raised. It is shown
// — and NOTIFIED — exactly as the Claude Code window it stands beside:
//
//   - a QUESTION is a "question" item, as a Claude Code AskUserQuestion is:
//     "<window> is asking", its question and its options in the push;
//   - a PERMISSION REQUEST is a "session" item, as a Claude Code permission
//     prompt is: "A session is waiting on you", "Waiting: <tool> · <window>"
//     — the tool's NAME only on the lock screen, the command on the page.
//
// Both are read LIVE from the hub's window list, never stored: settled in the
// terminal, the window stops waiting, and the item and its notification are
// withdrawn by the same diff that withdraws a Claude window's
// (attentionMirrorChanged).
//
// An answer is RELAYED through the host to opencode's API — Allow once /
// Reject for a permission (never "always"), one of the question's own options
// — only when the host relays (-interactive, as for Claude Code) and the ask
// is one muster can answer (a single single-select question of at most
// mirror.MaxPendingOptions options). Otherwise the item still notifies, and
// says why it cannot be answered from here.
//
// 🔴 THE GATES: the session's owner (another owner's host is not found), same-origin
// (requireOperatorWrite), a fresh sign-in (internal/stepup) — and the hub and
// host check again that the window still waits on exactly this ask, offering
// this answer.

// attentionOpenCodePath answers an opencode ask (the no-script form).
const attentionOpenCodePath = attentionPath + "/opencode/answer"

// openCodeAsk is a waiting opencode window's ask as an attention item shows
// it.
type openCodeAsk struct {
	// kind is mirror.PendingPermission or mirror.PendingQuestion.
	kind string
	// promptID and choices: what muster can relay here, "" and nil when it
	// cannot; why then says why (the item says to answer in the terminal).
	promptID string
	choices  []string
	why      string
	// facts is, beside the buttons for a Codex command, everything its card says that
	// the row's first line does not: the folder, the sandbox, and Codex's whole reason.
	// 🔴 NEVER FOLDED: a tap here allows what is read here.
	facts []askFact
	// dismiss is a Codex question's id: it can be put away from here.
	dismiss string
}

// askFact is one line of openCodeAsk.facts: quoted is somebody else's words.
type askFact struct{ says, quoted string }

// saysAll reports whether it's answer area says what its Detail says, which is then not
// drawn a second time.
func (it attentionItem) saysAll() bool { return it.openCode != nil && len(it.openCode.facts) > 0 }

// openCodeItem fills it — a waiting opencode window e's item — from what it
// waits on (p, nil for nothing named) and whether its host relays answers
// now (answers).
func (s *Server) openCodeItem(it *attentionItem, e mirror.SessionView, p *mirror.Pending, answers bool) {
	it.claudeSession = ""
	if key := e.SessionKey(); key != "" {
		// Its focus is keyed runtime-qualified ("opencode:<id>").
		it.claudeSession, it.subject = key, focus.MirrorSubject(key)
	}
	rt, _ := e.Spec()
	words := askWordsOf(rt.Name)
	ask := &openCodeAsk{}
	it.openCode = ask
	if p == nil || p.Kind == "" {
		return // the generic "waiting" session item
	}
	ask.kind = p.Kind
	switch p.Kind {
	case mirror.PendingQuestion:
		// As a Claude Code AskUserQuestion: a question item, its choices in
		// its push.
		it.Kind = attentionKindQuestion
		if p.Summary != "" {
			it.Text = p.Summary
		}
		it.choices = p.OptionList()
	default:
		if p.Summary != "" {
			it.Text = p.Summary
		}
		it.Detail, it.tool = p.Detail, p.Tool
		if p.Detail != "" && words.reason != "" {
			it.Detail = words.reason + p.Detail
		}
	}
	var offered []string
	if p.PromptID != "" {
		if p.Kind == mirror.PendingQuestion {
			offered = p.OptionList()
		} else {
			offered = strings.Fields(p.Choices)
		}
	}
	switch {
	case len(offered) == 0 && (p.Kind == mirror.PendingQuestion || rt.AsksAsForms) && p.PromptID != "" && answers && !it.Offline:
		// A whole form (several questions, a multi-select, long options; a
		// command that needs more room than a line): the session's view answers
		// it (mirror_opencode_ask.go).
		ask.why = openCodeViewText
		if p.Kind == mirror.PendingPermission {
			ask.why = askViewCommandText
		} else if rt.AsksAsForms && p.Choices != mirror.CodexAnswerChoice {
			ask.why = words.questionInTerminal
		}
	case len(offered) == 0:
		ask.why = openCodeTerminalText
	case it.Offline:
		ask.why = openCodeOfflineText
	case !answers:
		ask.why = words.noRelay
	default:
		ask.promptID, ask.choices = p.PromptID, offered
		if rt.AsksAsForms && p.Kind == mirror.PendingPermission {
			ask.facts = append(ask.facts, askFact{words.folder, p.Dir})
			sandbox := words.sandboxed
			if p.Escalated {
				sandbox = words.unsandboxed
			}
			ask.facts = append(ask.facts, askFact{says: sandbox})
			if p.Detail != "" {
				ask.facts = append(ask.facts, askFact{words.reason, p.Detail})
			}
		}
	}
	if rt.AsksAsForms && p.Kind == mirror.PendingQuestion && p.PromptID != "" && answers && !it.Offline {
		ask.dismiss = p.PromptID
	}
}

// openCodeChoiceLabel is a permission answer as its button says it.
var openCodeChoiceLabel = map[string]string{"once": "Allow once", "reject": "Reject"}

// openCodeAskHTML is a waiting opencode item's answer area: its answers as
// buttons when muster can relay one, else why it can't. "" for an item that
// is not an opencode window's.
func openCodeAskHTML(it attentionItem) string {
	ask := it.openCode
	if ask == nil {
		return ""
	}
	esc := html.EscapeString
	note := func(s string) string {
		return `<p class="text-sm text-fg2" data-opencode-note>` + esc(s) + `</p>
`
	}
	if ask.kind == "" {
		return ""
	}
	ref := it.card.ref
	where := `<input type="hidden" name="host" value="` + esc(ref.Host) + `">
<input type="hidden" name="session" value="` + esc(ref.Session) + `">
<input type="hidden" name="window" value="` + esc(ref.Window) + `">
`
	dismiss := ""
	if ask.dismiss != "" {
		dismiss = `<form method="POST" action="` + attentionOpenCodePath + `" data-codex-dismiss>
` + where + `<input type="hidden" name="prompt" value="` + esc(ask.dismiss) + `">
<button type="submit" name="dismiss" value="1" class="` + flowsQuietButton + `">Dismiss</button>
</form>
`
	}
	if ask.promptID == "" || len(ask.choices) == 0 {
		return note(ask.why) + dismiss
	}
	var b strings.Builder
	for _, f := range ask.facts {
		b.WriteString(`<p class="break-words text-sm text-fg" data-ask-fact>` + esc(f.says))
		if f.quoted != "" {
			b.WriteString(`<bdi dir="ltr">` + esc(f.quoted) + `</bdi>`)
		}
		b.WriteString("</p>\n")
	}
	// Relaying an answer types into the window: step-up gated
	// (handleAttentionOpenCodeAnswer), so the form confirms in place.
	b.WriteString(`<form method="POST" action="` + attentionOpenCodePath + `" class="flex flex-col gap-2" data-opencode-answer data-step-up-form data-step-up-why="` +
		esc(OpenCodeAnswerWhy()) + `">
` + where + `<input type="hidden" name="prompt" value="` + esc(ask.promptID) + `">
<div class="flex flex-wrap gap-2">`)
	for _, c := range ask.choices {
		label, class := c, flowsQuietButton
		if ask.kind == mirror.PendingPermission {
			l, ok := openCodeChoiceLabel[c]
			if !ok {
				continue
			}
			label = l
			if c == "reject" {
				class = flowsButtonClass
			}
		}
		b.WriteString(`<button type="submit" name="choice" value="` + esc(c) + `" class="` + class + `" data-opencode-choice="` + esc(c) + `">` + esc(label) + `</button>`)
	}
	b.WriteString(`</div>
</form>
`)
	return b.String() + dismiss
}

// openCodeAnswerer relays an answer to an opencode ask; *mirror.Service
// implements it.
type openCodeAnswerer interface {
	AnswerOpenCodeAsk(ctx context.Context, host, session, window, promptID, choice string) error
}

// handleAttentionOpenCodeAnswer is POST /asks/opencode/answer (host,
// session, window, prompt, choice): relay that answer to the window's opencode
// ask through its host, then back to the queue.
func (s *Server) handleAttentionOpenCodeAnswer(w http.ResponseWriter, r *http.Request) {
	if s.ext.Mirror == nil {
		http.NotFound(w, r)
		return
	}
	a, can := s.ext.Mirror.(openCodeAnswerer)
	if !can {
		http.NotFound(w, r)
		return
	}
	// The answer-attempt log (ask_attempts.go): this door's every exit names
	// its reason. Its question is one, single-select: the choice offered.
	att := s.beginAttempt(r, askattempt.DoorAttention, askattempt.ActionSubmit, askattempt.MethodRelayed)
	att.a.Runtime = askattempt.RuntimeOpenCode
	defer att.done()
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		att.end("too-large")
		s.renderAttentionPage(w, r, http.StatusBadRequest, "That answer could not be read.")
		return
	}
	att.where(r.PostFormValue("host"), r.PostFormValue("session"), r.PostFormValue("window"), r.PostFormValue("prompt"))
	h, e, listed, _, found := s.mirrorEntry(r, r.PostFormValue("host"), r.PostFormValue("session"), r.PostFormValue("window"))
	if !found || !listed {
		att.end("not-found")
		s.renderAttentionPage(w, r, http.StatusNotFound, "That window is gone. Nothing was answered here.")
		return
	}
	att.a.Shape = attentionOpenCodeShape(h, e)
	rt, _ := e.Spec()
	words := askWordsOf(rt.Name)
	att.a.Runtime = words.attempt
	if r.PostFormValue("dismiss") != "" {
		att.a.Action = askattempt.ActionDismiss
		code, text, reason := s.dismissCodexQuestion(r, h, e, r.PostFormValue("prompt"))
		att.end(reason)
		if code != http.StatusOK {
			s.renderAttentionPage(w, r, code, text)
			return
		}
		http.Redirect(w, r, attentionPath, http.StatusSeeOther)
		return
	}
	if !stepup.Admit(r.Context(), s.stepUpNow()) {
		att.end("step-up")
		w.Header().Set("X-Muster-Step-Up", "required")
		s.renderAttentionPage(w, r, http.StatusForbidden, stepup.ErrStale.Error())
		return
	}
	// 🔴 NOT THE REQUEST'S CONTEXT: a page that goes away must not cut the
	// wait while the host may be answering. The hub bounds it.
	err := a.AnswerOpenCodeAsk(context.WithoutCancel(r.Context()), h.Host, e.Session, e.Window, r.PostFormValue("prompt"), r.PostFormValue("choice"))
	att.end(openCodeAnswerResult(err))
	if err != nil {
		code, text := http.StatusConflict, words.gone
		switch {
		case errors.Is(err, mirror.ErrStepUpRequired):
			code, text = http.StatusForbidden, stepup.ErrStale.Error()
		case errors.Is(err, mirror.ErrOpenCodeAnswerUnsupported), errors.Is(err, mirror.ErrAskUnsupported):
			text = words.noRelay
		case errors.Is(err, mirror.ErrOpenCodeUnreachable):
			code, text = http.StatusBadGateway, words.unreach
		case errors.Is(err, mirror.ErrOpenCodeAnswerUnknown):
			code, text = http.StatusGatewayTimeout, words.unknown
		case errors.Is(err, mirror.ErrOpenCodeAnswerRefused):
			code, text = http.StatusUnprocessableEntity, words.refused
		case errors.Is(err, mirror.ErrHostOffline):
			code, text = http.StatusBadGateway, "That host is offline: nothing was answered. Answer it in the terminal."
		case errors.Is(err, mirror.ErrOpenCodeAskGone):
		default:
			s.logger.Printf("attention: answer an opencode ask on %s: %v", h.Host, err)
			code, text = http.StatusBadGateway, "It was not answered: "+mirror.OneLine(err.Error(), 200)
		}
		s.renderAttentionPage(w, r, code, text)
		return
	}
	s.logger.Printf("attention: answered an opencode ask on %s", h.Host)
	// The ask log (ask_log.go): the answer muster relayed.
	s.askLogOpenCodeAnswered(requestOwner(r.Context()), r.PostFormValue("prompt"), r.PostFormValue("choice"))
	http.Redirect(w, r, attentionPath+"?answered="+words.attempt, http.StatusSeeOther)
}

// attentionOpenCodeShape is the shape of what e's opencode window waits on,
// as the Attention list offers it: one single-select question, its options
// the choices offered (none when the window names no ask).
func attentionOpenCodeShape(h mirror.HostView, e mirror.SessionView) askattempt.Shape {
	n := 0
	if w, ok := windowOfEntry(h, e); ok && w.Pending != nil {
		if w.Pending.Kind == mirror.PendingQuestion {
			n = len(w.Pending.OptionList())
		} else {
			n = len(strings.Fields(w.Pending.Choices))
		}
	}
	return askattempt.Shape{Options: []int{n}, Multi: []bool{false}}
}

// attentionNotice is the page's notice for a query that names one (an
// answer that went through), "" for none.
func attentionNotice(r *http.Request) string {
	words, ok := runtimeAskWords[r.URL.Query().Get("answered")]
	if r.Method != http.MethodGet || !ok {
		return ""
	}
	return `<p role="status" class="rounded-lg bg-s2 px-3 py-2 text-sm text-fg ring-1 ring-inset ring-line" data-testid="attention-notice">` +
		html.EscapeString(words.answered) + `</p>`
}

// OpenCodeAnswerWhy is the confirm dialog's sentence for relaying an answer
// into an opencode window from the Asks list.
func OpenCodeAnswerWhy() string {
	return "Answering in a session types into it, so it needs a sign-in from the last " + stepup.WindowText() + "."
}
