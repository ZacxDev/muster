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
	// Wide gives the column room on a desktop (NavDocumentWideClass): a page
	// of cards (the Asks page), not a form. A phone's column is the same.
	Wide bool
	// Full gives the column the FULL content width (NavDocumentFullClass),
	// the agent page's (contentWidth): a page of panels and grids of cards
	// (an officer's page). Wins over Wide. A phone's column is the same as
	// every other page's: the screen's width less its 16px gutters.
	Full bool
}

// NavDocumentColumnClass is the bare pages' column; NavDocumentWideClass a
// Wide page's — the same on a phone, two-thirds of a laptop's content area
// from md up (the design review: the Asks page was a 384px strip in 1440px).
//
// NavDocumentFullClass is a Full page's: the agent page's ladder
// (contentWidth), so the two read as one app, with the bare pages' bottom
// room. min-w-0 keeps a wide child (a code line, a grid) from widening the
// page past the screen: it scrolls inside its own box instead.
const (
	NavDocumentColumnClass = "mx-auto w-full max-w-sm px-4 pb-[calc(4rem+env(safe-area-inset-bottom))] pt-6"
	NavDocumentWideClass   = "mx-auto w-full max-w-sm md:max-w-2xl px-4 pb-[calc(4rem+env(safe-area-inset-bottom))] pt-4"
	NavDocumentFullClass   = "mx-auto w-full min-w-0 max-w-xl lg:max-w-5xl xl:max-w-6xl 2xl:max-w-[110rem] min-[2560px]:max-w-[150rem] px-4 pb-[calc(4rem+env(safe-area-inset-bottom))] pt-4"
)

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
					g.If(len(a.Crumbs) > 0, Div(Class("-mt-2 mb-2"), Breadcrumbs(a.Crumbs))),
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
// navigation, the shell's header, and the page's own content in the column the
// bare pages use (max-w-sm), so the content reads as it did before.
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
// shell's header, then the content in the bare pages' column.
func navColumnBody(v NavDocumentView) g.Node {
	return Body(
		Class("min-h-dvh bg-bg text-fg antialiased selection:bg-accent/30"),
		sidebarIn(v.Entry, v.Entry, false, v.Feat, false),
		Div(
			// The global switcher bar's room (switcher_global.go).
			roomed("lg:pl-72", v.Feat),
			// The shell's own header (hamburger + wordmark), without the push
			// affordances: their script is the shell's, not this page's.
			header(false, v.Feat.Brand),
			Main(
				g.Attr("data-nav-document", ""),
				Class(navColumnClass(v)),
				// After the class: its tests read <main data-nav-document class=…>.
				mainTarget(),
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

// navColumnClass is the column's class: Full, Wide or neither.
func navColumnClass(v NavDocumentView) string {
	switch {
	case v.Full:
		return NavDocumentFullClass
	case v.Wide:
		return NavDocumentWideClass
	}
	return NavDocumentColumnClass
}

// RenderNavDocument writes NavDocument.
func RenderNavDocument(w io.Writer, v NavDocumentView) error {
	return NavDocument(v).Render(w)
}
