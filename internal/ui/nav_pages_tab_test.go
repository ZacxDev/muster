package ui

import (
	"strings"
	"testing"
	"time"
)

// THE SIDEBAR'S PAGES TAB (nav_pages_tab.go).

// TestThePagesTabsRows: one row per page, in the order given, each ONE link to
// the page's own view, 44px tall, with its title in plain words, its age, and
// the Pages list's own badges for a live link and links that wait — nothing
// for a page with neither. "All pages" is at the panel's foot.
func TestThePagesTabsRows(t *testing.T) {
	root := ccParse(t, renderString(t, NavPagesList([]NavPage{
		{ID: 31, Title: "Harbour <plan>", Updated: navNow.Add(-5 * time.Minute), Live: true, Pending: 2},
		{ID: 7, Title: "Tide table", Updated: navNow.Add(-50 * time.Hour)},
	}, navNow, false)))
	as := ccWithAttr(root, "data-nav-page", "")
	if len(as) != 2 {
		t.Fatalf("%d rows, want 2", len(as))
	}
	for i, want := range []struct{ id, href, title, line string }{
		{"nav-page-31", "/pages/31/view", "Harbour <plan>", "5 min ago · Live · 2 waiting"},
		{"nav-page-7", "/pages/7/view", "Tide table", "2 days ago"},
	} {
		id, _ := ccAttr(as[i], "id")
		href, _ := ccAttr(as[i], "href")
		cls, _ := ccAttr(as[i], "class")
		title := ccWithAttr(as[i], "data-nav-page-title", "")
		if id != want.id || href != want.href || len(title) != 1 || ccText(title[0]) != want.title || !strings.Contains(cls, "min-h-[44px]") {
			t.Errorf("row %d: id %q, href %q, class %q", i, id, href, cls)
		}
		if got := strings.TrimPrefix(ccText(as[i]), want.title); strings.TrimSpace(got) != want.line {
			t.Errorf("row %d says %q under its title, want %q", i, got, want.line)
		}
	}
	panel := renderString(t, navPagesSlot(false, Features{Pages: true}, NavPages, NavPages))
	all := openTagByID(t, panel, "sidebar-pages")
	if !strings.Contains(all, `href="/pages"`) || !strings.Contains(all, `aria-current="page"`) || !strings.Contains(panel, "<span>All pages</span>") {
		t.Errorf("the All pages link: %s", all)
	}
	if strings.Index(panel, `id="sidebar-pages"`) < strings.Index(panel, `id="`+NavPagesListID+`"`) {
		t.Error("All pages is not below the list")
	}
}

// TestAFailedPagesReadSaysSo: a read that failed is never drawn as "no pages".
// CONTROL: the same empty list read whole says there are none.
func TestAFailedPagesReadSaysSo(t *testing.T) {
	bad := renderString(t, NavPagesList(nil, navNow, true))
	if !strings.Contains(bad, NavPagesUnreadText) || strings.Contains(bad, "No pages yet") {
		t.Errorf("a failed read: %s", bad)
	}
	if ok := renderString(t, NavPagesList(nil, navNow, false)); !strings.Contains(ok, "No pages yet") || strings.Contains(ok, NavPagesUnreadText) {
		t.Errorf("CONTROL: a whole read of nothing: %s", ok)
	}
}
