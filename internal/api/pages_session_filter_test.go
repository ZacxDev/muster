package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE SESSION'S PAGES TAB IS THE PAGES SCREEN'S LIST (pages_search.go's
// session filter; plugin_chip.go servePagesPanel). No database: the pages
// store is a fake whose Pages() is CUT at pages.ListLimit as the real one's
// is, and whose SessionPages answers by the ref it is handed — and, like a
// broken query would, answers a host-ALONE ref with every page of that host,
// so only the API's own refusal keeps such a ref from listing them. The
// store's SQL is pinned by internal/pages' own tests and, through the real
// store, by session_filter_pg_test.go. Every name, id and host is invented.

const (
	sfHost   = "workstation"
	sfSID    = "0d1e2f3a-aaaa-4bbb-8ccc-0000000000aa"
	sfOther  = "0d1e2f3a-aaaa-4bbb-8ccc-0000000000bb"
	sfAgent  = "invoice-helper"
	sfAgentN = int64(77)
)

// sfPagesStore is the fake pages store (see the file comment).
type sfPagesStore struct {
	pages.Store
	mu    sync.Mutex
	all   []pages.Summary // newest first (Pages' order before its cut)
	wait  map[int64]bool
	links map[int64]pages.Link
	refs  []pages.SessionRef // every ref SessionPages was handed
}

func (f *sfPagesStore) Pages(context.Context) ([]pages.Summary, error) {
	out := slices.Clone(f.all)
	if len(out) > pages.ListLimit {
		out = out[:pages.ListLimit]
	}
	return out, nil
}

func (f *sfPagesStore) SessionPages(_ context.Context, x pages.SessionRef) ([]pages.Summary, error) {
	f.mu.Lock()
	f.refs = append(f.refs, x)
	f.mu.Unlock()
	var out []pages.Summary
	for _, p := range f.all {
		c := p.Creator
		switch {
		case x.AgentID > 0:
			if c.AgentID == x.AgentID {
				out = append(out, p)
			}
		case x.MirrorWindow == "" && len(x.MirrorSessions) == 0:
			// The leak a host-alone ref would be (pages.SessionRef's 🔴).
			if c.MirrorHost == x.MirrorHost {
				out = append(out, p)
			}
		case c.MirrorHost == x.MirrorHost && (c.MirrorTmuxSession == x.MirrorTmuxSession && c.MirrorWindow == x.MirrorWindow || slices.Contains(x.MirrorSessions, c.MirrorSession)):
			out = append(out, p)
		}
	}
	// Newest MADE first, and cut, as the real query.
	slices.SortStableFunc(out, func(a, b pages.Summary) int { return b.CreatedAt.Compare(a.CreatedAt) })
	if len(out) > pages.ListLimit {
		out = out[:pages.ListLimit]
	}
	return out, nil
}

func (f *sfPagesStore) ShareLinks(context.Context) (map[int64]pages.Link, error) { return f.links, nil }

func (f *sfPagesStore) Waiting(_ context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	for _, id := range ids {
		out[id] = f.wait[id]
	}
	return out, nil
}

func (f *sfPagesStore) Summary(_ context.Context, id int64) (pages.Summary, error) {
	for _, p := range f.all {
		if p.ID == id {
			return p, nil
		}
	}
	return pages.Summary{}, pages.ErrNotFound
}

func (f *sfPagesStore) LinksReusable() bool { return true }

// hostAloneRefs is the refs SessionPages was handed that name a host and no
// window or session: there must be none.
func (f *sfPagesStore) hostAloneRefs() []pages.SessionRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []pages.SessionRef
	for _, x := range f.refs {
		if x.MirrorHost != "" && x.MirrorWindow == "" && len(x.MirrorSessions) == 0 {
			out = append(out, x)
		}
	}
	return out
}

// sfAgents knows one agent, the operator's.
type sfAgents struct{ agents.Store }

func (sfAgents) GetByName(_ context.Context, name string) (agents.Agent, error) {
	if name == sfAgent {
		return agents.Agent{ID: sfAgentN, Name: sfAgent, DisplayName: "Invoice helper", DisplayNameSource: agents.NameManual, OwnerID: authz.OperatorUserID}, nil
	}
	return agents.Agent{}, errors.New("no such agent")
}

// List is the nav's (no agents listed there).
func (sfAgents) List(context.Context) ([]agents.Agent, error) { return nil, nil }

// sfFixture is a server over the fakes: the operator's host workstation runs
// sfSID at @3 and sfOther at @4.
type sfFixture struct {
	s     *Server
	h     http.Handler
	log   *strings.Builder
	store *sfPagesStore
	// ids by role: window @3's two OLDEST pages of all (past the cut), @4's
	// five newer ones, and the agent's three.
	mine, theirs, agent []int64
}

func newSFFixture(t *testing.T) *sfFixture {
	t.Helper()
	base := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	f := &sfFixture{store: &sfPagesStore{wait: map[int64]bool{}, links: map[int64]pages.Link{}}}
	var all []pages.Summary
	add := func(id int64, title string, c pages.Creator) {
		at := base.Add(time.Duration(id) * time.Hour)
		all = append(all, pages.Summary{Page: pages.Page{ID: id, OwnerID: authz.OperatorUserID, Title: title, CurrentVersion: 1, Creator: c, CreatedAt: at, UpdatedAt: at}, Versions: 1})
	}
	win := func(sid, w string) pages.Creator {
		return pages.Creator{MirrorHost: sfHost, MirrorSession: sid, MirrorTmuxSession: "main", MirrorWindow: w, Label: "Fern"}
	}
	add(11, "Budget review", win(sfSID, "@3"))
	add(12, "Venue survey", win(sfSID, "@3"))
	for i := int64(13); i <= 17; i++ {
		add(i, "Other window "+strconv.FormatInt(i, 10), win(sfOther, "@4"))
	}
	add(18, "Agent recap", pages.Creator{AgentID: sfAgentN, Label: sfAgent})
	add(19, "Agent notes", pages.Creator{AgentID: sfAgentN, Label: sfAgent})
	add(20, "Agent plan", pages.Creator{AgentID: sfAgentN, Label: sfAgent})
	// Pages' order: newest first.
	slices.Reverse(all)
	// The session's pages are each thing a row can say: a version badge, a
	// live link, a waiting link, replies, and the Waiting filter's state.
	for i := range all {
		switch all[i].ID {
		case 11:
			all[i].Versions, all[i].CurrentVersion, all[i].LiveLinks, all[i].Responses, all[i].Pending = 3, 2, 1, 2, 1
		case 12:
			all[i].Responses = 1
		}
	}
	f.store.all = all
	f.store.wait[12] = true
	f.store.links[11] = pages.Link{ID: 5, PageID: 11, Token: "sf-token-not-real", State: pages.LinkLive}
	f.mine, f.theirs, f.agent = []int64{12, 11}, []int64{17, 16, 15, 14, 13}, []int64{20, 19, 18}

	m := &pageMirror{fakeMirror: &fakeMirror{}, byOwner: map[int64]map[string][]mirror.Window{}}
	m.set(authz.OperatorUserID, sessionWindow("@3", 3, sfSID), sessionWindow("@4", 4, sfOther))
	f.log = &strings.Builder{}
	f.s = New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(f.log, "", 0))
	f.s.UseExtensions(Extensions{Pages: f.store, Mirror: m, Agents: sfAgents{}})
	f.s.now = func() time.Time { return base.Add(48 * time.Hour) }
	f.h = f.s.Handler()
	return f
}

// get is target as the signed-in operator (live: the list form's own live
// request, answered with the region alone).
func (f *sfFixture) get(t *testing.T, target string, live bool) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Cookie", sessionCookieFor(f.s))
	if live {
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", ui.PagesListRegionID)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s\nlog:\n%s", target, w.Code, w.Body.String(), f.log.String())
	}
	return w.Body.String()
}

// sfWindow is window @w's session filter, in the Open button's encoding.
func sfWindow(w string) string {
	return "host=" + sfHost + "&session=main&window=" + strings.ReplaceAll(w, "@", "%40")
}

var sfRowList = regexp.MustCompile(`(?s)<ul class="flex flex-col divide-y divide-line" data-testid="pages">\n(.*?)</ul>`)

// sfRows is the rows of the one list in markup, "" for none.
func sfRows(t *testing.T, markup string) string {
	t.Helper()
	m := sfRowList.FindAllStringSubmatch(markup, -1)
	if len(m) > 1 {
		t.Fatalf("%d lists in one answer", len(m))
	}
	if m == nil {
		return ""
	}
	return m[0][1]
}

// sfStrip is markup without the panel's PageRowEmbedAttrs, exactly.
func sfStrip(markup string) string {
	for _, a := range ui.PageRowEmbedAttrs {
		markup = regexp.MustCompile(` `+regexp.QuoteMeta(a)+`="[^"]*"`).ReplaceAllString(markup, "")
	}
	return markup
}

// TestThePanelsPagesTabDrawsThePagesScreensRows: the SEAM. One fixture, the
// panel's Pages tab and /pages under the same session filter: the rows are
// byte for byte the same once the panel's own PageRowEmbedAttrs are taken
// out — which the panel's rows carry, each once per row, and the screen's
// never. So a second row template (the old SessionPagesList's buttons) or a
// second row builder that drops a badge, the #id, the maker, the ⋯ or a
// team mark fails here.
func TestThePanelsPagesTabDrawsThePagesScreensRows(t *testing.T) {
	f := newSFFixture(t)
	for _, tc := range []struct{ what, panel, screen string }{
		{"a window", ui.SessionPagesPath + "?" + sfWindow("@3"), "/pages?" + sfWindow("@3")},
		{"an agent", ui.AgentSessionPagesPath(sfAgent), "/pages?agent=" + sfAgent},
	} {
		panel, screen := sfRows(t, f.get(t, tc.panel, false)), sfRows(t, f.get(t, tc.screen, false))
		if screen == "" || panel == "" {
			t.Fatalf("%s: CONTROL: no rows (panel %q, screen %q)", tc.what, panel, screen)
		}
		n := strings.Count(screen, "<li data-page-id=")
		for _, a := range ui.PageRowEmbedAttrs {
			if c := strings.Count(panel, " "+a+"="); c != n {
				t.Errorf("%s: the panel's rows carry %s %d times, want once per row (%d)", tc.what, a, c, n)
			}
			if strings.Contains(screen, " "+a+"=") {
				t.Errorf("%s: the Pages screen's rows carry the panel's %s", tc.what, a)
			}
		}
		if got := sfStrip(panel); got != screen {
			t.Errorf("%s: the panel's rows are not the Pages screen's:\n panel %s\nscreen %s", tc.what, got, screen)
		}
		// What the row says comes from the one builder: each thing, once.
		if tc.what == "a window" {
			for _, want := range []string{`>#11</span>`, `by Fern`, `>v2</span>`, `>Live</span>`, `>1 waiting</span>`, `>2 replies</span>`, `data-share-url=`, `data-page-details`, `Revoke link`} {
				if !strings.Contains(panel, want) {
					t.Errorf("the panel's row lacks %s", want)
				}
			}
		}
	}
}

// TestASessionsOlderPagesAreListedPastTheListsCut: under the session filter
// the candidates are the session's own pages (SessionPages), not the viewer's
// list cut at pages.ListLimit and filtered — the trap. The cut (4) is
// overshot (10 pages); the session's two are the OLDEST, so the cut leaves
// both out, and the filter still lists both, newest made first.
func TestASessionsOlderPagesAreListedPastTheListsCut(t *testing.T) {
	f := newSFFixture(t)
	defer func(n int) { pages.ListLimit = n }(pages.ListLimit)
	pages.ListLimit = 4
	if got := pagesListIDs(t, f.get(t, "/pages", false)); !slices.Equal(got, []int64{20, 19, 18, 17}) {
		t.Fatalf("CONTROL: under a cut of 4 the list draws %v, want [20 19 18 17] (the session's 11 and 12 cut off)", got)
	}
	for _, target := range []string{"/pages?" + sfWindow("@3"), ui.SessionPagesPath + "?" + sfWindow("@3")} {
		if got := pagesListIDs(t, f.get(t, target, false)); !slices.Equal(got, f.mine) {
			t.Errorf("%s lists %v, want %v: the session's pages past the list's cut", target, got, f.mine)
		}
	}
}

// TestTheSessionFilterCombinesAndItsChipDropsOnlyItself: search and Waiting
// narrow the session's pages (on the screen and in the panel, live or not);
// the chip's ✕ is the same address without the session filter alone; the
// panel's "See in Pages" is the screen with all of it.
func TestTheSessionFilterCombinesAndItsChipDropsOnlyItself(t *testing.T) {
	f := newSFFixture(t)
	for _, tc := range []struct {
		query string
		want  []int64
	}{
		{"q=Budget&" + sfWindow("@3"), []int64{11}},
		{"q=Other&" + sfWindow("@3"), nil}, // the other window's titles are not this session's
		{"waiting=1&" + sfWindow("@3"), []int64{12}},
		{"waiting=1&q=Budget&" + sfWindow("@3"), nil},
		// A number names its page first only among the session's: another
		// window's page is not read in by its id.
		{"q=%2313&" + sfWindow("@3"), nil},
		{"q=%2311&" + sfWindow("@3"), []int64{11}},
		{"q=Other&" + sfWindow("@4"), []int64{17, 16, 15, 14, 13}},
		{"q=Agent&agent=" + sfAgent, []int64{20, 19, 18}},
		{"q=Budget&agent=" + sfAgent, nil},
	} {
		for _, target := range []string{"/pages?" + tc.query, ui.SessionPagesPath + "?" + tc.query} {
			if strings.Contains(tc.query, "agent=") && strings.HasPrefix(target, ui.SessionPagesPath) {
				target = ui.AgentSessionPagesPath(sfAgent) + "?" + tc.query
			}
			for _, live := range []bool{false, true} {
				if got := pagesListIDs(t, f.get(t, target, live)); !slices.Equal(got, tc.want) {
					t.Errorf("%s (live %v) lists %v, want %v", target, live, got, tc.want)
				}
			}
		}
	}
	page := f.get(t, "/pages?q=Budget&waiting=1&"+sfWindow("@3"), false)
	chip := regexp.MustCompile(`<a href="([^"]*)" hx-boost="false" class="[^"]*" data-pages-scope aria-label="From this session: show every page"`).FindStringSubmatch(page)
	if chip == nil {
		t.Fatalf("no session chip, in plain words, on the filtered screen:\n%s", page)
	}
	if got, want := chip[1], "/pages?q=Budget&amp;waiting=1"; got != want {
		t.Errorf("the chip's ✕ = %q, want %q (the session filter dropped, the search and Waiting kept)", got, want)
	}
	if got := pagesListIDs(t, f.get(t, "/pages?q=Budget&waiting=1", false)); slices.Contains(got, 11) {
		t.Errorf("CONTROL: the ✕'s list is not wider: %v", got)
	}
	// A session with a stable name is called by it (a window with none, above,
	// is "this session"; its codename is not plain words).
	for _, target := range []string{"/pages?agent=" + sfAgent, ui.AgentSessionPagesPath(sfAgent)} {
		if b := f.get(t, target, false); !strings.Contains(b, `aria-label="From Invoice helper: show every page"`) || !strings.Contains(b, `<span class="truncate">From Invoice helper</span>`) {
			t.Errorf("%s: the chip does not name the agent by its stable name", target)
		}
	}
	panel := f.get(t, ui.SessionPagesPath+"?q=Budget&"+sfWindow("@3"), false)
	for _, want := range []string{
		`href="/pages?host=` + sfHost + `&amp;q=Budget&amp;session=main&amp;window=%403" hx-boost="false" class="` + ui.AsksSearchClearClass + ` self-start" data-pages-see-all>See in Pages</a>`,
		`<input type="hidden" name="host" value="` + sfHost + `"><input type="hidden" name="session" value="main"><input type="hidden" name="window" value="@3">`,
		`action="` + ui.SessionPagesPath + `"`, `data-pages-scope`,
	} {
		if !strings.Contains(panel, want) {
			t.Errorf("the panel lacks %s:\n%s", want, panel)
		}
	}
	// The panel's live answer changes no address (the chat's); the screen's does.
	for _, tc := range []struct {
		target string
		want   string
	}{{"/pages?q=Budget&" + sfWindow("@3"), "/pages?host=" + sfHost + "&q=Budget&session=main&window=%403"}, {ui.SessionPagesPath + "?q=Budget&" + sfWindow("@3"), ""}} {
		req := httptest.NewRequest(http.MethodGet, tc.target, nil)
		req.Header.Set("Cookie", sessionCookieFor(f.s))
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", ui.PagesListRegionID)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		if got := w.Header().Get("HX-Replace-Url"); got != tc.want {
			t.Errorf("%s: HX-Replace-Url %q, want %q", tc.target, got, tc.want)
		}
	}
}

// TestAWindowFilterNeverMatchesByItsHostAlone: a session filter that names a
// host but no window the viewer's host lists — no window, an unknown one —
// lists NOTHING (never every page, never the host's), and no host-alone ref
// ever reaches the store, which would answer one with every page the host
// made. An agent that is not the viewer's lists nothing too; the panel's
// route for it is a 404.
func TestAWindowFilterNeverMatchesByItsHostAlone(t *testing.T) {
	f := newSFFixture(t)
	for _, q := range []string{"host=" + sfHost, "host=" + sfHost + "&session=main", "host=" + sfHost + "&session=main&window=%4099", "agent=someone-elses"} {
		for _, target := range []string{"/pages?" + q, ui.SessionPagesPath + "?" + q} {
			if strings.HasPrefix(q, "agent=") && strings.HasPrefix(target, ui.SessionPagesPath) {
				continue
			}
			body := f.get(t, target, false)
			if got := pagesListIDs(t, body); len(got) != 0 {
				t.Errorf("%s lists %v, want none", target, got)
			}
		}
	}
	if refs := f.store.hostAloneRefs(); len(refs) != 0 {
		t.Errorf("a host-alone ref reached the store: %+v", refs)
	}
	// CONTROL: the store DOES answer a host-alone ref with the host's pages,
	// so the refusal above is the API's.
	if got, _ := f.store.SessionPages(context.Background(), pages.SessionRef{MirrorHost: sfHost}); len(got) != 7 {
		t.Fatalf("CONTROL: the fake answers a host-alone ref with %d pages, want 7", len(got))
	}
	req := httptest.NewRequest(http.MethodGet, ui.AgentSessionPagesPath("someone-elses"), nil)
	req.Header.Set("Cookie", sessionCookieFor(f.s))
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("another owner's agent's Pages tab: %d, want 404", w.Code)
	}
	// The window's own ref: its window and its session key.
	f.get(t, "/pages?"+sfWindow("@3"), false)
	f.store.mu.Lock()
	last := f.store.refs[len(f.store.refs)-1]
	f.store.mu.Unlock()
	if last.MirrorHost != sfHost || last.MirrorTmuxSession != "main" || last.MirrorWindow != "@3" || !slices.Equal(last.MirrorSessions, []string{sfSID}) {
		t.Errorf("the window's ref = %+v, want its host, window and session key", last)
	}
}

// TestTheOpenButtonCountsTheRowsTheTabLists: the Open button's page count is
// the number of rows the Pages tab lists (and /pages under the same filter),
// for a window and an agent — pairwise distinct counts (2, 4 and 3 of 10
// pages, under a cut of 4 that @4's five overshoot), so a count of the cut
// list, of every page or of another session's cannot pass.
func TestTheOpenButtonCountsTheRowsTheTabLists(t *testing.T) {
	f := newSFFixture(t)
	defer func(n int) { pages.ListLimit = n }(pages.ListLimit)
	pages.ListLimit = 4
	count := regexp.MustCompile(`data-open-pages="(\d+)"`)
	for _, tc := range []struct {
		what, button, tab, screen string
		want                      int
	}{
		{"@3", ui.PreviewButtonPath + "?" + sfWindow("@3"), ui.SessionPagesPath + "?" + sfWindow("@3"), "/pages?" + sfWindow("@3"), 2},
		{"@4", ui.PreviewButtonPath + "?" + sfWindow("@4"), ui.SessionPagesPath + "?" + sfWindow("@4"), "/pages?" + sfWindow("@4"), 4},
		{"the agent", ui.AgentOpenButtonPath(sfAgent), ui.AgentSessionPagesPath(sfAgent), "/pages?agent=" + sfAgent, 3},
	} {
		m := count.FindStringSubmatch(f.get(t, tc.button, false))
		if m == nil {
			t.Fatalf("%s: no Open button", tc.what)
		}
		n, _ := strconv.Atoi(m[1])
		rows, screen := len(pagesListIDs(t, f.get(t, tc.tab, false))), len(pagesListIDs(t, f.get(t, tc.screen, false)))
		if n != rows || n != screen || n != tc.want {
			t.Errorf("%s: the button counts %d, the tab lists %d, the screen %d; want %d each", tc.what, n, rows, screen, tc.want)
		}
	}
}

// TestTheSessionFilteredListsArePlain: the scoped Pages screen and the
// panel's Pages tab pass the Pages screens' own plain scan
// (TestThePagesScreensArePlain's pagesTopLayer): the chip, "See in Pages" and
// the rows say no address, id by number, host or window. The chip and the
// way out are IN the scanned text (a scan that cannot see them proves
// nothing).
func TestTheSessionFilteredListsArePlain(t *testing.T) {
	f := newSFFixture(t)
	screen := pagesSection(t, f.get(t, "/pages?"+sfWindow("@3"), false), `data-testid="pages-page"`)
	panel := f.get(t, ui.SessionPagesPath+"?"+sfWindow("@3"), false)
	for what, markup := range map[string]string{"the scoped Pages screen": screen, "the panel's Pages tab": panel} {
		pagesTopLayer(t, what, markup)
		texts := topLayerTexts(t, markup)
		if !slices.Contains(texts, "From this session") {
			t.Errorf("%s: CONTROL: the chip is not in the scanned top layer: %q", what, texts)
		}
		for _, x := range texts {
			if strings.Contains(x, sfHost) || strings.Contains(x, "@3") {
				t.Errorf("%s: the top layer says %q", what, x)
			}
		}
	}
	if !slices.Contains(topLayerTexts(t, panel), ui.PagesSeeAllText) {
		t.Error("CONTROL: See in Pages is not in the panel's scanned top layer")
	}
}

// TestThePanelsChipWidensItsListInPlace: in the Open panel the session chip's
// ✕ is NOT a link — a navigation would take the chat away — but a button
// whose htmx request reloads the panel's list in place: the panel's own
// route for every page, Waiting kept. That answer lists a page outside the
// session (another window's, waiting too), draws no chip, carries all=1 so
// the form's live requests stay wide, and changes no address. On /pages the
// ✕ stays a plain link (TestTheSessionFilterCombinesAndItsChipDropsOnlyItself).
func TestThePanelsChipWidensItsListInPlace(t *testing.T) {
	f := newSFFixture(t)
	f.store.wait[15] = true // another window's page, waiting on the viewer
	panel := f.get(t, ui.SessionPagesPath+"?waiting=1&"+sfWindow("@3"), false)
	chip := regexp.MustCompile(`<(\w+)([^>]*) data-pages-scope [^>]*>`).FindStringSubmatch(panel)
	if chip == nil {
		t.Fatalf("CONTROL: the panel draws no session chip:\n%s", panel)
	}
	widen := ui.SessionPagesPath + "?all=1&amp;waiting=1"
	if chip[1] != "button" || strings.Contains(chip[0], "href=") ||
		!strings.Contains(chip[0], `hx-get="`+widen+`"`) || !strings.Contains(chip[0], `hx-target="closest `+ui.PagesPanelListSel+`"`) {
		t.Fatalf("the panel's chip ✕ is not an in-place htmx reload of %s into its list (a navigation would leave the chat): %s", widen, chip[0])
	}
	req := httptest.NewRequest(http.MethodGet, strings.ReplaceAll(widen, "&amp;", "&"), nil)
	req.Header.Set("Cookie", sessionCookieFor(f.s))
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	body := w.Body.String()
	if got := pagesListIDs(t, body); w.Code != http.StatusOK || !slices.Equal(got, []int64{15, 12}) {
		t.Errorf("the widened panel lists %v (%d), want [15 12]: every waiting page, one outside the session", got, w.Code)
	}
	if strings.Contains(body, "data-pages-scope") || !strings.Contains(body, `<input type="hidden" name="all" value="1">`) || w.Header().Get("HX-Replace-Url") != "" {
		t.Errorf("the widened panel keeps its chip, drops all=1 from its form, or moves the chat's address:\n%s", body)
	}
	if got := pagesListIDs(t, f.get(t, ui.SessionPagesPath+"?all=1&q=Other", true)); !slices.Equal(got, []int64{17, 16, 15, 14, 13}) {
		t.Errorf("a live search in the widened panel lists %v, want every page's matches", got)
	}
}
