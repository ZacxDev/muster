package api

import (
	"context"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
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
//   - each officer's state (paused, trial run, what stuck needs, refusals)
//     is ONE query for every officer (builtin.Store.NavStates), and only when
//     an officer is builtin;
//   - what needs the viewer is the Asks page's own drafts read and one asks
//     read (readNeedsBase), counted by officerStateOf — THE rule the
//     Officers list and an officer's page count by too;
//   - the teams' names are one read (teamNames), only when a team's officer
//     is listed.
//
// So a sidebar load adds at most eight reads (six batched store queries, the
// drafts read and the asks read), however many officers there are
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

// queuedStatuses are the item statuses the sidebar counts as queued: work
// waiting for the officer to claim it.
var queuedStatuses = []string{officers.StatusOpen}

// navOfficers is the Officers section's roster for the request's viewer: none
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

// navOfficersVisible is how many officers the roster would list for ctx's
// viewer (navOfficerEntries): ui.Features.OfficerRows and OfficerCount, which
// draw the sidebar's Officers section. 🔴 IN MEMORY, NO READ — it runs for every document
// with a sidebar (shellFeatures), in front of its first byte, so it must cost
// nothing a page did not already pay; and it is the SAME entries the roster is
// built from (navOfficerRosterRead calls navOfficerEntries), so the section
// is drawn exactly when the roster has a row for it, with room for that many
// (TestTheOfficersSectionIsDrawnExactlyWhenTheRosterHasRows).
func (s *Server) navOfficersVisible(ctx context.Context) int {
	if !s.officersOn() {
		return 0
	}
	return len(s.navOfficerEntries(ctx))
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
	// What owners stored over the declared budgets, the day's spend (only
	// for owners with an officer that has a budget), each officer's state,
	// and what needs the viewer: THE reads the Officers list makes too
	// (readOfficerStateInputs), with its failure rule.
	budgetOfCap := func(e navRosterEntry, caps map[builtin.OfficerRef]officers.DailyCap) float64 {
		return e.officer.DailyBudget(caps[builtin.OfficerRef{Owner: e.owner, Officer: e.view.ID}])
	}
	in, ok := s.readOfficerStateInputs(ctx, reads, queueOwners, func(caps map[builtin.OfficerRef]officers.DailyCap) []int64 {
		var owners []int64
		seen := map[int64]bool{}
		for _, e := range entries {
			if e.officer != nil && budgetOfCap(e, caps) > 0 && !seen[e.owner] {
				seen[e.owner] = true
				owners = append(owners, e.owner)
			}
		}
		return owners
	}, rt.clock(), nil)
	whole = whole && ok
	caps, spent := in.caps, in.spent
	spendOK := in.spentRead
	budgetOf := func(e navRosterEntry) float64 { return budgetOfCap(e, caps) }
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
		st := officerStateOf(in, ref, e.officer, e.builtin, rt.clock())
		v.Paused, v.Trial, v.StuckFor = st.paused, st.trial, st.stuckFor
		if st.needsKnown {
			v.NeedsYou = st.needsYou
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

// readOfficerStateInputs is THE read behind officerStateOf, for the sidebar
// and the Officers list alike: the stored limits and raises of owners'
// officers (DailyCapsOn), today's spend for the owners spendOwners picks
// from those limits (SpentOn; none read when it picks none), every officer's
// state (NavStates) and what needs the viewer (readNeedsBase) — each ONE
// read, whatever the number of officers. whole is false when any of them
// failed (logged): the caller reports a partial read, and officerStateOf
// draws neither stuck nor a count it cannot know.
//
// needs, when not nil, is what needs the viewer already read (an officer's
// page reads it decorated, to draw as cards: readNeeds — the same set).
func (s *Server) readOfficerStateInputs(ctx context.Context, reads navOfficerReads, owners []int64,
	spendOwners func(map[builtin.OfficerRef]officers.DailyCap) []int64, now time.Time, needs *needsReads) (officerStateInputs, bool) {
	in := officerStateInputs{}
	whole := true
	if len(owners) > 0 && reads != nil {
		var err error
		if in.caps, err = reads.DailyCapsOn(ctx, owners, now); err != nil {
			s.logger.Printf("officers: the daily-limit read: %v (drawn at the declared budgets, nothing stuck)", err)
			whole = false
		} else {
			in.capsOK = true
		}
	}
	spenders := spendOwners(in.caps)
	if len(spenders) > 0 && reads != nil {
		var err error
		if in.spent, err = reads.SpentOn(ctx, spenders, now); err != nil {
			s.logger.Printf("officers: the spend read: %v (drawn without a figure, nothing stuck)", err)
			whole = false
		} else {
			in.spentRead = true
		}
	}
	in.spentOK = in.spentRead || len(spenders) == 0
	if len(owners) > 0 && reads != nil {
		var err error
		if in.states, err = reads.NavStates(ctx, owners, now); err != nil {
			s.logger.Printf("officers: the state read: %v (drawn without it)", err)
			whole = false
		} else {
			in.statesOK = true
		}
	}
	if needs != nil {
		in.needs = *needs
	} else {
		in.needs = s.readNeedsBase(ctx)
	}
	if !in.needs.ok {
		whole = false
	}
	return in, whole
}
