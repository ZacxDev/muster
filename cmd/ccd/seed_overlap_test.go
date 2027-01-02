package main

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	overlapURL   = "http://muster.invalid:8106"
	overlapToken = "fixture-token-of-this-pod"
)

// hasThisPodsEntry: a CLI that reads this state now can connect to muster.
func hasThisPodsEntry(configDir string) bool {
	st, err := readJSONObject(filepath.Join(configDir, ".claude.json"), nil)
	if err != nil {
		return false
	}
	servers, _ := st["mcpServers"].(map[string]any)
	return reflect.DeepEqual(servers["muster"], map[string]any{"type": "http", "url": "http://muster.invalid:8106/mcp",
		"headers": map[string]any{"X-Muster-Token": overlapToken, "X-Muster-CC-Start": "${CCD_CLI_START:-}", "X-Muster-CC-Lane": "${CCD_LANE:-}"}})
}

// oldCLI is the closing CLI of the pod before this one, part-way through its save: it
// has read .claude.json. The returned save renames its copy into place.
func oldCLI(t *testing.T, configDir string) (save func()) {
	t.Helper()
	path := filepath.Join(configDir, ".claude.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
			t.Error(err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Error(err)
		}
	}
}

// olderStates are what the old pod may have had in the file.
var olderStates = map[string]string{
	"no entry":          `{"numStartups":7,"hasCompletedOnboarding":true}`,
	"another pod's own": `{"numStartups":7,"mcpServers":{"mine":{"type":"http","url":"http://mine.invalid"},"muster":{"type":"http","url":"http://muster.invalid:8106/mcp","headers":{"X-Muster-Token":"fixture-token-of-before"}}}}`,
}

// overlapped is a config dir on which this pod's real seed ran between the old CLI's
// read and its save.
func overlapped(t *testing.T, older string) (configDir string, save func()) {
	t.Helper()
	t.Setenv(envConnectURL, overlapURL+"/")
	t.Setenv(envAgentToken, overlapToken)
	cfg := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfg, ".claude.json"), []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	save = oldCLI(t, cfg)
	seedInto(t, cfg, t.TempDir())
	if !hasThisPodsEntry(cfg) {
		t.Fatal("control: the seed did not register muster's server")
	}
	return cfg, save
}

// bootingPane is a pane whose CLI reads its configuration as it starts, and has muster's
// tools only if the entry it read is this pod's.
type bootingPane struct {
	*killablePane
	configDir string
	booting   func(n int) // the n-th CLI process runs, and has not read its configuration
	connected []bool      // by start; guarded by killablePane.mu
}

func (p *bootingPane) boot() {
	p.mu.Lock()
	n := p.starts
	p.mu.Unlock()
	p.booting(n)
	ok := hasThisPodsEntry(p.configDir)
	p.mu.Lock()
	p.connected = append(p.connected, ok)
	p.mu.Unlock()
}

func (p *bootingPane) Start(ctx context.Context, dir string, argv []string) (paneRef, error) {
	ref, err := p.killablePane.Start(ctx, dir, argv)
	p.boot()
	return ref, err
}

func (p *bootingPane) Respawn(ctx context.Context, ref paneRef, dir string, argv []string) error {
	err := p.killablePane.Respawn(ctx, ref, dir, argv)
	p.boot()
	return err
}

func (p *bootingPane) starting() []bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.connected)
}

// 🔴 A SEED THAT THE OLD POD'S CLOSING CLI UNDID IS PUT RIGHT BY ccd. The save lands
// before this pod's CLI is started, and then nobody notices; or between ccd's look and
// the CLI's own, and then the first turn is refused, the CLI is started again, and the
// next one has the tools.
func TestASeedUndoneByTheOldPodsCLIIsPutRight(t *testing.T) {
	for name, older := range olderStates {
		for _, c := range []struct {
			when   string
			during int // the start the save lands in; 0: before the first
			want   []bool
		}{
			{"before the CLI starts", 0, []bool{true}},
			{"while the CLI starts", 1, []bool{false, true}},
		} {
			t.Run(name+", "+c.when, func(t *testing.T) {
				cfg, save := overlapped(t, older)
				pane := &bootingPane{killablePane: newKillablePane(), configDir: cfg}
				close(pane.gate) // a respawn returns at once
				pane.booting = func(n int) {
					if n == c.during {
						save()
					}
				}
				if c.during == 0 {
					save()
				}
				old := terminateCLI
				terminateCLI = func(int) error { pane.mu.Lock(); pane.dead = true; pane.mu.Unlock(); return nil }
				t.Cleanup(func() { terminateCLI = old })
				gate := newToolGate(overlapURL, overlapToken)
				gate.bound, gate.retry = 300*time.Millisecond, time.Millisecond
				gate.ask = func(ctx context.Context, _ string) toolAnswer {
					select { // not the busy loop that an answer at once would be
					case <-ctx.Done():
					case <-time.After(5 * time.Millisecond):
					}
					if at := pane.starting(); len(at) > 0 && at[len(at)-1] {
						return heldTools
					}
					return toolAnswer{}
				}
				s, sup := gatedPrimaryIn(t, pane, gate, 4321, cfg)
				for i, connected := range c.want {
					if i > 0 {
						waitUntil(t, "the restart", func() bool { _, ok := sup.inputPane(); return ok && len(pane.starting()) == i+1 })
						s.onHook(hookEvent{Event: "SessionStart", SessionID: "11111111-2222-4333-8444-555555555555"})
					}
					// Typed, and never submitted by this pane: a 504.
					want := http.StatusGatewayTimeout
					if !connected {
						want = http.StatusServiceUnavailable
					}
					if a := <-goTurn(t, s); a.code != want {
						t.Fatalf("turn %d: %d %s, want %d; the CLI had this pod's entry at each start: %v", i+1, a.code, a.body, want, pane.starting())
					}
				}
				if got := pane.starting(); !slices.Equal(got, c.want) {
					t.Errorf("the CLI had this pod's entry at each start: %v, want %v", got, c.want)
				}
				// Only the entry is put back: what the CLI and its user keep there stays.
				st := readObj(t, filepath.Join(cfg, ".claude.json"))
				if mine := strings.Contains(older, `"mine"`); st["numStartups"] != 7.0 || mine != (st["mcpServers"].(map[string]any)["mine"] != nil) {
					t.Errorf("the rest of the state was changed: %v", st)
				}
			})
		}
	}
}

// TestASessionThatTakesTheEntryFromTheFileGetsThisPods: a chat lane and an opencode
// session copy it, and no CLI need have started since the save.
func TestASessionThatTakesTheEntryFromTheFileGetsThisPods(t *testing.T) {
	for name, older := range olderStates {
		t.Run(name, func(t *testing.T) {
			cfg, save := overlapped(t, older)
			save()
			path, err := writeLaneMCPConfig(cfg, "id", "key", "secret")
			if err != nil {
				t.Fatalf("a chat lane: %v", err)
			}
			if b, _ := os.ReadFile(path); !strings.Contains(string(b), overlapToken) {
				t.Errorf("a chat lane starts with %s", b)
			}
			save()
			oc, err := opencodeMCPServers(cfg, "key")
			if err != nil {
				t.Fatalf("an opencode session: %v", err)
			}
			if h := oc["muster"].(map[string]any)["headers"].(map[string]any); h["X-Muster-Token"] != overlapToken {
				t.Errorf("an opencode session starts with %v", h)
			}
		})
	}
}

// TestTheStateIsWrittenOnlyToPutTheEntryRight: every write may undo a running CLI's own
// save, so there is none when the entry is there, and none in a pod that has no store.
func TestTheStateIsWrittenOnlyToPutTheEntryRight(t *testing.T) {
	check := func(what, cfg string) {
		t.Helper()
		path := filepath.Join(cfg, ".claude.json")
		was, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := registeredState(cfg); err != nil {
			t.Fatal(err)
		}
		if is, err := os.Stat(path); err != nil || !os.SameFile(was, is) {
			t.Errorf("%s: the file was written again (%v)", what, err)
		}
	}
	cfg, save := overlapped(t, olderStates["no entry"])
	check("the entry is there", cfg)
	save()
	t.Setenv(envConnectURL, "")
	check("no store", cfg)
}

// claudeStateReaders is the LEDGER of the functions that name .claude.json.
// 🔴 It fails when the set grows or shrinks: whoever starts a CLI or takes muster's entry
// reads it by registeredState, or the entry may be another pod's.
var claudeStateReaders = map[string]string{
	"runSeed":         "names the file in its answer",
	"seed":            "writes it",
	"checkSeed":       "checks it as it is",
	"registeredState": "puts the entry right",
	"toolsDisabled":   "reads what the CLI's user turned off, not the entry",
}

func TestTheClaudeStateIsReadInOnePlace(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "opencode_check.go" { // a check on a fixture of its own
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range tree.Decls {
			name := f + " (outside a function)"
			if fn, ok := d.(*ast.FuncDecl); ok {
				name = fn.Name.Name
			}
			ast.Inspect(d, func(n ast.Node) bool {
				if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
					if s, _ := strconv.Unquote(l.Value); s == ".claude.json" {
						found[name] = true
					}
				}
				return true
			})
		}
	}
	for name := range found {
		if claudeStateReaders[name] == "" {
			t.Errorf("%s names .claude.json and is not in the ledger: should it use registeredState?", name)
		}
	}
	for name := range claudeStateReaders {
		if !found[name] {
			t.Errorf("the ledger names %s, which does not name .claude.json any more", name)
		}
	}
}
