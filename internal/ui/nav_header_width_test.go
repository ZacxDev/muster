package ui

import (
	"regexp"
	"strings"
	"testing"
)

// TestTheTopBarIsAsWideAsItsPage: the header's row and the content under it are
// one box, so the menu button and the content's left edge line up. A full-width
// page (Asks, the Pages list) had the shell's capped, centred row: in a window
// too narrow for the side nav, its menu button stood far right of the list.
func TestTheTopBarIsAsWideAsItsPage(t *testing.T) {
	row := regexp.MustCompile(`<header class="[^"]*"><div class="([^"]*) flex items-center gap-3 py-3">`)
	column := regexp.MustCompile(`<main data-nav-document="" class="([^"]*)"`)
	capped := regexp.MustCompile(`(^| )(\S+:)?max-w-|(^| )mx-auto( |$)`)
	for name, c := range map[string]struct {
		view NavDocumentView
		full bool
	}{
		"a full-width page": {NavDocumentView{Title: "Pages", Full: true, Main: "<p>x</p>"}, true},
		"any other page":    {NavDocumentView{Title: "Account", Main: "<p>x</p>"}, false},
	} {
		h := renderString(t, NavDocument(c.view))
		r, m := row.FindStringSubmatch(h), column.FindStringSubmatch(h)
		if r == nil || m == nil {
			t.Fatalf("%s: no header row or no column in the document", name)
		}
		if got := capped.MatchString(r[1]); got == c.full {
			t.Errorf("%s: the top bar's row is %q; capped and centred: %v, want %v", name, r[1], got, !c.full)
		}
		if capped.MatchString(r[1]) != capped.MatchString(m[1]) {
			t.Errorf("%s: the top bar's row %q and the content's column %q are different boxes", name, r[1], m[1])
		}
		if !strings.Contains(" "+r[1]+" ", " px-4 ") || !strings.Contains(" "+m[1]+" ", " px-4 ") {
			t.Errorf("%s: the row %q and the column %q have different gutters", name, r[1], m[1])
		}
	}
}
