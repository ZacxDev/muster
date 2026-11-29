package usageping

import (
	"os"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// TestCIAndE2ENeverSendARealPing pins the harness side of "tests never send a
// real heartbeat". A Go test binary is refused in SendOnce
// (TestATestBinaryNeverSendsToTheRealCollector); the binaries CI and the
// Playwright suite start are shipped builds, so they are kept off by their
// environment:
//
//   - ci.yml's WORKFLOW-level env sets DO_NOT_TRACK=1, so every job and every
//     process it starts inherits it (a job-level env would cover one job);
//   - the e2e global setup sets DO_NOT_TRACK=1 in its own process, which the
//     servers, mirrors and workers it starts inherit, outside CI too;
//   - the e2e server helper starts each server with MUSTER_USAGE_PING=off.
func TestCIAndE2ENeverSendARealPing(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Env  map[string]string `yaml:"env"`
		Jobs map[string]any    `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	if len(wf.Jobs) < 5 {
		t.Fatalf("instrument check FAILED: ci.yml parsed to %d jobs", len(wf.Jobs))
	}
	if v := wf.Env[DoNotTrackEnv]; !doNotTrack(v) {
		t.Errorf("ci.yml's workflow-level env sets %s=%q; want 1, so no job's muster sends a usage ping", DoNotTrackEnv, v)
	}
	for file, want := range map[string]string{
		"../../e2e/global-setup.ts": "process.env.DO_NOT_TRACK = '1';",
		"../../e2e/lib/server.ts":   "MUSTER_USAGE_PING: 'off',",
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s no longer holds %q: the e2e suite's servers could send a real usage ping", file, want)
		}
	}
}
