package server

import (
	"strings"
	"testing"
	"time"
)

// TestTheStepUpWindowEnvIsBoundedAtBoot: MUSTER_STEPUP_WINDOW is read by
// loadConfig, which REFUSES a value outside one minute to 24 hours — so a
// deployment that typed 0 (meaning "off"?), a negative, a bare number or a
// week fails to start, naming the variable, rather than running with a gate
// nobody chose. Unset is one hour (stepup.DefaultWindow), pinned as a
// literal here too: the boot path must not substitute a default of its own. The accepted points are both bounds and a
// middle.
func TestTheStepUpWindowEnvIsBoundedAtBoot(t *testing.T) {
	load := func(v string) (config, error) {
		return loadConfig(func(name string) string {
			if name == envStepUpWindow {
				return v
			}
			return ""
		})
	}
	if envStepUpWindow != "MUSTER_STEPUP_WINDOW" {
		t.Fatalf("the variable is spelled %q", envStepUpWindow)
	}
	for _, v := range []string{"0", "0s", "-12h", "59s", "24h1m", "168h", "12", "12 hours", "off"} {
		c, err := load(v)
		if err == nil {
			t.Errorf("%s=%q loaded as %v; want boot refused", envStepUpWindow, v, c.StepUpWindow)
			continue
		}
		if !strings.Contains(err.Error(), envStepUpWindow) {
			t.Errorf("%s=%q: the refusal does not name the variable: %v", envStepUpWindow, v, err)
		}
	}
	for v, want := range map[string]time.Duration{
		"": time.Hour, "30m": 30 * time.Minute, "1m": time.Minute, "5m": 5 * time.Minute, "8h30m": 8*time.Hour + 30*time.Minute, "24h": 24 * time.Hour,
	} {
		c, err := load(v)
		if err != nil || c.StepUpWindow != want {
			t.Errorf("%s=%q loaded as %v, %v; want %v", envStepUpWindow, v, c.StepUpWindow, err, want)
		}
	}
}

// TestTheStepUpMaxAgeEnvIsBoundedAtBoot: MUSTER_STEPUP_MAX_AGE (the sliding
// window's hard cap) refuses to boot outside 1m–168h, when it is not a
// duration, and when it is shorter than the window it caps — each refusal
// naming the variable. Unset loads as 0 (stepup.MaxAge's own default, 12h).
func TestTheStepUpMaxAgeEnvIsBoundedAtBoot(t *testing.T) {
	load := func(window, maxAge string) (config, error) {
		return loadConfig(func(name string) string {
			switch name {
			case envStepUpWindow:
				return window
			case envStepUpMaxAge:
				return maxAge
			}
			return ""
		})
	}
	if envStepUpMaxAge != "MUSTER_STEPUP_MAX_AGE" {
		t.Fatalf("the variable is spelled %q", envStepUpMaxAge)
	}
	for _, c := range []struct{ window, maxAge string }{
		{"", "0"}, {"", "-12h"}, {"", "59s"}, {"", "169h"}, {"", "12"}, {"", "forever"},
		{"", "59m"}, {"3h", "2h"}, {"24h", "12h"},
	} {
		cfg, err := load(c.window, c.maxAge)
		if err == nil {
			t.Errorf("%s=%q %s=%q loaded as %v; want boot refused", envStepUpWindow, c.window, envStepUpMaxAge, c.maxAge, cfg.StepUpMaxAge)
			continue
		}
		if !strings.Contains(err.Error(), envStepUpMaxAge) {
			t.Errorf("%s=%q: the refusal does not name the variable: %v", envStepUpMaxAge, c.maxAge, err)
		}
	}
	for _, c := range []struct {
		window, maxAge string
		want           time.Duration
	}{{"", "", 0}, {"", "1h", time.Hour}, {"", "12h", 12 * time.Hour}, {"3h", "3h", 3 * time.Hour}, {"24h", "168h", 168 * time.Hour}} {
		cfg, err := load(c.window, c.maxAge)
		if err != nil || cfg.StepUpMaxAge != c.want {
			t.Errorf("%s=%q %s=%q loaded as %v, %v; want %v", envStepUpWindow, c.window, envStepUpMaxAge, c.maxAge, cfg.StepUpMaxAge, err, c.want)
		}
	}
}
