package ui

import (
	"regexp"
	"strings"
	"testing"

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
// it. Operator report: "when I click on the icon button, it's showing the raw
// TMUX title, which is not useful. It needs to show the pretty stable name".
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
	_, sheet := sessionCardHTML(SessionCard{Title: "**Invoice** export", Href: "/x", Address: "tmux vqz:2 @ hostmu", Computer: "hostmu"}, "sc-q")
	if !strings.Contains(sheet, `<p id="sc-q-title" class="flex-1 text-sm font-semibold text-fg">Invoice export</p>`) {
		t.Errorf("the card's ⓘ sheet is not headed by its plained name:\n%s", sheet)
	}
}

// TestAPlaceSheetWithNoNameIsHeadedWhereItRuns: a surface that has no name for
// the session keeps the generic heading (an invariant guard for the "" arm).
func TestAPlaceSheetWithNoNameIsHeadedWhereItRuns(t *testing.T) {
	if got := SessionPlaceSheet("p", "", "h", "tmux a:1 @ h").Heading; got != "Where it runs" {
		t.Errorf("heading %q; want %q", got, "Where it runs")
	}
}
