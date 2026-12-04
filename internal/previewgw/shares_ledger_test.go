package previewgw

import (
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/preview/wire"
)

// shareReachable is the gateway's route LEDGER for a session share's holder:
// every route a share's page token or share cookie is served, and what the
// share's role may do there. TestTheShareRoutesAreExactlyThese pins the set
// (literal, grows or shrinks → red) and walks w. as a read share: anything off
// it is refused.
var shareReachable = map[string]string{
	"GET w." + enterPath:  "redeem the share's hand-off: the page, bound to the share",
	"GET w." + listPath:   "the share's window: open previews (and, full only, offers)",
	"POST w." + openPath:  "open an open preview (both roles); open an offer (full only)",
	"POST w." + closePath: "close a preview (full only)",
	"GET p-." + enterPath: "spend a share's entry code: sets the share cookie, never the owner's",
	"GET p-." + checkPath: "the cookie check before the app",
	"ANY p-./*":           "the app, proxied (any method, WebSockets), while the share is live and on its window",
}

func TestTheShareRoutesAreExactlyThese(t *testing.T) {
	want := []string{"ANY p-./*", "GET p-./__muster/check", "GET p-./__muster/enter", "GET w./__muster/enter", "GET w./__muster/list",
		"POST w./__muster/close", "POST w./__muster/open"}
	var got []string
	for k := range shareReachable {
		got = append(got, k)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("shareReachable is %v; want %v", got, want)
	}
	e := newGW(t, gwOpts{})
	e.hostWithOffers(t, wire.Listener{Port: 5173, Process: "vite", Window: "@1"})
	tok := e.shareSession(t, "@1", 46, ShareRead, e.clock.Now().Add(time.Hour))
	for _, p := range []string{"/__muster/share/x", "/__muster/admin", "/__muster/list/extra", "/__muster/enter/x"} {
		if a := e.do(t, http.MethodGet, webHost(), p, bearer(tok), ""); a.status != http.StatusNotFound {
			t.Errorf("a share's page token on w.%s: HTTP %d; want 404", p, a.status)
		}
	}
	if a := e.do(t, http.MethodGet, webHost(), listPath, bearer(tok), ""); a.status != http.StatusOK {
		t.Errorf("CONTROL: the share's list: HTTP %d", a.status)
	}
}
