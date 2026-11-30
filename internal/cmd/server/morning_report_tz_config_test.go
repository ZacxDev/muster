package server

import (
	"strings"
	"testing"
	"time"
)

// TestTheMorningReportZoneDefaultsToTheServersLocalZone: MUSTER_MORNING_REPORT_TZ
// unset is the server's local zone (time.Local itself, which Go resolves from TZ,
// then /etc/localtime, then UTC) — not any one operator's zone. A named zone is
// that zone, and an unknown one refuses to boot naming the variable.
func TestTheMorningReportZoneDefaultsToTheServersLocalZone(t *testing.T) {
	base := map[string]string{envDatabase: "postgres://x/y", envUIPassword: strings.Repeat("p", 40)}
	load := func(tz string) (config, error) {
		return loadConfig(func(k string) string {
			if k == envMorningReportTZ {
				return tz
			}
			return base[k]
		})
	}
	for _, unset := range []string{"", "  "} {
		cfg, err := load(unset)
		if err != nil {
			t.Fatalf("unset %q refused: %v", unset, err)
		}
		if cfg.MorningReportAt.Loc != time.Local {
			t.Errorf("unset %q: zone %v; want time.Local (the server's local zone)", unset, cfg.MorningReportAt.Loc)
		}
		if cfg.MorningReportAt.Hour != 8 || cfg.MorningReportAt.Minute != 0 {
			t.Errorf("unset %q: %02d:%02d; want 08:00", unset, cfg.MorningReportAt.Hour, cfg.MorningReportAt.Minute)
		}
	}
	cfg, err := load("Asia/Tokyo")
	if err != nil {
		t.Fatalf("Asia/Tokyo refused: %v", err)
	}
	if got := cfg.MorningReportAt.Loc.String(); got != "Asia/Tokyo" {
		t.Errorf("Asia/Tokyo: zone %q", got)
	}
	if _, err := load("Not/AZone"); err == nil || !strings.Contains(err.Error(), envMorningReportTZ) {
		t.Errorf("Not/AZone: %v; want a refusal naming %s", err, envMorningReportTZ)
	}
}

// TestTheMorningReportBannerNamesTheZone: the boot line names a set zone by its
// IANA name, and an unset one as the server's local zone (time.Local's own name
// can be just "Local", which says nothing).
func TestTheMorningReportBannerNamesTheZone(t *testing.T) {
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := morningZoneLine(tokyo), "Asia/Tokyo (MUSTER_MORNING_REPORT_TZ)"; got != want {
		t.Errorf("set: %q; want %q", got, want)
	}
	got := morningZoneLine(time.Local)
	for _, want := range []string{"in the server's local zone, now ", "(MUSTER_MORNING_REPORT_TZ unset)"} {
		if !strings.Contains(got, want) {
			t.Errorf("unset: %q lacks %q", got, want)
		}
	}
}
