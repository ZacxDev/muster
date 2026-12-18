package api

import (
	"context"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE SIDEBAR'S OFFICERS TAB — its roster (internal/ui nav_officers.go draws
// it): one ui.NavOfficer per declared officer the viewer can see, their own
// and each team's they are in.
//
// 🔴 CHEAP, AND BATCHED: the sidebar's partial is read on every refresh of
// every page with the rail, and must not wait on a pod or the apiserver
// (handleNavAgents). So:
//
//   - the roster is IN MEMORY: MUSTER_OFFICERS' officers (officerRuntime.env)
//     and the last roster load's DB-declared ones (officerRuntime.declared,
//     every declared row, a misconfigured one included) — no query;
//   - the queued counts are ONE query for every officer (builtin.Store.
//     ItemCounts), and only when an officer is builtin;
//   - what owners stored over the declared budgets (the limit set on an
//     officer's page, today's raise) is ONE query for every officer
//     (builtin.Store.DailyCapsOn), and only when an officer is builtin; the
//     cap is officers.Officer.DailyBudget over it, THE accessor;
//   - the day's spend is ONE query for every officer (builtin.Store.SpentOn,
//     the budget's own sum), and only when an officer has a daily budget;
//     "held" is officers.Officer.OverBudget over it, the cap's own predicate;
//   - the "N new" counts (its finished items since the viewer last opened its
//     page) are ONE query for every officer (builtin.Store.UnreadCounts), and
//     only when an officer is builtin;
//   - the teams' names are one read (teamNames), only when a team's officer
//     is listed.
//
// So a sidebar load adds at most six reads, however many officers there are
// (TestTheOfficerRosterReadsInBatches). Whether an officer runs is read from
// the agent rows the list already holds (AgentCardView.Officer), never here.

// navOfficerReads is what the roster reads from the built-in store
// (*builtin.Store), an interface so a test can count the calls.
type navOfficerReads interface {
	ItemCounts(ctx context.Context, owners []int64, statuses []string) (map[builtin.OfficerRef]int, error)
	SpentOn(ctx context.Context, owners []int64, now time.Time) (map[builtin.OfficerRef]float64, error)
	DailyCapsOn(ctx context.Context, owners []int64, now time.Time) (map[builtin.OfficerRef]officers.DailyCap, error)
	UnreadCounts(ctx context.Context, owners []int64, now time.Time) (map[builtin.OfficerRef]int, error)
	NavStates(ctx context.Context, owners []int64, now time.Time) (map[builtin.OfficerRef]builtin.NavState, error)
}

// officerDraftsReader is the plugin store's batched read of officers' pending
// drafts (*plugins.PGStore), asserted so a server without plugins, or a test's
// store, simply has none.
type officerDraftsReader interface {
	PendingOfficerDrafts(ctx context.Context, owners []int64, now time.Time) ([]plugins.Draft, error)
}

// officerStuckAfter is how long work may wait on a live or trial officer with
// nothing claimed or finished before its row and list entry say it is stuck
// (an operator decision: a stuck officer must never read as "running · N
// queued"). Long
// enough for a scheduled wake and a slow item; short enough to be seen the
// same day.
const officerStuckAfter = 2 * time.Hour

// officerStuckFor is THE stuck rule, over an officer's NavState at now: it is
// switched on, no instance holds any of its items, and its oldest due open
// item has waited — since it was queued, or since the officer last finished
// anything, whichever is later — at least officerStuckAfter. It answers how
// long. The caller adds what the state cannot know: that the officer runs
// (live or trial) and is not held by its daily limit.
func officerStuckFor(st builtin.NavState, now time.Time) (time.Duration, bool) {
	if !st.Enabled || st.OldestOpen == nil || st.Working > 0 {
		return 0, false
	}
	since := *st.OldestOpen
	if st.LastFinished != nil && st.LastFinished.After(since) {
		since = *st.LastFinished
	}
	d := now.Sub(since)
	return d, d >= officerStuckAfter
}

// queuedStatuses are the item statuses the sidebar counts as queued: work
// waiting for the officer to claim it.
var queuedStatuses = []string{officers.StatusOpen}

// navOfficers is the Officers tab's roster for the request's viewer: none
// when the server keeps no officers (ui.Features.Officers, officersOn) or has
// no officer runtime, or the request has no viewer.
func (s *Server) navOfficers(ctx context.Context) []ui.NavOfficer {
	out, _ := s.navOfficersRead(ctx)
	return out
}

// navOfficersRead is navOfficers, and whether every read behind it answered
// (false: a count or figure is missing, drawn without it — a page's first
// paint then keeps the list's load, so the partial fills them in).
func (s *Server) navOfficersRead(ctx context.Context) ([]ui.NavOfficer, bool) {
	if !s.officersOn() || s.officerRT == nil {
		return nil, true
	}
	return s.navOfficerRosterRead(ctx, s.officerStore)
}

// navOfficersVisible is whether ctx's viewer can see any officer the roster
// would list (navOfficerEntries): ui.Features.OfficerRows, which draws the
// sidebar's Officers tab. 🔴 IN MEMORY, NO READ — it runs for every document
// with a sidebar (shellFeatures), in front of its first byte, so it must cost
// nothing a page did not already pay; and it is the SAME entries the roster is
// built from (navOfficerRosterRead calls navOfficerEntries), so the tab is
// drawn exactly when the roster has a row for it
// (TestTheOfficersTabIsDrawnExactlyWhenTheRosterHasRows).
func (s *Server) navOfficersVisible(ctx context.Context) bool {
	return s.officersOn() && len(s.navOfficerEntries(ctx)) > 0
}

// navOfficerEntries is the roster's officers for ctx's viewer, before its
// reads: MUSTER_OFFICERS' and the declared ones (officerRuntime), of the
// viewer and of each team they are in. In memory: no query.
func (s *Server) navOfficerEntries(ctx context.Context) []navRosterEntry {
	viewer := requestOwner(ctx)
	rt := s.officerRT
	if viewer <= 0 || rt == nil {
		return nil
	}
	visible := map[int64]bool{viewer: true}
	if p, ok := authz.From(ctx); ok {
		for _, m := range p.TeamScope().List() {
			visible[m.Team] = true
		}
	}
	var entries []navRosterEntry
	add := func(owner int64, id, name, key, repo string, o *officers.Officer, builtinBackend bool) {
		v := ui.NavOfficer{Key: key, ID: id, Name: name, Repo: repo, Href: officerHref(navOfficerScope(owner, viewer), id, "")}
		if owner != viewer {
			v.TeamOwner = owner
		}
		if o != nil {
			v.OnHost = o.OnHost()
			v.Budget = o.DailyBudget(officers.DailyCap{})
		}
		entries = append(entries, navRosterEntry{view: v, officer: o, owner: owner, builtin: builtinBackend})
	}
	for i := range rt.env {
		o := rt.env[i]
		if visible[o.Owner] {
			add(o.Owner, o.ID, "", o.Key(), o.Repo, &o, o.IsBuiltin())
		}
	}
	rt.declMu.Lock()
	defer rt.declMu.Unlock()
	for _, st := range rt.declared {
		r := st.row
		if !visible[r.Owner] {
			continue
		}
		// An env officer of the same owner and id wins (resolveDeclared): it
		// has its row already.
		if _, ok := rt.envOfficer(r.Owner, r.Officer); ok {
			continue
		}
		var o *officers.Officer
		if st.officer != nil {
			c := *st.officer
			o = &c
		}
		add(r.Owner, r.Officer, r.TypeName, r.Fields.InstanceSlug, r.Fields.Repo, o, true)
	}
	return entries
}

// navRosterEntry is one officer of the roster, before its reads.
type navRosterEntry struct {
	view ui.NavOfficer
	// officer is what runs (the registry's), nil for a declared row that does
	// not run: no budget is known for it.
	officer *officers.Officer
	owner   int64
	builtin bool
}

// navOfficerRoster is navOfficers over reads.
func (s *Server) navOfficerRoster(ctx context.Context, reads navOfficerReads) []ui.NavOfficer {
	out, _ := s.navOfficerRosterRead(ctx, reads)
	return out
}

// navOfficerRosterRead is navOfficerRoster and whether each of its reads
// answered (navOfficersRead).
func (s *Server) navOfficerRosterRead(ctx context.Context, reads navOfficerReads) ([]ui.NavOfficer, bool) {
	entries := s.navOfficerEntries(ctx)
	if len(entries) == 0 {
		return nil, true
	}
	rt := s.officerRT
	// every read answered (navOfficersRead).
	whole := true

	// The batched reads.
	var queueOwners, teams []int64
	seenQ, seenT := map[int64]bool{}, map[int64]bool{}
	for _, e := range entries {
		if e.builtin && !seenQ[e.owner] {
			seenQ[e.owner] = true
			queueOwners = append(queueOwners, e.owner)
		}
		if e.view.TeamOwner != 0 && !seenT[e.owner] {
			seenT[e.owner] = true
			teams = append(teams, e.owner)
		}
	}
	var queued map[builtin.OfficerRef]int
	queueOK := false
	if len(queueOwners) > 0 && reads != nil {
		var err error
		if queued, err = reads.ItemCounts(ctx, queueOwners, queuedStatuses); err != nil {
			s.logger.Printf("officers: the sidebar's queued counts: %v (drawn without them)", err)
			whole = false
		} else {
			queueOK = true
		}
	}
	// What owners stored over the declared budgets: an unreadable read is
	// drawn at the declared budgets (the wake loop holds them, fail closed).
	var caps map[builtin.OfficerRef]officers.DailyCap
	if len(queueOwners) > 0 && reads != nil {
		var err error
		if caps, err = reads.DailyCapsOn(ctx, queueOwners, rt.clock()); err != nil {
			s.logger.Printf("officers: the sidebar's daily-limit read: %v (drawn at the declared budgets)", err)
			whole = false
		}
	}
	budgetOf := func(e navRosterEntry) float64 {
		return e.officer.DailyBudget(caps[builtin.OfficerRef{Owner: e.owner, Officer: e.view.ID}])
	}
	var spendOwners []int64
	seenS := map[int64]bool{}
	for _, e := range entries {
		if e.officer != nil && budgetOf(e) > 0 && !seenS[e.owner] {
			seenS[e.owner] = true
			spendOwners = append(spendOwners, e.owner)
		}
	}
	var spent map[builtin.OfficerRef]float64
	spendOK := false
	if len(spendOwners) > 0 && reads != nil {
		var err error
		if spent, err = reads.SpentOn(ctx, spendOwners, rt.clock()); err != nil {
			s.logger.Printf("officers: the sidebar's spend read: %v (drawn without a figure)", err)
			whole = false
		} else {
			spendOK = true
		}
	}
	// The "new" counts: the same owners as the queue's (builtin officers).
	var unread map[builtin.OfficerRef]int
	unreadOK := false
	if len(queueOwners) > 0 && reads != nil {
		var err error
		if unread, err = reads.UnreadCounts(ctx, queueOwners, rt.clock()); err != nil {
			s.logger.Printf("officers: the sidebar's new counts: %v (drawn without them)", err)
			whole = false
		} else {
			unreadOK = true
		}
	}
	// Its state (paused, trial, stuck, refusals): ONE read for every
	// builtin officer (builtin.Store.NavStates).
	var states map[builtin.OfficerRef]builtin.NavState
	statesOK := false
	if len(queueOwners) > 0 && reads != nil {
		var err error
		if states, err = reads.NavStates(ctx, queueOwners, rt.clock()); err != nil {
			s.logger.Printf("officers: the sidebar's state read: %v (drawn without it)", err)
			whole = false
		} else {
			statesOK = true
		}
	}
	// What needs the viewer: its pending drafts (one read) and the asks it
	// raised (one read), counted with the officer page's own rule
	// (needsYouCount), with its refusals from the state read.
	drafts, asks := s.navOfficerNeeds(ctx, queueOwners)
	names := map[int64]string{}
	if len(teams) > 0 {
		names = s.teamNames(ctx, teams)
	}

	out := make([]ui.NavOfficer, 0, len(entries))
	for _, e := range entries {
		v := e.view
		ref := builtin.OfficerRef{Owner: e.owner, Officer: v.ID}
		if e.builtin && queueOK {
			n := queued[ref]
			v.Queued = &n
		}
		if e.builtin && unreadOK {
			v.Unread = unread[ref]
		}
		if e.officer != nil {
			v.Budget = budgetOf(e)
		}
		if e.officer != nil && v.Budget > 0 && spendOK {
			x := spent[ref]
			v.Spent = &x
			v.Held = e.officer.OverBudget(caps[ref], x)
		}
		if v.TeamOwner != 0 {
			v.Team = names[v.TeamOwner]
		}
		if e.builtin && statesOK {
			if st, ok := states[ref]; ok {
				v.Paused = !st.Enabled
				v.Trial = st.Enabled && st.Mode == "shadow"
				// Stuck only while it runs and its limit is not what stops it
				// ("held" says that).
				if d, stuck := officerStuckFor(st, rt.clock()); stuck && e.officer != nil && !v.Held {
					v.StuckFor = d
				}
				v.NeedsYou = needsYouCount(drafts[ref], asks[ref], st.Refusals)
			}
		} else if e.builtin {
			v.NeedsYou = needsYouCount(drafts[ref], asks[ref], 0)
		}
		out = append(out, v)
	}
	return out, whole
}

// navOfficerScope is owner's officers' scope for a link drawn to viewer: their
// own, or a team's (owner= in the link).
func navOfficerScope(owner, viewer int64) officerScope {
	if owner == viewer {
		return officerScope{Owner: owner}
	}
	return officerScope{Owner: owner, Team: true}
}

// navOfficerNeeds is, for the officers of owners, the pending drafts each
// filed and how many open asks each raised: what needs the viewer, beside
// its refusals (NavState.Refusals). One drafts read (officerDraftsReader) and
// one asks read (openAsks), never one per officer; none where plugins or
// asks are off.
func (s *Server) navOfficerNeeds(ctx context.Context, owners []int64) (map[builtin.OfficerRef][]plugins.DraftCard, map[builtin.OfficerRef]int) {
	drafts := map[builtin.OfficerRef][]plugins.DraftCard{}
	asks := map[builtin.OfficerRef]int{}
	if len(owners) == 0 {
		return drafts, asks
	}
	mine := map[int64]bool{}
	for _, o := range owners {
		mine[o] = true
	}
	if rd, ok := s.ext.Plugins.(officerDraftsReader); ok && s.ext.Plugins != nil {
		list, err := rd.PendingOfficerDrafts(ctx, owners, s.now())
		if err != nil {
			s.logger.Printf("officers: the sidebar's pending drafts: %v (counted without them)", err)
		}
		for _, d := range list {
			if d.Officer == nil {
				continue
			}
			ref := builtin.OfficerRef{Owner: d.OwnerID, Officer: *d.Officer}
			drafts[ref] = append(drafts[ref], plugins.DraftCard{Draft: d})
		}
	}
	for _, a := range s.openAsks(ctx) {
		if id := officerAskID(a); id != "" && mine[a.Owner] {
			asks[builtin.OfficerRef{Owner: a.Owner, Officer: id}]++
		}
	}
	return drafts, asks
}
