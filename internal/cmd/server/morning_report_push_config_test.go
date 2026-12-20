package server

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/morning"
)

// TestTheMorningReportPushIsOffUnlessAskedFor: MUSTER_MORNING_REPORT_PUSH is
// off unset and on at "1", and the boot line of a pushed report says so. The
// CONTROL of TestTheMorningReportBannerSaysItIsNotPushedByDefault.
func TestTheMorningReportPushIsOffUnlessAskedFor(t *testing.T) {
	base := map[string]string{envDatabase: "postgres://x/y", envUIPassword: strings.Repeat("p", 40), envMorningReport: "1"}
	load := func(v string) config {
		t.Helper()
		cfg, err := loadConfig(func(k string) string {
			if k == envMorningReportPush {
				return v
			}
			return base[k]
		})
		if err != nil {
			t.Fatalf("%s=%q refused: %v", envMorningReportPush, v, err)
		}
		return cfg
	}
	if cfg := load(""); cfg.MorningReportPush || !cfg.MorningReport {
		t.Fatalf("unset: push %v (report %v); want off, with the report on", cfg.MorningReportPush, cfg.MorningReport)
	}
	if cfg := load("1"); !cfg.MorningReportPush {
		t.Fatal("MUSTER_MORNING_REPORT_PUSH=1 did not turn the push on")
	}
	out := renderBannerWithPool(t, config{MorningReport: true, MorningReportPush: true}, api.Extensions{
		MorningReport: &api.MorningReport{Store: morning.NewPG(nil), Schedule: morning.Schedule{Hour: 8, Loc: time.UTC}, Push: true}}, nil)
	if want := "pushed only on a day something happened (MUSTER_MORNING_REPORT_PUSH=1)"; !strings.Contains(out, want) || strings.Contains(out, "NOT PUSHED") {
		t.Fatalf("the pushed report's line lacks %q:\n%s", want, out)
	}
}
