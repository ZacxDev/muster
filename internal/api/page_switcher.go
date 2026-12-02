package api

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE PAGE SWITCHER (docs/pages.md "Switching pages"): the ▾ after "Pages" in
// the owner's page view jumps to another page without the Pages screen. Its
// shell (pages.Shell) fetches GET /pages/{id}/switcher when the switcher is
// OPENED, and again for each search as it is typed; this route answers the
// cards (ui.PageSwitcherHTML).
//
// 🔴 THE PAGES LIST'S OWN PAGES, ORDER AND SEARCH — NO RULE OF ITS OWN. The
// cards are readPagesListing's, kept by its filter (pagesListing.kept: the
// list's rows), so what the viewer may see (row-level security: their own
// pages and their teams'), the order (sortPagesByActivity's: newest activity
// first, then the higher id) and the search (?q=: a number, a title, a
// maker's name) are the list's by construction. Only ?q= is read: the list's
// other filters (Waiting, Made by, a session) are not the switcher's.
//
// 🔴 ONLY A SIGNED-IN VIEWER OF THE PAGE REACHES IT. The route is behind
// requireSession (a link's viewer, with no session, is refused before this
// runs, and a link's shell, which has no Owner, draws no switcher at all), and
// the page it is opened from must be one the viewer reads: another person's
// page is the one 404 of no such page, as its view is.
//
// THE CURRENT PAGE'S NEIGHBOURS ARE IN THE FIRST ANSWER. Unsearched, the
// first answer is pageSwitcherChunk cards around the current page (marked
// Current), and the shell scrolls it to the middle; the cards above and below
// come in further parts (?from=&to=&dir=) as the list is scrolled near a
// sentinel. A current page the list's cut (pages.ListLimit) left out is read
// by id, under the same row-level security, and put in its place in the
// order, so it is never missing from its own switcher.
// ---------------------------------------------------------------------------

// pageSwitcherChunk is how many cards one answer holds at most.
const pageSwitcherChunk = 40

// The switcher's own query parameters (beside the list's ?q=).
const (
	pageSwitcherEmbedParam = "embed"
	pageSwitcherFromParam  = "from"
	pageSwitcherToParam    = "to"
	pageSwitcherDirParam   = "dir"
)

// handlePageSwitcher is GET /pages/{id}/switcher[?q=][&embed=1][&from=&to=&dir=].
func (s *Server) handlePageSwitcher(w http.ResponseWriter, r *http.Request) {
	if !s.pagesOn() {
		http.NotFound(w, r)
		return
	}
	id, ok := pageIDParam(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	// The page the switcher is opened from must be the viewer's to read.
	if _, err := s.ext.Pages.Page(ctx, id); err != nil {
		if !errors.Is(err, pages.ErrNotFound) {
			s.logger.Printf("pages: switcher %d: %v", id, err)
			http.Error(w, "The pages could not be read.", http.StatusInternalServerError)
			return
		}
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	// The list's search, and only it (pages_search.go).
	flt := parsePagesFilter(url.Values{pagesSearchParam: {q.Get(pagesSearchParam)}})
	l := s.readPagesListing(r, flt)
	if l.listErr {
		http.Error(w, "The pages could not be read.", http.StatusInternalServerError)
		return
	}
	list := l.kept()
	cur := slices.IndexFunc(list, func(p pages.Summary) bool { return p.ID == id })
	if cur < 0 && flt.q == "" {
		// Past the list's cut: read by id (row-level security as ever) and
		// put in its place in the list's order.
		if p, err := s.ext.Pages.Summary(ctx, id); err == nil {
			list = append(slices.Clone(list), p)
			sortPagesByActivity(list)
			cur = slices.IndexFunc(list, func(p pages.Summary) bool { return p.ID == id })
		} else if !errors.Is(err, pages.ErrNotFound) {
			s.logger.Printf("pages: switcher %d: the current page: %v", id, err)
		}
	}
	from, to, dir := pageSwitcherRange(q, len(list), cur, flt.q != "")
	embed := q.Get(pageSwitcherEmbedParam) == "1"
	part := func(f, t int, d string) string {
		v := url.Values{}
		if flt.q != "" {
			v.Set(pagesSearchParam, flt.q)
		}
		if embed {
			v.Set(pageSwitcherEmbedParam, "1")
		}
		v.Set(pageSwitcherFromParam, strconv.Itoa(f))
		v.Set(pageSwitcherToParam, strconv.Itoa(t))
		v.Set(pageSwitcherDirParam, d)
		return ui.PageSwitcherPath(id) + "?" + v.Encode()
	}
	v := ui.PageSwitcherView{Embed: embed, Part: dir != "", Searched: flt.q != ""}
	now := s.now()
	for _, p := range list[from:to] {
		v.Cards = append(v.Cards, ui.PageSwitcherCard{ID: p.ID, Title: p.Title, Maker: pageMakerName(p.Creator.Label, p.Creator.MirrorHost),
			Updated: p.UpdatedAt, Now: now, Current: p.ID == id})
	}
	// A part extends the list on its own side only.
	if from > 0 && dir != "after" {
		v.Before = part(max(0, from-pageSwitcherChunk), from, "before")
	}
	if to < len(list) && dir != "before" {
		v.After = part(to, min(len(list), to+pageSwitcherChunk), "after")
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ui.PageSwitcherHTML(v))
}

// pageSwitcherChrome is the owner's view's switcher (pages.OwnerChrome.Switcher)
// for page id: its route (embed=1 in a session's panel, where a card opens a
// new tab), the Pages list form's debounce, and the script that redraws its
// times.
func pageSwitcherChrome(id int64, embed bool) *pages.SwitcherChrome {
	src := ui.PageSwitcherPath(id)
	if embed {
		src += "?" + pageSwitcherEmbedParam + "=1"
	}
	wait, err := time.ParseDuration(ui.PagesSearchDebounce)
	if err != nil {
		wait = 300 * time.Millisecond
	}
	return &pages.SwitcherChrome{Src: src, DebounceMS: int(wait / time.Millisecond), Script: ui.RelativeWhenScript()}
}

// pageSwitcherRange is the cards [from, to) of a list of n one answer holds,
// and its part's side ("" for a first answer). A first answer is the first
// pageSwitcherChunk of a search's results, or — unsearched — the chunk around
// cur (the current page's index, -1 for none), a third of it above. A part
// names its own range (?from=&to=&dir=before|after), clamped to the list and
// to pageSwitcherChunk.
func pageSwitcherRange(q url.Values, n, cur int, searched bool) (from, to int, dir string) {
	switch d := q.Get(pageSwitcherDirParam); d {
	case "before", "after":
		from, _ = strconv.Atoi(q.Get(pageSwitcherFromParam))
		to, _ = strconv.Atoi(q.Get(pageSwitcherToParam))
		from = min(max(from, 0), n)
		to = min(max(to, from), n, from+pageSwitcherChunk)
		return from, to, d
	}
	if !searched && cur > 0 {
		from = max(0, cur-pageSwitcherChunk/3)
	}
	to = min(n, from+pageSwitcherChunk)
	// Near the end: the chunk still full, reaching further up.
	from = max(0, min(from, to-pageSwitcherChunk))
	return from, to, ""
}
