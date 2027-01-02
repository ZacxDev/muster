package pages

import (
	"net/http"
	"strings"
	"testing"
)

const menuRoute = "/ui/nav/frame"

func menuShell(owner, embed bool, src string) string {
	v := ShellView{Title: "Plan", BrandName: "Acme", BrandLogo: "/brand/logo", FrameSrc: "/c", Base: "/b", Nonce: "N", Embed: embed}
	if owner {
		v.Owner = &OwnerChrome{PageID: 7, Version: 1, DetailHref: "/pages/7", MenuSrc: src}
	}
	return Shell(v)
}

// TestOnlyTheOwnersFullViewHasTheMenu: the owner's header STARTS with the
// menu button, before the logo; the view framed in a session's panel, one
// given no route, and a link's shell carry no trace of it — not the button,
// its script or style, nor the route's address.
func TestOnlyTheOwnersFullViewHasTheMenu(t *testing.T) {
	full := menuShell(true, false, menuRoute)
	want := `<header data-page-brand><button type="button" class="mn" data-page-menu data-src="/ui/nav/frame" aria-label="Open menu" title="Menu" aria-expanded="false">`
	if !strings.Contains(full, want) {
		t.Errorf("the owner's header does not start with the menu button")
	}
	traces := []string{"data-page-menu", "/ui/nav", ".mn", "sidebar-root"}
	for _, s := range traces {
		if !strings.Contains(full, s) {
			t.Errorf("CONTROL: the owner's view has no %q", s)
		}
	}
	for name, doc := range map[string]string{
		"embedded":        menuShell(true, true, menuRoute),
		"given no route":  menuShell(true, false, ""),
		"a link's viewer": menuShell(false, false, ""),
	} {
		for _, s := range traces {
			if strings.Contains(doc, s) {
				t.Errorf("%s: the shell carries %q", name, s)
			}
		}
	}
}

// TestTheMenuWidensNothing: the menu needs nothing the shell's policy does not
// already give (a frame of muster's own origin), and its script passes no
// message: it neither listens for one nor sends one, so the page's sandboxed
// script has nothing to answer or forge.
func TestTheMenuWidensNothing(t *testing.T) {
	h := http.Header{}
	SetShellHeaders(h, "N")
	if got, want := h.Get("Content-Security-Policy"), "default-src 'none'; script-src 'nonce-N'; style-src 'unsafe-inline'; img-src 'self'; frame-src 'self'; "+
		"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"; got != want {
		t.Errorf("the shell's policy is %q, want %q", got, want)
	}
	if strings.Contains(menuScript, "essage") {
		t.Error("the menu's script passes messages")
	}
	if n := strings.Count(menuShell(true, false, menuRoute), "<script"); n != 1 {
		t.Errorf("the shell has %d scripts, want its one", n)
	}
}

// TestClosingTheMenuRestartsTheSendBarsQuietWindow: the menu covers the "Send
// as you?" bar, so its closing is the bar's opening again: the shell hands the
// menu its guard, and the menu calls it.
func TestClosingTheMenuRestartsTheSendBarsQuietWindow(t *testing.T) {
	if !strings.Contains(ShellScript("/b", true, true), "\nwindow.__musterGuard=guard;\n") {
		t.Error("the shell does not hand on the bar's guard")
	}
	i, j := strings.Index(menuScript, "function hide(){"), strings.Index(menuScript, "function sync(){")
	if i < 0 || j < i || !strings.Contains(menuScript[i:j], "window.__musterGuard();") {
		t.Error("closing the menu does not restart the bar's quiet window")
	}
}
