package api

import (
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/sessionshare"
)

// TestTheSessionLinkDoorOpensExactlyItsRoutes is the anonymous link
// principal's route LEDGER: the routes it reaches are exactly
// sessionLinkRoutes, which must equal (a) every registered route under the
// link prefix (routes.golden) and (b) the principal walk's ledger for the
// door (routeVias), which TestEveryAuthenticatedRouteAttachesAPrincipal drives
// with a real link and TestTheBrowserListenerServesOnlyItsAllowlist on both
// listeners. A route added to or removed from any of the three, without the
// others, fails here: the set may neither grow nor shrink unnoticed.
//
// The pinned list is literal (not derived from the table it checks), so a
// change to it is a reviewed decision.
func TestTheSessionLinkDoorOpensExactlyItsRoutes(t *testing.T) {
	want := []string{
		"GET /w/{token}",
		"GET /w/{token}/subagent",
		"GET /w/{token}/terminal/ws",
		"GET /w/{token}/watch",
		"GET /w/{token}/ws",
		"POST /w/{token}/preview-handoff",
	}
	keys := func(m map[string]string) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	if got := keys(sessionLinkRoutes); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sessionLinkRoutes is\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	var golden []string
	for _, r := range readGolden(t) {
		if strings.HasPrefix(patternPath(r), sessionshare.Prefix) {
			golden = append(golden, r)
		}
	}
	sort.Strings(golden)
	// POSITIVE CONTROL: a scan of the golden that matched nothing would make
	// the comparison below pass against an empty want.
	if len(golden) == 0 {
		t.Fatalf("no route under %s in the golden: the scan is wired to nothing", sessionshare.Prefix)
	}
	if strings.Join(golden, "\n") != strings.Join(want, "\n") {
		t.Errorf("the routes registered under %s are\n  %s\nwant\n  %s", sessionshare.Prefix, strings.Join(golden, "\n  "), strings.Join(want, "\n  "))
	}
	vias := append([]string(nil), routeVias[authz.ViaSessionLink]...)
	sort.Strings(vias)
	if strings.Join(vias, "\n") != strings.Join(want, "\n") {
		t.Errorf("routeVias[session-link] is\n  %s\nwant\n  %s", strings.Join(vias, "\n  "), strings.Join(want, "\n  "))
	}
	// No other door's ledger names a link route: only the link opens them.
	for via, rs := range routeVias {
		if via == authz.ViaSessionLink {
			continue
		}
		for _, r := range rs {
			if strings.HasPrefix(patternPath(r), sessionshare.Prefix) {
				t.Errorf("door %s also opens %s", via, r)
			}
		}
	}
}
