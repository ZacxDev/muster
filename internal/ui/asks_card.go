package ui

import (
	"html"
	"strconv"

	g "maragu.dev/gomponents"
)

// THE ASKS CARD FEED (operator decision "Vertical card feed", docs/attention.md
// "The card feed"): every item on the Asks page is a CARD in one vertically
// scrolling feed per tab. internal/api builds the cards as HTML strings (the
// page is its document); the classes and the feed's script live here because
// the stylesheet scans internal/ui, not internal/api — a class written only
// there would ship unstyled with css-check green.
//
// A card, top to bottom:
//
//   - its HEAD: the kind badge (AsksKindBadge), who is waiting (the session's
//     name, the one naming rule: docs/attention.md "Every card names its
//     session the same way"), how long, and a chevron. On a card with a page
//     of its own (an ask's, AsksHead.Href) the head is a LINK to that page —
//     a tap anywhere on the card outside its controls opens it — and the
//     chevron is a <button data-asks-toggle aria-expanded> of its own that
//     expands the card in place. On any other card the head is that button,
//     and a tap anywhere outside its controls expands the card;
//   - the QUESTION (or what the session waits on), clamped to four lines while
//     the card is collapsed;
//   - the CONTEXT slot ("why it's here") and the MEDIA slot (internal/api
//     asksCardContextRow / asksCardMediaSlot: the seam the ask-attachments
//     work fills);
//   - its CONTROLS: the option buttons, the suggested-reply chips, the answer
//     box with its microphone and Answer;
//   - the MORE region (data-asks-card-more), shown only expanded: the secondary
//     facts the card used to draw inline;
//   - its FOOTER: View in session, the task link, and Dismiss on the far end —
//     never in the head (Round 0 of #620).
//
// The motion (enter, leave, expand, the tab slide, press feedback) is CSS in
// web/css/input.css ("The Asks card feed"), every rule of it switched off under
// prefers-reduced-motion: reduce.

const (
	// AsksFeedClass is a tab's feed: the <ul> of cards.
	AsksFeedClass = "asks-feed flex flex-col gap-2"
	// AsksFeedGridClass is the Asks page's own feeds: the same feed, its cards
	// flowing into AS MANY COLUMNS AS FIT (operator decision: the Asks page
	// fills the width) — auto-fill columns at least AsksCardMinWidth wide, each
	// taking an equal share of what is left, so a card is about 340–600px:
	// three columns in a 1504px window, more on a wider screen, one on a phone
	// (min(…, 100%): a card is never wider than the feed, so nothing scrolls
	// sideways). The page drops its column cap for it (internal/api navFull).
	// A feed of one card inside another card (the morning report's) keeps
	// AsksFeedClass.
	AsksFeedGridClass = "asks-feed grid min-w-0 items-start gap-2 grid-cols-[repeat(auto-fill,minmax(min(340px,100%),1fr))]"
	// AsksFeedPartClass is a list that is PART of the feed grid (the stalled
	// rows' <li> and <ul>): no box of its own, so its cards are the grid's
	// own items and flow into its columns, never squeezed into one cell.
	AsksFeedPartClass = "contents"
	// AsksFeedCardClass is one card (an <li>). data-expanded drives the more
	// region and the clamp (input.css).
	AsksFeedCardClass = "asks-card relative flex min-w-0 flex-col gap-1.5 rounded-2xl bg-s1 p-3 ring-1 ring-inset ring-line focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus data-[expanded=true]:ring-edge"
	// AsksCardHeadClass is the head: one full-width toggle button.
	AsksCardHeadClass = "press -m-1 flex min-h-[44px] min-w-0 items-center gap-2 rounded-lg p-1 text-left transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
	// AsksCardWhoClass wraps the head's name and its sub line.
	AsksCardWhoClass = "flex min-w-0 flex-1 flex-col"
	// AsksCardQuestionClass is the card's question, clamped while collapsed.
	AsksCardQuestionClass = "asks-clamp whitespace-pre-wrap break-words text-[15px] leading-snug text-fg"
	// AsksAnswerTextClass is an answered card's answer, under its question.
	AsksAnswerTextClass = "whitespace-pre-wrap break-words text-sm text-fg"
	// AsksOutcomeClass is a closed card's outcome block (internal/api
	// closedCardHTML): its state, the answer or the owner's reason, on the
	// Done tab and on a card settled in place on the Open feed.
	AsksOutcomeClass = "flex min-w-0 flex-col gap-1 rounded-xl bg-s2 px-3 py-2"
	// AsksOutcomeStateClass is that block's state line ("Answered",
	// "Dismissed", "Rejected in the web UI").
	AsksOutcomeStateClass = "text-sm font-semibold text-fg"
	// AsksReasonClass is the owner's own reason with a decision.
	AsksReasonClass = "whitespace-pre-wrap break-words text-sm text-fg2"
	// AsksSettledCardClass is a card settled in place on the Open feed: the
	// feed card on the page's own background, quieter than an open card, so
	// what still waits stands out.
	AsksSettledCardClass = "asks-card relative flex min-w-0 flex-col gap-1.5 rounded-2xl bg-bg p-3 ring-1 ring-inset ring-line focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus data-[expanded=true]:ring-edge"
	// AsksCardContextClass is the "why it's here" line.
	AsksCardContextClass = "asks-clamp-1 break-words text-xs text-fg2"
	// AsksCardMoreClass is the expanded-only region (its one child carries
	// AsksCardMoreInnerClass, so it can collapse to zero rows).
	AsksCardMoreClass      = "asks-more"
	AsksCardMoreInnerClass = "flex min-h-0 min-w-0 flex-col gap-2 overflow-hidden"
	// AsksCardFooterClass is the footer row: links, then Dismiss at its end.
	// It sits into the card's bottom padding (-mb-2): its 44px links carry
	// their own whitespace (the design review's density target).
	AsksCardFooterClass = "-mb-2 flex min-w-0 flex-wrap items-center gap-1"
	// AsksCardLinkClass is a footer link (View in session, the task).
	AsksCardLinkClass = "press inline-flex min-h-[44px] items-center gap-1 rounded-lg px-2 text-sm font-semibold text-accent transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
	// AsksCardChipsClass / AsksCardChipClass are the suggested replies: a tap
	// FILLS the answer box (nothing is sent before Answer).
	AsksCardChipsClass = "flex flex-wrap gap-1.5"
	// Its ring is ring-edge: 3:1 or more against the chip and the card in both
	// themes (accent/40 was 2.4:1 dark, 1.8:1 light).
	AsksCardChipClass = "press min-h-[44px] max-w-full break-words rounded-full bg-bg px-3 py-1.5 text-left text-sm text-fg ring-1 ring-inset ring-edge transition hover:bg-s2"
	// AsksAIPillHTML marks the suggested replies as an AI's, on the feed's
	// card and the ask page alike.
	AsksAIPillHTML = `<span class="self-center rounded bg-accent/15 px-1.5 py-0.5 text-xs font-semibold text-fg" data-asks-ai-pill>AI</span>`
	// AsksCardSendClass is the answer row's Answer: compact, beside the box.
	AsksCardSendClass = AsksPrimaryButtonBase + " shrink-0"
	// AsksCardSendQuietClass is Answer on a card whose options are its primary
	// action: outlined, not filled.
	AsksCardSendQuietClass = "press min-h-[44px] shrink-0 rounded-lg px-4 text-sm font-semibold text-fg ring-1 ring-inset ring-edge transition hover:bg-s2"
	// AsksSendDisabledClass is how an Answer reads while it is off (its box is
	// blank, and no option is chosen: aria-disabled="true").
	//
	// 🔴 ARIA-DISABLED, NOT THE disabled ATTRIBUTE: the mic's ↑ is disabled
	// exactly while the Send it presses is (dictate.go syncArrow: a send in
	// flight), and a blank box is what a voice answer starts from — a native
	// disabled Answer disabled the ↑ and no voice answer could be sent
	// (e2e dictation.spec "the ask page's ↑ answers once"). A blank Answer is
	// refused by the page's script instead (the feed's htmx:beforeRequest, the
	// ask page's submit guard), and by the server whatever they do.
	AsksSendDisabledClass = "aria-disabled:cursor-not-allowed aria-disabled:opacity-50"
	// AsksCountClass is the page header's "N open".
	AsksCountClass = AsksPillClass + " tabular-nums"
	// AsksCardErrorClass is a card's refusal line (AsksCardErrorHTML), in its
	// error slot.
	AsksCardErrorClass = "rounded-lg bg-st-error-bg px-3 py-2 text-sm text-st-error-fg ring-1 ring-inset ring-st-error-fg/40"
)

// AsksKindBadge is a card's kind badge: the old group header, now a small
// pill on each card. kind is the badge's key (data-asks-badge), label its
// words.
func AsksKindBadge(kind, label string) string {
	cls := "bg-s2 text-fg2"
	switch kind {
	case "question":
		cls = "bg-accent/15 text-fg"
	case "waiting":
		cls = "bg-st-warning-bg text-st-warning-fg"
	case "task":
		cls = "bg-st-progress-bg text-st-progress-fg"
	case "answered":
		cls = "bg-st-complete-bg text-st-complete-fg"
	}
	return `<span class="` + AsksPillBaseClass + ` uppercase tracking-wide ` + cls +
		`" data-asks-badge="` + html.EscapeString(kind) + `">` + html.EscapeString(label) + `</span>`
}

// AsksCardTopClass is a card's top row when its head (the feed card's
// toggle, a fixed card's head) shares it with the card's id chip
// (AskIDChipHTML): the head takes the row, the chip ends it. 🔴 THE CHIP
// OVERHANGS THE ROW BY 4px EACH WAY (-my-1), as the toggle's own -m-1 does:
// a 44px chip beside a 36px-tall toggle made every card 8px taller, and the
// phone's "2.5 cards above the fold" (e2e asks-feed) fell to 2.26.
const AsksCardTopClass = "flex min-w-0 items-center gap-1 [&>:first-child]:min-w-0 [&>:first-child]:flex-1 [&>[data-id-copy]]:-my-1"

// AsksCardTopHTML is a card's top row: head (its toggle), then chip (its id
// chip), side by side — the chip OUTSIDE the toggle, since a button cannot
// hold a button. With no chip it is head as it is.
func AsksCardTopHTML(head, chip string) string {
	if chip == "" {
		return head
	}
	return `<div class="` + AsksCardTopClass + `" data-asks-top>` + head + chip + `</div>`
}

// AsksHead is a card's head, as THE head every Asks card draws (AsksHeadHTML):
// the Open feed's and the Answered tab's cards, a draft, a nudge, a log row,
// the ask page's card. 🔴 ONE HEAD: a view that drew its own head row drifted
// from the Open card's (the Log and Nudges rows, the ask page) — add what a
// view needs here, never a second head beside this one.
type AsksHead struct {
	// ID is the card's id: the who line's id is ID+"-who" (the toggle's
	// description). Only a toggle needs one.
	ID string
	// Badge is the kind badge (AsksKindBadge), "" for none.
	Badge string
	// Who is the head's lines: its title (AsksTitleClass) and, under it, its
	// muted line (AsksSubClass) — already HTML.
	Who string
	// Toggle draws the head as the feed card's expand toggle (a card that
	// expands); else it is a fixed card's head (AsksFixedCardAttrs).
	Toggle bool
	// More is the id of the toggle's more region, "" for none.
	More string
	// End is drawn after the head, before the chip: a state pill (a log
	// row's outcome, a nudge's mode). "" for none.
	End string
	// Chip is the card's id chip (AskIDChipHTML, DraftIDChipHTML), "" for
	// none.
	Chip string
	// Href is the card's own page (an ask's /asks/asks/<id>), "" for a
	// card with none. With one, the head's badge and who are ONE real link to
	// it (data-asks-card-link) — the card's way in, which a tap anywhere else
	// on the card that is not a control follows too (the feed's script) — and
	// a toggle's expand is the chevron alone, a button of its own beside it.
	Href string
}

// AsksHeadHTML is head h as the card's top row (AsksCardTopHTML): the head —
// badge, who, and a toggle's chevron — then h.End and the id chip outside
// it (a button cannot hold a button).
func AsksHeadHTML(h AsksHead) string {
	var head string
	if h.Href != "" {
		// 🔴 THE LINK HOLDS NO CONTROL: the chevron and the chip sit beside it
		// in the top row, never inside it (an <a> holding a <button> is
		// invalid, and a tap on the chevron would open the page).
		who := html.EscapeString(h.ID) + `-who`
		link := `<a href="` + html.EscapeString(h.Href) + `" class="` + AsksCardLinkHeadClass + `" data-asks-head data-asks-card-link>` + h.Badge +
			`<span id="` + who + `" class="` + AsksCardWhoClass + `">` + h.Who + `</span></a>`
		toggle := ""
		if h.Toggle {
			controls := ""
			if h.More != "" {
				controls = ` aria-controls="` + html.EscapeString(h.More) + `"`
			}
			toggle = `<button type="button" class="` + AsksCardChevronButtonClass + `" aria-expanded="false"` + controls + ` aria-label="` + AsksCardExpandLabel +
				`" aria-describedby="` + who + `" data-asks-toggle>` + AsksCardChevron + `</button>`
		}
		return `<div class="` + AsksCardTopClass + `" data-asks-top>` + link + toggle + h.End + h.Chip + `</div>`
	}
	if h.Toggle {
		controls := ""
		if h.More != "" {
			controls = ` aria-controls="` + html.EscapeString(h.More) + `"`
		}
		who := html.EscapeString(h.ID) + `-who`
		head = `<button type="button" class="` + AsksCardHeadClass + `" aria-expanded="false"` + controls + ` aria-label="` + AsksCardToggleLabel +
			`" aria-describedby="` + who + `" data-asks-head data-asks-toggle>` + h.Badge + `<span id="` + who + `" class="` + AsksCardWhoClass + `">` + h.Who + `</span>` + AsksCardChevron + `</button>`
	} else {
		// A <span> (display: flex), not a <div>: the head is phrasing content
		// wherever it is drawn, and the first </div> after a card's top is
		// its top row's own end.
		head = `<span class="` + AsksFixedHeadClass + `" data-asks-head>` + h.Badge + `<span class="` + AsksCardWhoClass + `">` + h.Who + `</span></span>`
	}
	return AsksCardTopHTML(head, h.End+h.Chip)
}

// AsksCardLinkHeadClass is a head that is its card's link (AsksHead.Href):
// the toggle's row, as a link.
const AsksCardLinkHeadClass = "press -m-1 flex min-h-[44px] min-w-0 items-center gap-2 rounded-lg p-1 text-left transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"

// AsksCardChevronButtonClass is the chevron as a button of its own (a head
// that is its card's link): 44px square, overhanging the row as the chip does.
const AsksCardChevronButtonClass = "press -my-1 inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-lg text-muted transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"

// AsksCardExpandLabel is the chevron button's accessible name: it expands the
// card in place (the head beside it opens the card's page).
const AsksCardExpandLabel = "Expand"

// AsksFixedHeadClass is a fixed card's head: the toggle's row without the
// toggle.
const AsksFixedHeadClass = "flex min-h-[44px] min-w-0 items-center gap-2"

// AsksCardToggleLabel is a card head's accessible NAME: what the toggle does.
// Its visible words (who, how long) are its description (aria-describedby),
// so the head never reads as another control saying the card's words.
const AsksCardToggleLabel = "Details"

// AsksCardChevron is the head's expand mark: it turns when the card opens.
const AsksCardChevron = `<svg class="asks-chevron h-4 w-4 shrink-0 text-muted" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="m6 9 6 6 6-6"/></svg>`

// AsksOpenCountHTML is the page header's open counter. The feed's script keeps
// it current as cards leave and as the live refresh redraws the feed.
func AsksOpenCountHTML(n int) string {
	return `<span class="` + AsksCountClass + `" data-asks-open-count aria-live="polite">` + strconv.Itoa(n) + ` open</span>`
}

// AsksEmptyHTML is THE Asks empty state, an <li> (the design review: there
// were three hand-rolled ones). attrs is the li's own attributes (its data-*
// hooks); icon an optional glyph above; title an optional bold line; line the
// sentence; action an optional link under it. Without a title it is the
// compact one (a list's "nothing here" line).
func AsksEmptyHTML(attrs, icon, title, line, action string) string {
	if title == "" {
		return `<li class="px-1 py-6 text-center text-sm text-fg2"` + attrs + `>` + line + action + `</li>`
	}
	return `<li class="flex flex-col items-center gap-2 rounded-2xl px-4 py-10 text-center"` + attrs + `>` + icon +
		`<p class="text-base font-semibold text-fg">` + title + `</p><p class="text-sm text-fg2">` + line + `</p>` + action + `</li>`
}

// AsksAllClearHTML is the Open feed's empty state: calm, one line of words.
// Its testid and sentence are the old empty line's, so a reader (or a test)
// that looked for "Nothing is waiting on you." still finds it.
var AsksAllClearHTML = AsksEmptyHTML(` data-testid="attention-empty" data-asks-empty`,
	`<svg class="h-8 w-8 text-st-complete-fg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M20 6 9 17l-5-5"/></svg>`,
	"All clear", "Nothing is waiting on you.", "")

// AsksFixedCardAttrs are the attributes of an Asks card that does not expand
// (a draft, an outreach batch, a nudge, a log row, a stalled session): it IS
// a card (data-asks-card: the feed's keys reach it, and
// TestEveryAsksListItemIsACard counts it), fixed (data-asks-fixed: a tap on it
// is not an expand).
const AsksFixedCardAttrs = ` data-asks-card data-asks-fixed`

// AsksWhoHTML is a head's lines: title (already HTML, its own
// AsksTitleClass span), then sub (already HTML) as its muted line; sub ""
// draws none.
func AsksWhoHTML(title, sub string) string {
	if sub == "" {
		return title
	}
	return title + `<span class="` + AsksSubClass + `">` + sub + `</span>`
}

// AsksDraftsMarkerHTML is the Open feed's hidden note of how many reply drafts
// wait (asksPendingOf counts them; they are drawn on the Drafts tab): the
// feed's script adds it to the cards it counts, so the header's "N open"
// after a leave or a live refresh is the server's own total. "" for none.
func AsksDraftsMarkerHTML(n int) string {
	if n <= 0 {
		return ""
	}
	return `<li hidden aria-hidden="true" data-asks-drafts="` + strconv.Itoa(n) + `"></li>`
}

// AsksCardErrorHTML is the small fragment a refused card answer or dismissal
// answers with (internal/api asksCardFailed), put in the card's error slot
// ([data-asks-card-error]) by the feed's script. role=alert: a screen reader
// says it.
func AsksCardErrorHTML(text string) string {
	return `<p role="alert" class="` + AsksCardErrorClass + `" data-asks-card-refusal>` + html.EscapeString(text) + `</p>`
}

// AskSendGateJS is THE ANSWER GATE (UI audit B3), the client half of
// internal/api askSendGated: on every shell page (appScripts) an Answer drawn
// off (data-asks-send, aria-disabled — AsksSendDisabledClass says why not the
// disabled attribute) is on while its form's answer box holds text — typed,
// filled by a chip or the mic (each fires input), or restored by the browser
// (pageshow) — and a tap on it while it is off posts nothing and puts the
// caret in the box. A post another script already took (the feed's htmx, the
// ask page's own submit) is left to it (defaultPrevented). It used to live in
// the Asks feed's script alone, so the queue's card drawn anywhere else (the
// morning report, an officer's Needs you) drew Answer on.
const AskSendGateJS = `(function () {
  if (window.__muAskSendGate) return;
  window.__muAskSendGate = true;
  function gate(box) {
    var s = box && box.form && box.form.querySelector('[data-asks-send]');
    if (!s) return;
    if (box.value.trim()) s.removeAttribute('aria-disabled'); else s.setAttribute('aria-disabled', 'true');
  }
  window.muAskSendGate = gate;
  function answerBox(el) { return el && el.tagName === 'TEXTAREA' && el.name === 'answer'; }
  document.addEventListener('input', function (e) { if (answerBox(e.target)) gate(e.target); });
  window.addEventListener('pageshow', function () {
    var boxes = document.querySelectorAll('textarea[name="answer"]');
    for (var i = 0; i < boxes.length; i++) gate(boxes[i]);
  });
  document.addEventListener('submit', function (e) {
    var s = e.submitter;
    if (e.defaultPrevented || !s || !s.hasAttribute('data-asks-send') || s.getAttribute('aria-disabled') !== 'true') return;
    e.preventDefault();
    var b = s.form && s.form.querySelector('textarea[name="answer"]');
    if (b) b.focus();
  });
})();`

// askSendGateScriptSrc is AskSendGateJS, a static file (static_script.go).
var askSendGateScriptSrc = staticJS("ask-send-gate", AskSendGateJS)

// askSendGateScript is the answer gate's tag: appScripts carries it.
func askSendGateScript() g.Node { return staticScript(askSendGateScriptSrc) }

// asksFeedScriptSrc is the feed's behaviour, a static file (static_script.go).
var asksFeedScriptSrc = staticJS("asks-feed", asksFeedJS)

// AsksFeedScriptHTML is the feed script's tag. It is written once, by the Asks
// page alone (internal/api renderAsksPage, after the page's other scripts);
// the ask page (/asks/asks/<id>) draws the card always expanded and does
// not include it.
func AsksFeedScriptHTML() string { return nodeString(staticScript(asksFeedScriptSrc)) }

// AsksCollapsingAttr marks a feed card whose answer or dismissal is in
// flight (the feed script's leave); the Open feed's live refresh
// (AttentionLiveScript) is held while one is, and runs on AsksCollapsedEvent,
// which the card's feed hears when the post lands. (The names are from when
// a decided card collapsed off the feed; it now settles in place.)
const (
	AsksCollapsingAttr = "data-asks-collapsing"
	AsksCollapsedEvent = "asks:collapsed"
)

// AsksOpenWideAttr marks a feed card the feed's script opens on a wide
// screen — where the side nav is beside the page, not a drawer
// (musterNavDrawer, the ONE answer to that width) and the feed has columns
// to spare: its full text readable in place (operator decision), unless the
// reader folded it.
const AsksOpenWideAttr = "data-asks-open-wide"

// AsksSentToastPrefix leads the toast an accepted answer shows: "Sent to
// <the session's name>" (the card's data-asks-who).
const AsksSentToastPrefix = "Sent to "

// AsksQueuedToastPrefix leads the toast a queued reply shows (a waiting
// window's reply box, data-asks-reply-queue): "Queued for <the session's
// name>".
const AsksQueuedToastPrefix = "Queued for "

// AsksRefreshEvent, dispatched on the Open feed, asks its live refresh
// (AttentionLiveScript) to re-read the list now: a card form that keeps its
// card (data-asks-stay: a queued reply, a queued message's Cancel) fires it
// once the post is taken, so the card draws what the server holds now.
const AsksRefreshEvent = "asks:refresh"

// A card post's refusal when the server's own fragment is not what came back
// (the feed's script: refusal), and the feed notice's lead when the card is
// gone meanwhile (refused).
const (
	AsksRefusalOffline = "Not sent: muster could not be reached. Try again."
	// AsksRefusalSignIn: a 401 — which the shell's auth gate (components.go)
	// also turns into a navigation to the sign-in.
	AsksRefusalSignIn    = "Not sent: your sign-in has lapsed. Reload the page and sign in again."
	AsksRefusalForbidden = "Not sent: muster refused it. Reload the page and try again."
	AsksRefusalOther     = "That could not be recorded. Try again"
	AsksRefusalGone      = "Your answer was not recorded"
)

// AsksFeedNoticeHTML is the Open feed's notice line: a card's post refused
// after a refresh took the card off the page (its ask closed elsewhere), so
// there is no card to say it on. Shown by the feed's script.
const AsksFeedNoticeHTML = `<p id="asks-feed-notice" role="alert" class="` + AsksCardErrorClass + `" data-asks-feed-notice hidden></p>`

// asksFeedJS: delegated on document, bound once per window, so it works on a
// boosted navigation into the page and on cards a live refresh drew.
//
//   - OPEN: a card with its own page (an ask's: its head is a link,
//     data-asks-card-link) opens it on a click anywhere outside its controls
//     and its chevron (and not ending a text selection); a ctrl/cmd/shift or
//     middle click opens it in a new tab. Its chevron alone expands it.
//   - EXPAND: on a card with no page, a click on its head, or anywhere on the
//     card outside its controls (and not ending a text selection), toggles
//     data-expanded. Which
//     cards are open outlives the live refresh (by id). A card with nothing
//     more to show (no more region, nothing its clamp cuts: data-asks-nomore)
//     draws no chevron and does not expand.
//   - ANSWER AND DISMISS go by htmx (the card's forms carry hx-post to the
//     queue's own routes, hx-swap none; internal/api asksCardRequest answers
//     them 200 with the card SETTLED — closed, drawn as the Done tab draws it
//     — or their status with a small error fragment, ui.AsksCardErrorHTML).
//     The card is marked busy at once (aria-busy, out of the count); on
//     success the settled card takes its place (settle: it STAYS, never
//     removed), the next card takes focus, and an answer says "Sent to
//     <session>" in a toast (window.toast, the info tone); on a refusal it
//     comes back with the fragment in its error slot. An empty answer is not
//     sent. A step-up form (data-step-up-form) has no hx-post: it is its
//     confirm dialog's.
//   - 🔴 A CARD SETTLED IN PLACE OUTLIVES THE LIVE REFRESH (which replaces the
//     feed's innerHTML from the server, which no longer lists a closed ask):
//     the reveal handler puts it back where it was, in the same task, before
//     a paint (kept, by id) — until the page is loaded again. A card whose post
//     is in flight holds the refresh back until the post lands.
//   - KEYBOARD (desktop): j/k or ↓/↑ (↓/↑ only from a card) move focus between
//     cards, Enter expands, a focuses the answer box, d dictates, Esc
//     collapses (or leaves the answer box for its card).
//   - TAB SLIDE: every tab change slides the new panel in from the side it
//     came from (data-asks-slide; CSS).
var asksFeedJS = `(function () {
  if (window.__asksFeedInit) return;
  window.__asksFeedInit = true;
  var CARD = '[data-asks-card]';
  var CONTROLS = 'a,button,input,textarea,select,label,summary,details,[contenteditable],[data-id-copy],[data-asks-media],[data-asks-controls]';
  // expanded / collapsed: the cards the reader opened or closed, by id — a
  // live refresh draws each card as the server does (a feed card open), and
  // keeps the reader's choice.
  var expanded = {}, collapsed = {}, lastTab = -1;
  function reduced() { try { return window.matchMedia('(prefers-reduced-motion: reduce)').matches; } catch (e) { return false; } }
  function feed() { return document.getElementById('attention-items'); }
  // openCards: every card (and stalled row) of list that is not settled in
  // place (data-asks-settled: closed, kept on screen) — a card whose post is
  // in flight included. allCards: those not on their way out, SHOWN OR NOT —
  // what is counted (a hidden tab's feed still holds its cards). cardsOf:
  // those of them on screen — where focus can move.
  function openCards(list) {
    return list ? Array.prototype.filter.call(list.querySelectorAll(CARD + ', [data-attention-episode]'), function (c) {
      return !c.hasAttribute('data-asks-settled');
    }) : [];
  }
  function allCards(list) {
    return openCards(list).filter(function (c) { return !c.hasAttribute('data-asks-leaving'); });
  }
  function cardsOf(list) {
    return allCards(list).filter(function (c) { return c.offsetParent !== null && !c.closest('[` + asksTaskFoldAttr + `]:not([open])'); });
  }
  function visibleList() {
    var p = document.querySelector('[data-asks-tabs] [role="tabpanel"]:not([hidden])');
    return p ? (p.querySelector('[data-asks-feed]') || p) : (document.querySelector('[data-asks-page-card]') || feed());
  }
  // NOTHING MORE TO SHOW: a collapsed card with no more region whose clamped
  // lines (the question, the context line) already fit shows nothing new when
  // expanded, so its chevron is not drawn and a tap on it toggles nothing
  // (data-asks-nomore; the CSS hides the chevron). Measured, not guessed: the
  // clamp is the browser's, so only a rendered card can say whether it cuts.
  // A card not on screen (a hidden tab's) or already open is left as it is.
  function hasMore(card) {
    if (card.querySelector('[data-asks-card-more]')) return true;
    var cl = card.querySelectorAll('.asks-clamp, .asks-clamp-1');
    for (var i = 0; i < cl.length; i++) if (cl[i].scrollHeight > cl[i].clientHeight + 1) return true;
    return false;
  }
  // 🔴 A CARD THAT IS OPEN is measured closed — the clamp only cuts a closed
  // card — and opened again in the same task, before a paint.
  function markMore(root) {
    Array.prototype.forEach.call((root || document).querySelectorAll(CARD), function (c) {
      if (c.hasAttribute('data-asks-fixed') || c.offsetParent === null) return;
      var open = c.getAttribute('data-expanded') === 'true';
      var t = c.querySelector('[data-asks-toggle]');
      if (open) c.setAttribute('data-expanded', 'false');
      var more = hasMore(c);
      if (open) c.setAttribute('data-expanded', 'true');
      if (more) {
        c.removeAttribute('data-asks-nomore');
        if (t) { t.removeAttribute('aria-disabled'); t.setAttribute('aria-expanded', open ? 'true' : 'false'); }
      } else {
        // Nothing more to show: not "open" either (its text fits whole).
        c.setAttribute('data-asks-nomore', '');
        if (open) c.setAttribute('data-expanded', 'false');
        if (t) { t.setAttribute('aria-disabled', 'true'); t.removeAttribute('aria-expanded'); }
      }
    });
  }
  // openWide: on a wide screen, the feed's cards (AsksOpenWideAttr) are
  // opened — their full text readable in place — unless the reader folded
  // one, or it has nothing more to show.
  function openWide(root) {
    // Wide: the side nav is beside the page, not a drawer (musterNavDrawer:
    // the one answer to that width, appScript's).
    if (!window.musterNavDrawer || window.musterNavDrawer()) return;
    Array.prototype.forEach.call((root || document).querySelectorAll(CARD + '[` + AsksOpenWideAttr + `]'), function (c) {
      if (c.id && collapsed[c.id]) return;
      if (c.getAttribute('data-expanded') !== 'true') { c.classList.add('asks-instant'); setExpanded(c, true); }
    });
    requestAnimationFrame(function () { Array.prototype.forEach.call(document.querySelectorAll('.asks-instant'), function (c) { c.classList.remove('asks-instant'); }); });
  }
  var markTimer = 0;
  function markSoon() { clearTimeout(markTimer); markTimer = setTimeout(function () { markMore(document); }, 50); }
  window.addEventListener('resize', markSoon);
  if (document.fonts && document.fonts.ready) document.fonts.ready.then(markSoon);
  function setExpanded(card, on) {
    if (on && card.hasAttribute('data-asks-nomore')) return;
    card.setAttribute('data-expanded', on ? 'true' : 'false');
    var t = card.querySelector('[data-asks-toggle]');
    if (t) t.setAttribute('aria-expanded', on ? 'true' : 'false');
    if (card.id) { if (on) { expanded[card.id] = true; delete collapsed[card.id]; } else { delete expanded[card.id]; collapsed[card.id] = true; } }
  }
  // count: THE ONE OPEN COUNT (internal/api asksPendingOf), as the page has
  // it now — the Open feed's cards and stalled rows that wait on the reader
  // (not leaving; a watched team ask, data-asks-uncounted, is not counted),
  // plus the reply drafts the feed's marker says wait (data-asks-drafts).
  function count() {
    var list = feed();
    if (!list) return;
    var n = allCards(list).filter(function (c) { return !c.hasAttribute('data-asks-uncounted'); }).length;
    var m = list.querySelector('[data-asks-drafts]'), d = m ? (parseInt(m.getAttribute('data-asks-drafts'), 10) || 0) : 0;
    var el = document.querySelector('[data-asks-open-count]');
    if (el) el.textContent = (n + d) + ' open';
    // The FEED's own empty state, a direct child: a nested empty line (the
    // stalled rows' "could not be read") is not it.
    var empty = list.querySelector(':scope > [data-asks-empty]');
    // All clear only when nothing at all is open (a card on its way out
    // still counts as there until its post lands; a card settled in place
    // does not) and no draft waits: the drafts are cards of the same feed
    // (#asks-drafts-pending), so no empty state stands in front of them.
    if (!openCards(list).length && d === 0) {
      if (!empty) {
        var tpl = document.getElementById('asks-empty-tpl');
        if (tpl) list.insertBefore(tpl.content.cloneNode(true), m);
      }
    } else if (empty) empty.remove();
  }
  function focusCard(c) {
    if (!c) return;
    try { c.focus({ preventScroll: true }); } catch (e) { c.focus(); }
    try { c.scrollIntoView({ block: 'nearest', behavior: reduced() ? 'auto' : 'smooth' }); } catch (e) {}
  }
  // leaving: cards whose answer or dismissal is in flight; kept: cards the
  // server answered or dismissed, SETTLED IN PLACE (internal/api
  // asks_done.go) — the settled card's node and the card after it, kept for
  // as long as the page is: the server no longer lists a closed ask, so every
  // live refresh would drop it. Both by id.
  var leaving = {}, kept = {};
  // 🔴 A DECIDED CARD STAYS ON SCREEN (operator report: a decided card
  // vanished at once, leaving no way back to it). leave marks it busy
  // while its post is in flight — never a collapse — and settle swaps in the
  // settled card the server answered with, in the same place.
  //
  // 🔴 A LIVE REFRESH WAITS WHILE A POST IS IN FLIGHT (AttentionLiveScript
  // holds while the feed has a card carrying this attribute): it replaces the
  // feed's innerHTML, and the card it detached is not the one the answer
  // settles in place. The landing (settle, refused) releases it.
  function leave(card) {
    var cards = cardsOf(card.parentElement), i = cards.indexOf(card);
    var next = cards[i + 1] || cards[i - 1] || null;
    var focused = card.contains(document.activeElement);
    var q = card.querySelector('[data-attention-text]');
    card.setAttribute('data-asks-leaving', '');
    card.setAttribute('aria-busy', 'true');
    card.setAttribute('` + AsksCollapsingAttr + `', '');
    // node: the card itself, kept so a refused post can put it back even when
    // a refresh replaced the feed meanwhile; refreshed / listed: whether a
    // refresh has run since, and whether it still listed the card.
    if (card.id) leaving[card.id] = { node: card, next: next && next.id, focus: focused, question: q ? q.textContent : '', refreshed: false, listed: false };
    // The count drops as the post goes, not once it has landed.
    count();
  }
  // released: the post landed — a live refresh it held back may run now.
  function released() {
    var list = feed();
    if (list) try { list.dispatchEvent(new Event('` + AsksCollapsedEvent + `', { bubbles: true })); } catch (e) {}
  }
  // settledNode: the settled card a post's 2xx carried (internal/api
  // writeSettledCard), null for none.
  function settledNode(x) {
    var body = x && typeof x.responseText === 'string' ? x.responseText : '';
    if (body.indexOf('data-asks-settled') < 0) return null;
    var t = document.createElement('template');
    t.innerHTML = body;
    return t.content.querySelector('li[data-asks-settled]');
  }
  // keep: settled card n stays, where it is now: before the card after it.
  function keep(n) {
    if (!n || !n.id) return;
    var after = n.nextElementSibling;
    while (after && !(after.id && after.matches && after.matches(CARD))) after = after.nextElementSibling;
    kept[n.id] = { node: n, next: after ? after.id : '' };
  }
  // putBack: kept card e into list, where it was: before the card that
  // followed it when that is still there, else before the feed's empty state
  // and marker (after every other card).
  function putBack(list, e) {
    var before = e.next && document.getElementById(e.next);
    if (!before || before.parentElement !== list) before = list.querySelector(':scope > [data-asks-empty], :scope > [data-asks-drafts]');
    list.insertBefore(e.node, before || null);
  }
  // settle: the server took it — the card is the settled card now, in its
  // place, and focus moves on to the next card.
  function settle(id, x) {
    var l = leaving[id]; delete leaving[id];
    var c = document.getElementById(id) || (l && l.node);
    var n = settledNode(x), list = feed();
    if (l && l.who && window.toast) window.toast('` + AsksSentToastPrefix + `' + l.who, { tone: 'info' });
    if (c) c.removeAttribute('` + AsksCollapsingAttr + `');
    if (n && list) {
      if (c && list.contains(c)) c.replaceWith(n); // in the feed, or in its fold
      else putBack(list, { node: n, next: l && l.next });
      keep(n);
      if (window.htmx) try { window.htmx.process(n); } catch (err) {}
      markSoon();
    } else if (c) {
      // No settled card came back: the card leaves, as it did before.
      c.remove();
    }
    released();
    count();
    var a = document.activeElement;
    if (l && l.next && (l.focus || !a || a === document.body)) focusCard(document.getElementById(l.next));
  }
  // stay: the server took a post that KEEPS its card (data-asks-stay: a
  // waiting window's queued reply, a queued message's Cancel). The card is
  // not leaving after all; its box is emptied (a box holding text holds the
  // live refresh back), and the feed is re-read now, so the card draws what
  // the queue holds (Queued, with its Cancel) as the server says.
  function stay(id, form) {
    var l = leaving[id]; delete leaving[id];
    var c = document.getElementById(id) || (l && l.node);
    if (c) {
      c.removeAttribute('` + AsksCollapsingAttr + `');
      c.removeAttribute('data-asks-leaving');
      c.removeAttribute('aria-busy');
    }
    var box = form.querySelector('textarea');
    if (box) {
      box.value = '';
      try { box.dispatchEvent(new Event('input', { bubbles: true })); } catch (e) {}
      if (document.activeElement === box) box.blur();
    }
    if (l && l.who && form.hasAttribute('data-asks-reply-queue') && window.toast) window.toast('` + AsksQueuedToastPrefix + `' + l.who, { tone: 'info' });
    count();
    released();
    var list = feed();
    if (list) try { list.dispatchEvent(new Event('` + AsksRefreshEvent + `')); } catch (e) {}
  }
  // keepDrawn: the settled cards the server drew (?settled=: a plain form's
  // landing) are kept too, so the live refresh puts them back as well.
  function keepDrawn() {
    var list = feed();
    if (!list) return;
    Array.prototype.forEach.call(list.querySelectorAll(':scope > [data-asks-settled]'), function (n) { if (!kept[n.id] || kept[n.id].node !== n) keep(n); });
  }
  // refusal: what a failed post says, as a node for the card's error slot.
  // Only the server's own card fragment (asksCardFailed: text/html carrying
  // data-asks-card-refusal) is drawn as sent; anything else — a 401's JSON, a
  // 403, a network failure (status 0) — is one plain sentence, never raw.
  function refusal(x, plain) {
    var st = x ? x.status : 0, ct = '';
    try { ct = (x && x.getResponseHeader('Content-Type')) || ''; } catch (e) {}
    var body = x && typeof x.responseText === 'string' ? x.responseText : '';
    // A reply box's refusal (the session send route answers in one plain
    // sentence: not interactive, not confirmed, the prompt guard), as said.
    if (plain && st >= 400 && ct.indexOf('text/plain') === 0 && body.trim() && body.length < 400) {
      var pn = document.createElement('p');
      pn.setAttribute('role', 'alert');
      pn.setAttribute('data-asks-card-refusal', '');
      pn.className = '` + AsksCardErrorClass + `';
      pn.textContent = body.trim();
      return pn;
    }
    if (st >= 400 && ct.indexOf('text/html') === 0 && body.indexOf('data-asks-card-refusal') >= 0) {
      var t = document.createElement('template');
      t.innerHTML = body;
      var p = t.content.querySelector('[data-asks-card-refusal]');
      if (p) return p;
    }
    var n = document.createElement('p');
    n.setAttribute('role', 'alert');
    n.setAttribute('data-asks-card-refusal', '');
    n.className = '` + AsksCardErrorClass + `';
    n.textContent = st === 0 ? '` + AsksRefusalOffline + `' : st === 401 ? '` + AsksRefusalSignIn + `' : st === 403 ? '` + AsksRefusalForbidden + `' : '` + AsksRefusalOther + ` (' + st + ').';
    return n;
  }
  // refused: the card comes back with the refusal in its error slot — the
  // node on the page, or the kept one put back where it was when a refresh
  // replaced the feed but still listed it. A refresh that no longer lists it
  // (the ask closed elsewhere) gets no card back: the feed's notice says the
  // post failed, never silently.
  function refused(id, x) {
    var l = leaving[id]; delete leaving[id];
    var why = refusal(x, l && l.plain), list = feed();
    var c = document.getElementById(id);
    if (!c && l && list && (!l.refreshed || l.listed)) {
      c = l.node;
      var before = l.next && document.getElementById(l.next);
      if (before && before.parentElement === list) list.insertBefore(c, before); else list.appendChild(c);
    }
    if (!c) {
      gone(l && l.question, why.textContent);
      count();
      return;
    }
    // Back on the page: nothing waits on it.
    c.removeAttribute('` + AsksCollapsingAttr + `');
    // Release a live refresh the post held (AttentionLiveScript waits for
    // this event). If that refresh no longer lists the card (its ask closed
    // elsewhere), the refusal is said in the feed's notice (refusedAt).
    try { list.dispatchEvent(new Event('` + AsksCollapsedEvent + `', { bubbles: true })); } catch (e) {}
    c.removeAttribute('data-asks-leaving');
    c.removeAttribute('aria-busy');
    errorSlot(c).replaceChildren(why);
    if (c.id) refusedAt[c.id] = { question: l && l.question, why: why.textContent };
    count();
    focusCard(c);
  }
  // refusedAt: cards on screen with a refusal in their slot, by id — a
  // refresh that takes one away says the refusal in the feed's notice, never
  // silently (the reveal handler).
  var refusedAt = {};
  // gone: a refusal for a card no longer on the page, said in the feed's
  // notice with the question it was for.
  function gone(question, why) {
    var note = document.getElementById('asks-feed-notice');
    if (!note) return;
    note.textContent = '` + AsksRefusalGone + `' + (question ? ' (“' + question.trim().slice(0, 80) + '”): ' : ': ') + why;
    note.hidden = false;
  }
  // errorSlot: the card's error slot, made when first needed (the server
  // draws none: an empty slot was a gap on every card), above its footer.
  function errorSlot(c) {
    var slot = c.querySelector('[data-asks-card-error]');
    if (slot) return slot;
    slot = document.createElement('div');
    slot.setAttribute('data-asks-card-error', '');
    var foot = c.querySelector('[data-asks-footer]');
    if (foot && foot.parentElement === c) c.insertBefore(slot, foot); else c.appendChild(slot);
    return slot;
  }
  function feedCard(form) {
    var list = feed();
    return form && form.hasAttribute && form.hasAttribute('data-asks-card-form') && list && list.contains(form) ? form.closest(CARD) : null;
  }
  document.addEventListener('htmx:beforeRequest', function (e) {
    var form = e.detail && e.detail.elt, card = feedCard(form);
    if (!card) return;
    // An ANSWER: an ask's answer form, or a waiting session's reply box
    // (data-asks-reply, internal/api asks_inline.go). A blank one is not sent.
    var answering = form.hasAttribute('data-attention-answer') || form.hasAttribute('data-asks-reply');
    if (answering) {
      var box = form.querySelector('textarea'), params = e.detail.requestConfig && e.detail.requestConfig.parameters;
      var opt = params && (params.get ? params.get('option') : params.option);
      if (!(opt && String(opt).trim()) && !(box && box.value.trim())) { e.preventDefault(); if (box) box.focus(); return; }
    }
    var slot = card.querySelector('[data-asks-card-error]');
    if (slot) slot.innerHTML = '';
    var note = document.getElementById('asks-feed-notice');
    if (note) note.hidden = true;
    leave(card);
    // 🔴 ON THE FORM ITSELF, NOT THE DOCUMENT: a live refresh that replaced
    // the feed meanwhile leaves this form detached, and htmx's afterRequest on
    // a detached element never bubbles to the document — a document listener
    // would never hear the post land (or fail).
    var id = form.getAttribute('data-asks-card-form');
    // An ANSWER (never a dismissal) says where it went once it is taken:
    // the card's session name (data-asks-who, the card head's own title).
    if (leaving[id] && answering) leaving[id].who = card.getAttribute('data-asks-who') || '';
    // A reply's refusal is the session send route's own sentence (plain text).
    if (leaving[id] && form.hasAttribute('data-asks-reply')) leaving[id].plain = true;
    // data-asks-then: once this post is taken, a second one to that route (a
    // stalled agent's Stop, then its row's Dismiss).
    var then = form.getAttribute('data-asks-then');
    form.addEventListener('htmx:afterRequest', function (ev) {
      if (ev.target !== form || !leaving[id]) return;
      var x = ev.detail && ev.detail.xhr;
      if (x && x.status >= 200 && x.status < 300) {
        if (form.hasAttribute('data-asks-stay')) { stay(id, form); return; }
        if (then) try { fetch(then, { method: 'POST', credentials: 'same-origin', headers: { 'HX-Request': 'true', '` + AsksCardHeader + `': '1' } }).catch(function () {}); } catch (err) {}
        settle(id, x);
      } else refused(id, x);
    }, { once: true });
  });

  // ANSWER IS ON ONLY WHILE ITS BOX HOLDS TEXT: the shell's answer gate
  // (AskSendGateJS, on every page) follows the box; a blank answer is not
  // sent (htmx:beforeRequest above). Typing, a chip's fill and the mic's
  // transcript all fire the input it listens for.
  // cardLink: card's own link (AsksHead.Href), null for a card with no page.
  function cardLink(card) {
    var l = card.querySelector('[data-asks-card-link]');
    return l && l.closest(CARD) === card ? l : null;
  }
  function selected() { var s = window.getSelection && window.getSelection(); return !!(s && !s.isCollapsed && String(s)); }
  // follow: open link as a tap on it would — a new tab for a ctrl-, cmd- or
  // shift-click, or a middle click (auxclick), else the link's own click.
  function follow(link, e) {
    if (e.ctrlKey || e.metaKey || e.shiftKey || e.button === 1) { window.open(link.href, '_blank', 'noopener'); return; }
    link.click();
  }
  document.addEventListener('auxclick', function (e) {
    var t = e.target;
    if (e.button !== 1 || !t || !t.closest) return;
    var card = t.closest(CARD), link = card && cardLink(card);
    if (!link || t.closest(CONTROLS) || t.closest('[data-asks-toggle]')) return;
    e.preventDefault();
    follow(link, e);
  });
  document.addEventListener('click', function (e) {
    var t = e.target;
    var chip = t && t.closest && t.closest('[data-asks-suggestion]');
    if (chip) {
      var c = chip.closest(CARD), box = c && c.querySelector('textarea');
      if (!box) return;
      e.preventDefault();
      var v = chip.getAttribute('data-text') || '';
      box.value = box.value.trim() ? box.value.replace(/\s+$/, '') + '\n' + v : v;
      try { box.dispatchEvent(new Event('input', { bubbles: true })); } catch (err) {}
      box.focus();
      return;
    }
    var card = t && t.closest && t.closest(CARD);
    if (!card) return;
    // A CARD WITH A PAGE (its head is its link, data-asks-card-link): its
    // chevron expands it in place; a tap anywhere else that is not a control
    // and does not end a text selection opens its page — through the link
    // itself, so a boosted navigation, and a modified click's new tab, are
    // the link's own.
    var link = cardLink(card);
    if (link) {
      if (t.closest('[data-asks-toggle]')) { if (!card.hasAttribute('data-asks-fixed')) setExpanded(card, card.getAttribute('data-expanded') !== 'true'); return; }
      if (t.closest(CONTROLS) || selected()) return;
      follow(link, e);
      return;
    }
    if (card.hasAttribute('data-asks-fixed')) return;
    if (!t.closest('[data-asks-toggle]')) {
      if (t.closest(CONTROLS)) return;
      var sel = window.getSelection && String(window.getSelection());
      if (sel) return;
    }
    setExpanded(card, card.getAttribute('data-expanded') !== 'true');
  });

  // overlayOpen: something modal is over the page — an open dialog, any
  // shown aria-modal element, the notifications panel, the mobile sidebar.
  // The feed's keys stand down while it is.
  function overlayOpen() {
    if (window.musterModalOpen && musterModalOpen()) return true;
    var np = document.getElementById('notif-panel');
    if (np && !np.classList.contains('hidden')) return true;
    var sb = document.getElementById('sidebar-root');
    if (sb && sb.getAttribute('data-open') === 'true' && window.musterNavDrawer && musterNavDrawer()) return true;
    return false;
  }
  document.addEventListener('keydown', function (e) {
    if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return;
    if (overlayOpen()) return;
    var t = e.target, typing = t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName));
    var list = visibleList();
    if (!list) return;
    var cur = t && t.closest ? t.closest(CARD) : null;
    if (cur && !list.contains(cur)) cur = null;
    if (e.key === 'Escape') {
      if (!cur) return;
      if (typing) { e.preventDefault(); focusCard(cur); return; }
      if (cur.getAttribute('data-expanded') === 'true' && !cur.hasAttribute('data-asks-fixed')) { e.preventDefault(); setExpanded(cur, false); focusCard(cur); }
      return;
    }
    if (typing) return;
    var cards = cardsOf(list), i = cards.indexOf(cur), onCard = cur && t === cur;
    var k = e.key;
    if (k === 'j' || (k === 'ArrowDown' && onCard)) { e.preventDefault(); focusCard(cards[i < 0 ? 0 : Math.min(i + 1, cards.length - 1)]); return; }
    if (k === 'k' || (k === 'ArrowUp' && onCard)) { e.preventDefault(); focusCard(cards[i < 0 ? 0 : Math.max(i - 1, 0)]); return; }
    if (!cur) return;
    if (k === 'Enter' && onCard && !cur.hasAttribute('data-asks-fixed')) { e.preventDefault(); setExpanded(cur, cur.getAttribute('data-expanded') !== 'true'); return; }
    if (k === 'a') { var box = cur.querySelector('textarea'); if (box) { e.preventDefault(); box.focus(); } return; }
    if (k === 'd') { var mic = cur.querySelector('button[data-dictate]'); if (mic && !mic.hidden) { e.preventDefault(); mic.click(); } return; }
  });

  // THE LIVE REFRESHES re-draw a feed (the Open feed: AttentionLiveScript; the
  // Answered feed: asksPageScript) and then dispatch the reveal event on it:
  // keep what the owner had (expanded cards, the focused card, and — on the
  // Open feed — no card that is leaving or settled), and let new cards enter.
  var known = {};
  // The fold of older task cards (AsksTaskFoldHTML): a refresh draws it closed, so the
  // reader's choice is kept here; its cards are measured once they show.
  var foldOpen = false;
  document.addEventListener('toggle', function (e) {
    var d = e.target;
    if (!d || !d.hasAttribute || !d.hasAttribute('` + asksTaskFoldAttr + `') || !d.isConnected) return;
    foldOpen = d.open;
    if (d.open) { markMore(d); openWide(d); }
  }, true);
  function ids(list) { var o = {}; Array.prototype.forEach.call(list.querySelectorAll(CARD), function (c) { if (c.id) o[c.id] = true; }); return o; }
  document.addEventListener('` + DictateRevealEvent + `', function (e) {
    var list = e.target;
    if (!list || !list.matches || !list.matches('[data-asks-feed]') || !list.id) return;
    var open = list === feed();
    var fold = list.querySelector('[` + asksTaskFoldAttr + `]');
    if (fold && foldOpen) fold.open = true;
    var focusId = list.getAttribute('data-asks-focus') || '';
    if (open) {
      Object.keys(leaving).forEach(function (k) { leaving[k].refreshed = true; leaving[k].listed = false; });
      // A card whose post is in flight: the one on screen, not the copy the
      // refresh drew (the post settles THAT node).
      Array.prototype.forEach.call(list.querySelectorAll(CARD), function (c) {
        if (c.id && leaving[c.id] && leaving[c.id].node !== c) { leaving[c.id].listed = true; c.replaceWith(leaving[c.id].node); }
      });
      // A refused card the refresh no longer lists: its refusal is said.
      Object.keys(refusedAt).forEach(function (k) {
        var e = refusedAt[k]; delete refusedAt[k];
        if (!list.querySelector('[id="' + k + '"]')) gone(e.question, e.why);
      });
      // 🔴 A CARD SETTLED IN PLACE STAYS IN ITS PLACE (kept): the refresh
      // no longer lists it, so it is put back where it was.
      Object.keys(kept).forEach(function (k) {
        var e = kept[k], cur = document.getElementById(k);
        if (cur === e.node && list.contains(cur)) return;
        if (cur && list.contains(cur)) { cur.replaceWith(e.node); return; }
        putBack(list, e);
      });
    }
    Array.prototype.forEach.call(list.querySelectorAll(CARD), function (c) {
      if (expanded[c.id]) { c.classList.add('asks-instant'); setExpanded(c, true); }
      if (known[list.id] && !known[list.id][c.id] && !reduced()) { c.classList.add('asks-enter'); setTimeout(function () { c.classList.remove('asks-enter'); }, 400); }
    });
    requestAnimationFrame(function () { Array.prototype.forEach.call(list.querySelectorAll('.asks-instant'), function (c) { c.classList.remove('asks-instant'); }); });
    known[list.id] = ids(list);
    // The refresh is innerHTML, not an htmx swap: the new cards' hx-post forms
    // are processed here.
    if (window.htmx) try { window.htmx.process(list); } catch (err) {}
    // 🔴 FOCUS COMES BACK, THE VIEWPORT NEVER MOVES. data-asks-focus outlives
    // the focus it records (a tapped card, the card an answer moved focus to:
    // nothing clears it when focus simply leaves), and every refresh — the
    // queue's event, the 60 s backstop, the app coming back to the foreground
    // — re-ran focusCard here, whose scrollIntoView pulled the page down to
    // that card wherever the reader had scrolled: the Asks page "opened
    // partially scrolled down". So the card takes focus back only when the
    // refresh took it (focus is on nothing now), and with preventScroll.
    if (focusId) {
      var f = document.getElementById(focusId), a = document.activeElement;
      if (f && list.contains(f) && (!a || a === document.body)) { try { f.focus({ preventScroll: true }); } catch (err) {} }
    }
    if (open) count();
    markMore(list);
    openWide(list);
  });
  // Which card had focus when a refresh replaced it (focusout fires first),
  // per feed.
  document.addEventListener('focusin', function (e) {
    var t = e.target, c = t && t.closest && t.closest(CARD), mine = c && c.closest('[data-asks-feed]');
    Array.prototype.forEach.call(document.querySelectorAll('[data-asks-feed]'), function (list) {
      if (list === mine && t === c) list.setAttribute('data-asks-focus', c.id);
      else if (t !== list) list.removeAttribute('data-asks-focus');
    });
  });

  // THE TAB SLIDE: the panel a tab change shows slides in from its side.
  function tabs() { var l = document.getElementById('asks-tabs'); return l ? Array.prototype.slice.call(l.querySelectorAll('[role="tab"]')) : []; }
  function selIndex() { var ts = tabs(); for (var i = 0; i < ts.length; i++) if (ts[i].getAttribute('aria-selected') === 'true') return i; return -1; }
  function slide() {
    var i = selIndex();
    if (i < 0) return;
    if (lastTab >= 0 && i !== lastTab && !reduced()) {
      var p = document.getElementById(tabs()[i].getAttribute('aria-controls'));
      if (p) {
        p.setAttribute('data-asks-slide', i > lastTab ? 'left' : 'right');
        setTimeout(function () { p.removeAttribute('data-asks-slide'); }, 400);
      }
    }
    lastTab = i;
  }
  function watchTabs() { lastTab = selIndex(); }
  // A tab change recounts (the count is the Open feed's, whatever is shown).
  document.addEventListener('click', function (e) { if (e.target && e.target.closest && e.target.closest('#asks-tabs [role="tab"]')) { setTimeout(count, 0); setTimeout(markSoon, 0); } });
  document.addEventListener('click', function (e) { if (e.target && e.target.closest && e.target.closest('#asks-tabs [role="tab"]')) setTimeout(slide, 0); });
  document.addEventListener('keydown', function (e) { if (e.target && e.target.closest && e.target.closest('#asks-tabs [role="tab"]')) setTimeout(slide, 0); });
  function remember() { Array.prototype.forEach.call(document.querySelectorAll('[data-asks-feed][id]'), function (l) { known[l.id] = ids(l); }); }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', function () { watchTabs(); remember(); keepDrawn(); markMore(document); openWide(document); });
  else { watchTabs(); remember(); keepDrawn(); markMore(document); openWide(document); }
  document.addEventListener('htmx:load', function () { watchTabs(); remember(); keepDrawn(); markSoon(); });

})();
`
