package api

import (
	"context"

	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// ---------------------------------------------------------------------------
// WHO writes a task status.
//
// The choke point that LOGS the write lives in internal/notes
// (notes.WithStatusLogging); this is the seam that tells it who is calling. The
// two halves are separate on purpose: the decorator sees EVERY writer including
// one in a package that never heard of this file, and this side makes forgetting
// to identify yourself a compile-time impossibility rather than a review note.
//
// 🔴 THE LABEL IS A REQUIRED ARGUMENT, NOT A CONVENTION. setNoteStatus takes a
// statusWriter positionally, so a new call site cannot be written without
// naming one. The weaker design — stamp the context at each HTTP entry point and
// hope — is exactly the shape that produced the incident: at the time, two of the
// eight writers WERE native function tools with no route and no request log, so
// "whoever forgot" was invisible. Here the compiler asks. (⚠ Past tense, and the
// numbers have moved: upstream task #653 phase two deleted writerOperatorTool, so
// there are seven writers today and ONE of them is a native tool. The argument is
// unchanged; the arithmetic is not, which is why it is dated rather than restated
// as a standing fact.)
//
// Pair this with task_status_ledger_test.go, which pins that internal/api
// contains EXACTLY ONE call to Notes.SetStatus (inside setNoteStatus) and pins
// the set of setNoteStatus callers with the label each passes. A writer neither
// ledger has seen fails one of the two, whichever way it is written.
// ---------------------------------------------------------------------------

// statusWriter names the path performing a task-status write. It is a named
// type, not a bare string, so a caller cannot pass an arbitrary message and call
// it a writer identity.
type statusWriter string

const (
	// writerAgentRoute is PATCH /agent/task/status — the in-devpod agent's HTTP
	// route (and what `muster agent task status` reaches, PR #430).
	writerAgentRoute statusWriter = "agent-http-route"
	// writerAgentTool is the NATIVE function tool `agent_set_task_status`. It has
	// no route, so it produces no request log line — one of the two paths the
	// incident could not distinguish, and the reason this whole seam exists. It is
	// still registered (AgentToolDefsFor) and agentSystemPrompt still instructs the
	// worker to call it, so #430/#431 did NOT retire it.
	writerAgentTool statusWriter = "agent_set_task_status"
	// writerDispatchAdvance is the open→in_progress advance after a dispatch.
	writerDispatchAdvance statusWriter = "dispatch-advance"
	// writerTaskMerge retires the LOSER of a task merge to complete.
	writerTaskMerge statusWriter = "task-merge"
	// writerHumanUI is PATCH /tasks/{id}/status — the session/human card control.
	writerHumanUI statusWriter = "human-ui"
	// writerMachineAPI is PATCH /api/tasks/{id}/status — the hook-token machine
	// route (what `muster task status` reaches).
	writerMachineAPI statusWriter = "machine-api"
	// writerTaskTool is the all-agents tool `task_set_status` (attention_tools.go):
	// one of the calling agent's own tasks, by id, over the gateway or MCP.
	writerTaskTool statusWriter = "task_set_status"
	// writerDestroyReopen is the in_progress→open step after a mirrored
	// session's agent_destroy tore down the last live agent on a task
	// (agent_destroy_tool.go), so the chief can agent_dispatch it again.
	writerDestroyReopen statusWriter = "agent-destroy-reopen"
	// writerPluginReference is a plugin task REFERENCE's snapshot moving the
	// task's status (plugin_task_refs.go, applyReference): the upstream changed,
	// and the row follows. It is the ONE writer a reference's status is stored
	// from — every other writer's write on a reference is queued for the
	// upstream (task_ref_queue.go) — and the one writer whose `complete` does
	// NOT stop the chief's agent: an upstream close is not the owner stopping
	// an agent.
	writerPluginReference statusWriter = "plugin_reference"
	// 🔴 TWO LABELS WERE DELETED HERE (upstream task #653 phase two), and the
	// deletion-tracking note matters more than usual because these are LOG VALUES:
	//
	//	writerOperatorRoute = "operator-http-route"      PATCH /operator/tasks/{id}/status
	//	writerOperatorTool  = "operator_set_task_status" the native operator tool
	//
	// Both call sites went with internal/api/operator.go, so internal/api now has
	// SEVEN status writers, not nine. Historic rows in the status log still carry
	// these two strings — a reader of `writer=` must not take their absence here as
	// evidence such a write never happened; it means no CURRENT code path produces
	// one. 🔴 DO NOT REUSE EITHER STRING for a new writer: an old row and a new row
	// would then be indistinguishable, which is the exact confusion this seam exists
	// to prevent.
)

// setNoteStatus is the ONE place in internal/api that calls Notes.SetStatus. It
// stamps writer onto the context so the store-side choke point can name the
// author of the write, then delegates.
//
// It returns the store's note and error unchanged. Callers keep their own
// validation, side effects and error mapping — this deliberately does not become
// a second place where status POLICY lives, because StatusAllowedForAgent
// (agents may not set `complete`) is a separate, deliberate rule that differs per
// caller and must not be flattened here.
//
// 🔴 TWO SIDE EFFECTS LIVE HERE. The first: a write that moved the task
// INTO `complete` from another status stops the agent the chief started for it
// (stopChiefAgentOnComplete). The previous status is the one the store's own
// UPDATE replaced (notes.WithPreviousStatus), so a re-save of a task already
// complete — after the owner Started the agent again, say — stops nothing, and
// no read can race the write. A store that does not report the previous status
// stops nothing either. It is here, not in the callers, because this is
// the funnel every writer passes — four of them can set `complete` — and a copy
// per caller is a place for the next complete-writer to forget it. A failed
// write stops nothing. TestTheCompleteStopIsOnTheStatusFunnel pins the call here.
//
// The second: the ready-for-review push (notifyTaskDone), for the same reason —
// every writer passes here — and because only here does the context carry the
// writer, which the push's title names (reviewSourceLabel: upstream or agent).
// Five callers each used to call it after this returned, with a context that
// did not carry the writer. TestReviewPushIsSentOnlyFromTheStatusFunnel pins it.
// A snapshot's move (writerPluginReference) is first matched to the queued
// write it confirms (notes.Store.ConfirmRefStatusWrite), so the title can name
// that write's agent rather than the upstream.
//
// An empty writer is not silently accepted-as-fine: notes.WithWriter refuses to
// store it, so the write logs `writer=UNLABELLED` rather than an empty field.
//
// 🔴 BUT NOTHING IN THE TYPE SYSTEM STOPS A CALLER PASSING ONE. `statusWriter`
// is a defined string type, so `s.setNoteStatus(ctx, "", id, …)` compiles — this
// was measured, not assumed. The guard that catches it is
// TestEveryStatusWriterIsLabelled's caller ledger, not the compiler; see the
// UnlabelledWriter comment in internal/notes/statuslog.go, which used to claim
// the opposite and is now consistent with this.
//
// 🔴 ON A PLUGIN TASK REFERENCE THE WRITE IS QUEUED, NOT STORED
// (queueStatusIfReference, task_ref_queue.go): the upstream owns the status. The
// task comes back unchanged with errQueuedUpstream, which every caller answers
// as success (`queued: true`). Only writerPluginReference — the snapshot itself
// — stores a reference's status, and its `complete` stops nothing.
func (s *Server) setNoteStatus(ctx context.Context, writer statusWriter, id int64, status string) (notes.Note, error) {
	queued, err := s.queueStatusIfReference(ctx, writer, id, status)
	if err != nil {
		return notes.Note{}, err
	}
	if queued {
		// The claim release (task_claims.go): a person's, a session's or an
		// agent's open releases the task's session claims even while the
		// upstream has the write.
		s.releaseClaimsOnStatus(ctx, writer, id, status, true)
		n, err := s.ext.Notes.Get(ctx, id)
		if err != nil {
			return notes.Note{}, err
		}
		return n, errQueuedUpstream
	}
	wctx, previous := notes.WithPreviousStatus(notes.WithWriter(ctx, string(writer)))
	n, err := s.ext.Notes.SetStatus(wctx, id, status)
	if prev, ok := previous(); err == nil && writer != writerPluginReference &&
		status == notes.StatusComplete && ok && prev != notes.StatusComplete {
		s.stopChiefAgentOnComplete(ctx, n)
	}
	// A task an officer filed, complete: its officer's task.done item
	// (officer_task_create.go), whoever completed it — once per finish, keyed
	// on the updated_at this completing write left.
	if prev, ok := previous(); err == nil && status == notes.StatusComplete && ok && prev != notes.StatusComplete {
		outcome := builtin.TaskOutcomeComplete
		if writer == writerTaskMerge {
			outcome = builtin.TaskOutcomeMerged // a merge's loser: its work goes on in the winner
		}
		s.officerTaskFinished(ctx, n, outcome, n.UpdatedAt)
	}
	if prev, ok := previous(); err == nil && writer == writerPluginReference && ok && prev != status {
		// A snapshot moved a reference: was it one of the queued writes landing
		// upstream? The match (same task, same status, not yet confirmed) is the
		// store's, and spends the write, so it names at most one move.
		// Only a real MOVE asks: a re-save of the status the row already had —
		// the second of two identical snapshots that raced — is not one, and
		// would otherwise take an older, unrelated write for that status.
		// Best-effort: a failed lookup leaves the move the upstream's own.
		if w, ok, cerr := s.ext.Notes.ConfirmRefStatusWrite(ctx, id, status); cerr != nil {
			s.logger.Printf("tasks: task %d: match the snapshot's %s to a queued write: %v", id, status, cerr)
		} else if ok {
			wctx = withConfirmedRefWrite(wctx, w)
		}
	}
	if err == nil {
		// The ready-for-review push (and its withdrawal on leaving review), fed
		// wctx so its title can name the writer's source (reviewSourceLabel).
		s.notifyTaskDone(wctx, n)
		// The claim release (task_claims.go claimReleasedBy): an open by a
		// person, session or agent, an upstream reopen, a complete by anyone.
		if s.releaseClaimsOnStatus(ctx, writer, id, status, false) {
			if fresh, ferr := s.ext.Notes.Get(ctx, id); ferr == nil {
				n = fresh
			}
		}
	}
	// The third: an AGENT moving its OWN task to review or complete ends its
	// work — its outcome becomes done, said once (agent_outcome.go). Only an
	// agent's writers, and only the task's own agent (outcomeTaskDone checks the
	// actor): the owner moving a card, the chief or a mirrored session calling
	// task_set_status on it, is not that agent reporting back.
	if prev, ok := previous(); err == nil && ok && prev != status && agentStatusWriter(writer) &&
		(status == notes.StatusReadyForReview || status == notes.StatusComplete) {
		s.outcomeTaskDone(ctx, id, status, refOriginFrom(ctx).Agent)
	}
	return n, err
}

// agentStatusWriter reports whether writer is one of an agent's own status
// writers (its route, its native tool, the all-agents task_set_status).
func agentStatusWriter(w statusWriter) bool {
	return w == writerAgentRoute || w == writerAgentTool || w == writerTaskTool
}
