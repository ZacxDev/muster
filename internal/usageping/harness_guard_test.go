package usageping

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// TestCIAndE2ENeverSendARealPing pins the harness side of "tests never send a
// real heartbeat", by the mechanism each path actually uses. A Go test binary
// is refused in SendOnce and Run (TestATestBinaryNeverSendsToTheRealCollector);
// everything else CI and the Playwright suite start is a shipped build, kept
// off by its environment — which a workflow-level env reaches only where the
// environment is INHERITED:
//
//   - ci.yml's WORKFLOW-level env sets DO_NOT_TRACK=1 for every process a job
//     starts directly.
//   - the e2e global setup sets DO_NOT_TRACK=1 (inherited by its servers,
//     mirrors and workers, outside CI too); the server helper adds
//     MUSTER_USAGE_PING=off.
//   - the kind test's pods inherit nothing from the runner: its helm releases
//     set usagePing.enabled=false (MUSTER_USAGE_PING=off), and it checks the
//     server's boot line.
//   - tests/install-sh.sh runs install.sh through `sudo -u … env`, which
//     resets the environment, and installs a systemd USER unit, which gets the
//     user manager's environment, not the runner's: as() passes DO_NOT_TRACK=1
//     and fresh_user sets it in the user manager.
//   - EVERY `env -i … docker compose` in tests/ (the zero-config and
//     default-image stacks) passes DO_NOT_TRACK=1: a scan, so a new one is
//     caught, plus a count so the scan is seen to find them.
func TestCIAndE2ENeverSendARealPing(t *testing.T) {
	read := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	var wf struct {
		Env  map[string]string `yaml:"env"`
		Jobs map[string]any    `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(read(".github/workflows/ci.yml")), &wf); err != nil {
		t.Fatal(err)
	}
	if len(wf.Jobs) < 5 {
		t.Fatalf("instrument check FAILED: ci.yml parsed to %d jobs", len(wf.Jobs))
	}
	if v := wf.Env[DoNotTrackEnv]; !doNotTrack(v) {
		t.Errorf("ci.yml's workflow-level env sets %s=%q; want 1, so no job's muster sends a usage ping", DoNotTrackEnv, v)
	}

	for file, wants := range map[string][]string{
		"e2e/global-setup.ts": {"process.env.DO_NOT_TRACK = '1';"},
		"e2e/lib/server.ts":   {"MUSTER_USAGE_PING: 'off',"},
		"tests/chart/kind-e2e.sh": {"--set postgres.storage.size=1Gi --set usagePing.enabled=false --wait)",
			"grep -qF 'usage ping: OFF (MUSTER_USAGE_PING=off)'"},
		"tests/install-sh.sh": {`sudo -u "$u" -H env XDG_RUNTIME_DIR="/run/user/$uid" DO_NOT_TRACK=1 \`,
			"as \"$u\" 'systemctl --user set-environment DO_NOT_TRACK=1'",
			"grep -qF 'usage ping: OFF (DO_NOT_TRACK is set)'", "grep -qx 'DO_NOT_TRACK=1'"},
		"tests/compose-up.sh": {"export DO_NOT_TRACK=1", "grep -qF 'usage ping: OFF (DO_NOT_TRACK is set)'"},
	} {
		body := read(file)
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s no longer holds %q: a muster it starts could send a real usage ping", file, want)
			}
		}
	}
	// kind: every helm install/upgrade of the release passes "${common[@]}",
	// which carries the switch.
	kind := read("tests/chart/kind-e2e.sh")
	helmCalls := regexp.MustCompile(`(?m)^\s*(?:\w+\(\)\s*\{\s*)?helm (?:install|upgrade) "\$REL".*$`).FindAllString(kind, -1)
	if len(helmCalls) < 3 {
		t.Fatalf("instrument check FAILED: found %d helm install/upgrade lines in kind-e2e.sh", len(helmCalls))
	}
	for _, l := range helmCalls {
		if !strings.Contains(l, `"${common[@]}"`) {
			t.Errorf("kind-e2e.sh installs without the common values (usagePing.enabled=false): %s", strings.TrimSpace(l))
		}
	}

	// Every `env -i … docker compose` in tests/, its continuation lines joined.
	var scripts []string
	_ = filepath.WalkDir(filepath.Join("..", "..", "tests"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".sh") {
			scripts = append(scripts, p)
		}
		return nil
	})
	sort.Strings(scripts)
	// Files whose `env -i … docker compose` starts nothing, and why.
	static := map[string]string{
		"compose-check.sh": "static: its bare() only runs `docker compose config`; no container starts",
	}
	found := 0
	for _, p := range scripts {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.ReplaceAll(string(b), "\\\n", " ")
		for _, line := range strings.Split(joined, "\n") {
			if !strings.Contains(line, "env -i") || !strings.Contains(line, "docker compose") {
				continue
			}
			if _, ok := static[filepath.Base(p)]; ok {
				if regexp.MustCompile(`docker compose[^;|&]*\b(up|run|start)\b`).MatchString(line) {
					t.Errorf("%s is exempt as static, but this command starts containers: %s", p, strings.TrimSpace(line))
				}
				continue
			}
			found++
			if !strings.Contains(line, "DO_NOT_TRACK=1") {
				t.Errorf("%s: an `env -i` compose stack drops the workflow's DO_NOT_TRACK and does not pass it: %s", p, strings.TrimSpace(line))
			}
		}
	}
	// Positive control: the zero-config (compose-up.sh) and default-image
	// (compose-default-image.sh) stacks.
	if found < 2 {
		t.Fatalf("instrument check FAILED: found %d `env -i … docker compose` command(s) in tests/; want at least 2", found)
	}
}
