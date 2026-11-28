package api

import (
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
)

// TestTheGlobalBarIsOnTheAsksAndPagesScreensAndNotOnAPage, against a real
// Postgres: the Asks page and the owner's Pages screens (the list and a page's
// detail) are sidebar pages, so each draws the switcher bar once — the global
// one, its room reserved, linking the owner's agent. The page ITSELF — the
// public share link (/s/{token}) a stranger opens and the owner's own view of
// it (/pages/{id}/view) — is the pages shell, with no sidebar: no bar, even
// with the owner's cookie on the share link.
func TestTheGlobalBarIsOnTheAsksAndPagesScreensAndNotOnAPage(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Bar page", `[{"type":"markdown","text":"bar-canary"}]`)
	sid := strconv.FormatInt(id, 10)
	link := f.liveLink(t, f.owner, id)
	agentHref := `href="/agents/` + f.agent.Name + `"`

	for _, path := range []string{"/attention", "/pages", "/pages/" + sid} {
		w := f.get(t, path, f.ownerHdr())
		page := w.Body.String()
		if w.Code != 200 {
			t.Errorf("GET %s = %d", path, w.Code)
			continue
		}
		bars, global, rooms := barCounts(page)
		if bars != 1 || global != 1 || rooms != 1 {
			t.Errorf("GET %s: %d bar(s), %d global, %d room(s), want 1 of each", path, bars, global, rooms)
			continue
		}
		if !strings.Contains(page[strings.Index(page, `id="global-switcher"`):], agentHref) {
			t.Errorf("GET %s: the global bar does not link the owner's agent", path)
		}
	}

	for _, tc := range []struct {
		path string
		hdr  map[string]string
	}{
		{pages.LinkPath(link.Token), nil},
		{pages.LinkPath(link.Token), f.ownerHdr()},
		{"/pages/" + sid + "/view", f.ownerHdr()},
	} {
		w := f.get(t, tc.path, tc.hdr)
		page := w.Body.String()
		// Positive control: it is the page's shell, which frames the content.
		if w.Code != 200 || !strings.Contains(page, "<iframe") {
			t.Errorf("GET %s (cookie %v) = %d, not the page's shell: %.200s", tc.path, tc.hdr != nil, w.Code, page)
			continue
		}
		if bars, global, _ := barCounts(page); bars != 0 || global != 0 {
			t.Errorf("GET %s (cookie %v): %d bar(s), %d global, want none", tc.path, tc.hdr != nil, bars, global)
		}
	}
}
