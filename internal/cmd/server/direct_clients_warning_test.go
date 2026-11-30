package server

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
)

const directClientsWarned = "WARNING — client address: MUSTER_DIRECT_CLIENTS=1 is set but MUSTER_PUBLIC_URL is https"

// TestDirectClientsBehindHTTPSIsWarnedAtBoot: MUSTER_DIRECT_CLIENTS=1 with an
// https MUSTER_PUBLIC_URL on a network host — muster serves no TLS, so
// something in front terminates it — is warned. A loopback or plain-http
// address does not warn, nor does no declaration. The warning reaches the boot
// log.
func TestDirectClientsBehindHTTPSIsWarnedAtBoot(t *testing.T) {
	for _, c := range []struct {
		direct, public string
		warn           bool
	}{
		{"1", "https://muster.example.com", true},
		{"1", "https://muster.example.com:8443/", true},
		{"1", "https://100.100.1.2", true},
		{"1", "http://muster.example.com", false},
		{"1", "https://localhost:8107", false},
		{"1", "https://127.0.0.1:8107", false},
		{"1", "", false},
		{"", "https://muster.example.com", false},
	} {
		cfg, err := loadConfig(func(k string) string {
			switch k {
			case envDirectClients:
				return c.direct
			case envPublicURL:
				return c.public
			}
			return ""
		})
		if err != nil {
			t.Fatalf("%+v: loadConfig: %v", c, err)
		}
		w := cfg.directClientsWarning()
		if got := strings.HasPrefix(w, directClientsWarned); got != c.warn {
			t.Errorf("%+v: warned=%v, want %v: %q", c, got, c.warn, w)
		}
		if c.warn && !strings.Contains(w, "Declare the proxy in MUSTER_TRUSTED_PROXIES and MUSTER_CLIENT_IP_HEADER") {
			t.Errorf("%+v: the warning does not name the variables to set: %q", c, w)
		}
	}

	for _, warn := range []bool{true, false} {
		cfg := testConfig()
		cfg.ConnectorEncKey = bytes.Repeat([]byte{1}, 32)
		cfg.DirectClients = warn
		cfg.PublicURL = "https://muster.example.com"
		buf := &syncBuf{}
		a, err := buildApp(context.Background(), cfg, log.New(buf, "", 0))
		if err != nil {
			t.Fatalf("buildApp: %v", err)
		}
		a.Close()
		if !strings.Contains(buf.String(), "client address: STRICT") {
			t.Fatalf("instrument: no client-address boot line at all:\n%s", buf)
		}
		if got := strings.Contains(buf.String(), directClientsWarned); got != warn {
			t.Errorf("direct clients %v: boot log warned=%v", warn, got)
		}
	}
}
