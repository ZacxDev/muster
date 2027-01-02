package api

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/ui"
)

// signInRoute is the sign-in family of routes: signing in, out, claiming,
// resetting, an invite, a single sign-on round trip. Not /admin/…: those are
// an admin's pages about other people's sign-ins.
var signInRoute = regexp.MustCompile(`^/(login|logout|auth|invite)(/|$)|^/account/oidc/`)

// termBackAuthCovers is the back arrow's rule (ui termBackScript's auth()):
// a path ending in "/" is a prefix; any other is that page and those under it.
func termBackAuthCovers(path string) bool {
	for _, a := range ui.TermBackAuthPaths {
		if strings.HasSuffix(a, "/") {
			if strings.HasPrefix(path, a) {
				return true
			}
		} else if path == a || strings.HasPrefix(path, a+"/") {
			return true
		}
	}
	return false
}

// TestTermBackAuthPathsCoverTheSignInRoutes: the terminal's back arrow never
// goes back to a sign-in page (ui.TermBackAuthPaths). The set is held to the
// registered routes both ways: every sign-in route is covered, and every entry
// names a route that exists — so a new sign-in page, or a renamed one, fails
// here instead of becoming a Back target.
func TestTermBackAuthPathsCoverTheSignInRoutes(t *testing.T) {
	b, err := os.ReadFile("testdata/routes.golden")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, l := range strings.Split(string(b), "\n") {
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if _, p, ok := strings.Cut(l, " "); ok {
			paths = append(paths, p)
		}
	}
	signIn := 0
	for _, p := range paths {
		if signInRoute.MatchString(p) {
			signIn++
			if !termBackAuthCovers(p) {
				t.Errorf("the sign-in route %s is not in ui.TermBackAuthPaths: Back could land on it", p)
			}
		}
	}
	// Control: the family is found (a golden whose format moved would read none).
	if signIn < 10 {
		t.Fatalf("CONTROL: only %d sign-in routes read from routes.golden", signIn)
	}
	for _, a := range ui.TermBackAuthPaths {
		used := false
		for _, p := range paths {
			if termBackAuthCovers(p) && (p == a || strings.HasPrefix(p, strings.TrimSuffix(a, "/"))) {
				used = true
				break
			}
		}
		if !used {
			t.Errorf("ui.TermBackAuthPaths names %s, which no route is", a)
		}
	}
	// The rule itself: a page, its sub-pages, and nothing that merely starts
	// with the same letters.
	for p, want := range map[string]bool{"/login": true, "/login/app/status": true, "/loginx": false, "/auth/qr": true, "/mirror/view": false, "/admin/invites": false} {
		if got := termBackAuthCovers(p); got != want {
			t.Errorf("%s covered = %v, want %v", p, got, want)
		}
	}
}
