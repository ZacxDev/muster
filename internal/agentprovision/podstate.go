package agentprovision

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

// podPlace is where an agent's container keeps its files.
var podPlace = podstate.Place{Root: "/", Proc: "/proc", Home: podHome, Dir: podstate.KeepDir}

// podScript is podCommand for a shell script.
func (a *Adapter) podScript(ctx context.Context, ag agents.Agent, within time.Duration, what, script string, args ...string) (string, error) {
	return a.podCommand(ctx, ag, within, what, append([]string{"sh", "-c", script, "sh"}, args...))
}

// podCommand runs cmd in ag's container and returns what it printed; its error
// carries the command's own words, never a file's.
func (a *Adapter) podCommand(ctx context.Context, ag agents.Agent, within time.Duration, what string, cmd []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	out, errb := capped{left: podstate.MaxAnswer}, capped{left: 64 << 10}
	if err := provision.Exec(ctx, a.driver, agents.RefOf(ag), cmd, nil, &out, &errb); err != nil {
		if why := strings.TrimSpace(errb.held.String()); why != "" {
			return "", fmt.Errorf("agentprovision: %s of %s: %s (%w)", what, ag.Name, why, err)
		}
		return "", fmt.Errorf("agentprovision: %s of %s: %w", what, ag.Name, err)
	}
	if out.over || errb.over {
		return "", fmt.Errorf("agentprovision: %s of %s: %w", what, ag.Name, errTooMuch)
	}
	return out.held.String(), nil
}

var errTooMuch = errors.New("it printed more than an answer can hold")

// capped is a buffer that fails past its limit: what an agent's container prints
// is the agent's to choose, and this server is everyone's.
type capped struct {
	held bytes.Buffer // named, so that Write is the only way in
	left int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if len(p) > c.left {
		c.over = true
		return 0, errTooMuch
	}
	c.left -= len(p)
	return c.held.Write(p)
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

// KeepOutside archives onto ag's volume what it made outside it, and names the
// archive. What it refuses to keep is a *podstate.Refused.
func (a *Adapter) KeepOutside(ctx context.Context, ag agents.Agent) (podstate.Kept, error) {
	out, err := a.podCommand(ctx, ag, podstate.KeepTimeout, "keeping the files outside the volume",
		podstate.KeepCommand(podPlace, podstate.KeepMaxBytes, podstate.KeepMaxFiles))
	if err != nil {
		return podstate.Kept{}, err
	}
	return podstate.ReadKept(out)
}

// RestoreOutside puts back what KeepOutside kept under name, if ag's container
// started within age, and any other archive's files apart.
func (a *Adapter) RestoreOutside(ctx context.Context, ag agents.Agent, name string, age time.Duration) (podstate.Restored, error) {
	out, err := a.podCommand(ctx, ag, podstate.RestoreTimeout, "putting back the files outside the volume",
		podstate.RestoreCommand(podPlace, name, age))
	if err != nil {
		return podstate.Restored{}, err
	}
	return podstate.ReadRestored(out)
}

// RestoreRecorded forgets RestoreOutside's answer: muster has recorded it.
func (a *Adapter) RestoreRecorded(ctx context.Context, ag agents.Agent) error {
	out, err := a.podCommand(ctx, ag, podstate.RestoreTimeout, "forgetting a restore's answer", podstate.RecordedCommand(podPlace))
	if err == nil && out != "recorded\n" {
		err = fmt.Errorf("agentprovision: a restore's answer stays with %s", ag.Name)
	}
	return err
}
