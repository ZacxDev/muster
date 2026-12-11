package agentprovision

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// TestADispatchedClaudeCodeAgentRunsItsPinnedModel: a claude-code task agent
// whose row carries a model (the dispatch card's "Claude Opus 5.5 (Claude
// pool)", agents.ClaudePoolDispatchModel) gets it as its pod's CCD_MODEL —
// that pod only. A row with none gets no CCD_MODEL: the account's default, the
// spec every Claude Code dispatch had before. An officer instance keeps its
// session source's model, never the row's. Read from BUILT specs (buildSpec,
// the provision/Start/reapply path); the variable name is spelled literally.
//
// RED at main: the provisioner never read a task agent's row model, so the
// pinned row's spec carried no CCD_MODEL.
func TestADispatchedClaudeCodeAgentRunsItsPinnedModel(t *testing.T) {
	const officerName = "officer-triage-example-web-7"
	for _, c := range []struct {
		name, agent, model string
		officer            bool
		want               string
		wantSet            bool
	}{
		{name: "pinned to Opus 5.5", agent: "task-agent-opus", model: agents.ClaudePoolDispatchModel, want: "claude-opus-5-5", wantSet: true},
		{name: "pinned to an alias", agent: "task-agent-sonnet", model: "sonnet", want: "sonnet", wantSet: true},
		{name: "no model: the account's default", agent: "task-agent-default"},
		// The session source answers for the officer with NO model: the row's
		// is never used for it.
		{name: "officer instance with a row model", agent: officerName, model: "haiku", officer: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := ccSpecConfig()
			row := ccRow(c.agent)
			row.Model = c.model
			a := adapterWith(t, cfg, row)
			a.UseClaudeCodeSession(officerSession(officerName))
			a.UseGitHubGrants(noGitHubGrant)
			spec, err := a.buildSpec(context.Background(), row)
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			got, set := envVal(spec, "CCD_MODEL")
			if set != c.wantSet || got != c.want {
				t.Errorf("CCD_MODEL = %q (present %v), want %q (present %v)", got, set, c.want, c.wantSet)
			}
		})
	}
}
