package mirrorhost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/ccsubagents"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/codexhost"
	"github.com/ZacxDev/muster/internal/mirror"
)

// A CODEX SESSION'S SUBAGENTS, as the cards Claude Code's are (subagents.go). Each has a
// session file of its own, named for its thread, whose first record names the thread
// that spawned it; the parent's file holds one item for the spawn, which is the card's
// row. What an agent does is read from its own file alone, by the reader a window's
// state is read with: no word of the parent is needed, and one given more work is
// running again.
//
// 🔴 ONLY THE AGENTS OF THE SESSION THE WINDOW SHOWS: a file counts when its own first
// record names that session as the parent, whatever its name says. An agent's own agents
// have no row in the parent, so no card.

// codexAgentLookAgain is how long an agent whose file was not found is left alone.
const codexAgentLookAgain = 10 * time.Second

// codexAgentStep is how many events of the end of an agent's file its tail is made from.
const codexAgentStep = 4 * mirror.MaxSubagentTailSteps

// codexAgents is one view's subagents. In memory, bounded, as long as the view.
type codexAgents struct {
	parent    string // the session's thread
	codexHome string
	pane      CodexPane
	calls     []codexAgentCall // oldest first
	spawns    map[string]bool  // the spawn rows seen with no result yet
	files     map[string]*codexAgentFile
	sent      []mirror.Subagent
	once      bool
	now       func() time.Time
}

// codexAgentCall is a spawn's row and the agent it started.
type codexAgentCall struct{ tool, agent string }

type codexAgentFile struct {
	path   string // "" while it was not found
	meta   codexhost.Meta
	looked time.Time
	codexFollowed
}

func newCodexAgents(ap AgentPane) *codexAgents {
	a := &codexAgents{parent: ap.Gen, spawns: map[string]bool{}, files: map[string]*codexAgentFile{}, now: time.Now}
	if m := codexSessionFile.FindStringSubmatch(ap.Transcript); m != nil {
		a.codexHome = m[1]
	}
	if ap.Codex != nil {
		a.pane = *ap.Codex
	}
	return a
}

// observe takes the parent's events, in the order of its file.
func (a *codexAgents) observe(lines []cctranscript.Line) {
	for _, ev := range cctranscript.Flatten(lines) {
		switch {
		case ev.Kind == cctranscript.KindToolCall && ev.Tool == codexhost.ToolSpawn:
			a.spawns[ev.ToolID] = true
		case ev.Kind == cctranscript.KindToolResult && a.spawns[ev.ToolID]:
			delete(a.spawns, ev.ToolID)
			if !codexThreadID.MatchString(ev.Agent) {
				continue
			}
			a.calls = append(a.calls, codexAgentCall{ev.ToolID, ev.Agent})
			if over := len(a.calls) - mirror.MaxSubagents; over > 0 {
				for _, c := range a.calls[:over] {
					delete(a.files, c.agent)
				}
				a.calls = slices.Delete(a.calls, 0, over)
			}
		}
	}
}

// changed is the list to send now, when it differs from the last one sent.
func (a *codexAgents) changed() ([]mirror.Subagent, bool) {
	list := make([]mirror.Subagent, 0, len(a.calls))
	for _, c := range a.calls {
		f := a.files[c.agent]
		if f == nil {
			f = &codexAgentFile{}
			a.files[c.agent] = f
		}
		if f.path == "" {
			if a.now().Sub(f.looked) < codexAgentLookAgain {
				continue
			}
			f.looked = a.now()
			var err error
			if f.path, f.meta, err = codexAgentPath(a.codexHome, a.parent, c.agent); err != nil {
				continue
			}
		}
		if f.read(f.path, f.meta) != nil {
			continue
		}
		list = append(list, codexSubagent(c.tool, f, a.pane))
	}
	list = mirror.NormalizeSubagents(list)
	if a.once && slices.Equal(list, a.sent) {
		return nil, false
	}
	a.sent, a.once = list, true
	return list, true
}

// codexSubagent is one agent's card.
func codexSubagent(tool string, f *codexAgentFile, pane CodexPane) mirror.Subagent {
	st := f.w.State()
	out := mirror.Subagent{Agent: f.meta.ThreadID, ToolID: tool, Type: redactText(f.meta.AgentName),
		Description: redactText(strings.TrimPrefix(f.meta.AgentPath, "/root/")), State: mirror.SubagentRunning,
		Started: f.meta.At, Updated: max(st.Since, f.lastAt), Last: f.lastStep}
	pane.Waiting = false // the title speaks of the window's own session
	switch status, _ := codexStatus(st, nil, pane); {
	case status == mirror.StatusBusy:
		if calls := f.w.Running(); len(calls) > 0 {
			ev := codexCall(calls[len(calls)-1])
			out.Last = ccsubagents.StepLine(mirror.SubagentStep{Tool: ev.Tool, Text: ev.Target})
		}
	case len(st.Turns) == 0: // spawned, its first turn not written yet
	case st.Turns[len(st.Turns)-1].Outcome == codexhost.OutcomeComplete:
		out.State = mirror.SubagentDone
	default: // it failed, was stopped, or died with its process
		out.State = mirror.SubagentFailed
	}
	return out
}

// codexAgentPath is the session file of thread agent, which session parent spawned.
func codexAgentPath(home, parent, agent string) (string, codexhost.Meta, error) {
	none := fmt.Errorf("this session has no subagent %s", agent)
	if home == "" || !codexThreadID.MatchString(agent) {
		return "", codexhost.Meta{}, none
	}
	// The thread id is letters, digits and dashes, so nothing in it is a pattern.
	found, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*"+agent+".jsonl"))
	for _, p := range found {
		m, err := (*CodexSource)(nil).meta(p)
		if err == nil && m.Subagent && m.ThreadID == agent && m.ParentID == parent {
			return p, m, nil
		}
	}
	return "", codexhost.Meta{}, none
}

// subagentReader is a Runtime whose windows' subagents have steps to show.
type subagentReader interface {
	subagentSteps(ctx context.Context, h *hostSide, ap AgentPane, agent string) (mirror.SubagentTail, error)
}

func (codexRuntime) subagentSteps(_ context.Context, _ *hostSide, ap AgentPane, agent string) (mirror.SubagentTail, error) {
	m := codexSessionFile.FindStringSubmatch(ap.Transcript)
	if m == nil || ap.Gen == "" {
		return mirror.SubagentTail{}, errNoCodexViewNow
	}
	path, meta, err := codexAgentPath(m[1], ap.Gen, agent)
	if err != nil {
		return mirror.SubagentTail{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return mirror.SubagentTail{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return mirror.SubagentTail{}, err
	}
	w := codexhost.NewFollower(meta, redactText)
	lines, _, err := w.Backfill(f, st.Size(), ccsubagents.TailRead, codexAgentStep)
	if err != nil {
		return mirror.SubagentTail{}, err
	}
	var steps []mirror.SubagentStep
	for _, ev := range append(cctranscript.Flatten(lines), w.Running()...) {
		if s, ok := codexStep(ev); ok {
			steps = append(steps, s)
		}
	}
	return mirror.NormalizeSubagentTail(mirror.SubagentTail{Agent: agent, Steps: steps, More: st.Size() > ccsubagents.TailRead}), nil
}

// codexStep is a Codex event as a step.
func codexStep(ev cctranscript.Event) (mirror.SubagentStep, bool) { return eventStep(codexCall(ev)) }

// eventStep is an event as a step: a tool and what it acted on, or a line said. 🔴 Its
// texts were redacted whole, before they were cut, by whoever made the event.
func eventStep(ev cctranscript.Event) (mirror.SubagentStep, bool) {
	switch ev.Kind {
	case cctranscript.KindToolCall:
		return mirror.SubagentStep{Tool: ev.Tool, Text: ev.Target, At: ev.CallAt}, true
	case cctranscript.KindText, cctranscript.KindError:
		return mirror.SubagentStep{Text: firstLine(ev.Text), At: ev.TextAt}, true
	}
	return mirror.SubagentStep{}, false
}

// agentSubagentTail is the steps of m.Agent in m's window when a runtime other than
// Claude Code runs in it; ours is false for any other window.
func (h *hostSide) agentSubagentTail(ctx context.Context, m mirror.Msg) (t mirror.SubagentTail, ours bool, err error) {
	w, err := h.window(ctx, m.Session, m.Window)
	if err != nil || w.Claude != nil || w.Agent == nil {
		return mirror.SubagentTail{}, false, nil
	}
	rt, _ := runtimeNamed(w.Agent.Runtime)
	r, ok := rt.(subagentReader)
	if !ok {
		return mirror.SubagentTail{}, true, mirror.ErrBadSubagent
	}
	t, err = r.subagentSteps(ctx, h, *w.Agent, m.Agent)
	return t, true, err
}
