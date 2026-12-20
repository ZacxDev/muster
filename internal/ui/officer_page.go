package ui

import (
	"html"
	"strconv"
)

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
	// It is markdown RENDERED (OfficerMarkdownHTML): its blocks break the
	// lines, so no whitespace-pre-wrap.
	OfficerCharterTextClass = "flex max-h-[60dvh] min-w-0 flex-col gap-2 overflow-y-auto break-words rounded-lg bg-bg px-3 py-2 text-sm text-fg ring-1 ring-inset ring-edge"
	// OfficerCharterSectionClass is the Instructions block: a named group,
	// so its preview hides while its own <details> (a direct child) is open
	// — a code block's <details> inside the preview does not count.
	OfficerCharterSectionClass = "group/charter flex min-w-0 flex-col gap-2 border-t border-line pt-3"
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
	// OfficerProposalCardClass is the card of a change the officer proposed
	// to its own instructions.
	OfficerProposalCardClass = "flex min-w-0 flex-col gap-2 rounded-xl bg-s2/60 px-4 py-3 ring-1 ring-inset ring-line"
	// OfficerCharterDiffClass is a proposal's before/after: one line per row,
	// wrapping, scrolling inside itself when long.
	OfficerCharterDiffClass = "flex max-h-96 min-w-0 flex-col overflow-y-auto rounded-md bg-bg py-1 font-mono text-sm ring-1 ring-inset ring-edge"
	// OfficerDiffKeptClass, OfficerDiffRemovedClass and OfficerDiffAddedClass
	// are its kept, removed and added lines; OfficerDiffGapClass the folded
	// run of unchanged lines.
	OfficerDiffKeptClass    = "whitespace-pre-wrap break-words px-3 text-fg2"
	OfficerDiffRemovedClass = "whitespace-pre-wrap break-words bg-st-error-bg px-3 text-st-error-fg line-through"
	OfficerDiffAddedClass   = "whitespace-pre-wrap break-words bg-st-complete-bg px-3 text-st-complete-fg"
	OfficerDiffGapClass     = "px-3 py-0.5 text-xs italic text-fg2"
	// OfficerLinkButtonClass is a button drawn as an inline link (the
	// version line's Revert), still a 44px-tall target.
	OfficerLinkButtonClass = "inline-flex min-h-[44px] items-center text-xs font-medium text-accent underline-offset-2 hover:underline"
	// OfficerDisclosureClass is a section's <summary> that opens more of it.
	OfficerDisclosureClass = "flex min-h-[44px] cursor-pointer items-center gap-2 text-sm font-medium text-accent"
	// OfficerSpendWordsClass is the spend bar's line: "$8.00 of $10 today"
	// and its state, wrapping under each other on a phone.
	OfficerSpendWordsClass = "flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1"
	// OfficerSpendClass is the compact spend strip: one line over one thin
	// bar, no card of its own (the old card's padding and ring are gone).
	OfficerSpendClass = "flex min-w-0 flex-col gap-1.5"
	// OfficerRunActionsClass is the run strip's one row of buttons (Run now,
	// Pause, Edit limit): side by side on a phone too — three short labels
	// fit 390px — wrapping only if they must.
	OfficerRunActionsClass = "flex min-w-0 flex-wrap items-start gap-2"
	// OfficerRunFormClass is a one-button form in that row.
	OfficerRunFormClass = "flex"
	// OfficerRunButtonClass is a button in that row: a 44px target (the
	// admin button classes' min-h) with centred words.
	OfficerRunButtonClass = "inline-flex items-center justify-center"
	// OfficerRunIconButtonClass is an ICON button in that row (Run now, Pause
	// / Resume, Edit limit): its icon centred in a target at least 44px wide
	// as well as tall (the admin button classes' min-h), so a phone's finger
	// lands on it. Its name is its aria-label and title (OfficerRunIcon).
	OfficerRunIconButtonClass = "inline-flex min-w-[44px] items-center justify-center"
	// OfficerLimitEditClass is Edit limit's <details>: once open it takes the
	// row's whole width, so its panel is never squeezed beside the buttons.
	OfficerLimitEditClass = "min-w-0 open:basis-full"
	// OfficerLimitSummaryClass makes its <summary> a button: no marker.
	OfficerLimitSummaryClass = "w-fit cursor-pointer list-none [&::-webkit-details-marker]:hidden"
	// OfficerLimitPanelClass is what Edit limit opens.
	OfficerLimitPanelClass = "mt-2 flex min-w-0 flex-col gap-2 rounded-lg bg-bg px-3 py-3 ring-1 ring-inset ring-edge"
	// OfficerRunTimesClass is How it runs' two lines, Next run and Last
	// run: a label column and a value column that wraps inside the card.
	OfficerRunTimesClass = "grid grid-cols-[auto,1fr] items-baseline gap-x-3 gap-y-2 text-sm"
	// OfficerLastRunLinkClass is Last run's link to what that run did: the
	// whole line, a 44px target.
	OfficerLastRunLinkClass = "inline-flex min-h-[44px] min-w-0 flex-wrap items-center gap-x-1 text-fg underline underline-offset-2 hover:text-accent"
	// OfficerInstanceGridClass lays out the instance cards: one column on a
	// phone, more as the column widens.
	OfficerInstanceGridClass = "grid min-w-0 grid-cols-1 gap-2 sm:grid-cols-2 xl:grid-cols-3"
	// OfficerInstanceIdleCardClass is an instance card with no page to open
	// yet (not started): the card's look, not a link.
	OfficerInstanceIdleCardClass = "flex min-h-[44px] w-full min-w-0 flex-col gap-1 rounded-xl bg-bg px-3 py-3 ring-1 ring-inset ring-edge"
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
	// OfficerFeedRunsClass is the Activity feed's list of runs: one run (what
	// woke it, and the entries that run made) under another.
	OfficerFeedRunsClass = "flex min-w-0 flex-col gap-5"
	// OfficerFeedRunClass is one run of the feed; OfficerFeedRunHeadClass its
	// heading line (what woke it, when, and its links), wrapping on a phone.
	OfficerFeedRunClass     = "flex min-w-0 scroll-mt-24 flex-col gap-2"
	OfficerFeedRunHeadClass = "flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-1 text-sm"
	// OfficerFeedTriggerClass is a run's trigger words; OfficerFeedTriggerLinkClass
	// the same words as a link to where the trigger lives (its schedule).
	OfficerFeedTriggerClass     = "min-w-0 break-words font-semibold text-fg"
	OfficerFeedTriggerLinkClass = "min-w-0 break-words font-semibold text-fg underline underline-offset-2 hover:text-accent"
	// OfficerFeedRunLinkClass is a run heading's quiet link (Show session).
	OfficerFeedRunLinkClass = "text-xs text-fg2 underline underline-offset-2 hover:text-accent"
	// OfficerPageFrameClass is the Overview's frame of the officer's own
	// page: most of the screen's height on a phone and a desktop alike, so
	// the page reads at full size there (Open shows it whole).
	//
	// 🔴 IT LIVES HERE, NOT IN internal/api: Tailwind scans internal/ui only
	// (tailwind.config.js), and the frame's old height utilities (half the
	// screen, at least 280 pixels), written in internal/api/officer_page.go,
	// were never emitted — the frame fell back to the browser's default
	// 150px.
	OfficerPageFrameClass = "block h-[75dvh] min-h-[480px] w-full rounded-lg border border-line bg-bg"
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
	// It is markdown rendered (OfficerMarkdownHTML), so it is clamped by
	// height, its last lines faded, rather than by line count; hidden while
	// the whole text is open (OfficerCharterSectionClass).
	OfficerPreviewClass = "flex max-h-24 min-w-0 flex-col gap-1 overflow-hidden break-words text-sm text-fg [mask-image:linear-gradient(to_bottom,black_4.5rem,transparent_6rem)] group-has-[>details[open]]/charter:hidden"
	// OfficerCharterSummaryClass is the instructions' <summary>: "Read or
	// change them" (and "Close" once open), a 44px target with no marker.
	OfficerCharterSummaryClass = "flex min-h-[44px] w-fit cursor-pointer list-none items-center rounded-lg text-sm font-medium text-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus [&::-webkit-details-marker]:hidden"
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

// OfficerMarkdownHTML is an officer's text (its instructions) as the app
// draws markdown: markdownHTML, the chat's own escape-first renderer — every
// author character escaped, only the renderer's own tags emitted, a link only
// for http(s) or one of muster's own paths. Raw HTML in the text (a <script>,
// an <img onerror>) is drawn as text, never live.
func OfficerMarkdownHTML(src string) string { return markdownHTML(src) }

// StatusDotHTML is a small round marker beside a label: the running colour
// when on, a muted one when not. Decoration only (aria-hidden): the words
// beside it say the state.
func StatusDotHTML(on bool) string {
	tone := "bg-muted/60"
	if on {
		tone = "bg-st-running-fg"
	}
	return `<span class="h-2 w-2 shrink-0 rounded-full ` + tone + `" aria-hidden="true" data-status-dot="` + strconv.FormatBool(on) + `"></span>`
}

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

// The Budget card's icon buttons (internal/api officerRunHTML,
// dailyLimitHTML): each is drawn by OfficerRunIcon, with its name as its
// aria-label and title, so a screen reader says it and a pointer shows it.
const (
	OfficerIconRunNow    = "run-now"
	OfficerIconPause     = "pause"
	OfficerIconResume    = "resume"
	OfficerIconEditLimit = "edit-limit"
)

// officerRunIconPaths are each icon's strokes (a 24px grid): a bolt for Run
// now (once, now — not a play, which is Resume's), two bars for Pause, a
// play triangle for Resume, a pencil for Edit limit.
var officerRunIconPaths = map[string]string{
	OfficerIconRunNow:    `<path d="M13 2 3 14h9l-1 8 10-12h-9l1-8z"/>`,
	OfficerIconPause:     `<rect x="6" y="4" width="4" height="16" rx="1"/><rect x="14" y="4" width="4" height="16" rx="1"/>`,
	OfficerIconResume:    `<path d="M7 4v16l13-8z"/>`,
	OfficerIconEditLimit: `<path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z"/>`,
}

// OfficerRunIcon is icon's SVG, hidden from assistive technology (its
// button's aria-label names it); "" for an icon it does not know.
func OfficerRunIcon(icon string) string {
	p, ok := officerRunIconPaths[icon]
	if !ok {
		return ""
	}
	return `<svg class="h-5 w-5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false" data-run-icon="` + icon + `">` + p + `</svg>`
}
