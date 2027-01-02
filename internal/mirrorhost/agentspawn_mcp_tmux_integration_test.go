//go:build tmuxit

package mirrorhost

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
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

// TestTmuxOnlyTheChiefsClaudeLoadsItsMirrorsMCPServerAlone, at the default
// tmux server and a tenant's: with this mirror's endpoint up, the CHIEF's
// claude in a real window is started with `--strict-mcp-config` right before
// `--mcp-config <file>`, and that file names one server, `muster`, at THIS
// mirror's URL; so is an officer instance's (its lean context, officerContext,
// which keeps its slash commands, /exit among them), unless its type grants the full context; an
// agent the chief starts and a full-context officer get --mcp-config but
// never --strict-mcp-config (they keep the user's servers).
// And without the endpoint the chief is REFUSED, unavailable, with the cause
// in the reply and the log, and no window: never started on the user's own
// MCP configuration. Control for that refusal: an officer's scratch spawn
// without the endpoint is still started.
func TestTmuxOnlyTheChiefsClaudeLoadsItsMirrorsMCPServerAlone(t *testing.T) {
	const strict = "--strict-mcp-config"
	const noMCP = "the chief needs this mirror's MCP endpoint (-mcp-listen), which is not up: it is never started with the user's own MCP servers"
	chief := mirror.AgentSpawnReq{Runtime: mirror.SpawnRuntimeClaude, Prompt: mirror.ChiefSpawnPreface + ".\n\nYou are chief", Name: "chief", Scratch: true}
	officer := mirror.AgentSpawnReq{Runtime: mirror.SpawnRuntimeClaude, Prompt: mirror.OfficerSpawnPreface + ".\n\nYou are officer sentinel:sessions", Name: "officer-sentinel-sessions-1", Scratch: true}
	fullOfficer := officer
	fullOfficer.FullContext = true
	for _, tenant := range []bool{false, true} {
		name := map[bool]string{false: "the default server", true: "a tenant's server"}[tenant]
		t.Run(name, func(t *testing.T) {
			r := newSpawnRig(t)
			if tenant {
				startTenantServer(t, tenantName)
				r.onTenant(tenantName)
			}
			r.mcpStub(t)
			r.c.cfg.AgentSpawn.Rate, r.c.cfg.AgentSpawn.OfficerRate = "100/10m", "100/10m"
			logs := &syncBuffer{}
			r.c.log = log.New(logs, "", 0)
			windows := func() int {
				return len(strings.Fields(r.tmux(t, "list-windows", "-a", "-F", "#{window_id}")))
			}
			// No endpoint: the chief is refused, and starts nothing.
			before := windows()
			if _, e := r.spawn(t, 821, chief); e == nil || e.code != mirror.SpawnUnavailable || e.detail != noMCP {
				t.Fatalf("a chief with no endpoint: %+v; want unavailable %q", e, noMCP)
			}
			if n := windows(); n != before {
				t.Fatalf("a refused chief left %d window(s) (was %d)", n, before)
			}
			if !strings.Contains(logs.String(), "spawn for dispatch 821 refused: "+noMCP) {
				t.Fatalf("the refusal is not in the log: %q", logs.String())
			}
			if _, err := os.Stat(filepath.Join(r.recs, "821.argv")); !os.IsNotExist(err) {
				t.Fatalf("a refused chief's claude ran: %v", err)
			}
			// Control: an officer without the endpoint still starts, on the
			// user's configuration as before.
			if _, e := r.spawn(t, 822, officer); e != nil {
				t.Fatalf("control, an officer with no endpoint: %+v", e)
			}
			if argv := r.waitArgv(t, 822); slices.Contains(argv, "--mcp-config") || slices.Contains(argv, strict) || slices.Contains(argv, "--disable-slash-commands") {
				t.Fatalf("control, an officer with no endpoint: argv %q (want no MCP words, and its slash commands kept)", argv)
			}
			// The endpoint up.
			src := filepath.Join(r.tmp, "mcp-secret")
			if err := os.WriteFile(src, []byte(mcpFixtureSecret), 0o600); err != nil {
				t.Fatal(err)
			}
			url := "http://127.0.0.1:" + map[bool]string{false: "47931", true: "47932"}[tenant] + "/mcp"
			r.c.SetSpawnMCP(url, src)
			if _, e := r.spawn(t, 823, chief); e != nil {
				t.Fatalf("the chief with the endpoint: %+v", e)
			}
			argv := r.waitArgv(t, 823)
			i := slices.Index(argv, strict)
			if i < 0 || i+2 >= len(argv) || argv[i+1] != "--mcp-config" || slices.Index(argv, "--mcp-config") != i+1 {
				t.Fatalf("the chief's argv %q: want %s immediately before the one --mcp-config <file>", argv, strict)
			}
			cfg, err := os.ReadFile(filepath.Join(r.recs, "823.cfg"))
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				MCPServers map[string]struct {
					URL string `json:"url"`
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal(cfg, &doc); err != nil || len(doc.MCPServers) != 1 || doc.MCPServers["muster"].URL != url {
				t.Fatalf("the chief's config %s (%v): want muster alone, at %s", cfg, err, url)
			}
			if b, _ := os.ReadFile(filepath.Join(r.recs, "823.secret")); string(b) != mcpFixtureSecret {
				t.Fatalf("MUSTER_SPAWN_MCP_SECRET in the chief = %q", b)
			}
			// A lean officer: strict, like the chief; /exit still works.
			if _, e := r.spawn(t, 826, officer); e != nil {
				t.Fatalf("a lean officer with the endpoint: %+v", e)
			}
			if argv := r.waitArgv(t, 826); slices.Index(argv, strict) < 0 || slices.Index(argv, "--mcp-config") != slices.Index(argv, strict)+1 || slices.Contains(argv, "--disable-slash-commands") {
				t.Fatalf("a lean officer's argv %q: want %s before --mcp-config, and no --disable-slash-commands (it disables /exit)", argv, strict)
			}
			// An agent and a full-context officer: the endpoint, never strict.
			for d, req := range map[int64]mirror.AgentSpawnReq{824: widgets(testPrompt), 825: fullOfficer} {
				if _, e := r.spawn(t, d, req); e != nil {
					t.Fatalf("spawn %d with the endpoint: %+v", d, e)
				}
				argv := r.waitArgv(t, d)
				if !slices.Contains(argv, "--mcp-config") || slices.Contains(argv, strict) {
					t.Fatalf("spawn %d (%.30q): argv %q; want --mcp-config and no %s", d, req.Prompt, argv, strict)
				}
			}
		})
	}
}

// TestTmuxAChiefRefusedForNoMCPEndpointSpendsNoSpawnBudget (audit round 1,
// F1): the refusal of a chief without this mirror's MCP endpoint comes BEFORE
// the rate limit's admission. With -agent-spawn-rate 2/10m, two chiefs
// refused for it write no admit line, and once the endpoint is up the next
// two chiefs start (strict). Control, that the limit is live at 2: a third
// admitted chief is answered "rate limited".
func TestTmuxAChiefRefusedForNoMCPEndpointSpendsNoSpawnBudget(t *testing.T) {
	const noMCP = "the chief needs this mirror's MCP endpoint (-mcp-listen), which is not up: it is never started with the user's own MCP servers"
	chief := mirror.AgentSpawnReq{Runtime: mirror.SpawnRuntimeClaude, Prompt: mirror.ChiefSpawnPreface + ".\n\nYou are chief", Name: "chief", Scratch: true}
	r := newSpawnRig(t)
	r.mcpStub(t)
	r.c.cfg.AgentSpawn.Rate, r.c.cfg.AgentSpawn.OfficerRate = "2/10m", "100/10m"
	admits := func() []int64 {
		b, err := os.ReadFile(r.c.cfg.AgentSpawn.Log)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var l struct {
				Kind     string `json:"kind"`
				Dispatch int64  `json:"dispatch"`
			}
			if json.Unmarshal([]byte(line), &l) == nil && l.Kind == "admit" {
				out = append(out, l.Dispatch)
			}
		}
		return out
	}
	for _, d := range []int64{831, 832} {
		if _, e := r.spawn(t, d, chief); e == nil || e.code != mirror.SpawnUnavailable || e.detail != noMCP {
			t.Fatalf("chief %d with no endpoint: %+v; want unavailable %q", d, e, noMCP)
		}
	}
	if a := admits(); len(a) != 0 {
		t.Fatalf("refused chiefs were admitted (counted by the rate limit): %v", a)
	}
	src := filepath.Join(r.tmp, "mcp-secret")
	if err := os.WriteFile(src, []byte(mcpFixtureSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	r.c.SetSpawnMCP("http://127.0.0.1:47933/mcp", src)
	for _, d := range []int64{833, 834} {
		if _, e := r.spawn(t, d, chief); e != nil {
			t.Fatalf("chief %d once the endpoint is up: %+v; want started", d, e)
		}
		if argv := r.waitArgv(t, d); !slices.Contains(argv, "--strict-mcp-config") {
			t.Fatalf("chief %d: argv %q; want --strict-mcp-config", d, argv)
		}
	}
	if a := admits(); !slices.Equal(a, []int64{833, 834}) {
		t.Fatalf("admitted %v; want [833 834]", a)
	}
	if _, e := r.spawn(t, 835, chief); e == nil || e.code != mirror.SpawnUnavailable || !strings.HasPrefix(e.detail, "rate limited: 2 spawns") {
		t.Fatalf("control, a third admitted chief within 2/10m: %+v; want rate limited", e)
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
