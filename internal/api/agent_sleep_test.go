package api

import (
	"testing"
	"time"
)

// TestParseAgentSleepAfter: MUSTER_AGENT_SLEEP_AFTER's forms.
func TestParseAgentSleepAfter(t *testing.T) {
	def := AgentSleepAfter{Done: 15 * time.Minute, Failed: time.Hour, Idle: 2 * time.Hour}
	for raw, want := range map[string]AgentSleepAfter{
		"":                              def,
		" off ":                         {},
		"0":                             {},
		"idle=6h":                       {Done: 15 * time.Minute, Failed: time.Hour, Idle: 6 * time.Hour},
		"done=5m, failed=10m, idle=20m": {Done: 5 * time.Minute, Failed: 10 * time.Minute, Idle: 20 * time.Minute},
	} {
		got, err := ParseAgentSleepAfter(raw)
		if err != nil || got != want {
			t.Errorf("%q = %v (%v), want %v", raw, got, err, want)
		}
		if got.On() != (want != AgentSleepAfter{}) {
			t.Errorf("%q: On() = %v", raw, got.On())
		}
	}
	for _, raw := range []string{"15m", "done=1m", "idle=-2h", "done=x", "done=15m,", "sleepy=2h"} {
		if got, err := ParseAgentSleepAfter(raw); err == nil {
			t.Errorf("%q was accepted as %v", raw, got)
		}
	}
}
