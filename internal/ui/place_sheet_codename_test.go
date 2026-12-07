package ui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionname"
)

// A SESSION'S PLACE SHEET LEADS WITH ITS CODENAME (sessionPlaceCodename): an
// operator report — the ⓘ showed only the raw tmux target ("tmux zqsess:4 @
// hostkappa"), so its owner could not tell which session a push titled
// "quartzfern:4@hostkappa · …" was. The fixture's name, label, tmux session
// and host are pairwise distinct, so a sheet built from the wrong field
// cannot read right.

// placeSheetIn is the ⓘ sheet with element id id in html: from its opening
// <div> to the end of its last code row. Fails when html has none.
func placeSheetIn(t *testing.T, html, id string) string {
	t.Helper()
	i := strings.Index(html, `<div id="`+id+`" popover="auto"`)
	if i < 0 {
		t.Fatalf("no ⓘ sheet #%s in:\n%s", id, html)
	}
	rest := html[i:]
	const end = `>Copy</button></div></div></div>`
	j := strings.Index(rest, end)
	if j < 0 {
		t.Fatalf("the ⓘ sheet #%s has no code row:\n%s", id, rest)
	}
	return rest[:j+len(end)]
}

// sheetWords is what a sheet SAYS, in order: each run of text between tags,
// " | " between runs — the whole of it, so a reworded or re-ordered sheet
// fails rather than slipping past a Contains.
func sheetWords(sheet string) string {
	var out []string
	for _, p := range regexp.MustCompile(`<[^>]*>`).Split(sheet, -1) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " | ")
}

// placeView is the Rendered view of the fixture window at place at.
func placeView(at mirror.Place) MirrorViewView {
	return MirrorViewView{Host: "hostkappa", Session: "zqsess", Window: "@4", Label: at.Code, PlaceAddress: "tmux zqsess:4 @ hostkappa", PlaceAt: at,
		SessionName: sessionname.Name{Text: "Ledger reconcile sweep", Source: sessionname.SourceAuto, Technical: "tmux zqsess:4 @ hostkappa", Place: "on hostkappa"}}
}

// TestTheRenderedViewsPlaceSheetLeadsWithTheCodename: a LABELLED window's ⓘ
// says, in this order, its name, its codename exactly as a push spells it
// ("quartzfern:4@hostkappa", with its own Copy) and then — the smaller line
// for a terminal — its tmux address, as before.
//
// REGRESSION TEST: red against origin/main's behaviour (the sheet said only the name and
// "tmux zqsess:4 @ hostkappa").
func TestTheRenderedViewsPlaceSheetLeadsWithTheCodename(t *testing.T) {
	labelled := mirror.Place{Code: "quartzfern:4", Host: "hostkappa", Addr: "zqsess:4"}
	sheet := placeSheetIn(t, renderString(t, MirrorViewPage(placeView(labelled))), MirrorPlaceSheetID)
	const want = "Ledger reconcile sweep | Its codename, as notifications show it: | quartzfern:4@hostkappa | Copy | " +
		"This session runs in a tmux window on hostkappa. To open it in a terminal on that computer, use this address: | tmux zqsess:4 @ hostkappa | Copy"
	if got := sheetWords(sheet); got != want {
		t.Errorf("the ⓘ sheet says\n  %q\nwant\n  %q", got, want)
	}
	for _, el := range []string{
		// The codename is the sheet's largest text, in its own row.
		`<code class="min-w-0 flex-1 [overflow-wrap:anywhere] font-mono text-base font-semibold text-fg" data-info-codename="">quartzfern:4@hostkappa</code>`,
		// Its own Copy, named for a screen reader, copying [data-info-codename]
		// (cgCopy) — never data-info-copy, the address row's Copy.
		`<button type="button" data-info-copy-codename="" aria-label="Copy codename" onclick="window.cgCopy &amp;&amp; window.cgCopy(this)"`,
		// The address row is unchanged: it is still THE data-info-code.
		`data-info-code="">tmux zqsess:4 @ hostkappa</code>`,
	} {
		if !strings.Contains(sheet, el) {
			t.Errorf("the ⓘ sheet lacks %s:\n%s", el, sheet)
		}
	}
	if n := strings.Count(sheet, "data-info-code="); n != 1 {
		t.Errorf("%d data-info-code rows, want 1 (cgCopy copies the first)", n)
	}
	if n := strings.Count(sheet, "data-info-copy="); n != 1 {
		t.Errorf("%d data-info-copy buttons, want 1 (the address row's)", n)
	}
}

// TestAnUnlabelledWindowsPlaceSheetDoesNotSayItsAddressTwice: a window its
// host gives no label is called by its tmux address — its codename IS
// "zqsess:4@hostkappa" — so the sheet draws no codename row beside the address
// (a push's codename-first title likewise says it once: codenamePlace), and
// says notifications call it by that address.
//
// REGRESSION TEST: red against origin/main's behaviour (no lead about notifications). The
// one-occurrence count is an invariant guard (origin/main said it once too).
func TestAnUnlabelledWindowsPlaceSheetDoesNotSayItsAddressTwice(t *testing.T) {
	unlabelled := mirror.Place{Code: "zqsess:4", Host: "hostkappa", Addr: "zqsess:4"}
	sheet := placeSheetIn(t, renderString(t, MirrorViewPage(placeView(unlabelled))), MirrorPlaceSheetID)
	const want = "Ledger reconcile sweep | Notifications call it by its tmux address. This session runs in a tmux window on hostkappa. " +
		"To open it in a terminal on that computer, use this address: | tmux zqsess:4 @ hostkappa | Copy"
	if got := sheetWords(sheet); got != want {
		t.Errorf("the ⓘ sheet says\n  %q\nwant\n  %q", got, want)
	}
	if n := strings.Count(sheet, "zqsess:4"); n != 1 {
		t.Errorf("the sheet spells the address %d times, want once:\n%s", n, sheet)
	}
	if strings.Contains(sheet, "data-info-codename") || strings.Contains(sheet, "data-info-copy-codename") {
		t.Errorf("an unlabelled window's sheet draws a codename row:\n%s", sheet)
	}
}

// TestAnOfflineHostsPlaceSheetMarksItsFirstRow: a window whose host has
// dropped (the hub still lists it) carries mirror.HostOfflineMark — as a
// push's codenamePlace does — beside the sheet's FIRST row (the codename's;
// an unlabelled window's address row), outside the <code>, so Copy never
// copies it.
//
// REGRESSION TEST: red against origin/main's behaviour (no mark).
func TestAnOfflineHostsPlaceSheetMarksItsFirstRow(t *testing.T) {
	for _, c := range []struct {
		at   mirror.Place
		want string
	}{
		{mirror.Place{Code: "quartzfern:4", Host: "hostkappa", Addr: "zqsess:4", Offline: true},
			"Ledger reconcile sweep | Its codename, as notifications show it: | quartzfern:4@hostkappa | (host offline) | Copy | " +
				"This session runs in a tmux window on hostkappa. To open it in a terminal on that computer, use this address: | tmux zqsess:4 @ hostkappa | Copy"},
		{mirror.Place{Code: "zqsess:4", Host: "hostkappa", Addr: "zqsess:4", Offline: true},
			"Ledger reconcile sweep | Notifications call it by its tmux address. This session runs in a tmux window on hostkappa. " +
				"To open it in a terminal on that computer, use this address: | tmux zqsess:4 @ hostkappa | (host offline) | Copy"},
	} {
		sheet := placeSheetIn(t, renderString(t, MirrorViewPage(placeView(c.at))), MirrorPlaceSheetID)
		if got := sheetWords(sheet); got != c.want {
			t.Errorf("%s: the ⓘ sheet says\n  %q\nwant\n  %q", c.at.Code, got, c.want)
		}
		if strings.Contains(sheet, "offline)</code>") {
			t.Errorf("%s: the mark is inside a <code> (Copy would copy it):\n%s", c.at.Code, sheet)
		}
	}
}

// TestATeamSessionsViewDrawsNoPlaceSheet: a team host's session has no
// address and no place (internal/api placeUnlessTeam withholds both, as no
// name is shown there), so its view draws no ⓘ and no codename. An invariant
// guard: origin/main drew no ⓘ there either.
func TestATeamSessionsViewDrawsNoPlaceSheet(t *testing.T) {
	v := placeView(mirror.Place{})
	v.PlaceAddress, v.SessionName, v.Label = "", sessionname.Name{}, "quartzfern:4"
	page := renderString(t, MirrorViewPage(v))
	if !strings.Contains(page, ">quartzfern<") {
		t.Fatalf("CONTROL: the team view does not draw its header's name:\n%s", page)
	}
	for _, no := range []string{`id="` + MirrorPlaceSheetID + `"`, `data-info-codename=""`, "@hostkappa"} {
		if strings.Contains(page, no) {
			t.Errorf("a team session's view draws %s", no)
		}
	}
}

// TestAChiefChatSessionCardsSheetLeadsWithTheCodename: the chief chat's
// session card's ⓘ (sessionCardInfo) follows the same rule; an agent's card
// (no tmux window: Place's zero value) is as it was.
//
// REGRESSION TEST: red against origin/main's behaviour (SessionCard had no Place; the sheet
// said only the name and the address).
func TestAChiefChatSessionCardsSheetLeadsWithTheCodename(t *testing.T) {
	win := SessionCard{Title: "Invoice export", Href: "/x", Address: "tmux vqz:2 @ hostmu", Computer: "hostmu",
		Place: mirror.Place{Code: "wrenbolt:2", Host: "hostmu", Addr: "vqz:2"}}
	_, sheet := sessionCardHTML(win, "sc-q", SessionCardInline)
	const want = "Invoice export | Its codename, as notifications show it: | wrenbolt:2@hostmu | Copy | " +
		"Its address, for a terminal on its computer: | tmux vqz:2 @ hostmu | Copy"
	if got := sheetWords(sheet); got != want {
		t.Errorf("the card's ⓘ says\n  %q\nwant\n  %q", got, want)
	}
	agent := SessionCard{Title: "fix-login", Href: "/agents/fix-login", Address: "fix-login"}
	_, sheet = sessionCardHTML(agent, "sc-a", SessionCardInline)
	if got, want := sheetWords(sheet), "fix-login | Its address, for a terminal on its computer: | fix-login | Copy"; got != want {
		t.Errorf("an agent card's ⓘ says\n  %q\nwant\n  %q", got, want)
	}
}

// TestCopyCopiesTheCodenameFromItsOwnButton: cgCopy copies a sheet's
// [data-info-codename] for its codename's Copy (data-info-copy-codename) and
// [data-info-code] for every other — the codename is never drawn a second
// time in an attribute. e2e session-place-name reads the clipboard after each.
func TestCopyCopiesTheCodenameFromItsOwnButton(t *testing.T) {
	js := renderString(t, MirrorViewPage(placeView(mirror.Place{Code: "quartzfern:4", Host: "hostkappa", Addr: "zqsess:4"})))
	if !strings.Contains(js, `sheet.querySelector(btn.hasAttribute('data-info-copy-codename') ? '[data-info-codename]' : '[data-info-code]')`) {
		t.Errorf("cgCopy does not pick the codename for its own Copy")
	}
	if strings.Contains(js, `data-copy-text="quartzfern`) {
		t.Errorf("the codename is drawn a second time in an attribute")
	}
}
