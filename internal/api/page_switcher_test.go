package api

import (
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
)

// THE PAGE SWITCHER'S ROUTE (page_switcher.go), through the whole handler
// chain over the session filter's fake pages store (pages_session_filter_test.go:
// its Pages() cut at pages.ListLimit as the real one's is). The fake has no
// row-level security, so a page it does not hold is what another person's page
// is to the real store: ErrNotFound. The real store's order and another
// member's refusal are pinned through Postgres by page_switcher_pg_test.go.
// Every name and title is invented.

// Page is the fake's read of one page: ErrNotFound for any it does not hold.
func (f *sfPagesStore) Page(_ context.Context, id int64) (pages.Page, error) {
	for _, p := range f.all {
		if p.ID == id {
			return p.Page, nil
		}
	}
	return pages.Page{}, pages.ErrNotFound
}

var (
	pswOptionRE  = regexp.MustCompile(`<a role="option" id="page-switcher-opt-(\d+)"[^>]*>`)
	pswCurrentRE = regexp.MustCompile(`<a role="option" id="page-switcher-opt-(\d+)"[^>]* aria-current="page">`)
)

// pswIDs is the page ids an answer's cards name, in order.
func pswIDs(markup string) []int64 {
	var out []int64
	for _, m := range pswOptionRE.FindAllStringSubmatch(markup, -1) {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		out = append(out, id)
	}
	return out
}

// pswCurrent is the ids an answer marks current.
func pswCurrent(markup string) []int64 {
	var out []int64
	for _, m := range pswCurrentRE.FindAllStringSubmatch(markup, -1) {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		out = append(out, id)
	}
	return out
}

// pswCall is GET target, as the signed-in operator when signed.
func pswCall(t *testing.T, s *Server, h http.Handler, target string, signed bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if signed {
		req.Header.Set("Cookie", sessionCookieFor(s))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// pswServer is a server over a fake store holding all (newest first), told
// against base+1000h.
func pswServer(t *testing.T, all []pages.Summary) (*Server, http.Handler) {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(&strings.Builder{}, "", 0))
	s.UseExtensions(Extensions{Pages: &sfPagesStore{all: all, wait: map[int64]bool{}, links: map[int64]pages.Link{}}})
	s.now = func() time.Time { return pswBase.Add(1000 * time.Hour) }
	return s, s.Handler()
}

var pswBase = time.Date(2031, 3, 2, 9, 0, 0, 0, time.UTC)

// pswPages is n pages, ids 1..n, page i changed i hours after pswBase, NEWEST
// FIRST (Pages' order), titled "Page <i>" by maker "Fern".
func pswPages(n int) []pages.Summary {
	var all []pages.Summary
	for i := n; i >= 1; i-- {
		at := pswBase.Add(time.Duration(i) * time.Hour)
		all = append(all, pages.Summary{Page: pages.Page{ID: int64(i), OwnerID: authz.OperatorUserID, Title: "Page " + strconv.Itoa(i), CurrentVersion: 1,
			Creator: pages.Creator{Label: "Fern"}, CreatedAt: at, UpdatedAt: at}, Versions: 1})
	}
	return all
}

// TestThePageSwitcherIsThePagesListInItsOrder: the operator's switcher for
// page 15 lists exactly the Pages screen's rows, in the screen's order — the
// fixture's list is NOT in id order (page 11 changed last, so it is first), so
// a switcher that sorted on its own would differ — with page 15, and only it,
// marked current. Each card says the page's title, number, maker and how long
// ago it changed.
func TestThePageSwitcherIsThePagesListInItsOrder(t *testing.T) {
	f := newSFFixture(t)
	// Page 11 changed last: first in the list, though its id is the lowest.
	for i, p := range f.store.all {
		if p.ID == 11 {
			p.UpdatedAt = f.s.now().Add(-5 * time.Minute)
			f.store.all = append([]pages.Summary{p}, slices.Delete(slices.Clone(f.store.all), i, i+1)...)
			break
		}
	}
	screen := pagesListIDs(t, f.get(t, "/pages", false))
	want := []int64{11, 20, 19, 18, 17, 16, 15, 14, 13, 12}
	if !slices.Equal(screen, want) {
		t.Fatalf("CONTROL: the Pages screen lists %v, want %v", screen, want)
	}
	w := pswCall(t, f.s, f.h, "/pages/15/switcher", true)
	if w.Code != http.StatusOK {
		t.Fatalf("the owner's switcher: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if got := pswIDs(body); !slices.Equal(got, want) {
		t.Errorf("the switcher lists %v, want the Pages list's %v", got, want)
	}
	if got := pswCurrent(body); !slices.Equal(got, []int64{15}) {
		t.Errorf("the switcher marks %v current, want [15]", got)
	}
	if want := `<span class="psw-t" data-page-switcher-title>Budget review</span><span class="psw-m" data-page-switcher-meta><span class="psw-n">#11</span> · by Fern · ` +
		`<time datetime="2026-03-04T08:55:00Z" data-rel-when="1772614500000" data-rel-when-prefix="Updated ">Updated 5 min ago</time></span></a>`; !strings.Contains(body, want) {
		t.Errorf("page 11's card lacks %q:\n%s", want, body)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q, want no-store", cc)
	}
}

// TestThePageSwitcherSearchesAsTheListDoes: ?q= is the Pages list's own
// search — a title's words, a number ("#12": its page first) — and it
// narrows the cards to exactly what the list's search keeps; one that
// matches nothing says so.
func TestThePageSwitcherSearchesAsTheListDoes(t *testing.T) {
	f := newSFFixture(t)
	for _, c := range []struct {
		q    string
		want []int64
	}{
		{"agent", []int64{20, 19, 18}},
		{"%2312", []int64{12}},
		{"window+1", []int64{17, 16, 15, 14, 13}},
	} {
		body := pswCall(t, f.s, f.h, "/pages/15/switcher?q="+c.q, true).Body.String()
		if got := pswIDs(body); !slices.Equal(got, c.want) {
			t.Errorf("?q=%s: the switcher lists %v, want %v", c.q, got, c.want)
		}
		if got := pagesListIDs(t, f.get(t, "/pages?q="+c.q, false)); !slices.Equal(got, c.want) {
			t.Errorf("CONTROL ?q=%s: the Pages list keeps %v, want %v", c.q, got, c.want)
		}
	}
	if body := pswCall(t, f.s, f.h, "/pages/15/switcher?q=nothing-is-called-this", true).Body.String(); !strings.Contains(body, "No pages match.") || len(pswIDs(body)) != 0 {
		t.Errorf("a search that matches nothing: %s", body)
	}
}

// TestThePageSwitcherIsTheViewersOnly: the route needs a signed-in session
// (a link's viewer has none: refused before any page is read), and the page
// it is opened from must be one the viewer reads (another person's page is
// the 404 of no such page, and no card of the viewer's own is drawn for it).
// The signed-in request for a page the viewer has is the control.
func TestThePageSwitcherIsTheViewersOnly(t *testing.T) {
	f := newSFFixture(t)
	if w := pswCall(t, f.s, f.h, "/pages/15/switcher", true); w.Code != http.StatusOK || len(pswIDs(w.Body.String())) == 0 {
		t.Fatalf("CONTROL: the owner's own switcher: %d %s", w.Code, w.Body.String())
	}
	if w := pswCall(t, f.s, f.h, "/pages/15/switcher", false); w.Code == http.StatusOK || len(pswIDs(w.Body.String())) != 0 {
		t.Errorf("no session (a link's viewer): %d %s", w.Code, w.Body.String())
	}
	if w := pswCall(t, f.s, f.h, "/pages/999/switcher", true); w.Code != http.StatusNotFound || len(pswIDs(w.Body.String())) != 0 {
		t.Errorf("a page the viewer does not read: %d %s", w.Code, w.Body.String())
	}
}

// countingStore is the fake store counting the reads the switcher never
// needs: the share links and which pages wait.
type countingStore struct {
	*sfPagesStore
	shares, waits int
}

func (c *countingStore) ShareLinks(ctx context.Context) (map[int64]pages.Link, error) {
	c.shares++
	return c.sfPagesStore.ShareLinks(ctx)
}

func (c *countingStore) Waiting(ctx context.Context, ids []int64) (map[int64]bool, error) {
	c.waits++
	return c.sfPagesStore.Waiting(ctx, ids)
}

// TestThePageSwitcherAnswersTheWholeListInOneAnswer: with many pages, one
// answer holds every card the list keeps, in the list's (activity) order, with
// the current page — deep in the middle — marked; embedded, every card opens a
// new tab. The switcher reads no share links and no waiting state (the Pages
// screen, on the same store, reads both: the control).
func TestThePageSwitcherAnswersTheWholeListInOneAnswer(t *testing.T) {
	st := &countingStore{sfPagesStore: &sfPagesStore{all: pswPages(120), wait: map[int64]bool{}, links: map[int64]pages.Link{}}}
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(&strings.Builder{}, "", 0))
	s.UseExtensions(Extensions{Pages: st})
	s.now = func() time.Time { return pswBase.Add(1000 * time.Hour) }
	h := s.Handler()
	w := pswCall(t, s, h, "/pages/60/switcher?embed=1", true)
	if w.Code != http.StatusOK {
		t.Fatalf("the switcher: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	want := make([]int64, 0, 120)
	for i := int64(120); i >= 1; i-- {
		want = append(want, i)
	}
	if got := pswIDs(body); !slices.Equal(got, want) {
		t.Errorf("one answer is not the whole list in its order: %d cards %v", len(got), got)
	}
	if got := pswCurrent(body); !slices.Equal(got, []int64{60}) {
		t.Errorf("marked current: %v, want [60]", got)
	}
	if n := strings.Count(body, `target="_blank"`); n != 120 {
		t.Errorf("embedded, %d of 120 cards open a new tab", n)
	}
	if strings.Contains(body, "data-page-switcher-more") || strings.Contains(body, "dir=") {
		t.Errorf("the answer still names further parts")
	}
	if st.shares != 0 || st.waits != 0 {
		t.Errorf("the switcher read %d share-link and %d waiting reads, want none", st.shares, st.waits)
	}
	if pswCall(t, s, h, "/pages", true).Code != http.StatusOK || st.shares == 0 || st.waits == 0 {
		t.Errorf("CONTROL: the Pages screen read %d share-link and %d waiting reads", st.shares, st.waits)
	}
}

// TestThePageSwitcherHoldsACurrentPagePastTheListsCut: a current page older
// than the list's cut (pages.ListLimit) is read by id and drawn, marked, in
// its place at the end of the order — never missing from its own switcher.
func TestThePageSwitcherHoldsACurrentPagePastTheListsCut(t *testing.T) {
	defer func(n int) { pages.ListLimit = n }(pages.ListLimit)
	pages.ListLimit = 30
	s, h := pswServer(t, pswPages(45))
	// Page 3 is past the cut (the list holds 45..16).
	body := pswCall(t, s, h, "/pages/3/switcher", true).Body.String()
	ids := pswIDs(body)
	if got := pswCurrent(body); !slices.Equal(got, []int64{3}) {
		t.Fatalf("marked current: %v (cards %v)", got, ids)
	}
	if ids[len(ids)-1] != 3 || ids[len(ids)-2] != 16 {
		t.Errorf("page 3 is not after the list's last page (16): %v", ids)
	}
	// Searched, the list's own rule: no page added.
	if got := pswIDs(pswCall(t, s, h, "/pages/3/switcher?q=ge+4", true).Body.String()); !slices.Equal(got, []int64{45, 44, 43, 42, 41, 40}) {
		t.Errorf("?q=ge 4: %v", got)
	}
}
