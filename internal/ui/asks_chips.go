package ui

// THE CHIP ROW'S LOOK: a one-line row of pill links, scrolled sideways, one of
// them active. The Asks page's filter chips were its first user and are gone
// (the one feed: internal/api asks_history.go); the look stays for the rows
// that still draw it — an officer's activity filter (internal/api
// officer_activity.go) and the pages search's waiting count (page_search.go).
//
// 🔴 ONE LINE, SCROLLED SIDEWAYS (AsksChipsRowClass): a wrapped row took four
// lines of a phone's screen above the first card; its right edge fades
// (AsksChipsClass's ::after) so a cut chip reads as "more this way".
const (
	AsksChipsClass      = "relative -mt-1 min-w-0 px-1 after:pointer-events-none after:absolute after:inset-y-0 after:right-0 after:w-6 after:bg-gradient-to-l after:from-bg after:content-['']"
	AsksChipsRowClass   = "-mx-1 flex min-w-0 flex-nowrap items-center gap-1.5 overflow-x-auto px-1 py-0.5 pr-6 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
	AsksChipClass       = "press inline-flex min-h-[44px] shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 text-[13px] font-medium ring-1 ring-inset transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
	AsksChipIdleClass   = "bg-s1 text-fg ring-line hover:bg-s2"
	AsksChipActiveClass = "bg-accent text-on-accent ring-accent"
	AsksChipCountClass  = "text-xs font-normal opacity-70"
)
