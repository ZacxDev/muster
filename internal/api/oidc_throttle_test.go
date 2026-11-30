package api

import (
	"net/http"
	"net/url"
	"testing"
)

// TestFailedCallbacksAreCountedByTheSignInCounters: failed single sign-on
// callbacks count against the address as failed password sign-ins do (the
// shared sign-in counters, signin_limiter.go): past loginFailureLimit a FAILED
// one is answered 429 — and a correct one from the same address is still
// admitted, and another address is not held.
func TestFailedCallbacksAreCountedByTheSignInCounters(t *testing.T) {
	o := newOIDCFixture(t)
	o.addIDPUser("3001", "q@example.test", oidcRole)
	bad := func(ip string) int {
		return do(o.edge, "GET", OIDCCallbackPath+"?state=nothing&code=x", nil, fromIP(ip)).Code
	}
	for i := 0; i < loginFailureLimit; i++ {
		if c := bad("192.0.2.40"); c != http.StatusBadRequest {
			t.Fatalf("failure %d: %d, want 400", i+1, c)
		}
	}
	if c := bad("192.0.2.40"); c != http.StatusTooManyRequests {
		t.Fatalf("a failure past the limit: %d, want 429", c)
	}
	if c := bad("192.0.2.41"); c != http.StatusBadRequest {
		t.Fatalf("another address: %d, want 400", c)
	}
	started := o.start(t, fromIP("192.0.2.40"))
	if w := o.callback(t, started, "3001", fromIP("192.0.2.40")); w.Code != http.StatusSeeOther {
		t.Fatalf("a correct callback from the held address: %d %s; want it admitted", w.Code, w.Body.String())
	}
}

// TestTheRedirectURIIsThePublicURLsNotTheRequestsHost: the authorization
// request names the configured callback whatever Host and X-Forwarded-*
// headers the start arrived with.
func TestTheRedirectURIIsThePublicURLsNotTheRequestsHost(t *testing.T) {
	o := newOIDCFixture(t)
	w := o.start(t, func(r *http.Request) {
		r.Host = "attacker.example.test"
		r.Header.Set("X-Forwarded-Host", "attacker.example.test")
		r.Header.Set("X-Forwarded-Proto", "http")
	})
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Query().Get("redirect_uri"); got != oidcCallbackURL {
		t.Fatalf("redirect_uri = %q, want %q", got, oidcCallbackURL)
	}
}
