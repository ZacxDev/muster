package server

import (
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestACDNFrontedBrowserListenerBelievesItsHeaderThereOnly: the shape a
// deployment whose public door lands on the browser listener runs — gotrue
// mode, a browser listener, one proxy address trusted, CF-Connecting-IP —
// loaded by loadConfig and assembled by buildApp, so the policy, the listeners
// and their marks are the server's own. httptest's TCP peer (192.0.2.1) is the
// trusted proxy.
//
// The resolved address is read where the server writes it:
//   - the browser listener's refusal of GET /readyz logs the client it refused
//     ("from <address>"): the header's client there;
//   - the main port logs that it ignored the trusted proxy's header, and the
//     peer is the client (the connect port: TestTheConnectPortIgnoresATrustedPeersHeader).
func TestACDNFrontedBrowserListenerBelievesItsHeaderThereOnly(t *testing.T) {
	env := map[string]string{
		envAuthMode: "gotrue", envGoTrueURL: "http://gotrue.example.test:9999", envGoTrueSecret: strings.Repeat("s", 40),
		envBrowserPort: "8106", envTrustedProxies: "192.0.2.1/32", envClientIPHeader: "CF-Connecting-IP",
	}
	loaded, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	cfg := testConfig()
	cfg.AuthMode, cfg.GoTrueURL, cfg.GoTrueSecret = loaded.AuthMode, loaded.GoTrueURL, loaded.GoTrueSecret
	cfg.ClientAddr = loaded.ClientAddr
	cfg.ConnectorEncKey = make([]byte, 32)
	cfg.ConnectPort = freePort(t)
	cfg.BrowserPort = freePort(t) // loadConfig read 8106; the test binds a free one
	logs := &syncBuf{}
	a, err := buildApp(context.Background(), cfg, log.New(logs, "", 0))
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	t.Cleanup(a.Close)
	if a.browser == nil {
		t.Fatal("instrument: the browser listener was not built")
	}
	if loaded.BrowserPort != 8106 {
		t.Fatalf("instrument: loadConfig read %s as %d", envBrowserPort, loaded.BrowserPort)
	}
	get := func(h http.Handler, path string) {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("CF-Connecting-IP", "198.51.100.7")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}

	get(a.browser.Handler, "/readyz")
	if !strings.Contains(logs.String(), "refusing GET /readyz from 198.51.100.7:") {
		t.Fatalf("browser listener: the CDN's client was not the address (want the refusal logged from 198.51.100.7):\n%s", logs)
	}
	if strings.Contains(logs.String(), "refusing GET /readyz from 192.0.2.1:") {
		t.Fatalf("browser listener: the proxy, not its client, was the address:\n%s", logs)
	}
	get(a.http.Handler, "/health")
	if !strings.Contains(logs.String(), "ignored CF-Connecting-IP from trusted proxy 192.0.2.1: this listener is not a public listener") {
		t.Errorf("main port: the trusted proxy's header was not ignored there (the peer is the client):\n%s", logs)
	}
	if !strings.Contains(logs.String(), "TRUSTED PROXIES on the public listeners only (browser, public pages") {
		t.Errorf("banner: the boot line does not say where the header is believed:\n%s", logs)
	}
}
