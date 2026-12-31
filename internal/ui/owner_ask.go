package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE CHIEF'S QUESTION CARD — ask_owner in the chief's chat.
//
// The chief asks its owner something with a choice in it ("Claude, or an
// OpenRouter model?") by calling ask_owner (internal/api owner_ask.go), which
// ends its turn. The chat draws the call as a card: the question, one button per
// option, and an "Other" box for an answer of the owner's own. Tapping an option
// (or sending Other) sends that text as the owner's NEXT CHAT MESSAGE, through the
// same composer a typed message goes through — so the chief reads the answer the
// way it reads anything the owner types, and the transcript records it.
//
// 🔴 THE CARD'S STATE IS READ FROM THE TRANSCRIPT, NEVER STORED. A card is
// answered when a message of the owner's follows it in the conversation, and that
// message is the answer; otherwise it is waiting. So a reload, a second device and
// the chat.reply refetch all draw the same card from the same rows, and there is no
// second record of the answer to disagree with the conversation.

// OwnerAskTool is the tool's name; a claude-code chief's calls carry the MCP
// prefix (OwnerAskToolName reads both).
const OwnerAskTool = "ask_owner"

// The bounds an ask_owner call must keep. internal/api refuses a call outside
// them (DecodeOwnerAsk), and the card relies on them to lay out on a phone.
const (
	OwnerAskQuestionMax    = 1000
	OwnerAskOptionsMax     = 8
	OwnerAskLabelMax       = 120
	OwnerAskDescriptionMax = 300
	// OwnerAskOtherMax caps the "Other" answer's box; the composer's own limit
	// still applies to what is sent.
	OwnerAskOtherMax = 2000
)

// OwnerAskOption is one choice: its label (what is sent when tapped) and an
// optional description.
type OwnerAskOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// OwnerAsk is an ask_owner call's arguments.
type OwnerAsk struct {
	Question string           `json:"question"`
	Options  []OwnerAskOption `json:"options"`
	Multi    bool             `json:"multi,omitempty"`
	// Proposes is the one route the question proposes and the option that
	// approves it (internal/api ask_answer_authority.go checks it); nil for
	// none. The chat card draws nothing of it: muster's own line, the session
	// and the text are stored at the head of the question the Attention view,
	// the ask page and the phone show.
	Proposes *OwnerAskProposal `json:"proposes,omitempty"`
	// MessageID is the plugin message the question is about, 0 for none
	// (internal/api askAbout checks it).
	MessageID int64 `json:"message_id,omitempty"`
}

// OwnerAskProposal is ask_owner's proposes: the route — the tool, the session
// and the exact text. Its options are muster's (internal/api), never the
// chief's: a proposing call names none.
type OwnerAskProposal struct {
	Tool    string `json:"tool"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// DecodeOwnerAsk decodes and checks ask_owner's arguments as the TOOL receives
// them: THE one reading of them (ReadOwnerAskCall is the same reading of a
// stored call). Unknown fields are refused, text is trimmed, and the error says
// what to fix.
func DecodeOwnerAsk(arguments string) (OwnerAsk, error) { return decodeOwnerAsk(arguments, true) }

// ReadOwnerAskCall is DecodeOwnerAsk for a STORED call's arguments, as the
// chat draws the call (its card) and matches it to its stored ask: every
// check the same, but a field the tool does not take is ignored.
//
// 🔴 A STORED CALL IS NOT WHAT THE TOOL RECEIVED. An opencode runtime records
// the arguments its model WROTE (ccd's ocTurnOutcome stores opencode's
// recorded tool input), and its MCP client sends the tool only the fields the
// tool's schema declares: a model that adds one of its own (a "context" or a
// "headline", attention_ask's fields) has its question filed, while the
// stored call keeps the extra field. Read strictly, that call drew a plain
// tool row and matched no ask: the owner was notified of a question its chat
// never showed.
func ReadOwnerAskCall(arguments string) (OwnerAsk, error) { return decodeOwnerAsk(arguments, false) }

// decodeOwnerAsk is the one reading; strict refuses a field the tool does not
// take.
func decodeOwnerAsk(arguments string, strict bool) (OwnerAsk, error) {
	var in OwnerAsk
	raw := strings.TrimSpace(arguments)
	if raw == "" {
		raw = "{}"
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(&in); err != nil || dec.More() {
		return OwnerAsk{}, errors.New("arguments are {question, options: [{label, description?}], multi?, message_id?} or {question, proposes, message_id?}")
	}
	in.Question = strings.TrimSpace(in.Question)
	switch {
	case in.MessageID < 0:
		return OwnerAsk{}, errors.New("message_id is a plugin message's id, or left out")
	case in.Question == "":
		return OwnerAsk{}, errors.New("question is required")
	case utf8.RuneCountInString(in.Question) > OwnerAskQuestionMax:
		return OwnerAsk{}, errors.New("question is over " + strconv.Itoa(OwnerAskQuestionMax) + " characters: shorten it")
	case in.Proposes != nil && (len(in.Options) > 0 || in.Multi):
		return OwnerAsk{}, errors.New("with proposes, leave options and multi out: muster sets the card's two buttons itself")
	case in.Proposes != nil:
		return in, nil
	case len(in.Options) == 0:
		return OwnerAsk{}, errors.New("options is required: at least one {label}; your owner can always type their own answer too")
	case len(in.Options) > OwnerAskOptionsMax:
		return OwnerAsk{}, errors.New("at most " + strconv.Itoa(OwnerAskOptionsMax) + " options")
	}
	seen := map[string]bool{}
	for i := range in.Options {
		o := &in.Options[i]
		o.Label, o.Description = strings.TrimSpace(o.Label), strings.TrimSpace(o.Description)
		switch {
		case o.Label == "":
			return OwnerAsk{}, errors.New("every option needs a label")
		case utf8.RuneCountInString(o.Label) > OwnerAskLabelMax:
			return OwnerAsk{}, errors.New("an option's label is over " + strconv.Itoa(OwnerAskLabelMax) + " characters: put the detail in its description")
		case utf8.RuneCountInString(o.Description) > OwnerAskDescriptionMax:
			return OwnerAsk{}, errors.New("an option's description is over " + strconv.Itoa(OwnerAskDescriptionMax) + " characters")
		case seen[strings.ToLower(o.Label)]:
			return OwnerAsk{}, errors.New("two options have the label " + strconv.Quote(o.Label) + ": each must differ")
		}
		seen[strings.ToLower(o.Label)] = true
	}
	return in, nil
}

// musterToolIs is MusterToolIs (tool_labels.go), this package's spelling.
func musterToolIs(name, base string) bool { return MusterToolIs(name, base) }

// The states an owner-ask card is drawn in (data-owner-ask-state).
const (
	OwnerAskWaiting  = "waiting"
	OwnerAskAnswered = "answered"
)

// ownerAskCard draws one ask_owner call. answered says a message of the owner's
// follows it in the conversation, and answer is that message; dictate is the
// microphone path its "Other" box carries ("" for none: ownerAskForm).
func ownerAskCard(toolID string, ask OwnerAsk, answered bool, answer, dictate string) g.Node {
	if answered {
		return ownerAskCardAs(toolID, ask, OwnerAskAnswered, answer, answer, 0, "", dictate)
	}
	return ownerAskCardAs(toolID, ask, OwnerAskWaiting, "", "", 0, "", dictate)
}

// ownerAskCardAs draws a card in state: chose is the answer an option is
// matched against, shown the line under the options (the answer, or why a card
// closed); askID, when the card is stored, is its attention ask; answerPath a
// waiting stored card's answer route (OwnerCardState.AnswerPath); dictate the
// microphone path a waiting card's "Other" box carries.
func ownerAskCardAs(toolID string, ask OwnerAsk, state, chose, shown string, askID int64, answerPath, dictate string) g.Node {
	base := "oa-" + toolRowID(toolID)[2:]
	qid := base + "-q"
	answered := state == OwnerAskAnswered
	label := map[string]string{OwnerAskWaiting: "waiting for you", OwnerAskAnswered: "answered", OwnerAskClosed: "closed"}[state]
	answer := shown
	head := Div(Class("flex min-h-[44px] items-center gap-2 px-3 py-2 text-xs font-medium text-fg2"),
		Span(Class("shrink-0"), g.Attr("aria-hidden", "true"), g.Text("❓")),
		Span(Class("min-w-0 truncate"), g.Text("Chief is asking")),
		Span(g.Attr("data-owner-ask-label", ""), Class("ml-auto shrink-0 text-muted"), g.Text(label)))
	// The question and the answer are ask text (AskTextHTML: markdown, every
	// hidden code point a visible flag), as on the Asks page's card.
	question := Div(ID(qid), g.Attr("data-owner-ask-question", ""), Class("whitespace-pre-wrap break-words font-medium text-fg"), g.Raw(AskTextHTML(ask.Question)))

	var body g.Node
	if ask.Proposes != nil {
		// A card that PROPOSES A ROUTE is approved on the card muster draws
		// whole (the asks queue, the ask page: AskProposalHTML), never by a
		// line sent from this chat.
		body = P(g.Attr("data-owner-ask-proposes", ""), Class("break-words text-xs text-fg2"),
			g.Text("This question proposes sending a text to one of your sessions. "),
			g.If(askID > 0, A(Href("/asks/asks/"+strconv.FormatInt(askID, 10)), Class("font-semibold text-accent"),
				g.Text("Open it to see the text and decide"))))
	} else if state == OwnerAskClosed {
		body = P(g.Attr("data-owner-ask-closed", ""), g.Attr("role", "status"), Class("break-words text-xs text-muted"),
			g.Text("Not answered: this question "+shown+"."))
	} else if answered {
		opts := make([]g.Node, 0, len(ask.Options))
		for _, o := range ask.Options {
			chosen := ownerAskChose(ask, o.Label, chose)
			opts = append(opts, Li(g.If(chosen, g.Attr("data-owner-ask-chosen", "")),
				Class("break-words "+map[bool]string{true: "font-semibold text-fg", false: "text-fg2"}[chosen]),
				g.Text(o.Label), g.If(o.Description != "", Span(Class("font-normal text-muted"), g.Text(" — "+o.Description)))))
		}
		body = g.Group{
			Ul(Class("list-disc pl-5 text-xs"), g.Group(opts)),
			Div(g.Attr("data-owner-ask-answer", ""), g.Attr("role", "status"), Class("whitespace-pre-wrap break-words text-xs text-fg"),
				Span(Class("font-semibold text-accent"), g.Text("Your answer: ")), g.Raw(AskTextHTML(answer))),
		}
	} else {
		body = ownerAskForm(base, ask, dictate)
	}
	return Section(
		ID(base),
		g.Attr("data-owner-ask", ""),
		g.Attr("data-owner-ask-state", state),
		g.Attr("data-tool-id", toolID),
		g.If(askID > 0, g.Attr("data-owner-ask-id", strconv.FormatInt(askID, 10))),
		g.If(answerPath != "" && state == OwnerAskWaiting && ask.Proposes == nil, g.Attr(OwnerAskAnswerPathAttr, answerPath)),
		g.Attr("aria-labelledby", qid),
		Class(askCardClass),
		head,
		Div(Class("flex flex-col gap-3 px-3 pb-3"), question, body),
	)
}

// OwnerCardField names, in a chat message a STORED card sends as its answer
// (the socket's JSON key and the form post's field), the card's ask id: the
// server settles that card — and, the chief's asks never closing for a line
// the owner types (internal/api askerAddressedCard), nothing else.
const OwnerCardField = "owner_card"

// OwnerCardAskIDKey is the key ask_owner's result names its stored card by
// (the attention ask's id); ReadOwnerCardResult reads it back.
const OwnerCardAskIDKey = "ask_id"

// ReadOwnerCardResult reads the stored card's ask id out of an ask_owner result;
// ok false for a result that names none (a refusal, or a server with no
// attention store).
func ReadOwnerCardResult(output string) (int64, bool) {
	var r map[string]json.RawMessage
	if json.Unmarshal([]byte(strings.TrimSpace(output)), &r) != nil {
		return 0, false
	}
	var id int64
	if json.Unmarshal(r[OwnerCardAskIDKey], &id) != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// A stored card's ask, as the chat draws it (OwnerCardState.Status): the
// attention ask's own status, collapsed to what a card shows.
const (
	OwnerCardOpen     = "open"
	OwnerCardAnswered = "answered"
	OwnerCardClosed   = "closed"
)

// OwnerCardState is a stored card's state, composed in internal/api from its
// attention ask (ownerCardsFor): THE row every surface reads.
type OwnerCardState struct {
	AskID int64
	// Status is OwnerCardOpen, OwnerCardAnswered or OwnerCardClosed (expired or
	// withdrawn: Closed says which).
	Status string
	Answer string
	// Phone: the answer came from the owner's paired phone (0092's door).
	Phone bool
	// Closed is why a closed card closed, in words ("expired", "withdrawn").
	Closed string
	// Expired: the ask lapsed unanswered. The chat then draws the card from
	// the transcript, as #496 did (chiefToolCard), so a later typed reply
	// still settles it there.
	Expired bool
	// AnswerPath is an OPEN card's answer route (internal/api askAnswerPath),
	// composed by the server and drawn on the card (data-owner-ask-answer-path):
	// where a page whose chat does not claim the card (a session view's chief
	// strip) posts its answer. "" for none.
	AnswerPath string
	// Question and Options are the ask's own: what a card muster raised itself
	// (a held mirrored dispatch's) is drawn from, having no ask_owner call.
	Question string
	Options  []string
}

// OwnerAskAnswerPathAttr carries a waiting stored card's answer route
// (OwnerCardState.AnswerPath) on the card: a session view's chief strip posts
// the card's answer there (viewChiefScript).
const OwnerAskAnswerPathAttr = "data-owner-ask-answer-path"

// OwnerAskClosed is a stored card that closed unanswered (data-owner-ask-state).
const OwnerAskClosed = "closed"

// storedOwnerAskCard draws a stored card: the call's question and options (the
// descriptions are the call's; the labels are also the ask's stored options),
// in the ask's state; dictate as ownerAskCard's.
func storedOwnerAskCard(toolID string, ask OwnerAsk, st OwnerCardState, dictate string) g.Node {
	switch st.Status {
	case OwnerCardAnswered:
		answer := st.Answer
		if st.Phone {
			answer += " (on your phone)"
		}
		return ownerAskCardAs(toolID, ask, OwnerAskAnswered, st.Answer, answer, st.AskID, "", dictate)
	case OwnerCardClosed:
		return ownerAskCardAs(toolID, ask, OwnerAskClosed, "", st.Closed, st.AskID, "", dictate)
	}
	return ownerAskCardAs(toolID, ask, OwnerAskWaiting, "", "", st.AskID, st.AnswerPath, dictate)
}

// ownerAskChose reports whether the owner's answer picked option label: the
// answer IS the label (a tap), or — for a multi-select card — one of the
// "; "-separated labels it carries.
func ownerAskChose(ask OwnerAsk, label, answer string) bool {
	if strings.EqualFold(strings.TrimSpace(answer), label) {
		return true
	}
	if !ask.Multi {
		return false
	}
	for _, part := range strings.Split(answer, OwnerAskMultiSep) {
		if strings.EqualFold(strings.TrimSpace(part), label) {
			return true
		}
	}
	return false
}

// OwnerAskMultiSep joins a multi-select card's picks into the one message sent.
const OwnerAskMultiSep = "; "

// ownerAskWireJS is THE wiring of the chief's question cards (ownerAskForm): a
// function expression (log, send) every page that draws the card calls on the
// element the card is drawn into — the chief's chat (chatClientJS, #chat-log)
// and a session view's chief strip (viewChiefScript, #mv-chief-log). It
// catches the card's three controls: an option's tap, the form's submit (Send,
// the picks ticked and the "Other" text), and Enter in the "Other" box (Shift+
// Enter: a new line). The card then goes "sending" with its controls off, so a
// second tap sends nothing, and send(card, a) delivers the answer the page's
// way: a.text is the whole answer (the picks and the typed text joined by
// OwnerAskMultiSep), a.picks and a.typed its parts, a.ask the stored card's
// ask id (0 for none).
//
// 🔴 ONE COPY. The strip used to draw the card with none of this: an option's
// tap did nothing and Send natively GET-submitted the action-less form, so the
// answer was never recorded. Bound once per element (it outlives its
// refetches); a later call only replaces send.
var ownerAskWireJS = `function (log, send) {
  if (!log) return;
  log.__ownerAskSend = send;
  if (log.__ownerAskBound) return;
  log.__ownerAskBound = true;
  function answer(card, picks, typed) {
    picks = picks.map(function (p) { return String(p || '').trim(); }).filter(Boolean);
    typed = String(typed || '').trim();
    var text = (typed ? picks.concat([typed]) : picks).join(` + strconv.Quote(OwnerAskMultiSep) + `);
    if (!text || !card || card.getAttribute('data-owner-ask-state') !== '` + OwnerAskWaiting + `') return;
    card.setAttribute('data-owner-ask-state', 'sending');
    card.querySelectorAll('button, input, textarea').forEach(function (el) { el.disabled = true; });
    log.__ownerAskSend(card, { text: text, picks: picks, typed: typed, ask: Number(card.getAttribute('data-owner-ask-id')) || 0 });
  }
  log.addEventListener('click', function (e) {
    var b = e.target && e.target.closest ? e.target.closest('[data-owner-ask-pick]') : null;
    if (!b || !log.contains(b)) return;
    e.preventDefault();
    answer(b.closest('[data-owner-ask]'), [b.getAttribute('data-owner-ask-pick')], '');
  });
  log.addEventListener('submit', function (e) {
    var f = e.target && e.target.closest ? e.target.closest('[data-owner-ask-form]') : null;
    if (!f) return;
    e.preventDefault();
    var picks = [], other = f.querySelector('[data-owner-ask-other]');
    f.querySelectorAll('[data-owner-ask-check]:checked').forEach(function (c) { picks.push(c.value); });
    answer(f.closest('[data-owner-ask]'), picks, other ? other.value : '');
  });
  log.addEventListener('keydown', function (e) {
    var t = e.target;
    if (!t || !t.hasAttribute || !t.hasAttribute('data-owner-ask-other')) return;
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      if (t.form && t.form.requestSubmit) t.form.requestSubmit(); else if (t.form) t.form.dispatchEvent(new Event('submit', { cancelable: true, bubbles: true }));
    }
  });
}`

// ownerAskForm is a waiting card's controls. A single-select card's options are
// BUTTONS: one tap sends that option. A multi-select card's are checkboxes and
// one Send. Both end with "Other": a box for an answer of the owner's own.
//
// 🔴 hx-boost="false" ON THE FORM IS LOAD-BEARING: the documents boost every
// form without a verb, and htmx's submit listener sends a boosted form whatever
// the page's own handler does (see #chat-form's note in agentChatPane). This
// form is only ever read by ownerAskWireJS: in the chief's chat it sends the
// answer as the owner's next message, in a session view's chief strip through
// the card's ask.
//
// The "Other" box carries the microphone (dictate.go) when dictate is set: ✓
// puts the transcript in the box, ↑ puts it there and clicks THIS Send, so a
// spoken answer is sent exactly as a typed one (agentChatScript's submit).
func ownerAskForm(base string, ask OwnerAsk, dictate string) g.Node {
	var picks g.Node
	if ask.Multi {
		boxes := make([]g.Node, 0, len(ask.Options))
		for j, o := range ask.Options {
			id := base + "-" + strconv.Itoa(j)
			boxes = append(boxes, Label(For(id), Class("flex min-h-[44px] cursor-pointer items-start gap-2 rounded-lg px-2 py-2 hover:bg-s2"),
				Input(Type("checkbox"), ID(id), Name("pick"), Value(o.Label), g.Attr("data-owner-ask-check", ""),
					Class("mt-0.5 h-5 w-5 shrink-0 cursor-pointer rounded border-edge bg-s2 text-accent"+focusRing)),
				Span(Class("flex min-w-0 flex-col"),
					Span(Class("break-words text-fg"), g.Text(o.Label)),
					g.If(o.Description != "", Span(Class("break-words text-xs text-muted"), g.Text(o.Description))))))
		}
		picks = FieldSet(Class("flex min-w-0 flex-col gap-1"),
			Legend(Class("text-[11px] text-muted"), g.Text("Choose any number")),
			g.Group(boxes))
	} else {
		buttons := make([]g.Node, 0, len(ask.Options))
		for _, o := range ask.Options {
			buttons = append(buttons, Button(Type("button"), g.Attr("data-owner-ask-pick", o.Label),
				Class("press flex min-h-[44px] w-full min-w-0 flex-col items-start rounded-lg bg-s2 px-3 py-2 text-left ring-1 ring-inset ring-line transition hover:bg-s3 disabled:opacity-40"+focusRing),
				Span(Class("break-words text-sm font-medium text-fg"), g.Text(o.Label)),
				g.If(o.Description != "", Span(Class("break-words text-xs text-muted"), g.Text(o.Description)))))
		}
		picks = Div(g.Attr("role", "group"), g.Attr("aria-label", "Options"), Class("flex flex-col gap-2"), g.Group(buttons))
	}
	otherID := base + "-other"
	sendID := base + "-send"
	mic := dictateBoxFor(dictate, otherID, base+"-dictate", sendID, DictateSendIcon, false)
	send := "Send"
	if ask.Multi {
		send = "Send answer"
	}
	return Form(
		g.Attr("data-owner-ask-form", ""),
		hx("hx-boost", "false"),
		Class("flex flex-col gap-3"),
		picks,
		Div(Class("flex flex-col gap-1"),
			Label(For(otherID), Class("text-xs font-medium text-fg2"), g.Text("Other")),
			Div(Class("flex items-end gap-2"),
				Textarea(ID(otherID), Name("other"), Rows("1"), MaxLength(strconv.Itoa(OwnerAskOtherMax)),
					g.Attr("data-owner-ask-other", ""),
					g.Attr("placeholder", "Type your own answer"),
					Class("min-h-[44px] w-full min-w-0 resize-y rounded-lg bg-s2 px-3 py-2 text-sm text-fg ring-1 ring-inset ring-line"+focusRing)),
				mic.wave, mic.mic, mic.send,
				Button(Type("submit"), g.Attr("data-owner-ask-send", ""), Class(composerSendClass), ID(sendID), g.Text(send))),
			mic.note),
	)
}
