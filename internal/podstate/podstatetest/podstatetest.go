// Package podstatetest is what a test that runs internal/podstate's scripts needs.
package podstatetest

import (
	"os/exec"
	"testing"
)

// NeedPerl fails t when there is no perl to run the scripts with. 🔴 IT NEVER
// SKIPS: a skipped test reads as one that passed, and without this each fails in
// words of its own ("not asleep").
func NeedPerl(t testing.TB) {
	t.Helper()
	if why := missing(); why != "" {
		t.Fatal(why)
	}
}

func missing() string {
	if _, err := exec.LookPath("perl"); err != nil {
		return "perl is needed to run this test: install it"
	}
	return ""
}
