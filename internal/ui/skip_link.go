package ui

import (
	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// SKIP TO CONTENT (the UI audit's accessibility finding): on every page with
// the sidebar, the first Tab landed in the menu, and a keyboard user crossed
// the whole menu to reach the page. The first focusable thing in the document
// is now a "Skip to content" link, hidden until it has focus.
//
// 🔴 ONE LINK, IN THE SIDEBAR'S ROOT. Every document with the sidebar draws it
// through sidebarIn, and the link is that element's first child — before the
// menu in the document's order — so no page can have the menu and miss the
// link (TestEveryDocumentWithTheSidebarSkipsToItsContent).
//
// Its target is #main-content (MainContentID), a REAL fragment, no script:
// following it moves focus there because the target carries tabindex="-1"
// (focusable, never in the Tab order), so the next Tab is the page's first
// control. The target is an empty element drawn immediately BEFORE the
// document's <main> (mainTargetBefore), never the <main> itself:
//   - 🔴 htmx SETTLES ATTRIBUTES BY ID across a boosted navigation: an element
//     in the new body with the id of one in the old starts with the OLD one's
//     attributes and takes its own a moment later. Every document's <main> was
//     #main-content with its own classes, so a boosted agent page → board
//     drew the board's column with the agent page's width first — a 0.016
//     layout shift (cls.spec, phone). The empty target's attributes are the
//     same in every document, so settling it changes nothing.
//   - several <main>s have ids their scripts need (#app-main, #mv-log).
// Exactly one per document (TestEveryDocumentWithTheSidebarSkipsToItsContent).
// A boosted body does not boost the link: htmx never boosts an href that
// starts with "#". The update pill does not count the target as a control
// (pwa.go CONTROLS).

// SkipLinkID is the link's id.
const SkipLinkID = "skip-to-content"

// MainContentID is the skip link's target.
const MainContentID = "main-content"

// mainTargetBefore is the skip link's target: an empty, focusable element
// drawn immediately before the document's <main>.
func mainTargetBefore() g.Node {
	return Span(ID(MainContentID), g.Attr("tabindex", "-1"), g.Attr("data-main-start", ""), Class("sr-only"))
}

// skipLink is the "Skip to content" link: visually hidden until focused, then
// a 44px pill at the top left, above the sidebar.
func skipLink() g.Node {
	return A(
		ID(SkipLinkID),
		Href("#"+MainContentID),
		g.Attr("data-skip-link", ""),
		Class("sr-only focus:not-sr-only focus:fixed focus:left-3 focus:top-3 focus:z-[100] focus:inline-flex focus:min-h-[44px] focus:items-center focus:rounded-lg focus:bg-accent focus:px-4 focus:text-sm focus:font-semibold focus:text-on-accent focus:shadow-lg focus:outline-none focus:ring-2 focus:ring-focus"),
		g.Text("Skip to content"),
	)
}
