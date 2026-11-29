package main

import (
	"strings"
	"testing"
)

// TestDirectClientsBehindHTTPSIsWarnedAtBoot: MUSTER_DIRECT_CLIENTS=1 with an
// https MUSTER_PUBLIC_URL on a network host — muster serves no TLS, so
// something in front terminates it — puts the shared-address warning on the
// boot line. A loopback or plain-http address does not, nor does no
// declaration.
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
		d := cfg.ClientAddr.Describe()
		got := strings.Contains(d, "WARNING — MUSTER_DIRECT_CLIENTS=1 is set but MUSTER_PUBLIC_URL is https")
		if got != c.warn {
			t.Errorf("%+v: warned=%v, want %v: %q", c, got, c.warn, d)
		}
		if c.warn && !strings.Contains(d, "declare it in MUSTER_TRUSTED_PROXIES and MUSTER_CLIENT_IP_HEADER") {
			t.Errorf("%+v: the warning does not name the variables to set: %q", c, d)
		}
	}
}

// TestThePasskeySignInOptionsLimitIsParsed: unset is 0 (the default), a
// value in range is kept, and anything else refuses to boot naming the
// variable.
func TestThePasskeySignInOptionsLimitIsParsed(t *testing.T) {
	load := func(v string) (config, error) {
		return loadConfig(func(k string) string {
			if k == envPasskeySignInOptionsLimit {
				return v
			}
			return ""
		})
	}
	for v, want := range map[string]int{"": 0, "1": 1, "1000": 1000, " 30 ": 30} {
		cfg, err := load(v)
		if err != nil || cfg.PasskeySignInOptionsLimit != want {
			t.Errorf("%q: %d, %v; want %d", v, cfg.PasskeySignInOptionsLimit, err, want)
		}
	}
	for _, v := range []string{"0", "-1", "100001", "twenty"} {
		if _, err := load(v); err == nil || !strings.Contains(err.Error(), "MUSTER_PASSKEY_SIGNIN_OPTIONS_LIMIT") {
			t.Errorf("%q: %v, want a refusal naming the variable", v, err)
		}
	}
}
