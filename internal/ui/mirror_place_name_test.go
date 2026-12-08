package ui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionname"
)

// placeSheetHeading is the text of the Rendered view's ⓘ sheet's heading
// (#mv-place-title) in page, "" when the page draws none.
func placeSheetHeading(t *testing.T, page string) string {
	t.Helper()
	m := regexp.MustCompile(`<p id="` + MirrorPlaceSheetID + `-title"[^>]*>([^<]*)</p>`).FindStringSubmatch(page)
	if m == nil {
		return ""
	}
	return m[1]
}

// TestTheHeaderInfoSheetIsHeadedByTheStableNameNotTheTmuxTitle: the Rendered
// view header's ⓘ (the one icon in the header that opens something about the
// session) shows the session's STABLE name — the one its header, <title> and
// sidebar row draw — at the top of its sheet, and the tmux address only under
// it. An operator report: tapping the icon showed only the session's tmux
// name, where it should show the readable stable name used elsewhere.
//
// The fixture's name, codename, tmux session, window and host are pairwise
// distinct, and distinct from "Where it runs" (the heading the sheet had), so a
// heading built from any of the technical fields — or hardcoded — cannot pass.
//
// REGRESSION TEST: red at origin/main (the sheet was headed "Where it runs"
// and spelled the session only as "tmux zqsess:4 @ hostkappa").
func TestTheHeaderInfoSheetIsHeadedByTheStableNameNotTheTmuxTitle(t *testing.T) {
	const (
		stable   = "Ledger reconcile sweep"
		codename = "quartzfern:4"
		tmuxSess = "zqsess"
		host     = "hostkappa"
		address  = "tmux zqsess:4 @ hostkappa"
	)
	v := MirrorViewView{Host: host, Session: tmuxSess, Window: "@4", Label: codename, PlaceAddress: address,
		SessionName: sessionname.Name{Text: stable, Source: sessionname.SourceAuto, Technical: address, Place: "on " + host}}
	page := renderString(t, MirrorViewPage(v))

	got := placeSheetHeading(t, page)
	if got == "" {
		t.Fatalf("CONTROL: the page draws no ⓘ sheet heading (#%s-title):\n%s", MirrorPlaceSheetID, page)
	}
	if got != stable {
		t.Errorf("the ⓘ sheet is headed %q; want the stable name %q", got, stable)
	}
	for _, raw := range []string{"quartzfern", tmuxSess, sessionPlaceHeadingUnnamed} {
		if strings.Contains(got, raw) {
			t.Errorf("the ⓘ sheet's heading %q still spells %q", got, raw)
		}
	}
	// The same name the header draws: one rule (mirrorViewName).
	if want := mirrorViewName(v); got != want {
		t.Errorf("the ⓘ sheet's heading %q is not the header's name %q", got, want)
	}
	// The technical detail is still there, UNDER the name, for Copy.
	if !strings.Contains(page, `data-info-code="">`+address+`</code>`) {
		t.Errorf("the ⓘ sheet lost the tmux address")
	}

	// A window with no human name is headed by the name its header shows (the
	// codename, plained: no tmux window index), never by the tmux address.
	v.SessionName = sessionname.Name{Text: "quartzfern", Source: sessionname.SourceFallback, Technical: address}
	if got := placeSheetHeading(t, renderString(t, MirrorViewPage(v))); got != "quartzfern" {
		t.Errorf("an unnamed window's ⓘ sheet is headed %q; want its header's name %q", got, "quartzfern")
	}
}

// TestAChiefChatSessionCardsInfoSheetIsHeadedByItsName: the chief chat's
// session card's ⓘ follows the same rule (sessionPlaceHeading). Red at
// origin/main ("Where it runs").
func TestAChiefChatSessionCardsInfoSheetIsHeadedByItsName(t *testing.T) {
	_, sheet := sessionCardHTML(SessionCard{Title: "**Invoice** export", Href: "/x", Address: "tmux vqz:2 @ hostmu", Computer: "hostmu"}, "sc-q", SessionCardInline)
	if !strings.Contains(sheet, `<p id="sc-q-title" class="flex-1 text-sm font-semibold text-fg">Invoice export</p>`) {
		t.Errorf("the card's ⓘ sheet is not headed by its plained name:\n%s", sheet)
	}
}

// TestAPlaceSheetWithNoNameIsHeadedWhereItRuns: a surface that has no name for
// the session keeps the generic heading (an invariant guard for the "" arm).
func TestAPlaceSheetWithNoNameIsHeadedWhereItRuns(t *testing.T) {
	if got := SessionPlaceSheet("p", "", mirror.Place{Host: "h"}, "tmux a:1 @ h").Heading; got != "Where it runs" {
		t.Errorf("heading %q; want %q", got, "Where it runs")
	}
}

// TestARenameInPlaceRenamesTheHeadersInfoSheet: a rename answered in place on
// the Rendered view (MirrorViewRenamed) swaps the ⓘ's trigger (its name) and
// its sheet's heading out of band with the NEW name, and carries the new name
// for the page's question cards' Cancel dialogs (Renamed.Name, set by
// renameScript). Without it the sheet named the session by its OLD name
// until a reload. Red at 786447690.
func TestARenameInPlaceRenamesTheHeadersInfoSheet(t *testing.T) {
	const renamed = "Vendor invoice triage"
	v := MirrorViewView{Host: "hostkappa", Session: "zqsess", Window: "@4", Label: "quartzfern:4", PlaceAddress: "tmux zqsess:4 @ hostkappa",
		SessionName: sessionname.Name{Text: renamed, Source: sessionname.SourceManual, Technical: "tmux zqsess:4 @ hostkappa", Place: "on hostkappa"}}
	rn := MirrorViewRenamed(v)
	body := renderString(t, rn.Body)
	for _, want := range []string{
		`<p id="` + MirrorPlaceSheetID + `-title" hx-swap-oob="outerHTML" class="flex-1 text-sm font-semibold text-fg">` + renamed + `</p>`,
		`id="` + MirrorPlaceSheetID + `-open"`,
		`aria-label="Where ` + renamed + ` runs"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the rename's answer lacks %s in:\n%s", want, body)
		}
	}
	if !regexp.MustCompile(`<button[^>]*id="` + MirrorPlaceSheetID + `-open"[^>]*hx-swap-oob="outerHTML"`).MatchString(body) {
		t.Errorf("the ⓘ trigger is not swapped out of band:\n%s", body)
	}
	if rn.Name != renamed {
		t.Errorf("Renamed.Name = %q; want %q (the Cancel dialogs' new name)", rn.Name, renamed)
	}
	// renameScript sets every Cancel dialog's name from the event's name.
	if js := renderString(t, renameScript()); !strings.Contains(js, `document.querySelectorAll('[`+askCancelNameAttr+`]')`) || !strings.Contains(js, "s.textContent = d.name") {
		t.Errorf("renameScript does not set the Cancel dialogs' name:\n%s", js)
	}
	// A view with no address (a team host's session) swaps no ⓘ.
	v.PlaceAddress = ""
	if body := renderString(t, MirrorViewRenamed(v).Body); strings.Contains(body, MirrorPlaceSheetID) {
		t.Errorf("a view with no ⓘ is sent one:\n%s", body)
	}
}
