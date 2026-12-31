package agentprovision

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/agentspec"
	"github.com/ZacxDev/muster/internal/podstate"
	"github.com/ZacxDev/muster/internal/provision"
)

// WHAT A SLEEP ASKS OF AN AGENT'S CONTAINER, AND CARRIES OVER IT
// (internal/podstate holds the scripts and what their answers mean).

// podHome is the claude-code image's HOME (its Dockerfile's ENV).
const podHome = "/home/node"

// podRoot is where files outside the volume are looked for; a test points it at
// a directory of its own.
var podRoot = "/"

// podScript runs script in ag's container and returns what it printed; its
// error carries the script's own words, never a file's.
func (a *Adapter) podScript(ctx context.Context, ag agents.Agent, within time.Duration, what, script string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	var out, errb bytes.Buffer
	cmd := append([]string{"sh", "-c", script, "sh"}, args...)
	if err := provision.Exec(ctx, a.driver, agents.RefOf(ag), cmd, nil, &out, io.Writer(&errb)); err != nil {
		if why := strings.TrimSpace(errb.String()); why != "" {
			return "", fmt.Errorf("agentprovision: %s of %s: %s (%w)", what, ag.Name, why, err)
		}
		return "", fmt.Errorf("agentprovision: %s of %s: %w", what, ag.Name, err)
	}
	return out.String(), nil
}

// podReadTimeout bounds one look at a container.
const podReadTimeout = 20 * time.Second

// Leftovers is every process of ag's container that is neither known
// infrastructure nor one of clis (podstate.Leftovers).
func (a *Adapter) Leftovers(ctx context.Context, ag agents.Agent, clis []agents.CLIState) ([]podstate.Proc, error) {
	out, err := a.podScript(ctx, ag, podReadTimeout, "the processes", podstate.ProcScript)
	if err != nil {
		return nil, err
	}
	return podstate.Leftovers(out, clis)
}

// PendingTimer is what will make ag's CLI speak again by itself, "" for nothing.
func (a *Adapter) PendingTimer(ctx context.Context, ag agents.Agent) (string, error) {
	out, err := a.podScript(ctx, ag, podReadTimeout, "the timers", podstate.TimerScript, agentspec.ClaudeCodeConfigPath)
	if err != nil {
		return "", err
	}
	return podstate.PendingTimer(out, time.Now())
}

// KeepOutside archives onto ag's volume what it made outside it, and says how
// many files and bytes that was.
func (a *Adapter) KeepOutside(ctx context.Context, ag agents.Agent) (files, size int64, err error) {
	out, err := a.podScript(ctx, ag, podstate.KeepTimeout, "keeping the files outside the volume", podstate.KeepScript,
		podstate.KeepArgs(podRoot, podstate.KeepDir, podHome, podstate.KeepMaxBytes, podstate.KeepMaxFiles)...)
	if err != nil {
		return 0, 0, err
	}
	if _, err := fmt.Sscanf(out, "kept %d %d", &files, &size); err != nil {
		return 0, 0, fmt.Errorf("agentprovision: keeping the files of %s outside its volume: no answer", ag.Name)
	}
	return files, size, nil
}

// RestoreOutside puts back what KeepOutside kept, and says how many archives
// that was: 0 when there is none.
func (a *Adapter) RestoreOutside(ctx context.Context, ag agents.Agent) (archives int, err error) {
	out, err := a.podScript(ctx, ag, podstate.RestoreTimeout, "putting back the files outside the volume", podstate.RestoreScript, podRoot, podstate.KeepDir)
	if err != nil {
		return 0, err
	}
	if _, err := fmt.Sscanf(out, "restored %d", &archives); err != nil {
		return 0, fmt.Errorf("agentprovision: putting back the files of %s: no answer", ag.Name)
	}
	return archives, nil
}
