package ui

import (
	"strconv"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/updatecheck"
)

// THE VERSION AT THE FOOT OF MORE (docs/upgrading.md). Every signed-in person
// sees which muster this server runs, in plain words ("muster 0.413.0"),
// linking to that release's notes. When the update check found a newer
// release it says how far behind this one is ("7 versions behind",
// updateWords), with a link to what's new — and a dot on More's header, so it
// is noticed while More is shut (navMoreUpdateDot). From navFarBehind releases
// on, both take the warning tone and a warning icon, and say "Warning" to a
// screen reader; below that they stay calm. When a check found nothing newer,
// "Up to date"; with the check off or not answered yet, the version alone.
// Only an admin is offered the action ("Update with an agent",
// UpdatePagePath): the page and its start refuse anyone else (internal/api
// updates.go). A count of the viewer's computers on an older muster-mirror
// closes it.

// navFarBehind is how many releases behind is worth a warning.
const navFarBehind = 10

// updateWords is how far f's server is behind the newest release, in words,
// and whether that is far (navFarBehind). "Update available" when the two
// numbers do not say (updatecheck.Behind): never a guess.
func updateWords(f Features) (words string, far bool) {
	n, ok := updatecheck.Behind(f.Version, f.UpdateLatest)
	switch {
	case !ok:
		return "Update available", false
	case n == 1:
		return "1 version behind", false
	}
	return strconv.Itoa(n) + " versions behind", n >= navFarBehind
}

// navWarnIcon is the warning triangle, in the text's own colour; the words
// beside it (or its holder's label) say the warning.
const navWarnIcon = `<svg class="h-4 w-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3.5 2.5 20h19z"/><path d="M12 10v4.5M12 17.4v.1"/></svg>`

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
		words, far := updateWords(f)
		tone := "text-fg"
		if far {
			tone = "text-st-warning-fg"
		}
		update = Div(ID(navVersionID+"-update"), g.Attr("data-update-available", f.UpdateLatest), Class("flex flex-col"),
			P(ID(navVersionID+"-behind"), g.If(far, g.Attr("data-update-far", "")), Class("flex items-center gap-1.5 px-3 pt-1 text-sm font-semibold "+tone),
				g.If(far, g.Group{g.Raw(navWarnIcon), Span(Class("sr-only"), g.Text("Warning: "))}), g.Text(words)),
			A(ID(navVersionID+"-whats-new"), Href(updatecheck.NotesURL(f.UpdateLatest)), g.Attr("target", "_blank"), g.Attr("rel", "noopener"),
				hx("hx-boost", "false"), Class(link+" text-accent underline"), g.Text("What's new in "+f.UpdateLatest)),
			g.If(f.UpdateAction, A(ID(navVersionID+"-action"), Href(UpdatePagePath), hx("hx-boost", "false"),
				Class(link+" font-semibold text-fg ring-1 ring-inset ring-accent/40"), g.Text("Update with an agent"))),
		)
	}
	if f.UpdateLatest == "" && f.UpToDate {
		update = P(ID(navVersionID+"-current"), Class("px-3 pb-1 text-xs text-muted"), g.Text("Up to date"))
	}
	var old g.Node
	if f.OldMirrors > 0 {
		old = P(ID(navVersionID+"-old-mirrors"), Class("px-3 pb-1 text-xs text-muted"), g.Text(OldMirrorsText(f.OldMirrors)))
	}
	return Div(ID(navVersionID), g.Attr("data-nav-version", f.Version), Class("flex flex-col gap-0.5 border-t border-line pt-1"), ver, update, old)
}

// navMoreUpdateDot is the dot on More's header while a newer release is
// out — the warning icon when this server is far behind — labelled with the
// foot's own words: seen with More shut. nil otherwise.
func navMoreUpdateDot(f Features) g.Node {
	if f.UpdateLatest == "" {
		return nil
	}
	words, far := updateWords(f)
	if far {
		return Span(g.Attr("data-nav-update-dot", "far"), g.Attr("role", "img"), g.Attr("aria-label", "Warning: "+words),
			Class("shrink-0 text-st-warning-fg"), g.Raw(navWarnIcon))
	}
	return Span(g.Attr("data-nav-update-dot", ""), g.Attr("role", "img"), g.Attr("aria-label", words),
		Class("h-2 w-2 shrink-0 rounded-full bg-accent"))
}
