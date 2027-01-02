package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
)

// TestWhichAddressesNameAPageHere: any address of this server under /pages/ or
// /s/ is a page's, however it is spelled, and the plain form alone is exact;
// one that names no page that can be told is still a page's (noPage). Never
// another host's, however alike.
func TestWhichAddressesNameAPageHere(t *testing.T) {
	s := &Server{ext: Extensions{PublicURL: "https://muster.example.test", PagesPublicURL: "https://pages.example.test/m/"}}
	const here = "https://muster.example.test"
	tok := strings.Repeat("t", 43)
	twelve, shared := pages.PageRef{ID: 12}, pages.PageRef{Token: tok}
	exact := map[string]pages.PageRef{"/pages/12/view": twelve, "/pages/12": twelve, "/pages/12/preview": twelve, here + "/pages/12/view": twelve,
		"HTTP://Muster.Example.test:80/pages/12/view": twelve, "/s/" + tok: shared, here + "/s/" + tok: shared, "https://pages.example.test/m/s/" + tok: shared,
		// The host as a browser would look it up.
		"https://muster.example.test./pages/12/view":     twelve,
		"https://muster%2Eexample.test/pages/12/view":    twelve,
		"https://muster.example.test:0443/pages/12/view": twelve,
		"https://ｍuster.example.test/pages/12/view":      twelve,
		"https://pages.example.test//m/s/" + tok:         shared}
	loose := map[string]pages.PageRef{
		"/pages/12/view?v=3": twelve, "/pages/12/view#part": twelve, "/pages/12/view#%zz": twelve, "/pages/%31%32/view": twelve, "/pages/12/view/": twelve,
		"/pages/012/view": twelve, "/pages/+12/view": twelve, "/pages//12/view": twelve, "//muster.example.test/pages/12/view": twelve, `/\muster.example.test/pages/12/view`: twelve, "//pages.example.test/m/s/" + tok: shared, "/pages/./12/view": twelve, "/pages/x/../12/view": twelve,
		"/tasks/../pages/12/view": twelve, "/Pages/12/view": twelve, "/pages/12/versions/3/content": twelve, "/pages\\12\\view": twelve,
		here + `/pages/12/view>`: twelve, here + `/pages/12/view"`: twelve, here + `/pages/12>`: twelve, here + "/pages/12/view%zz": twelve,
		"https://a:b@muster.example.test/pages/12/view": twelve, "https:////muster.example.test/pages/12/view": twelve, "/s/" + tok + "/content": shared, "/s/" + tok + ">": shared, "/s//" + tok: shared, "/pages/0/view": noPage, "/pages/-12/view": noPage, "/pages/99999999999999999999/view": noPage, "/pages/twelve": noPage, "/pages/12abc": noPage,
		"/s/short": noPage, "/s/" + tok + "t": noPage,
	}
	for addr, want := range exact {
		if ref, plain, ok := s.pageRef(addr); !ok || !plain || ref != want {
			t.Errorf("%s: %+v exact=%v ok=%v, want %+v exactly", addr, ref, plain, ok, want)
		}
	}
	for addr, want := range loose {
		if ref, plain, ok := s.pageRef(addr); !ok || plain || ref != want {
			t.Errorf("%s: %+v exact=%v ok=%v, want %+v, not exact", addr, ref, plain, ok, want)
		}
	}
	for _, addr := range []string{"", "/", "/pages", "/pages/", "/s/", "/tasks/12", "/pagesx/12", "//example.com/pages/12/view", "https://muster.example.test.evil.test/pages/12",
		"https://muster.example.test@evil.test/pages/12", here + ":8443/pages/12/view", "https://example.com/pages/12/view", "javascript://muster.example.test/pages/12/view",
		"https://pages.example.test/s/" + tok, "mailto:a@muster.example.test/pages/12"} {
		if ref, _, ok := s.pageRef(addr); ok {
			t.Errorf("%q names page %+v", addr, ref)
		}
	}
	// A server that was never told its address has no absolute one.
	if _, _, ok := (&Server{}).pageRef(here + "/pages/12/view"); ok {
		t.Error("an absolute address was taken with none configured")
	}
}
