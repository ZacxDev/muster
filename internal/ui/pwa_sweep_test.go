package ui

import (
	"os"
	"strings"
	"testing"
)

// TestEveryPageAsksTheWorkerToSweepStaleNotifications pins, as TEXT (it
// cannot run the script; e2e/sw-notify-actions.test.mjs runs the worker's
// half), that the page script asks its worker for the stale-notification
// sweep when it loads and each time the page comes back to the front.
func TestEveryPageAsksTheWorkerToSweepStaleNotifications(t *testing.T) {
	b, err := os.ReadFile("pwa.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		"c.postMessage({ type: 'SWEEP_NOTIFICATIONS' });",
		"  sweepNotifications();\n  document.addEventListener('visibilitychange', function () {\n    if (document.visibilityState === 'visible') sweepNotifications();",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("the page script lacks %q", want)
		}
	}
}
