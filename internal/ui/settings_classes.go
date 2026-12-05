package ui

// CLASSES THE SETTINGS PAGES BUILD AS STRINGS (internal/api). Tailwind scans
// internal/ui and only a few named internal/api files (tailwind.config.js), so
// a class written only in another internal/api file is never emitted and the
// element renders unstyled — with no build error. These are written here, in
// a scanned file, and the pages use the constants.

// FileInputClass is a native file input with its button drawn as a secondary
// button (Tailwind's file: variant styles ::file-selector-button), 44px tall:
// the input keeps its own keyboard, file dialog and "no file chosen" text.
const FileInputClass = "block w-full min-h-[44px] text-sm text-fg2 " +
	"file:mr-3 file:min-h-[44px] file:cursor-pointer file:rounded-md file:border file:border-solid file:border-edge file:bg-bg " +
	"file:px-3 file:py-2 file:text-sm file:font-semibold file:text-fg hover:file:bg-s2"

// GroupHeadingClass is a small upper-case heading over a group of cards.
const GroupHeadingClass = "px-1 text-xs font-medium uppercase tracking-wide text-muted"

// GroupDisclosureClass is a group of cards that starts shut (<details>); its
// summary is GroupSummaryClass and its chevron GroupChevron — the sidebar's
// Superseded group's shape (navSupersededGroup), for a page.
const GroupDisclosureClass = "group/grp flex flex-col"

// GroupSummaryClass is GroupDisclosureClass's <summary>: 44px, no marker.
const GroupSummaryClass = "press flex min-h-[44px] cursor-pointer list-none items-center gap-2 rounded-lg px-1 text-xs font-medium uppercase tracking-wide text-muted transition hover:text-fg [&::-webkit-details-marker]:hidden"

// GroupChevron turns a quarter when its GroupDisclosureClass is open.
const GroupChevron = `<svg class="h-3.5 w-3.5 shrink-0 transition-transform group-open/grp:rotate-90" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M7 5l5 5-5 5"/></svg>`

// StepsClass is a short numbered list of plain steps.
const StepsClass = "flex list-decimal flex-col gap-1 pl-5 text-sm text-fg2"

// BrandLogoLargeClass is the server's logo above the sign-in and not-found
// cards (internal/api loginBrandHTML): 64px tall, its width following. Written
// in branding.go only, "h-16" was never emitted, and a square logo drew at its
// natural 192px.
const BrandLogoLargeClass = "h-16 w-auto max-w-[12rem] object-contain"
