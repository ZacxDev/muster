package ui

import (
	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE GLOBAL SWITCHER BAR (operator ask: "the bottom bar that contains the
// recent agents and the button to open the switcher palette search. I want
// that to show on every page, not just inside of agent rendered views … it
// should be like a global thing").
//
// Operator decision: EVERY SIDEBAR PAGE that is not a session page — the
// shell's tabs (Tasks, Connectors), Asks, Officers, Pages, Account, Features,
// Admin, a task's page, an app tab, every server-authored nav page — draws the
// session switcher's bar (switcherBar, the same bar, the same script) PINNED TO
// THE BOTTOM OF THE WINDOW, and pads its content so nothing is hidden behind
// it. A session page (an agent's chat page, a mirrored window's Rendered view,
// a Terminal view) keeps its own bar above the composer and draws no global
// one: its documents take internal/api's shellFeatures, whose Switcher is nil.
//
// 🔴 EACH NON-SESSION NAV DOCUMENT DRAWS IT ONCE, AT THE END OF ITS BODY
// (globalSwitcherBar, from Features.Switcher), after its content — so in focus
// order the bar comes after the page, not before its header, as it would from
// the sidebar's root early in <body> — and its content box reserves the room
// (roomed). The two go together: a document that draws the bar without the
// room would hide its last line behind it. TestEveryGlobalBarPageReservesItsRoom
// pins both on every such document, and
// TestEveryNavDocumentIsAGlobalBarPageOrASessionPage makes a new nav document
// choose. A session page calls neither.
//
// The bar has no page session here (SwitcherCurrent's zero value), so it
// draws no ⋯ and no pin; every view's entries are links.
//
// 🔴 IT STEPS ASIDE FOR THE KEYBOARD AND ON A VERY SHORT SCREEN, as a
// Terminal view's does (switcherRoomMark): <html data-keyboard> and the
// short-screen query hide it and give its room back (web/css/input.css, the
// "fixed" room). Fixed to the viewport, its hiding moves nothing but that
// room.
//
// 🔴 NOT ON A PAGE WITH NO SIGNED-IN VIEWER: the sign-in pages are
// writeAuthDocument's (no sidebar), the public share page (/s/{token}) is the
// pages shell (no sidebar), and internal/api's navFeatures draws no bar for a
// request with no principal.

// GlobalSwitcherID is the global bar's fixed container.
const GlobalSwitcherID = "global-switcher"

// globalSwitcherRoomMark is the room's mark: the element whose bottom padding
// is the global bar's room (input.css collapses it with the bar).
const globalSwitcherRoomMark = "fixed"

// globalSwitcherBar is the bar pinned to the window's foot, or nothing when
// feat carries none (Features.Switcher). overlay: the page's sidebar is an overlay at every width (an app
// tab), so the bar spans the window; otherwise from lg up it starts at the
// rail's edge (lg:left-72), beside it, never under it.
//
// The container has no height of its own: the bar (absolute, bottom-0) rises
// from the window's bottom edge by its own fixed height, so the container
// takes no taps beside it. z-20, the sticky header's: under the FABs (z-30),
// the sidebar's backdrop and panel (z-30, z-40) and the sheets.
func globalSwitcherBar(feat Features, overlay bool) g.Node {
	s := feat.Switcher
	if s == nil {
		return nil
	}
	return Div(
		ID(GlobalSwitcherID),
		Class("fixed inset-x-0 bottom-0 z-20"+classIf(!overlay, " lg:left-72")),
		switcherBar(s, true),
	)
}

// globalSwitcherRoom is the room a page's content box reserves for the global
// bar — its class suffix and its mark — or nothing when the page draws none.
// The bar is pinned (switcherRoom(true)): its row and border, and the
// safe-area inset.
func globalSwitcherRoom(feat Features) (class string, mark g.Node) {
	if feat.Switcher == nil {
		return "", nil
	}
	return " " + switcherRoom(true), g.Attr(switcherRoomAttr, globalSwitcherRoomMark)
}

// roomed is Class(base) with the global bar's room added when feat draws it.
func roomed(base string, feat Features) g.Node {
	cls, mark := globalSwitcherRoom(feat)
	return g.Group{Class(base + cls), mark}
}

// The shell's FABs stand on the global bar when it is drawn, not behind it:
// lifted by its 2.8125rem (1.5rem + 2.8125rem = 4.3125rem); the replies panel,
// anchored above the 💬, by the same.
const (
	fabBottomClass       = "bottom-[calc(1.5rem+env(safe-area-inset-bottom))]"
	fabBottomLiftedClass = "bottom-[calc(4.3125rem+env(safe-area-inset-bottom))]"
	notifPanelBottom     = "bottom-[calc(6rem+env(safe-area-inset-bottom))]"
	notifPanelLifted     = "bottom-[calc(8.8125rem+env(safe-area-inset-bottom))]"
)

// fabBottom is a shell FAB's bottom: lifted when the global bar is drawn.
func fabBottom(feat Features) string {
	if feat.Switcher != nil {
		return fabBottomLiftedClass
	}
	return fabBottomClass
}
