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

// podRoot is where files outside the volume are looked for.
const podRoot = "/"

// podScript is podCommand for a shell script.
func (a *Adapter) podScript(ctx context.Context, ag agents.Agent, within time.Duration, what, script string, args ...string) (string, error) {
	return a.podCommand(ctx, ag, within, what, append([]string{"sh", "-c", script, "sh"}, args...))
}

// podCommand runs cmd in ag's container and returns what it printed; its error
// carries the command's own words, never a file's.
func (a *Adapter) podCommand(ctx context.Context, ag agents.Agent, within time.Duration, what string, cmd []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	var out, errb bytes.Buffer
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
// many files and bytes that was. What it refuses to keep is a *podstate.Refused.
func (a *Adapter) KeepOutside(ctx context.Context, ag agents.Agent) (files, size int64, err error) {
	out, err := a.podCommand(ctx, ag, podstate.KeepTimeout, "keeping the files outside the volume",
		podstate.KeepCommand(podRoot, podstate.KeepDir, podHome, podstate.KeepMaxBytes, podstate.KeepMaxFiles))
	if err != nil {
		return 0, 0, err
	}
	return podstate.Kept(out)
}

// RestoreOutside puts back what KeepOutside kept.
func (a *Adapter) RestoreOutside(ctx context.Context, ag agents.Agent) (podstate.Restored, error) {
	out, err := a.podCommand(ctx, ag, podstate.RestoreTimeout, "putting back the files outside the volume",
		podstate.RestoreCommand(podRoot, podstate.KeepDir))
	if err != nil {
		return podstate.Restored{}, err
	}
	return podstate.ReadRestored(out)
}
