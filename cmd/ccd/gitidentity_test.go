package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agentspec"
)

// isolatedGit points git at a private global config and no system config, so a
// test reads and writes only its own, never the machine's. It returns the
// global config's path.
func isolatedGit(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git is not on PATH: %v", err)
	}
	global := filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return global
}

func gitGlobal(t *testing.T, key string) string {
	t.Helper()
	out, _ := exec.Command("git", "config", "--global", "--get", key).Output()
	return strings.TrimSpace(string(out))
}

// seedWithIdentity runs the REAL `ccd seed` path (seed) with the pod's agent
// name and email as muster sets them, and git as the image runs it.
func seedWithIdentity(t *testing.T, name, email string) string {
	t.Helper()
	cfg, ws := t.TempDir(), t.TempDir()
	var stderr bytes.Buffer
	if err := seed(seedOpts{configDir: cfg, workspace: ws, settingsTemplate: imageSettingsTemplate,
		agentName: name, gitEmail: email}, &stderr); err != nil {
		t.Fatalf("seed: %v (%s)", err, stderr.String())
	}
	return stderr.String()
}

// TestSeedSetsTheAgentsGitIdentity: a pod with an agent name and no identity
// gets "<name> (muster agent)" and, with no email from muster, an address under
// the reserved .invalid domain — and with one, that one.
func TestSeedSetsTheAgentsGitIdentity(t *testing.T) {
	t.Run("fallback email", func(t *testing.T) {
		isolatedGit(t)
		seedWithIdentity(t, "quiet-otter", "")
		if got := gitGlobal(t, "user.name"); got != "quiet-otter (muster agent)" {
			t.Errorf("user.name = %q", got)
		}
		if got := gitGlobal(t, "user.email"); got != "quiet-otter@agents.muster.invalid" {
			t.Errorf("user.email = %q", got)
		}
	})
	t.Run("the App's bot address", func(t *testing.T) {
		isolatedGit(t)
		seedWithIdentity(t, "quiet-otter", "fixture-app[bot]@users.noreply.github.com")
		if got := gitGlobal(t, "user.email"); got != "fixture-app[bot]@users.noreply.github.com" {
			t.Errorf("user.email = %q", got)
		}
	})
	t.Run("an email that is not one address falls back", func(t *testing.T) {
		isolatedGit(t)
		seedWithIdentity(t, "quiet-otter", "Some Person <someone@example.com>")
		if got := gitGlobal(t, "user.email"); got != "quiet-otter@agents.muster.invalid" {
			t.Errorf("user.email = %q", got)
		}
	})
}

// TestSeedKeepsAnIdentityAlreadySet: an operator's identity is never
// overridden, key by key — a set name is kept while the missing email is still
// filled in.
func TestSeedKeepsAnIdentityAlreadySet(t *testing.T) {
	global := isolatedGit(t)
	if err := os.WriteFile(global, []byte("[user]\n\tname = Operator Chosen\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	errs := seedWithIdentity(t, "quiet-otter", "")
	if got := gitGlobal(t, "user.name"); got != "Operator Chosen" {
		t.Errorf("user.name = %q, want the operator's kept", got)
	}
	if !strings.Contains(errs, `git user.name is already "Operator Chosen": kept`) {
		t.Errorf("seed did not say it kept the name: %s", errs)
	}
	if got := gitGlobal(t, "user.email"); got != "quiet-otter@agents.muster.invalid" {
		t.Errorf("user.email = %q, want the missing half filled in", got)
	}
}

// TestSeedSetsNoIdentityWithoutAnAgentName: no name (a muster that predates
// the variable) or one that is not an agent slug writes nothing.
func TestSeedSetsNoIdentityWithoutAnAgentName(t *testing.T) {
	for _, name := range []string{"", "Some Person", "x\nname"} {
		global := isolatedGit(t)
		seedWithIdentity(t, name, "fixture-app[bot]@users.noreply.github.com")
		if _, err := os.Stat(global); !os.IsNotExist(err) {
			b, _ := os.ReadFile(global)
			t.Errorf("name %q: seed wrote a global git config: %q", name, b)
		}
	}
}

// TestCcdReadsTheGitIdentityVariablesAgentspecWrites pins the spellings on
// both sides of the seam.
func TestCcdReadsTheGitIdentityVariablesAgentspecWrites(t *testing.T) {
	for _, c := range []struct{ ccd, spec string }{
		{envAgentName, agentspec.EnvCCDAgentName},
		{envGitEmail, agentspec.EnvCCDGitEmail},
	} {
		if c.ccd != c.spec {
			t.Errorf("ccd reads %q, agentspec writes %q", c.ccd, c.spec)
		}
	}
}

// TestRealGitConfigTakesAnyArgvWithoutPanicking: only `config --get <key>`'s
// exit 1 is "not set"; any other exit 1 — here git's own for an unknown
// command, with a one-element argv — is an error, never a slice index past
// the argv's start. And `--get` of an unset key is "", nil.
func TestRealGitConfigTakesAnyArgvWithoutPanicking(t *testing.T) {
	isolatedGit(t)
	if out, err := realGitConfig("no-such-git-subcommand"); err == nil {
		t.Fatalf("an unknown git command answered %q, nil; want its error", out)
	}
	if out, err := realGitConfig("config", "--get", "user.name"); err != nil || out != "" {
		t.Fatalf("an unset key = %q, %v; want \"\", nil", out, err)
	}
}
