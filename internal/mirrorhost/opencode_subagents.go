package mirrorhost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ZacxDev/muster/internal/ccsubagents"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/opencodehost"
)

// AN OPENCODE SESSION'S SUBAGENTS, as the cards Claude Code's are (subagents.go). Each is
// a session of its own, whose parentID is the session that started it. The call that
// started it names it in its state (metadata.sessionID), which opencode writes once the
// call has answered: until then the card says that the agent is starting. What it does is
// its own session's status and messages.
//
// 🔴 ONLY THE CHILDREN OF THE SESSION THE WINDOW SHOWS, by the server's own list, whatever
// a call's metadata or a request names. GETs, nothing else.

const (
	// openCodeAgentMessages is how many of an agent's newest messages are read.
	openCodeAgentMessages = 40
	// openCodeAgentEvery is how often a running agent's messages are read at most.
	openCodeAgentEvery = 2 * time.Second
	// openCodeAgentReads is how many agents' messages one look reads: a session with
	// many is caught up over a few, the newest first, and holds up no view.
	openCodeAgentReads = 8
)

// openCodeAgents is one view's subagents. In memory, bounded, as long as the view.
type openCodeAgents struct {
	src    *OpenCodeSource
	parent string
	calls  []openCodeAgentCall // oldest first
	read   map[string]*openCodeAgentRead
	sent   []mirror.Subagent
	once   bool
}

// openCodeAgentCall is one call of the subagent tool that named its agent.
type openCodeAgentCall struct{ tool, agent, kind, description string }

// openCodeAgentRead is what an agent's messages said when they were last read.
type openCodeAgentRead struct {
	changes uint64
	at      time.Time
	state   string
	updated int64
	last    string
}

func newOpenCodeAgents(src *OpenCodeSource, parent string) *openCodeAgents {
	return &openCodeAgents{src: src, parent: parent, read: map[string]*openCodeAgentRead{}}
}

// observe takes messages of the session, in order; one seen again is the same call.
func (a *openCodeAgents) observe(msgs []opencodehost.Message) {
	for _, c := range opencodehost.SubagentCalls(msgs) {
		if slices.ContainsFunc(a.calls, func(o openCodeAgentCall) bool { return o.tool == c.Tool }) {
			continue
		}
		a.calls = append(a.calls, openCodeAgentCall{c.Tool, c.Session, redactText(c.Agent), redactText(c.Description)})
	}
	if over := len(a.calls) - mirror.MaxSubagents; over > 0 {
		a.calls = slices.Delete(a.calls, 0, over)
	}
}

// changed is the list to send now, when it differs from the last one sent. While the
// server's events do not arrive nothing is known, and nothing is sent.
func (a *openCodeAgents) changed(ctx context.Context) ([]mirror.Subagent, bool) {
	list := make([]mirror.Subagent, 0, len(a.calls))
	reads := openCodeAgentReads
	for _, c := range slices.Backward(a.calls) {
		status, _ := a.src.status(c.agent)
		if status == "" {
			return nil, false
		}
		sess, ok := a.src.childOf(c.agent, a.parent)
		if !ok {
			continue
		}
		r := a.readOf(ctx, c.agent, status == mirror.StatusBusy, &reads)
		if r.at.IsZero() {
			continue // not looked at yet
		}
		s := mirror.Subagent{Agent: c.agent, ToolID: c.tool, Type: c.kind, Description: c.description, State: r.state,
			Started: int64(sess.Time.Created), Updated: max(r.updated, int64(sess.Time.Created)), Last: r.last}
		if status == mirror.StatusBusy {
			s.State = mirror.SubagentRunning
		}
		list = append(list, s)
	}
	slices.Reverse(list)
	list = mirror.NormalizeSubagents(list)
	if a.once && slices.Equal(list, a.sent) {
		return nil, false
	}
	a.sent, a.once = list, true
	return list, true
}

// readOf is agent's messages as last read, read again when an event named it since.
func (a *openCodeAgents) readOf(ctx context.Context, agent string, busy bool, reads *int) openCodeAgentRead {
	r := a.read[agent]
	if r == nil {
		r = &openCodeAgentRead{state: mirror.SubagentRunning}
		a.read[agent] = r
	}
	changes, now := a.src.changed(agent), a.src.now()
	if !r.at.IsZero() && (changes == r.changes || busy && now.Sub(r.at) < openCodeAgentEvery) || *reads == 0 {
		return *r
	}
	*reads--
	msgs, err := a.src.agentMessages(ctx, agent)
	if err != nil {
		return *r // what was read last stands; the next look tries again
	}
	r.changes, r.at, r.state = changes, now, openCodeAgentState(msgs)
	for _, m := range msgs {
		r.updated = max(r.updated, int64(m.Time.Created), int64(m.Time.Completed))
	}
	if steps := openCodeSteps(msgs); len(steps) > 0 {
		r.last = ccsubagents.StepLine(steps[len(steps)-1])
	}
	return *r
}

// openCodeAgentState is what the messages of an agent that is not busy say of it.
func openCodeAgentState(msgs []opencodehost.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		switch m := msgs[i]; m.Type {
		case "user":
			return mirror.SubagentRunning // asked, not started on it yet
		case "idle":
			if m.Outcome == "failed" || m.Outcome == "interrupted" {
				return mirror.SubagentFailed
			}
			return mirror.SubagentDone
		case "assistant":
			if m.Finish == "error" || hasErr(m.Error) {
				return mirror.SubagentFailed
			}
			return mirror.SubagentDone
		}
	}
	return mirror.SubagentRunning
}

// openCodeSteps is msgs as steps, each text redacted whole before it is cut (hostText).
func openCodeSteps(msgs []opencodehost.Message) []mirror.SubagentStep {
	var steps []mirror.SubagentStep
	for _, m := range msgs {
		for _, k := range opencodehost.Render(m, hostText) {
			if s, ok := eventStep(k.Event); ok {
				if s.At == 0 {
					s.At = int64(m.Time.Created)
				}
				steps = append(steps, s)
			}
		}
	}
	return steps
}

func (openCodeRuntime) subagentSteps(ctx context.Context, h *hostSide, ap AgentPane, agent string) (mirror.SubagentTail, error) {
	src, ok := h.openCodeSource()
	if !ok || ap.Gen == "" {
		return mirror.SubagentTail{}, errNoOpenCodeViewNow
	}
	if _, ok := src.childOf(agent, ap.Gen); !ok {
		return mirror.SubagentTail{}, fmt.Errorf("this session has no subagent %s", agent)
	}
	msgs, err := src.agentMessages(ctx, agent)
	if err != nil {
		return mirror.SubagentTail{}, err
	}
	return mirror.NormalizeSubagentTail(mirror.SubagentTail{Agent: agent, Steps: openCodeSteps(msgs), More: len(msgs) == openCodeAgentMessages}), nil
}

// childOf is session id, when the server says that parent started it.
func (s *OpenCodeSource) childOf(id, parent string) (opencodehost.Session, bool) {
	if !s.paired() || parent == "" {
		return opencodehost.Session{}, false
	}
	sessions, err := s.knownSessions()
	if err != nil {
		return opencodehost.Session{}, false
	}
	i := slices.IndexFunc(sessions, func(o opencodehost.Session) bool { return o.ID == id })
	if i < 0 || sessions[i].ParentID != parent {
		return opencodehost.Session{}, false
	}
	return sessions[i], true
}

// agentMessages is session id's newest messages, oldest first.
func (s *OpenCodeSource) agentMessages(ctx context.Context, id string) ([]opencodehost.Message, error) {
	cl, err := s.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	msgs, err := cl.Messages(ctx, id, openCodeAgentMessages)
	if errors.Is(err, opencodehost.ErrUnauthorized) {
		return nil, errOpenCodeRefused
	}
	return msgs, err
}
