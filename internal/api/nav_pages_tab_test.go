package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE SIDEBAR'S PAGES TAB (nav_pages.go), over the page switcher's fake store
// (page_switcher_test.go).

// navPageIDs is the ids of the rows in a GET ui.NavPagesTabPath answer, in
// order.
func navPageIDs(body string) []int64 {
	var out []int64
	for _, m := range regexp.MustCompile(`data-nav-page="(\d+)"`).FindAllStringSubmatch(body, -1) {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		out = append(out, id)
	}
	return out
}

// TestThePagesTabIsTheTopOfThePagesList: of 25 pages the tab lists 20, the
// Pages screen's first 20 in the screen's order — one of them, changed last,
// has the lowest id, so an order of the tab's own would differ. The answer is
// private and never stored; with no session there is none.
func TestThePagesTabIsTheTopOfThePagesList(t *testing.T) {
	all := pswPages(25)
	first := all[24]
	first.UpdatedAt = pswBase.Add(900 * 3600e9)
	all = append([]pages.Summary{first}, all[:24]...)
	s, h := pswServer(t, all)
	w := pswCall(t, s, h, ui.NavPagesTabPath, true)
	got := navPageIDs(w.Body.String())
	screen := pagesListIDs(t, pswCall(t, s, h, ui.PagesPath, true).Body.String())
	if len(screen) != 25 || got == nil || got[0] != 1 || !slices.Equal(got, screen[:20]) {
		t.Errorf("the tab lists %v; the Pages screen %v", got, screen)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	if w := pswCall(t, s, h, ui.NavPagesTabPath, false); w.Code == http.StatusOK || len(navPageIDs(w.Body.String())) != 0 {
		t.Errorf("no session: %d %s", w.Code, w.Body.String())
	}
}

// navPagesFailing is a pages store whose list cannot be read.
type navPagesFailing struct{ *sfPagesStore }

func (navPagesFailing) Pages(context.Context) ([]pages.Summary, error) {
	return nil, errors.New("the pages are unreachable")
}

// TestAFailedPagesReadIsNotNoPages: the read fails and the tab says so, never
// "No pages yet"; CONTROL: an empty read says there are none. With pages off
// the route is a 404 (the tab is not drawn).
func TestAFailedPagesReadIsNotNoPages(t *testing.T) {
	s, h := pswServer(t, nil)
	if body := pswCall(t, s, h, ui.NavPagesTabPath, true).Body.String(); !strings.Contains(body, "No pages yet") {
		t.Errorf("CONTROL: an empty read: %s", body)
	}
	s.UseExtensions(Extensions{Pages: navPagesFailing{&sfPagesStore{}}})
	if body := pswCall(t, s, s.Handler(), ui.NavPagesTabPath, true).Body.String(); !strings.Contains(body, ui.NavPagesUnreadText) || strings.Contains(body, "No pages yet") {
		t.Errorf("a failed read: %s", body)
	}
	s.UseExtensions(Extensions{})
	if w := pswCall(t, s, s.Handler(), ui.NavPagesTabPath, true); w.Code != http.StatusNotFound {
		t.Errorf("pages off: %d, want 404", w.Code)
	}
}
