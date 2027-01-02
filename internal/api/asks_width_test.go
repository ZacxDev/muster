package api

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionstate"
)

// THE ASKS PAGE FILLS THE WIDTH (operator decision). Measured live before: a
// 1504px window drew a 1152px column (the nav column's xl:max-w-6xl) holding
// two 556px columns of cards and empty glass beside them. The Asks page drops
// its column cap (navFull, a per-page opt-out — every other page keeps the
// ladder) and its feed is an auto-fill grid of cards at least 340px wide.
// The e2e spec asks-one-feed.spec.ts measures the columns in a real window;
// these pin the markup that produces them.

// asksMainClass is the class of page's <main data-nav-document>.
func asksMainClass(t *testing.T, page string) string {
	t.Helper()
	m := regexp.MustCompile(`<main[^>]*data-nav-document[^>]*class="([^"]*)"|<main[^>]*class="([^"]*)"[^>]*data-nav-document`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no <main data-nav-document> in:\n%.800s", page)
	}
	return m[1] + m[2]
}

// asksFeedAutoFill is the feed grid's column template, as written in its class.
const asksFeedAutoFill = "grid-cols-[repeat(auto-fill,minmax(min(340px,100%),1fr))]"

// TestTheAsksPageFillsTheWidth: the Asks page's column has no max-width step
// at all, its feed is the auto-fill grid, and the stalled rows are PART of
// that grid (no box of their own, so they flow into its columns rather than
// sitting in one cell). The control: another nav page drawn through the same
// writer keeps the ladder (xl:max-w-6xl). RED at origin/main: the Asks page's
// column was the ladder and its feed lg:grid-cols-2.
func TestTheAsksPageFillsTheWidth(t *testing.T) {
	ws := []mirror.Window{
		{Session: "main", ID: "@1", Index: 1, Active: true, Command: "claude", Claude: true, ClaudeSession: "0b1e5c2a-1111-4a4a-8b8b-000000000001",
			Status: mirror.StatusWaiting, StatusSince: 1792000001111},
	}
	m := &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, windows: ws}
	key, _ := stateWindowKey(ws[0])
	s, ts := attentionServer(t, m)
	ext := s.ext
	ext.Episodes = oneEpisodeStore{ep: sessionstate.Episode{ID: 7, Owner: 1, Kind: sessionstate.KindMirror, Key: key, Host: "ws",
		TmuxSession: "main", Window: "@1", Index: 1, State: sessionstate.StateStalled, OpenedAt: time.Now().Add(-5 * time.Minute)}}
	s.UseExtensions(ext)

	resp, page := mirrorGet(t, s, ts, attentionPath)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET the Asks page: %d\n%s", resp.StatusCode, page)
	}
	if cls := asksMainClass(t, page); strings.Contains(cls, "max-w-") || !strings.Contains(cls, "w-full") {
		t.Errorf("the Asks page's column is capped (%q): it must fill the width", cls)
	}
	feed := regexp.MustCompile(`<ul id="attention-items" class="([^"]*)"`).FindStringSubmatch(page)
	grid := regexp.MustCompile(`class="([^"]*)"[^>]*data-asks-feed-grid|data-asks-feed-grid[^>]*class="([^"]*)"`).FindStringSubmatch(page)
	gridCls := ""
	if feed != nil {
		gridCls = feed[1]
	}
	if grid != nil {
		// After the one-feed change the grid is the feed's wrapper.
		gridCls = grid[1] + grid[2]
	}
	if !strings.Contains(gridCls, asksFeedAutoFill) || strings.Contains(gridCls, "lg:grid-cols-2") {
		t.Errorf("the feed's grid is %q, want the auto-fill columns %q", gridCls, asksFeedAutoFill)
	}
	// Positive control: the stalled row is drawn at all.
	row := itemLi(t, page, "episode-7")
	if !strings.Contains(row, "data-attention-episode") {
		t.Fatalf("control: no stalled row drawn:\n%s", row)
	}
	for _, re := range []string{`<li class="([^"]*)" data-asks-episodes`, `<ul class="([^"]*)" aria-label="Stalled and waiting sessions"`} {
		got := regexp.MustCompile(re).FindStringSubmatch(page)
		if got == nil || got[1] != "contents" {
			t.Errorf("the stalled rows' wrapper (%s) is %v: it must be part of the grid (display: contents), not one cell", re, got)
		}
	}

	// The control: any other nav page keeps the column's ladder.
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/some-page", nil).WithContext(authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession}))
	s.writeNavDocument(rec, r, http.StatusOK, "Other", "", false, "<p>x</p>")
	if cls := asksMainClass(t, rec.Body.String()); !strings.Contains(cls, "xl:max-w-6xl") {
		t.Errorf("another nav page's column lost the ladder: %q", cls)
	}
}

// fullWidthPages is every function that writes a nav page with no column cap
// (navFull), and why. Each one's cards or rows flow into columns. A page joining or leaving without a line here fails
// TestTheFullWidthPagesAreEnumerated.
var fullWidthPages = map[string]string{
	"renderAsksPage":    "the Asks feed: cards in an auto-fill grid, as many columns as fit (operator decision)",
	"renderPagesList":   "the Pages list: its rows flow into one to four columns (ui.PagesRowsClass) (operator decision)",
	"renderAsksHistory": "the Asks History page: its Done feed is the same auto-fill grid of cards",
}

// TestTheFullWidthPagesAreEnumerated holds the set of functions passing
// navFull to writeNavDocument to fullWidthPages, both ways. RED at
// origin/main: nothing passed it (the Asks page had the ladder).
func TestTheFullWidthPagesAreEnumerated(t *testing.T) {
	got := map[string]bool{}
	calls := 0
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := c.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "writeNavDocument" {
					return true
				}
				calls++
				for _, a := range c.Args {
					if id, ok := a.(*ast.Ident); ok && id.Name == "navFull" {
						got[fd.Name.Name] = true
					}
				}
				return true
			})
		}
	}
	if calls < 20 {
		t.Fatalf("CONTROL: the scan saw %d writeNavDocument calls — it is not reading this package", calls)
	}
	for fn := range got {
		if _, ok := fullWidthPages[fn]; !ok {
			t.Errorf("%s draws its page with no column cap and fullWidthPages has no line for it", fn)
		}
	}
	for fn := range fullWidthPages {
		if !got[fn] {
			t.Errorf("fullWidthPages names %s, which does not pass navFull", fn)
		}
	}
}
