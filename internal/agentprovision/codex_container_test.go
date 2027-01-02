package agentprovision

import (
	"context"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/agentspec"
)

// A container that runs Codex is told so, holds no Claude token, and is built only where it
// could do anything. Read from BUILT specs; the variables are spelled literally.
func TestACodexContainerHoldsNoClaudeToken(t *testing.T) {
	const officerName = "officer-triage-example-web-7"
	for _, c := range []struct {
		name, agent, account, pool string
		bypass, officer            bool
		refusal                    string
	}{
		{name: "an agent started for a task", agent: "task-agent", bypass: true},
		{name: "one whose row names an account", agent: "task-agent", account: "acct-x", bypass: true},
		{name: "an officer's instance", agent: officerName, account: "acct-x", officer: true},
		{name: "where agents ask before a command", agent: "task-agent", refusal: "MUSTER_AGENT_CC_BYPASS_TASKS"},
		{name: "a worker pool's", agent: "task-agent", pool: "builds", bypass: true, refusal: "worker pool"},
		{name: "a chief's", agent: agents.ChiefName, bypass: true, refusal: "names no Claude account"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := ccSpecConfig()
			cfg.ClaudeCode.BypassTasks = c.bypass
			row := ccRow(c.agent)
			row.CCAccount, row.WorkerPool = c.account, c.pool
			if !c.officer {
				row.Model = "gpt-6.2-sol"
			}
			a := adapterWith(t, cfg, row)
			a.UseClaudeCodeSession(func(ag agents.Agent) (agentspec.ClaudeCodeSession, bool) {
				return agentspec.ClaudeCodeSession{BypassPermissions: true, CodexModel: "gpt-6.2-sol"}, ag.Name == officerName
			})
			a.UseGitHubGrants(noGitHubGrant)
			spec, err := a.buildSpec(context.Background(), row)
			if c.refusal != "" {
				if err == nil || !strings.Contains(err.Error(), c.refusal) {
					t.Fatalf("%v, want %q", err, c.refusal)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if m, _ := envVal(spec, "CCD_CODEX_MODEL"); m != "gpt-6.2-sol" {
				t.Errorf("CCD_CODEX_MODEL = %q", m)
			}
			if m, set := envVal(spec, "CCD_MODEL"); set {
				t.Errorf("CCD_MODEL = %q", m)
			}
			if m, _ := envVal(spec, "CCD_PERMISSION_MODE"); m != "bypassPermissions" {
				t.Errorf("CCD_PERMISSION_MODE = %q", m)
			}
			for _, s := range spec.Secrets {
				if s.Name == "CLAUDE_CODE_OAUTH_TOKEN" || strings.Contains(s.Value, "sk-") {
					t.Errorf("the pod holds %s", s.Name)
				}
			}
		})
	}
	// The control: Claude Code's pod has its token, and is told nothing of Codex.
	row := ccRow("task-agent")
	a := adapterWith(t, ccSpecConfig(), row)
	a.UseGitHubGrants(noGitHubGrant)
	spec, err := a.buildSpec(context.Background(), row)
	if err != nil {
		t.Fatal(err)
	}
	token := false
	for _, s := range spec.Secrets {
		token = token || s.Name == "CLAUDE_CODE_OAUTH_TOKEN"
	}
	if _, set := envVal(spec, "CCD_CODEX_MODEL"); set || !token {
		t.Errorf("Claude Code's pod: told of Codex %v, its token %v", set, token)
	}
}
