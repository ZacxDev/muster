package main

import (
	"strings"
	"testing"
)

// TestBrowserPortMirrorsIsOneOrUnset: MUSTER_BROWSER_PORT_MIRRORS reaches the
// auth configuration only as an explicit 1; unset and 0 leave the browser
// listener refusing mirror hosts, and any other value refuses to boot (a typo
// must not read as either answer).
func TestBrowserPortMirrorsIsOneOrUnset(t *testing.T) {
	base := map[string]string{envDatabase: "postgres://x/y", envStandalone: "1", envHookToken: fixtureHookToken}
	for _, c := range []struct {
		value   string
		want    bool
		wantErr bool
	}{
		{"", false, false}, {"0", false, false}, {"1", true, false},
		{"true", false, true}, {"yes", false, true}, {"2", false, true},
	} {
		t.Run("value "+c.value, func(t *testing.T) {
			env := map[string]string{envBrowserPortMirrors: c.value}
			for k, v := range base {
				env[k] = v
			}
			cfg, err := loadConfig(func(k string) string { return env[k] })
			if c.wantErr {
				if err == nil || !strings.Contains(err.Error(), envBrowserPortMirrors) {
					t.Fatalf("loadConfig(%q) = %v; want an error naming %s", c.value, err, envBrowserPortMirrors)
				}
				return
			}
			if err != nil {
				t.Fatalf("loadConfig(%q): %v", c.value, err)
			}
			if got := cfg.authConfig().BrowserPortMirrors; got != c.want {
				t.Fatalf("value %q: AuthConfig.BrowserPortMirrors = %v; want %v", c.value, got, c.want)
			}
		})
	}
}
