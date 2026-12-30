package api

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// THE CHIEF TOOK AN ASSIGNED TASK AND DID NOTHING WITH IT
// (docs/plugins.md#when-the-chief-does-nothing). Its turn ended with no route,
// forward, dispatch or card: it was unsure, its call was refused, its turn
// failed, or it holds no task_route_attention (the Compose chief). Such a task
// used to sit on "Task to route", which notifies nobody. muster now files the
// chief's own "Task #N needs you" card, with its push.
//
// 🔴 ONCE, AND NEVER BESIDE ANOTHER ANSWER. plugins.PGStore.UnansweredTaskEvents
// is the one rule for "nothing came of it": it reads the record every one of
// those actions writes, and any ask about the task made since. Filing the card
// writes that record too. A claimed task, or one a session already has, gets
// none (toolTaskRouteAttention's own rules).
//
// WHEN THE TURN IS OVER. A chief in a container: when its delivery returns
// (taskTurnEnded). A chief on a machine: the delivery is only the paste, so the
// sweep waits until its window is idle again, for at most hostTaskTurnMax. A
// confirmation the owner has not given yet (a Codex chief's route) is an answer
// in front of them already: the card waits for that to end.
// ---------------------------------------------------------------------------

const (
	// taskNoAnswerNote is the card's note.
	taskNoAnswerNote = "your chief looked at this and did not place it with anyone, so it is yours to decide."
	// hostTaskTurnGrace is how long after its paste a machine's chief is left
	// alone, and hostTaskTurnMax how long a window that is not idle is waited for.
	hostTaskTurnGrace = time.Minute
	hostTaskTurnMax   = 30 * time.Minute
	// unansweredTaskBatch is how many one sweep reads.
	unansweredTaskBatch = 50
	taskTurnEndedBudget = 30 * time.Second
)

// taskTurnEnded files the card for task event messageID when its delivery has
// just returned with the chief's turn over and nothing done. ctx acts as the
// owner. A delivery left queued, and one to a chief on a machine, is not over.
func (s *Server) taskTurnEnded(ctx context.Context, messageID int64) {
	if !taskRoutingOn(s.ext) || s.ext.Attention == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskTurnEndedBudget)
	defer cancel()
	m, err := s.ext.Plugins.Message(ctx, messageID)
	if err != nil || !plugins.IsTaskEvent(m) || m.AgentID == nil {
		return
	}
	if chief, err := s.ext.Agents.Get(ctx, *m.AgentID); err != nil || chief.RunsOnHost != "" {
		return // the sweep's
	}
	s.boardUnansweredTask(ctx, m)
}

// sweepUnansweredTasks files the card for every owner's task the chief took and
// did nothing with: a machine's chief whose turn is over, and any a restart or
// a full queue of asks left behind.
func (s *Server) sweepUnansweredTasks(ctx context.Context) {
	if !taskRoutingOn(s.ext) || s.ext.Attention == nil || s.ext.Agents == nil {
		return
	}
	st, ok := s.ext.Plugins.(taskEventAnswers)
	if !ok {
		return
	}
	due, err := st.UnansweredTaskEvents(ctx, unansweredTaskBatch)
	if err != nil {
		s.logger.Printf("task routing: the tasks nothing came of: %v", err)
		return
	}
	for _, m := range due {
		octx := s.attentionPrincipal(ctx, m.OwnerID)
		if m.AgentID == nil || !s.hostTaskTurnOver(octx, m) {
			continue
		}
		s.boardUnansweredTask(octx, m)
	}
}

// taskEventAnswers reads what came of the task events the chief took
// (plugins.PGStore).
type taskEventAnswers interface {
	UnansweredTaskEvents(ctx context.Context, limit int) ([]plugins.Message, error)
	TaskEventUnanswered(ctx context.Context, messageID int64) (bool, error)
}

// hostTaskTurnOver reports whether the chief's turn on m is over: always for a
// chief in a container, whose delivery holds the turn.
func (s *Server) hostTaskTurnOver(ctx context.Context, m plugins.Message) bool {
	chief, err := s.ext.Agents.Get(ctx, *m.AgentID)
	if err != nil {
		return false
	}
	if chief.RunsOnHost == "" || m.Status == plugins.StatusRefused || m.LastAttemptAt == nil {
		return true
	}
	since := s.now().Sub(*m.LastAttemptAt)
	if since < hostTaskTurnGrace {
		return false
	}
	if since >= hostTaskTurnMax || s.ext.ChiefHost == nil || s.ext.Mirror == nil {
		return true
	}
	rec, err := s.ext.ChiefHost.HostChief(ctx, m.OwnerID)
	return err == nil && rec.Window != "" &&
		hostChiefIdleRefusal(rec, s.ext.Mirror.AgentState(ctx, rec.Host, mirror.AgentSpawnSession, rec.Window)) == nil
}

// boardUnansweredTask files m's card when nothing has come of m, once: one at a
// time in this process, and read again under that lock.
func (s *Server) boardUnansweredTask(ctx context.Context, m plugins.Message) {
	st, ok := s.ext.Plugins.(taskEventAnswers)
	if !ok {
		return
	}
	s.taskTurnMu.Lock()
	defer s.taskTurnMu.Unlock()
	if open, err := st.TaskEventUnanswered(ctx, m.ID); err != nil || !open {
		if err != nil {
			s.logger.Printf("task routing: event %d: what came of it: %v", m.ID, err)
		}
		return
	}
	for _, card := range s.hostDecisions.routingTask(m.OwnerID, *m.TaskID) {
		if a, err := s.ext.Attention.Get(ctx, card); err == nil && a.Status == attention.Open {
			return
		}
	}
	n, err := s.ext.Notes.Get(ctx, *m.TaskID)
	if err != nil || n.Status == notes.StatusComplete {
		return
	}
	chief, err := s.ext.Agents.Get(ctx, *m.AgentID)
	if err != nil {
		return
	}
	if out := s.toolTaskRouteAttention(ctx, chief, n.ID, taskNoAnswerNote, ""); toolRefused(out) {
		s.logger.Printf("task routing: task %d: put it in front of its owner: %s", n.ID, out)
		return
	}
	s.logger.Printf("task routing: task %d: the chief's turn placed it nowhere; muster settled it", n.ID)
}

// routingTask is the confirmation cards whose pending decision hands owner's task
// taskID to a session or an agent (a chief that asks before it acts). A card may
// have ended since: its own state says.
func (h *hostDecisions) routingTask(owner, taskID int64) []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []int64
	for card, d := range h.pending {
		if d.owner != owner || (d.tool != routeToSessionToolName && d.tool != taskForwardTool) {
			continue
		}
		var in struct {
			TaskID json.Number `json:"task_id"`
		}
		if json.Unmarshal([]byte(orEmptyJSON(d.args)), &in) == nil && in.TaskID.String() == strconv.FormatInt(taskID, 10) {
			out = append(out, card)
		}
	}
	return out
}
