package ui

import (
	"io"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/web"
)

// THE SIDE NAV ON EVERY SIGNED-IN PAGE.
//
// The slide-out navigation (sidebar) is drawn by ONE function, and every
// document a signed-in person reads carries it: the shell, the detail pages,
// the mirrored views, the terminal — and the server-authored pages internal/api
// writes as strings (Attention, Account, API tokens, Credentials, Passkeys,
// Plugins, Browser flows, the admin pages, a notice shown to someone signed
// in), which reach it through NavDocument below rather than through a second
// copy of the sidebar.
//
// What stays BARE is enumerated, each with its reason, by the two ledgers that
// pin this: TestEveryDocumentIsNavOrNamedBare (this package) and
// TestEveryAPIDocumentIsNavOrNamedBare (internal/api). A document added to
// either side without a decision fails there.
//
// 🔴 A VIEW IN THE VIEW-SWAP FRAME DRAWS ITS NAV TOO. view_swap.go lays the
// frame over the WHOLE page (position:fixed, inset 0, the top z-index), so the
// page underneath — and its nav — cannot be reached while the other view is on
// screen; the frame's own nav is the only one there is. A link in it leaves
// the window: the frame's viewFrameScript hands every link that leaves the
// view (a boosted one included) to the TOP window. The two documents run their
// own appScript. INPUT is not doubled — keys, clicks and touches reach only
// the document on screen (the frame while it is shown, the page under it
// otherwise). What DOES cross documents is same-origin storage and time: a
// `storage` event fires in the other document (the theme listens for it on
// purpose, so the page under the frame follows a theme set in it), and each
// document runs its own timers — the badge's minute refresh runs in both while
// a frame is open, one extra small request a minute, accepted.
//
// 🔴 THE NAV OPENS NO STREAM. The Attention badge refreshes on load and once a
// minute (attentionBadgeTrigger); it also listens for the queue's SSE event,
// which it hears only on a document that already holds an /events stream for
// its own reasons (the shell, a task). A document that had no stream before
// the nav does not get one from it — TestTheNavAddsNoStream.

// The nav entries that are not tabs: each names a sidebar link a document can
// mark as the one it belongs to (sidebar's activeTab / currentTab).
const (
	NavAttention = "attention"
	// NavPages is the shareable pages' screens (/pages…).
	NavPages = "pages"
	// NavOfficers is the Officers pages (/officers…).
	NavOfficers = "officers"
	NavAccount   = "account"
	NavAdmin     = "admin"
	// NavFeatures is More's link to the Features page.
	NavFeatures = "features"
	// NavFleetReport is the Work report page (/fleet-report).
	NavFleetReport = "fleet-report"
)

// NavChrome is what a page outside the shell needs to draw the navigation:
// which optional entries exist.
type NavChrome struct {
	Feat Features
}

// The four pieces a full-height view (the mirrored Rendered view, the
// terminal) places itself — its layout is its own, so it cannot be wrapped.
// Split by WHERE each goes: htmx in the head (the badge's refresh), the
// sidebar (first in <body>), the hamburger (in the page's own header), and the
// open/close script (last in <body>).

func overlayNavHead() g.Node {
	return Script(Src(web.Asset("/static/vendor/htmx.min.js")), Defer())
}

func overlayNav(n NavChrome, entry string) g.Node {
	return sidebarIn(entry, entry, false, n.Feat, true)
}

// overlayNavButton is the hamburger of a full-height view; s is the view's
// session switcher (the badge's first count), nil for none; poll: the view has
// nothing else that refreshes the badge (navWaitingSlot).
func overlayNavButton(s *Switcher, poll bool) g.Node { return overlayOpenButton(s, poll) }

func overlayNavScript(n NavChrome) g.Node { return appScripts(n.Feat) }

// NavDocumentView is a server-authored page drawn inside the navigation.
type NavDocumentView struct {
	// Title is the page's name; the document's <title> is "<Title> · muster".
	Title string
	// Entry is the nav entry the page belongs to (a tab key, NavAttention,
	// NavAccount, NavAdmin), or "" for a page with none (Plugins, Browser
	// flows, a notice): no link is then highlighted or marked current.
	Entry string
	Feat  Features
	// Main is the page's content: TRUSTED markup, built by its caller with
	// every value escaped there. It is placed as it is.
	Main string
	// Secret: the page shows a one-time secret (a minted token, a reset or
	// invite link) or takes one (an OAuth token or API key typed in, a passkey
	// ceremony). It loads no telemetry script — these pages never did, and a
	// RUM script on the page a secret is rendered or typed in is a reader of it
	// nobody needs. Every other page keeps the shell's (faroHead).
	Secret bool
	// App, when set, lays the page out as a phone app screen (NavApp) instead
	// of the column under the shell's header.
	App *NavApp
	// Narrow keeps the column at a phone's width on every screen
	// (NavDocumentNarrowClass): ONLY for a page that is one small form or one
	// message by design (approving a sign-in, adding a machine by its code, a
	// notice). Every other page gets the default, wide column. The pages that
	// pass it are an enumerated ledger (internal/api's
	// TestTheKeptNarrowPagesAreEnumerated): one cannot join or leave it
	// unnoticed.
	Narrow bool
	// Full drops the column's cap (NavDocumentFullClass): the content takes
	// the whole width beside the side nav, on every screen. ONLY for a page
	// whose cards or rows flow into more columns as it widens (the Asks page:
	// its feed is an auto-fill grid, ui.AsksFeedGridClass; the Pages list: its
	// rows are one to four columns, ui.PagesRowsClass), never for a page of
	// sentences. Its ledger is internal/api's TestTheFullWidthPagesAreEnumerated.
	Full bool
	// AgentColumn lays the page out in THE AGENT PAGE'S COLUMN
	// (NavDocumentAgentClass, built from chatColumnWidth, the very function
	// AgentDetailPage's column is): the window's width below lg, the shared
	// ladder from lg up. For a page that stands beside an agent's page and
	// must not be narrower than it (an officer's page). Its ledger is
	// internal/api's TestTheAgentColumnPagesAreEnumerated.
	AgentColumn bool
	// Crumbs are the page's breadcrumbs (Breadcrumbs), drawn by the layout at
	// the top of the column, above the page's own content; none for none.
	Crumbs []Breadcrumb
}

// 🔴 EVERY NAV PAGE IS WIDE BY DEFAULT (operator decision: widen by default).
// NavDocumentColumnClass is the column of every server-authored page: the
// agent page's ladder, built from the SAME function (contentMaxW), so the two
// cannot drift — about 576px on a phone or tablet, 1024px on a laptop, 1760px
// on a big desktop, 2400px on an ultrawide. A page added later gets it with
// nothing to opt into. What keeps a wide column readable is in the page, not
// the column: its cards flow into columns (NavCardGridClass), and sentences
// and form fields are capped at their own element (proseWidth, the cards'
// width). min-w-0 keeps a wide child (a code line, a table) from widening the
// page past the screen: it scrolls inside its own box instead.
//
// NavDocumentNarrowClass is a kept-narrow page's (NavDocumentView.Narrow): the
// 384px column every page had before.
var NavDocumentColumnClass = contentMaxW() + " min-w-0 px-4 pb-[calc(4rem+env(safe-area-inset-bottom))] pt-4"

const NavDocumentNarrowClass = "mx-auto w-full max-w-sm px-4 pb-[calc(4rem+env(safe-area-inset-bottom))] pt-6"

// NavDocumentFullClass is a full-width page's column (NavDocumentView.Full):
// the default column's gutter and padding without its width ladder
// (contentMaxW), so the page fills the window beside the side nav. On a phone
// it is the same box as the default column there (the window's width).
const NavDocumentFullClass = "w-full min-w-0 px-4 pb-[calc(4rem+env(safe-area-inset-bottom))] pt-4"

// NavDocumentAgentClass is an agent-column page's column
// (NavDocumentView.AgentColumn): chatColumnWidth() — THE AGENT PAGE'S OWN
// box and gutter, not a copy of its classes — with the nav column's padding.
// Below lg it is the window's width (no max-w-xl base step), where the
// default column stops at 576px.
var NavDocumentAgentClass = chatColumnWidth() + " min-w-0 pb-[calc(4rem+env(safe-area-inset-bottom))] pt-4"

// NavCrumbsClass is the row the layout draws a page's breadcrumbs in, above
// its content.
const NavCrumbsClass = "-mt-2 mb-2 min-w-0"

// NavCardGridClass lays a page's cards out in columns as its column widens:
// one on a phone or tablet, two on a laptop, three on a big desktop, four on
// an ultrawide — the ladder's own steps (contentMaxW), so a card is never
// narrower than about 340px nor wider than about 600px. items-start: a short
// card keeps its height beside a tall one. A child that must span the whole
// row (a page heading, a notice, a filter) carries NavSpanAllClass.
//
// [&>*]:min-w-0: a grid item's default minimum is its content's, so a long
// unbreakable child (a select of email addresses) would widen its card past
// a phone's screen; with it the card holds to its column.
const NavCardGridClass = "grid min-w-0 items-start gap-4 lg:grid-cols-2 2xl:grid-cols-3 min-[2560px]:grid-cols-4 [&>*]:min-w-0"

// NavSpanAllClass makes a NavCardGridClass child take the whole row.
const NavSpanAllClass = "col-span-full"

// NavApp is a NavDocument laid out as a PHONE APP SCREEN — the page a
// notification opens (the ask page, internal/api attention_ask_page.go): a top
// bar with the menu, a back arrow and the screen's name, and the content
// scrolling under it, inside the safe-area insets. The column is one
// dynamic-viewport-high flex column (h-dvh), so nothing is laid over the
// content and nothing can scroll the page sideways. On a desktop the side nav
// is beside it, as on every page.
type NavApp struct {
	// Back is the back arrow's link, BackLabel its accessible name.
	Back, BackLabel string
	// Heading is the screen's name, in the top bar.
	Heading string
	// Crumbs are the screen's breadcrumbs (Breadcrumbs), drawn at the top of
	// its content (none for none).
	Crumbs []Breadcrumb
}

// appViewport is an app screen's viewport: the keyboard resizes the CONTENT
// (so the h-dvh column, and the answer box scrolled into view in it, sit above
// the keyboard), where every other page lets it overlay.
const appViewport = "width=device-width, initial-scale=1, viewport-fit=cover, interactive-widget=resizes-content"

// navAppBody is NavDocument's body for an app screen (NavApp).
func navAppBody(v NavDocumentView) g.Node {
	a := v.App
	return Body(
		Class("bg-bg text-fg antialiased selection:bg-accent/30"),
		sidebarIn(v.Entry, v.Entry, false, v.Feat, false),
		Div(
			g.Attr("data-app-screen", ""),
			// The global switcher bar's room (switcher_global.go): the column's
			// own padding, so the scrolling content ends above the bar.
			roomed("flex h-dvh flex-col lg:pl-72", v.Feat),
			Header(
				Class("shrink-0 border-b border-line bg-bg pt-[env(safe-area-inset-top)]"),
				Div(
					Class("mx-auto flex w-full max-w-2xl items-center gap-1 px-2 py-1"),
					// 🔴 THE MENU FIRST, at the left, as every other header draws
					// it (header(), the task and agent pages): it was after the
					// title, at the right, on this screen alone.
					sidebarOpenButton(),
					A(Href(a.Back), g.Attr("aria-label", a.BackLabel), ID("app-back"),
						Class("press inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-full text-fg transition hover:bg-s2"),
						g.Raw(`<svg class="h-6 w-6" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M15 18l-6-6 6-6"/></svg>`)),
					H1(Class("min-w-0 flex-1 truncate text-base font-semibold text-fg"), g.Text(a.Heading)),
				),
			),
			// The skip link's target (#app-main keeps its id: app_page.go's script).
			mainTargetBefore(),
			Main(
				g.Attr("data-nav-document", ""),
				ID("app-main"),
				Class("min-h-0 flex-1 overflow-y-auto overflow-x-hidden overscroll-contain"),
				Div(Class("mx-auto w-full max-w-2xl px-4 pt-4 pb-[calc(1.25rem+env(safe-area-inset-bottom))]"),
					g.If(len(a.Crumbs) > 0, Div(Class(NavCrumbsClass), Breadcrumbs(a.Crumbs))),
					g.Raw(v.Main)),
			),
		),
		// The global session switcher bar (switcher_global.go).
		globalSwitcherBar(v.Feat, false),
		appScripts(v.Feat),
		pwaChrome(),
	)
}

// NavDocument is the document every server-authored signed-in page is: the
// navigation, the shell's header, and the page's own content in the wide
// column (NavDocumentColumnClass), or a kept-narrow page's (Narrow).
//
// 🔴 <body> CARRIES NO hx-boost, unlike the shell's. These pages are made of
// plain forms — sign out, mint a token, revoke a device — whose POST answers
// with a redirect or a whole document; boosted, each would become an AJAX body
// swap of a page that was never written for one. The sidebar's links are
// therefore ordinary navigations here, as their own hx-boost="false" links
// already were.
func NavDocument(v NavDocumentView) g.Node {
	viewport := "width=device-width, initial-scale=1, viewport-fit=cover"
	if v.App != nil {
		viewport = appViewport
	}
	body := func() g.Node {
		if v.App != nil {
			return navAppBody(v)
		}
		return navColumnBody(v)
	}
	return Doctype(
		HTML(Class("dark"), Lang("en"),
			Head(
				Meta(Charset("utf-8")),
				Meta(Name("viewport"), Content(viewport)),
				Meta(Name("color-scheme"), Content("dark light")),
				ThemeHead(),
				Meta(Name("robots"), Content("noindex")),
				docHead(v.Feat.Brand),
				TitleEl(g.Text(v.Title+" · muster")),
				Link(Rel("stylesheet"), Href(web.Asset("/static/app.css"))),
				Script(Src(web.Asset("/static/vendor/htmx.min.js")), Defer()),
				g.If(!v.Secret, faroHead()),
			),
			body(),
		),
	)
}

// navColumnBody is NavDocument's body for every page but an app screen: the
// shell's header, then the content in the page's column (navColumnClass).
func navColumnBody(v NavDocumentView) g.Node {
	return Body(
		Class("min-h-dvh bg-bg text-fg antialiased selection:bg-accent/30"),
		sidebarIn(v.Entry, v.Entry, false, v.Feat, false),
		Div(
			// The global switcher bar's room (switcher_global.go).
			roomed("lg:pl-72", v.Feat),
			// The shell's own header (hamburger + wordmark), without the push
			// affordances: their script is the shell's, not this page's.
			header(false, v.Feat.Brand, navHeaderWidth(v)),
			// The skip link's target (skip_link.go).
			mainTargetBefore(),
			Main(
				g.Attr("data-nav-document", ""),
				Class(navColumnClass(v)),
				g.If(len(v.Crumbs) > 0, Div(Class(NavCrumbsClass), Breadcrumbs(v.Crumbs))),
				g.Raw(v.Main),
			),
		),
		// The global session switcher bar (switcher_global.go).
		globalSwitcherBar(v.Feat, false),
		// Sidebar open/close (and the router, which off the shell only
		// navigates).
		appScripts(v.Feat),
		// The worker, update toast and app badge — on every document.
		pwaChrome(),
	)
}

// navColumnClass is the column's class: the wide default, a kept-narrow
// page's, or a full-width page's.
func navColumnClass(v NavDocumentView) string {
	switch {
	case v.Narrow:
		return NavDocumentNarrowClass
	case v.Full:
		return NavDocumentFullClass
	case v.AgentColumn:
		return NavDocumentAgentClass
	}
	return NavDocumentColumnClass
}

// navHeaderFullClass is the header row's box on a full-width page: its
// column's (NavDocumentFullClass), without the padding above and below.
const navHeaderFullClass = "w-full min-w-0 px-4"

// navHeaderWidth is the header row's box: the page's own column's on a
// full-width page, and the shell's on every other.
func navHeaderWidth(v NavDocumentView) string {
	if v.Full && !v.Narrow {
		return navHeaderFullClass
	}
	return contentWidth()
}

// RenderNavDocument writes NavDocument.
func RenderNavDocument(w io.Writer, v NavDocumentView) error {
	return NavDocument(v).Render(w)
}
