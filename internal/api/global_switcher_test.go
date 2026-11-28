package api

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/ui"
)

// barCounts is how many switcher bars a page draws, and how many of them are
// the global one (its fixed container) and its reserved room.
func barCounts(page string) (bars, global, rooms int) {
	return strings.Count(page, `<nav id="`+ui.SwitcherID+`"`), strings.Count(page, `id="global-switcher"`),
		strings.Count(page, `data-switcher-room="fixed"`)
}

// TestTheGlobalBarIsOnEveryNavPageAndOnceOnSessionPages, through the real
// routes: every sidebar page that is not a session page — the shell's tabs,
// the Account and Features pages, the Officers page (here its "none on this
// server" answer, a nav page too), a task's 404 — draws the switcher bar ONCE,
// as the global bar pinned to the window's foot, its room reserved, linking
// the viewer's sessions; a session page (an agent's chat page, its Terminal
// view, a mirrored window's Rendered view and Terminal view) draws its OWN bar
// once and no global one; the sign-in page draws none.
func TestTheGlobalBarIsOnEveryNavPageAndOnceOnSessionPages(t *testing.T) {
	s, ts := queueServer(t, queueMirror(), &memQueue{}, &turnGateway{})
	s.ext.Recents = &memRecents{}
	view := ui.MirrorRef{Host: "ws", Session: "main", Window: "@1"}
	for _, tc := range []struct {
		path   string
		code   int
		global bool
	}{
		{"/tasks", 200, true},
		{"/connectors", 200, true},
		{"/tasks?new=1", 200, true},
		{"/account", 200, true},
		{"/account/features", 200, true},
		{"/officers", 404, true},
		{"/agents/keen-wren?session=41", 200, false},
		{"/agents/keen-wren/terminal", 200, false},
		{view.ViewPath(), 200, false},
		{view.TerminalPath(), 200, false},
	} {
		resp, page := mirrorGet(t, s, ts, tc.path)
		if resp.StatusCode != tc.code {
			t.Errorf("GET %s = %d, want %d", tc.path, resp.StatusCode, tc.code)
			continue
		}
		bars, global, rooms := barCounts(page)
		if bars != 1 {
			t.Errorf("GET %s draws %d switcher bars, want exactly 1", tc.path, bars)
		}
		want := map[bool]int{true: 1, false: 0}[tc.global]
		if global != want || rooms != want {
			t.Errorf("GET %s: %d global bar(s), %d room(s), want %d of each", tc.path, global, rooms, want)
		}
		if tc.global && global == 1 && !strings.Contains(page[strings.Index(page, `id="global-switcher"`):], `href="/agents/keen-wren"`) {
			t.Errorf("GET %s: the global bar links no session", tc.path)
		}
	}

	// The service worker's offline copy of the shell is kept and shown later:
	// no bar of rows that were recent when it was fetched.
	if _, page := mirrorGet(t, s, ts, "/?shell=1"); strings.Contains(page, `id="global-switcher"`) {
		t.Error("the offline shell copy draws the global bar")
	}
	// No signed-in viewer, no bar: the sign-in page.
	resp, err := http.Get(ts.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "<form") {
		t.Fatalf("GET /login = %d (positive control: the sign-in form): %.200s", resp.StatusCode, b)
	}
	if bars, global, _ := barCounts(string(b)); bars != 0 || global != 0 {
		t.Errorf("the sign-in page draws %d bar(s), %d global", bars, global)
	}
}
