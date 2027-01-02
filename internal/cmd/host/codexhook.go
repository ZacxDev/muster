package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ZacxDev/muster/internal/mirrorhost"
	"github.com/ZacxDev/muster/internal/mirrorpath"
)

// `muster-mirror codex-hook` is what Codex runs as its SessionStart and its
// PermissionRequest hook (docs/mirroring.md, "Approving Codex's commands from muster"):
//
//   - at SessionStart it records which conversation this pane is in
//     (mirrorhost.RecordCodexSession), and returns at once;
//   - at PermissionRequest it asks this machine's muster-mirror, which holds it while
//     you can answer in muster (mirrorhost.AskCodexHook), and prints your answer.
//
// It talks to nothing but that local process, finding it by the record the process
// left for `muster-mirror ask` (hookconfig.go), by this pane's tmux server.
//
// 🔴 EXIT STATUS 0, AND NOTHING ON STANDARD OUTPUT BUT YOUR OWN ANSWER. Codex takes
// status 2 with a message for a refusal, which is also how a Go program dies: so a
// panic is caught, and everything that goes wrong leaves the question to the terminal.

// codexAsksNobody is the permission_mode Codex 0.180.0 gives its hooks under
// approval_policy "never", and "default" under every other (measured). Codex then runs
// this hook before it refuses by itself what needs approval, so waiting would only
// hold that up.
const codexAsksNobody = "bypassPermissions"

func runCodexHook(args []string, getenv func(string) string, in io.Reader, out, stderr io.Writer) (code int) {
	logf := func(f string, a ...any) { fmt.Fprintf(stderr, "muster-mirror codex-hook: "+f+"\n", a...) }
	defer func() {
		if r := recover(); r != nil {
			logf("internal error, the terminal asks: %v", r)
			code = 0
		}
	}()
	if len(args) > 0 {
		fmt.Fprintln(stderr, "usage: muster-mirror codex-hook\n\nCodex runs this as its SessionStart and PermissionRequest hook, with the event on standard input.\nSetting it up: docs/mirroring.md, \"Approving Codex's commands from muster\".")
		return 0
	}
	input, err := io.ReadAll(io.LimitReader(in, 1<<20))
	if err != nil {
		logf("read the event: %v", err)
		return 0
	}
	var ev struct {
		Name    string `json:"hook_event_name"`
		Session string `json:"session_id"`
		Mode    string `json:"permission_mode"`
	}
	if err := json.Unmarshal(input, &ev); err != nil {
		logf("the event is not JSON: %v", err)
		return 0
	}
	if ev.Name == "PermissionRequest" && ev.Mode == codexAsksNobody {
		logf("nothing to ask: this session's approval policy is never")
		return 0
	}
	rec, err := chooseHookConfig(getenv, os.Getuid(), logf)
	if err != nil {
		logf("this pane is in no muster: %v", err)
		return 0
	}
	dir, pane := mirrorpath.CodexHookDir(rec.Path), getenv("TMUX_PANE")
	switch ev.Name {
	case "SessionStart":
		if err := mirrorhost.RecordCodexSession(dir, "/proc", os.Getpid(), pane, ev.Session, time.Now()); err != nil {
			logf("not recorded: %v", err)
		}
	case "PermissionRequest":
		token, err := recordToken(rec, getenv)
		if err != nil {
			logf("%v; the terminal asks", err)
			return 0
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
		defer stop()
		if err := mirrorhost.AskCodexHook(ctx, dir, token, pane, input, out); err != nil {
			logf("the terminal asks: %v", err)
		}
	default:
		logf("nothing to do for %.40q", ev.Name)
	}
	return 0
}

// recordToken is the mirror token of the daemon that wrote rec, by `muster-mirror
// ask`'s rules: a per-tenant record's own file and nothing else; the legacy record's,
// else MUSTER_MIRROR_TOKEN, else DefaultTokenFile.
func recordToken(rec chosenHook, getenv func(string) string) (string, error) {
	path := rec.TokenFile
	if path == "" {
		if rec.PerTenant {
			return "", fmt.Errorf("the record %s names no token file", rec.Path)
		}
		if t := strings.TrimSpace(getenv(envToken)); t != "" {
			return t, nil
		}
		path = DefaultTokenFile
	}
	b, err := os.ReadFile(expandHome(path))
	if err != nil {
		return "", fmt.Errorf("cannot read the mirror token file: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}
