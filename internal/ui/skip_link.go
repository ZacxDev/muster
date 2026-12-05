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
// Its target is the document's <main>, whatever its id (#app-main on an app
// screen, none on most): activating it moves focus there (tabindex="-1" makes
// a <main> focusable without putting it in the Tab order), so the next Tab is
// the page's first control. The href names SkipLinkTarget only as a fallback.

// SkipLinkID is the link's id.
const SkipLinkID = "skip-to-content"

// SkipLinkTarget is the fragment the link names.
const SkipLinkTarget = "#main-content"

// skipLinkJS moves focus to the document's first <main>.
const skipLinkJS = `var m=document.querySelector('main');if(m){event.preventDefault();if(!m.hasAttribute('tabindex'))m.setAttribute('tabindex','-1');m.focus();}`

// skipLink is the "Skip to content" link: visually hidden until focused, then
// a 44px pill at the top left, above the sidebar.
func skipLink() g.Node {
	return A(
		ID(SkipLinkID),
		Href(SkipLinkTarget),
		g.Attr("data-skip-link", ""),
		g.Attr("onclick", skipLinkJS),
		Class("sr-only focus:not-sr-only focus:fixed focus:left-3 focus:top-3 focus:z-[100] focus:inline-flex focus:min-h-[44px] focus:items-center focus:rounded-lg focus:bg-accent focus:px-4 focus:text-sm focus:font-semibold focus:text-on-accent focus:shadow-lg focus:outline-none focus:ring-2 focus:ring-focus"),
		g.Text("Skip to content"),
	)
}
