package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
)

// THE MENU OF A PAGE'S OWN VIEW (internal/pages shell_menu.go, internal/ui
// nav_frame.go) and the Pages list's width.

// TestThePageMenuIsTheOwnersFullViewsAlone: /pages/{id}/view names the
// sidebar's route in its menu button; the view framed in a session's panel
// (?embed=1) and a share link's shell, whatever its query, name neither.
func TestThePageMenuIsTheOwnersFullViewsAlone(t *testing.T) {
	f, _ := newSessionPageFixture(t)
	id := sessionPageFrom(t, f, f.owner, makerSID, "With a menu")
	view := "/pages/" + strconv.FormatInt(id, 10) + "/view"
	if b := f.get(t, view, f.ownerHdr()).Body.String(); !strings.Contains(b, `data-page-menu data-src="/ui/nav/frame"`) {
		t.Error("the owner's view has no menu button")
	}
	link := pages.LinkPath(f.liveLink(t, f.owner, id).Token)
	for path, hdr := range map[string]map[string]string{view + "?embed=1": f.ownerHdr(), link: nil, link + "?embed=0": f.ownerHdr()} {
		w := f.get(t, path, hdr)
		b := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(b, `<iframe id="page"`) {
			t.Fatalf("CONTROL: %s: %d, not a shell", path, w.Code)
		}
		for _, s := range []string{"data-page-menu", "/ui/nav", "sidebar"} {
			if strings.Contains(b, s) {
				t.Errorf("%s carries %q", path, s)
			}
		}
	}
}

// TestTheNavFrameIsForTheSignedInAndOnlyInAFrame: the sidebar's own document
// is served to a signed-in person, framed by muster's origin alone; signed out
// it is the sign-in's redirect with no sidebar in it, still framed by nobody;
// opened on its own it goes to the Pages screen.
func TestTheNavFrameIsForTheSignedInAndOnlyInAFrame(t *testing.T) {
	f, _ := newSessionPageFixture(t)
	hdr := func(dest string) map[string]string {
		h := map[string]string{"Sec-Fetch-Dest": dest, "Sec-Fetch-Mode": "navigate", "Accept": "text/html"}
		for k, v := range f.ownerHdr() {
			h[k] = v
		}
		return h
	}
	w := f.get(t, "/ui/nav/frame", hdr("iframe"))
	csp := w.Header().Get("Content-Security-Policy")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="sidebar-root"`) {
		t.Fatalf("signed in: %d", w.Code)
	}
	if !strings.Contains(csp, "frame-ancestors 'self';") || w.Header().Get("X-Frame-Options") != "SAMEORIGIN" || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Errorf("CSP %q XFO %q Cache-Control %q", csp, w.Header().Get("X-Frame-Options"), w.Header().Get("Cache-Control"))
	}

	w = f.get(t, "/ui/nav/frame", hdr("document"))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/pages" {
		t.Errorf("opened on its own: %d to %q, want 302 to /pages", w.Code, w.Header().Get("Location"))
	}

	w = f.get(t, "/ui/nav/frame", map[string]string{"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Mode": "navigate", "Accept": "text/html"})
	if w.Code == http.StatusOK || strings.Contains(w.Body.String(), "sidebar") {
		t.Errorf("signed out: %d, the sidebar in it: %v", w.Code, strings.Contains(w.Body.String(), "sidebar"))
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none';") {
		t.Errorf("signed out: CSP %q", w.Header().Get("Content-Security-Policy"))
	}
}

// TestThePagesListFillsTheWidth: the Pages list's column has no max-width
// step, its rows are the columns grid and its search box is capped (so the
// filters stay beside it); a page's own screen keeps the ladder.
func TestThePagesListFillsTheWidth(t *testing.T) {
	f, _ := newSessionPageFixture(t)
	id := sessionPageFrom(t, f, f.owner, makerSID, "Wide")
	list := f.get(t, "/pages", f.ownerHdr()).Body.String()
	if cls := asksMainClass(t, list); strings.Contains(cls, "max-w-") || !strings.Contains(cls, "w-full") {
		t.Errorf("the Pages list's column is capped: %q", cls)
	}
	for _, want := range []string{
		`<ul class="grid min-w-0 gap-x-8 lg:grid-cols-2 2xl:grid-cols-3 min-[2560px]:grid-cols-4 `,
		`<div class="relative flex min-w-0 flex-[1_1_14rem] items-center max-w-2xl"><label for="pages-search-q"`,
	} {
		if !strings.Contains(list, want) {
			t.Errorf("the Pages list lacks %q", want)
		}
	}
	if cls := asksMainClass(t, f.get(t, "/pages/"+strconv.FormatInt(id, 10), f.ownerHdr()).Body.String()); !strings.Contains(cls, "max-w-") {
		t.Errorf("CONTROL: a page's own screen lost its ladder: %q", cls)
	}
}
