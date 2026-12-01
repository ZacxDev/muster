package agentprovision

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/agentspec"
	"github.com/ZacxDev/muster/internal/provision"
)

// THE CHIEF'S BYPASS, AT THE SEAM (operator decision, PR #626): the
// claude-code chief runs every tool with no permission prompt and KEEPS public
// egress — one of the two exceptions to "no bypass without the egress lock"
// (agentspec.ClaudeCodeSession.EgressLocked); the other is an ordinary task
// agent with MUSTER_AGENT_CC_BYPASS_TASKS on (task_bypass_test.go). Read from BUILT specs; the
// variable and its value are spelled literally, so a mutant renaming either
// constant fails here.

// specBypassed: the pod's sessions start in bypassPermissions.
func specBypassed(t *testing.T, spec provision.Spec) bool {
	t.Helper()
	v, ok := envVal(spec, "CCD_PERMISSION_MODE")
	if ok && v != "bypassPermissions" {
		t.Errorf("CCD_PERMISSION_MODE=%q: not a value ccd seed accepts", v)
	}
	return ok
}

// specLocked: the pod's policy has neither the public-443 rule nor the
// cluster-DNS rule (agentspec claudeCodeNetworkFor's lock).
func specLocked(spec provision.Spec) bool {
	return len(spec.Network.PublicEgressTCPPorts) == 0 && spec.Network.NoClusterDNS
}

// TestBypassWithoutTheLockIsExactlyTheChiefAndOptedInTaskAgents asserts the
// three sets over the five agent shapes — the claude-code chief, a dispatched
// (unpooled) task agent, a pooled worker, an officer instance (a session
// source answering with the officer runtime's shape) and the Compose chief —
// with MUSTER_AGENT_CC_BYPASS_TASKS off and on:
//
//   - off: bypassed (CCD_PERMISSION_MODE=bypassPermissions) = {chief, officer};
//     egress-locked = {officer}; bypassed WITHOUT the lock = {chief};
//   - on: bypassed = {chief, task, officer}; egress-locked = {officer};
//     bypassed WITHOUT the lock = {chief, task}.
//
// The pooled worker and the Compose chief are in neither, in both states.
// Each set fails if it GROWS or SHRINKS.
func TestBypassWithoutTheLockIsExactlyTheChiefAndOptedInTaskAgents(t *testing.T) {
	officer := ccRow("officer-triage-example-web-1")
	for _, tasks := range []bool{false, true} {
		var bypassed, locked, unlockedBypass []string
		for _, shape := range []string{"chief", "task", "pooled", "officer", "compose-chief"} {
			cfg := ccSpecConfig()
			cfg.ClaudeCode.BypassTasks = tasks
			row := ccRow(agents.ChiefName)
			switch shape {
			case "task":
				row = ccRow("plain-worker")
			case "pooled":
				row = ccRow("pool-worker-2")
				row.WorkerPool = "builds"
			case "officer":
				row = officer
			case "compose-chief":
				cfg.ComposeContainer = true
			}
			a := adapterWith(t, cfg, row)
			a.UseClaudeCodeSession(func(ag agents.Agent) (agentspec.ClaudeCodeSession, bool) {
				if ag.Name == officer.Name {
					return agentspec.ClaudeCodeSession{AllowMCPTools: []string{"officer_brief"}, BypassPermissions: true,
						DisableAutoMemory: true}, true
				}
				return agentspec.ClaudeCodeSession{}, false
			})
			spec, err := a.buildSpec(context.Background(), row)
			if err != nil {
				t.Fatalf("tasks=%v %s: %v", tasks, shape, err)
			}
			b, l := specBypassed(t, spec), specLocked(spec)
			if b {
				bypassed = append(bypassed, shape)
			}
			if l {
				locked = append(locked, shape)
			}
			if b && !l {
				unlockedBypass = append(unlockedBypass, shape)
			}
		}
		wantBypassed, wantUnlocked := []string{"chief", "officer"}, []string{"chief"}
		if tasks {
			wantBypassed, wantUnlocked = []string{"chief", "task", "officer"}, []string{"chief", "task"}
		}
		for _, c := range []struct {
			name      string
			got, want []string
		}{
			{"bypassed", bypassed, wantBypassed},
			{"egress-locked", locked, []string{"officer"}},
			{"bypassed without the lock", unlockedBypass, wantUnlocked},
		} {
			if !slices.Equal(c.got, c.want) {
				t.Errorf("MUSTER_AGENT_CC_BYPASS_TASKS=%v: %s specs = %v, want exactly %v", tasks, c.name, c.got, c.want)
			}
		}
	}
}

// TestTheChiefsBypassIsRefusedForAnyOtherAgent: a session source that asks for
// ChiefBypass on an agent that is not the chief (a worker, an officer) is
// refused at build — the exception cannot be widened by a second caller.
// "chief-02" is a near-miss slug agents.IsChiefName rejects (a leading 0).
// Control: the same source answering for the chief builds.
func TestTheChiefsBypassIsRefusedForAnyOtherAgent(t *testing.T) {
	for _, name := range []string{"plain-worker", "officer-triage-example-web-1", agents.ChiefName + "-02"} {
		row := ccRow(name)
		a := adapterWith(t, ccSpecConfig(), row)
		a.UseClaudeCodeSession(func(agents.Agent) (agentspec.ClaudeCodeSession, bool) {
			return agentspec.ClaudeCodeSession{ChiefBypass: true}, true
		})
		if _, err := a.buildSpec(context.Background(), row); err == nil ||
			!strings.Contains(err.Error(), "only the claude-code chief may have") {
			t.Errorf("%s asking for the chief's bypass: %v, want refused", name, err)
		}
	}
	row := ccRow(agents.ChiefName)
	if _, err := adapterWith(t, ccSpecConfig(), row).buildSpec(context.Background(), row); err != nil {
		t.Fatalf("control: the chief: %v", err)
	}
}
