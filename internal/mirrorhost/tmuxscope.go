package mirrorhost

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// A TMUX SERVER MUSTER-MIRROR STARTS RUNS OUTSIDE MUSTER-MIRROR'S SERVICE.
//
// install.sh runs muster-mirror as the systemd user unit
// muster-mirror.service with the default KillMode=control-group, and every
// re-run (an update) restarts it. A process muster-mirror starts is in that
// unit's cgroup — and a tmux SERVER started by one of its `new-session`s
// (when no server runs yet: a resume, or a spawn whose server exited) stays
// there, with every window in it. The restart would then kill the server, the
// agents in it, and an update agent mid-update (internal/api updates.go): the
// upgrade lands, its check and its report never do.
//
// So a `new-session` that may START a server runs through
// `systemd-run --user --scope --collect`: the server is born in a scope of its
// own, which outlives muster-mirror's restarts and ends when the server
// exits. Only when muster-mirror itself runs under systemd (INVOCATION_ID)
// and a probe `systemd-run --user --scope -- true` succeeds; otherwise (no
// systemd, no user bus, macOS) tmux runs as before. A command on a running
// server (new-window, and new-session where one runs) starts no server, and
// never goes through it.

// scopeArgv is the words before tmux's own argv for a command that may start
// a server: systemd-run's, or nil to run tmux directly. Decided once per
// process. A test binary never detects it (a CI runner may itself run under
// systemd): a test that wants it sets scopeArgv.
var scopeArgv = sync.OnceValue(func() []string {
	if testing.Testing() {
		return nil
	}
	return detectScope(os.Getenv, exec.LookPath, probeScope)
})

// detectScope is scopeArgv's decision: under a systemd unit (INVOCATION_ID
// set), with systemd-run on PATH, whose probe succeeds.
func detectScope(getenv func(string) string, lookPath func(string) (string, error), probe func(bin string) error) []string {
	if getenv("INVOCATION_ID") == "" {
		return nil
	}
	bin, err := lookPath("systemd-run")
	if err != nil || probe(bin) != nil {
		return nil
	}
	return []string{bin, "--user", "--scope", "--quiet", "--collect", "--"}
}

// probeScope runs `systemd-run --user --scope -- true`: the user manager
// answers and may make a scope.
func probeScope(bin string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, bin, "--user", "--scope", "--quiet", "--collect", "--", "true").Run()
}

// serverStartCommand is the program and argv of tmux args on t's server,
// through scope when it is set: tmux by its absolute path (the scope's
// command is exec'd by systemd-run, with the client's env, which may hold no
// PATH).
func (t Tmux) serverStartCommand(scope, args []string) (string, []string, error) {
	argv := append(t.server(), args...)
	if len(scope) == 0 {
		return t.bin(), argv, nil
	}
	tmux, err := exec.LookPath(t.bin())
	if err != nil {
		return "", nil, err
	}
	return scope[0], append(append(append([]string{}, scope[1:]...), tmux), argv...), nil
}

// runServerEnv is runEnv for a tmux command that may START a server
// (new-session): through the scope when muster-mirror runs under systemd.
func (t Tmux) runServerEnv(ctx context.Context, env []string, args ...string) (string, error) {
	name, argv, err := t.serverStartCommand(scopeArgv(), args)
	if err != nil {
		return "", fmt.Errorf("tmux %s: %v", args[0], err)
	}
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("tmux %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
