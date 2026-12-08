package api

import (
	"html"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// ONE CARD FOR EVERY ASK (docs/attention.md "The ask card").
//
// Every ask — an officer's escalation or question, the chief's, an app's or a
// plugin's, a step-up confirmation, a scheduled job's notice — is drawn in ONE
// frame, on the card drawn with a return (the morning report's, an officer
// page's Needs you), the Asks feed's card and the ask's own page alike, its
// parts in this order, each found by its marker
// (askFrameMarkers):
//
//	who       who is asking, by its plain name (the card's head);
//	source    where the ask came from, as chips that are links — the session
//	          or agent, the task, the officer's page, the session a chief's
//	          proposal is about, the earlier ask it follows — and one small
//	          chip per piece of officer work it is about (the item it was
//	          raised from first: askReadRefs), whose popover says
//	          what that work is (ask_source.go);
//	headline  the question (or the kind's own body in its place: a step-up
//	          card's post preview, a job's card);
//	why       one line of why it is here;
//	refs      live reference cards (ask_refs.go);
//	answer    the answer buttons and box, where the ask takes one — and, on an
//	          officer's escalation, one plain line under them saying what
//	          answering and dismissing do (askEscalationLineHTML);
//	more      the officer's own longer account, folded ("More from …");
//	details   the long context, folded and CLOSED by default ("Details"):
//	          an officer's item line — unless that item is already a chip in
//	          the source row — and the outside message it is about.
//
// A kind keeps what it already draws (a step-up card's confirm flow, a job's
// live card, a chief proposal's body): the frame orders the parts, it does not
// flatten them. 🔴 THE TOP LAYER CARRIES NO IDS: an officer's and an item's
// ids are behind an ⓘ (askEscalationLineHTML, the reference cards') or inside
// the closed Details.
// ---------------------------------------------------------------------------

// The frame's parts.
const (
	askPartWho      = "who"
	askPartSource   = "source"
	askPartHeadline = "headline"
	askPartWhy      = "why"
	askPartRefs     = "refs"
	askPartAnswer   = "answer"
	askPartMore     = "more"
	askPartDetails  = "details"
)

// askFrameOrder is the frame's parts, in the one order every surface draws
// them.
var askFrameOrder = []string{askPartWho, askPartSource, askPartHeadline, askPartWhy, askPartRefs, askPartAnswer, askPartMore, askPartDetails}

// askFrameMarkers is how each part is found in a drawn card: the attribute
// its element carries. The parts the frame added carry data-ask-part; the
// older ones keep the markers every surface already drew them with (each
// kind's own: the question's, a step-up card's, a job card's), so the frame
// names them without re-marking — one ledger, read by the structure tests.
var askFrameMarkers = map[string][]string{
	askPartWho:      {"data-attention-title", "data-ask-source"},
	askPartSource:   {`data-ask-part="source"`},
	askPartHeadline: {"data-ask-headline=", "data-attention-text", "data-ask-question", "data-stepup-title"},
	askPartWhy:      {"data-asks-context", "data-stepup-why"},
	askPartRefs:     {`data-ask-part="refs"`},
	askPartAnswer:   {"data-attention-answer", "data-asks-stepup-row"},
	askPartMore:     {`data-ask-part="more"`},
	askPartDetails:  {`data-ask-part="details"`},
}

// askPartAttr is the attribute marking a part the frame added.
func askPartAttr(part string) string { return `data-ask-part="` + part + `"` }

// askDetailsSummary is the Details fold's label.
const askDetailsSummary = "Details"

// askDetailsHTML is the frame's Details part: inner folded under "Details",
// CLOSED by default; "" for no inner.
func askDetailsHTML(inner string) string {
	if strings.TrimSpace(inner) == "" {
		return ""
	}
	return `<details class="min-w-0 text-sm" ` + askPartAttr(askPartDetails) + `><summary class="cursor-pointer select-none text-sm font-semibold text-fg2">` +
		askDetailsSummary + `</summary><div class="mt-2 flex min-w-0 flex-col gap-2">` + inner + "</div></details>\n"
}

// askContextDetailsHTML is what an ask's Details fold holds: an officer's
// item line and the outside message it is about (officerContextHTML). ""
// for an ask with none. chips are the reference cards drawn as chips in the
// source row (askWorkChips): an item among them is not named a second time
// here — only the message it is about stays.
func askContextDetailsHTML(c *attention.ItemContext, chips []askRefCard) string {
	return askDetailsHTML(officerContextBodyHTML(c, !itemIsChip(c, chips)))
}

// itemIsChip reports whether c's item is one of chips (askWorkChips).
func itemIsChip(c *attention.ItemContext, chips []askRefCard) bool {
	if c == nil {
		return false
	}
	for _, k := range askWorkChips(chips) {
		if k.ItemID == c.ItemID {
			return true
		}
	}
	return false
}

// askMoreLabel heads the officer's longer account.
func askMoreLabel(c *attention.ItemContext) string {
	return "More from " + ui.OfficerSourceName(c.Officer)
}

// askMoreHTML is an officer's escalation's longer account (c.More, its
// summary), folded under "More from <officer>"; "" for none.
func askMoreHTML(c *attention.ItemContext) string {
	if c == nil || strings.TrimSpace(c.More) == "" {
		return ""
	}
	cut := ""
	if c.MoreCut {
		cut = `<p class="text-xs text-fg2" data-ask-more-cut>Cut here: the officer's account is longer.</p>`
	}
	return `<details class="min-w-0 text-sm" ` + askPartAttr(askPartMore) + `><summary class="cursor-pointer select-none text-sm font-semibold text-fg2">` +
		html.EscapeString(askMoreLabel(c)) + `</summary><div class="mt-2 whitespace-pre-wrap break-words text-sm text-fg" data-ask-more-body>` +
		html.EscapeString(c.More) + `</div>` + cut + "</details>\n"
}

// askEscalationLine is what answering and dismissing an officer's escalation
// do, in plain words, for officer (its shown name); closes are the answers
// that close the item instead (attention.ItemContext.Closes).
func askEscalationLine(officer string, closes []string) string {
	if len(closes) == 0 {
		return "Answering sends your reply to " + officer + ". Dismissing leaves it waiting."
	}
	return "“" + strings.Join(closes, "” or “") + "” closes it with nothing done; any other answer goes back to " + officer + ". Dismissing leaves it waiting."
}

// askEscalationLineHTML is the line under an officer's escalation's answer
// buttons (askEscalationLine), with the item's ids behind its ⓘ; "" for any
// other ask. key makes the ⓘ's id unique in the document.
func askEscalationLineHTML(key string, c *attention.ItemContext) string {
	if c == nil || !c.Escalated {
		return ""
	}
	info := ui.InfoSheetHTML(ui.InfoSheet{ID: key + "-escalation-info", Label: "Details of this item", Heading: "Details",
		Lead: "What muster records for the item:", Code: officerItemCode(c)})
	return `<div class="flex min-w-0 items-center gap-1" data-ask-escalation-line><p class="min-w-0 flex-1 break-words text-xs text-fg2">` +
		html.EscapeString(askEscalationLine(ui.OfficerSourceName(c.Officer), c.Closes)) + `</p>` + info + "</div>\n"
}

// officerItemCode is an officer ask's ids, as its ⓘ shows them.
func officerItemCode(c *attention.ItemContext) string {
	return "officer " + c.Officer + " · item " + strconv.FormatInt(c.ItemID, 10) + " · " + c.Kind + " · " + c.Subject
}

// askTailHTML is the frame's parts after the answer, the same on every
// surface: the escalation line, the officer's longer account, and Details.
func askTailHTML(it attentionItem) string {
	return askEscalationLineHTML(it.Key, it.Context) + askMoreHTML(it.Context) + askContextDetailsHTML(it.Context, it.refCards)
}
