package ui

import (
	"strconv"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/updatecheck"
)

// THE VERSION AT THE FOOT OF MORE (docs/upgrading.md). Every signed-in person
// sees which muster this server runs, in plain words ("muster 0.413.0"),
// linking to that release's notes; when the update check found a newer
// release, "Update available" with a link to what's new — and a dot on
// More's header, so it is noticed while More is shut (navMoreUpdateDot). Only
// an admin is offered the action ("Update with an agent", UpdatePagePath):
// the page and its start refuse anyone else (internal/api updates.go). A
// count of the viewer's computers on an older muster-mirror closes it.

// UpdatePagePath is the admin's update page (internal/api updates.go).
const UpdatePagePath = "/account/update"

// navVersionID is the foot's element id.
const navVersionID = "sidebar-version"

// OldMirrorsText is the count of computers on an older muster-mirror, in
// words ("1 computer runs an older muster-mirror").
func OldMirrorsText(n int) string {
	if n == 1 {
		return "1 computer runs an older muster-mirror"
	}
	return strconv.Itoa(n) + " computers run an older muster-mirror"
}

// navVersionFoot is More's last block: the version, a newer release, the
// admin's action, the older-mirror count. nil when f names no version.
func navVersionFoot(f Features) g.Node {
	if f.Version == "" {
		return nil
	}
	const link = "press inline-flex min-h-[44px] items-center rounded-lg px-3 text-sm transition hover:bg-s2"
	label := "muster " + f.Version
	var ver g.Node = Span(ID(navVersionID+"-label"), Class("inline-flex min-h-[44px] items-center px-3 text-sm text-muted"), g.Text(label))
	if notes := updatecheck.NotesURL(f.Version); notes != "" {
		ver = A(ID(navVersionID+"-label"), Href(notes), g.Attr("target", "_blank"), g.Attr("rel", "noopener"), hx("hx-boost", "false"),
			g.Attr("aria-label", label+": its release notes"), Class(link+" text-muted hover:text-fg"), g.Text(label))
	}
	var update g.Node
	if f.UpdateLatest != "" {
		update = Div(ID(navVersionID+"-update"), g.Attr("data-update-available", f.UpdateLatest), Class("flex flex-col"),
			P(Class("px-3 pt-1 text-sm font-semibold text-fg"), g.Text("Update available: "+f.UpdateLatest)),
			A(ID(navVersionID+"-whats-new"), Href(updatecheck.NotesURL(f.UpdateLatest)), g.Attr("target", "_blank"), g.Attr("rel", "noopener"),
				hx("hx-boost", "false"), Class(link+" text-accent underline"), g.Text("What's new")),
			g.If(f.UpdateAction, A(ID(navVersionID+"-action"), Href(UpdatePagePath), hx("hx-boost", "false"),
				Class(link+" font-semibold text-fg ring-1 ring-inset ring-accent/40"), g.Text("Update with an agent"))),
		)
	}
	var old g.Node
	if f.OldMirrors > 0 {
		old = P(ID(navVersionID+"-old-mirrors"), Class("px-3 pb-1 text-xs text-muted"), g.Text(OldMirrorsText(f.OldMirrors)))
	}
	return Div(ID(navVersionID), g.Attr("data-nav-version", f.Version), Class("flex flex-col gap-0.5 border-t border-line pt-1"), ver, update, old)
}

// navMoreUpdateDot is the dot on More's header while a newer release is
// out: seen with More shut. nil otherwise.
func navMoreUpdateDot(f Features) g.Node {
	if f.UpdateLatest == "" {
		return nil
	}
	return Span(g.Attr("data-nav-update-dot", ""), g.Attr("role", "img"), g.Attr("aria-label", "Update available"),
		Class("h-2 w-2 shrink-0 rounded-full bg-accent"))
}
