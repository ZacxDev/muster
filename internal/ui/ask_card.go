package ui

import (
	"encoding/json"
	"html"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// ---------------------------------------------------------------------------
// THE INLINE ASK CARD: one Attention ask, drawn IN A CHAT — every session's,
// the chief's included — besides the Asks queue, so it is answered without
// leaving the conversation (operator decision; docs/attention.md "Asks in the
// chat").
//
// 🔴 ONE CARD, EVERY CHAT. The same markup is drawn by every surface that shows
// an ask inside a conversation:
//
//   - an agent's chat — a dispatched agent's and the chief's — under the
//     attention_ask call that raised it (internal/api askCardsForChat), and
//     under every other call that raised one (a call invite, a task's card, a
//     proposal, a page share, a held start: internal/api chiefRaisedCards);
//   - the pinned "Open asks" group of every chief chat, primary and side
//     (askPinGroup: the chief's asks still open that no call there draws);
//   - a mirrored session's Rendered view, under its attention_ask call
//     (MirrorTranscript.AskCard, internal/api mirrorAskCard);
//   - an officer's Chat tab, where the officer asked (officer_chat_asks.go);
//   - the chief's reply naming an ask with [[ask:<id>]] (ask_mention_card.go).
//
// The card is PHRASING CONTENT (spans, a link, buttons, a text box) so the
// same card sits inside a sentence (a marker in a paragraph) and as a row of
// its own (AskCardRow). Its answer form is a separate <form> its controls name
// with form= (a <form> may not sit inside a paragraph), kept beside it.
//
// 🔴 ONE ANSWER PATH. The controls post to THE ask's answer route (internal/api
// askAnswerPath, POST /asks/asks/{id}/answer): the ask page's and the
// Asks queue's own handler, with its session, same-origin, ownership, step-up
// and once-only checks — the card decides nothing but what it DRAWS. The one
// exception is the chief's own ask_owner card drawn in the chat it was asked
// in (AskCard.InChat): there its answer is the owner's next message naming the
// card, what the question card's own buttons send (agentChatScript). The
// server sets AnswerPath only when the viewer may answer it here (internal/api
// askAnswersInline, chiefAskAnswersInline); every other card is read-only, with Open (its place on
// the Attention view) or, for a host step-up card, "Confirm it's you" (its own
// page, where its passkey ceremony runs). An answerable card whose answer needs
// a fresh sign-in (StepUpWhy) asks the page's own "Confirm it's you" first.
//
// 🔴 LIVE, BOTH WAYS. askCardJS re-reads every OPEN card on the page when the
// queue changes (the event stream's attention_queue.changed, or the page's
// asks:changed) from AskCardsPath, and swaps a card ONLY when its state moved —
// so a card answered on the Asks page flips here, and an answer being typed
// into an open card is never wiped by a refresh that changed nothing.
// ---------------------------------------------------------------------------

// AskCard is one ask as its inline card draws it, composed by the server
// (internal/api askCardOf) under the VIEWER's principal.
type AskCard struct {
	// ID is the ask's id.
	ID int64
	// Title is the ask's headline: the question's first line (a step-up
	// card's title); Body the rest of the question, "" for none. Source is
	// who asked, as the Attention view names them ("" draws none).
	Title, Body, Source string
	// Asked is when it was asked; Now the render's clock (its age's).
	Asked, Now time.Time
	// Status is AskCardOpen, AskCardAnswered, AskCardExpired or
	// AskCardCancelled.
	Status string
	// Answer is the recorded answer of an answered ask; AnsweredBy who gave
	// it, in words ("You", a member's name), "" for unsaid.
	Answer, AnsweredBy string
	// AnsweredAt is when it was answered (zero: unsaid).
	AnsweredAt time.Time
	// Href opens the ask on the Attention view; "" draws no link (a session
	// link's holder, who has no Attention view).
	Href string
	// AnswerPath is the ask's answer route, set ONLY when the viewer may
	// answer it here; Options the asker's options and Multi whether any number
	// of them may be picked. With no AnswerPath, no control is drawn.
	AnswerPath string
	Options    []string
	Multi      bool
	// InChat: the card is the chief's own ask_owner card (an owner card),
	// drawn in the very chat it was asked in. Its answer is then sent as the
	// owner's NEXT MESSAGE in that chat, naming the card (OwnerCardField) —
	// what the ask_owner card's own buttons send — by the chat's script
	// (agentChatScript), so the chief reads it as it reads anything typed and
	// it settles that card alone (internal/api askerAddressedCard). The form
	// still posts to AnswerPath wherever no chat claims it. Set only with
	// AnswerPath.
	InChat bool
	// StepUpHref is set on an open card answered only after a fresh sign-in
	// (a step-up card, a card that needs "Confirm it's you"): its own page,
	// where that runs. The card then draws that button and no other control.
	StepUpHref string
	// StepUpWhy is set on an ANSWERABLE card whose answer the answer route
	// takes only on a fresh sign-in (internal/api cardStepUpWhy: a dispatch
	// approval, a team's card): the page's "Confirm it's you" dialog
	// (window.musterStepUp) is asked first on a stale sign-in, with this
	// sentence, and again when the route refuses one (403, X-Muster-Step-Up),
	// exactly as the Asks page's card form is (StepUpFormScript). A page with
	// no dialog opens the ask's page (Details) instead. "" for none.
	StepUpWhy string
	// Details is the ask's own page, drawn as "Details" beside an answerable
	// card's controls: a card whose ask carries more than the card shows (a
	// proposal, a call invite, a page share, a dispatch hold, a task's card)
	// is summarised here and shown whole there. "" draws none.
	Details string
	// Static: the card is never re-read (a session link's holder: the page
	// has no signed-in session to read it with).
	Static bool
	// Return is where the answer form, posted without script, lands (the
	// answer route's own return field, which admits only its pages); "" for
	// the route's own landing.
	Return string
	// Extra is server-composed markup drawn in the card's link row (an
	// officer's "Show session"); "" for none. Never the asker's text.
	Extra string
	// Dictate is the microphone path (TranscribePath) an answerable card's
	// box carries, "" for none (no speech-to-text service).
	Dictate string
	// Sessions are the sessions the title's and body's [[session:<id>]]
	// markers name, as the server's index of the VIEWER's own sessions holds
	// them (ask_card_sessions.go); a marker missing here draws "a session".
	Sessions map[string]SessionCard
	// Block: the card is a row of its own, NEVER inside a sentence (an
	// officer's Chat tab: internal/api chatAskCardHTML), so its body is drawn
	// as ask text — markdown (AskTextHTML), a quote as a quote — in a block,
	// and Machine is folded under "Details". Unset, the body is plain phrasing
	// text (the card may sit inside a paragraph) and Machine is not drawn.
	Block bool
	// Machine is the ask's machine parts (an item's number and kind, raw
	// JSON, file paths: internal/api officerAskFace), drawn ONLY on a Block
	// card, folded under "Details" and verbatim (HiddenFlagHTML). "" for none.
	Machine string
}

// AskCardMachineSummary is the words of a Block card's folded machine parts.
const AskCardMachineSummary = "ⓘ Details"

// The card's states, in words (data-ask-card).
const (
	AskCardOpen      = "open"
	AskCardAnswered  = "answered"
	AskCardExpired   = "expired"
	AskCardCancelled = "cancelled"
)

// askCardUnreadDot is the card's dot (a theme token): "this still waits on
// you". 🔴 ONE PREDICATE, askCardUnread: only an OPEN ask draws it. An answered
// card used to draw it in the accent colour, which read as "not answered yet";
// an ask answered (by its owner, from a phone or MCP, by its no-answer
// default), expired or withdrawn draws none — its state is said in words.
const askCardUnreadDot = "bg-st-warning-fg"

// askCardUnread reports whether a card in status draws the unread dot.
func askCardUnread(status string) bool { return status == AskCardOpen }

// What a card that closed unanswered says (the officer chat's card's words,
// generalised: an expired ask was not answered in time; a cancelled one was
// withdrawn).
const (
	AskCardExpiredWords   = "No answer came in time."
	AskCardWithdrawnWords = "This question was withdrawn."
)

// askCardStateWords is a state as the card's meta line says it: the state's
// own word, as the chief's ask cards have always said it.
var askCardStateWords = map[string]string{
	AskCardOpen:      "open",
	AskCardAnswered:  "answered",
	AskCardExpired:   "expired",
	AskCardCancelled: "cancelled",
}

// AttentionAskTool is the tool a session raises an ask with; a call's
// spelling in any runtime is read by MusterToolIs.
const AttentionAskTool = "attention_ask"

// ReadAskToolResult is the ask id an attention_ask result names ({"id": N,
// …}, internal/api toolAttentionAsk); ok false for one that names none (a
// refusal, an empty stored result). The id is a KEY only: what the card says
// is read from the ask, and only an ask the asker itself raised is drawn.
func ReadAskToolResult(output string) (int64, bool) {
	output = strings.TrimSpace(output)
	// An MCP client may record the result as its content blocks
	// ([{"type":"text","text":"{…}"}]): the first text block is the result.
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if strings.HasPrefix(output, "[") && json.Unmarshal([]byte(output), &blocks) == nil {
		for _, b := range blocks {
			if b.Type == "text" {
				output = strings.TrimSpace(b.Text)
				break
			}
		}
	}
	var r struct {
		ID int64 `json:"id"`
	}
	if json.Unmarshal([]byte(output), &r) != nil || r.ID <= 0 {
		return 0, false
	}
	return r.ID, true
}

// AskCardsPath is the cards' live read (GET ?id=<id>&id=…): each named ask's
// card as the viewer may see it now, AskCardRow by AskCardRow (internal/api
// handleAskCards).
const AskCardsPath = "/ui/ask-cards"

// AskCardsMax bounds one AskCardsPath read.
const AskCardsMax = 32

// AskCardInChatAttr marks an InChat card's answer form: the chief's chat
// (agentChatScript) sends its answer as the owner's next message naming the
// card, and askCardJS leaves it to that chat.
const AskCardInChatAttr = "data-ask-card-in-chat"

// AskCardStepUpAttr marks the answer form of a card whose answer needs a
// fresh sign-in (AskCard.StepUpWhy), its value the dialog's sentence.
const AskCardStepUpAttr = "data-ask-card-step-up-why"

// AskPinHeading is the heading of the chief's chat's pinned group
// (AgentDetailView.PinnedAsks), the same in every chief chat. It names what
// the cards ARE, not where they came from: a pin holds asks raised in this
// chat (a call out of the drawn window), in another chat (live or archived)
// and in none (a task's card, the slots card), so "from earlier chats" or
// "from other chats" would be false of some card in it.
const AskPinHeading = "Open asks"

// askPinGroup is the chief's still-open asks no call in this chat draws
// (AgentDetailView.PinnedAsks), drawn first in the log under AskPinHeading;
// nothing for none. A card that closes leaves it (askCardJS drops it; the
// next draw of the log no longer lists it).
//
// 🔴 FOLDED IN A NEW CHAT (folded: the chat has nothing in it yet). A new
// chat opened on a screen of other chats' asks — each with its options and a
// box and Send of its own, a second composer above the real one — before
// anything of the new chat's own. There the group is ONE LINE, "N open asks ›"
// (AskPinFoldedWords), a <details> that opens to the same cards; the cards'
// controls are not drawn open until it is. Once the chat has a message the
// group is drawn open, as before.
func askPinGroup(cards []AskCard, folded bool) g.Node {
	if len(cards) == 0 {
		return nil
	}
	var b strings.Builder
	for _, c := range cards {
		b.WriteString(AskCardRow(c, ""))
	}
	if folded {
		n := len(cards)
		return g.El("details", g.Attr("data-ask-pin", ""), g.Attr(askPinFoldedAttr, ""), g.Attr("aria-label", AskPinHeading),
			Class("group/pin w-full min-w-0 rounded-xl ring-1 ring-inset ring-line"),
			g.El("summary", Class("press flex min-h-[44px] cursor-pointer list-none items-center gap-1.5 rounded-xl px-3 text-sm font-medium text-fg2 transition hover:bg-s2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus [&::-webkit-details-marker]:hidden"),
				// The words for one and for more ride with the count, so the
				// script that recounts (askCardJS) says them as this does.
				Span(g.Attr(askPinCountAttr, strconv.Itoa(n)), g.Attr(askPinOneAttr, askPinOne),
					g.Attr(askPinManyAttr, askPinMany), g.Text(AskPinFoldedWords(n))),
				Span(g.Attr("aria-hidden", "true"), Class("text-muted transition group-open/pin:rotate-90"), g.Text("›"))),
			Div(Class("flex flex-col gap-2 p-2 pt-0"), g.Raw(b.String())))
	}
	return Section(g.Attr("data-ask-pin", ""), g.Attr("aria-label", AskPinHeading),
		Class("flex w-full min-w-0 flex-col gap-2 rounded-xl p-2 ring-1 ring-inset ring-line"),
		H2(Class("text-xs font-semibold text-fg2"), g.Text(AskPinHeading)),
		g.Raw(b.String()))
}

// The folded group's marks: askPinFoldedAttr on the <details>, askPinCountAttr
// on its line's words, valued with the count (askCardJS keeps both current as
// cards leave).
const (
	askPinFoldedAttr = "data-ask-pin-folded"
	askPinCountAttr  = "data-ask-pin-count"
	// askPinOneAttr and askPinManyAttr carry AskPinFoldedWords' two forms
	// (askPinMany with askPinCountSlot for the count) for askCardJS.
	askPinOneAttr  = "data-ask-pin-one"
	askPinManyAttr = "data-ask-pin-many"
	// The two forms.
	askPinOne       = "1 open ask"
	askPinCountSlot = "{n}"
	askPinMany      = askPinCountSlot + " open asks"
)

// AskPinFoldedWords is the folded group's line for n asks.
func AskPinFoldedWords(n int) string {
	if n == 1 {
		return askPinOne
	}
	return strings.Replace(askPinMany, askPinCountSlot, strconv.Itoa(n), 1)
}

// AskCardStaleWords is what an InChat card says when the ask it answers is no
// longer open by the time it is tapped: nothing was sent (agentChatScript).
const AskCardStaleWords = "This question is no longer open, so nothing was sent."

// askCardFormID is ask id's answer form's element id. 🔴 STABLE, NOT A
// PER-RENDER SEQUENCE: an agent's chat log is versioned by its bytes
// (chatLogVersionOf), so an id that moved on every render made every refetch
// a full re-render; and the text box (its id derived from this one) is kept
// across a re-render by hx-preserve only when the new render names it alike.
func askCardFormID(id int64) string { return "akf-" + strconv.FormatInt(id, 10) }

// AskCardRowID is the element id of ask id's card row: a mirrored view's op
// redraws it in place by this id (a "replace" of one the page does not have
// is an append).
func AskCardRowID(id int64) string { return "ask-card-" + strconv.FormatInt(id, 10) }

// AskInChatHref is chat (a chat's page) opened at ask id's card: its fragment
// is the card row's id (AskCardRowID), which the chat's first layout
// (agentChatScript __cgLayoutLog) scrolls to wherever the chat draws that ask
// — at its call, as the chief's question card, at the end of a turn still
// running, or among the pinned "Open asks" — instead of the chat's end.
func AskInChatHref(chat string, id int64) string { return chat + "#" + AskCardRowID(id) }

// askInChatAnchorJS is the chat's element drawing the ask a location's
// fragment names (AskInChatHref), null for none: a card row (data-ask-card-row,
// at its call, at a turn's end or pinned) or the chief's question card
// (data-owner-ask-id). Expects `log` (the chat log) in scope.
const askInChatAnchorJS = `(function () {
      var m = /^#ask-card-([1-9][0-9]{0,18})$/.exec(location.hash || '');
      if (!m) return null;
      return log.querySelector('[data-ask-card-row="' + m[1] + '"]') || log.querySelector('[data-owner-ask-id="' + m[1] + '"]');
    })()`

// askCardAnswerable reports whether c draws answer controls.
func askCardAnswerable(c AskCard) bool { return c.Status == AskCardOpen && c.AnswerPath != "" }

// AskCardRow is c as a row of its own in a conversation: its card, then its
// answer form. id is the row's element id ("" for none).
func AskCardRow(c AskCard, id string) string {
	inline, form := AskCardHTML(c)
	idAttr := ""
	if id != "" {
		idAttr = ` id="` + html.EscapeString(id) + `"`
	}
	return `<div` + idAttr + ` class="flex w-full min-w-0 max-w-[92%] self-start" data-ask-card-row="` + strconv.FormatInt(c.ID, 10) + `">` + inline + form + `</div>`
}

// AskCardHTML is card c's markup and its answer form ("" for none). The card
// is phrasing content; its controls name the form with form=.
func AskCardHTML(c AskCard) (inline, form string) {
	formID := ""
	if askCardAnswerable(c) {
		formID = askCardFormID(c.ID)
	}
	var b strings.Builder
	_ = askCardNode(c, formID).Render(&b)
	if formID == "" {
		return b.String(), ""
	}
	// The ask's own answer route: a plain POST without script (landing on the
	// Attention view, the ask settled), askCardJS's fetch with it.
	ret := ""
	if c.Return != "" {
		ret = `<input type="hidden" name="return" value="` + html.EscapeString(c.Return) + `">`
	}
	inChat := ""
	if c.InChat {
		inChat = ` ` + AskCardInChatAttr + `=""`
	}
	// 🔴 NOT data-step-up-form: StepUpFormScript would then submit the form
	// natively once confirmed, a second post beside askCardJS's own.
	if c.StepUpWhy != "" {
		inChat += ` ` + AskCardStepUpAttr + `="` + html.EscapeString(c.StepUpWhy) + `"`
		if c.Details != "" {
			inChat += ` data-ask-card-step-up-href="` + html.EscapeString(c.Details) + `"`
		}
	}
	form = `<form id="` + formID + `" method="post" action="` + html.EscapeString(c.AnswerPath) +
		`" hidden hx-boost="false" data-ask-card-form="` + strconv.FormatInt(c.ID, 10) + `"` + inChat + `>` + ret + `</form>`
	return b.String(), form
}

// askCardNode is the card itself (see AskCardHTML).
func askCardNode(c AskCard, formID string) g.Node {
	status := c.Status
	if askCardStateWords[status] == "" {
		status = AskCardOpen
	}
	id := strconv.FormatInt(c.ID, 10)
	title := plainOr(c.Title, "A question")
	source := plainOr(c.Source, "")
	meta := []g.Node{}
	if source != "" {
		meta = append(meta, Span(g.Attr("data-ask-card-source", ""), g.Text(source)), g.Text(" · "))
	}
	if !c.Asked.IsZero() {
		meta = append(meta, g.Raw(RelativeWhenHTML("", c.Asked, c.Now)), g.Text(" · "))
	}
	meta = append(meta, Span(g.Attr("data-ask-card-state", ""), g.Text(askCardStateWords[status])))
	// 🔴 THE ASKER'S WORDS ARE DRAWN WITH THE ASK TEXT'S FLAGS (HiddenFlagHTML:
	// the flag askTextHTML draws): a bidi override, a zero-width or other
	// hidden character is its visible U+XXXX mark, never written raw, so what
	// the owner reads is what was asked. Plain text, not markdown: the card is
	// phrasing content and may sit inside a sentence.
	titleHTML := g.Raw(askCardTextHTML(title, c.Sessions, false))
	titleNode := g.Node(Span(g.Attr("data-ask-card-title", ""), Class("min-w-0 break-words font-medium text-fg"), titleHTML))
	if c.Href != "" {
		label := "Open the ask " + askTextPlain(title, c.Sessions)
		if source != "" {
			label += ", from " + source
		}
		// The title IS the tap target that opens it: a phone's 44px.
		titleNode = A(Href(c.Href), hx("hx-boost", "false"), g.Attr("data-ask-card-open", ""), g.Attr("data-ask-card-title", ""),
			g.Attr("aria-label", HiddenSpelled(label+", "+askCardStateWords[status])),
			Class("inline-flex min-h-[44px] min-w-0 items-center break-words font-medium text-fg underline-offset-2 hover:underline"), titleHTML)
	}
	parts := []g.Node{
		g.Attr("data-ask-card", status),
		g.Attr("data-ask-card-id", id),
		g.If(c.Static, g.Attr("data-ask-card-static", "")),
		g.If(formID != "", g.Attr("data-ask-card-form-ref", formID)),
		g.Attr("role", "group"),
		g.Attr("aria-label", "A question for you"),
		Class("flex w-full min-w-0 flex-col gap-2 rounded-xl bg-bg/60 px-3 py-2 text-sm ring-1 ring-inset ring-line"),
		Span(Class("flex min-w-0 items-start gap-2"),
			g.If(askCardUnread(status), Span(g.Attr("data-ask-card-dot", status), g.Attr("aria-hidden", "true"), g.Attr("title", askCardStateWords[status]),
				Class("mt-1.5 inline-block h-2 w-2 shrink-0 rounded-full "+askCardUnreadDot))),
			Span(Class("flex min-w-0 flex-col"),
				titleNode,
				Span(append([]g.Node{g.Attr("data-ask-card-meta", ""), Class("min-w-0 break-words text-xs text-muted")}, meta...)...),
			),
		),
	}
	if b := strings.TrimSpace(c.Body); b != "" {
		if c.Block {
			// Ask text (markdown.go's renderer, ask mode): a quote is a quote,
			// a list a list, and every hidden code point is flagged.
			// Its session markers are session cards, as in a phrasing body.
			parts = append(parts, Div(g.Attr("data-ask-card-body", ""), Class("whitespace-pre-wrap break-words text-fg2"), g.Raw(askCardBlockHTML(b, c.Sessions))))
		} else {
			parts = append(parts, Span(g.Attr("data-ask-card-body", ""), Class("whitespace-pre-wrap break-words text-fg2"), g.Raw(askCardTextHTML(b, c.Sessions, true))))
		}
	}
	if m := strings.TrimSpace(c.Machine); c.Block && m != "" {
		parts = append(parts, g.El("details", g.Attr("data-ask-card-machine", ""), Class("min-w-0 text-xs text-fg2"),
			g.El("summary", Class("cursor-pointer select-none text-muted hover:text-fg"), g.Text(AskCardMachineSummary)),
			Div(Class("mt-1 whitespace-pre-wrap break-words font-mono text-muted"), g.Raw(HiddenFlagHTML(m)))))
	}
	switch {
	case status == AskCardAnswered:
		who := plainOr(c.AnsweredBy, "")
		head := "Answered"
		if who != "" {
			head = who + " answered"
		}
		var when g.Node
		if !c.AnsweredAt.IsZero() {
			when = g.Group{g.Text(" · "), g.Raw(RelativeWhenHTML("", c.AnsweredAt, c.Now))}
		}
		parts = append(parts, Span(g.Attr("data-ask-card-answer", ""), Class("flex min-w-0 flex-col gap-0.5"),
			Span(g.Attr("data-ask-card-answerer", ""), Class("text-xs font-semibold text-fg2"), g.Text(head), when),
			Span(g.Attr("data-ask-card-answer-text", ""), Class("whitespace-pre-wrap break-words text-fg"), g.Raw(HiddenFlagHTML(c.Answer)))))
	case status == AskCardExpired:
		parts = append(parts, Span(g.Attr("data-ask-card-settled", ""), Class("text-sm text-fg2"), g.Text(AskCardExpiredWords)))
	case status == AskCardCancelled:
		parts = append(parts, Span(g.Attr("data-ask-card-settled", ""), Class("text-sm text-fg2"), g.Text(AskCardWithdrawnWords)))
	case formID != "":
		parts = append(parts, askCardControls(c, formID))
		if c.Details != "" {
			// What the card summarises, whole, on the ask's own page.
			parts = append(parts, Span(Class("flex flex-wrap items-center gap-2"),
				A(Href(c.Details), hx("hx-boost", "false"), g.Attr("data-ask-card-details", ""), Class(AsksSecondaryButtonClass), g.Text("Details"))))
		}
	case status == AskCardOpen && c.StepUpHref != "":
		parts = append(parts, Span(Class("flex flex-wrap items-center gap-2"),
			A(Href(c.StepUpHref), hx("hx-boost", "false"), g.Attr("data-ask-card-stepup", ""), Class(AsksPrimaryButtonBase+" inline-flex items-center"),
				g.Text("Confirm it's you to answer"))))
	case status == AskCardOpen && c.Href != "":
		parts = append(parts, Span(Class("flex flex-wrap items-center gap-2"),
			A(Href(c.Href), hx("hx-boost", "false"), g.Attr("data-ask-card-open-link", ""), Class(AsksSecondaryButtonClass), g.Text("Open"))))
	}
	if c.Extra != "" {
		parts = append(parts, Span(g.Attr("data-ask-card-extra", ""), Class("flex flex-wrap items-center gap-2"), g.Raw(c.Extra)))
	}
	return Span(parts...)
}

// askCardControls is an answerable card's controls, every one naming the form
// formID: the options (buttons that each answer at once; for a multi-select
// ask, boxes sent with Send), then a box for an answer of the viewer's own and
// its Send. The answer route reads exactly these fields (internal/api
// answerFromForm): option, and answer.
//
// The box carries the microphone (dictate.go) when c.Dictate is set: ✓ puts
// the transcript in the box, ↑ puts it there and clicks THIS Send, so a
// spoken answer takes the typed one's path — askCardJS's post with its
// step-up, or an InChat card's chat line. Spans: the card is phrasing content.
func askCardControls(c AskCard, formID string) g.Node {
	var opts g.Node
	if len(c.Options) > 0 {
		if c.Multi {
			boxes := []g.Node{g.Attr("data-ask-card-options", ""), g.Attr("role", "group"), g.Attr("aria-label", "Choose any number"), Class(AsksOptionsCheckClass)}
			for j, o := range c.Options {
				bid := formID + "-o" + strconv.Itoa(j)
				boxes = append(boxes, Label(For(bid), Class(AsksOptionCheckClass),
					Input(Type("checkbox"), ID(bid), Name("option"), Value(o), g.Attr("form", formID), g.Attr("data-ask-card-check", ""), Class(AsksOptionCheckBoxClass)),
					Span(Class("break-words"), g.Text(o))))
			}
			opts = Span(boxes...)
		} else {
			buttons := []g.Node{g.Attr("data-ask-card-options", ""), g.Attr("role", "group"), g.Attr("aria-label", "The asker's options"), Class(AsksOptionsClass)}
			for _, o := range c.Options {
				buttons = append(buttons, Button(Type("submit"), g.Attr("form", formID), Name("option"), Value(o),
					g.Attr("data-ask-card-option", ""), Class(AsksOptionClass), g.Text(o)))
			}
			opts = Span(buttons...)
		}
	}
	textID := formID + "-t"
	sendID := formID + "-send"
	mic := dictateBoxFor(c.Dictate, textID, formID+"-dictate", sendID, DictateSendIcon, true)
	placeholder := "Type your answer"
	if len(c.Options) > 0 {
		placeholder = "Or type your own answer"
	}
	return Span(g.Attr("data-ask-card-controls", ""), Class("flex min-w-0 flex-col gap-2"),
		opts,
		Span(Class("flex min-w-0 items-end gap-2"),
			Label(For(textID), Class("sr-only"), g.Text("Your answer")),
			Textarea(ID(textID), Name("answer"), Rows("1"), g.Attr("form", formID), g.Attr("data-ask-card-text", ""),
				g.Attr("placeholder", placeholder), hx("hx-preserve", "true"),
				Class(AsksNoteClass+" "+AskFormFitClass)),
			mic.wave, mic.mic, mic.send,
			Button(Type("submit"), g.Attr("form", formID), g.Attr("data-ask-card-send", ""), Class(AsksPrimaryButtonBase+" shrink-0"), ID(sendID), g.Text("Send")),
		),
		mic.note,
		Span(g.Attr("data-ask-card-error", ""), g.Attr("role", "alert"), Class("hidden break-words text-xs text-st-error-fg")),
	)
}

// askCardJS runs every inline ask card (on every shell page, appScripts).
//
//   - ANSWERING: a card's form is posted by fetch to its action — the ask's
//     answer route — as the Asks page's own card posts it (AsksCardHeader):
//     the option pressed, every box ticked, and the text typed. Once: the
//     first submit turns the card's controls off, and a second one sends
//     nothing. Accepted, the card is re-read from the server (its answered
//     state, with the answer); refused, it shows the server's own sentence and
//     keeps its controls only when the refusal was not about the ask (a server
//     error, no connection).
//   - LIVE: when the queue changes, every open card on the page is re-read
//     from AskCardsPath, and a card is swapped only when its state moved.
var askCardJS = `(function () {
  if (window.__muAskCard) return;
  window.__muAskCard = true;
  var SRC = '` + AskCardsPath + `';
  function cardOf(f) { return document.querySelector('[data-ask-card-form-ref="' + f.id + '"]'); }
  function controls(f) { return document.querySelectorAll('[form="' + f.id + '"]'); }
  function setOff(f, off) {
    var cs = controls(f);
    for (var i = 0; i < cs.length; i++) { cs[i].disabled = off; if (off) cs[i].setAttribute('aria-disabled', 'true'); else cs[i].removeAttribute('aria-disabled'); }
  }
  function say(card, text) {
    if (!card) return;
    var e = card.querySelector('[data-ask-card-error]');
    if (!e) { e = document.createElement('span'); e.setAttribute('role', 'alert'); e.setAttribute('data-ask-card-error', ''); e.className = 'break-words text-xs text-st-error-fg'; card.appendChild(e); }
    e.textContent = text; e.classList.remove('hidden');
  }
  // swap puts the fresh card for id in place of every card of id on the page
  // (and drops their forms) when its state differs, or always when force.
  function swap(fresh, force) {
    var id = fresh.getAttribute('data-ask-card-id');
    var cards = document.querySelectorAll('[data-ask-card-id="' + id + '"]:not([data-ask-card-row])');
    for (var i = 0; i < cards.length; i++) {
      var old = cards[i];
      if (old === fresh || (!force && old.getAttribute('data-ask-card') === fresh.getAttribute('data-ask-card'))) continue;
      var ref = old.getAttribute('data-ask-card-form-ref');
      var f = ref && document.getElementById(ref);
      if (f) f.remove();
      // A pinned card (the chief's "Open asks", in every chief chat) leaves
      // the pin once it is no longer open, and the pin with its last card.
      var pin = old.closest && old.closest('[data-ask-pin]');
      if (pin && fresh.getAttribute('data-ask-card') !== '` + AskCardOpen + `') {
        var row = old.closest('[data-ask-card-row]');
        if (row) row.remove(); else old.remove();
        if (!pin.querySelector('[data-ask-card-row]')) { pin.remove(); continue; }
        // A folded pin's line counts what is left (AskPinFoldedWords).
        var cnt = pin.querySelector('[` + askPinCountAttr + `]');
        if (cnt) {
          var left = pin.querySelectorAll('[data-ask-card-row]').length;
          cnt.setAttribute('` + askPinCountAttr + `', String(left));
          cnt.textContent = left === 1 ? cnt.getAttribute('` + askPinOneAttr + `') : String(cnt.getAttribute('` + askPinManyAttr + `')).replace('` + askPinCountSlot + `', String(left));
        }
        continue;
      }
      var copy = fresh.cloneNode(true);
      old.replaceWith(copy);
      var nf = fresh.getAttribute('data-ask-card-form-ref');
      var src = nf && fresh.ownerDocument.getElementById(nf);
      if (src) copy.insertAdjacentElement('afterend', src.cloneNode(true));
      // Its box's mic is shown by the dictation script (dictate.go), which
      // also lets go of a recording whose card this replaced.
      try { copy.dispatchEvent(new Event('` + DictateRevealEvent + `', { bubbles: true })); } catch (e) {}
    }
  }
  function read(ids, force) {
    if (!ids.length) return Promise.resolve();
    var q = ids.slice(0, ` + strconv.Itoa(AskCardsMax) + `).map(function (id) { return 'id=' + encodeURIComponent(id); }).join('&');
    return fetch(SRC + '?' + q, { credentials: 'same-origin', headers: { 'HX-Request': 'true' } }).then(function (r) {
      return r.ok ? r.text() : null;
    }).then(function (t) {
      if (t === null) return;
      var doc = new DOMParser().parseFromString('<body>' + t + '</body>', 'text/html');
      var fresh = doc.querySelectorAll('[data-ask-card-id]:not([data-ask-card-row])');
      for (var i = 0; i < fresh.length; i++) swap(fresh[i], force);
    });
  }
  var timer = null;
  function refreshOpen() {
    timer = null;
    var seen = {}, ids = [];
    var open = document.querySelectorAll('[data-ask-card="` + AskCardOpen + `"]:not([data-ask-card-static])');
    for (var i = 0; i < open.length; i++) {
      var id = open[i].getAttribute('data-ask-card-id');
      if (id && !seen[id]) { seen[id] = true; ids.push(id); }
    }
    read(ids, false).catch(function () {});
  }
  function soon() { if (!timer) timer = setTimeout(refreshOpen, 300); }
  document.addEventListener('sse:attention_queue.changed', soon);
  document.addEventListener('asks:changed', soon);
  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (!f || !f.hasAttribute || !f.hasAttribute('data-ask-card-form')) return;
    e.preventDefault();
    if (f.getAttribute('data-ask-card-sent')) return;
    var card = cardOf(f);
    var body = new URLSearchParams();
    var s = e.submitter;
    if (s && s.name === 'option') body.append('option', s.value);
    var cs = controls(f);
    for (var i = 0; i < cs.length; i++) {
      var c = cs[i];
      if (c.type === 'checkbox' && c.checked) body.append('option', c.value);
      if (c.tagName === 'TEXTAREA' && c.value.trim() !== '' && !(s && s.name === 'option')) body.append('answer', c.value);
    }
    if (!body.has('option') && !body.has('answer')) { say(card, 'Pick an option or type an answer.'); return; }
    f.setAttribute('data-ask-card-sent', '1');
    setOff(f, true);
    var id = f.getAttribute('data-ask-card-form');
    // A card whose answer needs a fresh sign-in (AskCard.StepUpWhy) asks the
    // page's "Confirm it's you" first on a stale one, as the Asks page's card
    // form does (StepUpFormScript); a cancel sends nothing and gives the
    // controls back.
    var why = f.getAttribute('` + AskCardStepUpAttr + `');
    function release() { f.removeAttribute('data-ask-card-sent'); setOff(f, false); }
    function confirmFirst(then) {
      var su = window.musterStepUp;
      if (!su) {
        var href = f.getAttribute('data-ask-card-step-up-href');
        if (href) { window.location.assign(href); return; }
        say(card, why); release(); return;
      }
      // The dialog's sentence is this card's while it asks, and the page's
      // own again once it is answered or closed (another form asks with it).
      var whyEl = document.getElementById('term-confirm-why');
      if (whyEl && whyEl.firstChild) {
        if (whyEl.musterPageWhy === undefined) whyEl.musterPageWhy = whyEl.firstChild.nodeValue;
        whyEl.firstChild.nodeValue = why + ' ';
      }
      function restore() { if (whyEl && whyEl.firstChild && whyEl.musterPageWhy !== undefined) whyEl.firstChild.nodeValue = whyEl.musterPageWhy; }
      su.ask('', function () { restore(); then(); }, function () { restore(); release(); });
    }
    if (why !== null && window.musterStepUp && !window.musterStepUp.fresh()) { confirmFirst(function () { send(false); }); return; }
    send(false);
    function send(again) {
    fetch(f.action, {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'HX-Request': 'true', '` + AsksCardHeader + `': '1' },
      body: body.toString()
    }).then(function (r) {
      return r.text().then(function (t) {
        if (r.ok) { return read([id], true); }
        // Refused for a stale sign-in (the route's own check, whatever the
        // page believed): confirm, then the same answer once more.
        if (r.status === 403 && r.headers.get('X-Muster-Step-Up') && why !== null && !again) {
          if (window.musterStepUp) window.musterStepUp.stale();
          confirmFirst(function () { send(true); });
          return;
        }
        // An inert document: the reply is read for its words only.
        var p = new DOMParser().parseFromString(t, 'text/html').body;
        var words = ((p && p.textContent) || '').trim() || 'That answer was not sent.';
        say(card, words);
        if (r.status >= 500) { f.removeAttribute('data-ask-card-sent'); setOff(f, false); return; }
        // Refused for the ask itself (answered meanwhile, expired, not
        // yours): the card as it stands now, with the server's sentence.
        return read([id], true).then(function () {
          var now = document.querySelector('[data-ask-card-id="' + id + '"]:not([data-ask-card-row])');
          if (now) say(now, words);
        });
      });
    }, function () {
      say(card, 'That answer was not sent: no connection. Try again.');
      f.removeAttribute('data-ask-card-sent');
      setOff(f, false);
    });
    }
  });
})();`

// AsksCardHeader marks a card's post to the Attention view's routes: the Asks
// page's card (internal/api asksCardFormAttrs) and an inline ask card
// (askCardJS). With it, and HX-Request, the route answers a 2xx or the
// refusal's own sentence instead of a redirect (internal/api
// asksCardRequest).
const AsksCardHeader = "X-Muster-Asks-Card"

// askCardScriptSrc is askCardJS, a static file (static_script.go).
var askCardScriptSrc = staticJS("ask-card", askCardJS)

// askCardScript is the ask cards' tag: appScripts carries it.
func askCardScript() g.Node { return staticScript(askCardScriptSrc) }
