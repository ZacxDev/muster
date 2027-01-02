package ui

import (
	"regexp"
	"strings"
	"testing"
)

// TestTheSidebarsOwnDocument: NavFramePage is the app's sidebar as an overlay,
// marked at the page's entry, opening itself (the early tap initPage takes),
// with every link going to the top window, over a transparent ground — and
// nothing in it that hears a window message, which the page's own sandboxed
// script could send it.
func TestTheSidebarsOwnDocument(t *testing.T) {
	feat := featuresAllOn
	feat.Pages = true
	src := documentSource(t, NavFramePage(feat, NavPages))
	for what, want := range map[string]string{
		"links to the top window":  `<base target="_top">`,
		"the palette's window":     `window.musterNavTop = window.top;`,
		"the palette asks for it":  `(window.musterNavTop || window).location.assign(href);`,
		"a transparent ground":     `html,body{background:transparent}`,
		"an overlay at any width":  `data-overlay=""`,
		"the backdrop":             `id="sidebar-backdrop"`,
		"a hidden opener, pressed": ` data-nav-early-tap=""`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("%s: the document lacks %q", what, want)
		}
	}
	if btn := openTagByID(t, src, "sidebar-open"); !strings.Contains(btn, ` hidden=""`) || !strings.Contains(btn, ` data-nav-early-tap=""`) {
		t.Errorf("the opener is not hidden and pressed: %s", btn)
	}
	nav := sidebarPanel(t, src)
	if link := openTagByID(t, nav, "sidebar-pages"); !strings.Contains(link, `aria-current="page"`) || strings.Count(nav, `aria-current="page"`) != 1 {
		t.Errorf("Pages is not the one entry marked: %s", link)
	}
	// An in-page link would leave for this document at the top window.
	if m := regexp.MustCompile(`<a [^>]*href="#[^"]*"`).FindString(src); m != "" {
		t.Errorf("an in-page link under <base target=_top>: %s", m)
	}
	if m := regexp.MustCompile(`addEventListener\(\s*['"]message['"]|window\.onmessage`).FindString(src); m != "" {
		t.Errorf("the document listens for messages: %s", m)
	}
}
