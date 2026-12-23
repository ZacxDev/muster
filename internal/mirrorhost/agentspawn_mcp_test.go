package mirrorhost

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A SPAWNED CLAUDE GETS THIS MIRROR'S OWN MCP ENDPOINT (agentspawn_mcp.go;
// three components PR 5c). The values below are pairwise distinct and distinct
// from every constant the code names.

const (
	mcpFixtureURL    = "http://127.0.0.1:47911/mcp"
	mcpFixtureSecret = "fixture-mcp-secret-6b1d0c9e4a2f8e7d3c5b1a0f9e8d7c6b"
)

// TestASpawnedClaudesArgvNamesTheMirrorsMCPConfig pins the argv as LITERAL
// words: with the endpoint, the MCP wrapper (the prompt file, then the secret
// file), the binary, `--mcp-config <config>`, then the session, the
// permission words and `--`; without it, byte-identical to the argv before
// (control). The secret is never a word; opencode never gets the words.
func TestASpawnedClaudesArgvNamesTheMirrorsMCPConfig(t *testing.T) {
	const (
		shell  = "/bin/fixture-sh"
		prompt = "/run/fixture/muster-mirror/prompts/tenant-acme-7"
		secret = "/run/fixture/muster-mirror/prompts/tenant-acme-7.mcp"
		config = "/run/fixture/muster-mirror/prompts/tenant-acme-mcp-config.json"
		claude = "/opt/fixture/bin/claude"
		sid    = "00000000-0000-4000-8000-000000000071"
	)
	wrapper := `p=$(cat -- "$1" && printf x) || exit 97; p=${p%x}; rm -f -- "$1"; MUSTER_SPAWN_MCP_SECRET=$(cat -- "$2") || exit 96; ` +
		`rm -f -- "$2"; export MUSTER_SPAWN_MCP_SECRET; shift 2; exec "$@" "$p"`
	mcp := spawnMCPWords{secret: secret, config: config}
	want := []string{shell, "-l", "-c", wrapper, shell, prompt, secret, claude, "--mcp-config", config, "--session-id", sid,
		"--permission-mode", "bypassPermissions", "--settings", `{"skipDangerousModePermissionPrompt":true}`, "--"}
	if got := spawnArgv(shell, prompt, claude, sid, mcp, notOfficer, false, "", true); !slices.Equal(got, want) {
		t.Fatalf("with the endpoint:\n got %q\nwant %q", got, want)
	}
	// The chief's: --strict-mcp-config immediately before --mcp-config.
	chief := spawnMCPWords{secret: secret, config: config, strict: true}
	wantChief := []string{shell, "-l", "-c", wrapper, shell, prompt, secret, claude, "--strict-mcp-config", "--mcp-config", config, "--session-id", sid, "--"}
	if got := spawnArgv(shell, prompt, claude, sid, chief, notOfficer, false, "", false); !slices.Equal(got, wantChief) {
		t.Fatalf("the chief's:\n got %q\nwant %q", got, wantChief)
	}
	if !slices.Contains(spawnConstantWords, spawnMCPStrictFlag) {
		t.Fatal("the strict flag is not in spawnConstantWords, so the ';' check does not cover it")
	}
	plain := `p=$(cat -- "$1" && printf x) || exit 97; p=${p%x}; rm -f -- "$1"; shift; exec "$@" "$p"`
	if got := spawnArgv(shell, prompt, claude, sid, spawnMCPWords{}, notOfficer, false, "", false); !slices.Equal(got,
		[]string{shell, "-l", "-c", plain, shell, prompt, claude, "--session-id", sid, "--"}) {
		t.Fatalf("control, no endpoint: %q", got)
	}
	if got := spawnArgv(shell, "", "/opt/fixture/bin/muster-mirror", "ses_fixture71", mcp, notOfficer, true, "/opt/fixture/bin/opencode", false); slices.Contains(got, "--mcp-config") || slices.Contains(got, secret) {
		t.Fatalf("an opencode spawn got the MCP words: %q", got)
	}
	if !slices.Contains(spawnConstantWords, claudeMCPWrapper) || !slices.Contains(spawnConstantWords, spawnMCPConfigFlag) {
		t.Fatal("the MCP wrapper or flag is not in spawnConstantWords, so the ';' check does not cover it")
	}
}

// TestAnOfficersArgvIsLeanUnlessItsTypeGrantsTheFullContext pins an officer
// spawn's argv as LITERAL words (officerContext): a lean officer's wrapper
// exports the officer marker and the CLAUDE.md switch, its MCP config is
// strict (muster alone, as the chief's) and it lists no skills; a
// full-context officer's exports the marker only and is otherwise the
// agent's argv; a chief's and an agent's carry neither (controls).
func TestAnOfficersArgvIsLeanUnlessItsTypeGrantsTheFullContext(t *testing.T) {
	const (
		shell  = "/bin/fixture-sh"
		prompt = "/run/fixture/muster-mirror/prompts/33"
		secret = "/run/fixture/muster-mirror/prompts/33.mcp"
		config = "/run/fixture/muster-mirror/prompts/mcp-config.json"
		claude = "/opt/fixture/bin/claude"
		sid    = "00000000-0000-4000-8000-000000000033"
	)
	mcpWrapper := `p=$(cat -- "$1" && printf x) || exit 97; p=${p%x}; rm -f -- "$1"; MUSTER_SPAWN_MCP_SECRET=$(cat -- "$2") || exit 96; ` +
		`rm -f -- "$2"; export MUSTER_SPAWN_MCP_SECRET; shift 2; exec "$@" "$p"`
	plain := `p=$(cat -- "$1" && printf x) || exit 97; p=${p%x}; rm -f -- "$1"; shift; exec "$@" "$p"`
	lean := "export MUSTER_SPAWN_KIND=officer CLAUDE_CODE_DISABLE_CLAUDE_MDS=1; "
	full := "export MUSTER_SPAWN_KIND=officer; "

	strict := spawnMCPWords{secret: secret, config: config, strict: true}
	want := []string{shell, "-l", "-c", lean + mcpWrapper, shell, prompt, secret, claude, "--strict-mcp-config", "--mcp-config", config,
		"--session-id", sid, "--disable-slash-commands", "--permission-mode", "bypassPermissions", "--settings", `{"skipDangerousModePermissionPrompt":true}`, "--"}
	if got := spawnArgv(shell, prompt, claude, sid, strict, officerLean, false, "", true); !slices.Equal(got, want) {
		t.Fatalf("a lean officer:\n got %q\nwant %q", got, want)
	}
	// No endpoint: no MCP words (a strict config with none would leave it no
	// tools), but still no skills and no CLAUDE.md.
	want = []string{shell, "-l", "-c", lean + plain, shell, prompt, claude, "--session-id", sid, "--disable-slash-commands", "--"}
	if got := spawnArgv(shell, prompt, claude, sid, spawnMCPWords{}, officerLean, false, "", false); !slices.Equal(got, want) {
		t.Fatalf("a lean officer, no endpoint:\n got %q\nwant %q", got, want)
	}
	loose := spawnMCPWords{secret: secret, config: config}
	want = []string{shell, "-l", "-c", full + mcpWrapper, shell, prompt, secret, claude, "--mcp-config", config, "--session-id", sid, "--"}
	if got := spawnArgv(shell, prompt, claude, sid, loose, officerFull, false, "", false); !slices.Equal(got, want) {
		t.Fatalf("a full-context officer:\n got %q\nwant %q", got, want)
	}
	for _, oc := range []officerContext{notOfficer} {
		got := strings.Join(spawnArgv(shell, prompt, claude, sid, loose, oc, false, "", false), "\x00")
		if strings.Contains(got, "MUSTER_SPAWN_KIND") || strings.Contains(got, "--disable-slash-commands") || strings.Contains(got, "CLAUDE_MDS") {
			t.Fatalf("control: a non-officer's argv carries officer words: %q", got)
		}
	}
	// THE ONE RULE: only an officer kind is an officer; full picks the context.
	for _, c := range []struct {
		kind string
		full bool
		want officerContext
	}{{"officer", false, officerLean}, {"officer", true, officerFull}, {"chief", false, notOfficer}, {"chief", true, notOfficer}, {"agent", true, notOfficer}} {
		if got := officerContextOf(c.kind, c.full); got != c.want {
			t.Errorf("officerContextOf(%q, %v) = %d, want %d", c.kind, c.full, got, c.want)
		}
	}
	for _, w := range []string{lean + plain, lean + mcpWrapper, full + plain, full + mcpWrapper, "--disable-slash-commands"} {
		if !slices.Contains(spawnConstantWords, w) {
			t.Errorf("%q is not in spawnConstantWords, so the ';' check does not cover it", w)
		}
	}
}

// TestTheMCPFilesHoldTheEndpointAndTheSecretOnlyWhereTheyShould: the config
// names `muster` at the endpoint over HTTP with the user-level registration's
// headers, the bearer as the variable, never the secret; the secret file is
// 0600 and holds the secret; and a secret file another user could read is
// refused, leaving no secret file behind.
func TestTheMCPFilesHoldTheEndpointAndTheSecretOnlyWhereTheyShould(t *testing.T) {
	run := t.TempDir()
	src := filepath.Join(t.TempDir(), "mcp-secret")
	if err := os.WriteFile(src, []byte(mcpFixtureSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := promptDir(run)
	cfg, sec := filepath.Join(d, "mcp-config.json"), filepath.Join(d, "91.mcp")
	if err := writeSpawnMCPFiles(run, spawnMCPEndpoint{URL: mcpFixtureURL, SecretFile: src}, cfg, sec); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), mcpFixtureSecret) {
		t.Fatal("the config file holds the secret")
	}
	var doc struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	m, ok := doc.MCPServers["muster"]
	if len(doc.MCPServers) != 1 || !ok || m.Type != "http" || m.URL != mcpFixtureURL {
		t.Fatalf("config %s", raw)
	}
	wantH := map[string]string{"Authorization": "Bearer ${MUSTER_SPAWN_MCP_SECRET:-}", "X-Muster-Pane": "${TMUX_PANE:-}", "X-Muster-Tmux": "${TMUX:-}",
		"X-Muster-Spawn-Kind": "${MUSTER_SPAWN_KIND:-}"}
	if len(m.Headers) != len(wantH) {
		t.Fatalf("headers %v, want %v", m.Headers, wantH)
	}
	for k, v := range wantH {
		if m.Headers[k] != v {
			t.Fatalf("header %s = %q, want %q", k, m.Headers[k], v)
		}
	}
	fi, err := os.Stat(sec)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(sec); fi.Mode().Perm() != 0o600 || string(b) != mcpFixtureSecret {
		t.Fatalf("secret file mode %v content %q", fi.Mode().Perm(), b)
	}
	// A readable source is refused, and no secret file is written.
	if err := os.Chmod(src, 0o644); err != nil {
		t.Fatal(err)
	}
	sec2 := filepath.Join(d, "92.mcp")
	if err := writeSpawnMCPFiles(run, spawnMCPEndpoint{URL: mcpFixtureURL, SecretFile: src}, cfg, sec2); err == nil || !strings.Contains(err.Error(), "readable by others") {
		t.Fatalf("a world-readable secret: %v", err)
	}
	if _, err := os.Stat(sec2); !os.IsNotExist(err) {
		t.Fatalf("a refused secret left a file: %v", err)
	}
}

// TestTheMCPWrapperHandsTheSecretAsAVariableAndDeletesBothFiles runs the
// constant wrapper itself under /bin/sh, as a spawned window's login shell
// does: the program it execs gets the secret in MUSTER_SPAWN_MCP_SECRET and
// the prompt as its last argument, never the secret as an argument, and both
// files are gone. A missing secret file exits 96 before the program runs.
func TestTheMCPWrapperHandsTheSecretAsAVariableAndDeletesBothFiles(t *testing.T) {
	d := t.TempDir()
	prompt, sec, out := filepath.Join(d, "7"), filepath.Join(d, "7.mcp"), filepath.Join(d, "out")
	const promptText = "line one\nline \"two\" $HOME `x`\n\n"
	for p, b := range map[string]string{prompt: promptText, sec: mcpFixtureSecret} {
		if err := os.WriteFile(p, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prog := filepath.Join(d, "prog")
	body := "#!/bin/sh\n{ printf 'secret=%s\\n' \"$MUSTER_SPAWN_MCP_SECRET\"; for a in \"$@\"; do printf 'arg=%s\\0' \"$a\"; done; } > " + out + "\n"
	if err := os.WriteFile(prog, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", claudeMCPWrapper, "/bin/sh", prompt, sec, prog, "--mcp-config", "/x/cfg.json", "--")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("wrapper: %v: %s", err, b)
	}
	got, _ := os.ReadFile(out)
	if !strings.HasPrefix(string(got), "secret="+mcpFixtureSecret+"\n") {
		t.Fatalf("the program's environment: %q", got)
	}
	args := strings.Split(strings.TrimPrefix(string(got), "secret="+mcpFixtureSecret+"\n"), "\x00")
	wantArgs := []string{"arg=--mcp-config", "arg=/x/cfg.json", "arg=--", "arg=" + promptText, ""}
	if !slices.Equal(args, wantArgs) {
		t.Fatalf("the program's argv %q, want %q", args, wantArgs)
	}
	for _, p := range []string{prompt, sec} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s was not deleted: %v", p, err)
		}
	}
	// A missing secret file: 96, and the program never ran.
	_ = os.Remove(out)
	if err := os.WriteFile(prompt, []byte("p"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("/bin/sh", "-c", claudeMCPWrapper, "/bin/sh", prompt, sec, prog)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 96 {
		t.Fatalf("no secret file: %v, want exit 96", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("the program ran without its secret")
	}
}
