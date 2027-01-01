package api

import (
	"net/http"

	"github.com/ZacxDev/muster/internal/ui"
)

// handleNavPages serves GET ui.NavPagesTabPath: the rows of the sidebar's Pages
// tab (internal/ui nav_pages_tab.go), the newest ui.NavPagesLimit pages. Pages
// off: a 404 (the tab is not drawn then).
//
// 🔴 THE PAGES LIST'S OWN PAGES AND ORDER — NO RULE OF ITS OWN: they are
// readPagesListingRows' under no filter, as the page switcher's are
// (page_switcher.go), so what the viewer may see is row-level security's
// answer there. It is read only once the tab is shown (the partial's trigger).
func (s *Server) handleNavPages(w http.ResponseWriter, r *http.Request) {
	if !s.pagesOn() {
		http.NotFound(w, r)
		return
	}
	l := s.readPagesListingRows(r, pagesFilter{}, true)
	list := l.kept()
	list = list[:min(len(list), ui.NavPagesLimit)]
	rows := make([]ui.NavPage, 0, len(list))
	for _, p := range list {
		rows = append(rows, ui.NavPage{ID: p.ID, Title: p.Title, Updated: p.UpdatedAt, Live: p.LiveLinks > 0, Pending: p.Pending})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// It is this user's list, read on every load: no shared or stored copy.
	w.Header().Set("Cache-Control", "private, no-store")
	if err := ui.RenderNavPages(w, rows, s.now(), l.listErr); err != nil {
		s.logger.Printf("nav pages: render: %v", err)
	}
}
