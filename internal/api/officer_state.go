package api

import (
	"context"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S STATE, ONE RULE FOR EVERY SURFACE: the sidebar's row and its
// Officers tab badge (nav_officers.go), the Officers list (officers_pages.go)
// and an officer's own page all say paused, trial run, stuck and "N need
// you" through officerStateOf, over the same reads — so no two of them can
// disagree about one officer.
// ---------------------------------------------------------------------------

// officerStuckAfter is THE stuck threshold (docs/officers-builtin.md#stuck):
// long enough for a scheduled wake and a slow item, short enough to be seen
// the same day.
const officerStuckAfter = 2 * time.Hour

// officerStuckFor is THE stuck rule, over an officer's NavState at now: it is
// switched on, no instance holds any of its items, and work has been due for
// at least officerStuckAfter with nothing picking it up. The clock starts at
// the LATEST of: when its oldest due item came due (its not_before, else when
// it was queued — a deferred item that just came due has not waited), when
// it last finished an item, when its def last changed (a resume: a
// just-resumed officer has not waited), and released — when its daily limit
// last let it go (limitReleasedAt). It answers how long. The caller adds what
// the state cannot know: that the officer runs and is not held now.
func officerStuckFor(st builtin.NavState, now, released time.Time) (time.Duration, bool) {
	if !st.Enabled || st.OldestDue == nil || st.Working > 0 {
		return 0, false
	}
	since := *st.OldestDue
	for _, t := range []time.Time{st.EnabledAt, released} {
		if t.After(since) {
			since = t
		}
	}
	if st.LastFinished != nil && st.LastFinished.After(since) {
		since = *st.LastFinished
	}
	d := now.Sub(since)
	return d, d >= officerStuckAfter
}

// limitReleasedAt is when officer o's daily limit last let it go, as of now:
// today's raise (c is today's stored cap), or today's 00:00 UTC when
// yesterday's spend had reached its limit (the new day released it; the
// limit is today's without its raise — a raise is for one day). Zero when
// neither: the limit has not held it since yesterday.
func limitReleasedAt(o officers.Officer, c officers.DailyCap, st builtin.NavState, now time.Time) time.Time {
	var at time.Time
	if st.RaisedAt != nil {
		at = *st.RaisedAt
	}
	if o.OverBudget(officers.DailyCap{Limit: c.Limit}, st.SpentYesterday) {
		y, m, d := now.UTC().Date()
		if midnight := time.Date(y, m, d, 0, 0, 0, 0, time.UTC); midnight.After(at) {
			at = midnight
		}
	}
	return at
}

// officerStateInputs are the reads officerStateOf works from, each with
// whether it answered.
type officerStateInputs struct {
	states   map[builtin.OfficerRef]builtin.NavState
	statesOK bool
	caps     map[builtin.OfficerRef]officers.DailyCap
	capsOK   bool
	spent    map[builtin.OfficerRef]float64
	// spentOK: today's spend was read, or no officer has a budget to read
	// it for; spentRead: it was read.
	spentOK, spentRead bool
	needs              needsReads
}

// officerState is what every surface says of one officer.
type officerState struct {
	paused, trial bool
	// stuckFor is how long it has been stuck; 0 when it is not (or that is
	// not known).
	stuckFor time.Duration
	// needsYou is how many things from it need the viewer, when needsKnown.
	needsYou   int
	needsKnown bool
}

// officerStateOf is THE state of officer ref (o what runs, nil when it does
// not; builtinBackend whether muster's own store keeps its items) at now,
// from in. THE FAILURE RULE, the same on every surface: a state, limit or
// spend read that failed shows NO stuck (it cannot be told from held); a
// drafts or asks read that failed — or the state read, for a builtin
// officer's refusals — shows NO "need you" count. Never a guess, never a
// zero standing in for unknown; the caller reports the partial read.
func officerStateOf(in officerStateInputs, ref builtin.OfficerRef, o *officers.Officer, builtinBackend bool, now time.Time) officerState {
	var out officerState
	ns, has := in.states[ref]
	stateKnown := builtinBackend && in.statesOK && has
	if stateKnown {
		out.paused = !ns.Enabled
		out.trial = ns.Enabled && ns.Mode == "shadow"
	}
	// What needs the viewer: drafts and asks for EVERY kind of officer, and
	// a builtin officer's refusals.
	if in.needs.ok && (!builtinBackend || stateKnown) {
		refusals := 0
		if builtinBackend {
			refusals = ns.Refusals
		}
		out.needsYou, out.needsKnown = needsYouOf(in.needs, ref.Owner, ref.Officer, refusals), true
	}
	if stateKnown && o != nil && in.capsOK && in.spentOK {
		c := in.caps[ref]
		if !o.OverBudget(c, in.spent[ref]) {
			if d, stuck := officerStuckFor(ns, now, limitReleasedAt(*o, c, ns, now)); stuck {
				out.stuckFor = d
			}
		}
	}
	return out
}

// officerDraftsOf is the pending drafts of rd owner's officer id filed.
func officerDraftsOf(rd needsReads, owner int64, id string) []plugins.DraftCard {
	var out []plugins.DraftCard
	for _, c := range rd.drafts {
		d := c.Draft
		if d.Status == plugins.DraftPending && d.Officer != nil && *d.Officer == id && d.OwnerID == owner {
			out = append(out, c)
		}
	}
	return out
}

// needsYouOf is THE "N need you" of owner's officer id over rd, with its
// refusals counted beside: its drafts (needsYouCount: one per card, one per
// outreach batch) and the asks it raised.
func needsYouOf(rd needsReads, owner int64, id string, refusals int) int {
	return needsYouCount(officerDraftsOf(rd, owner, id), len(raisedByOfficer(rd.asks, owner, id)), refusals)
}

// readNeedsBase is THE read behind every "N need you" that draws no card
// (the sidebar, the Officers list): the Asks page's own pending drafts — its
// read (DraftCards, asksDraftsRead) cut by its rule (splitDraftCards), and
// every open outreach batch's drafts — undecorated, and the open asks. The
// same set readNeeds draws as cards on an officer's page.
func (s *Server) readNeedsBase(ctx context.Context) needsReads {
	n := needsReads{ok: true}
	if s.ext.Plugins != nil {
		cards, err := s.ext.Plugins.DraftCards(ctx, asksDraftsRead)
		if err != nil {
			s.logger.Printf("officers: the drafts read for what needs you: %v", err)
			n.ok = false
		} else {
			pending, _ := splitDraftCards(cards, time.Now())
			for _, d := range s.outreachBatchDrafts(ctx) {
				pending = append(pending, plugins.DraftCard{Draft: d})
			}
			n.drafts = pending
		}
	}
	asks, ok := s.readOpenAsks(ctx)
	n.asks, n.ok = asks, n.ok && ok
	return n
}

// readOpenAsks is the person's open Attention asks, and whether they were
// read (none, and true, where asks are off).
func (s *Server) readOpenAsks(ctx context.Context) ([]attention.Ask, bool) {
	if s.ext.Attention == nil {
		return nil, true
	}
	list, err := s.ext.Attention.Open(ctx)
	if err != nil {
		s.logger.Printf("officers: read open asks: %v", err)
		return nil, false
	}
	return list, true
}
