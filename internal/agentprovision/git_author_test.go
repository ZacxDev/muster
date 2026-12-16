package agentprovision

import (
	"context"
	"testing"
)

// TestAClaudeCodePodIsToldItsGitAuthor: every claude-code pod carries its
// agent's name as CCD_AGENT_NAME (ccd seed makes the git identity from it), and
// CCD_GIT_EMAIL only while UseGitAuthorEmail's source answers one — asked at
// each build, so an address learnt after boot reaches the next pod. The chief
// too. Read from BUILT specs (buildSpec); the variable names are spelled
// literally.
func TestAClaudeCodePodIsToldItsGitAuthor(t *testing.T) {
	for _, name := range []string{"task-agent-plain", "chief"} {
		t.Run(name, func(t *testing.T) {
			cfg := ccSpecConfig()
			row := ccRow(name)
			a := adapterWith(t, cfg, row)
			a.UseGitHubGrants(noGitHubGrant)
			build := func() (string, bool, string) {
				t.Helper()
				spec, err := a.buildSpec(context.Background(), row)
				if err != nil {
					t.Fatalf("build: %v", err)
				}
				n, _ := envVal(spec, "CCD_AGENT_NAME")
				e, set := envVal(spec, "CCD_GIT_EMAIL")
				return n, set, e
			}
			if n, set, _ := build(); n != name || set {
				t.Fatalf("no source wired: CCD_AGENT_NAME=%q, CCD_GIT_EMAIL present %v; want %q and absent", n, set, name)
			}
			email := ""
			a.UseGitAuthorEmail(func() string { return email })
			if _, set, _ := build(); set {
				t.Fatalf("a source answering \"\" still emitted CCD_GIT_EMAIL")
			}
			email = "fixture-app[bot]@users.noreply.github.com"
			if _, set, e := build(); !set || e != email {
				t.Fatalf("CCD_GIT_EMAIL = %q (present %v), want %q", e, set, email)
			}
		})
	}
}
