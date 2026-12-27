package ui

import (
	"io"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/web"
)

// THE SIDEBAR AS A DOCUMENT OF ITS OWN, for a screen that cannot draw it.
//
// A page's own view (/pages/{id}/view, internal/pages Shell) is served with a
// strict policy: one nonce'd script, no stylesheet, no htmx. The sidebar needs
// all three, so the view does not draw it. Its header's menu button opens THIS
// document instead, in a frame of muster's own origin laid over the whole
// window (internal/pages shell_menu.go), loaded on the first tap: the sidebar
// every other screen draws (sidebarRoot, a slide-out at every width), over a
// transparent ground, with nothing else in it. One sidebar, and the view's
// policy is untouched.
//
//   - IT OPENS ITSELF. The document's own #sidebar-open is a hidden button
//     carrying navEarlyTapAttr, so initPage opens the sidebar as it does for a
//     tap made before it ran. The shell presses the same button to open it
//     again, and reads #sidebar-root's data-open to know that it closed:
//     every way the app has of closing it (the ✕, the backdrop, Escape, a
//     swipe) is one way here.
//   - 🔴 NO MESSAGE PASSES. The two documents share an origin, so the shell
//     reads this one directly, and neither listens for a window message for
//     it: there is nothing for the page's own sandboxed script to forge.
//   - EVERY LINK AND FORM GOES TO THE TOP WINDOW, by <base target="_top">; a
//     script that navigates (the palette) asks navTopJS for its window.
//   - No skip link (there is no content to skip to) and no telemetry (the
//     page under it already is the visit). It opens no event stream, and
//     registers no worker: an update offered in it would reload the frame.

// NavFramePath is the route of the sidebar's own document.
const NavFramePath = "/ui/nav/frame"

// navTopJS is the window a script of the sidebar's navigates: the top one from
// the sidebar's own document (NavFramePage sets it), this one everywhere else.
const navTopJS = "(window.musterNavTop || window)"

// NavFramePage is the document; entry is the nav entry marked as the page
// under it (NavPages).
func NavFramePage(feat Features, entry string) g.Node {
	return Doctype(
		HTML(Class("dark"), Lang("en"),
			Head(
				Meta(Charset("utf-8")),
				Meta(Name("viewport"), Content("width=device-width, initial-scale=1, viewport-fit=cover")),
				Meta(Name("color-scheme"), Content("dark light")),
				Base(Target("_top")),
				ThemeHead(),
				Meta(Name("robots"), Content("noindex")),
				docHead(feat.Brand),
				TitleEl(g.Text("Menu · muster")),
				Link(Rel("stylesheet"), Href(web.Asset("/static/app.css"))),
				StyleEl(g.Raw("html,body{background:transparent}")),
				Script(g.Raw("window.musterNavTop = window.top;")),
				Script(Src(web.Asset("/static/vendor/htmx.min.js")), Defer()),
			),
			Body(
				Class("text-fg antialiased selection:bg-accent/30"),
				H1(Class("sr-only"), g.Text("Menu")),
				sidebarRoot(entry, entry, false, feat, true, nil),
				Button(ID("sidebar-open"), Type("button"), g.Attr("hidden", ""), g.Attr("aria-label", "Open menu"),
					g.Attr("aria-controls", "sidebar"), g.Attr("aria-expanded", "false"), g.Attr(navEarlyTapAttr, "")),
				appScripts(feat),
			),
		),
	)
}

// RenderNavFrame writes NavFramePage.
func RenderNavFrame(w io.Writer, feat Features, entry string) error {
	return NavFramePage(feat, entry).Render(w)
}
