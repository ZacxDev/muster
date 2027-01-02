package api

import (
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE ASKS CARD FEED (operator decisions "Vertical card feed" and "one
// feed"; the component's anatomy and motion are internal/ui/asks_card.go's,
// its documentation docs/attention.md "The card feed"). Every item waiting on
// the owner is one card of ONE feed, an auto-fill grid of cards
// (ui.AsksFeedGridClass): questions, then notices, then waiting sessions (and
// session state's stalled rows), then tasks to route — askGroups' order, each
// card carrying its old group's name as a kind badge — and the reply drafts
// awaiting a decision (asks_drafts.go), cards of the same grid. What is no
// longer waiting is the History page's (asks_history.go): Done, the decided
// drafts, Nudges, the Log. Every old ?tab= still lands (asksTabDestination).

// asksCardID is the id of a card's more region.
func asksCardMoreID(key string) string { return key + "-more" }

// askFeedBadge is an item's kind badge: its key (data-asks-badge) and words.
// The words are the old group headers', singular.
func askFeedBadge(it attentionItem) (kind, label string) {
	switch it.Kind {
	case attentionKindAsk, attentionKindQuestion:
		return "question", "Question"
	case attentionKindNotice:
		return "notice", "Notice"
	case attentionKindSession:
		return "waiting", "Waiting"
	case attentionKindTask:
		return "task", "Task to route"
	case attentionKindPlugin:
		return "pairing", "Pairing request"
	}
	return "other", "Item"
}

// asksCardContextInner is the words of a card's "why it's here" line
// (asksCardContextRow), "" for none.
//
// An agent's ask that carries a why (ask_media.go: its own `context`, or the
// fallback muster stored — the session's focus title and the agent's last
// message) and a held question (heldWhy: the same fallback, read at render
// time) draw THAT line (ui.AskContextInline). Any other item is drawn from
// what it already carries: the session's focus title (with its age), else the
// item's second line (a waiting session's last words), else — for a task to
// route — why it is in the queue.
func asksCardContextInner(it attentionItem, now time.Time) string {
	var inner string
	switch w := askCardWhy(it); {
	case askWhyNowHTML(it) != "":
		// an officer's contract ask: "Why now: …" (ask_contract_render.go)
		inner = askWhyNowHTML(it)
	case w != (ui.AskWhy{}):
		inner = ui.AskContextInline(w)
	case textplain.Title(it.Focus) != "":
		inner = attentionFocusHTML(textplain.Title(it.Focus), ui.FocusAgeOf(it.focusAt, now))
	case it.Detail != "" && it.Kind != attentionKindAsk && !it.saysAll():
		inner = `<span data-attention-detail>` + itemDetailHTML(it) + `</span>`
	case it.Kind == attentionKindTask:
		inner = `<span>` + taskToRouteWhy + `</span>`
	}
	return inner
}

// asksCardContextRow is a card's "why it's here" line: its words (inner) and
// the card's ⓘ (info: the exact tmux address of the window it names,
// attentionPlaceSheetHTML) at the end of it — the head is the card's toggle,
// and a button cannot sit inside it. "" for neither.
//
// With no words the ⓘ is a row of its own: a 44px line holding one icon.
// The Asks feed's cards and the ask page draw that ⓘ after an ask's source
// chips ("View in session" first: ask_source.go), or in another card's
// footer beside its links, when they have them (askFeedCardHTML,
// renderAskPage; the v0.250.0 phone check, F4: the lone ⓘ's empty line read
// as stray whitespace).
func asksCardContextRow(inner, info string) string {
	switch {
	case inner == "" && info == "":
		return ""
	case info == "":
		return `<div class="` + ui.AsksCardContextClass + `" data-asks-context>` + inner + `</div>
`
	}
	return `<div class="flex min-w-0 items-center gap-1" data-asks-place><div class="` + ui.AsksCardContextClass + ` min-w-0 flex-1" data-asks-context>` + inner + `</div>` + info + `</div>
`
}

// asksCardMediaSlot is a card's media strip (images inline, other files as
// chips), "" for none.
//
// An agent's ask's attachments (ask_media.go), through ui.AskMediaStrip:
// images as thumbnails that open full size, other files as chips. The strip
// carries data-asks-media, so the card's script never takes a tap or a swipe
// on it for the card's own (its thumbnails and chips are links besides).
//
// A share link's card (it.pageOpen) also draws its "Open the page" button
// here: the page it asks about is one tap away, never an address in its text.
func asksCardMediaSlot(it attentionItem) string {
	if it.Kind != attentionKindAsk {
		return ""
	}
	open := pageAskOpenHTML(it.pageOpen)
	if len(it.Attachments) == 0 {
		return open
	}
	return ui.AskMediaStrip(askMediaView(it.AskID, it.Attachments)) + "\n" + open
}

// askCardWhy is the why line an item's card draws in its context slot: an
// agent's ask's stored why, a held question's fallback (heldWhy); the zero
// value for any other item and for one with none.
func askCardWhy(it attentionItem) ui.AskWhy {
	switch it.Kind {
	case attentionKindAsk, attentionKindNotice:
		return askWhyView(it.Why)
	case attentionKindQuestion:
		return heldWhy(it)
	}
	return ui.AskWhy{}
}

// taskToRouteWhy is a task to route's context line: why it is in the queue
// (unroutedTaskItems' Source, as a sentence).
const taskToRouteWhy = "Your chief has not routed it yet."

// itemDetailHTML is an item's Detail, escaped (an opencode ask's isolated).
func itemDetailHTML(it attentionItem) string {
	d := html.EscapeString(it.Detail)
	if it.openCode != nil {
		return `<bdi dir="ltr">` + d + `</bdi>`
	}
	return d
}

// taskCardParts splits a task item's text ("Task #7: its label") into the
// card's title ("Task #7") and its question line ("its label").
func taskCardParts(text string) (title, rest string) {
	if strings.HasPrefix(text, "Task #") {
		if i := strings.Index(text, ": "); i > 0 {
			return text[:i], text[i+2:]
		}
	}
	return "Task", text
}

// asksUncountedAttr marks a card the open count leaves out, for the feed's
// script (ui asks_card.go count).
const asksUncountedAttr = " data-asks-uncounted"

// askFeedCardHTML is ONE item's card on the Asks page's Open feed (the
// component: ui/asks_card.go). An ask's or a notice's head is the link to its
// page (attentionItem.page, askHasPage), its chevron the expand; any other card's head is the
// expand. The way to the session is "View in session": an ask's or a
// notice's first source chip, right under its head (ask_source.go), any
// other card's footer link, at the card's bottom whether it is expanded or
// not.
func askFeedCardHTML(it attentionItem, now time.Time) string {
	// A session's request to decide a draft: its draft's own card, in its
	// place (asks_drafts.go, ONE DRAFT, ONE CARD).
	if merged := askMergedDraftCardHTML(it, now); merged != "" {
		return merged
	}
	if len(it.folded) > 0 {
		// Not drawn as its draft's card: each request as its own.
		folded := it.folded
		it.folded = nil
		out := askFeedCardHTML(it, now)
		for _, f := range folded {
			out += askFeedCardHTML(f, now)
		}
		return out
	}
	esc := html.EscapeString
	var b strings.Builder
	kind, label := askFeedBadge(it)
	more := asksCardMoreID(it.Key)
	// data-asks-who: the session's name as the head titles it (attentionTitle,
	// the one naming rule) — what an accepted answer's "Sent to" toast says.
	// data-asks-uncounted: a card listed but not waiting on this reader (a
	// team's ask a viewer watches: waitingOnReader; a notice that only
	// reports), which the open count leaves out (asksPendingCount).
	whoName, _, _ := attentionTitle(it)
	uncounted := ""
	if it.Kind == attentionKindAsk && it.watchOnly != "" || it.report {
		uncounted = asksUncountedAttr
	}
	b.WriteString(`<li id="` + esc(it.Key) + `" class="` + ui.AsksFeedCardClass + `" data-attention-item data-kind="` + esc(it.Kind) +
		`" data-asks-card data-asks-who="` + esc(whoName) + `"` + uncounted + ` data-expanded="false" ` + ui.AsksOpenWideAttr + ` tabindex="-1">
`)
	// THE HEAD: badge, who, how long — one toggle. An ask leads with its
	// SENDER LINE (ask_headline.go): its push's own title, bold and wrapping,
	// with its kind's icon; how long and where under it.
	plain := askHeadlined(it)
	who := attentionHeadLines(it, now)
	if plain {
		who = askSenderHeadHTML(it, askSenderOf(it), now)
	}
	text := askTextHTML(it.Text)
	if it.upstreamText {
		text = ui.AskTextUpstreamHTML(it.Text)
	}
	if it.Kind == attentionKindTask {
		title, rest := taskCardParts(it.Text)
		var sub string
		if !it.Since.IsZero() {
			sub = `<span class="` + ui.AsksSubClass + `"><time datetime="` + it.Since.UTC().Format(time.RFC3339) + `">` + esc(attentionAge(now.Sub(it.Since))) + `</time></span>`
		}
		who = `<span class="` + ui.AsksTitleClass + `" data-attention-title>` + esc(title) + `</span>` + sub
		text = askTextHTML(rest)
	}
	// 🔴 THE TOGGLE IS NAMED FOR WHAT IT DOES ("Details", ui.AsksCardToggleLabel),
	// its words (who, how long) its DESCRIPTION: named by its content it read
	// as a second control saying the card's words — "… just now" — beside the
	// card's own options (e2e waiting-composer: two buttons matched "no").
	// THE MORE REGION's content, drawn below — known now, so the toggle names
	// it only when there is one (no empty region, no dangling aria-controls).
	var m strings.Builder
	// An ask's FULL QUESTION is the more region's first part — what the
	// card's expand reveals — when it says more than the headline
	// (askHasMore).
	readMore := plain && askHasMore(it)
	if readMore {
		m.WriteString(`<div class="` + ui.AskFullQuestionClass + `" data-ask-full-question data-attention-text>` + text + `</div>`)
	}
	if it.Detail != "" && !it.saysAll() && textplain.Title(it.Focus) != "" || it.Detail != "" && it.Kind == attentionKindAsk {
		// The second line the context slot did not draw.
		m.WriteString(`<p class="break-words text-sm text-fg2"><span data-attention-detail>` + itemDetailHTML(it) + `</span></p>`)
	}
	m.WriteString(proposalBodyHTML(it.proposal))
	moreID := ""
	if m.Len() > 0 {
		moreID = more
	}
	// The kind badge only where it tells something: a question is the
	// default card, so it carries none (the design review: "Question" on most
	// cards was noise).
	badge := ""
	if kind != "question" {
		badge = ui.AsksKindBadge(kind, label)
	}
	// AN ASK'S ID ("Ask #859", ui.AskIDChipHTML) ends the top row, OUTSIDE the
	// toggle (a button cannot hold a button): a tap on it copies the id and
	// never expands the card.
	chip := ""
	if it.AskID > 0 && (it.Kind == attentionKindAsk || it.Kind == attentionKindNotice) {
		chip = ui.AskIDChipHTML(it.AskID)
	}
	// 🔴 OPEN ON A WIDE SCREEN (operator decision: a long card's full text is
	// readable in place, never behind a tap that navigates): the card carries
	// ui.AsksOpenWideAttr and the feed's script opens it where the grid has
	// room (its more region shown, the clamp off); its chevron folds it, and
	// the fold outlives the live refresh. A phone keeps it folded — the feed's
	// density there is an earlier decision — and its chevron is the one-tap
	// expand in place.
	b.WriteString(ui.AsksHeadHTML(ui.AsksHead{ID: it.Key, Badge: badge, Who: who, Toggle: true, More: moreID, Chip: chip, Href: it.page}) + "\n")
	// AN ASK'S OR A NOTICE'S SOURCE ROW (ask_source.go), right under who:
	// View in session, the task, the officer, the earlier ask, its officer
	// work — in place of the footer's links. Any other card keeps its
	// footer's links: View in session, Review on Plugins, the task.
	frame := it.Kind == attentionKindAsk || it.Kind == attentionKindNotice
	var links, sources []string
	if frame {
		sources = askSourceChips(it, askFeedSessionHref(it), askCardSourceAttrs)
	} else if href := askFeedSessionHref(it); href != "" {
		links = append(links, `<a href="`+esc(href)+`" class="`+ui.AsksCardLinkClass+`" data-asks-view-session>`+askViewInSession+`</a>`)
	}
	switch {
	case it.Kind == attentionKindPlugin && it.Link != "":
		links = append(links, `<a href="`+esc(it.Link)+`" class="`+ui.AsksCardLinkClass+`" data-asks-pairing>Review on Plugins</a>`)
	case it.Kind == attentionKindTask && it.Link != "":
		links = append(links, `<a href="`+esc(it.Link)+`" class="`+ui.AsksCardLinkClass+`" data-asks-task>Open task</a>`)
	case it.taskID > 0 && !frame:
		n := strconv.FormatInt(it.taskID, 10)
		links = append(links, `<a href="`+esc(canonicalTaskPath(it.taskID))+`" class="`+ui.AsksCardLinkClass+`" data-asks-task>Open task #`+n+`</a>`)
	}
	// THE CONTEXT LINE and the card's ⓘ (asksCardContextRow). An ⓘ with no
	// words beside it goes after the source row's chips, or in the footer
	// after its links, when there are any: on a line of its own it was one
	// icon in an empty 44px row.
	inner, info := asksCardContextInner(it, now), attentionPlaceSheetHTML(it, it.Key)
	switch {
	case inner != "" || info == "":
	case len(sources) > 0:
		sources = append(sources, info)
		info = ""
	case len(links) > 0:
		links = append(links, info)
		info = ""
	}
	b.WriteString(askSourceRowHTML(sources, ""))
	// A CARD THAT PROPOSES A ROUTE (ask_answer_authority.go): muster's block,
	// the session and the exact text, OPEN and ABOVE the chief's question —
	// so nothing the chief writes sits above it — and handed to the answer
	// form below, which draws itself only with it.
	proposal := askProposalHTML(it)
	b.WriteString(proposal)
	// THE QUESTION (what a waiting session waits on: its pending call). An
	// ask draws its HEADLINE instead, then the more region — the full
	// question first — right under it: the card's OWN expand (its chevron, a
	// tap on Enter) is its "Read more" (operator decision: "on the list the
	// existing expand"), so the full question opens where the headline is and
	// the card gains no row (the phone's fold, e2e asks-feed).
	if plain {
		b.WriteString(askHeadlineHTML(it, ui.AskHeadlineClass) + "\n")
		if m.Len() > 0 {
			b.WriteString(askCardMoreHTML(more, m.String()))
		}
	} else {
		b.WriteString(askCardQuestionHTML(it, text))
	}
	b.WriteString(asksCardContextRow(inner, info))
	b.WriteString(asksCardMediaSlot(it))
	// THE REFERENCE CARDS (ask_refs.go): what the ask names, as it is now.
	b.WriteString(askRefsHTML(it.Key, it.refCards))
	// THE CONTROLS.
	id := strconv.FormatInt(it.AskID, 10)
	dismissForm := "ask-" + id + "-dismiss"
	dismiss := ""
	switch it.Kind {
	case attentionKindAsk:
		if it.watchOnly == "" {
			dismiss = askDismissButton(dismissForm, "Dismiss without answering")
		}
	case attentionKindNotice:
		dismiss = askDismissButton(dismissForm, "Dismiss")
	}
	// 🔴 DISMISS ENDS THE FOOTER WHEN THE FOOTER HAS LINKS, ELSE THE ANSWER
	// ROW — never the head (Round 0 of #620), and never a footer of a lone ✕
	// (the design review: a 44px band for one icon). A notice with nothing to
	// link has no answer row: its footer's Dismiss says its word.
	inRow := len(links) == 0 && it.Kind == attentionKindAsk
	if len(links) == 0 && it.Kind == attentionKindNotice {
		dismiss = `<button type="submit" form="` + dismissForm + `" class="` + ui.AsksSecondaryButtonClass + `" data-attention-dismiss>Dismiss</button>`
	}
	switch {
	case it.Kind == attentionKindAsk && it.watchOnly != "":
		b.WriteString(`<p class="` + ui.AsksMutedTextClass + `" data-attention-watch-only>` + esc(it.watchOnly) + `</p>
`)
	case it.Kind == attentionKindAsk && it.stepUp != nil:
		// 🔴 NO ANSWER BOX ON A STEP-UP CARD, as on its page (handleAskPage):
		// only the paired phone, or a passkey ceremony made for the card,
		// answers it (errHostDecisionNeedsPhone refuses every other door). Its
		// Confirm and Refuse run that ceremony (askStepUpWebHTML), or a status
		// line stands in their place; Dismiss ends it, as it ends an answer
		// row.
		rowDismiss := ""
		if inRow {
			rowDismiss = dismiss
		}
		// A card about a draft the reader may decide draws the DRAFT's own
		// decision controls (askStepUpDraftHTML, the Drafts tab's), returning
		// here; the card itself stays answerable only from the phone or with
		// a passkey.
		line := askStepUpDraftHTML(it.stepUp, it.stepUpDraft, attentionPath, askPagePath(it.AskID), "text-sm", true, now,
			cardPlace{card: it.AskID, dictate: it.dictate, dictateOff: it.dictateOff})
		if line == "" {
			// Confirm and Refuse behind a passkey, when the reader's account
			// has one (askStepUpWebHTML), or the phone line.
			line = askStepUpWebHTML(it.AskID, it.stepUpWeb, attentionPath, "text-sm")
		}
		b.WriteString(`<div class="flex min-w-0 items-center gap-2" data-asks-stepup-row><div class="min-w-0 flex-1">` + line + `</div>` + rowDismiss + "</div>\n")
	case it.Kind == attentionKindAsk:
		gate := asksCardFormAttrs(it.Key, attentionPath+`/asks/`+id+`/answer`)
		if it.stepUpWhy != "" {
			// A team card answered with a fresh sign-in is its confirm
			// dialog's: a plain (boosted) POST, no hx-post.
			gate = ` data-step-up-form data-step-up-why="` + esc(it.stepUpWhy) + `"`
		}
		rowDismiss := ""
		if inRow {
			rowDismiss = dismiss
		}
		b.WriteString(askAnswerFormHTML(it, id, askFormPlace{attrs: gate, dismiss: rowDismiss, chips: true, drawnProposal: proposal}))
	case it.reply != nil:
		// A WAITING WINDOW's reply box (asks_inline.go): sent to that window,
		// as its session page's composer sends.
		b.WriteString(sessionReplyFormHTML(it.Key, it.reply))
	case it.openCode != nil:
		b.WriteString(`<div data-asks-controls>` + openCodeAskHTML(it) + `</div>
`)
	case it.Kind == attentionKindQuestion:
		// A HELD QUESTION is answered in its session, never here.
		b.WriteString(attentionHeldCueHTML + "\n")
	}
	// THE FRAME'S TAIL (ask_frame.go): an escalation's line under its
	// buttons, the officer's account and Details, folded.
	b.WriteString(askTailHTML(it))
	// THE MORE REGION: shown only expanded, drawn only with something in it.
	// (Its old first line, "Waiting since <UTC>", said the head's age again.)
	// The card's error slot is not drawn here: the feed's script adds it when
	// a post is refused (ui asks_card.go errorSlot).
	if m.Len() > 0 && !plain {
		b.WriteString(askCardMoreHTML(more, m.String()))
	}
	footDismiss := dismiss
	if inRow {
		footDismiss = ""
	}
	// A WAITING WINDOW's Done (asks_inline.go) ends its footer, as Dismiss
	// ends an ask's: its own hidden form, after the footer.
	doneForm := ""
	if waitDoneable(it) {
		footDismiss, doneForm = asksWaitDoneHTML(it)
	}
	if len(links) > 0 || footDismiss != "" {
		b.WriteString(`<div class="` + ui.AsksCardFooterClass + `" data-asks-footer>` + strings.Join(links, "") + `<span class="flex-1"></span>` + footDismiss + `</div>
`)
	}
	if dismiss != "" {
		b.WriteString(`<form id="` + dismissForm + `" method="POST" action="` + attentionPath + `/asks/` + id + `/cancel" hidden` + asksCardFormAttrs(it.Key, attentionPath+`/asks/`+id+`/cancel`) + `></form>
`)
	}
	b.WriteString(doneForm)
	b.WriteString("</li>\n")
	return b.String()
}

// askCardMoreHTML is a card's more region (id), holding inner: shown only
// expanded (the feed's script, input.css .asks-more).
func askCardMoreHTML(id, inner string) string {
	return `<div id="` + html.EscapeString(id) + `" class="` + ui.AsksCardMoreClass + `" data-asks-card-more><div class="` + ui.AsksCardMoreInnerClass + `">` + inner + `</div></div>
`
}

// askHeadlined reports whether item it is drawn with a sender line and a
// headline (ask_headline.go): an attention ask, but never a step-up card or a
// scheduled job's notice, which draw their own cards.
func askHeadlined(it attentionItem) bool {
	return it.Kind == attentionKindAsk && it.stepUp == nil && it.hostJob == nil && it.openCode == nil
}

// askSenderOf is ask it's sender line as its card draws it: the one the page
// read for its reader (withAskSenders), else askSenderTitle's default.
func askSenderOf(it attentionItem) string {
	if it.sender != "" {
		return it.sender
	}
	return askSenderTitle(it, false, "")
}

// askCardQuestionHTML is THE body of an ask's card — what it asks, or what a
// waiting session waits on — on the Open feed and the Done tab alike (the
// one body: an answered card drew its question as one muted block of text, a
// step-up card's included, while the Open card drew the post's preview).
// text is the question's own HTML (askTextHTML of it, or of a task's label).
func askCardQuestionHTML(it attentionItem, text string) string {
	switch {
	case (it.Kind == attentionKindSession || it.Kind == attentionKindQuestion) && it.openCode == nil:
		line := strings.TrimSpace(it.Text)
		// 🔴 A QUESTION IS A SENTENCE, NOT CODE: it reads in the card's own
		// face (the jargon audit, U-03 — in monospace it read as terminal
		// output). Only a session waiting on a TOOL CALL ("Bash: npm
		// publish") keeps the code face, since that line is a command.
		cls := ui.AsksCardQuestionClass
		if it.Kind == attentionKindSession && it.tool != "" && it.tool != claudeCodeQuestionTool {
			cls += " font-mono text-sm"
		}
		if it.Text == sessionWaitingText {
			cls = ui.AsksCardQuestionClass + " text-fg2"
		}
		// A tool call's line is a command, drawn as written (plainTextHTML);
		// a question is ask text.
		body := askTextHTML(line)
		if strings.Contains(cls, "font-mono") {
			body = plainTextHTML(line)
		}
		return `<div class="` + cls + `" data-attention-text>` + body + `</div>
`
	case it.openCode != nil:
		cls := ui.AsksCardQuestionClass
		if it.saysAll() {
			cls = ui.AsksTextClass // whole: never clamped beside its buttons
		}
		return `<p class="` + cls + `" data-attention-text><bdi dir="ltr">` + plainTextHTML(it.Text) + `</bdi></p>
`
	case it.Kind == attentionKindAsk && it.stepUp != nil:
		// A step-up card: its title, why and a compact mock of the post
		// (stepUpFeedHTML), never its question as one block of text.
		return stepUpFeedHTML(it.stepUp)
	case it.hostJob != nil:
		// A scheduled job's notice: its headline, its summary, its stderr
		// folded under Details and its buttons (hostJobCardHTML), never its
		// stored text as one block.
		return hostJobCardHTML(it.hostJob)
	case it.slots != nil:
		// The chief's slots card: the agents holding its slots NOW, each
		// with its Stop (chief_slots_card.go), never its stored text.
		return chiefSlotsCardHTML(it.slots)
	}
	// The question, the frame's headline. A builtin officer's context (the
	// item, the outside message it is about) is NOT drawn here: it is the
	// frame's Details (askTailHTML), folded and closed.
	return `<div class="` + ui.AsksCardQuestionClass + `" data-attention-text>` + text + `</div>
`
}

// asksCardFormAttrs are a card form's htmx attributes: posted by htmx to its
// own route (action) with nothing swapped (the feed's script settles the card
// on the 204, or puts the refusal's fragment in its error slot: asksCardFailed),
// tagged with its card's key.
func asksCardFormAttrs(key, action string) string {
	return ` hx-post="` + html.EscapeString(action) + `" hx-swap="none" hx-headers='{"` + asksCardHeader + `": "1"}' data-asks-card-form="` + html.EscapeString(key) + `"`
}

// asksCardHeader marks a card form's htmx post (asksCardFormAttrs). HX-Request
// alone cannot: htmx sets it on every request it makes, a boosted plain form
// included, and every other caller of these routes wants its redirect.
const asksCardHeader = ui.AsksCardHeader

// asksCardRequest reports whether r is a card form's htmx post from the Asks
// page (asksCardFormAttrs): HX-Request AND its asksCardHeader, not a boosted
// navigation, not a session page's form (its `return`). Only such a request is
// answered with the 204 / fragment; every other keeps its redirect and page.
func asksCardRequest(r *http.Request) bool {
	if r.Header.Get("HX-Request") != "true" || r.Header.Get(asksCardHeader) != "1" || r.Header.Get("HX-Boosted") == "true" {
		return false
	}
	_, page := attentionReturnPage(r)
	return !page
}

// asksCardFailed answers a card's refused post (asksCardRequest): the error's
// own status and the one sentence the queue page would say, as a fragment.
func asksCardFailed(w http.ResponseWriter, err error, cur attention.Ask) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if isStepUpRefusal(err) {
		// The card's form asks "Confirm it's you" and answers again
		// (StepUpFormScript's htmx path).
		w.Header().Set("X-Muster-Step-Up", "required")
	}
	w.WriteHeader(attentionErrCode(err))
	_, _ = w.Write([]byte(ui.AsksCardErrorHTML(attentionErrText(err, cur))))
}

// askFeedSessionHref is where a card's "View in session" goes, "" for none:
// an ask's or a notice's session (withAskBoxes: attentionSessionPath, the ask
// page's own rule), a waiting window's or a held question's rendered view.
func askFeedSessionHref(it attentionItem) string {
	switch it.Kind {
	case attentionKindAsk, attentionKindNotice:
		return it.sessionLink
	case attentionKindSession, attentionKindQuestion:
		return it.Link
	}
	return ""
}

// askRequestPartsHTML is, for a session's request drawn as its draft's card
// on the Open feed (askMergedDraftCardHTML), the parts the request's own
// card drew: its context row (why, ⓘ) and its footer — View in session and
// Dismiss without answering, with Dismiss's form. Dismiss closes every open
// request for the draft and leaves the draft pending
// (dismissDraftRequestsWith).
func askRequestPartsHTML(it attentionItem, now time.Time) (context, footer string) {
	esc := html.EscapeString
	var links []string
	if href := askFeedSessionHref(it); href != "" {
		links = append(links, `<a href="`+esc(href)+`" class="`+ui.AsksCardLinkClass+`" data-asks-view-session>`+askViewInSession+`</a>`)
	}
	inner, info := asksCardContextInner(it, now), attentionPlaceSheetHTML(it, it.Key)
	if inner == "" && info != "" {
		links = append(links, info)
		info = ""
	}
	context = asksCardContextRow(inner, info)
	id := strconv.FormatInt(it.AskID, 10)
	dismissForm, dismiss := "ask-"+id+"-dismiss", ""
	if it.watchOnly == "" {
		dismiss = askDismissButton(dismissForm, "Dismiss without answering")
	}
	if len(links) > 0 || dismiss != "" {
		footer = `<div class="` + ui.AsksCardFooterClass + `" data-asks-footer>` + strings.Join(links, "") + `<span class="flex-1"></span>` + dismiss + `</div>
`
	}
	if dismiss != "" {
		action := attentionPath + `/asks/` + id + `/cancel`
		footer += `<form id="` + dismissForm + `" method="POST" action="` + action + `" hidden` + asksCardFormAttrs(it.Key, action) + `></form>
`
	}
	return context, footer
}

// askOptionsShortRunes is the longest option label laid out two to a row:
// at a phone's width half a card holds about this many characters on one
// line.
const askOptionsShortRunes = 18

// askOptionsShort reports whether options are laid out two to a row
// (ui.AsksOptionsPairClass): two to four of them, each at most
// askOptionsShortRunes long.
func askOptionsShort(options []string) bool {
	if len(options) < 2 || len(options) > 4 {
		return false
	}
	for _, o := range options {
		if utf8.RuneCountInString(o) > askOptionsShortRunes {
			return false
		}
	}
	return true
}

// askDismissButton is an ask card's Dismiss: a small button that SAYS
// "Dismiss", joined by form= to the card's separate /cancel form (so a
// dismissal never carries the typed answer), its full name (name: "Dismiss
// without answering") for a screen reader and as its title. attrs are the
// place's own markers (the ask page's data-ask-dismiss). 🔴 THE ONE DISMISS OF
// AN ASK: the feed's card, a list drawn with a return and the ask page all end
// the answer row with it (UI audit B23: the ask page drew a text link instead).
//
// 🔴 IN WORDS, NEVER THE CLOSE GLYPH (hardening): it was the app's close
// mark, ✕, alone — the mark every sheet and dialog closes with — at the end of
// the ask page's answer row, where a tap meant to LEAVE the ask would withdraw
// it, at once and for good. Opening, viewing and leaving an ask settle nothing
// (TestOpeningAnAskLeavesItOpen); a Dismiss says what it does.
func askDismissButton(form, name string, attrs ...string) string {
	extra := ""
	for _, a := range attrs {
		extra += " " + a
	}
	return `<button type="submit" form="` + form + `" aria-label="` + name + `" title="` + name + `" class="` + ui.AsksSecondaryButtonClass + `" data-attention-dismiss` + extra + `>` + askDismissWord + `</button>`
}

// askDismissWord is what an ask's Dismiss says on screen.
const askDismissWord = "Dismiss"

// askFormPlace is where an ask's answer form is drawn, and what that place
// adds to it: back (a session page's return field), attrs (the form's own
// attributes: the Asks card's htmx post or step-up, a session page's
// hx-boost="false" and step-up), dismiss (Dismiss at the end of the answer
// row, "" when the card's footer holds it) and chips (the suggested replies:
// only where the Asks feed's script fills the box from them). Whether Answer
// is drawn off while its box is blank is not a place's choice: askSendGated.
//
// The ask PAGE (attention_ask_page.go, askPageAnswerHTML) draws this same form
// and adds: ids (its controls' fixed ids, which its own script and the mic
// address) and micOff (the muted mic, linking to how to turn dictation on,
// when the server has none). Its chips are its live region's, outside the
// form (chips: false).
type askFormPlace struct {
	back, attrs, dismiss string
	chips                bool
	ids                  askFormIDs
	micOff               bool
	// drawnProposal is the proposal block (askProposalHTML) the caller drew
	// above the question on the same card. For a proposing card the form is
	// drawn only when it is exactly that block (proposalFormRefused).
	drawnProposal string
}

// askFormIDs are an answer form's ids: the form's own ("" for none), the
// answer box's, Answer's, the mic's (its note is the mic's id + "-note") and
// the optional note box's. The zero value is a card's: every id the ask's own
// (askCardFormIDs), since a page of cards draws one form per ask.
type askFormIDs struct {
	form, input, send, mic, note string
}

// askCardFormIDs is ask id's form's ids on a card: answer-<id>,
// answer-<id>-submit, answer-<id>-dictate and note-<id>.
func askCardFormIDs(id string) askFormIDs {
	input := "answer-" + id
	return askFormIDs{input: input, send: input + "-submit", mic: input + "-dictate", note: "note-" + id}
}

// askSuggestionChipsHTML is an ask's suggested replies as chips (a tap FILLS
// the answer box, never sends), "" for none: the card's and the ask page's.
func askSuggestionChipsHTML(suggestions []string) string {
	if len(suggestions) == 0 {
		return ""
	}
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<div class="` + ui.AsksCardChipsClass + `" role="group" aria-label="` + suggestLabel + `" data-asks-suggestions>` + ui.AsksAIPillHTML)
	for _, t := range suggestions {
		b.WriteString(`<button type="button" class="` + ui.AsksCardChipClass + `" data-asks-suggestion data-text="` + esc(t) + `" aria-label="AI-suggested reply: ` + esc(t) + `">` + esc(t) + `</button>`)
	}
	b.WriteString("</div>\n")
	return b.String()
}

// askSendGated reports whether ask it's Answer is drawn off while its box is
// empty: THE ONE RULE for the Asks feed's card, the ask page and every
// surface that draws the queue's card (the morning report, an officer's
// Needs you) — UI audit B3: the morning report drew it on, the feed off. Only
// a multi-select ask's one Send is never gated: a tick alone is an answer.
func askSendGated(it attentionItem) bool { return !it.multi }

// askAnswerFormHTML is THE answer form, on the Asks page's card and on a
// session page's asks block alike (the design review: the two surfaces drew
// two forms): the asker's options as full-width buttons (a tap answers), the
// suggested replies as chips (a tap FILLS the box), and the box — on a line
// of its own, the card's full width, one line tall and growing — with, on the
// row under it, its microphone (only while dictation is on: a disabled mic on
// every card was noise), Answer and Dismiss (ui.AskFormAnswerRowClass). With
// options to tap, they are the primary action and Answer is quiet.
//
// 🔴 EVERY ID IS THE ASK'S OWN: a page draws one box per ask, and the mic
// finds its box and note by id (ui.DictateControlHTML). The mic's ✓ FILLS the
// box at the caret; its ↑ fills it and clicks THIS Answer (its id), so Answer
// is still the only send (ui/dictate.go).
func askAnswerFormHTML(it attentionItem, id string, p askFormPlace) string {
	// 🔴 A PROPOSING CARD IS ANSWERED ONLY WHERE ITS TEXT IS DRAWN
	// (ask_answer_authority.go): no form unless the caller drew the block.
	if proposalFormRefused(it, p) {
		return proposalOpenItHTML(it, p.dismiss)
	}
	esc := html.EscapeString
	var b strings.Builder
	action := askAnswerPath(id)
	ids := p.ids
	if ids == (askFormIDs{}) {
		ids = askCardFormIDs(id)
	}
	formID := ""
	if ids.form != "" {
		formID = ` id="` + ids.form + `"`
	}
	b.WriteString(`<form` + formID + ` method="POST" action="` + action + `" class="flex min-w-0 flex-col gap-2" data-attention-answer data-asks-controls` + p.attrs + `>
` + p.back)
	if len(it.Options) > 0 && it.multi {
		// A MULTI-SELECT ask (migration 0175): each option a CHECKBOX row, and
		// ONE Send — never one submit per option. The free-text answer row and
		// the note below carry the same Send, so a tap of any box sends every
		// box ticked (joined by attention.OptionSep) and, with a note, that
		// too. The send is not GATED on the box: a pick with no text is a
		// complete answer.
		b.WriteString(`<div class="` + ui.AsksOptionsCheckClass + `" role="group" aria-label="The asker's options">`)
		for _, o := range it.Options {
			inner, rec := askOptionInner(askContractOf(it), o)
			b.WriteString(`<label class="` + ui.AsksOptionCheckClass + `"` + rec + `><input type="checkbox" name="option" value="` + esc(o) + `" class="` + ui.AsksOptionCheckBoxClass + `" data-attention-option>` + inner + `</label>`)
		}
		b.WriteString("</div>\n")
	} else if len(it.Options) > 0 {
		cls := ui.AsksOptionsClass
		if askOptionsShort(it.Options) {
			cls = ui.AsksOptionsPairClass
		}
		b.WriteString(`<div class="` + cls + `" role="group" aria-label="The asker's options">`)
		// in the asker's order; a contract ask's recommended option marked
		// (ask_contract_render.go)
		for _, o := range it.Options {
			inner, rec := askOptionInner(askContractOf(it), o)
			b.WriteString(`<button type="submit" name="option" value="` + esc(o) + `" class="` + ui.AsksOptionClass + `" data-attention-option` + rec + `>` + inner + `</button>`)
		}
		b.WriteString("</div>\n")
	}
	// a contract ask's recommendation, no-answer line and Read more
	b.WriteString(askContractLinesHTML(it))
	if p.chips {
		b.WriteString(askSuggestionChipsHTML(it.suggestions))
	}
	input, submit := ids.input, ids.send
	send := ui.AsksCardSendClass
	sendLabel := "Answer"
	if len(it.Options) > 0 && !it.multi {
		send = ui.AsksCardSendQuietClass
	}
	if it.multi {
		// One Send for the whole multi-select form: the boxes, the free text
		// and the note go together, so it is the primary action and it is
		// never gated on the box (a pick with no text is complete). The feed's
		// script still refuses a post with neither a pick nor text
		// (ui/asks_card.go, htmx:beforeRequest).
		sendLabel = "Send answer"
	}
	// GATED (askSendGated, THE one rule): Answer starts OFF (aria-disabled:
	// ui.AsksSendDisabledClass says why not disabled) — the box is empty — and
	// the shell's answer gate (ui.AskSendGateScript, on every page) turns it
	// on while the box holds text.
	sendAttrs := ""
	if askSendGated(it) {
		send += " " + ui.AsksSendDisabledClass
		sendAttrs = ` aria-disabled="true" data-asks-send`
	}
	wave, mic, note := "", "", ""
	if it.dictate != "" || p.micOff && it.dictateOff {
		// answerMic: the real mic, or — the ask page only (micOff), with no
		// dictation on the server — the muted one linking to how to turn it on.
		// 🔴 THE WAVEFORM TAKES THE BOX'S PLACE while it records (the box is
		// hidden then), so it is on the BOX's line, never in the actions row:
		// there it made the row wrap, and the ↑ — which stands in for Answer
		// while recording, so a tap landing just after the recording ends
		// lands on Answer — was a row above Answer (e2e dictation.spec.ts).
		wave = ui.DictateWaveHTML(it.dictate, ids.mic)
		mic = answerMic(it.dictate, p.micOff && it.dictateOff, input, ids.mic+"-note", ids.mic) +
			ui.DictateSendHTML(it.dictate, ids.mic, submit, ui.DictateSendPill)
		note = ui.DictateNoteHTML(it.dictate, ids.mic+"-note", "")
	}
	b.WriteString(`<label for="` + input + `" class="sr-only">Your answer</label>
<div class="` + ui.AskFormAnswerRowClass + `" data-asks-answer-row><textarea id="` + input + `" name="answer" rows="1" placeholder="Your answer…" maxlength="` + strconv.Itoa(attention.MaxAnswerRunes) + `" class="` + ui.AskFormAnswerInputClass + `"></textarea>` +
		wave + `<div class="` + ui.AskFormBoxActionsClass + `" data-asks-answer-actions>` +
		mic + `<button type="submit" id="` + submit + `" class="` + send + `"` + sendAttrs + `>` + sendLabel + `</button>` + p.dismiss + `</div></div>
` + note)
	if it.multi {
		// THE OPTIONAL NOTE (migration 0175): one line under the answer, its
		// own name="note", appended to the recorded answer as " — note: …".
		noteID := ids.note
		b.WriteString(`<div class="` + ui.AsksNoteRowClass + `" data-asks-note-row>
<label for="` + noteID + `" class="` + ui.AsksNoteLabelClass + `">Note (optional)</label>
<textarea id="` + noteID + `" name="note" rows="1" placeholder="Add a note…" maxlength="` + strconv.Itoa(attention.MaxNoteRunes) + `" class="` + ui.AsksNoteClass + `" data-asks-note></textarea>
</div>
`)
	}
	b.WriteString("</form>\n")
	return b.String()
}

// askFeedHTML is the Open feed's <li>s and how many cards it holds: the items
// (the queue without its reply drafts, askTabItems) in askGroups' order —
// newest first within a kind — with session state's stalled rows (episodes,
// n of them) after the waiting windows.
//
// 🔴 "ALL CLEAR" ONLY WHEN NOTHING IS PENDING, DRAFTS INCLUDED. The reply
// drafts in items are the Drafts tab's, never a card here — but they wait on
// the owner too, so an Open feed with no card and a draft pending draws the
// drafts' empty state (ui.AsksDraftsWaitHTML, pointing at the tab), never All
// clear. The drafts' count rides along on a hidden marker
// (ui.AsksDraftsMarkerHTML), so the feed's script counts the same total as
// the server (asksPendingOf) after every live refresh.
func askFeedHTML(items []attentionItem, episodes string, n int, now time.Time) (string, int) {
	// The drafts the Drafts tab LISTS (draftsTabItem), never every plugin item.
	drafts := len(items) - len(askTabItems(items))
	items = askTabItems(items)
	var b strings.Builder
	count := n
	settled := ""
	// Past taskCardsShown, a task's staying cards fold behind one line after the
	// questions (task_cards.go): drawn and counted, never in the way.
	taskCards, folded := 0, ""
	for _, g := range askGroups {
		for _, it := range items {
			if !slices.Contains(g.kinds, it.Kind) {
				continue
			}
			if it.settledHTML != "" {
				// A card a decision just closed, drawn settled in its old
				// spot (asks_done.go): on the feed, never counted.
				b.WriteString(it.settledHTML)
				settled += it.settledHTML
				continue
			}
			count++
			if it.ask != nil && it.ask.StaysOpen() {
				if taskCards++; taskCards > taskCardsShown {
					folded += askFeedCardHTML(it, now)
					continue
				}
			}
			b.WriteString(askFeedCardHTML(it, now))
		}
		if g.key == "questions" && folded != "" {
			b.WriteString(ui.AsksTaskFoldHTML(taskCards-taskCardsShown, folded))
		}
		if g.key == "waiting" && episodes != "" {
			// Session state's rows (episodeRowsHTML: a labelled <ul>), in the
			// Waiting place, each one row linking to its session.
			// A part of the grid (ui.AsksFeedPartClass): its rows are the
			// feed's columns' own cards.
			b.WriteString(`<li class="` + ui.AsksFeedPartClass + `" data-asks-episodes>` + episodes + "</li>\n")
		}
	}
	marker := ui.AsksDraftsMarkerHTML(drafts)
	switch {
	case count == 0 && drafts == 0:
		return settled + ui.AsksAllClearHTML + marker, 0
	case count == 0:
		// The drafts are cards of the same feed (#asks-drafts-pending): no
		// empty state stands in front of them.
		return settled + marker, 0
	}
	return b.String() + marker, count
}

// taskCardsShown is how many staying task cards the feed draws before it folds the rest,
// the newest shown: about one screen of a wide window.
const taskCardsShown = 5

// answerDeliveryPill is where an answer went, in a pill's few words
// (answerDeliveryText says it in full, in the expanded card).
func answerDeliveryPill(a attention.Ask, proposal bool) string {
	if proposal && a.Delivery == attention.DeliveryWaited {
		return "Recorded"
	}
	switch a.Delivery {
	case attention.DeliveryQueued:
		return "Queued"
	case attention.DeliveryDelivering:
		return "Delivering"
	case attention.DeliveryDelivered:
		return "Delivered"
	case attention.DeliveryWaited:
		return "Read by the session"
	case attention.DeliveryUnconfirmed:
		return "Delivery failed"
	case attention.DeliveryPull:
		return "Waiting for the session to read it"
	}
	if a.Asker.System {
		return "Recorded"
	}
	return "Not delivered"
}

// answeredDeliveryRowHTML is an Answered card's delivery line and, when the
// ask names a window, its ⓘ (attentionPlaceSheetHTML) beside it — outside the
// card's toggle, which a button cannot sit inside.
func answeredDeliveryRowHTML(it attentionItem, key, line string) string {
	info := attentionPlaceSheetHTML(it, key)
	if info == "" {
		return line
	}
	return `<div class="flex min-w-0 items-center gap-1" data-asks-place><div class="min-w-0 flex-1">` + line + `</div>` + info + `</div>`
}
