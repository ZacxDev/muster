package ui

import "html"

// THE OFFICER PAGE's classes that only its own sections draw (internal/api
// officers_pages.go, officer_needs_you.go, officer_page_charter.go). They live
// here, not there, because the stylesheet scans internal/ui and not
// internal/api: a class written only in internal/api renders unstyled.
//
// 🔴 MOBILE FIRST: every row is a column on a phone and a row from sm: up,
// and every control is at least 44px tall.
const (
	// QuietDangerButtonClass is a destructive action that is not the screen's
	// primary one (UI audit B5, B18): danger text on a danger-tinted ring, no
	// fill — it reads as "this destroys", without the weight of the screen's
	// one primary action. The confirm a quiet one opens keeps the filled
	// danger.
	QuietDangerButtonClass = "press inline-flex min-h-[44px] items-center justify-center rounded-lg px-4 text-sm font-semibold text-st-error-fg ring-1 ring-inset ring-st-error-fg/40 transition hover:bg-st-error-bg"
	// OfficerCharterTextClass is the charter read where it cannot be edited:
	// its own line breaks kept, long words wrapped, never wider than the card.
	OfficerCharterTextClass = "max-h-80 overflow-y-auto whitespace-pre-wrap break-words rounded-lg bg-bg px-3 py-2 text-sm text-fg ring-1 ring-inset ring-edge"
	// OfficerCharterInputClass is the charter's editor: the card's full width.
	OfficerCharterInputClass = "block min-h-[11rem] w-full min-w-0 resize-y rounded-md bg-bg px-3 py-2 text-base leading-relaxed text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus"
	// OfficerButtonRowClass is a row of a section's buttons: stacked and full
	// width on a phone, side by side from sm: up.
	OfficerButtonRowClass = "flex flex-col gap-2 sm:flex-row sm:flex-wrap"
	// OfficerRowButtonClass widens a button in OfficerButtonRowClass on a phone.
	OfficerRowButtonClass = "w-full justify-center sm:w-auto"
	// OfficerVersionChipClass is the charter's "Version 3" chip.
	OfficerVersionChipClass = "inline-flex shrink-0 items-center rounded-full bg-s2 px-2 py-0.5 text-xs font-medium text-fg2"
	// OfficerStaleClass is the warning that it works from an older version.
	OfficerStaleClass = "rounded-lg bg-st-warning-bg px-3 py-2 text-sm text-st-warning-fg"
	// OfficerDisclosureClass is a section's <summary> that opens more of it.
	OfficerDisclosureClass = "flex min-h-[44px] cursor-pointer items-center gap-2 text-sm font-medium text-accent"
	// OfficerSpendWordsClass is the spend bar's line: "$8.00 of $10 today"
	// and its state, wrapping under each other on a phone.
	OfficerSpendWordsClass = "flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1"
	// OfficerSpendHeldClass is the held line under a full bar.
	OfficerSpendHeldClass = "text-sm text-st-error-fg"
	// OfficerSpendNearClass is the "getting close" line under an amber bar.
	OfficerSpendNearClass = "text-sm text-st-warning-fg"
	// OfficerShowSessionClass is a Needs-you item's "Show session" button: a
	// quiet, full-width-on-a-phone 44px link to the session that made it.
	OfficerShowSessionClass = "press inline-flex min-h-[44px] w-full items-center justify-center gap-2 rounded-md bg-bg px-3 py-2 text-sm font-semibold text-fg ring-1 ring-inset ring-edge sm:w-auto"
	// OfficerTabsBarClass is the officer page's tablist row: it scrolls
	// sideways on its own on a narrow screen, never the page.
	OfficerTabsBarClass = "flex min-w-0 overflow-x-auto border-b border-line"
	// OfficerPanelClass is one tab's panel content.
	OfficerPanelClass = "flex min-w-0 flex-col gap-4 pt-3"
	// OfficerOverviewGridClass lays the Overview's sections out: one column
	// on a phone, two from lg: up (the head card spans both: OfficerSpanClass).
	OfficerOverviewGridClass = "grid min-w-0 grid-cols-1 items-start gap-4 lg:grid-cols-2"
	// OfficerSpanClass makes a section of OfficerOverviewGridClass span both
	// columns.
	OfficerSpanClass = "min-w-0 lg:col-span-2"
	// OfficerCardGridClass lays out a list of cards (content, activity): one
	// column on a phone, more as the column widens.
	OfficerCardGridClass = "grid min-w-0 grid-cols-1 gap-3 md:grid-cols-2 2xl:grid-cols-3"
	// OfficerCardClass is one tappable card (an entry, an activity row): the
	// whole card opens its detail, so it is one 44px+ target.
	OfficerCardClass = "press flex w-full min-w-0 flex-col gap-2 rounded-xl bg-bg px-3 py-3 text-left ring-1 ring-inset ring-edge transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
	// OfficerFeedMoreClass is the feed's Show more row: the grid's whole width.
	OfficerFeedMoreClass = "col-span-full flex justify-center py-3"
	// OfficerCardTextClass is a card's first lines of text, clamped.
	OfficerCardTextClass = "line-clamp-3 whitespace-pre-wrap break-words text-sm text-fg2"
	// OfficerCardHintClass is a card's one line of text (an activity row's
	// "needs you", "proposes" or "did" line), clamped to one line.
	OfficerCardHintClass = "line-clamp-1 break-words text-sm text-fg2"
	// OfficerFullReportSummaryClass is the <summary> of an activity entry's
	// "Full report" disclosure: a 44px tap target.
	OfficerFullReportSummaryClass = "flex min-h-[44px] cursor-pointer items-center text-sm font-medium text-fg underline underline-offset-2"
	// OfficerKindBadgeClass is a card's kind ("Sent", "Work", a venue).
	OfficerKindBadgeClass = "inline-flex shrink-0 items-center rounded-full bg-s2 px-2 py-0.5 text-xs font-semibold text-fg2"
	// OfficerPreviewClass is the instructions' preview on the head card: its
	// first lines, clamped.
	OfficerPreviewClass = "line-clamp-4 whitespace-pre-wrap break-words text-sm text-fg"
	// OfficerCharterSummaryClass is the instructions' <summary>: the whole
	// preview is the tap target that opens them, with no marker of its own.
	OfficerCharterSummaryClass = "flex min-h-[44px] min-w-0 cursor-pointer list-none flex-col gap-2 rounded-lg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus [&::-webkit-details-marker]:hidden"
	// OfficerOpenHiddenClass hides a <summary>'s part once its <details>
	// (class group) is open; OfficerOpenShownClass shows one only then.
	OfficerOpenHiddenClass = "group-open:hidden"
	OfficerOpenShownClass  = "hidden group-open:flex"
	// OfficerUsesClass is the head card's "what it uses" list: a label
	// column and a value column, wrapping inside the card.
	OfficerUsesClass = "grid grid-cols-[auto,1fr] gap-x-3 gap-y-1 text-sm"
	// OfficerCharterEditorClass is the instructions' editor once opened: most
	// of a phone's screen, so a long text is comfortable to read and change.
	OfficerCharterEditorClass = "block min-h-[55dvh] w-full min-w-0 resize-y rounded-md bg-bg px-3 py-2 text-base leading-relaxed text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus sm:min-h-[22rem]"
	// OfficerMediaClass is one image in a detail view: as wide as the sheet,
	// never taller than most of the screen.
	OfficerMediaClass = "max-h-[60dvh] w-full rounded-lg bg-s2 object-contain ring-1 ring-line"
	// OfficerLimitInputClass is the daily limit's amount field.
	OfficerLimitInputClass = "min-h-[44px] w-32 rounded-md bg-bg px-3 py-2 text-base text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus"
	// AgentMomentMarkerClass is the agent page's marker of a moment
	// (AgentMomentHref): a labelled rule across the conversation.
	// AgentMomentGoneClass is the agent page's note that the moment is no
	// longer in the conversation.
	AgentMomentGoneClass   = "my-2 rounded-lg bg-s2 px-3 py-2 text-xs text-fg2"
	AgentMomentMarkerClass = "my-2 flex scroll-mt-24 items-center gap-2 text-xs font-semibold text-accent before:h-px before:flex-1 before:bg-accent/50 after:h-px after:flex-1 after:bg-accent/50"
)

// OfficerSheetMountID is the officer page's mount for a detail loaded by
// hx-get (a content entry's): OfficerModalHTML is swapped into it, and its
// Close empties it.
const OfficerSheetMountID = "officer-sheet"

// OfficerModalHTML is a detail view loaded into OfficerSheetMountID: a bottom
// sheet on a phone, centred from sm: up (the task modal's look), with its
// heading, a Close that empties the mount, and body (HTML the caller has
// escaped). The backdrop closes it too, and so does Escape (the page's
// script).
func OfficerModalHTML(heading, body string) string {
	const closeJS = "var m=document.getElementById('" + OfficerSheetMountID + "');if(m)m.innerHTML='';"
	return `<div class="fixed inset-0 z-50 flex items-end justify-center sm:items-center" role="dialog" aria-modal="true" aria-labelledby="officer-sheet-title" data-officer-modal>` +
		`<div class="absolute inset-0 bg-black/60 backdrop-blur-sm" onclick="` + closeJS + `"></div>` +
		`<div class="relative z-10 flex max-h-[90dvh] w-full max-w-lg flex-col overflow-hidden rounded-t-2xl bg-s1 shadow-2xl ring-1 ring-line sm:rounded-2xl">` +
		`<div class="flex items-center gap-2 border-b border-line px-4 py-2"><p id="officer-sheet-title" class="flex-1 text-sm font-semibold text-fg">` + html.EscapeString(heading) + `</p>` +
		`<button type="button" aria-label="Close" data-officer-modal-close onclick="` + closeJS + `" class="press inline-flex h-11 w-11 items-center justify-center rounded-lg text-muted transition hover:bg-s2 hover:text-fg">` +
		`<svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 6 6 18M6 6l12 12"/></svg></button></div>` +
		`<div class="flex min-h-0 flex-col gap-3 overflow-y-auto px-4 py-3">` + body + `</div></div></div>`
}

// OfficerCardSheetHTML is a card's detail as a popover sheet (an activity
// row's): the card is a <button popovertarget=id>, this its sibling. The
// same look and behaviour as the ⓘ sheet (InfoSheet): a bottom sheet on a
// phone, centred from sm: up, Escape and a tap outside close it. body is HTML
// the caller has escaped. Opened by a hover (an ask's work chip,
// ask_source.go's data-hover-open), it dims nothing.
func OfficerCardSheetHTML(id, heading, body string) string {
	esc := html.EscapeString
	return `<div id="` + esc(id) + `" popover="auto" role="dialog" aria-labelledby="` + esc(id) + `-title" data-officer-card-sheet data-own-swipe ` +
		`class="hidden [&:popover-open]:flex mx-auto mb-0 mt-auto max-h-[90dvh] w-full max-w-lg flex-col overflow-hidden rounded-t-2xl bg-s1 p-0 text-left text-fg shadow-2xl ring-1 ring-line backdrop:bg-black/60 data-[hover-open]:backdrop:bg-transparent sm:m-auto sm:rounded-2xl">` +
		`<div class="flex items-center gap-2 border-b border-line px-4 py-2"><p id="` + esc(id) + `-title" class="flex-1 text-sm font-semibold text-fg">` + esc(heading) + `</p>` +
		`<button type="button" popovertarget="` + esc(id) + `" popovertargetaction="hide" aria-label="Close" class="press inline-flex h-11 w-11 items-center justify-center rounded-lg text-muted transition hover:bg-s2 hover:text-fg">` +
		`<svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 6 6 18M6 6l12 12"/></svg></button></div>` +
		`<div class="flex min-h-0 flex-col gap-3 overflow-y-auto px-4 py-3">` + body + `</div></div>`
}
