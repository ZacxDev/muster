package ui

import (
	"strconv"
	"strings"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/askq"
)

// THE QUESTION CARDS — Claude Code's AskUserQuestion in the rendered view.
//
// A question is on screen IN BOTH PLACES AT ONCE: the terminal's own picker,
// and here. Whichever is answered first wins; the other side shows it.
//
// TWO PLACES ON THIS PAGE DRAW A QUESTION, BECAUSE THE TRANSCRIPT CANNOT SHOW AN
// OPEN ONE. Measured (CLI 2.1.289): while the picker is on screen the call's
// tool_use record is not in the transcript yet — it is written with the
// answer. So:
//
//   - THE LIVE REGION (#mv-asks, the conversation's last child: a card at
//     the end of the conversation, mirrorAsksRegion) draws what the SERVER
//     knows (the window's `muster-mirror ask` hook registered it): every open
//     question as a form — one fieldset per question (header and text), radio
//     buttons for a single-select question and checkboxes for a multi-select
//     one (each option with its description), an "Other" choice with a text box
//     for the person's own answer, and ONE Submit for every question. A submit
//     is TYPED into the terminal's picker by the host; the card then shows
//     "typing", and how it ended once the CLI recorded it — answered here,
//     answered in the terminal (with the answers), dismissed, or that it
//     could not be typed in. The page polls it (MirrorAsksPath). The server
//     lists a card for a few minutes after it ends (mirrorAskShownFor in
//     internal/api); the page HIDES it as soon as the conversation holds the
//     call's result row — the row whose id the card names in data-ask-row
//     (MirrorAskRowID, from the tool_use id) — so the question shows once.
//     Until then (the CLI writes the call only with its answer) the card is
//     the only place the question is.
//   - THE CONVERSATION draws the call from the transcript once it is there:
//     read-only, with the answers its result records (the toolUseResult) —
//     however it was answered.
//
// 🔴 THE PAGE NEVER DECIDES ANYTHING. Which state a card is in is the server's
// answer to the poll; a submit is refused server-side unless the question is
// still open, the host is -interactive and the sign-in is fresh, exactly like
// a Send. What the page does decide is only whether to SHOW a card: one whose
// call the conversation has drawn from its result is hidden (askScript).

// MirrorAskPath takes a card's answers (POST); MirrorAsksPath is the window's
// live region (GET).
const (
	MirrorAskPath  = "/mirror/view/ask"
	MirrorAsksPath = "/mirror/view/asks"
	// MirrorAskCancelPath dismisses a card's picker in the terminal with one
	// Escape (POST).
	MirrorAskCancelPath = "/mirror/view/ask/cancel"
	// MirrorAskMessagePath sends a failed card's answer to the session as an
	// ordinary message (POST): "Send as a message".
	MirrorAskMessagePath = "/mirror/view/ask/message"
)

// The states a card can be in, as data-ask-state carries them.
// AskStateHistory and AskStateWaiting are cards drawn from the transcript.
const (
	AskStatePending          = "pending"
	AskStateTyping           = "typing"
	AskStateFailed           = "failed"
	AskStateAnswered         = "answered"
	AskStateAnsweredTerminal = "answered-terminal"
	AskStateDeclined         = "declined"
	AskStateExpired          = "expired"
	AskStateSuperseded       = "superseded"
	AskStateHistory          = "history"
	AskStateWaiting          = "waiting"
)

// MirrorAsksSrc is the live region's URL for the window ref.
func MirrorAsksSrc(ref MirrorRef) string { return MirrorAsksPath + "?" + ref.query() }

// MirrorAskRowID is the element id the conversation gives the call toolID —
// a tool row's (toolRowID) — which the live region reads to know the
// conversation has drawn it.
func MirrorAskRowID(toolID string) string { return toolRowID(toolID) }

// askCardClass is the card's frame: the tool row's, a little wider.
const askCardClass = "w-full max-w-[92%] min-w-0 self-start rounded-xl bg-bg/50 text-sm ring-1 ring-inset ring-line"

// AskCardKind is what a question card's head calls it (askCardHead).
const AskCardKind = "Question"

// askCardHead is the card's title line; extra (the conversation's card: its
// context badge, tool_context.go) is drawn before the label.
func askCardHead(label string, extra ...g.Node) g.Node {
	return Div(Class("flex min-h-[44px] items-center gap-2 px-3 py-2 text-xs font-medium text-fg2"),
		Span(Class("shrink-0"), g.Attr("aria-hidden", "true"), g.Text("❓")),
		// The card's kind, in words: "Question" — never the tool's identifier
		// ("AskUserQuestion", code in the top layer: the operator rule). It
		// gives way (truncates) so the badge and the label
		// always fit, down to a 300px phone.
		Span(g.Attr("data-ask-kind", ""), Class("min-w-0 truncate text-st-review-fg"), g.Text(AskCardKind)),
		g.Group(extra),
		Span(g.Attr("data-ask-label", ""), Class("ml-auto shrink-0 text-muted"), g.Text(label)))
}

// askQuestionHead is one question's header and text.
func askQuestionHead(q askq.Question) g.Node {
	return g.Group{
		g.If(q.Header != "", Span(Class("text-[10px] uppercase tracking-wide text-muted"), g.Text(q.Header))),
		Span(Class("break-words font-medium text-fg"), g.Text(q.Question)),
	}
}

// askReadOnly draws qs with what was answered (answers, keyed by question
// text; nil for none yet): each question, its options, and the answer.
func askReadOnly(qs []askq.Question, answers map[string]string) g.Node {
	items := make([]g.Node, 0, len(qs))
	for _, q := range qs {
		opts := make([]g.Node, 0, len(q.Options))
		for _, o := range q.Options {
			opts = append(opts, Li(Class("break-words text-fg2"), g.Text(o.Label),
				g.If(o.Description != "", Span(Class("text-muted"), g.Text(" — "+o.Description)))))
		}
		a, answered := answers[q.Question]
		items = append(items, Div(g.Attr("data-ask-question", ""), Class("flex flex-col gap-1"),
			askQuestionHead(q),
			g.If(q.MultiSelect, P(Class("text-[11px] text-muted"), g.Text("Choose any number"))),
			Ul(Class("list-disc pl-5 text-xs"), g.Group(opts)),
			g.If(answered, P(g.Attr("data-ask-answer", ""), Class("break-words text-xs text-fg"),
				Span(Class("font-semibold text-accent"), g.Text("Answer: ")), g.Text(a))),
		))
	}
	return Div(Class("flex flex-col gap-3"), g.Group(items))
}

// AskNoCardNote is what a call the transcript holds with no result says
// (MirrorAskCall). The page shows it only while muster has NO live card for
// the call (askScript hides it behind one), so it says why muster cannot
// answer it here and where to. muster tracks a call it reads open in a
// WAITING session's transcript (internal/api's open-question scan), so a call
// it does not track is one no longer on screen (an interrupted call, an ended
// session) or one in a session its host does not report as waiting.
const AskNoCardNote = "Muster isn't tracking this question, so it can't answer it from here — answer it in the terminal. " +
	"(It may no longer be on the terminal's screen, or its host may not report that the session is waiting.)"

// MirrorAskCall is a call the transcript holds with no result yet: its
// questions, read-only. Claude Code writes the call when its picker opens and
// its result once it is answered or dismissed (measured on 2.1.289), so this
// is drawn for every open question. 🔴 IT IS A FALLBACK, NOT THE QUESTION'S
// CARD: while the live region holds a card for the call (data-ask-row naming
// this row), the page hides this row (askScript), so the question is on the
// page once — answerable, or saying why not (a read-only, offline or older
// host). Only a call muster tracks nothing of shows it, with AskNoCardNote.
func MirrorAskCall(rowID string, qs []askq.Question, extra ...g.Node) g.Node {
	return Section(
		g.If(rowID != "", ID(rowID)),
		g.Attr("data-ask", ""),
		g.Attr("data-ask-state", AskStateWaiting),
		g.Attr("aria-label", "Claude is asking"),
		Class(askCardClass),
		askCardHead("asking…", extra...),
		Div(Class("flex flex-col gap-3 px-3 pb-3"),
			askReadOnly(qs, nil),
			P(g.Attr("data-ask-nocard", ""), Class("text-xs text-muted"), g.Text(AskNoCardNote)),
		),
	)
}

// MirrorAskResult is a call drawn from its result: read-only, with the answers
// it was given (none, when the result carries none — the picker was dismissed —
// and note says what the result said instead).
func MirrorAskResult(rowID string, qs []askq.Question, answers map[string]string, note string, extra ...g.Node) g.Node {
	label := "answered"
	if len(answers) == 0 {
		label = "not answered"
	}
	return Section(
		g.If(rowID != "", ID(rowID)),
		g.Attr("data-ask", ""),
		g.Attr("data-ask-state", AskStateHistory),
		g.Attr("aria-label", "Claude asked"),
		Class(askCardClass),
		askCardHead(label, extra...),
		Div(Class("flex flex-col gap-3 px-3 pb-3"),
			askReadOnly(qs, answers),
			g.If(note != "", P(Class("break-words text-xs text-muted"), g.Text(note))),
		),
	)
}

// MirrorAskLiveView is one question a window's session is asking (or asked
// lately), as the server knows it.
type MirrorAskLiveView struct {
	Ref    MirrorRef
	ToolID string
	// State is one of the AskState* of a live card.
	State     string
	Questions []askq.Question
	// Answers is the answers recorded (answered) or being typed (typing).
	Answers map[string]string
	// Note is why typing failed (failed).
	Note string
	// Unanswerable, when set, is why this question cannot be answered from
	// here (a read-only or older host): the card says it in place of a form.
	Unanswerable string
	// Error is a refused submit's reason, drawn above the form.
	Error string
	// Retry (failed) says the answer can be tried again from here: with
	// Chosen, that answer is resent as it is (a fixed retry: the picker holds
	// part of it, and muster continues it); without, the form is drawn again.
	Retry bool
	// Chosen is the answer muster typed part of (failed), one choice per
	// question, as the picker takes them.
	Chosen []askq.Choice
	// CanCancel says the card offers "Cancel question" (pending, failed): the
	// host is online, -interactive, and advertised it can dismiss a picker.
	// WindowName is the window as the confirm dialog names it.
	CanCancel  bool
	WindowName string
	// Sent is a dismissal's note, on the card the dismissal answers with
	// (not kept: the next poll's card is the server's, and the CLI's record
	// of the call ending flips it): the Esc was sent. SentShowing says the
	// picker was still on the terminal's screen after it: the card keeps its
	// form and Cancel under the note; otherwise the picker went, and the
	// card shows the question read-only. Either is data-ask-sent on the card,
	// which the page's merge compares with the state, so the next poll's
	// card replaces it.
	Sent        string
	SentShowing bool
	// Agent names who asks ("" is Claude): an opencode window's card says
	// "opencode" (internal/api's opencode cards).
	Agent string
	// CanDismiss: the card offers "Dismiss", which puts the question away unanswered
	// (Codex; MirrorAskCancelPath).
	CanDismiss bool
	// Approval is the command the question is about (Codex), drawn above it; nil for
	// every other question.
	Approval *AskApproval
	// TerminalNote is what the terminal shows meanwhile, "" for the usual line (that
	// it shows this question too).
	TerminalNote string
	// NoOther: the card offers no answer of one's own (an opencode
	// permission request: Allow once or Reject only); NoOtherFor the same for
	// question i alone (an opencode question that takes only its options).
	NoOther    bool
	NoOtherFor []bool
	// ByIndex: each option's value is its place in the question ("0", "1",
	// …), not its label — an opencode card, answered by index.
	ByIndex bool
	// Record (failed) is the failure's own record on the Answers page: the
	// card links to it.
	Record string
	// Message (failed) says the card offers "Send as a message": typing again
	// cannot work (the picker is gone or unreadable), so the answer muster was
	// typing is sent to the session as an ordinary message
	// (MirrorAskMessagePath), the picker dismissed first if it is still there.
	Message bool
	// Dictate is the microphone path (TranscribePath) every "Other" box of the
	// card's form carries, "" for none (no speech-to-text service).
	Dictate string
}

// AskApproval is a command an agent asks to run.
type AskApproval struct {
	Command string
	// Reason is the agent's own words, Dir where the command runs.
	Reason, Dir string
	// Unsandboxed: it would run outside the agent's sandbox.
	Unsandboxed bool
	// Stays is what is said of one that stays in the sandbox, "" for any other.
	Stays string
	// Blocked is why it can't be allowed from here, "" when it can.
	Blocked string
	// Unusual names the characters in it that are not plain English text.
	Unusual []string
}

// askApproval draws v's command WHOLE: never clipped or folded, its line breaks kept
// and every long line wrapped, since the person allows exactly what they read.
func askApproval(v MirrorAskLiveView) g.Node {
	a := v.Approval
	if a == nil {
		return nil
	}
	return Div(g.Attr("data-ask-approval", ""), Class("flex min-w-0 flex-col gap-2"),
		Pre(g.Attr("data-ask-command", ""), Dir("ltr"),
			Class("whitespace-pre-wrap break-all rounded-lg bg-s2 px-3 py-2 font-mono text-xs text-fg"), g.Text(a.Command)),
		g.If(a.Dir != "", P(Class("break-all text-xs text-muted"), g.Text("Folder, as "+v.agent()+" gives it: "+a.Dir))),
		g.If(len(a.Unusual) > 0, P(g.Attr("data-ask-unusual", ""), Class("break-words rounded-lg bg-danger/15 px-3 py-2 text-xs text-fg"),
			g.Text("Check these characters. They are not plain English letters or signs, and some look just like one: "+strings.Join(a.Unusual, ", ")))),
		g.If(a.Unsandboxed, P(g.Attr("data-ask-unsandboxed", ""), Class("text-xs text-fg"),
			g.Text("It would run outside "+v.agent()+"'s sandbox, with everything the user it runs as can reach."))),
		g.If(a.Stays != "", P(g.Attr("data-ask-sandboxed", ""), Class("break-words text-xs text-fg"), g.Text(a.Stays))),
		g.If(a.Reason != "", P(g.Attr("data-ask-reason", ""), Class("break-words text-xs text-fg2"),
			Span(Class("text-muted"), g.Text(v.agent()+" says: ")), g.El("bdi", g.Text(a.Reason)))),
		g.If(a.Blocked != "", P(g.Attr("data-ask-blocked", ""), Class("break-words rounded-lg bg-danger/15 px-3 py-2 text-xs text-fg"), g.Text(a.Blocked))),
	)
}

// terminalNote is the card's line on the terminal, usual unless v has its own.
func (v MirrorAskLiveView) terminalNote(usual string) string {
	if v.TerminalNote != "" {
		return v.TerminalNote
	}
	return usual
}

// whyNotHere is what an unanswerable card says of its answer.
func (v MirrorAskLiveView) whyNotHere() string {
	if v.TerminalNote != "" {
		return v.Unanswerable
	}
	return v.Unanswerable + " The terminal shows this question too."
}

// agent is who asks, as the card names it.
func (v MirrorAskLiveView) agent() string {
	if v.Agent == "" {
		return "Claude"
	}
	return v.Agent
}

// askTerminalLink is the card's link to the window's terminal.
func askTerminalLink(v MirrorAskLiveView) g.Node {
	return A(Href(v.Ref.TerminalPath()), hx("hx-boost", "false"), Class("font-semibold text-accent underline"), g.Text("Open the terminal"))
}

// MirrorAskLive is one card of the live region.
func MirrorAskLive(v MirrorAskLiveView) g.Node {
	label := v.agent() + " is asking"
	status := func(cls, text string, link bool) g.Node {
		return P(g.Attr("role", "status"), Class("text-xs "+cls), g.Text(text), g.If(link, g.Group{g.Text(" "), askTerminalLink(v)}))
	}
	var body g.Node
	switch v.State {
	case AskStatePending:
		if v.Unanswerable != "" {
			body = g.Group{askReadOnly(v.Questions, nil), status("text-muted", v.whyNotHere(), true)}
		} else {
			body = askForm(v)
		}
	case AskStateTyping:
		label = "typing it in…"
		body = g.Group{askReadOnly(v.Questions, v.Answers), status("text-fg2", "Typing your answer into the terminal…", false)}
	case AskStateFailed:
		label = "answer in the terminal"
		body = g.Group{askReadOnly(v.Questions, nil), status("text-muted", v.Note, true)}
		if v.Message && v.Unanswerable == "" {
			body = g.Group{body, askMessageForm(v)}
		}
		switch {
		case v.Retry && v.Unanswerable == "" && v.Chosen != nil:
			// The picker holds part of THIS answer: Try again resends it as
			// it is — never another, which the picker would not take.
			label = "not typed in yet"
			body = g.Group{askReadOnly(v.Questions, askq.AnswersOf(v.Questions, v.Chosen)), status("text-muted", v.Note, true), askRetryForm(v)}
		case v.Retry && v.Unanswerable == "":
			label = "not typed in yet"
			body = g.Group{status("text-muted", v.Note, true), askForm(v)}
		}
	case AskStateAnswered:
		label = "answered here"
		body = g.Group{askReadOnly(v.Questions, v.Answers), status("text-accent", "Answered here — "+v.agent()+" has it.", false)}
	case AskStateAnsweredTerminal:
		label = "answered in the terminal"
		body = g.Group{askReadOnly(v.Questions, v.Answers), status("text-muted", "Answered in the terminal.", false)}
	case AskStateDeclined:
		label = "dismissed"
		body = g.Group{askReadOnly(v.Questions, nil), status("text-muted", "Dismissed in the terminal — not answered.", false)}
	case AskStateSuperseded:
		label = "replaced"
		body = g.Group{askReadOnly(v.Questions, nil), status("text-muted", "Claude asked a newer question in this session, so this one is no longer on the terminal's screen.", false)}
	default:
		label = "no answer seen"
		why := "No answer was seen for a long time; if it is still on the terminal's screen, answer it there."
		if v.Note != "" {
			why = v.Note
		}
		body = g.Group{askReadOnly(v.Questions, nil), status("text-muted", why, true)}
	}
	// An open question the terminal still shows can be dismissed from here.
	sent := ""
	if v.Sent != "" {
		note := P(g.Attr("role", "status"), g.Attr("data-ask-sent-note", ""), Class("text-xs text-fg2"), g.Text(v.Sent))
		if v.SentShowing {
			sent = "showing"
			body = g.Group{note, body}
		} else {
			sent = "gone"
			body = g.Group{askReadOnly(v.Questions, nil), note}
		}
	}
	if v.CanCancel && sent != "gone" && (v.State == AskStatePending || v.State == AskStateFailed) {
		body = g.Group{body, askCancelControl(v)}
	}
	if v.CanDismiss && v.State == AskStatePending {
		body = g.Group{body, askDismissForm(v)}
	}
	if v.Record != "" && (v.State == AskStateFailed || v.Error != "") {
		body = g.Group{body, A(Href(v.Record), hx("hx-boost", "false"), g.Attr("data-ask-record", ""),
			Class("inline-flex min-h-[44px] items-center text-xs text-accent underline"), g.Text("What happened (the failure's record)"))}
	}
	return Section(
		g.Attr("data-ask-live", ""),
		g.Attr("data-ask-tool", v.ToolID),
		g.Attr("data-ask-row", MirrorAskRowID(v.ToolID)),
		g.Attr("data-ask-state", v.State),
		g.Attr("data-ask-sent", sent),
		g.Attr("aria-label", v.agent()+" is asking"),
		Class(askCardClass),
		askCardHead(label),
		Div(Class("flex flex-col gap-3 px-3 pb-3"), askApproval(v), body),
	)
}

// MirrorAsksLive is the live region's content: one card per view.
func MirrorAsksLive(vs []MirrorAskLiveView) g.Node {
	out := make([]g.Node, 0, len(vs))
	for _, v := range vs {
		out = append(out, MirrorAskLive(v))
	}
	return g.Group(out)
}

// mirrorAsksRegion is the page's live region: empty and hidden until the poll
// (askScript) fills it.
//
// 🔴 IT IS THE LAST CHILD OF THE CONVERSATION (#mv-log), IN ITS FLOW — NEVER A
// BOX BETWEEN THE CONVERSATION AND THE COMPOSER, AND NEVER fixed/absolute. The
// operator's report: "ask user question shows as an overlay and makes it
// impossible to see the conversation preceding the question". It was a region
// of its own above the composer, up to 70% of the screen tall, so a long
// question left the conversation a strip of about a hundred pixels (measured at
// 412×915: 110px). Inside the one scroll region the card is read like the
// message it follows, the conversation keeps the whole screen above the
// composer, and scrolling up shows everything before the question. The
// conversation's script keeps it last: a row is inserted before it and a reset
// keeps it (mirrorViewScript's tail). askScript scrolls a newly arrived card
// into view. Pinned by the "end of the conversation" spec in
// e2e/tests/mirror-ask.spec.ts and TestTheLiveRegionIsTheConversationsLastChild.
func mirrorAsksRegion(ref MirrorRef) g.Node {
	return Section(
		ID(mirrorAsksID),
		g.Attr("data-src", MirrorAsksSrc(ref)),
		g.Attr("aria-label", "Questions from Claude"),
		g.Attr("aria-live", "polite"),
		g.Attr("hidden", ""),
		Class("flex shrink-0 flex-col gap-2"),
	)
}

// mirrorAsksID is the live region's element id.
const mirrorAsksID = "mv-asks"

// askForm is a pending question set's form: one fieldset per question and
// one Submit.
//
// Each "Other" box carries the microphone (dictate.go) when v.Dictate is set:
// ✓ puts the transcript in the box (which chooses "Other", as typing does),
// and ↑ — drawn in the Submit's place, every box's before it — puts it there
// and clicks THIS Submit, so a spoken answer is sent exactly as a typed one,
// step-up and all (askScript's send).
func askForm(v MirrorAskLiveView) g.Node {
	base := "ask" + MirrorAskRowID(v.ToolID)[2:]
	submitID := base + "-submit"
	sets := make([]g.Node, 0, len(v.Questions))
	var arrows []g.Node
	for i, q := range v.Questions {
		idx := strconv.Itoa(i)
		kind := "radio"
		if q.MultiSelect {
			kind = "checkbox"
		}
		name := "a" + idx
		opts := make([]g.Node, 0, len(q.Options)+1)
		for j, o := range q.Options {
			id := base + "-" + idx + "-" + strconv.Itoa(j)
			value := o.Label
			if v.ByIndex {
				value = strconv.Itoa(j)
			}
			opts = append(opts, Label(For(id), Class("flex min-h-[44px] cursor-pointer items-start gap-2 rounded-lg px-2 py-2 hover:bg-s2"),
				Input(Type(kind), ID(id), Name(name), Value(value),
					Class("mt-0.5 h-5 w-5 shrink-0 cursor-pointer rounded border-edge bg-s2 text-accent"+focusRing)),
				Span(Class("flex min-w-0 flex-col"),
					Span(Class("break-words text-fg"), g.Text(o.Label)),
					g.If(o.Description != "", Span(Class("break-words text-xs text-muted"), g.Text(o.Description))),
					g.If(o.Preview != "", Pre(g.Attr("data-ask-preview", ""),
						Class("mt-1 whitespace-pre-wrap break-words rounded-lg bg-s2 px-2 py-1 font-mono text-[11px] text-fg2"), g.Text(o.Preview))))))
		}
		// A question the terminal draws with previews has no row for an
		// answer of one's own (askq.Question.Previews): no "Other" here either.
		if !q.Previews() && !v.NoOther && !(i < len(v.NoOtherFor) && v.NoOtherFor[i]) {
			otherID := base + "-" + idx + "-other"
			textID := otherID + "-text"
			mic := dictateBoxFor(v.Dictate, textID, otherID+"-dictate", submitID, DictateSendPill, false)
			arrows = append(arrows, mic.send)
			opts = append(opts, Div(Class("flex flex-col gap-1 rounded-lg px-2 py-2"),
				Label(For(otherID), Class("flex min-h-[44px] cursor-pointer items-center gap-2"),
					Input(Type(kind), ID(otherID), Name(name), Value(askq.OtherValue),
						Class("h-5 w-5 shrink-0 cursor-pointer rounded border-edge bg-s2 text-accent"+focusRing)),
					Span(Class("text-fg"), g.Text("Other"))),
				Div(Class("flex min-w-0 items-end gap-2"),
					Textarea(ID(textID), Name("o"+idx), Rows("2"), MaxLength(strconv.Itoa(askq.MaxFreeText)),
						g.Attr("data-ask-other-text", ""), g.Attr("data-ask-other-for", otherID),
						g.Attr("aria-label", "Your own answer: "+q.Question),
						g.Attr("placeholder", "Type your own answer, or leave blank to skip"),
						Class("w-full min-w-0 flex-1 resize-y rounded-lg bg-s2 px-3 py-2 text-sm text-fg ring-1 ring-inset ring-line"+focusRing)),
					mic.wave, mic.mic),
				mic.note,
			))
		}
		sets = append(sets, FieldSet(g.Attr("data-ask-question", ""), Class("flex min-w-0 flex-col gap-1"),
			Legend(Class("flex flex-col gap-1"), askQuestionHead(q)),
			g.If(q.MultiSelect, P(Class("text-[11px] text-muted"), g.Text("Choose any number"))),
			g.Group(opts)))
	}
	hidden := func(n, val string) g.Node { return Input(Type("hidden"), Name(n), Value(val)) }
	submit := "Submit answers"
	if v.Retry {
		submit = "Try again"
	}
	return Form(
		g.Attr("data-ask-form", ""),
		Method("post"),
		Action(ownerPath(MirrorAskPath, v.Ref.Owner)),
		Class("flex flex-col gap-4"),
		hidden("host", v.Ref.Host), hidden("session", v.Ref.Session),
		g.If(v.Ref.Window != "", hidden("window", v.Ref.Window)),
		hidden("tool", v.ToolID),
		P(g.Attr("data-ask-error", ""), g.Attr("role", "alert"), g.If(v.Error == "", g.Attr("hidden", "")),
			Class("break-words rounded-lg bg-danger/15 px-3 py-2 text-xs text-fg"), g.Text(v.Error)),
		g.Group(sets),
		Div(Class("flex flex-wrap items-center gap-2"),
			g.Group(arrows),
			Button(Type("submit"), g.Attr("data-ask-submit", ""), Class(composerSendClass), ID(submitID), g.Text(submit)),
			Span(Class("text-xs text-muted"), g.Text(v.terminalNote("The terminal shows this question too — whichever is answered first counts.")))),
	)
}

// askMessageForm is a failed card's "Send as a message": the card's call and
// nothing else — the server sends the answer muster was typing (never one the
// page names), dismissing the picker first if it is still on screen.
func askMessageForm(v MirrorAskLiveView) g.Node {
	hidden := func(n, val string) g.Node { return Input(Type("hidden"), Name(n), Value(val)) }
	return Form(g.Attr("data-ask-form", ""), g.Attr("data-ask-message", ""), Method("post"), Action(ownerPath(MirrorAskMessagePath, v.Ref.Owner)), Class("flex flex-col gap-2"),
		hidden("host", v.Ref.Host), hidden("session", v.Ref.Session),
		g.If(v.Ref.Window != "", hidden("window", v.Ref.Window)),
		hidden("tool", v.ToolID),
		P(g.Attr("data-ask-error", ""), g.Attr("role", "alert"), g.Attr("hidden", ""),
			Class("break-words rounded-lg bg-danger/15 px-3 py-2 text-xs text-fg")),
		Div(Class("flex flex-wrap items-center gap-2"),
			Button(Type("submit"), g.Attr("data-ask-submit", ""), Class(composerSendClass), g.Text("Send as a message")),
			Span(Class("text-xs text-muted"), g.Text("Dismisses the picker if it is still there, then sends your answer to "+v.agent()+" as a message."))))
}

// askDismissForm is a Codex question's "Dismiss".
func askDismissForm(v MirrorAskLiveView) g.Node {
	hidden := func(n, val string) g.Node { return Input(Type("hidden"), Name(n), Value(val)) }
	return Form(g.Attr("data-ask-form", ""), g.Attr("data-ask-dismiss", ""), Method("post"), Action(ownerPath(MirrorAskCancelPath, v.Ref.Owner)), Class("flex flex-col gap-2"),
		hidden("host", v.Ref.Host), hidden("session", v.Ref.Session),
		g.If(v.Ref.Window != "", hidden("window", v.Ref.Window)),
		hidden("tool", v.ToolID),
		P(g.Attr("data-ask-error", ""), g.Attr("role", "alert"), g.Attr("hidden", ""),
			Class("break-words rounded-lg bg-danger/15 px-3 py-2 text-xs text-fg")),
		Div(Class("flex flex-wrap items-center gap-2"),
			Button(Type("submit"), g.Attr("data-ask-submit", ""),
				Class("press inline-flex min-h-[44px] items-center rounded-lg px-3 text-xs font-medium text-fg2 ring-1 ring-inset ring-edge hover:bg-s2"+focusRing), g.Text("Dismiss")),
			Span(Class("text-xs text-muted"), g.Text("Puts the question away here. "+v.agent()+" is told nothing."))))
}

// askRetryForm is a fixed retry: Chosen, as hidden fields, and "Try again" —
// the same answer, posted as a form would post it (askq.FromForm).
func askRetryForm(v MirrorAskLiveView) g.Node {
	hidden := func(n, val string) g.Node { return Input(Type("hidden"), Name(n), Value(val)) }
	var fields []g.Node
	for i, q := range v.Questions {
		if i >= len(v.Chosen) {
			break
		}
		idx := strconv.Itoa(i)
		for _, p := range v.Chosen[i].Picks {
			if p >= 0 && p < len(q.Options) {
				fields = append(fields, hidden("a"+idx, q.Options[p].Label))
			}
		}
		if v.Chosen[i].Other != "" {
			fields = append(fields, hidden("a"+idx, askq.OtherValue), hidden("o"+idx, v.Chosen[i].Other))
		}
	}
	return Form(g.Attr("data-ask-form", ""), g.Attr("data-ask-retry", ""), Method("post"), Action(ownerPath(MirrorAskPath, v.Ref.Owner)), Class("flex flex-col gap-2"),
		hidden("host", v.Ref.Host), hidden("session", v.Ref.Session),
		g.If(v.Ref.Window != "", hidden("window", v.Ref.Window)),
		hidden("tool", v.ToolID), g.Group(fields),
		P(g.Attr("data-ask-error", ""), g.Attr("role", "alert"), g.Attr("hidden", ""),
			Class("break-words rounded-lg bg-danger/15 px-3 py-2 text-xs text-fg")),
		Div(Class("flex flex-wrap items-center gap-2"),
			Button(Type("submit"), g.Attr("data-ask-submit", ""), Class(composerSendClass), g.Text("Try again"))))
}

// askCancelControl is a card's "Cancel question": it opens a dialog that
// names the window, and only the dialog's "Send Esc" asks muster to dismiss
// the picker (MirrorAskCancelPath). A DOM dialog, never window.confirm() —
// native dialogs are suppressed in an installed standalone PWA.
func askCancelControl(v MirrorAskLiveView) g.Node {
	base := "askc" + MirrorAskRowID(v.ToolID)[2:]
	hidden := func(n, val string) g.Node { return Input(Type("hidden"), Name(n), Value(val)) }
	name := v.WindowName
	if name == "" {
		name = "this window"
	}
	return Div(g.Attr("data-ask-cancel-control", ""), Class("flex flex-col gap-1"),
		Div(Class("flex flex-wrap items-center gap-2"),
			Button(Type("button"), g.Attr("data-ask-cancel", ""), g.Attr("aria-haspopup", "dialog"),
				Class("press inline-flex min-h-[44px] items-center rounded-lg px-3 text-xs font-medium text-fg2 ring-1 ring-inset ring-edge hover:bg-s2"+focusRing),
				g.Text("Cancel question"))),
		P(g.Attr("data-ask-cancel-note", ""), g.Attr("role", "alert"), g.Attr("hidden", ""),
			Class("break-words rounded-lg bg-danger/15 px-3 py-2 text-xs text-fg")),
		Dialog(g.Attr("data-ask-cancel-dialog", ""), g.Attr("aria-labelledby", base+"-title"),
			Class("m-auto w-[calc(100%-2rem)] max-w-sm rounded-2xl bg-s1 p-4 text-sm text-fg shadow-2xl ring-1 ring-line backdrop:bg-black/60"),
			Form(g.Attr("data-ask-cancel-form", ""), Method("post"), Action(ownerPath(MirrorAskCancelPath, v.Ref.Owner)), Class("flex flex-col gap-3"),
				hidden("host", v.Ref.Host), hidden("session", v.Ref.Session),
				g.If(v.Ref.Window != "", hidden("window", v.Ref.Window)),
				hidden("tool", v.ToolID),
				P(ID(base+"-title"), Class("break-words font-medium"), g.Text("Send Esc to "),
					Span(g.Attr(askCancelNameAttr, ""), g.Text(name)), g.Text("? The question is dismissed.")),
				Div(Class("flex flex-wrap justify-end gap-2"),
					Button(Type("button"), g.Attr("data-ask-cancel-keep", ""),
						Class("press inline-flex min-h-[44px] items-center rounded-lg px-3 text-sm text-fg2 ring-1 ring-inset ring-edge hover:bg-s2"+focusRing),
						g.Text("Keep it")),
					Button(Type("submit"), g.Attr("data-ask-cancel-confirm", ""),
						Class("press inline-flex min-h-[44px] items-center rounded-lg bg-danger px-3 text-sm font-semibold text-on-danger hover:bg-danger/90"+focusRing),
						g.Text("Send Esc"))))))
}

// askCancelNameAttr marks the window's name in a "Cancel question" dialog
// (askCancelControl), which a rename's in-place answer sets (Renamed.Name,
// renameScript).
const askCancelNameAttr = "data-ask-cancel-name"

// askScript polls the window's live region and sends a form's answers.
//
// 🔴 A PENDING CARD IS NEVER REDRAWN WHILE IT STAYS PENDING: a poll that lists
// it as pending again leaves it alone, so what a person has chosen or typed is
// not thrown away. Any other state (typing, answered here or in the terminal,
// dismissed) replaces it; a card the server no longer lists (a few minutes
// after it ended) is removed. A card whose call the conversation (#mv-log)
// holds as a result row — the element with the card's data-ask-row id, in
// the history state — is hidden while that row is there, whichever arrived
// first (tidy, on every poll and on every change to the conversation).
//
// It polls when the page's socket says the window's questions changed (a
// message of type "asks"), so a question shows the moment its hook registers
// it — and every few seconds besides, for a socket that is down.
func askScript() g.Node {
	return Script(g.Raw(`
(function () {
` + pageLeaveJS + `
  var region = document.getElementById('mv-asks');
  if (!region) return;
  var busy = false, again = false;
  var log = document.getElementById('mv-log');
  function frag(html) { var t = document.createElement('template'); t.innerHTML = html; return t.content; }
  // A card whose call the conversation has drawn from its result (the row
  // data-ask-row names, in the history state) is hidden, so the question is on
  // the page once; it shows again if that row goes. Hidden, not removed: the
  // server lists it for a few minutes more, and a removed card would come back
  // with the next poll.
  function drawn(card) {
    var row = log && document.getElementById(card.getAttribute('data-ask-row'));
    return !!(row && log.contains(row) && row.getAttribute('data-ask-state') === '` + AskStateHistory + `');
  }
  // A card that shows for the first time is scrolled into view in the
  // conversation it ends (mirrorAsksRegion): wholly, when it fits — the
  // conversation's end, the messages before it above — else from its start, so
  // the question is read from its first line. Once per question: a poll or a
  // redraw of the same card never moves a reader who has scrolled away.
  //
  // Of several shown at once, a PENDING one. A view opened on a pending
  // question polls the cards before the conversation is drawn, so a card that
  // has ended — answered, dismissed — shows too until the conversation's row
  // for it hides it (drawn); revealing that one instead marked the pending
  // question shown, and it never was (measured in the e2e suite: question 1
  // 400 px above the screen at 412×915).
  function pending(card) { return card.getAttribute('data-ask-state') === '` + AskStatePending + `'; }
  //
  // 🔴 THE CARD HOLDS THE CONVERSATION'S END UNTIL THE READER MOVES (held). A
  // view opened on a question already pending draws the card BEFORE the
  // conversation (its poll is faster than the transcript's first batch,
  // measured 34 ms against 44 ms): a reveal then is on an empty log, and the
  // reset batch that follows sticks to the bottom — question 1 ended up
  // hundreds of pixels above the screen. So the revealed card is held: the
  // conversation's every scroll to its end (mirrorViewScript's toEnd, through
  // window.musterAskHold — a batch, a snapshot's paint, a resize) reveals the
  // card again instead, until the reader scrolls, touches, clicks or types, or
  // the card goes or changes state.
  var revealed = {}, held = null;
  function reveal(card) {
    if (!log || !log.contains(card)) return;
    var lr = log.getBoundingClientRect(), cr = card.getBoundingClientRect();
    if (cr.height <= lr.height) log.scrollTop = log.scrollHeight;
    else log.scrollTop += cr.top - lr.top - 12;
  }
  function hold() {
    if (held && (held.hidden || !region.contains(held))) held = null;
    if (held) reveal(held);
  }
  window.musterAskHold = hold;
  ['wheel', 'touchstart', 'pointerdown', 'keydown'].forEach(function (t) {
    pageOn(document, t, function () { held = null; }, { capture: true, passive: true });
  });
  // 🔴 A CALL WITH NO RESULT IS SHOWN BY ITS LIVE CARD WHEN THERE IS ONE: the
  // conversation's "asking…" row (data-ask-state waiting) is the fallback for
  // a question muster tracks nothing of, so it is hidden while a live card
  // names it (data-ask-row) — and shows again if the card goes.
  function tidy() {
    var any = false, fresh = null, carded = {};
    region.querySelectorAll('[data-ask-live]').forEach(function (c) {
      var hide = drawn(c);
      if (c.hidden !== hide) c.hidden = hide;
      if (hide) return;
      carded[c.getAttribute('data-ask-row')] = true;
      any = true;
      var tool = c.getAttribute('data-ask-tool');
      if (revealed[tool]) return;
      revealed[tool] = true;
      if (!fresh || (!pending(fresh) && pending(c))) fresh = c;
    });
    region.hidden = !any;
    if (log) log.querySelectorAll('[data-ask][data-ask-state="` + AskStateWaiting + `"]').forEach(function (row) {
      var hide = !!carded[row.id];
      if (row.hidden !== hide) row.hidden = hide;
    });
    if (fresh) { held = fresh; reveal(fresh); }
  }
  // The conversation draws (and redraws) its rows on its own socket, before or
  // after this region's poll: either order ends with tidy().
  if (log && typeof MutationObserver === 'function') new MutationObserver(tidy).observe(log, { childList: true, subtree: true });
  function merge(html) {
    var got = frag(html), seen = {};
    Array.prototype.slice.call(got.querySelectorAll('[data-ask-live]')).forEach(function (card) {
      var tool = card.getAttribute('data-ask-tool');
      seen[tool] = true;
      var cur = region.querySelector('[data-ask-live][data-ask-tool="' + CSS.escape(tool) + '"]');
      if (!cur) { region.appendChild(card); return; }
      // The same state, and no dismissal's note on either: left alone (what
      // a person chose stays). A note (data-ask-sent) is the dismissal's
      // answer only, so the next poll's card replaces it.
      if (cur.getAttribute('data-ask-state') === card.getAttribute('data-ask-state') &&
          (cur.getAttribute('data-ask-sent') || '') === (card.getAttribute('data-ask-sent') || '')) return;
      cur.replaceWith(card);
    });
    region.querySelectorAll('[data-ask-live]').forEach(function (c) { if (!seen[c.getAttribute('data-ask-tool')]) c.remove(); });
    tidy();
    revealMics();
  }
  // A card drawn here is put in by this script, not by htmx: its "Other"
  // boxes' mics are shown by the dictation script's reveal event (dictate.go
  // DictateRevealEvent), which also lets go of a recording whose card went.
  function revealMics() { try { region.dispatchEvent(new Event('` + DictateRevealEvent + `', { bubbles: true })); } catch (e) {} }
  function poll() {
    if (busy || document.hidden) return;
    busy = true;
    fetch(region.getAttribute('data-src'), { credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest' } })
      .then(function (r) { return r.ok ? r.text().then(merge) : null; })
      .catch(function () {})
      .then(function () { busy = false; if (again) { again = false; poll(); } });
  }
  // The socket says when the window's questions change (type "asks"); the
  // interval is the fallback for a socket that is down.
  window.musterAskPoll = function () { if (busy) { again = true; return; } poll(); };
  pageEvery(poll, 3000);
  pageOn(document, 'visibilitychange', poll);
  poll();
  function send(form) {
    var card = form.closest('[data-ask-live]');
    var err = form.querySelector('[data-ask-error]');
    var btn = form.querySelector('[data-ask-submit]');
    // The note is at the form's top and Submit at its end: on a phone it was
    // off the screen, and a refused answer looked like nothing happened.
    function say(msg) {
      if (!err) return;
      err.textContent = msg || '';
      err.hidden = !msg;
      if (msg) err.scrollIntoView({ block: 'nearest' });
    }
    say('');
    if (btn) btn.disabled = true;
    var body = new URLSearchParams(new FormData(form));
    // The door the answer came from (the answer-attempt log): the card in
    // the Android app's shell, or in a browser.
    body.set('door', window.musterApp ? 'phone' : 'card');
    fetch(form.getAttribute('action'), { method: 'POST', body: body, credentials: 'same-origin',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-Requested-With': 'XMLHttpRequest' } })
      .then(function (r) {
        if (r.status === 403 && r.headers.get('X-Muster-Step-Up') && window.musterStepUp) {
          window.musterStepUp.stale();
          window.musterStepUp.ask('', function () { return send(form); });
          return;
        }
        return r.text().then(function (t) {
          var got = r.headers.get('X-Ask-State') ? frag(t).querySelector('[data-ask-live]') : null;
          if (got && card) { card.replaceWith(got); tidy(); revealMics(); return; }
          if (!r.ok) say(t.trim() || ('Not sent (HTTP ' + r.status + ')'));
        });
      }, function () { say(navigator.onLine === false ? 'You are offline — the answers were not sent.' : 'The answers were not sent.'); })
      .then(function () { if (btn && document.body.contains(btn)) btn.disabled = false; });
  }
  pageOn(document, 'submit', function (e) {
    var cf = e.target && e.target.closest && e.target.closest('form[data-ask-cancel-form]');
    if (cf && typeof fetch === 'function') { e.preventDefault(); cancelAsk(cf); return; }
    var form = e.target && e.target.closest && e.target.closest('form[data-ask-form]');
    if (!form || typeof fetch !== 'function') return;
    e.preventDefault();
    send(form);
  });
  // "Cancel question" opens its dialog; "Keep it" closes it, sending nothing.
  pageOn(document, 'click', function (e) {
    var t = e.target && e.target.closest ? e.target : null;
    if (!t) return;
    var open = t.closest('[data-ask-cancel]');
    if (open) {
      var d = open.closest('[data-ask-cancel-control]').querySelector('[data-ask-cancel-dialog]');
      if (d && !d.open) d.showModal();
      return;
    }
    var keep = t.closest('[data-ask-cancel-keep]');
    if (keep) { var kd = keep.closest('dialog'); if (kd) kd.close(); }
  });
  function cancelAsk(form) {
    var card = form.closest('[data-ask-live]');
    var ctl = form.closest('[data-ask-cancel-control]');
    var note = ctl && ctl.querySelector('[data-ask-cancel-note]');
    var dlg = form.closest('dialog');
    var btn = form.querySelector('[data-ask-cancel-confirm]');
    function say(msg) { if (!note) return; note.textContent = msg || ''; note.hidden = !msg; }
    say('');
    if (btn) btn.disabled = true;
    var cbody = new URLSearchParams(new FormData(form));
    cbody.set('door', window.musterApp ? 'phone' : 'card');
    fetch(form.getAttribute('action'), { method: 'POST', body: cbody, credentials: 'same-origin',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-Requested-With': 'XMLHttpRequest' } })
      .then(function (r) {
        return r.text().then(function (t) {
          if (dlg && dlg.open) dlg.close();
          var got = r.headers.get('X-Ask-State') ? frag(t).querySelector('[data-ask-live]') : null;
          if (got && card) { card.replaceWith(got); tidy(); revealMics(); return; }
          if (!r.ok) say(t.trim() || ('Not sent (HTTP ' + r.status + ')'));
        });
      }, function () { if (dlg && dlg.open) dlg.close(); say('Not sent — check your connection.'); })
      .then(function () { if (btn && document.body.contains(btn)) btn.disabled = false; });
  }
  // Typing an answer of one's own chooses "Other".
  pageOn(document, 'input', function (e) {
    var t = e.target;
    if (!t || !t.matches || !t.matches('[data-ask-other-text]')) return;
    var box = document.getElementById(t.getAttribute('data-ask-other-for'));
    if (box && t.value.trim()) box.checked = true;
  });
})();
`))
}
