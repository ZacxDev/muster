package api

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// A SESSION'S PLACE SHEET LEADS WITH ITS CODENAME, SPELLED BY THE PUSH'S RULE
// (mirror.Place.Codename; ui sessionPlaceCodename): the ⓘ beside a session —
// an Asks card's, the Rendered view header's, a chief chat card's — names the
// window exactly as the push that sent its owner there did, so they can tell
// which session it is.

var (
	// sheetCodenameRe is a place sheet's codename row's text.
	sheetCodenameRe = regexp.MustCompile(`data-info-codename="">([^<]*)</code>`)
	// sheetAddressRe is a place sheet's address row's text (a tmux target: a page may
	// hold other ⓘs, with codes of their own).
	sheetAddressRe = regexp.MustCompile(`data-info-code="">(tmux [^<]*)</code>`)
	// sheetMarkRe is a place sheet's host-offline mark.
	sheetMarkRe = regexp.MustCompile(`data-info-mark="" class="[^"]*">([^<]*)</span>`)
)

// sheetPart is re's first group in sheet, "" for none.
func sheetPart(re *regexp.Regexp, sheet string) string {
	if m := re.FindStringSubmatch(sheet); m != nil {
		return m[1]
	}
	return ""
}

// placeSheetHosts are three waiting windows: a LABELLED one (mango:1 on
// atlas, tmux scratch13:1), an UNLABELLED one (main:2 on atlas) and a labelled
// one whose host has dropped (fern:3 on laptop, tmux work:3). Every label,
// tmux session and host is distinct from every other.
func placeSheetHosts() []mirror.HostView {
	wait := func(session, id, label string, idx int) mirror.Window {
		return mirror.Window{Session: session, ID: id, Index: idx, Claude: true, Label: label, Status: mirror.StatusWaiting, StatusSince: 1}
	}
	return []mirror.HostView{
		{Host: "atlas", Online: true, StatusReport: true, Sessions: []string{"scratch13", "main"},
			Windows: []mirror.Window{wait("scratch13", "@1", "mango:1", 1), wait("main", "@2", "", 2)}},
		{Host: "laptop", Online: false, StatusReport: true, OfflineSince: time.Now().Add(-time.Second), Sessions: []string{"work"},
			Windows: []mirror.Window{wait("work", "@3", "fern:3", 3)}},
	}
}

// TestThePlaceSheetsCodenameIsThePushTitles is THE SEAM: for each waiting
// window the real producer builds an item for (waitingSessionsIn), the
// codename its ⓘ leads with (attentionPlaceSheetHTML → ui.SessionPlaceSheet)
// is the front of its codename-first push title (attentionCodenameTitle →
// codenameLed / codenameTitle / codenamePlace) — compared to EACH OTHER and
// to a literal, so a change to either side alone fails here, and a change to
// the shared rule fails the literal.
//
//   - labelled: the sheet's codename IS the waiting push's front, and leads
//     a named push and an unnamed one (" · tmux <address>" after it);
//   - unlabelled: no codename row (its codename is its address); the push's
//     front is the sheet's address row, "tmux main:2 @ atlas" → "main:2@atlas";
//   - offline: the same, and the sheet's mark is the mark the unnamed
//     push ends with.
//
// REGRESSION TEST: red against origin/main's behaviour (the sheet had no codename row, no
// mark, and SessionPlaceSheet took no place).
func TestThePlaceSheetsCodenameIsThePushTitles(t *testing.T) {
	s := codenameServer(t, false)
	items := s.waitingSessionsIn(operatorCtx(), placeSheetHosts())
	byCode := map[string]attentionItem{}
	for _, it := range items {
		byCode[it.at.Code] = it
	}
	if len(byCode) != 3 {
		t.Fatalf("CONTROL: the producer built %d items (%v), want the fixture's 3", len(byCode), items)
	}
	for _, c := range []struct {
		code                      string
		codename, address, mark   string
		front, unnamed, namedKeep string
	}{
		{"mango:1", "mango:1@atlas", "tmux scratch13:1 @ atlas", "",
			"mango:1@atlas", "mango:1@atlas · tmux scratch13:1", "mango:1@atlas · Billing migration"},
		{"main:2", "", "tmux main:2 @ atlas", "",
			"main:2@atlas", "main:2@atlas", "main:2@atlas · Billing migration"},
		{"fern:3", "fern:3@laptop", "tmux work:3 @ laptop", "(host offline)",
			"fern:3@laptop", "fern:3@laptop · tmux work:3 (host offline)", "fern:3@laptop · Billing migration"},
	} {
		it, ok := byCode[c.code]
		if !ok {
			t.Fatalf("no item for %s", c.code)
		}
		sheet := attentionPlaceSheetHTML(it, it.Key)
		codename, address, mark := sheetPart(sheetCodenameRe, sheet), sheetPart(sheetAddressRe, sheet), sheetPart(sheetMarkRe, sheet)
		_, front := attentionCodenameTitle(it)
		named := it
		named.Kind, named.human = attentionKindQuestion, "Billing migration"
		_, namedKeep := attentionCodenameTitle(named)
		unnamed := it
		unnamed.Kind = attentionKindQuestion
		_, unnamedKeep := attentionCodenameTitle(unnamed)

		// Each side against its literal.
		if codename != c.codename || address != c.address || mark != c.mark {
			t.Errorf("%s: the sheet's codename %q address %q mark %q, want %q %q %q", c.code, codename, address, mark, c.codename, c.address, c.mark)
		}
		if front != c.front || unnamedKeep != c.unnamed || namedKeep != c.namedKeep {
			t.Errorf("%s: the push's front %q unnamed %q named %q, want %q %q %q", c.code, front, unnamedKeep, namedKeep, c.front, c.unnamed, c.namedKeep)
		}
		// THE SEAM: the sheet and the push, each against the other.
		sheetFront := codename
		if codename == "" {
			// An unlabelled window: its codename is its address row's.
			sheetFront = strings.Replace(strings.TrimPrefix(address, "tmux "), " @ ", "@", 1)
			if !strings.Contains(sheet, "Notifications call it by its tmux address.") {
				t.Errorf("%s: an unlabelled window's sheet does not say notifications call it by its address:\n%s", c.code, sheet)
			}
		}
		if sheetFront != front {
			t.Errorf("%s: the sheet names the window %q; its push %q", c.code, sheetFront, front)
		}
		if !strings.HasPrefix(namedKeep, sheetFront+mirror.QualifierSep) || !strings.HasPrefix(unnamedKeep, sheetFront) {
			t.Errorf("%s: a push titled %q / %q does not lead with the sheet's %q", c.code, namedKeep, unnamedKeep, sheetFront)
		}
		if mark != "" && !strings.HasSuffix(unnamedKeep, " "+mark) {
			t.Errorf("%s: the sheet's mark %q is not the push's (%q)", c.code, mark, unnamedKeep)
		}
	}
}

// TestTheRenderedViewRouteLeadsItsPlaceSheetWithTheCodename: through the real
// page route, the Rendered view header's ⓘ of a LABELLED window (mango:1 on
// ws) leads with "mango:1@ws" and keeps its address under it; the unlabelled
// window's (main:2) draws no codename row. REGRESSION TEST: red against
// origin/main's behaviour (no codename row: the handler set no place).
func TestTheRenderedViewRouteLeadsItsPlaceSheetWithTheCodename(t *testing.T) {
	fm := &fakeMirror{online: true, v2: &fakeMirrorV2{}, windows: namedWindows()}
	s, ts := focusMirrorServer(t, fm, &memFocus{}, nil)
	_, page := mirrorGet(t, s, ts, ref("main", "@1").ViewPath())
	if got := sheetPart(sheetCodenameRe, page); got != "mango:1@ws" {
		t.Errorf("the labelled window's ⓘ leads with %q, want %q", got, "mango:1@ws")
	}
	if got := sheetPart(sheetAddressRe, page); got != "tmux main:1 @ ws" {
		t.Errorf("the labelled window's ⓘ address is %q, want %q", got, "tmux main:1 @ ws")
	}
	if i, j := strings.Index(page, `data-info-codename=""`), strings.Index(page, `data-info-code="">tmux`); i < 0 || j < i {
		t.Errorf("the codename does not come before the address")
	}
	_, page = mirrorGet(t, s, ts, ref("main", "@2").ViewPath())
	if got := sheetPart(sheetAddressRe, page); got != "tmux main:2 @ ws" {
		t.Fatalf("CONTROL: the unlabelled window's ⓘ address is %q, want %q", got, "tmux main:2 @ ws")
	}
	if strings.Contains(page, `data-info-codename=""`) {
		t.Errorf("the unlabelled window's ⓘ draws a codename row")
	}
}

// TestATeamSessionsPlaceIsWithheldWithItsAddress: placeUnlessTeam, the one
// place both the page and the rename's answer read the header's ⓘ from,
// withholds the address AND the place on a team host's session — an
// unlabelled window's codename IS its address — and gives both otherwise.
func TestATeamSessionsPlaceIsWithheldWithItsAddress(t *testing.T) {
	e := mirror.Ordered(placeSheetHosts())[0]
	addr, at := placeUnlessTeam(false, e)
	if addr != "tmux scratch13:1 @ atlas" || at.Codename() != "mango:1@atlas" {
		t.Errorf("own session: %q %q, want %q %q", addr, at.Codename(), "tmux scratch13:1 @ atlas", "mango:1@atlas")
	}
	if addr, at := placeUnlessTeam(true, e); addr != "" || at != (mirror.Place{}) {
		t.Errorf("team session: %q %#v, want neither", addr, at)
	}
}

// labelledCardsMirror is cardsMirror's owner 1 with its window LABELLED
// "wrenbolt:1" by its host.
type labelledCardsMirror struct{ *fakeMirror }

func (labelledCardsMirror) Hosts(ctx context.Context) []mirror.HostView {
	if requestOwner(ctx) != 1 {
		return nil
	}
	return []mirror.HostView{{Owner: 1, Host: "studio-mac", Sessions: []string{"heron"}, Online: true, StatusReport: true,
		Windows: []mirror.Window{{Session: "heron", ID: "@1", Index: 1, Active: true, Claude: true, ClaudeSession: "cs-heron-0001",
			Label: "wrenbolt:1", Status: mirror.StatusBusy}}}}
}

// TestAChiefChatCardsPlaceSheetLeadsWithTheCodename: the chief chat's session
// card for a labelled window (sessionCards → ui.SessionCard.Place) leads its
// ⓘ with the codename a push names it by, "wrenbolt:1@studio-mac", the
// address under it. REGRESSION TEST: red against origin/main's behaviour (no codename row).
func TestAChiefChatCardsPlaceSheetLeadsWithTheCodename(t *testing.T) {
	s := cardsServer(t)
	s.ext.Mirror = labelledCardsMirror{&fakeMirror{online: true}}
	html := chiefLog(t, s, cardsAs(1), "See [[session:mirror:cs-heron-0001]] now.")
	if n := strings.Count(html, `data-session-card="`); n != 1 {
		t.Fatalf("CONTROL: %d cards, want 1:\n%s", n, html)
	}
	if got := sheetPart(sheetCodenameRe, html); got != "wrenbolt:1@studio-mac" {
		t.Errorf("the card's ⓘ leads with %q, want %q:\n%s", got, "wrenbolt:1@studio-mac", html)
	}
	if got := sheetPart(sheetAddressRe, html); got != "tmux heron:1 @ studio-mac" {
		t.Errorf("the card's ⓘ address is %q, want %q", got, "tmux heron:1 @ studio-mac")
	}
}
