package mirrorhost

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// ---------------------------------------------------------------------------
// THE CHIEF ON A CLAUDE ACCOUNT muster SENDS (chief_relaunch.go,
// agentspawn.go): the token reaches claude's environment through a 0600 file
// the constant wrapper deletes — never an argv word — a relaunch resumes the
// same conversation, and only the chief's own spawn may carry either.
// ---------------------------------------------------------------------------

const testCredential = "sk-ant-oat01-FIXTURE-credential-value-0123456789"

// TestTheChiefCredentialReachesClaudesEnvironmentOnly: the wrapper reads the
// three files into the prompt, the MCP secret and CLAUDE_CODE_OAUTH_TOKEN,
// deletes all three before exec, and the token is in no argv word.
func TestTheChiefCredentialReachesClaudesEnvironmentOnly(t *testing.T) {
	dir := t.TempDir()
	prompt, secret, cred := filepath.Join(dir, "p"), filepath.Join(dir, "p.mcp"), filepath.Join(dir, "p.cred")
	for f, v := range map[string]string{prompt: mirror.ChiefSpawnPreface + ". moved", secret: "mcp-secret-fixture", cred: testCredential} {
		if err := os.WriteFile(f, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The printer stands for claude: the token and secret from its
	// environment, then every argv word it was given.
	argv := []string{"/bin/sh", "-c", claudeMCPCredWrapper, "sh", prompt, secret, cred,
		"/bin/sh", "-c", `printf '%s\n%s\n' "$` + chiefCredentialEnv + `" "$` + spawnMCPSecretEnv + `"; for a; do printf 'ARG:%s\n' "$a"; done`, "printer", "--"}
	if slices.Contains(argv, testCredential) {
		t.Fatal("the token is an argv word")
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	// The test's own environment minus the two variables, so what claude
	// sees can only have come from the files.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, chiefCredentialEnv+"=") && !strings.HasPrefix(kv, spawnMCPSecretEnv+"=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) < 4 || lines[0] != testCredential || lines[1] != "mcp-secret-fixture" ||
		lines[len(lines)-1] != "ARG:"+mirror.ChiefSpawnPreface+". moved" {
		t.Fatalf("claude saw %q", lines)
	}
	for _, l := range lines[2:] {
		if strings.Contains(l, testCredential) {
			t.Fatalf("the token reached claude's argv: %q", l)
		}
	}
	for _, f := range []string{prompt, secret, cred} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("%s is still there", filepath.Base(f))
		}
	}
	// A credential file that cannot be read stops it: exit 95, claude never
	// starts without the account it was moved to.
	for f, v := range map[string]string{prompt: "x", secret: "y"} {
		_ = os.WriteFile(f, []byte(v), 0o600)
	}
	err = exec.Command("/bin/sh", "-c", claudeMCPCredWrapper, "sh", prompt, secret, filepath.Join(dir, "missing"), "/bin/true").Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 95 {
		t.Fatalf("a missing credential file: %v; want exit 95", err)
	}
}

// TestTheChiefsArgvOnACredentialAndOnARelaunch: a chief on an account runs the
// credential wrapper with the credential FILE as its third word; a relaunch
// resumes its session (--resume) instead of naming a new one; neither changes
// the chief's argv on its own login.
func TestTheChiefsArgvOnACredentialAndOnARelaunch(t *testing.T) {
	const shell, p, bin, sid, sec, cfg, cr = "/bin/zsh", "/run/p/7", "/usr/bin/claude", "0b1c2d3e-4f50-4617-8829-3a4b5c6d7e8f", "/run/p/7.mcp", "/run/p/mcp-config.json", "/run/p/7.cred"
	own := spawnArgv(shell, p, bin, sid, spawnMCPWords{secret: sec, config: cfg, strict: true}, false, "", false)
	if want := []string{shell, "-l", "-c", claudeMCPWrapper, shell, p, sec, bin, spawnMCPStrictFlag, spawnMCPConfigFlag, cfg, "--session-id", sid, "--"}; !slices.Equal(own, want) {
		t.Fatalf("the chief on its own login: %q", own)
	}
	acct := spawnArgv(shell, p, bin, sid, spawnMCPWords{secret: sec, config: cfg, strict: true, cred: cr}, false, "", false)
	if want := []string{shell, "-l", "-c", claudeMCPCredWrapper, shell, p, sec, cr, bin, spawnMCPStrictFlag, spawnMCPConfigFlag, cfg, "--session-id", sid, "--"}; !slices.Equal(acct, want) {
		t.Fatalf("the chief on an account: %q", acct)
	}
	re := spawnArgv(shell, p, bin, sid, spawnMCPWords{secret: sec, config: cfg, strict: true, cred: cr, resume: true}, false, "", false)
	if want := []string{shell, "-l", "-c", claudeMCPCredWrapper, shell, p, sec, cr, bin, spawnMCPStrictFlag, spawnMCPConfigFlag, cfg, "--resume", sid, "--"}; !slices.Equal(re, want) {
		t.Fatalf("a relaunch: %q", re)
	}
}

// TestOnlyTheChiefsOwnSpawnCarriesACredentialOrARelaunch: an agent's spawn or
// an officer's carrying a credential, a relaunch with no session to resume,
// and a malformed credential are refused before anything runs — and the
// audit log records THAT a credential came, never the token.
func TestOnlyTheChiefsOwnSpawnCarriesACredentialOrARelaunch(t *testing.T) {
	chief := func() mirror.AgentSpawnReq {
		return mirror.AgentSpawnReq{Runtime: mirror.SpawnRuntimeClaude, Prompt: mirror.ChiefSpawnPreface + ".", Scratch: true, Credential: testCredential}
	}
	for _, c := range []struct {
		name   string
		req    mirror.AgentSpawnReq
		detail string
	}{
		{"an agent's spawn with a credential", func() mirror.AgentSpawnReq { r := widgets(testPrompt); r.Credential = testCredential; return r }(),
			"only the chief's own claude is started on an account muster sends, or restarted in place (a muster bug)"},
		{"an officer's spawn with a credential", mirror.AgentSpawnReq{Runtime: mirror.SpawnRuntimeClaude, Prompt: mirror.OfficerSpawnPreface + ".", Scratch: true, Credential: testCredential},
			"only the chief's own claude is started on an account muster sends, or restarted in place (a muster bug)"},
		{"an agent's spawn asking for a relaunch", func() mirror.AgentSpawnReq { r := widgets(testPrompt); r.Relaunch = true; return r }(),
			"only the chief's own claude is started on an account muster sends, or restarted in place (a muster bug)"},
		{"a relaunch with no session", func() mirror.AgentSpawnReq { r := chief(); r.Relaunch = true; return r }(),
			"a relaunch names no Claude session to resume (a muster bug)"},
		{"a credential with a space", func() mirror.AgentSpawnReq { r := chief(); r.Credential = "two words"; return r }(),
			"the credential is outside the limits (a muster bug)"},
		{"a resume without a relaunch", func() mirror.AgentSpawnReq { r := chief(); r.Resume = "0b1c2d3e-4f50-4617-8829-3a4b5c6d7e8f"; return r }(),
			"only a relaunch resumes a session (a muster bug)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := newSpawnUnit(t)
			_, e := u.spawn(t, 43, c.req)
			if e == nil || e.code != mirror.SpawnFailed || e.detail != c.detail {
				t.Fatalf("refusal %+v; want failed %q", e, c.detail)
			}
			if n := u.gitCalls(); n != 0 {
				t.Fatalf("git ran %d times", n)
			}
			b, _ := os.ReadFile(u.log)
			if strings.Contains(string(b), testCredential) {
				t.Fatal("the token is in the audit log")
			}
			lines := u.auditLines(t)
			if len(lines) != 2 || lines[1]["admitted"] != false {
				t.Fatalf("audit %v, want a request and a refused result", lines)
			}
			if c.req.Credential != "" && lines[0]["credential"] != true {
				t.Fatalf("the request line does not record that a credential came: %v", lines[0])
			}
		})
	}
}
