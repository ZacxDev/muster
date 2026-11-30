//go:build !muster_client_only && !windows

package main

import (
	"slices"
	"testing"

	"github.com/ZacxDev/muster/internal/cmd/host"
)

// TestTheHostRoleKnowsItRunsInsideMuster: the host role tells the daemon that
// its own executable is the muster binary, so a spawned opencode window runs
// `<muster> host opencode …` (internal/cmd/host's launcher test and
// mirrorhost's TestTmuxAnOpenCodeSpawnInsideMusterRunsTheHostRole take it
// from there).
func TestTheHostRoleKnowsItRunsInsideMuster(t *testing.T) {
	prev := host.LauncherArgs()
	t.Cleanup(func() { host.SetLauncherArgs(prev...) })
	host.SetLauncherArgs()
	prepareHostRole()
	if got := host.LauncherArgs(); !slices.Equal(got, []string{"host"}) {
		t.Fatalf("after the host role's entry the launcher args are %q, want [host]", got)
	}
}

// TestTheHostRoleReportsTheBuildsVersion: a release build (main.buildVersion
// stamped) reports the release; a flake build (only main.buildRevision, as the
// flake's muster-mirror) reports the revision; an unstamped build `dev`.
func TestTheHostRoleReportsTheBuildsVersion(t *testing.T) {
	prevV, prevR := buildVersion, buildRevision
	t.Cleanup(func() { buildVersion, buildRevision = prevV, prevR })
	for _, c := range []struct{ version, rev, want string }{
		{"1.2.3", "abc1234", "1.2.3"},
		{"dev", "abc1234", "abc1234"},
		{"dev", "", "dev"},
	} {
		buildVersion, buildRevision = c.version, c.rev
		if got := hostRoleVersion(); got != c.want {
			t.Errorf("buildVersion %q, buildRevision %q: the host role reports %q, want %q", c.version, c.rev, got, c.want)
		}
	}
}
