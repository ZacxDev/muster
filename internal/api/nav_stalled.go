package api

import (
	"context"
	"time"

	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE SIDEBAR'S STALLED MARK. A stalled session is no longer pushed
// (session_push.go's header, operator decision): instead its row in the
// sidebar's Agents list carries a "Stalled" mark (ui's navStalledMark), so the
// owner sees which sessions are stalled without a notification for each.
//
// 🔴 ONE RULE: a row is marked when its session's open stop is a MARK-ONLY
// stall — the push rule's own predicate (stallMarkOnly, session_push.go: idle,
// stalled, and judged by the classifier as asking nothing ON ITS CURRENT
// STREAK) over the stored episode — and no push speaks for its current state
// (pushedForState). So the mark and the push never both speak for one stop:
// a stop no classifier judged (none configured, a failed call, a new streak
// not read yet) is pushed and never marked, and a judged stall the chief
// judged "notify" is pushed and then unmarked. A stop pushed when it asked
// that then stalls again in the same episode is marked: that push was for
// the ask, and the stall is never pushed. Nothing is worked out in the
// browser. A wait the host shows on screen is the waiting mark's, never this
// one's (navAgentRow draws the stalled mark only on a row that does not wait
// on you).

// markStalled sets each entry's StalledSince (in place) from ONE read of ctx's
// principal's open episodes. Nothing with session state off, and nothing on a
// failed read (the rows are then drawn as before, unmarked).
//
// A team's session is marked only for whom its episode is shown
// (teamEpisodeShown: an operator or above), as its Asks row is.
func (s *Server) markStalled(ctx context.Context, cards []ui.AgentCardView, mirrors []ui.MirrorCardView) {
	kept := s.markManaged(ctx, mirrors)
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
		if mirrors[i].FocusKey == "" || (mirrors[i].Owner == 0 && kept[mirrors[i].FocusKey]) {
			// No key, or a session its chief is keeping going: its stop between
			// rounds is no stall (its row says Managed instead).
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
// OpenEpisodes reads them) opened, for each session whose stop is a mark-only
// stall no push speaks for (episodeMarkedStalled). own is the viewer; shown says whether a team's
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
		if !episodeMarkedStalled(ep) {
			continue
		}
		out[k] = ep.OpenedAt
	}
	return out
}

// episodeMarkedStalled reports whether open episode ep is drawn with the
// stalled mark: a mark-only stall (stallMarkOnly over what the episode
// stores: its state, whether it waits, and episodeAsked) that no push speaks
// for (pushedForState).
func episodeMarkedStalled(ep sessionstate.Episode) bool {
	return !pushedForState(ep) && stallMarkOnly(ep.State == sessionstate.StateStalled, ep.Waiting, episodeAsked(ep))
}

// episodeAsked is the push rule's "asked" (sessionstate.Asked, as
// sessionStateStep feeds episodeVerdict) read from the stored episode.
//
// 🔴 THE STORED ANSWER IS ONLY THE CURRENT STREAK'S WHEN IT WAS CLASSIFIED ON
// IT: a pass that sees the session stop again (a new streak) writes the new
// streak (Observe) but leaves asked as the old streak's until the new one is
// classified (SetClassification). Until then the push rule counts the stop as
// asked (classified false), so the mark must too — or a stop on an
// unclassified streak whose stored answer is the previous streak's "asks
// nothing" would be marked while the push rule pushes it.
func episodeAsked(ep sessionstate.Episode) bool {
	return ep.Asked || ep.ClassifiedStreak != ep.StreakKey
}

// pushedForState reports whether ep's push speaks for the state it is in now:
// it was pushed at or after the state began (StateSince moves only when the
// state changes, Observe). A stop pushed when it asked (needs you) that then
// stopped again inside the same episode as a judged stall was pushed for the
// earlier state: its stall is marked, and the push rule never pushes it again (one
// push per episode, ClaimPush). 🔴 A STOP BACK FROM 'gone' carries the ended
// episode's push (PG.Open, resumedReasons) from before it opened: that push
// speaks for the state the new episode opened in, so it counts until the
// state changes after the opening.
func pushedForState(ep sessionstate.Episode) bool {
	if ep.PushedAt.IsZero() {
		return false
	}
	return !ep.PushedAt.Before(ep.StateSince) || !ep.StateSince.After(ep.OpenedAt)
}
