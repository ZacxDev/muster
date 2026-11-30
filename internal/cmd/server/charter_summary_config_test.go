package server

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/focus"
)

// TestMusterCharterSummaryParses: unset and on/1/true leave summaries on;
// off/0/false turn them off; anything else refuses to boot.
func TestMusterCharterSummaryParses(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == envCharterSummary {
				return v
			}
			return ""
		}
	}
	for v, off := range map[string]bool{"": false, "on": false, "TRUE": false, "1": false, "off": true, "Off": true, "0": true, "false": true} {
		cfg, err := loadConfig(env(v))
		if err != nil {
			t.Fatalf("%q: %v", v, err)
		}
		if cfg.CharterSummaryOff != off {
			t.Errorf("%s=%q: off=%v, want %v", envCharterSummary, v, cfg.CharterSummaryOff, off)
		}
	}
	if _, err := loadConfig(env("sometimes")); err == nil || !strings.Contains(err.Error(), envCharterSummary) {
		t.Errorf("an unknown value booted, or the refusal does not name the setting: %v", err)
	}
}

// TestTheBannerSaysWhetherCharterSummariesRun: ON when a summarizer is wired,
// OFF naming the switch when it is off, OFF naming the missing database
// otherwise — each the line of the WIRED state.
func TestTheBannerSaysWhetherCharterSummariesRun(t *testing.T) {
	on := renderBanner(t, config{FocusModel: "scaledown/summarize"}, api.Extensions{CharterSummarizer: &focus.ScaleDown{}})
	if !strings.Contains(on, "officers: charter summaries ON") || !strings.Contains(on, envCharterSummary+"=off turns them off") {
		t.Errorf("wired, the banner does not say ON:\n%s", on)
	}
	off := renderBanner(t, config{CharterSummaryOff: true}, api.Extensions{})
	if !strings.Contains(off, "officers: charter summaries OFF ("+envCharterSummary+"=off)") || strings.Contains(off, "charter summaries ON") {
		t.Errorf("switched off, the banner does not say OFF naming the switch:\n%s", off)
	}
	none := renderBanner(t, config{}, api.Extensions{})
	if !strings.Contains(none, "officers: charter summaries OFF — no database") {
		t.Errorf("with no database, the banner does not say why it is off:\n%s", none)
	}
}
