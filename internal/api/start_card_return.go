package api

import (
	"context"
	"time"

	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// A START CARD LAPSES; ITS TASK DOES NOT (docs/attention.md "A task's card stays").
//
// A card asking to approve starting an agent lives a day, on purpose (hold_lapse.go):
// what it offers was written for the day it was asked. When one about an
// assigned task lapses unanswered, and the task is left with nothing, muster puts the
// task in front of its owner on the ordinary card that stays (task_cards.go), WITHOUT A
// NOTIFICATION: the start card sent the one there is. A start picked there is asked for
// afresh, with the same sign-in as any other.
// ---------------------------------------------------------------------------

// startLapsedNote is that card's note.
const startLapsedNote = "your chief asked to start an agent on this, and that request expired after a day. Nothing was started."

// startTaskReturns reports whether task taskID comes back now that its start card askID,
// raised by agent chiefID, has lapsed and is withdrawn: nothing came of the task
// (plugins.LapsedStartReturns), nobody is on it and no card of its own is open. ctx acts
// as the owner.
//
// 🔴 THE ONE RULE: what the chief and the owner are told (withdrawLapsedCard) and what the
// sweep does (returnLapsedStarts) both ask here. A chief told not to ask again about a task
// that never comes back has lost it. A read that fails says no: the chief may then ask.
func (s *Server) startTaskReturns(ctx context.Context, askID, taskID, chiefID int64) bool {
	st, ok := s.ext.Plugins.(taskCardStore)
	if !ok || taskID <= 0 || s.ext.Notes == nil || s.ext.Agents == nil || !taskRoutingOn(s.ext) {
		return false
	}
	returns, err := st.LapsedStartReturns(ctx, askID, taskID)
	if err != nil {
		s.logger.Printf("task cards: whether task %d comes back from start card %d: %v", taskID, askID, err)
	}
	if err != nil || !returns {
		return false
	}
	n, err := s.ext.Notes.Get(ctx, taskID)
	return err == nil && n.Status != notes.StatusComplete && s.taskCardStays(ctx, n, chiefID)
}

// startReturnRetry is how long after a failed try a task is tried again. A failure may last
// (the sweep runs twice a minute, for up to a month), and each try logs.
const startReturnRetry = 10 * time.Minute

// returnLapsedStarts puts every task plugins.LapsedTaskStarts names in front of its
// owner: as its chief, or, with the chief off or another agent the chief now, as muster's
// own start card.
func (s *Server) returnLapsedStarts(ctx context.Context) {
	st, ok := s.ext.Plugins.(taskCardStore)
	if !ok || s.ext.Attention == nil || s.ext.Notes == nil || s.ext.Agents == nil || !taskRoutingOn(s.ext) {
		return
	}
	lapsed, err := st.LapsedTaskStarts(ctx, lapsedTaskCardBatch)
	if err != nil {
		s.logger.Printf("task cards: the start cards that lapsed: %v", err)
		return
	}
	s.dropStartReturnWaits(lapsed)
	for _, c := range lapsed {
		if _, waits := s.startReturnNext.Load(c.TaskID); waits {
			continue
		}
		octx := s.attentionPrincipal(ctx, c.Owner)
		a, err := s.ext.Attention.Get(octx, c.AskID)
		if err != nil || !s.startTaskReturns(octx, c.AskID, c.TaskID, a.Asker.AgentID) {
			continue
		}
		if err := s.returnLapsedStart(octx, c, a.Asker.AgentID); err != nil {
			s.startReturnNext.Store(c.TaskID, s.now().Add(startReturnRetry))
			s.logger.Printf("task cards: task %d, whose start card %d lapsed: %v (tried again in %s)", c.TaskID, c.AskID, err, startReturnRetry)
			continue
		}
		s.logger.Printf("task cards: task %d is in front of its owner again: its start card %d lapsed", c.TaskID, c.AskID)
	}
}

// dropStartReturnWaits forgets the waits that are over, and those of tasks that no longer
// come back (not in lapsed), so none is kept for ever.
func (s *Server) dropStartReturnWaits(lapsed []plugins.LapsedTaskCard) {
	listed := map[int64]bool{}
	for _, c := range lapsed {
		listed[c.TaskID] = true
	}
	now := s.now()
	s.startReturnNext.Range(func(task, at any) bool {
		if !listed[task.(int64)] || !now.Before(at.(time.Time)) {
			s.startReturnNext.Delete(task)
		}
		return true
	})
}

func (s *Server) returnLapsedStart(ctx context.Context, c plugins.LapsedTaskCard, chiefID int64) error {
	// An answer goes to the agent that asked, so one that is no longer the chief (or is
	// gone) does not ask.
	chief, isChief, err := s.agentIsChief(ctx, chiefID)
	if err != nil {
		return err
	}
	if off := s.chiefOffFor(ctx, c.Owner); off || !isChief {
		what := "Your chief asked to start an agent on this, and that request expired."
		if !isChief {
			what = "The chief you had then asked to start an agent on this, and that request expired."
		}
		n, err := s.ext.Notes.Get(ctx, c.TaskID)
		if err == nil {
			_, err = s.raiseOwnerStartCardAs(ctx, n, plugins.OwnerStartCard{Source: "lapsed-start"}, true,
				ownerStartAddendumOf(what, off))
		}
		return err
	}
	if out := s.taskRouteAttention(ctx, chief, c.TaskID, startLapsedNote, "", true); toolRefused(out) {
		return errTaskDispatch(out)
	}
	return nil
}
