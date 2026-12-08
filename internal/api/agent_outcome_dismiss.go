package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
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
// — the stall check (askChiefForNudge), which calls the gateway directly —
// kept the notice until the owner happened to chat with it, and nothing let
// the owner remove it. Now it ends in two ways:
//
//   - the chief's recovery: the first chief turn from ANY door that began
//     after the failure was recorded and answered clears it
//     (outcomeChiefRecovered, called by the one recorder every chief turn
//     passes: chief_usage.go finish). Decided by timestamps, never by the
//     reason's text;
//   - the owner's ×: POST /agents/{id}/outcome/dismiss hides THAT failure
//     (agentoutcome.Store.Dismiss, migration 0222) — persisted, keyed to the
//     failure: the next failed turn shows a notice again.
// ---------------------------------------------------------------------------

// outcomeChiefRecovered: a turn of chief that began at began answered. A
// failure recorded at or before began is over; one recorded since stays.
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

// outcomeDismissed is whether a's owner dismissed the failure a shows now.
func outcomeDismissed(a agents.Agent) bool {
	return a.Outcome == agentoutcome.Failed && a.OutcomeDismissedAt != nil
}
