package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// codexServers is `codex mcp list --json` for one server at url whose transport has
// the rest of its fields as given.
func codexServers(url, enabled, rest string) string {
	return `[{"name":"docs","enabled":true,"transport":{"type":"stdio","command":"x"}},
		{"name":"muster","enabled":` + enabled + `,"transport":{"type":"streamable_http","url":"` + url + `",` + rest + `}}]`
}

const (
	codexGoodHeaders = `"bearer_token_env_var":null,"http_headers":{"X-Muster-Client":"codex"},"env_http_headers":null,"http_headers_helper":"<redacted>"`
	codexURL         = "http://127.0.0.1:47823/mcp"
)

func runDoctorCodex(t *testing.T, servers string, sees int, extra ...string) (doctorResult, *fakeSystem) {
	t.Helper()
	fs := healthySystem()
	fs.codex, fs.codexMCP, fs.codexSees = "codex-cli 0.180.0", servers, sees
	return runDoctorAgainst(t, healthyMuster(), fs, doctorOpts{extra: extra}), fs
}

// TestDoctorSaysNothingOfAProgramThatIsNotHere: not one line, not even a SKIP.
func TestDoctorSaysNothingOfAProgramThatIsNotHere(t *testing.T) {
	r := runDoctorAgainst(t, healthyMuster(), healthySystem(), doctorOpts{})
	if r.status("codex") != "" || r.status("codex-mcp") != "" || strings.Contains(strings.ToLower(r.stderr), "codex") || r.code != exitOK {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}
}

// TestDoctorCodexsEntry: an entry that names its sessions and sends the secret, on a
// machine whose muster-mirror gives Codex tools, passes; each thing missing is a FAIL
// saying which; no entry at all is a SKIP with the entry to add.
func TestDoctorCodexsEntry(t *testing.T) {
	for name, c := range map[string]struct {
		servers string
		sees    int
		status  doctorStatus
		says    string
	}{
		"all set up":              {codexServers(codexURL, "true", codexGoodHeaders), 28, statusPass, `Codex has muster's tools (its MCP server "muster")`},
		"the secret from the env": {codexServers("http://localhost:47823/mcp", "true", `"http_headers":{"x-muster-client":"codex"},"bearer_token_env_var":"S"`), 28, statusPass, "Codex has muster's tools"},
		"no marker":               {codexServers(codexURL, "true", `"http_headers_helper":"<redacted>"`), 28, statusFail, "lacks the header X-Muster-Client: codex, so muster cannot tell which session is calling"},
		"opencode's marker":       {codexServers(codexURL, "true", `"http_headers":{"X-Muster-Client":"opencode"},"http_headers_helper":"<redacted>"`), 28, statusFail, "lacks the header X-Muster-Client: codex"},
		"no secret":               {codexServers(codexURL, "true", `"http_headers":{"X-Muster-Client":"codex"}`), 28, statusFail, "sends no secret"},
		"turned off":              {codexServers(codexURL, "false", codexGoodHeaders), 28, statusFail, "is turned off"},
		"an old muster-mirror":    {codexServers(codexURL, "true", codexGoodHeaders), 0, statusFail, "does not know Codex yet"},
		"no muster-mirror":        {codexServers(codexURL, "true", codexGoodHeaders), -1, statusFail, "did not give them: connection refused"},
		"another port":            {codexServers("http://127.0.0.1:9/mcp", "true", codexGoodHeaders), 28, statusSkip, "Codex is not set up to use muster's tools"},
		"no servers":              {"[]", 28, statusSkip, "Codex is not set up to use muster's tools"},
		"Codex cannot say":        {"", 28, statusSkip, "did not say which MCP servers"},
	} {
		r, _ := runDoctorCodex(t, c.servers, c.sees)
		if got := r.status("codex-mcp"); got != c.status || !strings.Contains(r.stderr, c.says) {
			t.Errorf("%s: %q, want %q saying %q\n%s", name, got, c.status, c.says, r.stderr)
		}
		if r.status("codex") != statusPass {
			t.Errorf("%s: codex itself is %q", name, r.status("codex"))
		}
	}
	r, fs := runDoctorCodex(t, codexServers(codexURL, "true", codexGoodHeaders), 28, "--skip", "codex,codex-mcp,codex-hook")
	if r.status("codex-mcp") == statusPass || strings.Contains(strings.Join(fs.runs, "\n"), "codex") {
		t.Errorf("--skip ran them: %q", fs.runs)
	}
}

// TestDoctorCodexNeverPrintsASecretFromItsConfig: an entry with the secret written in
// it passes, without the secret on either stream.
func TestDoctorCodexNeverPrintsASecretFromItsConfig(t *testing.T) {
	r, _ := runDoctorCodex(t, codexServers(codexURL, "true", `"http_headers":{"X-Muster-Client":"codex","Authorization":"Bearer hunter2hunter2"}`), 28)
	if r.status("codex-mcp") != statusPass || strings.Contains(r.stderr+r.stdout, "hunter2") {
		t.Fatalf("%s\n%s", r.stderr, r.stdout)
	}
	// Where others can read that file, the secret is not one.
	fs := healthySystem()
	fs.codex, fs.codexSees = "codex-cli 0.180.0", 28
	fs.codexMCP = codexServers(codexURL, "true", `"http_headers":{"X-Muster-Client":"codex","Authorization":"Bearer hunter2hunter2"}`)
	r = runDoctorAgainst(t, healthyMuster(), fs, doctorOpts{prepare: func(home string) {
		if err := errors.Join(os.MkdirAll(filepath.Join(home, ".codex"), 0o700), os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("x"), 0o600),
			os.Chmod(filepath.Join(home, ".codex", "config.toml"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}})
	if r.status("codex-mcp") != statusFail || !strings.Contains(r.stderr, "which others on this machine can read") || strings.Contains(r.stderr, "hunter2") {
		t.Fatalf("a secret in a file others can read: %s", r.stderr)
	}
}

// TestTheCodexEntryIsTheOneTheDocsHave: what doctor prints is what INSTALL.md and
// docs/mirroring.md tell a person to write, and
// it holds no secret.
func TestTheCodexEntryIsTheOneTheDocsHave(t *testing.T) {
	const want = `[mcp_servers.muster]
url = "http://127.0.0.1:47823/mcp"
http_headers = { "X-Muster-Client" = "codex" }
http_headers_helper = "printf '{\"Authorization\":\"Bearer %s\"}' \"$(cat '<path>')\""
tool_timeout_sec = 660`
	if got := codexMCPEntry("127.0.0.1:47823", "<path>"); got != want {
		t.Errorf("doctor's entry:\n%s\nwant\n%s", got, want)
	}
	// INSTALL.md leaves the address to doctor, which knows it.
	for f, want := range map[string]string{"INSTALL.md": strings.Replace(want, "127.0.0.1:47823", "<address>", 1), filepath.Join("docs", "mirroring.md"): want} {
		b, err := os.ReadFile(filepath.Join("..", "..", f))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s does not have the entry doctor prints", f)
		}
	}
}
