package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestTheSessionFilterThroughTheRealStore: pages_session_filter_test.go's
// seam and cut, through the real pages store (its SessionPages SQL and its
// row-level security), the real page_create tool and the real routes. Window
// @3's session makes the two OLDEST pages; @4's three newer ones overshoot a
// cut of 3 (five pages in all), so Pages() leaves both of @3's out. The panel's
// Pages tab and /pages under @3's filter list both, in
// rows that are byte for byte the same but for ui.PageRowEmbedAttrs; the Open
// button counts them; another owner's page from the same host and session is
// never listed. Every name, id and host is invented.
func TestTheSessionFilterThroughTheRealStore(t *testing.T) {
	defer func(n int) { pages.ListLimit = n }(pages.ListLimit)
	f, m := newSessionPageFixture(t)
	older := sessionPageFrom(t, f, f.owner, makerSID, "Budget review")
	newer := sessionPageFrom(t, f, f.owner, makerSID, "Venue survey")
	for _, title := range []string{"Other one", "Other two", "Other three"} {
		sessionPageFrom(t, f, f.owner, otherSID, title)
	}
	f.liveLink(t, f.owner, older)
	m.set(f.other, sessionWindow("@3", 3, makerSID))
	theirs := sessionPageFrom(t, f, f.other, makerSID, "Another owner's")
	pages.ListLimit = 3

	get := func(target string) string {
		t.Helper()
		w := f.get(t, target, f.ownerHdr())
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if got := pagesListIDs(t, get("/pages")); slices.Contains(got, older) || slices.Contains(got, newer) || len(got) != 3 {
		t.Fatalf("CONTROL: under a cut of 3 /pages draws %v, which should hold neither of @3's (%d, %d)", got, newer, older)
	}
	// Which pages (their order is newest activity, which the live link may
	// move: pages_session_filter_test.go pins the order).
	want := sortedIDs(newer, older)
	panelBody, screenBody := get(ui.SessionPagesPath+"?"+windowQuery("@3")), get("/pages?"+windowQuery("@3"))
	for what, body := range map[string]string{"the panel": panelBody, "/pages": screenBody} {
		if got := sortedIDs(pagesListIDs(t, body)...); !slices.Equal(got, want) {
			t.Errorf("%s under @3's filter lists %v, want %v", what, got, want)
		}
		if strings.Contains(body, `data-page-id="`+itoa(theirs)+`"`) {
			t.Errorf("%s lists another owner's page", what)
		}
	}
	panel, screen := sfRows(t, panelBody), sfRows(t, screenBody)
	if panel == "" || sfStrip(panel) != screen {
		t.Errorf("the panel's rows are not the Pages screen's:\n panel %s\nscreen %s", sfStrip(panel), screen)
	}
	if b := get(ui.PreviewButtonPath + "?" + windowQuery("@3")); !strings.Contains(b, `data-open-pages="2"`) {
		t.Errorf("@3's Open button does not count its 2 pages: %s", b)
	}
}
