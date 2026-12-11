package server

import (
	"strings"
	"testing"
)

// TestTheChiefPrimaryRolloverThresholdIsReadAndBounded:
// MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS reaches the config (and from there
// api.Extensions.ChiefPrimaryRolloverTokens): 150000 unset, its value when
// set, 0 for off — and a value that is not a whole number from 0 to ten
// million refuses to boot, naming the variable.
func TestTheChiefPrimaryRolloverThresholdIsReadAndBounded(t *testing.T) {
	base := map[string]string{envDatabase: "postgres://x/y", envUIPassword: strings.Repeat("p", 40)}
	load := func(v string, set bool) (config, error) {
		return loadConfig(func(k string) string {
			if k == envChiefPrimaryRolloverTokens && set {
				return v
			}
			return base[k]
		})
	}
	for _, c := range []struct {
		v    string
		set  bool
		want int64
	}{
		{"", false, 150_000},
		{"", true, 150_000},
		{"200000", true, 200_000},
		{" 90000 ", true, 90_000},
		{"0", true, 0},
		{"10000000", true, 10_000_000},
	} {
		cfg, err := load(c.v, c.set)
		if err != nil {
			t.Fatalf("%s=%q refused: %v", envChiefPrimaryRolloverTokens, c.v, err)
		}
		if cfg.ChiefPrimaryRolloverTokens != c.want {
			t.Errorf("%s=%q (set %v) = %d, want %d", envChiefPrimaryRolloverTokens, c.v, c.set, cfg.ChiefPrimaryRolloverTokens, c.want)
		}
	}
	for _, bad := range []string{"-1", "10000001", "150k", "1.5e5", "off"} {
		if _, err := load(bad, true); err == nil || !strings.Contains(err.Error(), envChiefPrimaryRolloverTokens) {
			t.Errorf("%s=%q: err = %v, want a refusal naming the variable", envChiefPrimaryRolloverTokens, bad, err)
		}
	}
}
