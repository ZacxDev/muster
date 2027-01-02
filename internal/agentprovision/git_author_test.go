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

// TestThePoolEgressLockIsTheSpecsOwn: Adapter.PoolEgressLocked (what the API's
// toolchain note asks, Extensions.PoolEgressLocked) answers from the SAME
// configuration the spec is built from: a worker of a listed pool is locked —
// and its built spec has no public egress, the relationship the answer
// claims — while a worker of another pool, and an unpooled agent, are not.
func TestThePoolEgressLockIsTheSpecsOwn(t *testing.T) {
	cfg := ccSpecConfig()
	cfg.ClaudeCode.EgressLockedPools = []string{"locked-pool"}
	for _, c := range []struct {
		pool   string
		locked bool
	}{{"locked-pool", true}, {"open-pool", false}, {"", false}} {
		row := ccRow("worker-" + map[bool]string{true: "a", false: "b"}[c.locked] + c.pool)
		row.WorkerPool = c.pool
		a := adapterWith(t, cfg, row)
		a.UseGitHubGrants(noGitHubGrant)
		if got := a.PoolEgressLocked(row); got != c.locked {
			t.Errorf("pool %q: PoolEgressLocked = %v, want %v", c.pool, got, c.locked)
		}
		spec, err := a.buildSpec(context.Background(), row)
		if err != nil {
			t.Fatalf("pool %q: build: %v", c.pool, err)
		}
		if public := len(spec.Network.PublicEgressTCPPorts) > 0; public == c.locked {
			t.Errorf("pool %q: the built spec's public egress %v contradicts PoolEgressLocked %v", c.pool, spec.Network.PublicEgressTCPPorts, c.locked)
		}
	}
}
