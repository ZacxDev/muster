package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
)

// TestWhichAddressesNameAPageHere: a path of this server's, or either of its
// configured addresses; never another host's, however alike.
func TestWhichAddressesNameAPageHere(t *testing.T) {
	s := &Server{ext: Extensions{PublicURL: "https://muster.example.test", PagesPublicURL: "https://pages.example.test/m/"}}
	tok := strings.Repeat("t", 43)
	twelve, shared := pages.PageRef{ID: 12}, pages.PageRef{Token: tok}
	for addr, want := range map[string]struct {
		ref       pages.PageRef
		exact, ok bool
	}{
		"/pages/12/view":                                 {twelve, true, true},
		"/pages/12":                                      {twelve, true, true},
		"/pages/12/preview":                              {twelve, true, true},
		"/pages/%31%32/view":                             {twelve, true, true},
		"/pages/12/view?v=3":                             {twelve, false, true},
		"/pages/12/view#part":                            {twelve, false, true},
		"https://muster.example.test/pages/12/view":      {twelve, true, true},
		"HTTP://Muster.Example.test:80/pages/12/view":    {twelve, true, true},
		"/s/" + tok:                                      {shared, true, true},
		"https://pages.example.test/m/s/" + tok:          {shared, true, true},
		"https://muster.example.test/s/" + tok:           {shared, true, true},
		"/pages/0/view":                                  {},
		"/pages/012/view":                                {},
		"/pages/99999999999999999999/view":               {},
		"/pages/12/versions/3/content":                   {},
		"/pages":                                         {},
		"/s/short":                                       {},
		"/s/" + tok + "/content":                         {},
		"//muster.example.test/pages/12/view":            {},
		"https://muster.example.test.evil.test/pages/12": {},
		"https://a@muster.example.test/pages/12/view":    {},
		"https://muster.example.test:8443/pages/12/view": {},
		"https://example.com/pages/12/view":              {},
		"javascript://muster.example.test/pages/12/view": {},
		"https://pages.example.test/s/" + tok:            {},
	} {
		ref, exact, ok := s.pageRef(addr)
		if ok != want.ok || (ok && (ref != want.ref || exact != want.exact)) {
			t.Errorf("%s: %+v exact=%v ok=%v, want %+v", addr, ref, exact, ok, want)
		}
	}
	// A server that was never told its address has no absolute one.
	if _, _, ok := (&Server{}).pageRef("https://muster.example.test/pages/12/view"); ok {
		t.Error("an absolute address was taken with none configured")
	}
}
