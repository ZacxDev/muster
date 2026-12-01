package agentspec

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// TestTaskBypassEligibleIsExactlyTheOptedInUnpooledNonChief pins the
// predicate's whole truth table over its inputs: the setting, the Compose
// container, the pool and the chief slug. Only the first row is eligible; each
// other row differs from it in exactly one input.
func TestTaskBypassEligibleIsExactlyTheOptedInUnpooledNonChief(t *testing.T) {
	for _, c := range []struct {
		name, agent, pool  string
		on, compose, nilCC bool
		want               bool
	}{
		{"on, unpooled task agent", "task-agent-a", "", true, false, false, true},
		{"off", "task-agent-b", "", false, false, false, false},
		{"on, pooled", "task-agent-c", "builds", true, false, false, false},
		{"on, chief", agents.ChiefName, "", true, false, false, false},
		{"on, another owner's chief", agents.ChiefNameFor(9), "", true, false, false, false},
		{"on, Compose container", "task-agent-d", "", true, true, false, false},
		{"on, officer-instance name", "officer-x-1", "", true, false, false, false},
		{"kind not enabled", "task-agent-e", "", true, false, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := ccConfig()
			cfg.ClaudeCode.BypassTasks = c.on
			cfg.ComposeContainer = c.compose
			if c.nilCC {
				cfg.ClaudeCode = nil
			}
			a := ccAgent()
			a.Name, a.WorkerPool = c.agent, c.pool
			if got := TaskBypassEligible(a, cfg); got != c.want {
				t.Errorf("TaskBypassEligible = %v, want %v", got, c.want)
			}
		})
	}
}

// TestBuildRefusesTheTaskBypassOutsideItsSet: Build itself refuses TaskBypass
// for the chief, in the Compose container, beside the officer's
// BypassPermissions, and with the setting off —
// each naming the task bypass. Control: an unpooled agent with the setting on
// builds, with CCD_PERMISSION_MODE=bypassPermissions and public 443 kept.
func TestBuildRefusesTheTaskBypassOutsideItsSet(t *testing.T) {
	for _, c := range []struct {
		name, agent          string
		on, compose, officer bool
	}{
		{"chief", agents.ChiefName, true, false, false},
		{"Compose container", "task-agent-f", true, true, false},
		{"beside BypassPermissions", "task-agent-g", true, false, true},
		{"setting off", "task-agent-h", false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := ccConfig()
			cfg.ClaudeCode.BypassTasks = c.on
			cfg.ComposeContainer = c.compose
			a := ccAgent()
			a.Name = c.agent
			_, err := Build(a, cfg, Options{ClaudeCodeSession: ClaudeCodeSession{TaskBypass: true, BypassPermissions: c.officer}})
			if err == nil || !strings.Contains(err.Error(), "asks for the task agents' bypass") {
				t.Errorf("err = %v, want the task bypass refused", err)
			}
		})
	}
	cfg := ccConfig()
	cfg.ClaudeCode.BypassTasks = true
	a := ccAgent()
	a.Name = "task-agent-i"
	spec := mustBuild(t, a, cfg, Options{ClaudeCodeSession: ClaudeCodeSession{TaskBypass: true}})
	var mode string
	for _, e := range spec.Env {
		if e.Name == "CCD_PERMISSION_MODE" {
			mode = e.Value
		}
	}
	if mode != "bypassPermissions" {
		t.Errorf("control: CCD_PERMISSION_MODE = %q, want bypassPermissions", mode)
	}
	if len(spec.Network.PublicEgressTCPPorts) != 1 || spec.Network.PublicEgressTCPPorts[0] != 443 || spec.Network.NoClusterDNS {
		t.Errorf("control: network %+v, want public 443 and cluster DNS kept", spec.Network)
	}
}
