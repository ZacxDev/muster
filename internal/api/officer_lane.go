package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE OFFICER LANE (operator decision; docs/officers-builtin.md "The officer
// lane", docs/configuration.md MUSTER_OFFICER_DISPATCH_LIVE / _PER_DAY).
//
// An officer's task starts only from its owner's approval card
// (officerStartRule, unchanged). Every such start used to be counted against
// the CHIEF's caps (plugins.MaxChiefLiveAgents live, MaxChiefDispatchesPerDay a
// day), so an owner whose own sessions had used the chief's allowance up saw
// an officer's approved task refused, and the chief could only route it back
// to them as a question. Officer starts now have their own small lane:
//
//   - THE ONE PREDICATE is dispatchLaneOf, on the task a start's reservation
//     check just read under the owner's lock: a task a built-in officer filed
//     (isOfficerTask) is the officer lane's. Every door that reserves a start
//     on a task writes it into the reservation's detail through
//     markDispatchLane, and the ledger counts and refuses on that lane's caps
//     only (plugins laneOf). A hand-off's card is always on an officer's task,
//     so "came from a hand-off" and "is an officer's task" cannot disagree.
//   - its caps are per owner, MUSTER_OFFICER_DISPATCH_LIVE (default 2) and
//     MUSTER_OFFICER_DISPATCH_PER_DAY (default 5); the chief's 5 and 10 are
//     untouched, and neither lane's starts count against the other's.
//   - a refusal says which of the lane's caps is full and when it frees
//     (officerLaneCapRefusal).
//   - THE CHIEF'S OPT-IN (MUSTER_CHIEF_DISPATCH_OWNERS) IS NOT REQUIRED for a
//     hand-off muster files and completes itself (handoffOriginOf): the owner
//     approves every one on its card, which is the say-so the opt-in stands in
//     for when the chief starts on its own. The chief's own agent_dispatch is
//     still offered only to opted-in owners. The kill switch is respected: an
//     officer switched off starts nothing in the lane (officerLaneSwitchedOff),
//     and with built-in officers off there are no hand-offs at all.
// ---------------------------------------------------------------------------

// dispatchLaneOf is THE officer-lane predicate: the lane a start on task n is
// counted in. plugins.LaneOfficer for a task a built-in officer filed, else
// plugins.LaneChief.
func dispatchLaneOf(n notes.Note) string {
	if isOfficerTask(n) {
		return plugins.LaneOfficer
	}
	return plugins.LaneChief
}

// markDispatchLane writes task n's lane (dispatchLaneOf) into a reservation's
// detail: what every reservation check calls on the task it read under the
// lock, so the caps the reservation then compares are that lane's.
func markDispatchLane(detail map[string]any, n notes.Note) {
	if dispatchLaneOf(n) == plugins.LaneOfficer {
		detail[plugins.DetailLane] = plugins.LaneOfficer
		return
	}
	delete(detail, plugins.DetailLane)
}

// laneBudgetNow is owner's budget in lane for an answer (chiefBudgetNow for
// the chief's), or nil when it could not be read (logged).
func (s *Server) laneBudgetNow(ctx context.Context, lane string) *plugins.ChiefBudget {
	if lane != plugins.LaneOfficer {
		return s.chiefBudgetNow(ctx)
	}
	if s.ext.ChiefDispatch == nil {
		return nil
	}
	b, err := s.ext.ChiefDispatch.OfficerLaneBudget(ctx)
	if err != nil {
		s.logger.Printf("task routing: read the officer lane's budget: %v", err)
		return nil
	}
	return &b
}

// officerLaneOn reports whether a hand-off's dispatch can run without the
// chief's opt-in: task routing on (the held dispatch and its card) and a
// dispatch ledger to count the lane in.
func officerLaneOn(ext Extensions) bool {
	return taskRoutingOn(ext) && ext.ChiefDispatch != nil
}

// handoffDispatch reports whether ctx's agent_dispatch is a hand-off's own
// (handoffOriginOf: muster files and completes it) on a deployment that can
// run the officer lane without the chief's opt-in (officerLaneOn).
func handoffDispatch(ctx context.Context, ext Extensions) bool {
	_, ok := handoffOriginOf(ctx)
	return ok && officerLaneOn(ext)
}

// isOfficerLaneCap reports whether err is one of the officer lane's cap
// refusals.
func isOfficerLaneCap(err error) bool {
	return errors.Is(err, plugins.ErrOfficerLaneLiveCap) || errors.Is(err, plugins.ErrOfficerLaneDailyCap)
}

// officerLaneSwitchedOffFor is officerLaneSwitchedOff for a start on task n
// in the officer lane (dispatchLaneOf), "" for any other start.
func (s *Server) officerLaneSwitchedOffFor(ctx context.Context, owner int64, n notes.Note) string {
	if dispatchLaneOf(n) != plugins.LaneOfficer {
		return ""
	}
	return s.officerLaneSwitchedOff(ctx, owner, n)
}

// officerLaneSwitchedOff is the refusal of an officer-lane start on task n
// whose officer is switched off in the built-in store (its kill switch), ""
// otherwise — also when the officer has no stored definition (nothing to
// read a switch from) or the switch cannot be read (logged; the owner's
// approval still stands). ctx acts as owner.
func (s *Server) officerLaneSwitchedOff(ctx context.Context, owner int64, n notes.Note) string {
	officer := notes.OfficerOf(n.CreatedBy)
	if officer == "" || s.officerStore == nil {
		return ""
	}
	d, err := s.officerStore.GetDef(ctx, owner, officer)
	if err != nil {
		return ""
	}
	if !d.Enabled {
		return ui.OfficerSourceName(officer) + " is switched off, so nothing it handed off starts: switch it on, then approve again"
	}
	return ""
}

// The officer lane's cap refusals: which cap, and when it frees.
const (
	officerLaneLiveFull = "the officer lane is full: %d of the %d agents officers' tasks may run at once are live " +
		"(officers' tasks have their own allowance, separate from the chief's). A slot frees when one of them ends; " +
		"nothing was started"
	officerLaneDailyFull = "the officer lane's daily allowance is used: %d of the %d officer task starts allowed in 24 hours" +
		" (officers' tasks have their own allowance, separate from the chief's). The next start frees at %s; " +
		"nothing was started"
)

// officerLaneCapRefusal is the refusal of an officer-lane cap error (err), on
// the budget b it was decided on, and true; "" and false for any other err.
// Every door that reserves a start answers an officer-lane cap with it.
func officerLaneCapRefusal(err error, b *plugins.ChiefBudget) (string, bool) {
	var live, today, liveCap, dayCap int
	var frees string
	if b != nil {
		live, today, liveCap, dayCap = b.Live, b.Today, b.LiveCap, b.DailyCap
		if b.DailyFreesAt != nil {
			frees = b.DailyFreesAt.UTC().Format(time.RFC3339)
		}
	}
	switch {
	case errors.Is(err, plugins.ErrOfficerLaneLiveCap):
		return dispatchRefusal(fmt.Sprintf(officerLaneLiveFull, live, liveCap), b), true
	case errors.Is(err, plugins.ErrOfficerLaneDailyCap):
		if frees == "" {
			frees = "24 hours after the oldest of them"
		}
		return dispatchRefusal(fmt.Sprintf(officerLaneDailyFull, today, dayCap, frees), b), true
	}
	return "", false
}
