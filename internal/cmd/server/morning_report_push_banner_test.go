package server

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/morning"
)

// TestTheMorningReportBannerSaysItIsNotPushedByDefault: with the morning
// report on and MUSTER_MORNING_REPORT_PUSH unset, its boot line says the
// report is NOT PUSHED, where it is, and names the variable that would push
// it — never "one push a day". RED at the base, whose line promised a push.
func TestTheMorningReportBannerSaysItIsNotPushedByDefault(t *testing.T) {
	out := renderBannerWithPool(t, config{MorningReport: true}, api.Extensions{
		MorningReport: &api.MorningReport{Store: morning.NewPG(nil), Schedule: morning.Schedule{Hour: 8, Loc: time.UTC}}}, nil)
	const want = "NOT PUSHED: it is at /morning (MUSTER_MORNING_REPORT_PUSH is unset)"
	if !strings.Contains(out, "morning report: ON") || !strings.Contains(out, want) || strings.Contains(out, "one push a day") {
		t.Fatalf("the morning report's line lacks %q (or still promises a push):\n%s", want, out)
	}
}
