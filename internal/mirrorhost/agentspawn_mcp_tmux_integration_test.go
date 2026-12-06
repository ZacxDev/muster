//go:build tmuxit

package mirrorhost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// mcpStub is a stub claude that records, for the dispatch in its working
// directory's name: its argv (NUL-separated), MUSTER_SPAWN_MCP_SECRET, and a
// copy of the file after --mcp-config; then it stays.
func (r *spawnRig) mcpStub(t *testing.T) {
	t.Helper()
	stub := filepath.Join(r.tmp, "bin", "claude-mcp")
	R := r.recs
	body := "#!/bin/sh\nd=$(basename \"$PWD\")\n" +
		"printf '%s' \"$MUSTER_SPAWN_MCP_SECRET\" > " + R + "/$d.secret\n" +
		"prev=''; for a in \"$@\"; do [ \"$prev\" = --mcp-config ] && cp \"$a\" " + R + "/$d.cfg; prev=$a; done\n" +
		"printf '%s\\0' \"$@\" > " + R + "/$d.tmp && mv " + R + "/$d.tmp " + R + "/$d.argv\nexec sleep 300\n"
	if err := os.WriteFile(stub, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	r.c.cfg.AgentSpawn.ClaudeBin = stub
}

// TestTmuxASpawnedClaudeGetsItsOwnMirrorsMCPEndpoint, measured at TWO points,
// the default tmux server and a tenant's (the case found live: a host chief on
// a tenant's server reached the DEFAULT mirror's endpoint through the user's
// MCP configuration, which gives a pane of another server no tools). With
// this mirror's endpoint up (SetSpawnMCP), the real tmux window's claude is
// started with --mcp-config naming `muster` at THIS mirror's URL, gets the
// secret in MUSTER_SPAWN_MCP_SECRET and never as an argument, and the secret
// file is gone once it runs. Control: without the endpoint, no --mcp-config
// and no secret.
func TestTmuxASpawnedClaudeGetsItsOwnMirrorsMCPEndpoint(t *testing.T) {
	for _, tenant := range []bool{false, true} {
		name := map[bool]string{false: "the default server", true: "a tenant's server"}[tenant]
		t.Run(name, func(t *testing.T) {
			r := newSpawnRig(t)
			if tenant {
				startTenantServer(t, tenantName)
				r.onTenant(tenantName)
			}
			r.mcpStub(t)
			// Control first: no endpoint.
			if _, e := r.spawn(t, 811, widgets(testPrompt)); e != nil {
				t.Fatalf("control spawn: %+v", e)
			}
			argv := r.waitArgv(t, 811)
			if slices.Contains(argv, "--mcp-config") {
				t.Fatalf("control, no endpoint: argv %q has --mcp-config", argv)
			}
			if b, _ := os.ReadFile(filepath.Join(r.recs, "811.secret")); len(b) != 0 {
				t.Fatalf("control, no endpoint: a secret reached claude: %q", b)
			}
			// The endpoint up: its own URL, a distinct port per point.
			src := filepath.Join(r.tmp, "mcp-secret")
			if err := os.WriteFile(src, []byte(mcpFixtureSecret), 0o600); err != nil {
				t.Fatal(err)
			}
			url := "http://127.0.0.1:" + map[bool]string{false: "47921", true: "47922"}[tenant] + "/mcp"
			r.c.SetSpawnMCP(url, src)
			if _, e := r.spawn(t, 812, widgets(testPrompt)); e != nil {
				t.Fatalf("spawn with the endpoint: %+v", e)
			}
			argv = r.waitArgv(t, 812)
			i := slices.Index(argv, "--mcp-config")
			if i < 0 || i+1 >= len(argv) || argv[i+1] == "--session-id" {
				t.Fatalf("argv %q: no --mcp-config <file>", argv)
			}
			for _, a := range argv {
				if strings.Contains(a, mcpFixtureSecret) {
					t.Fatalf("the secret is an argv word: %q", argv)
				}
			}
			if last := argv[len(argv)-1]; last != testPrompt {
				t.Fatalf("the prompt is not the last argument: %q", last)
			}
			cfg, err := os.ReadFile(filepath.Join(r.recs, "812.cfg"))
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				MCPServers map[string]struct {
					URL string `json:"url"`
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal(cfg, &doc); err != nil || doc.MCPServers["muster"].URL != url {
				t.Fatalf("config %s (%v): want muster at %s", cfg, err, url)
			}
			if b, _ := os.ReadFile(filepath.Join(r.recs, "812.secret")); string(b) != mcpFixtureSecret {
				t.Fatalf("MUSTER_SPAWN_MCP_SECRET in claude = %q", b)
			}
			ns := ""
			if tenant {
				ns = "tenant-" + tenantName + "-"
			}
			if _, err := os.Stat(filepath.Join(promptDir(r.c.cfg.AgentSpawn.RuntimeDir), ns+strconv.Itoa(812)+".mcp")); !os.IsNotExist(err) {
				t.Fatalf("the secret file is still there: %v", err)
			}
		})
	}
}

// waitArgv is the mcp stub's argv for dispatch d, once it has run.
func (r *spawnRig) waitArgv(t *testing.T, d int64) []string {
	t.Helper()
	p := filepath.Join(r.recs, strconv.FormatInt(d, 10)+".argv")
	waitFor(t, "the stub to record its argv", func() bool { _, err := os.Stat(p); return err == nil })
	b, _ := os.ReadFile(p)
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}
