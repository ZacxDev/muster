package host

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirrorhost"
)

// TestTheDaemonHandsTheSpawnerItsLauncherArgs: what SetLauncherArgs set (the
// muster binary's host role sets "host") is what the daemon's agent spawner
// is built with, so a spawned opencode window runs `<muster> host opencode …`;
// the muster-mirror binary sets nothing and its windows run `<muster-mirror>
// opencode …`, as before.
func TestTheDaemonHandsTheSpawnerItsLauncherArgs(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMUX_TMPDIR", tmp)
	t.Setenv("TMUX", "")
	prevC, prevN, prevL := runContext, newMirrorClient, launcherArgs
	t.Cleanup(func() { runContext, newMirrorClient, launcherArgs = prevC, prevN, prevL })
	runContext = func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, cancel
	}
	errStop := errors.New("stop: the config was read")
	for _, c := range []struct {
		name string
		set  []string
		want []string
	}{
		{"the muster binary's host role", []string{"host"}, []string{"host"}},
		{"the muster-mirror binary", nil, nil},
	} {
		launcherArgs = nil
		if c.set != nil {
			SetLauncherArgs(c.set...)
		}
		var got *mirrorhost.Config
		newMirrorClient = func(cfg mirrorhost.Config) (*mirrorhost.Client, error) {
			got = &cfg
			return nil, errStop
		}
		_, _, errs := runWith(t, map[string]string{envURL: "https://m.example", envToken: "mmt_" + strings.Repeat("A", 43), envHost: "laptop",
			envInteractive: "1", envAgentSpawn: "1", envAgentSpawnRepos: "acme/widgets",
			"XDG_RUNTIME_DIR": filepath.Join(tmp, "run"), "XDG_DATA_HOME": filepath.Join(tmp, "data"), "XDG_STATE_HOME": filepath.Join(tmp, "state"),
			envAgentSpawnRoots: filepath.Join(tmp, "src"), "HOME": tmp})
		if got == nil {
			t.Fatalf("%s: the daemon never built its client; log:\n%s", c.name, errs)
		}
		if !slices.Equal(got.AgentSpawn.LauncherArgs, c.want) {
			t.Errorf("%s: the spawner's LauncherArgs are %q, want %q", c.name, got.AgentSpawn.LauncherArgs, c.want)
		}
		if !got.AgentSpawn.Enabled {
			t.Errorf("%s: control: -agent-spawn did not reach the spawner config", c.name)
		}
	}
}
