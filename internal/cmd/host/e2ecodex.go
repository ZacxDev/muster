//go:build e2emirror

package host

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/mirrorhost"
)

// CODEX WINDOWS IN THE BROWSER SUITE, for a per-window fake
// (MUSTER_MIRROR_E2E_WINDOWS_FILE): MUSTER_MIRROR_E2E_CODEX_WINDOWS_FILE adds
// Codex windows, one a line, re-read on every listing:
//
//	<session>|<window id>|<index>|<active 0/1>|<activity unix secs>|<session files>|<pane title>
//
// Several session files (a subagent's beside its root's) are parted by a ";".
// The fake plays tmux and the process (the pane, its title, the session file the
// TUI holds open). The binding, the status and the rendered view are the host's
// own, over the synthetic session file the spec writes. MUSTER_MIRROR_E2E_CODEX_PROC
// is a proc filesystem root whose process 1 is that TUI (its exe and environ): what
// a send to it runs.
var (
	e2eCodexOnce sync.Once
	e2eCodex     *mirrorhost.CodexSource
)

// CodexSource implements mirrorhost.CodexSourcer: what those windows are read with, so
// Codex's hook (`muster-mirror codex-hook`, a real one the spec runs) can ask about
// them. Nobody is ever at a fake terminal (LastInput).
func (windowFake) CodexSource() *mirrorhost.CodexSource {
	e2eCodexOnce.Do(func() { e2eCodex = mirrorhost.NewCodexSource() })
	return e2eCodex
}

func (windowFake) LastInput(context.Context, string) (time.Time, error) { return time.Time{}, nil }

func codexWindowsE2E() []mirrorhost.WindowInfo {
	file := os.Getenv("MUSTER_MIRROR_E2E_CODEX_WINDOWS_FILE")
	if file == "" {
		return nil
	}
	src := windowFake{}.CodexSource()
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var out []mirrorhost.WindowInfo
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.SplitN(strings.TrimRight(line, "\r"), "|", 7)
		if len(f) != 7 {
			continue
		}
		index, _ := strconv.Atoi(f[2])
		activity, _ := strconv.ParseInt(f[4], 10, 64)
		var files []string
		if f[5] != "" {
			files = strings.Split(f[5], ";")
		}
		pane := windowFakePane(f[0], f[1])
		ap := mirrorhost.ResolveCodexPane(src, pane, 0, f[6], files)
		ap.Codex.Proc = os.Getenv("MUSTER_MIRROR_E2E_CODEX_PROC")
		out = append(out, mirrorhost.WindowInfo{Session: f[0], ID: f[1], Index: index, Active: f[3] == "1", Command: "codex",
			Activity: activity, Pane: pane, PanePID: 1, Agent: &ap})
	}
	return out
}
