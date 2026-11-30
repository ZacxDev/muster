package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/clientaddr"
)

// TestACDNFrontedBrowserListenerBelievesItsHeaderThereOnly: gotrue mode,
// MUSTER_BROWSER_PORT=8106, one proxy address trusted, CF-Connecting-IP — the
// shape a deployment whose public door lands on the browser listener runs.
func TestACDNFrontedBrowserListenerBelievesItsHeaderThereOnly(t *testing.T) {
	env := map[string]string{
		envAuthMode: "gotrue", envGoTrueURL: "http://gotrue.example.test:9999", envGoTrueSecret: strings.Repeat("s", 40),
		envBrowserPort: "8106", envTrustedProxies: "192.0.2.1/32", envClientIPHeader: "CF-Connecting-IP",
	}
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	p := cfg.clientAddrPolicy()
	if !p.PublicListenersOnly() {
		t.Fatalf("with %s set the policy believes the header on every listener", envBrowserPort)
	}
	var got string
	probe := p.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = clientaddr.Of(r) }))
	for _, c := range []struct {
		name string
		h    http.Handler
		want string
	}{
		{"browser listener (8106)", clientaddr.PublicListener(probe), "198.51.100.7"},
		{"main port", probe, "192.0.2.1"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/login", nil)
		r.RemoteAddr = "192.0.2.1:41234"
		r.Header.Set("CF-Connecting-IP", "198.51.100.7")
		got = ""
		c.h.ServeHTTP(httptest.NewRecorder(), r)
		if got != c.want {
			t.Errorf("%s: client address %q, want %q", c.name, got, c.want)
		}
	}
	// Control: without a browser listener the policy is the one listener's.
	delete(env, envBrowserPort)
	env[envAuthMode] = ""
	cfg, err = loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.clientAddrPolicy().PublicListenersOnly() {
		t.Fatalf("with no %s the header is believed on no listener", envBrowserPort)
	}
}
