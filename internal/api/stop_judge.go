package api

import "context"

// ---------------------------------------------------------------------------
// WHO JUDGES AN OWNER'S STOPS (the fleet plan's A8: one judge per owner).
//
// Two things can judge an owner's stopped sessions, and exactly ONE does:
//
//   - judgeMinder: a Session minder officer the owner switched on, and that
//     can run (sessionMinderOf);
//   - judgeChief: everyone else — the chief's stall nudges, as before.
//
// 🔴 ONE FUNCTION, EVERY READER: the nudge sweep (sweepOwnerNudges), the
// stop's push wait (episodeChiefJudges) and the minder's feed
// (feedSessionMinder) all ask stopJudgeOf. TestTheCollectorAndStallLedger pins
// its callers.
// ---------------------------------------------------------------------------

// The judges stopJudgeOf names.
const (
	judgeChief  = "chief_nudges"
	judgeMinder = "minder"
)

// stopJudgeOf is who judges owner's stops.
func (s *Server) stopJudgeOf(octx context.Context, owner int64) string {
	if s.sessionMinderOf(octx, owner) != "" {
		return judgeMinder
	}
	return judgeChief
}
