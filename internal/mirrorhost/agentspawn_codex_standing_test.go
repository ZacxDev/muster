package mirrorhost

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// Codex AS THE CHIEF, AN OFFICER OR AN UPDATE AGENT (agentspawn_codex.go): what the host
// refuses, what it puts on the command line, and what it tells muster.

func stubExec(t *testing.T, path, body string) {
	t.Helper()
	must(t, os.WriteFile(path, []byte(body), 0o755))
}

// serversCodex is a codex that answers `mcp list --json` as 0.180.0 was measured doing:
// a server its words turn off is listed as not enabled. named are the owner's servers,
// stuck one that no word turns off.
func serversCodex(t *testing.T, stuck string, named ...string) (*Client, string) {
	t.Helper()
	home := t.TempDir()
	bin, args := filepath.Join(home, "codex"), filepath.Join(home, "args")
	s := "#!/bin/sh\nprintf '%s ' \"CODEX_HOME=$CODEX_HOME$MUSTER_MIRROR_TOKEN\" \"$@\" >> " + args + "; echo >> " + args + "\nall=\"$*\"\n" +
		"on() { case \"$all\" in *\"$1={enabled=false}\"*) echo false;; *) echo true;; esac; }\nprintf '[{\"name\":\"muster\",\"enabled\":true}'\n"
	for _, n := range named {
		s += "printf ',{\"name\":\"" + n + "\",\"enabled\":%s}' \"$(on '" + n + "')\"\n"
	}
	if stuck != "" {
		s += "printf ',{\"name\":\"" + stuck + "\",\"enabled\":true}'\n"
	}
	stubExec(t, bin, s+"echo ']'\n")
	return &Client{log: log.New(io.Discard, "", 0), cfg: Config{CodexHome: home}}, bin
}

func TestMustersServerIsTheOnlyOneAChiefsCodexLoads(t *testing.T) {
	t.Setenv("MUSTER_MIRROR_TOKEN", "the mirror's own")
	mcp := []string{"-c", "mcp_servers.muster={enabled=true}"}
	extras := []string{"--disable", "plugins", "--disable", "apps", "--disable", "skill_mcp_dependency_install"}
	c, bin := serversCodex(t, "", "browser", "work_db")
	got, err := c.codexMusterAlone(context.Background(), bin, mcp)
	want := append(slices.Clone(extras), "-c", "mcp_servers={browser={enabled=false},work_db={enabled=false}}", "-c", "mcp_servers.muster={enabled=true}")
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%q, %v\nwant %q", got, err, want)
	}
	// The second question is asked with the run's very words, of the home it will read.
	b, _ := os.ReadFile(filepath.Join(c.cfg.CodexHome, "args"))
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if asked := "CODEX_HOME=" + c.cfg.CodexHome + " " + strings.Join(want, " ") + " mcp list --json"; len(lines) != 2 || strings.TrimSpace(lines[1]) != asked {
		t.Fatalf("asked\n%q\nwant the last to be\n%q", lines, asked)
	}

	c, bin = serversCodex(t, "")
	if got, err := c.codexMusterAlone(context.Background(), bin, mcp); err != nil || !slices.Equal(got, append(slices.Clone(extras), mcp...)) {
		t.Fatalf("no other server: %q, %v", got, err)
	}
}

// TestACodexThatMayLoadAnotherServerIsNotStarted: every answer but "muster alone".
func TestACodexThatMayLoadAnotherServerIsNotStarted(t *testing.T) {
	refused := func(name string, c *Client, bin string) {
		t.Helper()
		if got, err := c.codexMusterAlone(context.Background(), bin, nil); err == nil {
			t.Errorf("%s: started with %q", name, got)
		}
	}
	c, bin := serversCodex(t, "sticky")
	refused("one that stays on", c, bin)
	c, bin = serversCodex(t, "", `a.b`)
	refused("a name that is no plain key", c, bin)
	for name, answer := range map[string]string{
		"no muster":            `[{"name":"browser","enabled":false}]`,
		"muster off":           `[{"name":"muster","enabled":false}]`,
		"nothing on whether":   `[{"name":"muster","enabled":true},{"name":"browser"}]`,
		"not a list":           `{"servers":[]}`,
		"a word that is wrong": `Unknown feature flag`,
	} {
		c, bin := serversCodex(t, "")
		stubExec(t, bin, "#!/bin/sh\necho '"+answer+"'\n")
		refused(name, c, bin)
	}
	c, bin = serversCodex(t, "")
	stubExec(t, bin, "#!/bin/sh\necho '[{\"name\":\"muster\",\"enabled\":true}]'\nexit 1\n")
	refused("a failure", c, bin)
}

// TestOnlySomeRuntimesAreTheChief: from the request alone, before any git call.
func TestOnlySomeRuntimesAreTheChief(t *testing.T) {
	req := func(runtime, preface string) mirror.AgentSpawnReq {
		r := mirror.AgentSpawnReq{Runtime: runtime, Prompt: preface + ".", Name: "x", Scratch: true}
		if runtime == mirror.SpawnRuntimeOpenCode {
			r.Model = "openrouter/acme/model"
		}
		return r
	}
	for name, c := range map[string]struct {
		req  mirror.AgentSpawnReq
		ep   *spawnMCPEndpoint
		says string
	}{
		"opencode as the chief":        {req("opencode", mirror.ChiefSpawnPreface), &spawnMCPEndpoint{}, "the chief as opencode, which no host starts"},
		"opencode as an officer":       {req("opencode", mirror.OfficerSpawnPreface), &spawnMCPEndpoint{}, "an officer as opencode"},
		"Codex as the chief, no tools": {req("codex", mirror.ChiefSpawnPreface), nil, "the chief needs this mirror's MCP endpoint"},
		"an agent of the chief's":      {req("codex", mirror.SpawnPreface), &spawnMCPEndpoint{}, "starts with no repository"},
		// Control: past every check of the request, to the tmux server that is not there.
		"Codex as an officer": {req("codex", mirror.OfficerSpawnPreface), nil, "no tmux server"},
	} {
		u := newSpawnUnit(t)
		u.c.cfg.AgentSpawn.CodexBin = "/bin/sh"
		u.c.spawnMCP.Store(c.ep)
		if _, e := u.spawn(t, 5, c.req); e == nil || !strings.Contains(e.detail, c.says) {
			t.Errorf("%s: %+v", name, e)
		}
		if n := u.gitCalls(); n != 0 {
			t.Errorf("%s: git ran %d times", name, n)
		}
	}
}

// TestAHostSaysWhatElseTheChiefCanRunAs: only where Codex can be started AND sent to,
// with its own word on its sign-in, whether or not Claude Code is there.
func TestAHostSaysWhatElseTheChiefCanRunAs(t *testing.T) {
	for name, c := range map[string]struct {
		login     string
		config    string
		send, bin bool
		want      map[string]string
	}{
		"signed in":              {"exit 0", "", true, true, map[string]string{"codex": "yes"}},
		"not signed in":          {"echo 'Not logged in' >&2; exit 1", "", true, true, map[string]string{"codex": "no"}},
		"another provider":       {"echo 'Not logged in' >&2; exit 1", "model_provider = \"acme\"\n", true, true, map[string]string{"codex": "unknown"}},
		"an answer not known":    {"exit 2", "", true, true, map[string]string{"codex": "unknown"}},
		"it does not send to it": {"exit 0", "", false, true, nil},
		"no codex":               {"exit 0", "", true, false, nil},
	} {
		h := &hostSide{c: newSpawnUnit(t).c, ctx: context.Background(), version: 2}
		h.c.cfg.AgentSpawn.ClaudeBin = filepath.Join(t.TempDir(), "no-claude")
		home, proc := t.TempDir(), newFakeProc(t)
		must(t, os.MkdirAll(filepath.Join(proc.root, "self", "fd"), 0o755))
		if c.config != "" {
			must(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(c.config), 0o600))
		}
		h.c.cfg.Backend, h.c.cfg.CodexHome, h.c.cfg.CodexSend = Tmux{Claude: ClaudeLocator{Proc: proc.root}}, home, c.send
		h.c.cfg.AgentSpawn.CodexBin = filepath.Join(home, "codex")
		if c.bin {
			stubExec(t, h.c.cfg.AgentSpawn.CodexBin, "#!/bin/sh\n"+c.login+"\n")
		}
		got := h.spawnReadiness()
		if got.Unavailable != "" || got.Claude != mirror.ClaudeMissing {
			t.Fatalf("%s: control: %+v", name, got)
		}
		if len(got.Standing) != len(c.want) || got.Standing["codex"] != c.want["codex"] {
			t.Errorf("%s: %v, want %v", name, got.Standing, c.want)
		}
	}
}

// TestTheChiefsCodexKeepsItsSandbox: where the owner's own Codex has none, one started
// for muster itself has. A configuration that may be stricter is left alone.
func TestTheChiefsCodexKeepsItsSandbox(t *testing.T) {
	keep, some := []string{"--sandbox", "workspace-write"}, []string{"-c", `approval_policy="on-request"`}
	for name, c := range map[string]struct {
		home, system string
		want         []string
	}{
		"no sandbox":              {"sandbox_mode = \"danger-full-access\"\n", "", append(slices.Clone(some), keep...)},
		"no sandbox by a profile": {"default_permissions = \":danger-full-access\"\n", "", append(slices.Clone(some), keep...)},
		"none on this machine":    {"", "sandbox_mode = \"danger-full-access\"\n", append(slices.Clone(some), keep...)},
		"read-only":               {"sandbox_mode = \"read-only\"\n", "", some},
		"a profile of its own":    {"default_permissions = \"mine\"\n", "", some},
		"nothing said":            {"", "", some},
	} {
		home, system := t.TempDir(), t.TempDir()
		if c.home != "" {
			must(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(c.home), 0o600))
		}
		if c.system != "" {
			must(t, os.WriteFile(filepath.Join(system, "managed_config.toml"), []byte(c.system), 0o600))
		}
		if got := codexStandingLimits(some, home, system); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
