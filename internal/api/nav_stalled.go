package api

import (
	"context"
	"time"

	"github.com/ZacxDev/muster/internal/fleet"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE SIDEBAR'S STALLED MARK. A stalled session is no longer pushed
// (session_push.go's header, operator decision): instead its row in the
// sidebar's Agents list carries a "Stalled" mark (ui's navStalledMark), so the
// owner sees which sessions are stalled without a notification for each.
//
// 🔴 ONE RULE: a row is stalled when its session's open stop is, by the
// fleet's own state rule (fleet.StateOf over the episode, as fleet_list and
// the digest read it: attachFleetEpisodes) — nothing is worked out in the
// browser, and nothing here re-decides what a stall is. A wait the host shows
// on screen is the waiting mark's, never this one's (navAgentRow draws the
// stalled mark only on a row that does not wait on you).

// markStalled sets each entry's StalledSince (in place) from ONE read of ctx's
// principal's open episodes. Nothing with session state off, and nothing on a
// failed read (the rows are then drawn as before, unmarked).
//
// A team's session is marked only for whom its episode is shown
// (teamEpisodeShown: an operator or above), as its Asks row is.
func (s *Server) markStalled(ctx context.Context, cards []ui.AgentCardView, mirrors []ui.MirrorCardView) {
	if !s.sessionStateOn() || (len(cards) == 0 && len(mirrors) == 0) {
		return
	}
	open, err := s.ext.Episodes.OpenEpisodes(ctx)
	if err != nil {
		s.logger.Printf("nav agents: open episodes: %v", err)
		return
	}
	since := stalledSinceOf(open, requestOwner(ctx), func(team int64) bool { return teamEpisodeShown(ctx, team) })
	for i := range cards {
		owner := cards[i].TeamOwner
		cards[i].StalledSince = since[stalledKey{owner: owner, kind: sessionstate.KindAgent, agent: cards[i].ID}]
	}
	for i := range mirrors {
		if mirrors[i].FocusKey == "" {
			continue
		}
		mirrors[i].StalledSince = since[stalledKey{owner: mirrors[i].Owner, kind: sessionstate.KindMirror, key: mirrors[i].FocusKey}]
	}
}

// stalledKey names one session for markStalled: its TEAM owner (0 for the
// viewer's own, as the views carry it), its kind, and its mirrored session key
// or its agent id.
type stalledKey struct {
	owner int64
	kind  string
	key   string
	agent int64
}

// stalledSinceOf is when each session's open stop (open, oldest first, as
// OpenEpisodes reads them) became stalled, for each session whose stop IS
// stalled by fleet.StateOf. own is the viewer; shown says whether a team's
// episodes are shown to them. An agent's stop is its OLDEST open
// conversation's, as the fleet reads it (attachFleetEpisodes).
func stalledSinceOf(open []sessionstate.Episode, own int64, shown func(team int64) bool) map[stalledKey]time.Time {
	out := map[stalledKey]time.Time{}
	seenAgent := map[stalledKey]bool{}
	for _, ep := range open {
		var owner int64
		if ep.Owner != own {
			if !shown(ep.Owner) {
				continue
			}
			owner = ep.Owner
		}
		var k stalledKey
		switch ep.Kind {
		case sessionstate.KindMirror:
			k = stalledKey{owner: owner, kind: ep.Kind, key: ep.Key}
		case sessionstate.KindAgent:
			k = stalledKey{owner: owner, kind: ep.Kind, agent: ep.AgentID}
			if seenAgent[k] {
				continue
			}
			seenAgent[k] = true
		default:
			continue
		}
		if fleet.StateOf(false, fleetEpisodeOf(&ep)) != fleet.StateStalled {
			continue
		}
		out[k] = ep.OpenedAt
	}
	return out
}
