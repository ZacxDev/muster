package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// 🔴 WITH A BROWSER LISTENER, THE CLIENT-ADDRESS HEADER IS BELIEVED ON IT AND ON
// NO OTHER LISTENER. A deployment that fronts the browser listener with a proxy
// trusts the proxy's range (often a whole pod CIDR), and every other pod in it
// can reach the main and connect ports: there a spoofed header must not choose
// the address a per-address limit counts or an audit row records.
//
// These drive the app buildApp assembles (loadConfig's policy through
// config.clientAddrPolicy into every listener's Handler), and observe the
// resolved address the way an attacker meets it: the operator-password
// sign-in's per-ADDRESS failure limit (api/known_device.go, 10 a minute) and
// the line it logs naming the address. httptest's TCP peer is 192.0.2.1, inside
// the trusted range.

const (
	listenerTestTrusted = "192.0.2.0/24"
	listenerTestPeer    = "192.0.2.1"
)

// buildListenerApp is the app with the trusted range and CF-Connecting-IP, the
// connect listener, and a browser listener when browser is true.
func buildListenerApp(t *testing.T, browser bool) (*app, *syncBuf) {
	t.Helper()
	loaded, err := loadConfig(func(k string) string {
		switch k {
		case envTrustedProxies:
			return listenerTestTrusted
		case envClientIPHeader:
			return "CF-Connecting-IP"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	cfg := testConfig()
	cfg.ClientAddr = loaded.ClientAddr
	cfg.ConnectorEncKey = make([]byte, 32)
	cfg.ConnectPort = freePort(t)
	if browser {
		cfg.BrowserPort = freePort(t)
	}
	buf := &syncBuf{}
	a, err := buildApp(context.Background(), cfg, log.New(buf, "", 0))
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	t.Cleanup(a.Close)
	if (a.browser != nil) != browser || a.connect == nil {
		t.Fatalf("instrument: browser listener built %v, want %v; connect built %v", a.browser != nil, browser, a.connect != nil)
	}
	return a, buf
}

// failSignIn posts a wrong operator password with CF-Connecting-IP: addr.
func failSignIn(t *testing.T, h http.Handler, addr string) int {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"password": {"not-the-password"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("CF-Connecting-IP", addr)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec.Code
}

// addressRefusal is the line passwordGate logs when an address is past its limit.
func addressRefusal(addr string) string {
	return "login: refused an operator-password attempt from " + addr + " with no known device: its address's failure count"
}

// spoofed sends 11 failures, each under a different CF-Connecting-IP.
func spoofed(t *testing.T, h http.Handler) {
	for i := 1; i <= 11; i++ {
		failSignIn(t, h, fmt.Sprintf("198.51.100.%d", i))
	}
}

func TestTheMainPortCountsATrustedPeerItselfWhateverItsHeaderSays(t *testing.T) {
	a, logs := buildListenerApp(t, true)
	spoofed(t, a.http.Handler)
	if !strings.Contains(logs.String(), addressRefusal(listenerTestPeer)) {
		t.Fatalf("main port, with a browser listener: 11 failed sign-ins from trusted peer %s under 11 spoofed "+
			"CF-Connecting-IP values were never refused per address, so the header chose the address; want the "+
			"peer counted:\n%s", listenerTestPeer, logs)
	}
	if strings.Contains(logs.String(), "attempt from 198.51.100.") {
		t.Fatalf("main port: a spoofed address reached the limit's log:\n%s", logs)
	}
	if !strings.Contains(logs.String(), "ignored CF-Connecting-IP from trusted proxy "+listenerTestPeer+": this listener is not the browser listener") {
		t.Errorf("main port: no line saying the header was ignored on this listener:\n%s", logs)
	}
}

func TestTheConnectPortIgnoresATrustedPeersHeader(t *testing.T) {
	a, logs := buildListenerApp(t, true)
	r := httptest.NewRequest(http.MethodGet, "/health", nil)
	r.Header.Set("CF-Connecting-IP", "198.51.100.7")
	a.connect.Handler.ServeHTTP(httptest.NewRecorder(), r)
	if !strings.Contains(logs.String(), "ignored CF-Connecting-IP from trusted proxy "+listenerTestPeer+": this listener is not the browser listener") {
		t.Fatalf("connect port: the trusted peer's header was not refused there:\n%s", logs)
	}
}

func TestTheBrowserListenerBelievesATrustedPeersHeader(t *testing.T) {
	a, logs := buildListenerApp(t, true)
	// Each spoofed address is its own client: none reaches the per-address limit…
	spoofed(t, a.browser.Handler)
	if strings.Contains(logs.String(), "its address's failure count") {
		t.Fatalf("browser listener: distinct CF-Connecting-IP values from the trusted proxy were counted as one "+
			"address; the header must name each client there:\n%s", logs)
	}
	// …and one address, eleven times, does, under the header's address.
	for i := 0; i < 11; i++ {
		failSignIn(t, a.browser.Handler, "203.0.113.9")
	}
	if !strings.Contains(logs.String(), addressRefusal("203.0.113.9")) {
		t.Fatalf("browser listener: the header's client was not the address counted:\n%s", logs)
	}
	if !strings.Contains(logs.String(), "TRUSTED PROXIES on the browser listener only") {
		t.Errorf("banner: the boot line does not say the header is believed on the browser listener only:\n%s", logs)
	}
}

// TestWithNoBrowserListenerTheOneListenerBelievesTheHeader: password mode with a
// single port keeps the behaviour it had (that listener is the only door).
func TestWithNoBrowserListenerTheOneListenerBelievesTheHeader(t *testing.T) {
	a, logs := buildListenerApp(t, false)
	spoofed(t, a.http.Handler)
	if strings.Contains(logs.String(), "its address's failure count") {
		t.Fatalf("no browser listener: the main port stopped believing the trusted proxy's header:\n%s", logs)
	}
	for i := 0; i < 11; i++ {
		failSignIn(t, a.http.Handler, "203.0.113.9")
	}
	if !strings.Contains(logs.String(), addressRefusal("203.0.113.9")) {
		t.Fatalf("no browser listener: the header's client was not the address counted:\n%s", logs)
	}
}
