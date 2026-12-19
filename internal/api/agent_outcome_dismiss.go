package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE CHIEF'S FAILED-TURN NOTICE ENDS (agent_outcome.go; ui agent_outcome.go).
//
// A failed chief turn (a provider's 429, say) records outcome `failed` with its
// reason, and the chief's page draws it as a notice above the chat, a badge on
// its strip and a marker on its sidebar row. The status is left alone (the
// chief must stay reachable), so nothing but the outcome says it failed.
//
// 🔴 MEASURED GAP THIS CLOSES: only chatTurn's outcome bracket cleared that
// outcome (outcomeAnswered), so a chief that recovered through any OTHER door
// — the stall check (askChiefForNudge) and a scheduled job (runJobTurn), which
// call the gateway directly — kept the notice until the owner happened to chat
// with it, and nothing let the owner remove it. Now it ends in two ways:
//
//   - the chief's recovery, at ONE point (chiefTurnAnswered): a chief turn that
//     answered (no error) clears a failure recorded at or before the moment that
//     turn BEGAN, and withdraws the owner's open usage-limit notice when its
//     reply is not empty (chief_limit.go). Called by the chief turn recorder
//     (chief_usage.go finish), which every door's chief turn passes — the chat
//     doors, the machine door, the stall check — and by a scheduled job's turn
//     (runJobTurn), the one chief turn that does not. Decided by timestamps,
//     never by the reason's text;
//   - the owner's ×: POST /agents/{id}/outcome/dismiss hides THAT failure
//     (agentoutcome.Store.Dismiss, migration 0222) — persisted, keyed to the
//     failure: the next failed turn shows a notice again.
// ---------------------------------------------------------------------------

// chiefTurnAnswered is THE recovery point of chief's turns: one that began at
// began and answered reply without an error. A failure recorded at or before
// began is cleared (one recorded while the turn ran is newer than its answer
// and stays); a non-empty reply also withdraws the owner's open usage-limit
// notice. The caller knows chief is its owner's chief.
func (s *Server) chiefTurnAnswered(ctx context.Context, chief agents.Agent, began time.Time, reply string) {
	s.outcomeChiefRecovered(ctx, chief, began)
	if strings.TrimSpace(reply) != "" {
		s.settleChiefLimitAfterTurn(context.WithoutCancel(ctx), chief)
	}
}

// jobChiefAnswered is chiefTurnAnswered for a scheduled job's turn of a, when
// a is its owner's chief. Read only when there is something to settle — a
// failed outcome, or an open usage-limit notice — so a job of any other agent
// costs no chief lookup.
func (s *Server) jobChiefAnswered(ctx context.Context, a agents.Agent, began time.Time, reply string) {
	if a.Outcome != agentoutcome.Failed && !s.chiefLimitNoticeOpen(a.OwnerID) {
		return
	}
	if !s.isChiefAgent(ctx, a) {
		return
	}
	s.chiefTurnAnswered(ctx, a, began, reply)
}

// outcomeChiefRecovered is chiefTurnAnswered's outcome half: a failure of chief
// recorded at or before began is over.
func (s *Server) outcomeChiefRecovered(ctx context.Context, chief agents.Agent, began time.Time) {
	if !s.outcomesOn() {
		return
	}
	octx, cancel := outcomeCtx(ctx)
	defer cancel()
	cleared, err := s.ext.Outcomes.ClearFailedBefore(octx, chief.ID, began)
	if err != nil {
		s.logger.Printf("outcomes: chief %d: clear on recovery: %v", chief.ID, err)
		return
	}
	if cleared {
		s.logger.Printf("outcomes: chief %d (%s) recovered: a turn that began after its failure answered", chief.ID, chief.Name)
		s.outcomeChanged(chief)
	}
}

// handleAgentOutcomeDismiss is POST /agents/{id}/outcome/dismiss (at: the
// failure's outcome_at, ui.AgentCardView.OutcomeAt): the owner's × on their
// chief's failed-turn notice. A plain form post: answered with a 303 back to
// the chief's page, so it works without script.
//
// 🔴 THE OWNER'S OWN CHIEF ONLY. The row is read as the principal (another
// owner's agent is not found under row-level security), and its owner must be
// the principal itself — a team member who can see a team's agent cannot
// dismiss its notice — and it must be the owner's chief. Anything else is a
// 404, as an agent the principal cannot see.
func (s *Server) handleAgentOutcomeDismiss(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	at, err := strconv.ParseInt(r.PostFormValue("at"), 10, 64)
	if err != nil || at <= 0 {
		http.Error(w, "at is the failure's time", http.StatusBadRequest)
		return
	}
	if s.ext.Agents == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	a, err := s.ext.Agents.Get(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		s.logger.Printf("outcomes: dismiss %d: %v", id, err)
		http.Error(w, "could not load agent", http.StatusInternalServerError)
		return
	}
	if owner := requestOwner(ctx); owner <= 0 || a.OwnerID != owner || !s.isChiefAgent(ctx, a) {
		http.NotFound(w, r)
		return
	}
	// A failure already gone (recovered, or replaced by a newer one whose time
	// differs) dismisses nothing: the page is redrawn with what is current.
	// The owner is decided BEFORE whether anything can be dismissed: a server
	// with no outcome store has nothing to dismiss and answers its owner the
	// same way back, never "not found" about their own chief.
	if a.Outcome == agentoutcome.Failed && s.outcomesOn() {
		octx, cancel := outcomeCtx(ctx)
		defer cancel()
		if _, err := s.ext.Outcomes.Dismiss(octx, a.ID, time.UnixMicro(at), s.now()); err != nil {
			s.logger.Printf("outcomes: dismiss %d: %v", id, err)
			http.Error(w, "could not dismiss", http.StatusInternalServerError)
			return
		}
		s.outcomeChanged(a)
	}
	http.Redirect(w, r, ui.AgentPath(a.Name), http.StatusSeeOther)
}

// outcomeAtKey is a's outcome_at as the × posts it back (microseconds since
// the epoch: Postgres' own precision, so the dismissal's equality holds); 0
// when a has none.
func outcomeAtKey(a agents.Agent) int64 {
	if a.OutcomeAt == nil {
		return 0
	}
	return a.OutcomeAt.UnixMicro()
}

// outcomeFailureView is a's stored failure kind for its card (nil: a failure
// recorded before the kind was, or none).
func outcomeFailureView(a agents.Agent) *ui.TurnFailureKind {
	if a.OutcomeFailureType == nil {
		return nil
	}
	return &ui.TurnFailureKind{Type: *a.OutcomeFailureType, Code: a.OutcomeFailureCode}
}

// outcomeDismissed is whether a's owner dismissed the failure a shows now.
func outcomeDismissed(a agents.Agent) bool {
	return a.Outcome == agentoutcome.Failed && a.OutcomeDismissedAt != nil
}
