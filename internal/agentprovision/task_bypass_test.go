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

// THE TASK AGENTS' BYPASS, AT THE SEAM (MUSTER_AGENT_CC_BYPASS_TASKS, operator
// decision): with the setting on, an ordinary task agent — claude-code,
// unpooled, not the chief, not an officer instance — runs every session with
// no permission prompt and KEEPS public egress, GitHub grant or not. Pooled
// agents keep the pool rules, officers keep their locked bypass, the chief
// keeps its own. Read from BUILT specs (buildSpec, the provision/Start/reapply
// path); the variable names and values are spelled literally.

// specUnlocked: the pod keeps the public-443 rule and cluster DNS.
func specUnlocked(spec provision.Spec) bool {
	return slices.Equal(spec.Network.PublicEgressTCPPorts, []int{443}) && !spec.Network.NoClusterDNS
}

// officerSession answers for the officer instances named in names only, with
// the officer runtime's shape (BypassPermissions).
func officerSession(names ...string) func(agents.Agent) (agentspec.ClaudeCodeSession, bool) {
	return func(ag agents.Agent) (agentspec.ClaudeCodeSession, bool) {
		if slices.Contains(names, ag.Name) {
			return agentspec.ClaudeCodeSession{AllowMCPTools: []string{"officer_brief"}, BypassPermissions: true,
				DisableAutoMemory: true}, true
		}
		return agentspec.ClaudeCodeSession{}, false
	}
}

// githubGrantFor answers "holds an approved grant on connector github" for
// agent id, and none for any other.
func githubGrantFor(id int64) func(context.Context, int64) (string, error) {
	return func(_ context.Context, agent int64) (string, error) {
		if agent == id {
			return "github", nil
		}
		return "", nil
	}
}

// TestTaskAgentBypassAtSpecBuild is the table over the setting and the agent
// shapes. Every row's agent name (and pool) is distinct, so no row can pass on
// another row's fixture. The "unchanged" rows assert the exact posture each
// shape had before the setting existed.
//
// ⚠ The chief row is an INVARIANT guard: the chief takes its own branch and was
// bypassed and unlocked before this change; it pins that the setting does not
// alter it.
func TestTaskAgentBypassAtSpecBuild(t *testing.T) {
	const officerName = "officer-triage-example-web-3"
	// unprefixedOfficer: a row the session source answers for although its name
	// lacks the reserved prefix, so only the provisioner's own "a session
	// source answered" exclusion keeps it off the task bypass.
	const unprefixedOfficer = "legacy-reviewer-2"
	for _, c := range []struct {
		name, agent, pool string
		on, grant         bool
		bypassPools       []string
		// want: CCD_PERMISSION_MODE present; locked / unlocked network;
		// CCD_JOB_PERMISSION_MODE present.
		wantSession, wantLocked, wantJob bool
	}{
		{name: "off: unpooled task agent", agent: "task-agent-off", on: false},
		{name: "off: unpooled task agent holding a github grant", agent: "task-agent-off-gh", on: false, grant: true},
		{name: "on: unpooled task agent", agent: "task-agent-on", on: true, wantSession: true},
		{name: "on: unpooled task agent holding a github grant", agent: "task-agent-on-gh", on: true, grant: true, wantSession: true},
		{name: "on: worker in an unlisted pool", agent: "build-worker-5", pool: "builds", on: true},
		{name: "on: worker in a listed bypass pool", agent: "review-worker-5", pool: "pr-review", on: true,
			bypassPools: []string{"pr-review"}, wantJob: true},
		{name: "on: officer instance", agent: officerName, on: true, wantSession: true, wantLocked: true},
		{name: "off: officer instance", agent: officerName, on: false, wantSession: true, wantLocked: true},
		// An officer instance's row the roster does not answer for (orphaned,
		// stale roster, dropped officer): the reserved name keeps it out.
		{name: "on: officer-named row with no session answer", agent: "officer-x-1", on: true},
		{name: "on: session-source officer without the prefix", agent: unprefixedOfficer, on: true, wantSession: true, wantLocked: true},
		{name: "INVARIANT on: chief", agent: agents.ChiefName, on: true, wantSession: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := ccSpecConfig()
			cfg.ClaudeCode.BypassTasks = c.on
			cfg.ClaudeCode.BypassPools = c.bypassPools
			row := ccRow(c.agent)
			row.WorkerPool = c.pool
			a := adapterWith(t, cfg, row)
			a.UseClaudeCodeSession(officerSession(officerName, unprefixedOfficer))
			if c.grant {
				a.UseGitHubGrants(githubGrantFor(row.ID))
			} else {
				a.UseGitHubGrants(noGitHubGrant)
			}
			spec, err := a.buildSpec(context.Background(), row)
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			mode, session := envVal(spec, "CCD_PERMISSION_MODE")
			if session != c.wantSession || (session && mode != "bypassPermissions") {
				t.Errorf("CCD_PERMISSION_MODE = %q (present %v), want present %v with bypassPermissions", mode, session, c.wantSession)
			}
			if got := specLocked(spec); got != c.wantLocked {
				t.Errorf("egress-locked = %v, want %v (network %+v)", got, c.wantLocked, spec.Network)
			}
			if !c.wantLocked && !specUnlocked(spec) {
				t.Errorf("network %+v: want public 443 and cluster DNS kept", spec.Network)
			}
			env, _ := jobModeEnv(spec)
			if got := len(env) == 1 && env[0] == "bypassPermissions"; got != c.wantJob || len(env) > 1 {
				t.Errorf("CCD_JOB_PERMISSION_MODE = %q, want job bypass %v", env, c.wantJob)
			}
		})
	}
}

// TestTheTaskBypassIsRefusedForAnyOtherAgent: a session source that asks for
// TaskBypass on an agent the setting does not cover is refused at build, so
// the exception cannot be widened by a second caller: a pooled worker (setting
// ON), an officer-shaped session (BypassPermissions beside it, setting ON), and
// an unpooled agent with the setting OFF. Control: the same request for an
// unpooled agent with the setting ON builds.
func TestTheTaskBypassIsRefusedForAnyOtherAgent(t *testing.T) {
	for _, c := range []struct {
		name, agent, pool string
		on, officer       bool
	}{
		{"pooled worker, setting on", "build-worker-7", "builds", true, false},
		{"officer-shaped session, setting on", "officer-triage-example-web-4", "", true, true},
		{"unpooled agent, setting off", "task-agent-7", "", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := ccSpecConfig()
			cfg.ClaudeCode.BypassTasks = c.on
			row := ccRow(c.agent)
			row.WorkerPool = c.pool
			a := adapterWith(t, cfg, row)
			a.UseClaudeCodeSession(func(agents.Agent) (agentspec.ClaudeCodeSession, bool) {
				return agentspec.ClaudeCodeSession{TaskBypass: true, BypassPermissions: c.officer}, true
			})
			if _, err := a.buildSpec(context.Background(), row); err == nil ||
				!strings.Contains(err.Error(), "asks for the task agents' bypass") {
				t.Errorf("%s asking for the task bypass: %v, want refused", c.agent, err)
			}
		})
	}
	cfg := ccSpecConfig()
	cfg.ClaudeCode.BypassTasks = true
	row := ccRow("task-agent-8")
	a := adapterWith(t, cfg, row)
	a.UseClaudeCodeSession(func(agents.Agent) (agentspec.ClaudeCodeSession, bool) {
		return agentspec.ClaudeCodeSession{TaskBypass: true}, true
	})
	if _, err := a.buildSpec(context.Background(), row); err != nil {
		t.Fatalf("control: an unpooled agent with the setting on: %v", err)
	}
}
